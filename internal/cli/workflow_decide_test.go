package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/coordinator"
	"agentflow/internal/ipc"
	"agentflow/internal/lock"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
)

func TestWorkflowDecideUsesStructuredReplyRoute(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-wd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	server, err := ipc.Listen(filepath.Join(dir, "ipc.sock"), func(_ context.Context, req ipc.Request) (any, error) {
		var params coordinator.Params
		if req.Method != "reply" || req.RequestID != "decision-msg-1" || req.Actor != (ipc.Actor{RunID: "run", AgentID: "main", Generation: 1}) || json.Unmarshal(req.Params, &params) != nil ||
			params.MessageID != "msg-1" || params.Status != "DONE" || params.Workflow == nil || params.Workflow.Revision != 2 || params.Workflow.Kind != "approve" || len(params.Workflow.Accepted) != 2 || !params.Workflow.Accepted[0] || !params.Workflow.Accepted[1] {
			t.Fatalf("unexpected structured decision request: %+v params=%+v", req, params)
		}
		return coordinator.Result{Status: "WORKFLOW_ADVANCED", CapabilityStatus: "PARTIAL", RuntimeCommunication: "UNVERIFIED", Executed: new(bool), Diagnostics: []runtime.Diagnostic{}}, nil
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
	code := Run([]string{"workflow", "decide", "--run", "run", "--run-dir", dir, "--agent", "main", "--generation", "1", "--revision", "2", "--request-id", "decision-msg-1", "--message-id", "msg-1", "--kind", "approve", "--accepted", "true,true", "--json"}, &out, &diagnostic, "test")
	if code != 0 || diagnostic.Len() != 0 || !strings.Contains(out.String(), "WORKFLOW_ADVANCED") {
		t.Fatalf("decide failed: code=%d out=%s err=%s", code, &out, &diagnostic)
	}
}

func TestWorkflowDecideCanRouteLeadRoutedWork(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-wd-route-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	server, err := ipc.Listen(filepath.Join(dir, "ipc.sock"), func(_ context.Context, req ipc.Request) (any, error) {
		var params coordinator.Params
		if req.Method != "reply" || json.Unmarshal(req.Params, &params) != nil || params.MessageID != "lead-dispatch" || params.Status != "DONE" ||
			params.Workflow == nil || params.Workflow.Kind != "dispatch" || params.Workflow.Recipient != "tester" || params.Workflow.Instruction != "Run focused tests" {
			t.Fatalf("unexpected routing decision request: %+v params=%+v", req, params)
		}
		return coordinator.Result{Status: "WORKFLOW_ADVANCED", CapabilityStatus: "PARTIAL", RuntimeCommunication: "UNVERIFIED", Executed: new(bool), Diagnostics: []runtime.Diagnostic{}}, nil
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
	code := Run([]string{"workflow", "decide", "--run", "run", "--run-dir", dir, "--agent", "main", "--generation", "1", "--revision", "4", "--request-id", "decision-route", "--message-id", "lead-dispatch", "--kind", "dispatch", "--recipient", "tester", "--instruction", "Run focused tests", "--json"}, &out, &diagnostic, "test")
	if code != 0 || diagnostic.Len() != 0 || !strings.Contains(out.String(), "WORKFLOW_ADVANCED") {
		t.Fatalf("route decision failed: code=%d out=%s err=%s", code, &out, &diagnostic)
	}
}

func TestManagedWorkflowDecisionResolvesIdentityAndFence(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-simple-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTFLOW_RUN_ID", "run")
	t.Setenv("AGENTFLOW_RUN_DIR", dir)
	t.Setenv("AGENTFLOW_AGENT_ID", "main")
	t.Setenv("AGENTFLOW_GENERATION", "1")
	calls := 0
	server, err := ipc.Listen(filepath.Join(dir, "ipc.sock"), func(_ context.Context, req ipc.Request) (any, error) {
		calls++
		var params coordinator.Params
		if json.Unmarshal(req.Params, &params) != nil || req.Actor != (ipc.Actor{RunID: "run", AgentID: "main", Generation: 1}) {
			t.Fatal(req)
		}
		if calls == 1 {
			if params.Workflow.Kind != "status" {
				t.Fatal(params)
			}
			return coordinator.Result{Status: "WORKFLOW_STATUS", WorkflowCurrent: &loopcore.Cursor{Revision: 4, DispatchID: "lead-current"}}, nil
		}
		if req.Method != "reply" || params.MessageID != "lead-current" || params.Workflow.Revision != 4 || params.Workflow.Recipient != "reviewer" {
			t.Fatal(req, params)
		}
		return coordinator.Result{Status: "WORKFLOW_ADVANCED", Diagnostics: []runtime.Diagnostic{}}, nil
	}, ipc.ServerOptions{ValidateActor: func(context.Context, ipc.Actor) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := lock.Acquire(filepath.Join(dir, "coordinator.lock"), lock.Owner{RunID: "run", SocketPath: filepath.Join(dir, "ipc.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { owner.Release() })
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background()) }()
	t.Cleanup(func() {
		server.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	var out, diagnostic bytes.Buffer
	code := Run([]string{"workflow", "decide", "--kind", "dispatch", "--recipient", "reviewer", "--instruction", "independent review", "--json"}, &out, &diagnostic, "test")
	if code != 0 || calls != 2 || diagnostic.Len() != 0 {
		t.Fatal(code, calls, out.String(), diagnostic.String())
	}
}

func TestManagedWaitReturnsCompactLeadHandoffAndAllowsFullReceipt(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-wait-view-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTFLOW_MANAGED", "1")
	t.Setenv("AGENTFLOW_RUN_ID", "run")
	t.Setenv("AGENTFLOW_RUN_DIR", dir)
	t.Setenv("AGENTFLOW_AGENT_ID", "main")
	t.Setenv("AGENTFLOW_GENERATION", "1")
	c := loopcore.Cursor{Revision: 15, Phase: loopcore.Reviewing, LastAgent: "reviewer", DispatchID: "lead-current", Handoff: &loopcore.Handoff{Summary: "second review finished", Evidence: []string{"review.md"}}}
	calls := 0
	server, err := ipc.Listen(filepath.Join(dir, "ipc.sock"), func(_ context.Context, req ipc.Request) (any, error) {
		calls++
		return coordinator.Result{Status: "WORKFLOW_STATUS", WorkflowCurrent: &c, AwaitingActor: true, Diagnostics: []runtime.Diagnostic{}}, nil
	}, ipc.ServerOptions{ValidateActor: func(context.Context, ipc.Actor) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := lock.Acquire(filepath.Join(dir, "coordinator.lock"), lock.Owner{RunID: "run", SocketPath: filepath.Join(dir, "ipc.sock")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { owner.Release() })
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background()) }()
	t.Cleanup(func() {
		server.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	var out, diagnostic bytes.Buffer
	code := Run([]string{"workflow", "wait", "--json", "--timeout", "2s"}, &out, &diagnostic, "test")
	var view workflowBrief
	if json.Unmarshal(out.Bytes(), &view) != nil || code != 0 || calls != 2 || view.NextAction != "DECIDE_NOW" || view.LatestReport.Summary != "second review finished" {
		t.Fatal(code, calls, out.String(), diagnostic.String())
	}
	out.Reset()
	diagnostic.Reset()
	code = Run([]string{"workflow", "status", "--json", "--brief=false"}, &out, &diagnostic, "test")
	var full coordinator.Result
	if json.Unmarshal(out.Bytes(), &full) != nil || code != 0 || full.WorkflowCurrent.Handoff.Summary != "second review finished" {
		t.Fatal(code, out.String(), diagnostic.String())
	}
}
