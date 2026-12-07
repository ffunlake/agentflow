package coordinator

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
	"agentflow/internal/store"
)

func TestNativeCodexWorkflowDoesNotUseCMUXMessages(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-native-codex-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	cmux := filepath.Join(t.TempDir(), "cmux")
	if out, err := exec.Command("go", "build", "-o", cmux, "../runtime/testdata/cmux").CombinedOutput(); err != nil {
		t.Fatalf("build cmux fixture: %v: %s", err, out)
	}
	toolDir := t.TempDir()
	codex := filepath.Join(toolDir, "codex")
	if out, err := exec.Command("go", "build", "-o", codex, "../runtime/testdata/codex-app-server").CombinedOutput(); err != nil {
		t.Fatalf("build Codex fixture: %v: %s", err, out)
	}
	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CMUX_FAKE_LOG", filepath.Join(dir, "cmux-calls.jsonl"))
	t.Setenv("CMUX_FAKE_MODE", "json")
	t.Setenv("CMUX_FAKE_REJECT_AGENT_MESSAGES", "1")
	t.Setenv("CMUX_FAKE_WORKSPACE_REF", "workspace:71")
	t.Setenv("CMUX_FAKE_SURFACE_REF", "surface:82")
	t.Setenv("CMUX_FAKE_CODEX_SURFACE", workflowSurface("builder"))
	t.Setenv("CMUX_FAKE_CODEX_THREAD", "thread-builder")
	t.Setenv("CMUX_FAKE_CODEX_CWD", cwd)
	t.Setenv("CODEX_FAKE_MODE", "workflow")
	t.Setenv("CODEX_FAKE_THREAD", "thread-builder")
	t.Setenv("CODEX_FAKE_CWD", cwd)
	t.Setenv("CODEX_FAKE_LOG", filepath.Join(dir, "codex-rpc.jsonl"))
	t.Setenv("CODEX_FAKE_STATE", filepath.Join(dir, "codex-invocations"))
	t.Setenv("CODEX_FAKE_QUEUE", filepath.Join(dir, "codex-queued-prompt"))
	t.Setenv("CODEX_FAKE_RESULT", `{"kind":"handoff","handoff":{"summary":"implemented","evidence":["native-codex-test"],"next":"lead review"}}`)

	toolOpenCode, toolCodex := "opencode", "codex"
	persistent, permissions := "persistent", "default"
	mainPrompt, workerPrompt := "Coordinate work.", "Implement the assigned task."
	ratio := 0.5
	source := &config.Config{
		Version: 1, Name: "native-codex", Terminal: "cmux", Lead: "main", ContextDir: filepath.Join(dir, "context"),
		Defaults: config.Defaults{Cwd: &cwd, Permissions: &permissions, Session: &persistent},
		Agents: map[string]config.Agent{
			"main":    {Role: "lead", Prompt: &mainPrompt, Tool: &toolOpenCode},
			"builder": {Role: "builder", Prompt: &workerPrompt, Tool: &toolCodex},
		},
		Layout:     &config.Layout{Split: "columns", Ratio: &ratio, Children: []config.Layout{{Agent: "main"}, {Agent: "builder"}}},
		Workflow:   &config.Workflow{Type: config.WorkflowLeadRouted, Workers: []string{"builder"}},
		SourcePath: filepath.Join(dir, "team.yaml"),
	}
	resolved, err := config.Resolve(source, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(resolved)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(t.Context(), store.Run{RunID: "run", ConfigSnapshot: string(raw), ConfigDigest: resolved.Digest}); err != nil {
		t.Fatal(err)
	}
	bindings := []store.SurfaceRegistration{
		{RunID: "run", AgentID: "main", Generation: 1, Tool: "opencode", LaunchID: "launch", WorkspaceID: workflowWorkspace, WorkspaceRef: "workspace:71", SurfaceID: workflowSurface("main"), SurfaceRef: "surface:81", Status: "LAUNCHED", NativeReady: "UNVERIFIED"},
		{RunID: "run", AgentID: "builder", Generation: 1, Tool: "codex", LaunchID: "launch", WorkspaceID: workflowWorkspace, WorkspaceRef: "workspace:71", SurfaceID: workflowSurface("builder"), SurfaceRef: "surface:82", Status: "LAUNCHED", NativeReady: "UNVERIFIED"},
	}
	if err := db.RegisterCMUXSurfaces(t.Context(), bindings); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := runtime.PrepareCodexAPI(dir, "builder", cwd, workflowSurface("builder"), codex); err != nil {
		t.Fatal(err)
	}

	serveCMUXWorkflow(t, dir, cmux)
	if _, err := Call(t.Context(), dir, request("main", "cmux-send", "forbidden", Params{Recipient: "builder", Body: "must not use cmux"})); err == nil {
		t.Fatal("workflow coordinator exposed cmux business messaging")
	}
	start := changeWorkflowRequest(t, workflowRequest(loopcore.Cursor{}, "main", "start"), func(p *Params) {
		p.Workflow.Task = "Implement native messaging"
	})
	r := cmuxWorkflowResult(t, dir, start)
	if !r.AwaitingActor || r.WorkflowCurrent == nil || r.WorkflowCurrent.Revision != 1 {
		t.Fatal("lead did not receive initial routing decision", r)
	}
	dispatch := changeWorkflowRequest(t, workflowRequest(*r.WorkflowCurrent, "main", "dispatch"), func(p *Params) {
		p.Workflow.Recipient = "builder"
		p.Workflow.Instruction = "Implement and return evidence"
	})
	r = cmuxWorkflowResult(t, dir, dispatch)
	if !r.AwaitingActor || r.WorkflowCurrent == nil || r.WorkflowCurrent.Revision != 3 || r.WorkflowCurrent.LastAgent != "builder" || r.WorkflowCurrent.Handoff == nil {
		t.Fatalf("Codex native result did not return to lead: current=%+v dispatch=%+v diagnostics=%+v awaiting=%t", r.WorkflowCurrent, r.Dispatch, r.Diagnostics, r.AwaitingActor)
	}
	complete := workflowRequest(*r.WorkflowCurrent, "main", "complete")
	r = cmuxWorkflowResult(t, dir, complete)
	if r.Workflow == nil || r.Workflow.Cursor.Phase != loopcore.Completed {
		t.Fatalf("lead could not complete native workflow: current=%+v diagnostics=%+v", r.WorkflowCurrent, r.Diagnostics)
	}
	if cmuxCalls(t, dir, "message") != 0 || cmuxCalls(t, dir, "inbox") != 0 {
		t.Fatal("native workflow used cmux business messaging")
	}
	rpc, err := os.ReadFile(filepath.Join(dir, "codex-rpc.jsonl"))
	queued, queueErr := os.ReadFile(filepath.Join(dir, "codex-queued-prompt"))
	if err != nil || queueErr != nil || !strings.Contains(string(rpc), `"thread/items/list"`) || !strings.Contains(string(queued), "Implement and return evidence") {
		t.Fatal("Codex native queue and app-server result reader did not complete the dispatch", err, queueErr, string(rpc), string(queued))
	}
}
