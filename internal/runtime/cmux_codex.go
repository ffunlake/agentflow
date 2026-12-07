package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

const (
	cmuxCodexPageLimit = 100
	cmuxCodexMaxPages  = 10
	cmuxCodexMaxText   = 4 * 1024 * 1024
)

// cmuxCodexAPI keeps the workflow adapter testable without starting a model or
// daemon. *codexAPI is the production implementation.
type cmuxCodexAPI interface {
	threadRead(context.Context, codexThreadReadParams) (codexThread, error)
	threadQueueAdd(context.Context, codexThreadQueueAddParams) (codexQueuedSubmission, error)
	threadQueueList(context.Context, codexThreadQueueListParams) (codexQueuedSubmissionPage, error)
	threadQueueStart(context.Context, codexThreadQueueStartParams) (codexTurn, error)
	threadTurnsList(context.Context, codexThreadTurnsListParams) (codexTurnPage, error)
	threadItemsList(context.Context, codexThreadItemsListParams) (codexThreadItemPage, error)
	Close() error
}

// CMUXCodex addresses persistent Codex threads through app-server. cmux remains
// read only and proves that the app-server thread is visible in the bound pane.
type CMUXCodex struct {
	transport   *CMUXTransport
	runDir      string
	config      *config.Resolved
	api         cmuxCodexAPI
	codexBinary string
	seats       map[string]cmuxCodexSeat
}

type cmuxCodexSeat struct {
	binding store.SurfaceRegistration
	thread  string
}

type cmuxCodexState struct {
	thread   codexThread
	queueLen int
}

type cmuxCodexCapture struct {
	Seat                SeatSnapshot `json:"seat"`
	MessageID           string       `json:"message_id"`
	ThreadID            string       `json:"thread_id"`
	ClientUserMessageID string       `json:"client_user_message_id"`
	QueueID             string       `json:"queue_id,omitempty"`
	StartRequested      bool         `json:"start_requested,omitempty"`
	TurnID              string       `json:"turn_id,omitempty"`
	FinalText           string       `json:"final_text,omitempty"`
	Completed           bool         `json:"completed"`
	Failure             string       `json:"failure,omitempty"`
}

func codexWorkflowError(code, path, message string) error {
	return &store.MessagingError{Code: code, Path: path, Message: message}
}

// NewCMUXCodex binds the explicitly listed workflow recipients to their
// currently visible Codex threads. Fresh sessions are deliberately unsupported.
func NewCMUXCodex(ctx context.Context, transport *CMUXTransport, runDir string, resolved *config.Resolved, codexBinary string, recipientIDs []string) (*CMUXCodex, error) {
	if err := validateCMUXCodexConfig(transport, runDir, resolved, codexBinary, recipientIDs); err != nil {
		return nil, err
	}
	for _, id := range recipientIDs {
		endpoint, err := readCodexEndpoint(runDir, id)
		version, versionErr := codexBinaryVersion(codexBinary)
		if err != nil || versionErr != nil || endpoint.Binary != codexBinary || endpoint.Version != version || endpoint.Directory != resolved.Agents[id].Cwd {
			return nil, codexWorkflowError("CODEX_APP_SERVER_UNAVAILABLE", "codex.app_server", "Codex worker app-server descriptor differs from its native launch")
		}
	}
	if err := probeCodexQueue(ctx, codexBinary); err != nil {
		return nil, codexWorkflowError("CODEX_QUEUE_UNAVAILABLE", "codex.queue", "Codex queue CLI is unavailable")
	}
	var api *codexAPI
	err := waitOpenCode(ctx, func(ctx context.Context) error {
		var err error
		api, err = newCodexAPI(ctx, codexBinary)
		return err
	})
	if err != nil {
		return nil, codexWorkflowError("CODEX_APP_SERVER_UNAVAILABLE", "codex.app_server", "Codex app-server could not be initialized")
	}
	return newCMUXCodexWithAPI(ctx, transport, runDir, resolved, recipientIDs, codexBinary, api)
}

func probeCodexQueue(ctx context.Context, binary string) error {
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, binary, "queue", "--help")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	return cmd.Run()
}

func validateCMUXCodexConfig(transport *CMUXTransport, runDir string, resolved *config.Resolved, codexBinary string, recipientIDs []string) error {
	if transport == nil || transport.db == nil || resolved == nil || resolved.Workflow == nil || !filepath.IsAbs(runDir) || !filepath.IsAbs(codexBinary) || strings.ContainsRune(codexBinary, '\x00') {
		return codexWorkflowError("CODEX_ADAPTER_INVALID", "codex.config", "Codex workflow requires transport, workflow, absolute run directory and absolute executable")
	}
	if err := privateParent(filepath.Join(runDir, "codex-capture")); err != nil {
		return codexWorkflowError("CODEX_ADAPTER_INVALID", "codex.run_dir", "Codex workflow requires a private run directory")
	}
	if len(recipientIDs) == 0 {
		return codexWorkflowError("CODEX_RECIPIENTS_REQUIRED", "codex.recipients", "at least one explicit Codex recipient is required")
	}
	seen := map[string]bool{}
	for _, id := range recipientIDs {
		role, ok := resolved.Agents[id]
		if !ok || id == "" || seen[id] || role.Tool != "codex" {
			return codexWorkflowError("CODEX_RECIPIENT_INVALID", "codex.recipients", "recipients must be unique configured Codex agents")
		}
		if role.Session != "persistent" {
			return codexWorkflowError("CODEX_FRESH_UNSUPPORTED", "agents."+id+".session", "Codex native workflow recipients require persistent sessions")
		}
		seen[id] = true
	}
	return nil
}

func newCMUXCodexWithAPI(ctx context.Context, transport *CMUXTransport, runDir string, resolved *config.Resolved, recipientIDs []string, codexBinary string, api cmuxCodexAPI) (_ *CMUXCodex, resultErr error) {
	if api == nil {
		return nil, codexWorkflowError("CODEX_ADAPTER_INVALID", "codex.app_server", "Codex app-server client is required")
	}
	// The injectable constructor validates everything except the executable,
	// which belongs to the production codexAPI construction path.
	if transport == nil || transport.db == nil || resolved == nil || resolved.Workflow == nil || !filepath.IsAbs(runDir) || len(recipientIDs) == 0 {
		_ = api.Close()
		return nil, codexWorkflowError("CODEX_ADAPTER_INVALID", "codex.config", "Codex workflow configuration is incomplete")
	}
	if err := privateParent(filepath.Join(runDir, "codex-capture")); err != nil {
		_ = api.Close()
		return nil, codexWorkflowError("CODEX_ADAPTER_INVALID", "codex.run_dir", "Codex workflow requires a private run directory")
	}
	defer func() {
		if resultErr != nil {
			_ = api.Close()
		}
	}()
	a := &CMUXCodex{transport: transport, runDir: runDir, config: resolved, api: api, codexBinary: codexBinary, seats: map[string]cmuxCodexSeat{}}
	run, err := transport.db.GetRun(ctx)
	if err != nil {
		return nil, err
	}
	_, current, err := transport.db.ReadState(ctx)
	if err != nil {
		return nil, err
	}
	currentByID := make(map[string]store.Seat, len(current))
	for _, seat := range current {
		currentByID[seat.AgentID] = seat
	}
	seen := map[string]bool{}
	for _, id := range recipientIDs {
		role, configured := resolved.Agents[id]
		if !configured || id == "" || seen[id] || role.Tool != "codex" {
			return nil, codexWorkflowError("CODEX_RECIPIENT_INVALID", "codex.recipients", "recipients must be unique configured Codex agents")
		}
		if role.Session != "persistent" {
			return nil, codexWorkflowError("CODEX_FRESH_UNSUPPORTED", "agents."+id+".session", "Codex native workflow recipients require persistent sessions")
		}
		seen[id] = true
		saved, ok := currentByID[id]
		if !ok || saved.RunID != run.RunID || saved.Tool != "codex" {
			return nil, codexWorkflowError("CODEX_SEAT_UNAVAILABLE", "codex.seat", "current Codex recipient seat is unavailable")
		}
		actor := store.MessageActor{RunID: run.RunID, AgentID: id, Generation: saved.Generation}
		binding, err := transport.db.CMUXSurface(ctx, actor)
		if err != nil {
			return nil, err
		}
		if endpoint, endpointErr := readCodexEndpoint(runDir, id); endpointErr != nil || endpoint.SurfaceID != binding.SurfaceID {
			return nil, codexWorkflowError("CODEX_VISIBLE_BINDING_MISMATCH", "codex.visibility", "Codex app-server descriptor differs from the bound surface")
		}
		var seat cmuxCodexSeat
		err = waitOpenCode(ctx, func(ctx context.Context) error {
			var verifyErr error
			seat, _, verifyErr = a.visibleSeat(ctx, binding, role.Cwd)
			return verifyErr
		})
		if err != nil {
			return nil, err
		}
		if saved.NativeSessionID != "" && saved.NativeSessionID != seat.thread {
			return nil, codexWorkflowError("CODEX_THREAD_MISMATCH", "codex.thread", "stored seat and visible Codex thread differ")
		}
		if saved.NativeSessionID == "" {
			if err := transport.db.BindCMUXNativeSession(ctx, actor, binding, seat.thread); err != nil {
				return nil, err
			}
		}
		a.seats[id] = seat
	}
	return a, nil
}

func (a *CMUXCodex) Close() error {
	if a == nil || a.api == nil {
		return nil
	}
	return a.api.Close()
}

func (a *CMUXCodex) visibleSeat(ctx context.Context, binding store.SurfaceRegistration, cwd string) (cmuxCodexSeat, cmuxCodexState, error) {
	evidence := a.transport.capture(ctx, []string{"surface", "resume", "show", "--surface", binding.SurfaceID, "--json"}, binding)
	var observed struct {
		SurfaceRef   string `json:"surface_ref"`
		WorkspaceRef string `json:"workspace_ref"`
		Resume       struct {
			Kind       string `json:"kind"`
			Checkpoint string `json:"checkpoint_id"`
			Cwd        string `json:"cwd"`
		} `json:"resume_binding"`
	}
	if evidence.ExitCode != 0 || evidence.Truncated || uniqueJSON([]byte(evidence.Stdout)) != nil || json.Unmarshal([]byte(evidence.Stdout), &observed) != nil ||
		binding.Tool != "codex" || observed.SurfaceRef != binding.SurfaceRef || observed.WorkspaceRef != binding.WorkspaceRef || observed.Resume.Kind != "codex" ||
		!identityText(observed.Resume.Checkpoint) || observed.Resume.Cwd != cwd {
		return cmuxCodexSeat{}, cmuxCodexState{}, codexWorkflowError("CODEX_VISIBLE_BINDING_MISMATCH", "codex.visibility", "cmux does not show the expected Codex thread, cwd and surface binding")
	}
	thread, err := a.api.threadRead(ctx, codexThreadReadParams{ThreadID: observed.Resume.Checkpoint})
	if err != nil {
		return cmuxCodexSeat{}, cmuxCodexState{}, codexWorkflowError("CODEX_THREAD_READ_FAILED", "codex.thread", "Codex app-server could not verify the visible thread")
	}
	validStatus := thread.Status.Type == "active" || thread.Status.Type == "idle" || a.codexBinary != "" && thread.Status.Type == "notLoaded"
	if thread.ID != observed.Resume.Checkpoint || thread.Cwd != cwd || !validStatus {
		return cmuxCodexSeat{}, cmuxCodexState{}, codexWorkflowError("CODEX_THREAD_MISMATCH", "codex.thread", "Codex app-server thread identity, cwd or status differs from the visible checkpoint")
	}
	if a.codexBinary != "" {
		return cmuxCodexSeat{binding: binding, thread: thread.ID}, cmuxCodexState{thread: thread}, nil
	}
	queue, err := a.api.threadQueueList(ctx, codexThreadQueueListParams{ThreadID: thread.ID, Limit: 1})
	if err != nil {
		return cmuxCodexSeat{}, cmuxCodexState{}, codexWorkflowError("CODEX_QUEUE_UNAVAILABLE", "codex.app_server", "Codex app-server queue API is unavailable")
	}
	return cmuxCodexSeat{binding: binding, thread: thread.ID}, cmuxCodexState{thread: thread, queueLen: len(queue.Data)}, nil
}

func (*CMUXCodex) SupportsFresh() bool { return false }

func (*CMUXCodex) ManagedSessionAPI() bool { return true }

func (*CMUXCodex) Reset(context.Context, ResetRequest) (NativeBinding, error) {
	return NativeBinding{}, codexWorkflowError("CODEX_FRESH_UNSUPPORTED", "session.reset", "Codex native workflow supports persistent sessions only")
}

func (*CMUXCodex) WaitReady(context.Context, ResetRequest, NativeBinding) (Registration, error) {
	return Registration{}, codexWorkflowError("CODEX_FRESH_UNSUPPORTED", "session.ready", "Codex native workflow cannot confirm a fresh session")
}

func (a *CMUXCodex) boundSeat(s SeatSnapshot, allowBusy bool) (cmuxCodexSeat, error) {
	seat, ok := a.seats[s.AgentID]
	validStatus := s.Status == Ready || allowBusy && s.Status == Busy
	if !ok || s.Tool != "codex" || !validStatus || s.Native.SessionID != seat.thread || s.Native.WorkspaceID != seat.binding.WorkspaceID || s.Native.SurfaceID != seat.binding.SurfaceID {
		return cmuxCodexSeat{}, codexWorkflowError("CODEX_SEAT_MISMATCH", "codex.seat", "Codex seat, thread or surface binding changed")
	}
	return seat, nil
}

func (a *CMUXCodex) inspectThread(ctx context.Context, s SeatSnapshot, allowBusy bool) (cmuxCodexSeat, cmuxCodexState, error) {
	seat, err := a.boundSeat(s, allowBusy)
	if err != nil {
		return cmuxCodexSeat{}, cmuxCodexState{}, err
	}
	visible, thread, err := a.visibleSeat(ctx, seat.binding, a.config.Agents[s.AgentID].Cwd)
	if err != nil {
		return cmuxCodexSeat{}, cmuxCodexState{}, err
	}
	if visible.thread != seat.thread {
		return cmuxCodexSeat{}, cmuxCodexState{}, codexWorkflowError("CODEX_THREAD_MISMATCH", "codex.thread", "visible Codex thread changed")
	}
	return seat, thread, nil
}

func (a *CMUXCodex) Inspect(ctx context.Context, s SeatSnapshot) (InputState, error) {
	_, state, err := a.inspectThread(ctx, s, false)
	if err != nil {
		return InputState{}, err
	}
	busy := state.thread.Status.Type == "active" || state.queueLen != 0
	if a.codexBinary != "" {
		// The native queue CLI safely appends behind an active turn or existing
		// queued input in the visible TUI. The read-only stdio app-server reports
		// that independently owned thread as notLoaded.
		busy = false
	}
	return InputState{Actor: seatActor(s), Native: s.Native, Verified: true, Busy: busy}, nil
}

func (a *CMUXCodex) resultPath(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(a.runDir, "cmux-codex-result-"+hex.EncodeToString(sum[:])+".json")
}

func codexClientUserMessageID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "agentflow-" + hex.EncodeToString(sum[:16])
}

func codexSubmissionChannel(turnID string) string {
	return "codex-app-server:" + turnID
}

func submitCodexQueue(ctx context.Context, binary, threadID, prompt string) error {
	turn, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(turn, binary, "queue", "--thread", threadID, "--message", prompt)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		return codexWorkflowError("CODEX_SUBMIT_UNKNOWN", "workflow.dispatch", "Codex queue command failed or timed out; prompt was not resent")
	}
	return nil
}

func (a *CMUXCodex) Submit(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	state, err := a.Inspect(ctx, s)
	if err != nil {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "INPUT_UNVERIFIED", Err: err}
	}
	if state.Busy {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "SEAT_BUSY"}
	}
	if m.RunID != s.RunID || m.Recipient != s.AgentID || m.Kind != "assign" {
		return Submission{}, &SubmitNotAttemptedError{Coordination: "BINDING_UNVERIFIED", Err: codexWorkflowError("CODEX_SUBMIT_BLOCKED", "workflow.dispatch", "Codex assignment identity differs")}
	}
	seat := a.seats[s.AgentID]
	capture := cmuxCodexCapture{Seat: s, MessageID: m.ID, ThreadID: seat.thread, ClientUserMessageID: codexClientUserMessageID(m.ID)}
	if err := writePrivateJSON(a.resultPath(m.ID), capture, true); err != nil {
		return Submission{}, codexWorkflowError("CODEX_CAPTURE_EXISTS", "workflow.dispatch", "private Codex submission capture already exists or could not be created; prompt was not sent")
	}
	role := a.config.Agents[s.AgentID]
	prompt := "AgentFlow dispatch ID: " + m.ID + "\n" + workflowNativePrompt(m.Body) + "\nRole instructions for this assignment:\n" + role.Prompt + "\nThe current user task governs scope. Return exactly the result JSON specified above."
	if a.codexBinary != "" {
		capture.QueueID = "native-cli"
		capture.StartRequested = true
		if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
			return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "Codex queue intent could not be retained; prompt was not sent")
		}
		if err := submitCodexQueue(ctx, a.codexBinary, seat.thread, prompt); err != nil {
			capture.Failure = "codex queue response unavailable"
			_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
			return Submission{}, err
		}
		return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: "codex-native-queue:" + capture.ClientUserMessageID}, nil
	}
	queued, err := a.api.threadQueueAdd(ctx, codexThreadQueueAddParams{ThreadID: seat.thread, ClientUserMessageID: capture.ClientUserMessageID, Input: []codexUserInput{{Type: "text", Text: prompt}}})
	if err != nil {
		capture.Failure = "thread/queue/add response unavailable"
		_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
		return Submission{}, codexWorkflowError("CODEX_SUBMIT_UNKNOWN", "workflow.dispatch", "Codex queue response was unavailable; prompt was not resent")
	}
	if !identityText(queued.ID) || queued.ClientUserMessageID != capture.ClientUserMessageID {
		capture.Failure = "thread/queue/add identity mismatch"
		_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
		return Submission{}, codexWorkflowError("CODEX_QUEUE_MISMATCH", "workflow.dispatch", "Codex returned an invalid queued submission identity; prompt was not resent")
	}
	capture.QueueID = queued.ID
	if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
		return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "Codex queue was accepted but its private receipt could not be updated; prompt was not resent")
	}
	items, err := a.listItems(ctx, capture.ThreadID, "", "desc")
	if err == nil {
		if observedTurn, correlationErr := turnForClient(items, capture.ClientUserMessageID, capture.MessageID); correlationErr != nil {
			return Submission{}, correlationErr
		} else if observedTurn != "" {
			capture.TurnID = observedTurn
			if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
				return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "automatically started Codex turn could not be retained")
			}
			return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: codexSubmissionChannel(observedTurn)}, nil
		}
	}
	capture.StartRequested = true
	if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
		return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "Codex queue start intent could not be retained; queue operation was not started")
	}
	turn, err := a.api.threadQueueStart(ctx, codexThreadQueueStartParams{ThreadID: seat.thread, QueuedSubmissionID: capture.QueueID})
	if err != nil {
		capture.Failure = "thread/queue/start response unavailable"
		_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
		return Submission{}, codexWorkflowError("CODEX_START_UNKNOWN", "workflow.dispatch", "Codex turn start response was unavailable; queue operation was not repeated")
	}
	if !identityText(turn.ID) {
		capture.Failure = "thread/queue/start identity mismatch"
		_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
		return Submission{}, codexWorkflowError("CODEX_TURN_MISMATCH", "workflow.dispatch", "Codex returned an invalid turn identity; queue operation was not repeated")
	}
	capture.TurnID = turn.ID
	if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
		return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "Codex turn started but its private receipt could not be updated; queue operation was not repeated")
	}
	return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: codexSubmissionChannel(turn.ID)}, nil
}

func (a *CMUXCodex) readCapture(s SeatSnapshot, m store.Message) (cmuxCodexCapture, error) {
	path := a.resultPath(m.ID)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > cmuxCodexMaxText {
		return cmuxCodexCapture{}, codexWorkflowError("CODEX_CAPTURE_INVALID", "workflow.capture", "private Codex submission capture is unavailable or invalid")
	}
	f, err := os.Open(path)
	if err != nil {
		return cmuxCodexCapture{}, codexWorkflowError("CODEX_CAPTURE_INVALID", "workflow.capture", "private Codex submission capture is unavailable or invalid")
	}
	defer f.Close()
	var capture cmuxCodexCapture
	decoder := json.NewDecoder(io.LimitReader(f, cmuxCodexMaxText+1))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&capture) != nil || decoder.Decode(new(any)) != io.EOF || m.RunID != s.RunID || m.Recipient != s.AgentID || m.Kind != "assign" || capture.MessageID != m.ID || capture.ThreadID != s.Native.SessionID || capture.ClientUserMessageID != codexClientUserMessageID(m.ID) || capture.Seat.Tool != "codex" || seatActor(capture.Seat) != seatActor(s) || capture.Seat.Native != s.Native {
		return cmuxCodexCapture{}, codexWorkflowError("CODEX_CAPTURE_INVALID", "workflow.capture", "private Codex submission capture does not match the assignment")
	}
	return capture, nil
}

func (a *CMUXCodex) queueMatches(ctx context.Context, threadID, clientID string) ([]codexQueuedSubmission, error) {
	var matches []codexQueuedSubmission
	cursor := ""
	seen := map[string]bool{}
	for range cmuxCodexMaxPages {
		page, err := a.api.threadQueueList(ctx, codexThreadQueueListParams{ThreadID: threadID, Cursor: cursor, Limit: cmuxCodexPageLimit})
		if err != nil {
			return nil, codexWorkflowError("CODEX_QUEUE_READ_FAILED", "workflow.dispatch", "Codex queued submissions could not be reconciled")
		}
		for _, queued := range page.Data {
			if queued.ClientUserMessageID == clientID {
				matches = append(matches, queued)
			}
		}
		if page.NextCursor == nil {
			return matches, nil
		}
		next := *page.NextCursor
		if next == "" || seen[next] {
			break
		}
		seen[next], cursor = true, next
	}
	return nil, codexWorkflowError("CODEX_PAGINATION_LIMIT", "workflow.dispatch", "Codex queue reconciliation exceeded its bounded page limit")
}

func (a *CMUXCodex) listItems(ctx context.Context, threadID, turnID, direction string) ([]codexThreadItemEntry, error) {
	var entries []codexThreadItemEntry
	cursor := ""
	seen := map[string]bool{}
	for range cmuxCodexMaxPages {
		page, err := a.api.threadItemsList(ctx, codexThreadItemsListParams{ThreadID: threadID, TurnID: turnID, Cursor: cursor, Limit: cmuxCodexPageLimit, SortDirection: direction})
		if err != nil {
			return nil, codexWorkflowError("CODEX_ITEMS_READ_FAILED", "workflow.result", "Codex thread items could not be read")
		}
		entries = append(entries, page.Data...)
		if page.NextCursor == nil {
			return entries, nil
		}
		next := *page.NextCursor
		if next == "" || seen[next] {
			break
		}
		seen[next], cursor = true, next
	}
	return nil, codexWorkflowError("CODEX_PAGINATION_LIMIT", "workflow.result", "Codex item lookup exceeded its bounded page limit")
}

func turnForClient(entries []codexThreadItemEntry, clientID, messageID string) (string, error) {
	turnID := ""
	marker := "AgentFlow dispatch ID: " + messageID + "\n"
	for _, entry := range entries {
		if entry.Item.Type != "userMessage" {
			continue
		}
		matched := entry.Item.ClientID == clientID
		for _, content := range entry.Item.Content {
			matched = matched || content.Type == "text" && strings.HasPrefix(content.Text, marker)
		}
		if !matched {
			continue
		}
		if !identityText(entry.TurnID) || turnID != "" && turnID != entry.TurnID {
			return "", codexWorkflowError("CODEX_CORRELATION_AMBIGUOUS", "workflow.dispatch", "client message identity matched multiple or invalid Codex turns")
		}
		turnID = entry.TurnID
	}
	return turnID, nil
}

// ResolveSubmission is provider-read-only. It correlates the precommitted
// client message ID with queue and item history and returns the exact channel
// identity needed for store confirmation. It never repeats queue writes.
func (a *CMUXCodex) ResolveSubmission(ctx context.Context, s SeatSnapshot, m store.Message) (Submission, error) {
	capture, err := a.readCapture(s, m)
	if err != nil {
		return Submission{}, err
	}
	if _, _, err := a.inspectThread(ctx, s, true); err != nil {
		return Submission{}, err
	}
	if a.codexBinary != "" {
		items, err := a.listItems(ctx, capture.ThreadID, "", "desc")
		if err != nil {
			return Submission{}, err
		}
		capture.TurnID, err = turnForClient(items, capture.ClientUserMessageID, capture.MessageID)
		if err != nil {
			return Submission{}, err
		}
		if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
			return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "reconciled Codex submission identity could not be retained")
		}
		if capture.TurnID != "" {
			return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: codexSubmissionChannel(capture.TurnID)}, nil
		}
		return Submission{}, codexWorkflowError("CODEX_SUBMIT_UNKNOWN", "workflow.dispatch", "no matching Codex turn is confirmed; prompt was not resent")
	}
	startWasAttempted := capture.StartRequested
	queues, err := a.queueMatches(ctx, capture.ThreadID, capture.ClientUserMessageID)
	if err != nil {
		return Submission{}, err
	}
	if len(queues) > 1 {
		return Submission{}, codexWorkflowError("CODEX_CORRELATION_AMBIGUOUS", "workflow.dispatch", "client message identity matched multiple Codex queued submissions")
	}
	if len(queues) == 1 {
		if !identityText(queues[0].ID) || capture.QueueID != "" && capture.QueueID != queues[0].ID {
			return Submission{}, codexWorkflowError("CODEX_QUEUE_MISMATCH", "workflow.dispatch", "Codex queued submission differs from the private receipt")
		}
		capture.QueueID = queues[0].ID
	}
	items, err := a.listItems(ctx, capture.ThreadID, "", "desc")
	if err != nil {
		return Submission{}, err
	}
	observedTurn, err := turnForClient(items, capture.ClientUserMessageID, capture.MessageID)
	if err != nil {
		return Submission{}, err
	}
	if observedTurn != "" {
		if capture.TurnID != "" && capture.TurnID != observedTurn {
			return Submission{}, codexWorkflowError("CODEX_TURN_MISMATCH", "workflow.dispatch", "Codex turn differs from the private receipt")
		}
		capture.TurnID = observedTurn
	}
	if capture.TurnID == "" && capture.QueueID != "" && !startWasAttempted {
		// queue/add returned ambiguously, but queue/list now proves the exact
		// submission exists. No start was attempted, so starting this known queue
		// item is a continuation, not a replay of an uncertain mutation.
		if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
			return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "reconciled Codex queue identity could not be retained")
		}
		capture.StartRequested = true
		if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
			return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "Codex queue start intent could not be retained")
		}
		turn, startErr := a.api.threadQueueStart(ctx, codexThreadQueueStartParams{ThreadID: capture.ThreadID, QueuedSubmissionID: capture.QueueID})
		if startErr != nil {
			capture.Failure = "thread/queue/start response unavailable"
			_ = writePrivateJSON(a.resultPath(m.ID), capture, false)
			return Submission{}, codexWorkflowError("CODEX_START_UNKNOWN", "workflow.dispatch", "Codex turn start response was unavailable; queue operation was not repeated")
		}
		if !identityText(turn.ID) {
			return Submission{}, codexWorkflowError("CODEX_TURN_MISMATCH", "workflow.dispatch", "Codex returned an invalid turn identity; queue operation was not repeated")
		}
		capture.TurnID = turn.ID
	}
	if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
		return Submission{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.dispatch", "reconciled Codex submission identity could not be retained")
	}
	if capture.TurnID != "" {
		return Submission{Actor: seatActor(s), Native: s.Native, Accepted: true, Channel: codexSubmissionChannel(capture.TurnID)}, nil
	}
	if capture.QueueID != "" {
		return Submission{}, codexWorkflowError("CODEX_SUBMIT_QUEUED", "workflow.dispatch", "Codex queued submission is confirmed but no started turn is visible; queue operation was not repeated")
	}
	return Submission{}, codexWorkflowError("CODEX_SUBMIT_UNKNOWN", "workflow.dispatch", "no matching Codex queue or turn is confirmed; prompt was not resent")
}

func (a *CMUXCodex) findTurn(ctx context.Context, threadID, turnID string) (codexTurn, bool, error) {
	cursor := ""
	seen := map[string]bool{}
	for range cmuxCodexMaxPages {
		page, err := a.api.threadTurnsList(ctx, codexThreadTurnsListParams{ThreadID: threadID, Cursor: cursor, Limit: cmuxCodexPageLimit, SortDirection: "desc", ItemsView: "notLoaded"})
		if err != nil {
			return codexTurn{}, false, codexWorkflowError("CODEX_TURNS_READ_FAILED", "workflow.result", "Codex turns could not be read")
		}
		for _, turn := range page.Data {
			if turn.ID == turnID {
				return turn, true, nil
			}
		}
		if page.NextCursor == nil {
			return codexTurn{}, false, nil
		}
		next := *page.NextCursor
		if next == "" || seen[next] {
			break
		}
		seen[next], cursor = true, next
	}
	return codexTurn{}, false, codexWorkflowError("CODEX_PAGINATION_LIMIT", "workflow.result", "Codex turn lookup exceeded its bounded page limit")
}

func cmuxCodexFinalText(entries []codexThreadItemEntry, turnID string) (string, error) {
	last, final := "", ""
	for _, entry := range entries {
		if entry.TurnID != turnID || entry.Item.Type != "agentMessage" {
			continue
		}
		if len(last)+len(entry.Item.Text) > cmuxCodexMaxText {
			return "", codexWorkflowError("CODEX_RESULT_TOO_LARGE", "workflow.result", "Codex final result exceeds the private capture limit")
		}
		last = entry.Item.Text
		if entry.Item.Phase == "final_answer" {
			final = entry.Item.Text
		}
	}
	if final != "" {
		return final, nil
	}
	if last == "" {
		return "", codexWorkflowError("CODEX_FINAL_ANSWER_MISSING", "workflow.result", "completed Codex turn has no agent message")
	}
	return last, nil
}

func (a *CMUXCodex) WorkflowReply(ctx context.Context, s SeatSnapshot, m store.Message, c loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	if ctx.Err() != nil || c.DispatchID != m.ID {
		return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_RESULT_MISMATCH", "workflow.result", "Codex result dispatch identity differs")
	}
	capture, err := a.readCapture(s, m)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, err
	}
	if _, _, err := a.inspectThread(ctx, s, true); err != nil {
		return ReplyMessage{}, loopcore.Event{}, err
	}
	if !capture.Completed {
		if capture.TurnID == "" {
			items, err := a.listItems(ctx, capture.ThreadID, "", "desc")
			if err != nil {
				return ReplyMessage{}, loopcore.Event{}, err
			}
			capture.TurnID, err = turnForClient(items, capture.ClientUserMessageID, capture.MessageID)
			if err != nil {
				return ReplyMessage{}, loopcore.Event{}, err
			}
			if capture.TurnID == "" {
				return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
			}
		}
		turn, found, err := a.findTurn(ctx, capture.ThreadID, capture.TurnID)
		if err != nil {
			return ReplyMessage{}, loopcore.Event{}, err
		}
		if !found {
			return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
		}
		switch turn.Status {
		case "completed":
		case "failed":
			return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_TURN_FAILED", "workflow.result", "Codex turn failed; inspect the private worker session")
		case "interrupted":
			return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_TURN_INTERRUPTED", "workflow.result", "Codex turn was interrupted; inspect the private worker session")
		case "inProgress", "pending", "queued":
			return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
		default:
			return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_TURN_STATUS_INVALID", "workflow.result", "Codex returned an unknown turn status")
		}
		items, err := a.listItems(ctx, capture.ThreadID, capture.TurnID, "asc")
		if err != nil {
			return ReplyMessage{}, loopcore.Event{}, err
		}
		observedTurn, err := turnForClient(items, capture.ClientUserMessageID, capture.MessageID)
		if err != nil || observedTurn != capture.TurnID {
			return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_TURN_MISMATCH", "workflow.result", "completed Codex turn does not contain the correlated user message")
		}
		capture.FinalText, err = cmuxCodexFinalText(items, capture.TurnID)
		if err != nil {
			return ReplyMessage{}, loopcore.Event{}, err
		}
		capture.Completed = true
		if err := writePrivateJSON(a.resultPath(m.ID), capture, false); err != nil {
			return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("CODEX_CAPTURE_WRITE_FAILED", "workflow.result", "Codex final result could not be retained in its private capture")
		}
	}
	reply, event, err := workflowNativeReply("codex-app-server:", capture.FinalText, s, m, c)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, codexWorkflowError("WORKFLOW_RESULT_INVALID", "workflow.result", "worker final result is not valid workflow JSON; inspect retained private result capture")
	}
	return reply, event, nil
}

var _ cmuxCodexAPI = (*codexAPI)(nil)
var _ ResetAdapter = (*CMUXCodex)(nil)
var _ SubmitAdapter = (*CMUXCodex)(nil)
var _ WorkflowResultAdapter = (*CMUXCodex)(nil)
