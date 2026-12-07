package coordinator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
	"agentflow/internal/store"
	"agentflow/internal/testutil"
)

func orcaUpFixture(t *testing.T, workflow bool) (*runtime.StartupPlan, UpOptions, string) {
	t.Helper()
	binary := testutil.BuildOrca(t, "../runtime/testdata/orca")
	dir := testutil.PrivateDir(t)
	cwd := testutil.PrivateDir(t)
	log := testutil.OrcaEnvironment(t, dir, cwd)
	source, err := config.Load("../../examples/team.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source.Terminal = "orca"
	source.Defaults.Cwd = &cwd
	source.ContextDir = filepath.Join(dir, "context")
	if !workflow {
		source.Workflow = nil
	}
	r, err := config.Resolve(source, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := runtime.Compile(r, runtime.Options{WrapperBinary: binary, SnapshotPath: filepath.Join(dir, "config.resolved.json")})
	if err != nil {
		t.Fatal(err)
	}
	return plan, UpOptions{RunID: "run", RunDir: dir, Orca: &runtime.OrcaWorkspaceOptions{Binary: binary, ToolBinaries: map[string]string{"opencode": binary, "codex": binary}}}, log
}

func TestOrcaUpPersistsRolesAndNeverReplaysPartialCreation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "partial"}[fail], func(t *testing.T) {
			plan, o, log := orcaUpFixture(t, false)
			if fail {
				t.Setenv("ORCA_FAKE_MODE", "fail-split")
			}
			_, r, err := Up(t.Context(), plan, o)
			if (err != nil) != fail || r.Orca == nil || r.CMUX != nil || !r.Orca.Attempted {
				t.Fatal(r, err)
			}
			if !fail && (r.Status != "LAUNCHED" || r.Registration != "SURFACE_REGISTERED") {
				t.Fatal(r)
			}
			db, err := store.OpenExisting(filepath.Join(o.RunDir, "state.db"), false)
			if err != nil {
				t.Fatal(err)
			}
			bindings, err := db.CMUXRegistrations(t.Context(), o.RunID)
			_ = db.Close()
			if err != nil || len(bindings) != len(plan.Seats) {
				t.Fatal(bindings, err)
			}
			for _, b := range bindings {
				if b.Terminal != "orca" || (!fail && (b.SurfaceID == "" || b.WorkspaceID != r.Orca.WorktreeID)) || (fail && b.Status != "UNVERIFIED") {
					t.Fatal(b)
				}
			}
			before, _ := os.ReadFile(log)
			t.Setenv("ORCA_FAKE_MODE", "")
			_, again, err := Up(t.Context(), plan, o)
			if err == nil || len(again.Diagnostics) == 0 || again.Diagnostics[0].Code != "UP_ALREADY_ATTEMPTED" {
				t.Fatal(again, err)
			}
			after, _ := os.ReadFile(log)
			if strings.Count(string(before), `"create"`) != strings.Count(string(after), `"create"`) {
				t.Fatal("replayed terminal creation")
			}
		})
	}
}

func TestOrcaNativeWorkflowCompletesAndReopensSameSessions(t *testing.T) {
	plan, o, log := orcaUpFixture(t, true)
	_, started, err := Up(t.Context(), plan, o)
	if err != nil {
		t.Fatal(started, err)
	}
	workers := map[string]*testutil.OpenCode{}
	for _, s := range started.Orca.Surfaces {
		if s.AgentID != plan.Run.Lead {
			workers[s.AgentID] = testutil.StartOpenCode(t, o.RunDir, s.AgentID, plan.Config.Agents[s.AgentID].Cwd, s.Handle, false)
		}
	}
	open := func() (*Coordinator, func()) {
		c, err := OpenOrcaTransport(t.Context(), o.RunDir, o.RunID, o.Orca.Binary)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Serve(ctx) }()
		return c, func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("coordinator did not stop")
			}
		}
	}
	_, stop := open()
	r := cmuxWorkflowResult(t, o.RunDir, workflowRequest(loopcore.Cursor{}, "main", "start"))
	if len(r.Diagnostics) != 0 || r.WorkflowCurrent.Phase != loopcore.Completed {
		t.Fatal(r)
	}
	stop()
	before, _ := os.ReadFile(log)
	_, stop = open()
	defer stop()
	r = cmuxWorkflowResult(t, o.RunDir, request("main", "workflow", "status", Params{Workflow: &WorkflowParams{Kind: "status"}}))
	if r.WorkflowCurrent.Phase != loopcore.Completed {
		t.Fatal(r)
	}
	after, _ := os.ReadFile(log)
	if strings.Count(string(before), `"create"`) != strings.Count(string(after), `"create"`) || strings.Count(string(before), `"split"`) != strings.Count(string(after), `"split"`) {
		t.Fatal("reopen created new panes")
	}
	for id, f := range workers {
		if f.Sessions != 1 || f.Prompts != 1 {
			t.Fatal("reopen repeated native work", id, f.Sessions, f.Prompts)
		}
	}
	var saved UpResult
	body, err := os.ReadFile(filepath.Join(o.RunDir, "orca.launch.json"))
	if err != nil || json.Unmarshal(body, &saved) != nil || saved.Orca == nil {
		t.Fatal(err, string(body))
	}
}
