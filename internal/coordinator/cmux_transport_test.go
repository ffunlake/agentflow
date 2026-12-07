package coordinator

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/ipc"
	"agentflow/internal/runtime"
)

func TestCMUXTransportRejectsSnapshotWhoseWorkflowWasRemoved(t *testing.T) {
	dir, binary, _ := cmuxWorkflowFixture(t, "../../examples/team.yaml")
	db, err := sql.Open("sqlite", filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE runs SET config_snapshot=json_remove(config_snapshot,'$.workflow')`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if c, err := OpenCMUXTransport(t.Context(), dir, "run", binary); err == nil || c != nil {
		t.Fatal("corrupted workflow snapshot entered legacy cmux mode", c, err)
	}
}

func TestOpenCodeWorkflowAllowsLeadToApproveWorkerSteps(t *testing.T) {
	loaded, err := config.Load(filepath.Join("..", "..", "examples", "approval.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.Resolve(loaded, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for id, agent := range resolved.Agents {
		if id != resolved.Lead {
			agent.Tool, agent.Session = "opencode", "persistent"
			resolved.Agents[id] = agent
		}
	}
	recipients, err := runtime.NativeWorkflowRecipients(resolved)
	if err != nil || len(recipients["opencode"]) == 0 {
		t.Fatal("OpenCode workers with the Codex lead as approver should use the OpenCode TUI adapter")
	}
}

func TestLeadRoutedOpenCodeWorkerPoolUsesTUIAdapter(t *testing.T) {
	loaded, err := config.Load(filepath.Join("..", "..", "examples", "lead-routed.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.Resolve(loaded, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	recipients, err := runtime.NativeWorkflowRecipients(resolved)
	if err != nil || len(recipients["opencode"]) != 2 {
		t.Fatal("lead-routed OpenCode worker pool should use the registered TUI adapter")
	}
	worker := resolved.Agents["builder"]
	worker.Tool = "codex"
	resolved.Agents["builder"] = worker
	recipients, err = runtime.NativeWorkflowRecipients(resolved)
	if err != nil || len(recipients["codex"]) != 1 || len(recipients["opencode"]) != 1 {
		t.Fatal("mixed lead-routed workers should use provider-native adapters", recipients, err)
	}
}

func TestCMUXTransportRequiresLauncherRegistrationAndCleansLock(t *testing.T) {
	dir := fixture(t)
	if c, err := OpenCMUXTransport(t.Context(), dir, "run", "/unused/cmux"); err == nil || c != nil {
		t.Fatal("accepted non-cmux run", c, err)
	}
	for _, name := range []string{"coordinator.lock", "ipc.sock"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("leaked startup resource", name, err)
		}
	}
}

func TestCMUXTransportParamsRejectCallerNativeTarget(t *testing.T) {
	for _, raw := range []string{`{"surface":"surface:1"}`, `{"workspace":"workspace:1"}`, `{"recipient":"builder","body":"x","body":"y"}`, `{"actor":{}}`, `{"recipient_generation":null}`} {
		req := request("main", "cmux-send", "request", Params{})
		req.Params = []byte(raw)
		_, err := cmuxHandler(nil, nil)(t.Context(), req)
		var public *ipc.Error
		if !errors.As(err, &public) || public.Code != ipc.InvalidRequest {
			t.Fatal(raw, err)
		}
	}
	req := request("main", "cmux-inbox", "request", Params{Recipient: "builder"})
	if _, err := cmuxHandler(nil, nil)(t.Context(), req); err == nil {
		t.Fatal("inbox accepted caller-selected target")
	}
}
