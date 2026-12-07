package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentflow/internal/coordinator"
	"agentflow/internal/ipc"
	"agentflow/internal/lock"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
	"agentflow/internal/store"
)

func interruptedCodexResult() coordinator.Result {
	return coordinator.Result{Status: "WORKFLOW_ADVANCED", WorkflowCurrent: &loopcore.Cursor{Revision: 1, Phase: loopcore.Executing, DispatchID: "dispatch"}, Dispatch: &store.MessageRecord{Message: store.Message{ID: "dispatch"}, Delivery: store.DeliveryState{Phase: "SENT", Channel: "codex-native-queue:client"}}, Diagnostics: []runtime.Diagnostic{{Code: "CODEX_TURN_INTERRUPTED"}}}
}

func TestCodexInterruptedWaitIsBoundedAndDoesNotMaskOtherFailures(t *testing.T) {
	r := interruptedCodexResult()
	w := codexInterruptedWait{}
	now := time.Now()
	if !w.continueWaiting(r, now) || w.continueWaiting(r, now.Add(31*time.Second)) {
		t.Fatal("interrupted wait is not bounded")
	}
	r.Diagnostics[0].Code = "CODEX_TURN_FAILED"
	if w.continueWaiting(r, now) {
		t.Fatal("masked explicit failure")
	}
	r = interruptedCodexResult()
	r.Dispatch.Delivery.Phase = "SUBMIT_REQUESTED"
	if w.continueWaiting(r, now) {
		t.Fatal("masked unknown submission")
	}
}

func TestWorkflowWaitReconcilesTransientInterruptedTurn(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-wait-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	calls := 0
	server, err := ipc.Listen(filepath.Join(dir, "ipc.sock"), func(_ context.Context, req ipc.Request) (any, error) {
		if req.Method != "workflow" {
			t.Fatal("wait invoked a submission", req.Method)
		}
		calls++
		if calls == 1 {
			return interruptedCodexResult(), nil
		}
		return coordinator.Result{Status: "WORKFLOW_ADVANCED", WorkflowCurrent: &loopcore.Cursor{Revision: 2, Phase: loopcore.Completed}, Diagnostics: []runtime.Diagnostic{}}, nil
	}, ipc.ServerOptions{ValidateActor: func(context.Context, ipc.Actor) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := lock.Acquire(filepath.Join(dir, "coordinator.lock"), lock.Owner{RunID: "run", SocketPath: filepath.Join(dir, "ipc.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Release() })
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background()) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	var out, diagnostic bytes.Buffer
	code := Run([]string{"workflow", "wait", "--run", "run", "--run-dir", dir, "--agent", "main", "--generation", "1", "--revision", "1", "--timeout", "5s", "--json"}, &out, &diagnostic, "test")
	if code != 0 || calls != 2 || diagnostic.Len() != 0 || !strings.Contains(out.String(), "COMPLETED") {
		t.Fatal(code, calls, out.String(), diagnostic.String())
	}
}
