package runtime

import (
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

const workflowWorkspaceID = "10000000-0000-0000-0000-000000000071"

func apiAdapterFixture(t *testing.T) (*CMUXOpenCode, *testutil.OpenCode, SeatSnapshot, store.Message) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	binding := store.SurfaceRegistration{RunID: "run", AgentID: "builder", Generation: 1, Tool: "opencode", LaunchID: "launch", WorkspaceID: workflowWorkspaceID, WorkspaceRef: "workspace:71", SurfaceID: "30000000-0000-0000-0000-000000000002", SurfaceRef: "surface:81", Status: "LAUNCHED", NativeReady: "UNVERIFIED"}
	f := testutil.StartOpenCode(t, dir, "builder", cwd, binding.SurfaceID, false)
	t.Setenv("CMUX_FAKE_API_DIR", dir)
	t.Setenv("CMUX_FAKE_CWD", cwd)
	t.Setenv("CMUX_FAKE_SURFACE_REF", "surface:81")
	t.Setenv("CMUX_FAKE_WORKSPACE_REF", "workspace:71")
	role := config.ResolvedAgent{Tool: "opencode", Cwd: cwd, Role: "developer", Prompt: "build", Permissions: "full", Session: "persistent"}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(t.Context(), store.Run{RunID: "run", ConfigSnapshot: "{}", ConfigDigest: "digest"}); err != nil {
		t.Fatal(err)
	}
	if err := db.RegisterCMUXSurfaces(t.Context(), []store.SurfaceRegistration{binding}); err != nil {
		t.Fatal(err)
	}
	tr, err := NewCMUXTransport(db, buildFakeCMUX(t))
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewCMUXOpenCode(t.Context(), tr, dir, &config.Resolved{Agents: map[string]config.ResolvedAgent{"builder": role}, Workflow: &config.Workflow{}})
	if err != nil {
		t.Fatal(err)
	}
	s := SeatSnapshot{RunID: "run", AgentID: "builder", Generation: 1, Tool: "opencode", Status: Ready, Native: NativeBinding{SessionID: a.seats["builder"].session, WorkspaceID: binding.WorkspaceID, SurfaceID: binding.SurfaceID}}
	body, _ := json.Marshal(loopcore.Intent{Revision: 1, Recipient: "builder", Purpose: "execute", Instruction: "build", Acceptance: []string{"tests pass"}, HandoffRequired: true})
	return a, f, s, store.Message{RunID: "run", ID: "message-one", Sender: "main", SenderGeneration: 1, Recipient: "builder", Kind: "assign", Body: string(body)}
}

func TestCMUXOpenCodeAPIUsesVisibleSessionAndCorrelatedResult(t *testing.T) {
	a, f, s, m := apiAdapterFixture(t)
	f.Gate = filepath.Join(a.runDir, "ready")
	result, err := a.Submit(t.Context(), s, m)
	if err != nil || !result.Accepted || result.Channel != "opencode-session-api" {
		t.Fatal(result, err)
	}
	cursor := loopcore.Cursor{Revision: 1, Phase: loopcore.Executing, DispatchID: m.ID}
	if _, _, err := a.WorkflowReply(t.Context(), s, m, cursor); !errors.Is(err, ErrWorkflowPending) {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Gate, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	reply, event, err := a.WorkflowReply(t.Context(), s, m, cursor)
	if err != nil || reply.Status != "DONE" || event.Kind != "handoff" {
		t.Fatal(reply, event, err)
	}
	if f.Prompts != 1 || f.Sessions != 1 || f.SetupMessages != 1 {
		t.Fatal("unexpected handshake or repeated prompt", f.Prompts, f.Sessions)
	}
	if _, err := a.Submit(t.Context(), s, m); err == nil {
		t.Fatal("replayed immutable submission")
	}
}

func TestCMUXOpenCodeAPIWaitsForRenderedSessionAfterAcknowledgedSelection(t *testing.T) {
	a, f, s, _ := apiAdapterFixture(t)
	if f.Selections < 2 || f.Sessions != 1 || f.Prompts != 0 {
		t.Fatalf("metadata and HTTP true cannot prove navigation: selections=%d sessions=%d prompts=%d", f.Selections, f.Sessions, f.Prompts)
	}
	// New-session navigation still needs an observed rendered title. Later
	// responsive layout changes do not erase an already verified binding.
	t.Setenv("CMUX_FAKE_API_HOME", "1")
	if err := a.verifyVisible(t.Context(), a.seats[s.AgentID]); err == nil {
		t.Fatal("new session navigation accepted an unrendered view")
	}
}

func TestCMUXOpenCodeAPIRejectsUnrelatedAndInvalidFinal(t *testing.T) {
	for _, mode := range []string{"parent", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			a, f, s, m := apiAdapterFixture(t)
			f.WrongParent = mode == "parent"
			f.Invalid = mode == "invalid"
			if _, err := a.Submit(t.Context(), s, m); err != nil {
				t.Fatal(err)
			}
			_, _, err := a.WorkflowReply(t.Context(), s, m, loopcore.Cursor{Revision: 1, DispatchID: m.ID})
			if mode == "parent" && !errors.Is(err, ErrWorkflowPending) {
				t.Fatal(err)
			}
			if mode == "invalid" {
				var public *store.MessagingError
				if !errors.As(err, &public) || public.Code != "WORKFLOW_RESULT_INVALID" {
					t.Fatal(err)
				}
			}
			if f.Prompts != 1 {
				t.Fatal("result caused another prompt")
			}
		})
	}
}

func TestCMUXOpenCodeAPILostResponseReconcilesWithoutResend(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		t.Run(map[bool]string{true: "accepted", false: "rejected"}[accepted], func(t *testing.T) {
			a, f, s, m := apiAdapterFixture(t)
			f.LoseResponse = accepted
			f.FailSubmit = !accepted
			if _, err := a.Submit(t.Context(), s, m); err == nil {
				t.Fatal("expected failed response")
			}
			confirmed, err := a.ResolveSubmission(t.Context(), s, m)
			if confirmed.Accepted != accepted || (accepted && err != nil) || (!accepted && (err == nil || !strings.Contains(err.Error(), "HTTP 409"))) {
				t.Fatal(confirmed, err)
			}
			if f.Prompts != 1 {
				t.Fatal("unknown delivery resent prompt")
			}
			data, err := os.ReadFile(a.resultPath(m.ID))
			if err != nil || len(data) == 0 {
				t.Fatal("missing submission evidence", err)
			}
		})
	}
}

func TestNativeWorkflowEvidenceReferencesPreserveWorkerReport(t *testing.T) {
	text := `{"kind":"handoff","handoff":{"summary":"implemented","evidence":[{"reference":"web_server.py","description":"six HTTP tests passed"}],"next":"review"}}`
	s := SeatSnapshot{RunID: "run", AgentID: "builder", Generation: 1}
	m := store.Message{ID: "dispatch"}
	reply, event, err := workflowNativeReply("opencode-api:", text, s, m, loopcore.Cursor{Revision: 2})
	if err != nil || reply.Body != text || event.Kind != "handoff" || event.Handoff.Evidence[0] != "web_server.py — six HTTP tests passed" {
		t.Fatal(reply, event, err)
	}
	for _, bad := range []string{
		`{"reference":"file","description":"test","approved":true}`,
		`{"description":"no reference"}`,
		`{"reference":null}`,
		`{"reference":"first","reference":"second"}`,
	} {
		invalid := strings.Replace(text, `{"reference":"web_server.py","description":"six HTTP tests passed"}`, bad, 1)
		if _, _, err := workflowNativeReply("opencode-api:", invalid, s, m, loopcore.Cursor{Revision: 2}); err == nil {
			t.Fatal("accepted invalid evidence", bad)
		}
	}
}
