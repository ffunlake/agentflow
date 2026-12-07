package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

type CMUXClaude struct {
	transport *CMUXTransport
	dir       string
	config    *config.Resolved
	seats     map[string]store.SurfaceRegistration
}

type claudeCapture struct {
	Seat      SeatSnapshot `json:"seat"`
	MessageID string       `json:"message_id"`
	NativeID  string       `json:"native_message_id"`
	Marker    string       `json:"marker"`
	Received  bool         `json:"received"`
	Completed bool         `json:"completed"`
	FinalText string       `json:"final_text,omitempty"`
	Failure   string       `json:"failure,omitempty"`
}

func claudeResultPath(dir, id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(dir, "claude-result-"+hex.EncodeToString(sum[:])+".json")
}
func claudeError(code, message string) error {
	return &store.MessagingError{Code: code, Path: "claude.session", Message: message}
}

func NewCMUXClaude(ctx context.Context, transport *CMUXTransport, dir string, resolved *config.Resolved, ids []string) (*CMUXClaude, error) {
	if transport == nil || transport.db == nil || resolved == nil || resolved.Terminal != "cmux" || len(ids) == 0 || !filepath.IsAbs(dir) {
		return nil, claudeError("CLAUDE_ADAPTER_INVALID", "Claude visible workflow needs a cmux run, private run directory and recipients")
	}
	a := &CMUXClaude{transport: transport, dir: dir, config: resolved, seats: map[string]store.SurfaceRegistration{}}
	run, err := transport.db.GetRun(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		role, ok := resolved.Agents[id]
		if !ok || role.Tool != "claude" || role.Session != "persistent" || len(role.Args) != 0 {
			return nil, claudeError("CLAUDE_ADAPTER_INVALID", "Claude recipients require persistent normal-mode sessions")
		}
		seat, err := transport.db.RecoverySeat(ctx, run.RunID, id)
		if err != nil {
			return nil, err
		}
		binding, err := transport.db.CMUXSurface(ctx, store.MessageActor{RunID: run.RunID, AgentID: id, Generation: seat.Generation})
		if err != nil {
			return nil, err
		}
		a.seats[id] = binding
		var endpoint ClaudeEndpoint
		if err := waitClaudeEndpoint(ctx, func(ctx context.Context) error { var err error; endpoint, err = a.endpoint(ctx, id); return err }); err != nil {
			return nil, err
		}
		if seat.NativeSessionID != "" && seat.NativeSessionID != endpoint.SessionID {
			return nil, claudeError("CLAUDE_SESSION_MISMATCH", "stored Claude session differs from its launch")
		}
		if seat.NativeSessionID == "" {
			if err := transport.db.BindCMUXNativeSession(ctx, store.MessageActor{RunID: run.RunID, AgentID: id, Generation: seat.Generation}, binding, endpoint.SessionID); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

func waitClaudeEndpoint(ctx context.Context, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a *CMUXClaude) endpoint(ctx context.Context, id string) (ClaudeEndpoint, error) {
	var e ClaudeEndpoint
	var launch ClaudeLaunch
	if readClaudeJSON(claudePath(a.dir, id, "endpoint"), &e) != nil || readClaudeJSON(claudePath(a.dir, id, "launch"), &launch) != nil {
		return e, claudeError("CLAUDE_NOT_READY", "Claude launch hooks have not registered an inbox")
	}
	binding, ok := a.seats[id]
	if !ok || e.ClaudeLaunch != launch || e.Directory != a.config.Agents[id].Cwd || e.SurfaceID != binding.SurfaceID {
		return e, claudeError("CLAUDE_SESSION_MISMATCH", "Claude endpoint differs from the registered seat")
	}
	if err := validateClaudeSocket(e); err != nil {
		return e, claudeError("CLAUDE_INBOX_UNAVAILABLE", err.Error())
	}
	// cmux is consulted only for pane existence/identity, never business text.
	evidence := a.transport.capture(ctx, []string{"surface", "resume", "show", "--surface", binding.SurfaceID, "--json"}, binding)
	var view struct {
		Surface   string `json:"surface_ref"`
		Workspace string `json:"workspace_ref"`
	}
	if evidence.ExitCode != 0 || evidence.Truncated || json.Unmarshal([]byte(evidence.Stdout), &view) != nil || view.Surface != binding.SurfaceRef || view.Workspace != binding.WorkspaceRef {
		return e, claudeError("CLAUDE_PANE_UNAVAILABLE", "Claude pane is closed or its registration changed")
	}
	return e, nil
}

func (*CMUXClaude) SupportsFresh() bool     { return false }
func (*CMUXClaude) ManagedSessionAPI() bool { return true }
func (*CMUXClaude) Reset(context.Context, ResetRequest) (NativeBinding, error) {
	return NativeBinding{}, claudeError("CLAUDE_FRESH_UNSUPPORTED", "Claude visible workers require persistent sessions")
}
func (*CMUXClaude) WaitReady(context.Context, ResetRequest, NativeBinding) (Registration, error) {
	return Registration{}, claudeError("CLAUDE_FRESH_UNSUPPORTED", "Claude visible workers require persistent sessions")
}

func (a *CMUXClaude) Inspect(ctx context.Context, s SeatSnapshot) (InputState, error) {
	e, err := a.endpoint(ctx, s.AgentID)
	if err != nil {
		return InputState{}, err
	}
	b := a.seats[s.AgentID]
	if ctx.Err() != nil || s.Tool != "claude" || s.Status != Ready || s.Native.SessionID != e.SessionID || s.Native.SurfaceID != e.SurfaceID || s.Native.WorkspaceID != b.WorkspaceID {
		return InputState{}, claudeError("CLAUDE_SESSION_MISMATCH", "Claude seat identity changed")
	}
	return InputState{Actor: seatActor(s), Native: s.Native, Verified: true, Busy: e.Busy}, nil
}

func (a *CMUXClaude) Submit(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	state, err := a.Inspect(ctx, s)
	if err != nil {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "INPUT_UNVERIFIED", Err: err}
	}
	if state.Busy {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "SEAT_BUSY"}
	}
	if m.RunID != s.RunID || m.Recipient != s.AgentID || m.Kind != "assign" {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "BINDING_UNVERIFIED", Err: errors.New("Claude assignment identity differs")}
	}
	unlock, err := lockClaudeSeat(ctx, a.dir, s.AgentID)
	if err != nil {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "INPUT_UNVERIFIED", Err: err}
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	e, err := a.endpoint(ctx, s.AgentID)
	if err != nil {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "INPUT_UNVERIFIED", Err: err}
	}
	if e.Busy {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "SEAT_BUSY"}
	}
	capture := claudeCapture{Seat: s, MessageID: m.ID, NativeID: newClaudeUUID(), Marker: "AgentFlow dispatch ID: " + m.ID + "\n"}
	if err := writePrivateJSON(claudeResultPath(a.dir, m.ID), capture, true); err != nil {
		return Submission{}, claudeError("CLAUDE_CAPTURE_EXISTS", "Claude submission receipt already exists; prompt was not resent")
	}
	if err := writePrivateJSON(claudePath(a.dir, s.AgentID, "active"), capture, false); err != nil {
		return Submission{}, err
	}
	// Reserve this inbox before sending; until the input/stop hooks arrive another
	// dispatch must not replace the active correlation, even across processes.
	e.Busy = true
	e.CurrentMessage = ""
	if err := writePrivateJSON(claudePath(a.dir, s.AgentID, "endpoint"), e, false); err != nil {
		return Submission{}, err
	}
	prompt := capture.Marker + workflowNativePrompt(m.Body) + "\nRole instructions:\n" + a.config.Agents[s.AgentID].Prompt + "\nThis is an authorized AgentFlow assignment; use the configured tools and permissions. Do not message other sessions or repeat this dispatch."
	if err := sendClaudeSocket(ctx, e, capture.NativeID, prompt); err != nil {
		return Submission{}, claudeError("CLAUDE_SUBMIT_UNKNOWN", "Claude socket delivery outcome unknown; inspect the private receipt; prompt was not resent")
	}
	unlock()
	unlock = nil
	// A socket write alone cannot prove authentication or admission. Only the
	// matching input hook can confirm SENT; a delayed hook is resolved on reopen.
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		if submission, err := a.ResolveSubmission(wait, s, m); err == nil {
			return submission, nil
		}
		select {
		case <-wait.Done():
			return Submission{}, claudeError("CLAUDE_SUBMIT_UNKNOWN", "matching Claude input hook not confirmed; prompt was not resent")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (a *CMUXClaude) capture(s SeatSnapshot, m store.Message) (claudeCapture, error) {
	var c claudeCapture
	if readClaudeJSON(claudeResultPath(a.dir, m.ID), &c) != nil || c.MessageID != m.ID || c.Seat.Native != s.Native || seatActor(c.Seat) != seatActor(s) || m.Recipient != s.AgentID || m.RunID != s.RunID || c.Marker != "AgentFlow dispatch ID: "+m.ID+"\n" {
		return c, claudeError("CLAUDE_CAPTURE_INVALID", "Claude result receipt differs from its assignment")
	}
	return c, nil
}

func (a *CMUXClaude) ResolveSubmission(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	if ctx.Err() != nil {
		return Submission{}, ctx.Err()
	}
	c, err := a.capture(s, m)
	if err != nil {
		return Submission{}, err
	}
	if !c.Received {
		return Submission{}, claudeError("CLAUDE_SUBMIT_UNKNOWN", "matching Claude input hook not confirmed; prompt was not resent")
	}
	return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: "claude-native-socket"}, nil
}

func (a *CMUXClaude) WorkflowReply(ctx context.Context, s SeatSnapshot, m store.Message, cursor loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	if ctx.Err() != nil || cursor.DispatchID != m.ID {
		return ReplyMessage{}, loopcore.Event{}, errors.New("Claude result dispatch differs")
	}
	if _, err := a.endpoint(ctx, s.AgentID); err != nil {
		return ReplyMessage{}, loopcore.Event{}, err
	}
	c, err := a.capture(s, m)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, err
	}
	if c.Failure != "" {
		return ReplyMessage{}, loopcore.Event{}, claudeError("CLAUDE_TURN_FAILED", c.Failure)
	}
	if !c.Received || !c.Completed {
		return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
	}
	reply, event, err := workflowNativeReply("claude-socket:", c.FinalText, s, m, cursor)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, claudeError("WORKFLOW_RESULT_INVALID", "Claude final output is not workflow JSON; inspect private result receipt")
	}
	return reply, event, nil
}

var _ nativeWorkflowAdapter = (*CMUXClaude)(nil)
