package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

func claudeSocketFixture(t *testing.T, admit ...bool) (*CMUXClaude, ClaudeEndpoint, SeatSnapshot, store.Message, <-chan map[string]any) {
	t.Helper()
	dir, err := os.MkdirTemp("", "af-cc-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "inbox.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cwd := t.TempDir()
	surface := "30000000-0000-0000-0000-000000000002"
	launch := ClaudeLaunch{SessionID: "00000000-0000-4000-8000-000000000001", Directory: cwd, SurfaceID: surface}
	if err := writePrivateJSON(claudePath(dir, "builder", "launch"), launch, true); err != nil {
		t.Fatal(err)
	}
	hook := func(event, prompt, answer string) {
		t.Helper()
		body, _ := json.Marshal(ClaudeHookInput{Event: event, SessionID: launch.SessionID, Cwd: cwd, Prompt: prompt, LastAssistant: answer})
		if err := RecordClaudeHook(dir, "builder", strings.NewReader(string(body)), listener.Addr().String(), "private-token"); err != nil {
			t.Fatal(event, err)
		}
	}
	hook("SessionStart", "", "")
	hook("UserPromptSubmit", "startup", "")
	hook("Stop", "", "READY")
	var endpoint ClaudeEndpoint
	if err := readClaudeJSON(claudePath(dir, "builder", "endpoint"), &endpoint); err != nil {
		t.Fatal(err)
	}
	cmux := filepath.Join(dir, "cmux")
	if err := os.WriteFile(cmux, []byte("#!/bin/sh\nif [ \"$1\" = agent ]; then exit 99; fi\nprintf '%s\\n' '{\"surface_ref\":\"surface:2\",\"workspace_ref\":\"workspace:1\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a := &CMUXClaude{transport: &CMUXTransport{binary: cmux}, dir: dir, config: &config.Resolved{Agents: map[string]config.ResolvedAgent{"builder": {Tool: "claude", Cwd: cwd, Prompt: "Work"}}}, seats: map[string]store.SurfaceRegistration{"builder": {SurfaceID: surface, SurfaceRef: "surface:2", WorkspaceID: "ws", WorkspaceRef: "workspace:1", Tool: "claude"}}}
	seat := SeatSnapshot{RunID: "run", AgentID: "builder", Generation: 1, Tool: "claude", Status: Ready, Native: NativeBinding{SessionID: launch.SessionID, SurfaceID: surface, WorkspaceID: "ws"}}
	message := store.Message{RunID: "run", ID: "dispatch-1", Recipient: "builder", Kind: "assign", Body: `{"purpose":"work","instruction":"do task"}`}
	frames := make(chan map[string]any, 2)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 4096), 512*1024)
		for scanner.Scan() {
			var frame map[string]any
			if json.Unmarshal(scanner.Bytes(), &frame) == nil {
				if frame["type"] == "user" && (len(admit) == 0 || admit[0]) {
					text := frame["message"].(map[string]any)["content"].(string)
					body, _ := json.Marshal(ClaudeHookInput{Event: "UserPromptSubmit", SessionID: launch.SessionID, Cwd: cwd, Prompt: text})
					if err := RecordClaudeHook(dir, "builder", strings.NewReader(string(body)), endpoint.Socket, endpoint.Token); err != nil {
						t.Errorf("input hook: %v", err)
					}
				}
				frames <- frame
			}
		}
		close(frames)
	}()
	return a, endpoint, seat, message, frames
}

func recordTestClaudeHook(t *testing.T, a *CMUXClaude, e ClaudeEndpoint, event, prompt, answer string) {
	t.Helper()
	body, _ := json.Marshal(ClaudeHookInput{Event: event, SessionID: e.SessionID, Cwd: e.Directory, Prompt: prompt, LastAssistant: answer})
	if err := RecordClaudeHook(a.dir, "builder", strings.NewReader(string(body)), e.Socket, e.Token); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeSocketDispatchAndCorrelatedResult(t *testing.T) {
	a, e, s, m, frames := claudeSocketFixture(t)
	submission, err := a.Submit(t.Context(), s, m)
	if err != nil || submission.Channel != "claude-native-socket" {
		t.Fatal(submission, err)
	}
	var frame map[string]any
	for i := 0; i < 2; i++ {
		select {
		case frame = <-frames:
		case <-time.After(2 * time.Second):
			t.Fatal("no native socket frame")
		}
		if i == 0 && frame["token"] != "private-token" {
			t.Fatal("missing native auth")
		}
	}
	if frame["type"] != "user" || frame["msgV"] != float64(1) || frame["session_id"] != e.SessionID {
		t.Fatal(frame)
	}
	text := frame["message"].(map[string]any)["content"].(string)
	if !strings.HasPrefix(text, "AgentFlow dispatch ID: dispatch-1\n") {
		t.Fatal("dispatch marker absent")
	}
	if _, err := a.Submit(t.Context(), s, m); err == nil {
		t.Fatal("duplicate dispatch was sent")
	}
	if _, _, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{DispatchID: m.ID}); err != ErrWorkflowPending {
		t.Fatal(err)
	}
	recordTestClaudeHook(t, a, e, "UserPromptSubmit", text, "")
	resolved, err := a.ResolveSubmission(t.Context(), s, m)
	if err != nil || !resolved.Accepted {
		t.Fatal(resolved, err)
	}
	final := `{"kind":"handoff","handoff":{"summary":"done","evidence":["verified"],"next":"review"}}`
	recordTestClaudeHook(t, a, e, "Stop", "", final)
	reply, event, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{Revision: 3, DispatchID: m.ID})
	if err != nil || reply.Body != final || event.Kind != "handoff" {
		t.Fatal(reply, event, err)
	}
}

func TestClaudeSocketUnrelatedInputAndFailedTurnCannotCompleteDispatch(t *testing.T) {
	a, e, s, m, _ := claudeSocketFixture(t)
	if _, err := a.Submit(t.Context(), s, m); err != nil {
		t.Fatal(err)
	}
	recordTestClaudeHook(t, a, e, "UserPromptSubmit", "unrelated user input", "")
	recordTestClaudeHook(t, a, e, "Stop", "", `{"kind":"complete"}`)
	if _, _, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{DispatchID: m.ID}); err != ErrWorkflowPending {
		t.Fatal("unrelated final completed dispatch", err)
	}
	recordTestClaudeHook(t, a, e, "UserPromptSubmit", "AgentFlow dispatch ID: "+m.ID+"\nbody", "")
	recordTestClaudeHook(t, a, e, "StopFailure", "", "")
	if _, _, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{DispatchID: m.ID}); err == nil || !strings.Contains(err.Error(), "CLAUDE_TURN_FAILED") {
		t.Fatal(err)
	}
}

func TestClaudeHookRejectsWrongSessionAndIgnoresSubagent(t *testing.T) {
	a, e, _, _, _ := claudeSocketFixture(t)
	body, _ := json.Marshal(ClaudeHookInput{Event: "Stop", SessionID: newClaudeUUID(), Cwd: e.Directory, LastAssistant: "spoof"})
	if err := RecordClaudeHook(a.dir, "builder", strings.NewReader(string(body)), e.Socket, e.Token); err == nil {
		t.Fatal("accepted wrong session")
	}
	body, _ = json.Marshal(ClaudeHookInput{Event: "Stop", SessionID: e.SessionID, Cwd: e.Directory, AgentID: "subagent", LastAssistant: "spoof"})
	if err := RecordClaudeHook(a.dir, "builder", strings.NewReader(string(body)), e.Socket, e.Token); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeSocketClosedAndBusyInputsDoNotSubmit(t *testing.T) {
	a, e, s, m, _ := claudeSocketFixture(t)
	e.Busy = true
	if err := writePrivateJSON(claudePath(a.dir, "builder", "endpoint"), e, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Submit(context.Background(), s, m); err == nil {
		t.Fatal("submitted busy Claude")
	}
	if _, err := os.Stat(claudeResultPath(a.dir, m.ID)); !os.IsNotExist(err) {
		t.Fatal("busy input created native intent")
	}
	e.Busy = false
	e.Closed = true
	if err := writePrivateJSON(claudePath(a.dir, "builder", "endpoint"), e, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Inspect(t.Context(), s); err == nil {
		t.Fatal("accepted closed Claude session")
	}
}

func TestPrepareClaudeSocketUsesPrivateHooksWithoutChangingPermissions(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	c, err := PrepareClaudeSocket(dir, "builder", "/project", "surface", "/agentflow", "/run/config.json", Command{Binary: "/claude", Args: []string{"--bare", "--strict-mcp-config", "--setting-sources", "", "--", "startup"}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(c.Args, " ")
	if strings.Contains(joined, "--bare") || strings.Contains(joined, "--dangerously-skip-permissions") || !strings.Contains(joined, "--session-id") {
		t.Fatal(c)
	}
	var settings map[string]any
	if err := readClaudeJSON(claudePath(dir, "builder", "settings"), &settings); err != nil {
		t.Fatal(err)
	}
	if settings["crossSessionInbound"] != "accept" || len(settings["hooks"].(map[string]any)) != 5 {
		t.Fatal(settings)
	}
}

func TestClaudeSocketWrittenWithoutInputHookRemainsUnknown(t *testing.T) {
	a, e, s, m, frames := claudeSocketFixture(t, false)
	if _, err := a.Submit(t.Context(), s, m); err == nil || !strings.Contains(err.Error(), "CLAUDE_SUBMIT_UNKNOWN") {
		t.Fatal("socket write was treated as admission", err)
	}
	for range frames {
	} // The fake receiver accepted bytes, without admitting input.
	reopened := &CMUXClaude{transport: a.transport, dir: a.dir, config: a.config, seats: a.seats}
	if _, err := reopened.ResolveSubmission(t.Context(), s, m); err == nil {
		t.Fatal("reopen invented an input receipt")
	}
	if _, err := reopened.Submit(t.Context(), s, m); err == nil {
		t.Fatal("unknown dispatch was resent")
	}
	recordTestClaudeHook(t, a, e, "UserPromptSubmit", "AgentFlow dispatch ID: "+m.ID+"\nbody", "")
	if submission, err := reopened.ResolveSubmission(t.Context(), s, m); err != nil || !submission.Accepted {
		t.Fatal("delayed admission was not reconciled", submission, err)
	}
	s.Generation++
	if _, err := reopened.ResolveSubmission(t.Context(), s, m); err == nil {
		t.Fatal("old-generation receipt was reused")
	}
}

func TestClaudeTerminalReceiptSurvivesRepeatedAndConcurrentHooks(t *testing.T) {
	for _, event := range []string{"Stop", "StopFailure"} {
		t.Run(event, func(t *testing.T) {
			a, e, s, m, _ := claudeSocketFixture(t)
			if _, err := a.Submit(t.Context(), s, m); err != nil {
				t.Fatal(err)
			}
			final := `{"kind":"handoff","handoff":{"summary":"done","evidence":["check"],"next":"review"}}`
			recordTestClaudeHook(t, a, e, event, "", final)
			before, err := os.ReadFile(claudeResultPath(a.dir, m.ID))
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					body, _ := json.Marshal(ClaudeHookInput{Event: "UserPromptSubmit", SessionID: e.SessionID, Cwd: e.Directory, Prompt: "AgentFlow dispatch ID: " + m.ID + "\nrepeat"})
					if err := RecordClaudeHook(a.dir, "builder", strings.NewReader(string(body)), e.Socket, e.Token); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			recordTestClaudeHook(t, a, e, "Stop", "", `{"kind":"complete"}`)
			after, err := os.ReadFile(claudeResultPath(a.dir, m.ID))
			if err != nil || string(before) != string(after) {
				t.Fatal("terminal receipt overwritten", err)
			}
		})
	}
}

func TestClaudeSocketInvalidFinalCannotAdvance(t *testing.T) {
	a, e, s, m, _ := claudeSocketFixture(t)
	if _, err := a.Submit(t.Context(), s, m); err != nil {
		t.Fatal(err)
	}
	recordTestClaudeHook(t, a, e, "Stop", "", "done; all good")
	if _, _, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{DispatchID: m.ID}); err == nil || !strings.Contains(err.Error(), "WORKFLOW_RESULT_INVALID") {
		t.Fatal(err)
	}
}

func TestClaudeSeatLockHonorsCancellation(t *testing.T) {
	a, _, _, _, _ := claudeSocketFixture(t)
	unlock, err := lockClaudeSeat(t.Context(), a.dir, "builder")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if release, err := lockClaudeSeat(ctx, a.dir, "builder"); err == nil {
		release()
		t.Fatal("concurrent writer acquired seat lock")
	}
}
