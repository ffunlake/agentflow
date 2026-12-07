package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/ipc"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

// CMUXOpenCode uses the visible TUI's own HTTP server. cmux is read only here:
// its checkpoint confirms that the API session is the one shown in the pane.
type CMUXOpenCode struct {
	transport *CMUXTransport
	view      OpenCodeTerminalView
	runDir    string
	config    *config.Resolved
	seats     map[string]cmuxOpenCodeSeat
}

// OpenCodeTerminalView verifies the launched terminal and its rendered session.
// Provider messages and results always use the private session HTTP API.
type OpenCodeTerminalView interface {
	VerifySession(context.Context, store.SurfaceRegistration, OpenCodeEndpoint, string) error
	VerifyVisible(context.Context, store.SurfaceRegistration, OpenCodeEndpoint, string, string) error
}

type cmuxOpenCodeSeat struct {
	binding store.SurfaceRegistration
	session string
	api     OpenCodeEndpoint
}

type cmuxOpenCodeCapture struct {
	Seat      SeatSnapshot `json:"seat"`
	MessageID string       `json:"message_id"`
	UserID    string       `json:"user_id"`
	Assistant string       `json:"assistant_id"`
	FinalText string       `json:"final_text"`
	Completed bool         `json:"completed"`
	Failure   string       `json:"failure,omitempty"`
}

type openCodeSession struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
}

type openCodeAPIMessage struct {
	Info struct {
		ID        string          `json:"id"`
		SessionID string          `json:"sessionID"`
		ParentID  string          `json:"parentID"`
		Role      string          `json:"role"`
		Finish    string          `json:"finish"`
		Error     json.RawMessage `json:"error"`
		Time      struct {
			Completed int64 `json:"completed"`
		} `json:"time"`
	} `json:"info"`
	Parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"parts"`
}

func NewCMUXOpenCode(ctx context.Context, transport *CMUXTransport, runDir string, resolved *config.Resolved, recipientIDs ...string) (*CMUXOpenCode, error) {
	return newVisibleOpenCode(ctx, transport, nil, runDir, resolved, recipientIDs...)
}

func newVisibleOpenCode(ctx context.Context, transport *CMUXTransport, view OpenCodeTerminalView, runDir string, resolved *config.Resolved, recipientIDs ...string) (*CMUXOpenCode, error) {
	if transport == nil || transport.db == nil || resolved == nil || resolved.Workflow == nil || !filepath.IsAbs(runDir) {
		return nil, errors.New("OpenCode API requires transport, workflow and absolute run directory")
	}
	a := &CMUXOpenCode{transport: transport, view: view, runDir: runDir, config: resolved, seats: map[string]cmuxOpenCodeSeat{}}
	recipients := map[string]bool{}
	for _, id := range recipientIDs {
		if id == "" || recipients[id] || resolved.Agents[id].Tool != "opencode" {
			return nil, errors.New("OpenCode API recipients must be unique configured OpenCode agents")
		}
		recipients[id] = true
	}
	run, err := transport.db.GetRun(ctx)
	if err != nil {
		return nil, err
	}
	_, current, err := transport.db.ReadState(ctx)
	if err != nil {
		return nil, err
	}
	for _, saved := range current {
		id := saved.AgentID
		role := resolved.Agents[id]
		if role.Tool != "opencode" || id == resolved.Lead {
			continue
		}
		if len(recipients) != 0 && !recipients[id] {
			continue
		}
		actor := store.MessageActor{RunID: run.RunID, AgentID: id, Generation: saved.Generation}
		binding, err := transport.db.CMUXSurface(ctx, actor)
		if err != nil {
			return nil, err
		}
		var endpoint OpenCodeEndpoint
		err = waitOpenCode(ctx, func(ctx context.Context) error {
			var err error
			endpoint, err = readOpenCodeEndpoint(runDir, id)
			if err != nil {
				return err
			}
			if endpoint.Directory != role.Cwd || endpoint.SurfaceID != binding.SurfaceID {
				return errors.New("OpenCode API descriptor differs from launched seat")
			}
			var health struct {
				Healthy bool `json:"healthy"`
			}
			if err := endpoint.call(ctx, "GET", "/global/health", nil, &health); err != nil {
				return err
			}
			if !health.Healthy {
				return errors.New("OpenCode API is not healthy")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		seat := cmuxOpenCodeSeat{binding: binding, api: endpoint, session: saved.NativeSessionID}
		if seat.session == "" {
			seat.session, err = a.createSession(ctx, seat, role)
			if err != nil {
				return nil, err
			}
			if err := transport.db.BindCMUXNativeSession(ctx, actor, binding, seat.session); err != nil {
				return nil, err
			}
		} else if _, err := a.verifySessionBinding(ctx, seat); err != nil {
			return nil, err
		}
		a.seats[id] = seat
	}
	if len(a.seats) == 0 {
		return nil, errors.New("workflow has no OpenCode worker seats")
	}
	return a, nil
}

func waitOpenCode(ctx context.Context, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var last error
	for {
		if last = check(ctx); last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("OpenCode readiness failed: %w", last)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a *CMUXOpenCode) createSession(ctx context.Context, seat cmuxOpenCodeSeat, role config.ResolvedAgent) (string, error) {
	// Put a short unique view marker first so it remains visible on narrow panes.
	// A resume hook can update before the TUI consumes its navigation event.
	body := map[string]any{"title": "AF-" + rand.Text()[:8] + " " + seat.binding.AgentID}
	if role.Permissions == "full" {
		body["permission"] = []map[string]string{{"permission": "*", "pattern": "*", "action": "allow"}}
	}
	var session openCodeSession
	if err := seat.api.call(ctx, "POST", "/session", body, &session); err != nil {
		return "", err
	}
	if !strings.HasPrefix(session.ID, "ses_") || session.Directory != role.Cwd {
		return "", errors.New("OpenCode created session identity mismatch")
	}
	// An empty session can render without a header on narrow panes. A noReply
	// marker gives navigation an observable target without invoking the model.
	markerID := openCodeMessageID("navigation:" + session.ID)
	markerText := session.Title + "\nAgentFlow navigation marker only. No task is assigned; wait for a formal AgentFlow dispatch."
	marker := map[string]any{"messageID": markerID, "noReply": true, "parts": []map[string]string{{"type": "text", "text": markerText}}}
	if err := seat.api.call(ctx, "POST", "/session/"+url.PathEscape(session.ID)+"/message", marker, nil); err != nil {
		var observed openCodeAPIMessage
		if lookupErr := seat.api.call(ctx, "GET", "/session/"+url.PathEscape(session.ID)+"/message/"+markerID, nil, &observed); lookupErr != nil || observed.Info.ID != markerID || observed.Info.SessionID != session.ID || observed.Info.Role != "user" {
			return "", err
		}
		matched := false
		for _, part := range observed.Parts {
			matched = matched || part.Type == "text" && part.Text == markerText
		}
		if !matched {
			return "", err
		}
	}
	var selected bool
	if err := seat.api.call(ctx, "POST", "/tui/select-session", map[string]string{"sessionID": session.ID}, &selected); err != nil {
		return "", err
	}
	if !selected {
		return "", errors.New("OpenCode TUI refused session selection")
	}
	seat.session = session.ID
	if err := waitOpenCode(ctx, func(ctx context.Context) error {
		if err := a.verifyVisible(ctx, seat); err == nil {
			return nil
		}
		// Repeating navigation to an existing session is safe; it never creates
		// a conversation, sends another prompt, or resets the running task.
		var selected bool
		if err := seat.api.call(ctx, "POST", "/tui/select-session", map[string]string{"sessionID": seat.session}, &selected); err != nil {
			return err
		}
		return errors.New("OpenCode session navigation acknowledged; waiting for the pane to render its session title")
	}); err != nil {
		return "", err
	}
	return session.ID, nil
}

func (a *CMUXOpenCode) verifyVisible(ctx context.Context, seat cmuxOpenCodeSeat) error {
	session, err := a.verifySessionBinding(ctx, seat)
	if err != nil {
		return err
	}
	if a.view != nil {
		return a.view.VerifyVisible(ctx, seat.binding, seat.api, seat.session, session.Title)
	}
	view := a.transport.capture(ctx, []string{"read-screen", "--surface", seat.binding.SurfaceID}, seat.binding)
	marker := session.Title
	if strings.HasPrefix(marker, "AF-") {
		marker = strings.Fields(marker)[0]
	}
	if strings.TrimSpace(marker) == "" || view.ExitCode != 0 || view.Truncated || !strings.Contains(view.Stdout, marker) {
		return &store.MessagingError{Code: "OPENCODE_VIEW_NOT_READY", Path: "session.view", Message: "OpenCode API session exists but its title is not rendered in the worker pane; task dispatch requires the visible session"}
	}
	return nil
}

// Once a dispatch is accepted, history collection is fenced by the exact pane,
// checkpoint, API session and parent user message. A responsive TUI may hide its
// title after resize; that presentation change must not strand an accepted turn.
func (a *CMUXOpenCode) verifySessionBinding(ctx context.Context, seat cmuxOpenCodeSeat) (openCodeSession, error) {
	if a.view != nil {
		if err := a.view.VerifySession(ctx, seat.binding, seat.api, seat.session); err != nil {
			return openCodeSession{}, err
		}
		var session openCodeSession
		if err := seat.api.call(ctx, "GET", "/session/"+url.PathEscape(seat.session), nil, &session); err != nil {
			return session, err
		}
		if session.ID != seat.session || session.Directory != seat.api.Directory {
			return openCodeSession{}, errors.New("OpenCode API session identity mismatch")
		}
		return session, nil
	}
	e := a.transport.capture(ctx, []string{"surface", "resume", "show", "--surface", seat.binding.SurfaceID, "--json"}, seat.binding)
	var observed struct {
		SurfaceRef   string `json:"surface_ref"`
		WorkspaceRef string `json:"workspace_ref"`
		Resume       struct {
			Kind       string `json:"kind"`
			Checkpoint string `json:"checkpoint_id"`
			Cwd        string `json:"cwd"`
		} `json:"resume_binding"`
	}
	if e.ExitCode != 0 || e.Truncated || json.Unmarshal([]byte(e.Stdout), &observed) != nil || observed.SurfaceRef != seat.binding.SurfaceRef || observed.WorkspaceRef != seat.binding.WorkspaceRef || observed.Resume.Kind != "opencode" || observed.Resume.Checkpoint != seat.session || observed.Resume.Cwd != seat.api.Directory {
		return openCodeSession{}, errors.New("OpenCode visible TUI session differs from API session or pane is closed")
	}
	var session openCodeSession
	if err := seat.api.call(ctx, "GET", "/session/"+url.PathEscape(seat.session), nil, &session); err != nil {
		return openCodeSession{}, err
	}
	if session.ID != seat.session || session.Directory != seat.api.Directory {
		return openCodeSession{}, errors.New("OpenCode API session identity mismatch")
	}
	return session, nil
}

func (*CMUXOpenCode) SupportsFresh() bool { return true }

func (*CMUXOpenCode) ManagedSessionAPI() bool { return true }

func (a *CMUXOpenCode) Inspect(ctx context.Context, s SeatSnapshot) (InputState, error) {
	seat, ok := a.seats[s.AgentID]
	if !ok || s.Tool != "opencode" || s.Status != Ready || s.Native.SessionID != seat.session || s.Native.WorkspaceID != seat.binding.WorkspaceID || s.Native.SurfaceID != seat.binding.SurfaceID {
		return InputState{}, errors.New("OpenCode API seat binding mismatch")
	}
	session, err := a.verifySessionBinding(ctx, seat)
	if err != nil {
		return InputState{}, err
	}
	// Orca has no provider checkpoint metadata. Before a new dispatch, require
	// the exact API session's marker on the rendered terminal as well as the
	// saved PTY identity. Accepted results can still be read after a resize.
	if a.view != nil {
		if err := a.view.VerifyVisible(ctx, seat.binding, seat.api, seat.session, session.Title); err != nil {
			return InputState{}, err
		}
	}
	var statuses map[string]struct {
		Type string `json:"type"`
	}
	if err := seat.api.call(ctx, "GET", "/session/status", nil, &statuses); err != nil {
		return InputState{}, err
	}
	status := statuses[seat.session].Type
	return InputState{Actor: seatActor(s), Native: s.Native, Verified: true, Busy: status != "" && status != "idle"}, nil
}

func (a *CMUXOpenCode) Reset(ctx context.Context, r ResetRequest) (NativeBinding, error) {
	seat, ok := a.seats[r.Previous.AgentID]
	if !ok || seat.session != r.Previous.Native.SessionID || r.Generation != r.Previous.Generation+1 {
		return NativeBinding{}, errors.New("OpenCode fresh session binding mismatch")
	}
	state, err := a.Inspect(ctx, r.Previous)
	if err != nil {
		return NativeBinding{}, err
	}
	if state.Busy {
		return NativeBinding{}, errors.New("OpenCode fresh session requires idle worker")
	}
	session, err := a.createSession(ctx, seat, a.config.Agents[r.Previous.AgentID])
	if err != nil {
		return NativeBinding{}, err
	}
	return NativeBinding{SessionID: session, WorkspaceID: seat.binding.WorkspaceID, SurfaceID: seat.binding.SurfaceID}, nil
}

func (a *CMUXOpenCode) WaitReady(ctx context.Context, r ResetRequest, native NativeBinding) (Registration, error) {
	seat, ok := a.seats[r.Previous.AgentID]
	if !ok || seat.session != r.Previous.Native.SessionID || native.SessionID == seat.session || native.WorkspaceID != seat.binding.WorkspaceID || native.SurfaceID != seat.binding.SurfaceID || r.Generation != r.Previous.Generation+1 {
		return Registration{}, errors.New("OpenCode fresh session confirmation mismatch")
	}
	seat.session = native.SessionID
	if err := a.verifyVisible(ctx, seat); err != nil {
		return Registration{}, err
	}
	a.seats[r.Previous.AgentID] = seat
	return Registration{Actor: ipc.Actor{RunID: r.Previous.RunID, AgentID: r.Previous.AgentID, Generation: r.Generation}, Tool: "opencode", Native: native, Status: Ready}, nil
}

func (a *CMUXOpenCode) resultPath(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(a.runDir, "cmux-opencode-result-"+hex.EncodeToString(sum[:])+".json")
}

func openCodeMessageID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "msg_" + hex.EncodeToString(sum[:16])
}

func (a *CMUXOpenCode) Submit(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	state, err := a.Inspect(ctx, s)
	if err != nil {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "INPUT_UNVERIFIED", Err: err}
	}
	if state.Busy {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "SEAT_BUSY"}
	}
	if m.RunID != s.RunID || m.Recipient != s.AgentID || m.Kind != "assign" {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "BINDING_UNVERIFIED", Err: errors.New("OpenCode assignment identity differs")}
	}
	seat := a.seats[s.AgentID]
	capture := cmuxOpenCodeCapture{Seat: s, MessageID: m.ID, UserID: openCodeMessageID(m.ID)}
	// Persist the correlation before the request. A timeout can later be resolved
	// by reading this exact message; it never authorizes sending a second prompt.
	if err := writePrivateJSON(a.resultPath(m.ID), capture, true); err != nil {
		return Submission{}, err
	}
	role := a.config.Agents[s.AgentID]
	prompt := "AgentFlow dispatch ID: " + m.ID + "\n" + workflowNativePrompt(m.Body) + "\nRole instructions for this assignment:\n" + role.Prompt + "\nThe current user task governs scope. Return exactly the result JSON specified above."
	body := map[string]any{"messageID": capture.UserID, "parts": []map[string]string{{"type": "text", "text": prompt}}}
	if role.Model != "" {
		provider, model, ok := strings.Cut(role.Model, "/")
		if !ok {
			return Submission{}, errors.New("OpenCode model must be provider/model")
		}
		body["model"] = map[string]string{"providerID": provider, "modelID": model}
	}
	if err := seat.api.call(ctx, "POST", "/session/"+url.PathEscape(seat.session)+"/prompt_async", body, nil); err != nil {
		capture.Failure = err.Error()
		_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
		return Submission{}, err
	}
	return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: "opencode-session-api"}, nil
}

// ResolveSubmission is read only at the provider. It resolves a lost HTTP
// response by the precommitted native message ID; it never resends a prompt.
func (a *CMUXOpenCode) ResolveSubmission(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	data, err := os.ReadFile(a.resultPath(m.ID))
	var capture cmuxOpenCodeCapture
	if err != nil || json.Unmarshal(data, &capture) != nil || capture.UserID != openCodeMessageID(m.ID) || capture.Seat.Native != s.Native || capture.MessageID != m.ID {
		return Submission{}, errors.New("OpenCode submission receipt unavailable")
	}
	seat := a.seats[s.AgentID]
	var message openCodeAPIMessage
	err = seat.api.call(ctx, "GET", "/session/"+url.PathEscape(seat.session)+"/message/"+capture.UserID, nil, &message)
	if err == nil && message.Info.ID == capture.UserID && message.Info.SessionID == s.Native.SessionID && message.Info.Role == "user" {
		for _, part := range message.Parts {
			if part.Type == "text" && strings.HasPrefix(part.Text, "AgentFlow dispatch ID: "+m.ID+"\n") {
				return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: "opencode-session-api"}, nil
			}
		}
	}
	if capture.Failure != "" {
		return Submission{}, &store.MessagingError{Code: "OPENCODE_SUBMIT_FAILED", Path: "workflow.dispatch", Message: capture.Failure + "; no matching user message confirmed, prompt was not resent"}
	}
	return Submission{}, &store.MessagingError{Code: "OPENCODE_SUBMIT_UNKNOWN", Path: "workflow.dispatch", Message: "submission response was lost and no matching user message is confirmed; prompt was not resent"}
}

func (a *CMUXOpenCode) WorkflowReply(ctx context.Context, s SeatSnapshot, m store.Message, c loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	if ctx.Err() != nil || c.DispatchID != m.ID {
		return ReplyMessage{}, loopcore.Event{}, errors.New("OpenCode result dispatch mismatch")
	}
	data, err := os.ReadFile(a.resultPath(m.ID))
	var capture cmuxOpenCodeCapture
	if err != nil || json.Unmarshal(data, &capture) != nil || capture.MessageID != m.ID || capture.UserID != openCodeMessageID(m.ID) || seatActor(capture.Seat) != seatActor(s) || capture.Seat.Native != s.Native {
		return ReplyMessage{}, loopcore.Event{}, errors.New("OpenCode result receipt invalid")
	}
	if !capture.Completed {
		seat, ok := a.seats[s.AgentID]
		if !ok || seat.session != s.Native.SessionID {
			return ReplyMessage{}, loopcore.Event{}, errors.New("OpenCode result session binding changed")
		}
		if _, err := a.verifySessionBinding(ctx, seat); err != nil {
			return ReplyMessage{}, loopcore.Event{}, err
		}
		var messages []openCodeAPIMessage
		if err := seat.api.call(ctx, "GET", "/session/"+url.PathEscape(seat.session)+"/message?limit=100", nil, &messages); err != nil {
			return ReplyMessage{}, loopcore.Event{}, err
		}
		for i := len(messages) - 1; i >= 0; i-- {
			message := messages[i]
			info := message.Info
			if info.SessionID != s.Native.SessionID || info.ParentID != capture.UserID || info.Role != "assistant" {
				continue
			}
			if len(info.Error) > 0 && string(info.Error) != "null" {
				return ReplyMessage{}, loopcore.Event{}, &store.MessagingError{Code: "OPENCODE_TURN_FAILED", Path: "workflow.result", Message: "OpenCode reported a failed turn; inspect the worker session"}
			}
			if info.Time.Completed > 0 && info.Finish != "" && info.Finish != "stop" && info.Finish != "tool-calls" {
				return ReplyMessage{}, loopcore.Event{}, &store.MessagingError{Code: "OPENCODE_TURN_INCOMPLETE", Path: "workflow.result", Message: "OpenCode turn ended without a complete final answer; inspect the worker session"}
			}
			if info.Time.Completed == 0 || info.Finish != "stop" {
				continue
			}
			var text strings.Builder
			for _, part := range message.Parts {
				if part.Type == "text" {
					text.WriteString(part.Text)
				}
			}
			capture.Assistant, capture.FinalText, capture.Completed = info.ID, text.String(), true
			if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
				return ReplyMessage{}, loopcore.Event{}, err
			}
			break
		}
		if !capture.Completed {
			return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
		}
	}
	reply, event, err := workflowNativeReply("opencode-api:", capture.FinalText, s, m, c)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, &store.MessagingError{Code: "WORKFLOW_RESULT_INVALID", Path: "workflow.result", Message: "worker final result is not valid workflow JSON; inspect retained result receipt"}
	}
	return reply, event, nil
}

var _ ResetAdapter = (*CMUXOpenCode)(nil)
var _ SubmitAdapter = (*CMUXOpenCode)(nil)
var _ WorkflowResultAdapter = (*CMUXOpenCode)(nil)
