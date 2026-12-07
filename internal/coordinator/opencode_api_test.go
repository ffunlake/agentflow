package coordinator

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentflow/internal/loopcore"
	"agentflow/internal/testutil"
)

func TestOpenCodeAPICoordinatorReopensBusyFreshReviewer(t *testing.T) {
	dir, binary, _ := cmuxWorkflowFixture(t, "../../examples/team.yaml", "fresh")
	cwd, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CMUX_FAKE_API_DIR", dir)
	t.Setenv("CMUX_FAKE_CWD", cwd)
	t.Setenv("CMUX_FAKE_WORKSPACE_REF", "workspace:71")
	t.Setenv("CMUX_FAKE_SURFACE_REF_BY_ID", "1")
	builder := testutil.StartOpenCode(t, dir, "builder", cwd, workflowSurface("builder"), false)
	reviewer := testutil.StartOpenCode(t, dir, "reviewer", cwd, workflowSurface("reviewer"), false)
	reviewer.Gate = filepath.Join(dir, "review-ready")
	open := func() func() {
		c, err := OpenCMUXTransport(t.Context(), dir, "run", binary)
		if err != nil {
			t.Fatal(err)
		}
		c.AutomateWorkflows()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Serve(ctx) }()
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	stop := open()
	cmuxWorkflowResult(t, dir, workflowRequest(loopcore.Cursor{}, "main", "start"))
	wait := func(done func(Result) bool) Result {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			r := cmuxWorkflowResult(t, dir, request("main", "workflow", "status", Params{Workflow: &WorkflowParams{Kind: "status"}}))
			if len(r.Diagnostics) > 0 {
				t.Fatal(r.Diagnostics)
			}
			if done(r) {
				return r
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("API coordinator did not progress")
		return Result{}
	}
	wait(func(r Result) bool {
		return r.WorkflowCurrent.Phase == loopcore.Reviewing && r.Dispatch != nil && r.Dispatch.Delivery.Phase == "SENT"
	})
	stop()
	// Reopen must accept the current generation's busy binding and collect the
	// already accepted message, without a new session or another prompt.
	stop = open()
	defer stop()
	if err := os.WriteFile(reviewer.Gate, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	r := wait(func(r Result) bool { return r.WorkflowCurrent.Phase == loopcore.Completed })
	if r.WorkflowCurrent.Revision != 3 || builder.Prompts != 1 || reviewer.Prompts != 1 || reviewer.Sessions != 2 {
		t.Fatal(r.WorkflowCurrent, builder.Prompts, reviewer.Prompts, reviewer.Sessions)
	}
}

func TestOpenCodeAPILostSubmitResponseAutomaticallyReconciles(t *testing.T) {
	dir, binary, _ := cmuxWorkflowFixture(t, "../../examples/team.yaml")
	cwd, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CMUX_FAKE_API_DIR", dir)
	t.Setenv("CMUX_FAKE_CWD", cwd)
	t.Setenv("CMUX_FAKE_WORKSPACE_REF", "workspace:71")
	t.Setenv("CMUX_FAKE_SURFACE_REF_BY_ID", "1")
	builder := testutil.StartOpenCode(t, dir, "builder", cwd, workflowSurface("builder"), false)
	builder.LoseResponse = true
	testutil.StartOpenCode(t, dir, "reviewer", cwd, workflowSurface("reviewer"), false)
	serveCMUXWorkflow(t, dir, binary)
	r := cmuxWorkflowResult(t, dir, workflowRequest(loopcore.Cursor{}, "main", "start"))
	if len(r.Diagnostics) != 0 || r.WorkflowCurrent.Phase != loopcore.Completed || builder.Prompts != 1 {
		t.Fatal(r, builder.Prompts)
	}
}
