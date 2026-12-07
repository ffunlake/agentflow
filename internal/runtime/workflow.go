package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"agentflow/internal/ipc"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

// WorkflowRunner binds durable workflow events to native dispatch and collection.
// Managed CMUX owners can continue accepted work independently of IPC callers.
type WorkflowRunner struct {
	sessions       *SessionCoordinator
	transport      WorkflowTransportAdapter
	yieldLeadActor bool
	mu             sync.Mutex
	automatic      bool
	active         bool
	lastAutomatic  WorkflowRunResult
}

// ErrWorkflowPending means a submitted turn has not completed yet.
var ErrWorkflowPending = errors.New("workflow result pending")

// EnableAutomatic continues accepted work when a managed coordinator reopens.
// Durable submission claims and native message correlation still prevent replay.
func (r *WorkflowRunner) EnableAutomatic() {
	r.automatic = true
	r.active = r.UsesSessionAPI()
}

func (r *WorkflowRunner) UsesSessionAPI() bool {
	managed, ok := r.sessions.submit.(interface{ ManagedSessionAPI() bool })
	return ok && managed.ManagedSessionAPI()
}

func (r *WorkflowRunner) RunAutomatic(ctx context.Context, actor ipc.Actor) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		r.mu.Lock()
		if r.active {
			out, err := r.status(ctx, actor)
			if err == nil {
				r.drain(ctx, actor, &out)
				r.lastAutomatic = out
			}
		}
		r.mu.Unlock()
	}
}

// WorkflowTransportAdapter addresses already launched surfaces. Dispatch claims
// the existing outbox; Collect may commit only bound structured workflow replies.
// Both operations are foreground and bounded, and never imply native READY.
type WorkflowTransportAdapter interface {
	Dispatch(context.Context, ipc.Actor, string) (store.MessageRecord, bool, error)
	Collect(context.Context, store.Message, loopcore.Cursor) (*store.WorkflowResult, error)
}

func NewWorkflowTransportRunner(db *store.Store, transport WorkflowTransportAdapter) (*WorkflowRunner, error) {
	if db == nil || transport == nil {
		return nil, errors.New("workflow transport requires store and adapter")
	}
	return &WorkflowRunner{sessions: &SessionCoordinator{db: db}, transport: transport}, nil
}

type WorkflowRunResult struct {
	Workflow        store.WorkflowResult
	Dispatch        *store.MessageRecord
	DispatchError   error            // the workflow transaction already committed
	Current         *loopcore.Cursor // latest cursor after native result collection
	ActionRequested bool             // this call crossed a native action claim, not historical SENT
	AwaitingActor   bool             // the dispatch is addressed to the lead; let that seat handle it
	SessionAPI      bool             // this runner verified the visible OpenCode API binding
}

// WorkflowResultAdapter collects a previously completed native turn. It must not
// submit work; SessionCoordinator confirms SENT before this hook is called.
type WorkflowResultAdapter interface {
	WorkflowReply(context.Context, SeatSnapshot, store.Message, loopcore.Cursor) (ReplyMessage, loopcore.Event, error)
}

func NewWorkflowRunner(sessions *SessionCoordinator) (*WorkflowRunner, error) {
	if sessions == nil || sessions.db == nil {
		return nil, errors.New("workflow runner requires a session coordinator")
	}
	managed, yieldLead := sessions.submit.(interface{ ManagedSessionAPI() bool })
	yieldLead = yieldLead && managed.ManagedSessionAPI()
	return &WorkflowRunner{sessions: sessions, yieldLeadActor: yieldLead}, nil
}

func (r *WorkflowRunner) Advance(ctx context.Context, actor ipc.Actor, event loopcore.Event) (WorkflowRunResult, error) {
	return r.tick(ctx, actor, event, nil)
}

func (r *WorkflowRunner) Reply(ctx context.Context, reply ReplyMessage, event loopcore.Event) (WorkflowRunResult, error) {
	if r.transport != nil {
		return WorkflowRunResult{}, &ipc.Error{Code: ipc.InvalidRequest, Message: "cmux workflow replies require bound structured inbox evidence"}
	}
	return r.tick(ctx, reply.Actor, event, &reply)
}

func (r *WorkflowRunner) tick(ctx context.Context, actor ipc.Actor, event loopcore.Event, reply *ReplyMessage) (WorkflowRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	db := r.sessions.db
	before, err := db.WorkflowCursor(ctx, actor.RunID)
	if err != nil {
		return WorkflowRunResult{}, err
	}
	var saved store.WorkflowResult
	if reply == nil {
		if r.transport != nil {
			saved, err = db.AdvanceWorkflow(ctx, messageActor(actor), event)
		} else {
			saved, err = db.AdvanceWorkflowWithSessions(ctx, messageActor(actor), event)
		}
	} else {
		saved, err = db.ReplyWorkflowWithSessions(ctx, store.MessageCommand{Actor: messageActor(actor),
			RequestID: reply.RequestID, Kind: "reply", ReplyTo: reply.MessageID, Body: reply.Body, ReportStatus: reply.Status}, event)
	}
	sessionAPI := r.UsesSessionAPI()
	out := WorkflowRunResult{Workflow: saved, SessionAPI: sessionAPI}
	if err != nil {
		return out, err
	}
	// Exact event retries (including after restart/stop) return the durable
	// receipt only. They never retry a queued, failed or unknown submission.
	if saved.Message == nil || saved.Cursor.Revision <= before.Revision {
		return out, nil
	}
	m := saved.Message
	if r.automatic {
		r.active = true
		r.lastAutomatic = WorkflowRunResult{}
		c := saved.Cursor
		out.Current = &c
		// Workflow outbox messages are sent by the lead. A self-addressed
		// dispatch transfers control to that lead immediately upon commit.
		out.AwaitingActor = r.yieldLeadActor && m.Recipient == m.Sender
		return out, nil
	}
	if r.yieldLeadActor && m.Recipient == actor.AgentID && workflowPurpose(m) == "coordinate" {
		out.Dispatch = &store.MessageRecord{Message: *m}
		c := saved.Cursor
		out.Current, out.AwaitingActor = &c, true
		return out, nil
	}
	if r.transport != nil {
		record, claimed, err := r.transport.Dispatch(ctx, ipc.Actor{RunID: m.RunID, AgentID: m.Sender, Generation: m.SenderGeneration}, m.ID)
		out.DispatchError, out.ActionRequested = err, claimed
		if record.Message.ID != "" {
			out.Dispatch = &record
		}
		c := saved.Cursor
		out.Current = &c
		return out, nil
	}
	record, err := r.sessions.Advance(ctx, ipc.Actor{RunID: m.RunID, AgentID: m.Sender, Generation: m.SenderGeneration}, m.ID)
	out.DispatchError = err
	if record.Message.ID != "" {
		out.Dispatch = &record
		out.ActionRequested = record.Delivery.Attempt > 0 || record.Delivery.ResetPhase != "NONE"
	}
	if _, ok := r.sessions.submit.(WorkflowResultAdapter); ok && err == nil {
		r.drain(ctx, actor, &out)
	}
	return out, nil
}

func workflowPurpose(m *store.Message) string {
	if m == nil {
		return ""
	}
	var intent loopcore.Intent
	if json.Unmarshal([]byte(m.Body), &intent) != nil {
		return ""
	}
	return intent.Purpose
}

// Drain waits on the current outbox/result; the CLI also exposes it as wait.
// Explicit event replays return their original receipt and do not resubmit work.
func (r *WorkflowRunner) Drain(ctx context.Context, actor ipc.Actor, revision int64) (WorkflowRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, err := r.status(ctx, actor)
	if err != nil {
		return out, err
	}
	if out.Workflow.Cursor.Revision != revision {
		c := out.Workflow.Cursor
		if revision < c.Revision && (r.automatic || c.Phase == loopcore.Completed || c.Phase == loopcore.Paused || c.Phase == loopcore.Exhausted) {
			out.Current = &c
			return out, nil
		}
		return WorkflowRunResult{}, loopcore.ErrTransition
	}
	if r.automatic {
		r.active = true
	}
	r.drain(ctx, actor, &out)
	return out, nil
}

// Status returns the current cursor without collecting or submitting work.
func (r *WorkflowRunner) Status(ctx context.Context, actor ipc.Actor) (WorkflowRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, err := r.status(ctx, actor)
	if err == nil && out.Current.DispatchID != "" {
		work, readErr := r.sessions.db.SessionWork(ctx, out.Current.DispatchID)
		if readErr != nil {
			return out, readErr
		}
		out.Dispatch = &work.Record
	}
	if err == nil && r.lastAutomatic.Current != nil && r.lastAutomatic.Current.Revision == out.Current.Revision {
		out.DispatchError = r.lastAutomatic.DispatchError
	}
	return out, err
}

func (r *WorkflowRunner) status(ctx context.Context, actor ipc.Actor) (WorkflowRunResult, error) {
	if err := r.sessions.db.ValidateMessageActor(ctx, messageActor(actor)); err != nil {
		return WorkflowRunResult{}, err
	}
	run, err := r.sessions.db.GetRun(ctx)
	if err != nil {
		return WorkflowRunResult{}, err
	}
	var frozen struct {
		Lead string `json:"lead"`
	}
	if err := json.Unmarshal([]byte(run.ConfigSnapshot), &frozen); err != nil || actor.AgentID != frozen.Lead {
		return WorkflowRunResult{}, errors.New("workflow drain requires current lead")
	}
	c, err := r.sessions.db.WorkflowCursor(ctx, actor.RunID)
	if err != nil {
		return WorkflowRunResult{}, err
	}
	sessionAPI := r.UsesSessionAPI()
	out := WorkflowRunResult{Workflow: store.WorkflowResult{Cursor: c}, Current: &c, SessionAPI: sessionAPI}
	// A lead decision is durable state, not a scheduler observation. Return it
	// immediately after commit/reopen and even when wait uses an older revision.
	if r.yieldLeadActor && c.DispatchID != "" && c.Phase != loopcore.Completed && c.Phase != loopcore.Paused && c.Phase != loopcore.Exhausted {
		m, err := r.sessions.db.GetMessage(ctx, c.DispatchID)
		if err != nil {
			return out, err
		}
		out.AwaitingActor = m.Recipient == actor.AgentID
	}
	return out, nil
}

func (r *WorkflowRunner) drain(ctx context.Context, actor ipc.Actor, out *WorkflowRunResult) {
	if r.transport != nil {
		r.drainTransport(ctx, actor, out)
		return
	}
	collector, ok := r.sessions.submit.(WorkflowResultAdapter)
	if !ok {
		out.DispatchError = errors.New("workflow result collector unavailable")
		return
	}
	for range 128 { // bounded foreground work; another explicit drain may continue
		c, err := r.sessions.db.WorkflowCursor(ctx, actor.RunID)
		if err != nil {
			out.DispatchError = err
			return
		}
		out.Current = &c
		if c.Phase == loopcore.Paused || c.Phase == loopcore.Exhausted || c.Phase == loopcore.Completed || c.DispatchID == "" {
			return
		}
		w, err := r.sessions.db.SessionWork(ctx, c.DispatchID)
		if err != nil {
			out.DispatchError = err
			return
		}
		m := w.Record.Message
		if r.yieldLeadActor && m.Recipient == actor.AgentID {
			out.Dispatch = &w.Record
			out.AwaitingActor = true
			return
		}
		if w.Record.Delivery.Attempt == 0 {
			record, err := r.sessions.Advance(ctx, ipc.Actor{RunID: m.RunID, AgentID: m.Sender, Generation: m.SenderGeneration}, m.ID)
			out.Dispatch = &record
			if record.Message.ID != "" && (record.Delivery.Attempt > 0 || record.Delivery.ResetPhase != "NONE") {
				out.ActionRequested = true
			}
			if err != nil {
				out.DispatchError = err
				return
			}
			w, err = r.sessions.db.SessionWork(ctx, m.ID)
			if err != nil {
				out.DispatchError = err
				return
			}
		}
		out.Dispatch = &w.Record
		if !w.SubmissionConfirmed && w.Record.Delivery.Phase == "SUBMIT_REQUESTED" {
			if resolver, ok := r.sessions.submit.(interface {
				ResolveSubmission(context.Context, SeatSnapshot, store.Message) (Submission, error)
			}); ok {
				submission, err := resolver.ResolveSubmission(ctx, sessionSeat(w.Seat), m)
				if err != nil {
					out.DispatchError = err
					return
				}
				if submission.Accepted && submission.Actor == seatActor(sessionSeat(w.Seat)) && submission.Native == sessionSeat(w.Seat).Native && identityText(submission.Channel) {
					if err := r.sessions.db.ConfirmSessionSubmit(ctx, m.ID, w.Seat, submission.Channel); err != nil {
						out.DispatchError = err
						return
					}
					w, err = r.sessions.db.SessionWork(ctx, m.ID)
					if err != nil {
						out.DispatchError = err
						return
					}
					out.Dispatch = &w.Record
				}
			}
		}
		if !w.SubmissionConfirmed {
			if r.automatic && w.Record.Delivery.Attempt == 0 && (w.Record.Coordination == "SEAT_BUSY" || w.Record.Coordination == "SEAT_QUEUE" || w.Record.Coordination == "INPUT_DRAFT") {
				return
			}
			if w.Failure != "" {
				out.DispatchError = &store.MessagingError{Code: "WORKFLOW_ACTION_FAILED", Path: "workflow.dispatch", Message: w.Failure}
			} else {
				out.DispatchError = errors.New("workflow native submission queued or unknown; inspect delivery before continuing")
			}
			return
		}
		reply, event, err := collector.WorkflowReply(ctx, sessionSeat(w.Seat), m, c)
		if errors.Is(err, ErrWorkflowPending) {
			return
		}
		if err == nil {
			_, err = r.sessions.db.ReplyWorkflowWithSessions(ctx, store.MessageCommand{Actor: messageActor(reply.Actor), RequestID: reply.RequestID,
				Kind: "reply", ReplyTo: reply.MessageID, Body: reply.Body, ReportStatus: reply.Status}, event)
		}
		if err != nil {
			out.DispatchError = err
			return
		}
		// The 128th result may itself finish or pause the workflow. Publish the
		// committed cursor before checking the foreground bound, just as for all
		// earlier results; only unfinished work needs another explicit drain.
		c, err = r.sessions.db.WorkflowCursor(ctx, actor.RunID)
		if err != nil {
			out.DispatchError = err
			return
		}
		out.Current = &c
		if c.Phase == loopcore.Paused || c.Phase == loopcore.Exhausted || c.Phase == loopcore.Completed || c.DispatchID == "" {
			return
		}
	}
	out.DispatchError = errors.New("foreground workflow action limit reached; explicitly drain to continue")
}

func (r *WorkflowRunner) drainTransport(ctx context.Context, actor ipc.Actor, out *WorkflowRunResult) {
	c, err := r.sessions.db.WorkflowCursor(ctx, actor.RunID)
	if err != nil {
		out.DispatchError = err
		return
	}
	out.Current = &c
	if c.Phase == loopcore.Paused || c.Phase == loopcore.Exhausted || c.Phase == loopcore.Completed || c.DispatchID == "" {
		return
	}
	m, err := r.sessions.db.GetMessage(ctx, c.DispatchID)
	if err != nil {
		out.DispatchError = err
		return
	}
	record, claimed, err := r.transport.Dispatch(ctx, ipc.Actor{RunID: m.RunID, AgentID: m.Sender, Generation: m.SenderGeneration}, m.ID)
	if record.Message.ID != "" {
		out.Dispatch = &record
	}
	out.ActionRequested = claimed
	if err != nil {
		out.DispatchError = err
		return
	}
	if record.Delivery.Phase != "CMUX_QUEUED" && record.Delivery.Phase != "ACKED" {
		out.DispatchError = errors.New("cmux workflow send outcome unknown; durable intent forbids replay")
		return
	}
	saved, err := r.transport.Collect(ctx, m, c)
	if err != nil {
		out.DispatchError = err
		return
	}
	if saved != nil {
		out.Workflow = *saved
		current := saved.Cursor
		out.Current = &current
		return
	}
	if c.Phase == loopcore.Reviewing && m.Recipient == actor.AgentID {
		out.AwaitingActor = true
	}
}
