package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func buildFakeCodexProxy(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "codex")
	cmd := exec.Command("go", "build", "-mod=readonly", "-o", binary, "./testdata/codex-app-server")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake Codex proxy: %v: %s", err, output)
	}
	return binary
}

func startCodexAPIFixture(t *testing.T, mode string) (*codexAPI, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "proxy.jsonl")
	t.Setenv("CODEX_FAKE_LOG", logPath)
	t.Setenv("CODEX_FAKE_STATE", filepath.Join(t.TempDir(), "state"))
	t.Setenv("CODEX_FAKE_MODE", mode)
	client, err := newCodexAPI(t.Context(), buildFakeCodexProxy(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, logPath
}

func TestCodexAPIInitializesAndCallsExperimentalThreadMethods(t *testing.T) {
	client, logPath := startCodexAPIFixture(t, "normal")
	thread, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"})
	if err != nil || thread.ID != "thr-1" || thread.Cwd != "/project" || thread.Status.Type != "active" || len(thread.Status.ActiveFlags) != 1 {
		t.Fatal(thread, err)
	}
	queued, err := client.threadQueueAdd(t.Context(), codexThreadQueueAddParams{ThreadID: thread.ID, ClientUserMessageID: "client-1", Input: []codexUserInput{{Type: "text", Text: "private prompt"}}})
	if err != nil || queued.ID != "queue-1" || queued.ClientUserMessageID != "client-1" {
		t.Fatal(queued, err)
	}
	queue, err := client.threadQueueList(t.Context(), codexThreadQueueListParams{ThreadID: thread.ID, Limit: 50})
	if err != nil || len(queue.Data) != 1 || queue.Data[0] != queued || queue.NextCursor != nil {
		t.Fatal(queue, err)
	}
	turn, err := client.threadQueueStart(t.Context(), codexThreadQueueStartParams{ThreadID: thread.ID, QueuedSubmissionID: queued.ID})
	if err != nil || turn.ID != "turn-1" || turn.Status != "inProgress" {
		t.Fatal(turn, err)
	}
	turns, err := client.threadTurnsList(t.Context(), codexThreadTurnsListParams{ThreadID: thread.ID, Limit: 50, SortDirection: "desc", ItemsView: "full"})
	if err != nil || len(turns.Data) != 1 || turns.Data[0].Status != "completed" || turns.BackwardsCursor == nil || *turns.BackwardsCursor != "newer" {
		t.Fatal(turns, err)
	}
	items, err := client.threadItemsList(t.Context(), codexThreadItemsListParams{ThreadID: thread.ID, TurnID: turn.ID, Limit: 50, SortDirection: "asc"})
	if err != nil || len(items.Data) != 2 || items.Data[0].Item.ClientID != "client-1" || items.Data[1].Item.Text != "result" || items.Data[1].Item.Phase != "final_answer" {
		t.Fatal(items, err)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logData)
	for _, expected := range []string{`"experimentalApi":true`, `"name":"agentflow"`, `"code":-32601`, `"thread/read"`, `"thread/queue/add"`, `"thread/queue/list"`, `"thread/queue/start"`, `"thread/turns/list"`, `"thread/items/list"`} {
		if !strings.Contains(logText, expected) {
			t.Fatalf("missing %s in fake proxy log", expected)
		}
	}
}

func TestCodexAPISerializesConcurrentCalls(t *testing.T) {
	client, _ := startCodexAPIFixture(t, "normal")
	var wg sync.WaitGroup
	errors := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			thread, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"})
			if err == nil && thread.ID != "thr-1" {
				err = context.Canceled
			}
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexAPIReconnectsAfterProxyEOF(t *testing.T) {
	client, _ := startCodexAPIFixture(t, "eof-once")
	if _, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"}); err == nil || !strings.Contains(err.Error(), "connection closed") {
		t.Fatal("expected first proxy EOF", err)
	}
	thread, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"})
	if err != nil || thread.ID != "thr-1" {
		t.Fatal(thread, err)
	}
}

func TestCodexAPIDrainsNotificationsWithoutBlockingCalls(t *testing.T) {
	client, _ := startCodexAPIFixture(t, "notification-flood")
	thread, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"})
	if err != nil || thread.ID != "thr-1" {
		t.Fatal(thread, err)
	}
}

func TestCodexAPIBoundsAndRedactsFailures(t *testing.T) {
	for _, test := range []struct {
		name string
		mode string
		want string
	}{
		{name: "timeout", mode: "timeout", want: "timed out"},
		{name: "oversized", mode: "oversized", want: "invalid or oversized response"},
		{name: "server error", mode: "error", want: "request failed (code -32000)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CODEX_FAKE_SECRET", "do-not-expose-this")
			client, _ := startCodexAPIFixture(t, test.mode)
			ctx := t.Context()
			if test.mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 75*time.Millisecond)
				defer cancel()
			}
			_, err := client.threadRead(ctx, codexThreadReadParams{ThreadID: "thr-1"})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatal(err)
			}
			for _, private := range []string{"do-not-expose-this", "private-body", "provider response"} {
				if strings.Contains(err.Error(), private) {
					t.Fatalf("error exposed private provider data: %v", err)
				}
			}
		})
	}
}

func TestCodexAPIRejectsQueueResponseWithoutData(t *testing.T) {
	client, _ := startCodexAPIFixture(t, "queue-empty-object")
	_, err := client.threadQueueList(t.Context(), codexThreadQueueListParams{ThreadID: "thr-1", Limit: 1})
	if err == nil || !strings.Contains(err.Error(), "invalid or oversized response") {
		t.Fatal(err)
	}
}

func TestCodexAPICloseStopsOnlyOwnedProxy(t *testing.T) {
	binary := buildFakeCodexProxy(t)
	other := exec.Command(binary, "app-server", "proxy")
	otherInput, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = otherInput.Close()
		_ = other.Process.Kill()
		_ = other.Wait()
	})
	client, err := newCodexAPI(t.Context(), binary)
	if err != nil {
		t.Fatal(err)
	}
	owned := client.proxy
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-owned.done:
	case <-time.After(2 * time.Second):
		t.Fatal("owned proxy was not reaped")
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("Close stopped an unrelated process", err)
	}
	if _, err := client.threadRead(t.Context(), codexThreadReadParams{ThreadID: "thr-1"}); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatal("closed client accepted a call", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCodexEndpointDescriptorIsPrivateAndExact(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	binary := buildFakeCodexProxy(t)
	cwd := t.TempDir()
	if err := PrepareCodexAPI(dir, "builder", cwd, "surface-id", binary); err != nil {
		t.Fatal(err)
	}
	endpoint, err := readCodexEndpoint(dir, "builder")
	realBinary, _ := filepath.EvalSymlinks(binary)
	if err != nil || endpoint.Binary != realBinary || endpoint.Version != "codex-cli fake-0.172.0" || endpoint.Directory != cwd || endpoint.SurfaceID != "surface-id" {
		t.Fatal(endpoint, err)
	}
	info, err := os.Stat(codexEndpointPath(dir, "builder"))
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("descriptor is not private", info, err)
	}
	if err := PrepareCodexAPI(dir, "builder", cwd, "surface-id", binary); err == nil {
		t.Fatal("descriptor was overwritten")
	}
}
