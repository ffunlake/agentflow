package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
	"agentflow/internal/testutil"
)

func orcaPlan(t *testing.T, binary, shape string) (*StartupPlan, OrcaWorkspaceOptions) {
	t.Helper()
	dir := testutil.PrivateDir(t)
	cwd := filepath.Join(dir, "cwd ' $(literal) 中文")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	text, tool := "private prompt $(never-execute)\nsecret", "opencode"
	c := &config.Config{Version: 1, Name: "orca-team", Terminal: "orca", Lead: "zmain", ContextDir: "context", SourcePath: filepath.Join(dir, "team.yaml"),
		Defaults: config.Defaults{Cwd: &cwd, Tool: &tool}, Agents: map[string]config.Agent{}}
	for _, id := range []string{"zmain", "abuilder", "reviewer"} {
		c.Agents[id] = config.Agent{Role: "role " + id, Prompt: &text}
	}
	c.Layout = &config.Layout{Split: "columns", Children: []config.Layout{{Agent: "zmain"}, {Split: "rows", Children: []config.Layout{{Agent: "abuilder"}, {Agent: "reviewer"}}}}}
	if shape != "nested" {
		delete(c.Agents, "reviewer")
		c.Layout = &config.Layout{Split: shape, Children: []config.Layout{{Agent: "zmain"}, {Agent: "abuilder"}}}
	}
	r, err := config.Resolve(c, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(r, Options{WrapperBinary: binary, SnapshotPath: filepath.Join(dir, "config.resolved.json")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSnapshot(plan, "orca-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteSnapshot(plan.SnapshotPath, s); err != nil {
		t.Fatal(err)
	}
	return plan, OrcaWorkspaceOptions{Binary: binary, ToolBinaries: map[string]string{"opencode": binary}}
}

func TestOrcaNestedLayoutBindsVisualRolesToExplicitHandles(t *testing.T) {
	binary := testutil.BuildOrca(t, "./testdata/orca")
	for _, shape := range []string{"columns", "rows", "nested"} {
		t.Run(shape, func(t *testing.T) {
			plan, o := orcaPlan(t, binary, shape)
			log := testutil.OrcaEnvironment(t, filepath.Dir(plan.SnapshotPath), plan.Seats[0].Cwd)
			steps, err := BuildOrcaWorkspacePlan(plan, o)
			if err != nil {
				t.Fatal(err)
			}
			if steps[0].AgentID != "zmain" || steps[1].AgentID != "abuilder" || steps[1].Source != "zmain" {
				t.Fatal(steps)
			}
			if shape == "nested" && (steps[2].Source != "abuilder" || steps[2].Direction != "vertical") {
				t.Fatal(steps)
			}
			launch, err := LaunchOrcaWorkspace(t.Context(), plan, o)
			if err != nil {
				t.Fatal(err)
			}
			if !launch.Attempted || len(launch.Surfaces) != len(plan.Seats) || launch.TabID != "tab-one" {
				t.Fatal(launch)
			}
			for i, s := range launch.Surfaces {
				if s.AgentID != steps[i].AgentID || s.Handle == "" || s.IncarnationID == "" {
					t.Fatal(launch)
				}
			}
			body, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(string(body), `"create"`) != 1 || strings.Count(string(body), `"split"`) != len(plan.Seats)-1 || strings.Contains(string(body), "private prompt") || strings.Contains(string(body), "secret") {
				t.Fatal(string(body))
			}
			for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
				var args []string
				if json.Unmarshal([]byte(line), &args) != nil {
					t.Fatal(line)
				}
				if args[0] == "terminal" && args[1] != "create" && !strings.Contains(line, `"--terminal"`) {
					t.Fatal("implicit active target", line)
				}
			}
		})
	}
}

func TestOrcaLaunchRejectsUnverifiedCLIAndKeepsPartialEvidence(t *testing.T) {
	binary := testutil.BuildOrca(t, "./testdata/orca")
	for _, mode := range []string{"fail-split", "duplicate", "wrong-workspace", "remote", "unknown-host", "bad-json", "error-envelope", "large"} {
		t.Run(mode, func(t *testing.T) {
			plan, o := orcaPlan(t, binary, "nested")
			testutil.OrcaEnvironment(t, filepath.Dir(plan.SnapshotPath), plan.Seats[0].Cwd)
			t.Setenv("ORCA_FAKE_MODE", mode)
			launch, err := LaunchOrcaWorkspace(t.Context(), plan, o)
			if err == nil {
				t.Fatal("accepted", mode, launch)
			}
			if mode == "fail-split" && (!launch.Attempted || len(launch.Surfaces) != 1) {
				t.Fatal("lost partial creation", launch)
			}
		})
	}
}

func TestOrcaOpenCodeDispatchFreshSessionsAndResults(t *testing.T) {
	binary := testutil.BuildOrca(t, "./testdata/orca")
	plan, o := orcaPlan(t, binary, "columns")
	dir, cwd := filepath.Dir(plan.SnapshotPath), plan.Seats[0].Cwd
	testutil.OrcaEnvironment(t, dir, cwd)
	launch, err := LaunchOrcaWorkspace(t.Context(), plan, o)
	if err != nil {
		t.Fatal(err)
	}
	surface := launch.Surfaces[1]
	f := testutil.StartOpenCode(t, dir, "abuilder", cwd, surface.Handle, false)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(t.Context(), store.Run{RunID: "orca-test", ConfigSnapshot: "{}", ConfigDigest: "digest"}); err != nil {
		t.Fatal(err)
	}
	binding := store.SurfaceRegistration{Terminal: "orca", RunID: "orca-test", AgentID: "abuilder", Generation: 1, Tool: "opencode", LaunchID: "launch", WorkspaceID: launch.WorktreeID, WorkspaceRef: launch.WorktreeID, SurfaceID: surface.Handle, SurfaceRef: surface.Handle, Status: "LAUNCHED", NativeReady: "UNVERIFIED"}
	if err := db.RegisterCMUXSurfaces(t.Context(), []store.SurfaceRegistration{binding}); err != nil {
		t.Fatal(err)
	}
	holder, err := NewCMUXTransport(db, binary)
	if err != nil {
		t.Fatal(err)
	}
	view := &OrcaOpenCodeView{Binary: binary, Launch: launch}
	resolved := plan.Config
	resolved.Workflow = &config.Workflow{}
	a, err := newVisibleOpenCode(t.Context(), holder, view, dir, resolved, "abuilder")
	if err != nil {
		t.Fatal(err)
	}
	s := SeatSnapshot{RunID: "orca-test", AgentID: "abuilder", Generation: 1, Tool: "opencode", Status: Ready, Native: NativeBinding{SessionID: a.seats["abuilder"].session, WorkspaceID: launch.WorktreeID, SurfaceID: surface.Handle}}
	body, _ := json.Marshal(loopcore.Intent{Revision: 1, Recipient: "abuilder", Purpose: "execute", Instruction: "build", Acceptance: []string{"tests pass"}, HandoffRequired: true})
	m := store.Message{RunID: s.RunID, ID: "dispatch-one", Sender: "zmain", SenderGeneration: 1, Recipient: s.AgentID, Kind: "assign", Body: string(body)}
	if sub, err := a.Submit(t.Context(), s, m); err != nil || !sub.Accepted {
		t.Fatal(sub, err)
	}
	if _, event, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{Revision: 1, DispatchID: m.ID}); err != nil || event.Kind != "handoff" {
		t.Fatal(event, err)
	}
	if f.Prompts != 1 || f.Sessions != 1 {
		t.Fatal(f.Prompts, f.Sessions)
	}
	if _, err := a.Submit(t.Context(), s, m); err == nil {
		t.Fatal("replayed dispatch")
	}
	for _, mode := range []string{"stale", "runtime-changed", "closed", "remote", "wrong-workspace"} {
		t.Setenv("ORCA_FAKE_MODE", mode)
		if _, err := a.Inspect(t.Context(), s); err == nil {
			t.Fatal("accepted changed binding", mode)
		}
	}
	t.Setenv("ORCA_FAKE_MODE", "screen-stream")
	if err := a.verifyVisible(t.Context(), a.seats[s.AgentID]); err == nil {
		t.Fatal("stream fallback accepted as screen")
	}
	m.ID = "dispatch-hidden"
	if _, err := a.Submit(t.Context(), s, m); err == nil || f.Prompts != 1 {
		t.Fatal("hidden session received another prompt", err, f.Prompts)
	}
	t.Setenv("ORCA_FAKE_MODE", "")
	native, err := a.Reset(context.Background(), ResetRequest{Previous: s, Generation: 2})
	if err != nil || native.SessionID == s.Native.SessionID || f.Sessions != 2 {
		t.Fatal(native, err, f.Sessions)
	}
}

func TestOrcaRejectsCodexWorkflowRecipientsBeforeLaunch(t *testing.T) {
	r := &config.Resolved{Terminal: "orca", Lead: "main", Agents: map[string]config.ResolvedAgent{"builder": {Tool: "codex", Session: "persistent"}}, Workflow: &config.Workflow{Type: config.WorkflowLeadRouted, Workers: []string{"builder"}}}
	_, err := NativeWorkflowRecipients(r)
	var public *store.MessagingError
	if !errors.As(err, &public) || public.Code != "ORCA_NATIVE_ADAPTER_UNAVAILABLE" {
		t.Fatal(err)
	}
}
