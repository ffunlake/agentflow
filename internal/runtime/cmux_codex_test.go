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
)

type fakeCodexWorkflowAPI struct {
	thread     codexThread
	queues     []codexQueuedSubmission
	turns      []codexTurn
	items      []codexThreadItemEntry
	addErr     error
	startErr   error
	addCalls   int
	startCalls int
	autoStart  bool
	queueErr   error
	lastAdd    codexThreadQueueAddParams
	lastStart  codexThreadQueueStartParams
	loopItems  bool
	closed     bool
}

func (f *fakeCodexWorkflowAPI) threadRead(context.Context, codexThreadReadParams) (codexThread, error) {
	return f.thread, nil
}

func (f *fakeCodexWorkflowAPI) threadQueueAdd(_ context.Context, p codexThreadQueueAddParams) (codexQueuedSubmission, error) {
	f.addCalls++
	f.lastAdd = p
	if f.addErr != nil {
		return codexQueuedSubmission{}, f.addErr
	}
	queued := codexQueuedSubmission{ID: "queue-1", ClientUserMessageID: p.ClientUserMessageID}
	f.queues = append(f.queues, queued)
	if f.autoStart {
		f.items = append(f.items, codexThreadItemEntry{TurnID: "turn-auto", Item: codexThreadItem{ID: "user-auto", Type: "userMessage", ClientID: p.ClientUserMessageID}})
	}
	return queued, nil
}

func (f *fakeCodexWorkflowAPI) threadQueueList(context.Context, codexThreadQueueListParams) (codexQueuedSubmissionPage, error) {
	if f.queueErr != nil {
		return codexQueuedSubmissionPage{}, f.queueErr
	}
	return codexQueuedSubmissionPage{Data: append([]codexQueuedSubmission(nil), f.queues...)}, nil
}

func (f *fakeCodexWorkflowAPI) threadQueueStart(_ context.Context, p codexThreadQueueStartParams) (codexTurn, error) {
	f.startCalls++
	f.lastStart = p
	if f.startErr != nil {
		return codexTurn{}, f.startErr
	}
	return codexTurn{ID: "turn-1", Status: "inProgress"}, nil
}

func (f *fakeCodexWorkflowAPI) threadTurnsList(context.Context, codexThreadTurnsListParams) (codexTurnPage, error) {
	return codexTurnPage{Data: append([]codexTurn(nil), f.turns...)}, nil
}

func (f *fakeCodexWorkflowAPI) threadItemsList(_ context.Context, p codexThreadItemsListParams) (codexThreadItemPage, error) {
	data := make([]codexThreadItemEntry, 0, len(f.items))
	for _, item := range f.items {
		if p.TurnID == "" || p.TurnID == item.TurnID {
			data = append(data, item)
		}
	}
	if f.loopItems {
		cursor := "same"
		return codexThreadItemPage{Data: data, NextCursor: &cursor}, nil
	}
	return codexThreadItemPage{Data: data}, nil
}

func (f *fakeCodexWorkflowAPI) Close() error { f.closed = true; return nil }

func codexCMUXBinary(t *testing.T, kind, checkpoint, cwd string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cmux")
	body := "#!/bin/sh\ncat <<'EOF'\n" + `{"surface_ref":"surface:81","workspace_ref":"workspace:71","resume_binding":{"kind":"` + kind + `","checkpoint_id":"` + checkpoint + `","cwd":"` + cwd + `"}}` + "\nEOF\n"
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func codexAdapterFixture(t *testing.T) (*CMUXCodex, *fakeCodexWorkflowAPI, SeatSnapshot, store.Message) {
	t.Helper()
	runDir := t.TempDir()
	if err := os.Chmod(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	binding := store.SurfaceRegistration{RunID: "run", AgentID: "builder", Generation: 1, Tool: "codex", WorkspaceID: workflowWorkspaceID, WorkspaceRef: "workspace:71", SurfaceID: "30000000-0000-0000-0000-000000000002", SurfaceRef: "surface:81"}
	api := &fakeCodexWorkflowAPI{thread: codexThread{ID: "thread-1", Cwd: cwd, Status: codexThreadStatus{Type: "idle"}}}
	a := &CMUXCodex{
		transport: &CMUXTransport{binary: codexCMUXBinary(t, "codex", "thread-1", cwd)},
		runDir:    runDir,
		config: &config.Resolved{Agents: map[string]config.ResolvedAgent{
			"builder": {Tool: "codex", Cwd: cwd, Role: "developer", Prompt: "Implement and verify the assignment.", Session: "persistent"},
		}},
		api:   api,
		seats: map[string]cmuxCodexSeat{"builder": {binding: binding, thread: "thread-1"}},
	}
	t.Cleanup(func() { _ = a.Close() })
	s := SeatSnapshot{RunID: "run", AgentID: "builder", Generation: 1, Tool: "codex", Status: Ready, Native: NativeBinding{SessionID: "thread-1", WorkspaceID: binding.WorkspaceID, SurfaceID: binding.SurfaceID}}
	body, _ := json.Marshal(loopcore.Intent{Revision: 1, Recipient: "builder", Purpose: "execute", Instruction: "build", Acceptance: []string{"tests pass"}, HandoffRequired: true})
	m := store.Message{RunID: "run", ID: "message-one", Sender: "main", SenderGeneration: 1, Recipient: "builder", Kind: "assign", Body: string(body)}
	return a, api, s, m
}

func TestCMUXCodexSubmitStartsExactQueueAndNeverReplaysCapture(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	submission, err := a.Submit(t.Context(), seat, message)
	if err != nil || !submission.Accepted || submission.Channel != "codex-app-server:turn-1" {
		t.Fatal(submission, err)
	}
	wantClient := codexClientUserMessageID(message.ID)
	if api.addCalls != 1 || api.startCalls != 1 || api.lastAdd.ThreadID != "thread-1" || api.lastAdd.ClientUserMessageID != wantClient || api.lastStart != (codexThreadQueueStartParams{ThreadID: "thread-1", QueuedSubmissionID: "queue-1"}) {
		t.Fatal("unexpected queue calls", api.lastAdd, api.lastStart)
	}
	if len(api.lastAdd.Input) != 1 || api.lastAdd.Input[0].Type != "text" || !strings.Contains(api.lastAdd.Input[0].Text, "AgentFlow result protocol") || !strings.Contains(api.lastAdd.Input[0].Text, "Role instructions for this assignment:\nImplement and verify") {
		t.Fatal("prompt omitted workflow or role instructions")
	}
	capture, err := a.readCapture(seat, message)
	if err != nil || capture.QueueID != "queue-1" || capture.TurnID != "turn-1" {
		t.Fatal(capture, err)
	}
	if _, err := a.Submit(t.Context(), seat, message); err == nil {
		t.Fatal("immutable capture allowed a repeated submission")
	}
	if api.addCalls != 1 || api.startCalls != 1 {
		t.Fatal("repeated native mutation", api.addCalls, api.startCalls)
	}
}

func TestCMUXCodexNativeQueueSubmitReconcileAndNoReplay(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	binary := buildFakeCodexProxy(t)
	a.codexBinary = binary
	queuePath := filepath.Join(t.TempDir(), "queue-prompt")
	queueState := filepath.Join(t.TempDir(), "queue-count")
	t.Setenv("CODEX_FAKE_QUEUE", queuePath)
	t.Setenv("CODEX_FAKE_QUEUE_STATE", queueState)
	submission, err := a.Submit(t.Context(), seat, message)
	if err != nil || !submission.Accepted || !strings.HasPrefix(submission.Channel, "codex-native-queue:") {
		t.Fatal(submission, err)
	}
	prompt, err := os.ReadFile(queuePath)
	if err != nil || !strings.HasPrefix(string(prompt), "AgentFlow dispatch ID: "+message.ID+"\n") {
		t.Fatal("native queue did not receive the dispatch marker", err)
	}
	api.items = []codexThreadItemEntry{{TurnID: "turn-native", Item: codexThreadItem{Type: "userMessage", Content: []codexUserInput{{Type: "text", Text: string(prompt)}}}}}
	resolved, err := a.ResolveSubmission(t.Context(), seat, message)
	if err != nil || resolved.Channel != "codex-app-server:turn-native" {
		t.Fatal(resolved, err)
	}
	if _, err := a.Submit(t.Context(), seat, message); err == nil {
		t.Fatal("native submission capture allowed replay")
	}
	count, _ := os.ReadFile(queueState)
	if strings.TrimSpace(string(count)) != "1" {
		t.Fatal("native queue was invoked more than once", string(count))
	}
}

func TestCMUXCodexNativeQueueFailureIsNotReplayed(t *testing.T) {
	a, _, seat, message := codexAdapterFixture(t)
	a.codexBinary = buildFakeCodexProxy(t)
	queueState := filepath.Join(t.TempDir(), "queue-count")
	t.Setenv("CODEX_FAKE_QUEUE_STATE", queueState)
	t.Setenv("CODEX_FAKE_QUEUE_FAIL", "1")
	if _, err := a.Submit(t.Context(), seat, message); err == nil {
		t.Fatal("failed native queue was accepted")
	}
	if _, err := a.Submit(t.Context(), seat, message); err == nil {
		t.Fatal("unknown native queue was replayed")
	}
	count, _ := os.ReadFile(queueState)
	if strings.TrimSpace(string(count)) != "1" {
		t.Fatal("failed native queue was invoked more than once", string(count))
	}
}

func TestCodexDispatchMarkerRejectsMultipleTurns(t *testing.T) {
	marker := "AgentFlow dispatch ID: dispatch-1\nbody"
	entries := []codexThreadItemEntry{
		{TurnID: "turn-1", Item: codexThreadItem{Type: "userMessage", Content: []codexUserInput{{Type: "text", Text: marker}}}},
		{TurnID: "turn-2", Item: codexThreadItem{Type: "userMessage", Content: []codexUserInput{{Type: "text", Text: marker}}}},
	}
	if _, err := turnForClient(entries, "client", "dispatch-1"); err == nil {
		t.Fatal("duplicate dispatch marker was accepted")
	}
}

func TestCMUXCodexSubmitAcceptsTurnAutomaticallyStartedAfterQueueAdd(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	api.autoStart = true
	submission, err := a.Submit(t.Context(), seat, message)
	if err != nil || !submission.Accepted || submission.Channel != "codex-app-server:turn-auto" {
		t.Fatal(submission, err)
	}
	if api.addCalls != 1 || api.startCalls != 0 {
		t.Fatal("automatically started turn raced with explicit start", api.addCalls, api.startCalls)
	}
}

func TestCMUXCodexInspectUsesVisibleThreadStatus(t *testing.T) {
	a, api, seat, _ := codexAdapterFixture(t)
	state, err := a.Inspect(t.Context(), seat)
	if err != nil || !state.Verified || state.Busy {
		t.Fatal(state, err)
	}
	api.thread.Status.Type = "active"
	state, err = a.Inspect(t.Context(), seat)
	if err != nil || !state.Busy {
		t.Fatal(state, err)
	}
	api.thread.Status.Type = "idle"
	api.queues = []codexQueuedSubmission{{ID: "user-queued", ClientUserMessageID: "other"}}
	state, err = a.Inspect(t.Context(), seat)
	if err != nil || !state.Busy {
		t.Fatal("existing Codex queue was not protected", state, err)
	}
	api.queues = nil
	api.thread.ID = "other-thread"
	if _, err := a.Inspect(t.Context(), seat); err == nil {
		t.Fatal("app-server thread mismatch was accepted")
	}
}

func TestCMUXCodexResolveSubmissionReadsQueueAndItemsWithoutMutation(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	clientID := codexClientUserMessageID(message.ID)
	capture := cmuxCodexCapture{Seat: seat, MessageID: message.ID, ThreadID: seat.Native.SessionID, ClientUserMessageID: clientID, Failure: "private provider detail"}
	if err := writePrivateJSON(a.resultPath(message.ID), capture, true); err != nil {
		t.Fatal(err)
	}
	api.queues = []codexQueuedSubmission{{ID: "queue-recovered", ClientUserMessageID: clientID}}
	api.items = []codexThreadItemEntry{{TurnID: "turn-recovered", Item: codexThreadItem{ID: "user-1", Type: "userMessage", ClientID: clientID}}}
	resolved, err := a.ResolveSubmission(t.Context(), seat, message)
	if err != nil || !resolved.Accepted || resolved.Channel != "codex-app-server:turn-recovered" || resolved.Actor != seatActor(seat) || resolved.Native != seat.Native {
		t.Fatal(resolved, err)
	}
	if api.addCalls != 0 || api.startCalls != 0 {
		t.Fatal("reconciliation performed a mutation")
	}
	updated, err := a.readCapture(seat, message)
	if err != nil || updated.QueueID != "queue-recovered" || updated.TurnID != "turn-recovered" {
		t.Fatal(updated, err)
	}
}

func TestCMUXCodexLostStartResponseReconcilesWithoutReplay(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	api.startErr = errors.New("private provider failure")
	if _, err := a.Submit(t.Context(), seat, message); err == nil || strings.Contains(err.Error(), "private provider failure") {
		t.Fatal(err)
	}
	clientID := codexClientUserMessageID(message.ID)
	api.items = []codexThreadItemEntry{{TurnID: "turn-recovered", Item: codexThreadItem{Type: "userMessage", ClientID: clientID}}}
	resolved, err := a.ResolveSubmission(t.Context(), seat, message)
	if err != nil || !resolved.Accepted || resolved.Channel != "codex-app-server:turn-recovered" {
		t.Fatal(resolved, err)
	}
	if api.addCalls != 1 || api.startCalls != 1 {
		t.Fatal("lost response replayed a queue mutation", api.addCalls, api.startCalls)
	}
}

func TestCMUXCodexLostAddResponseStartsRecoveredQueueOnce(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	api.addErr = errors.New("lost add response")
	if _, err := a.Submit(t.Context(), seat, message); err == nil {
		t.Fatal("expected ambiguous add response")
	}
	clientID := codexClientUserMessageID(message.ID)
	api.queues = []codexQueuedSubmission{{ID: "queue-recovered", ClientUserMessageID: clientID}}
	api.addErr = nil
	resolved, err := a.ResolveSubmission(t.Context(), seat, message)
	if err != nil || !resolved.Accepted || resolved.Channel != "codex-app-server:turn-1" {
		t.Fatal(resolved, err)
	}
	if api.addCalls != 1 || api.startCalls != 1 || api.lastStart.QueuedSubmissionID != "queue-recovered" {
		t.Fatal("recovery replayed add or failed to start exact queue", api.addCalls, api.startCalls, api.lastStart)
	}
	if _, err := a.ResolveSubmission(t.Context(), seat, message); err != nil {
		t.Fatal(err)
	}
	if api.startCalls != 1 {
		t.Fatal("reconciliation repeated queue start", api.startCalls)
	}
}

func TestCMUXCodexResolveSubmissionRejectsQueueWithoutTurnAndBoundsPages(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	clientID := codexClientUserMessageID(message.ID)
	if err := writePrivateJSON(a.resultPath(message.ID), cmuxCodexCapture{Seat: seat, MessageID: message.ID, ThreadID: seat.Native.SessionID, ClientUserMessageID: clientID, QueueID: "queue-only", StartRequested: true}, true); err != nil {
		t.Fatal(err)
	}
	api.queues = []codexQueuedSubmission{{ID: "queue-only", ClientUserMessageID: clientID}}
	resolved, err := a.ResolveSubmission(t.Context(), seat, message)
	var diagnostic *store.MessagingError
	if resolved.Accepted || !errors.As(err, &diagnostic) || diagnostic.Code != "CODEX_SUBMIT_QUEUED" || strings.Contains(err.Error(), "private") {
		t.Fatal(resolved, err)
	}
	api.loopItems = true
	_, err = a.ResolveSubmission(t.Context(), seat, message)
	if !errors.As(err, &diagnostic) || diagnostic.Code != "CODEX_PAGINATION_LIMIT" {
		t.Fatal(err)
	}
}

func TestCMUXCodexWorkflowReplyUsesExactCompletedTurnFinalAnswer(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	if _, err := a.Submit(t.Context(), seat, message); err != nil {
		t.Fatal(err)
	}
	seat.Status = Busy
	clientID := codexClientUserMessageID(message.ID)
	final := `{"kind":"handoff","handoff":{"summary":"implemented","evidence":["cmux_codex.go: focused tests pass"],"next":"review"}}`
	api.thread.Status.Type = "active"
	api.turns = []codexTurn{{ID: "unrelated", Status: "completed"}, {ID: "turn-1", Status: "completed"}}
	api.items = []codexThreadItemEntry{
		{TurnID: "turn-1", Item: codexThreadItem{ID: "user-1", Type: "userMessage", ClientID: clientID}},
		{TurnID: "turn-1", Item: codexThreadItem{ID: "draft", Type: "agentMessage", Text: "not final"}},
		{TurnID: "turn-1", Item: codexThreadItem{ID: "final", Type: "agentMessage", Text: final, Phase: "final_answer"}},
		{TurnID: "turn-1", Item: codexThreadItem{ID: "later", Type: "agentMessage", Text: "later non-final"}},
	}
	reply, event, err := a.WorkflowReply(t.Context(), seat, message, loopcore.Cursor{Revision: 1, DispatchID: message.ID})
	if err != nil || reply.RequestID != "codex-app-server:"+message.ID || reply.Body != final || event.Kind != "handoff" {
		t.Fatal(reply, event, err)
	}
	capture, err := a.readCapture(seat, message)
	if err != nil || !capture.Completed || capture.FinalText != final {
		t.Fatal(capture, err)
	}
}

func TestCMUXCodexWorkflowReplyLeavesInProgressTurnPending(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	if _, err := a.Submit(t.Context(), seat, message); err != nil {
		t.Fatal(err)
	}
	seat.Status = Busy
	api.thread.Status.Type = "active"
	api.turns = []codexTurn{{ID: "turn-1", Status: "inProgress"}}
	_, _, err := a.WorkflowReply(t.Context(), seat, message, loopcore.Cursor{Revision: 1, DispatchID: message.ID})
	if !errors.Is(err, ErrWorkflowPending) {
		t.Fatal(err)
	}
}

func TestCMUXCodexWorkflowReplyRejectsFailedInterruptedAndInvalidResult(t *testing.T) {
	for _, test := range []struct {
		name   string
		status string
		text   string
		code   string
	}{
		{name: "failed", status: "failed", code: "CODEX_TURN_FAILED"},
		{name: "interrupted", status: "interrupted", code: "CODEX_TURN_INTERRUPTED"},
		{name: "invalid result", status: "completed", text: "private invalid result", code: "WORKFLOW_RESULT_INVALID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, api, seat, message := codexAdapterFixture(t)
			if _, err := a.Submit(t.Context(), seat, message); err != nil {
				t.Fatal(err)
			}
			seat.Status = Busy
			api.turns = []codexTurn{{ID: "turn-1", Status: test.status}}
			api.items = []codexThreadItemEntry{
				{TurnID: "turn-1", Item: codexThreadItem{Type: "userMessage", ClientID: codexClientUserMessageID(message.ID)}},
				{TurnID: "turn-1", Item: codexThreadItem{Type: "agentMessage", Text: test.text}},
			}
			_, _, err := a.WorkflowReply(t.Context(), seat, message, loopcore.Cursor{Revision: 1, DispatchID: message.ID})
			var diagnostic *store.MessagingError
			if !errors.As(err, &diagnostic) || diagnostic.Code != test.code || strings.Contains(err.Error(), test.text) && test.text != "" {
				t.Fatal(err)
			}
		})
	}
}

func TestCMUXCodexPersistentPolicyAndExplicitResetErrors(t *testing.T) {
	a, _, _, _ := codexAdapterFixture(t)
	if a.SupportsFresh() {
		t.Fatal("Codex advertised fresh sessions")
	}
	for _, err := range []error{
		func() error { _, err := a.Reset(t.Context(), ResetRequest{}); return err }(),
		func() error { _, err := a.WaitReady(t.Context(), ResetRequest{}, NativeBinding{}); return err }(),
	} {
		var diagnostic *store.MessagingError
		if !errors.As(err, &diagnostic) || diagnostic.Code != "CODEX_FRESH_UNSUPPORTED" {
			t.Fatal(err)
		}
	}
}

func TestCMUXCodexConstructorRejectsFreshRecipientBeforeStartingCodex(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runDir := t.TempDir()
	if err := os.Chmod(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	resolved := &config.Resolved{Workflow: &config.Workflow{}, Agents: map[string]config.ResolvedAgent{
		"builder": {Tool: "codex", Session: "fresh"},
	}}
	_, err = NewCMUXCodex(t.Context(), &CMUXTransport{db: db}, runDir, resolved, "/definitely/not/a/codex/binary", []string{"builder"})
	var diagnostic *store.MessagingError
	if !errors.As(err, &diagnostic) || diagnostic.Code != "CODEX_FRESH_UNSUPPORTED" {
		t.Fatal(err)
	}
}

func TestCMUXCodexReopensBusyWorkerWithoutResubmission(t *testing.T) {
	a, api, seat, message := codexAdapterFixture(t)
	db, err := store.Open(filepath.Join(a.runDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(t.Context(), store.Run{RunID: "run", ConfigSnapshot: "{}", ConfigDigest: "digest"}); err != nil {
		t.Fatal(err)
	}
	binding := a.seats[seat.AgentID].binding
	binding.LaunchID, binding.Status, binding.NativeReady = "launch", "LAUNCHED", "UNVERIFIED"
	if err := db.RegisterCMUXSurfaces(t.Context(), []store.SurfaceRegistration{binding}); err != nil {
		t.Fatal(err)
	}
	actor := store.MessageActor{RunID: "run", AgentID: seat.AgentID, Generation: 1}
	if err := db.BindCMUXNativeSession(t.Context(), actor, binding, seat.Native.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSeat(t.Context(), store.Seat{RunID: "run", AgentID: "main", Generation: 1, Current: true, Tool: "opencode", Status: "READY"}); err != nil {
		t.Fatal(err)
	}
	record, err := db.StoreMessage(t.Context(), store.MessageCommand{Actor: store.MessageActor{RunID: "run", AgentID: "main", Generation: 1}, RequestID: "dispatch", Recipient: seat.AgentID, Kind: "assign", Session: "persistent", Body: message.Body})
	if err != nil {
		t.Fatal(err)
	}
	message = record.Message
	work, err := db.SessionWork(t.Context(), message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := db.BeginSessionAction(t.Context(), message.ID, work.Seat, "submit", ""); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	if err := writePrivateJSON(codexEndpointPath(a.runDir, seat.AgentID), CodexEndpoint{Binary: "/native/codex", Version: "fixture", Directory: a.config.Agents[seat.AgentID].Cwd, SurfaceID: binding.SurfaceID}, true); err != nil {
		t.Fatal(err)
	}
	a.transport.db = db
	a.config.Workflow = &config.Workflow{}
	if _, err := a.Submit(t.Context(), seat, message); err != nil {
		t.Fatal(err)
	}
	seat.Status = Busy
	api.turns = []codexTurn{{ID: "turn-1", Status: "completed"}}
	api.items = []codexThreadItemEntry{
		{TurnID: "turn-1", Item: codexThreadItem{Type: "userMessage", ClientID: codexClientUserMessageID(message.ID)}},
		{TurnID: "turn-1", Item: codexThreadItem{Type: "agentMessage", Text: `{"kind":"handoff","handoff":{"summary":"done","evidence":["verified"],"next":"review"}}`, Phase: "final_answer"}},
	}
	reopened, err := newCMUXCodexWithAPI(t.Context(), a.transport, a.runDir, a.config, []string{seat.AgentID}, "", api)
	if err != nil {
		t.Fatal("cannot reopen busy worker", err)
	}
	saved, err := db.RecoverySeat(t.Context(), seat.RunID, seat.AgentID)
	if err != nil || saved.Status != "BUSY" || saved.CurrentMessageID != message.ID {
		t.Fatal("reopen replaced in-flight binding", saved, err)
	}
	_, event, err := reopened.WorkflowReply(t.Context(), seat, message, loopcore.Cursor{Revision: 1, DispatchID: message.ID})
	if err != nil || event.Kind != "handoff" {
		t.Fatal(event, err)
	}
	if api.addCalls != 1 || api.startCalls != 1 {
		t.Fatal("reopen resubmitted work", api.addCalls, api.startCalls)
	}
}
