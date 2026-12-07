package coordinator

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
	"agentflow/internal/store"
)

// This exercises the production router, database and coordinator reopen with a
// local native-inbox fixture. It makes no provider/model requests.
func TestNativeClaudeCoordinatorReopensWithoutResending(t *testing.T) {
	dir, err := os.MkdirTemp("", "af-cclaude-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cmux := filepath.Join(t.TempDir(), "cmux")
	if out, err := exec.Command("go", "build", "-o", cmux, "../runtime/testdata/cmux").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("CMUX_FAKE_LOG", filepath.Join(dir, "calls.jsonl"))
	t.Setenv("CMUX_FAKE_MODE", "json")
	t.Setenv("CMUX_FAKE_REJECT_AGENT_MESSAGES", "1")
	t.Setenv("CMUX_FAKE_WORKSPACE_REF", "workspace:71")
	t.Setenv("CMUX_FAKE_SURFACE_REF_BY_ID", "1")
	source, err := config.Load("../../examples/native-claude.yaml")
	if err != nil {
		t.Fatal(err)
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
	defer db.Close()
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(t.Context(), store.Run{RunID: "run", ConfigSnapshot: string(raw), ConfigDigest: resolved.Digest}); err != nil {
		t.Fatal(err)
	}
	bindings := []store.SurfaceRegistration{
		{RunID: "run", AgentID: "main", Generation: 1, Tool: "opencode", LaunchID: "launch", WorkspaceID: workflowWorkspace, WorkspaceRef: "workspace:71", SurfaceID: workflowSurface("main"), SurfaceRef: "surface:81", Status: "LAUNCHED", NativeReady: "UNVERIFIED"},
		{RunID: "run", AgentID: "builder", Generation: 1, Tool: "claude", LaunchID: "launch", WorkspaceID: workflowWorkspace, WorkspaceRef: "workspace:71", SurfaceID: workflowSurface("builder"), SurfaceRef: "surface:82", Status: "LAUNCHED", NativeReady: "UNVERIFIED"},
	}
	if err := db.RegisterCMUXSurfaces(t.Context(), bindings); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	command, err := runtime.PrepareClaudeSocket(dir, "builder", resolved.Agents["builder"].Cwd, workflowSurface("builder"), "/agentflow", filepath.Join(dir, "config.resolved.json"), runtime.Command{Binary: "/claude"})
	if err != nil {
		t.Fatal(err)
	}
	session := ""
	for i, arg := range command.Args {
		if arg == "--session-id" {
			session = command.Args[i+1]
		}
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "inbox.sock"))
	if err != nil {
		t.Fatal(err)
	}
	hook := func(event, prompt, final string) error {
		body, _ := json.Marshal(runtime.ClaudeHookInput{Event: event, SessionID: session, Cwd: resolved.Agents["builder"].Cwd, Prompt: prompt, LastAssistant: final})
		return runtime.RecordClaudeHook(dir, "builder", strings.NewReader(string(body)), listener.Addr().String(), "private-test-token")
	}
	if err := hook("SessionStart", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := hook("Stop", "", "READY"); err != nil {
		t.Fatal(err)
	}
	var submissions atomic.Int32
	failures := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			scanner := bufio.NewScanner(conn)
			scanner.Buffer(make([]byte, 4096), 512*1024)
			if !scanner.Scan() {
				_ = conn.Close()
				continue
			}
			var auth struct{ Type, Token string }
			_ = json.Unmarshal(scanner.Bytes(), &auth)
			if auth.Type != "auth" || auth.Token != "private-test-token" {
				_ = conn.Close()
				continue
			}
			if scanner.Scan() {
				var frame struct {
					Type    string
					Message struct{ Content string }
				}
				if err := json.Unmarshal(scanner.Bytes(), &frame); err == nil && frame.Type == "user" {
					submissions.Add(1)
					if err := hook("UserPromptSubmit", frame.Message.Content, ""); err != nil {
						select {
						case failures <- err:
						default:
						}
					}
				}
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done })
	stop := serveCMUXWorkflow(t, dir, cmux)
	start := changeWorkflowRequest(t, workflowRequest(loopcore.Cursor{}, "main", "start"), func(p *Params) { p.Workflow.Task = "Verify native Claude delivery and recovery" })
	r := cmuxWorkflowResult(t, dir, start)
	select {
	case err := <-failures:
		t.Fatal(err)
	default:
	}
	if r.Dispatch == nil || r.Dispatch.Delivery.Phase != "SENT" || submissions.Load() != 1 {
		t.Fatalf("dispatch=%+v diagnostics=%+v calls=%d", r.Dispatch, r.Diagnostics, submissions.Load())
	}
	stop()
	// Rebind an already busy Claude session and collect the delayed final hook.
	stop = serveCMUXWorkflow(t, dir, cmux)
	defer stop()
	if err := hook("Stop", "", `{"kind":"handoff","handoff":{"summary":"implemented","evidence":["native-inbox-fixture"],"next":"done"}}`); err != nil {
		t.Fatal(err)
	}
	r = cmuxDrain(t, dir, *r.WorkflowCurrent)
	if r.WorkflowCurrent == nil || r.WorkflowCurrent.Phase != loopcore.Completed || len(r.Diagnostics) > 0 {
		t.Fatalf("current=%+v diagnostics=%+v", r.WorkflowCurrent, r.Diagnostics)
	}
	cmuxWorkflowResult(t, dir, start) // Exact request replay must not send another prompt.
	if submissions.Load() != 1 || cmuxCalls(t, dir, "message") != 0 || cmuxCalls(t, dir, "inbox") != 0 {
		t.Fatal("reopen/replay resent work or used cmux business messaging")
	}
}
