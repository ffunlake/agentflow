package runtime

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/ipc"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

type automaticAdapter struct {
	drainAdapter
	ready   atomic.Bool
	changes atomic.Bool
}

func (a *automaticAdapter) WorkflowReply(ctx context.Context, seat SeatSnapshot, m store.Message, c loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	if !a.ready.Load() {
		return ReplyMessage{}, loopcore.Event{}, ErrWorkflowPending
	}
	reply, event, err := a.drainAdapter.WorkflowReply(ctx, seat, m, c)
	if c.Phase == loopcore.Reviewing && a.changes.CompareAndSwap(false, true) {
		event.Kind, event.Accepted, event.Reason = "changes", nil, "fix the requested detail"
	}
	return reply, event, err
}

func waitAutomatic(t *testing.T, runner *WorkflowRunner, predicate func(WorkflowRunResult) bool) WorkflowRunResult {
	t.Helper()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		out, err := runner.Status(t.Context(), ipc.Actor{RunID: "drain", AgentID: "main", Generation: 1})
		if err != nil {
			t.Fatal(err)
		}
		if predicate(out) {
			return out
		}
		select {
		case <-deadline.C:
			t.Fatalf("automatic workflow stalled: %+v dispatch=%+v error=%v", out.Current, out.Dispatch, out.DispatchError)
		case <-ticker.C:
		}
	}
}

func TestWorkflowAutomaticQueuedPendingChangesAndCompletion(t *testing.T) {
	base := &drainAdapter{}
	_, runner, actor := drainFixture(t, 1, base, "automatic")
	a := &automaticAdapter{}
	runner.sessions.submit = a
	var busy atomic.Bool
	busy.Store(true)
	runner.sessions.reset = &fakeResetAdapter{inspect: func(_ context.Context, s SeatSnapshot) (InputState, error) {
		return InputState{Actor: seatActor(s), Native: s.Native, Verified: true, Busy: busy.Load()}, nil
	}}
	runner.EnableAutomatic()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); runner.RunAutomatic(ctx, actor) }()
	defer func() { cancel(); <-done }()
	start, err := runner.Advance(t.Context(), actor, loopcore.Event{ID: "start", Actor: "main", Kind: "start", Task: "build and review"})
	if err != nil || start.DispatchError != nil {
		t.Fatal(start, err)
	}
	waitAutomatic(t, runner, func(out WorkflowRunResult) bool {
		return out.Dispatch != nil && out.Dispatch.Coordination == "SEAT_BUSY"
	})
	if a.calls.Load() != 0 {
		t.Fatal("submitted to busy worker")
	}
	busy.Store(false)
	waitAutomatic(t, runner, func(out WorkflowRunResult) bool { return out.Dispatch != nil && out.Dispatch.Delivery.Phase == "SENT" })
	if a.calls.Load() != 1 {
		t.Fatal("pending turn submitted more than once")
	}
	// The original caller's lifetime does not own model execution or collection.
	a.ready.Store(true)
	out := waitAutomatic(t, runner, func(out WorkflowRunResult) bool {
		return out.Current.Phase == loopcore.Completed || out.Current.Phase == loopcore.Exhausted
	})
	if out.Current.Phase != loopcore.Completed {
		t.Fatalf("review correction did not complete: %+v", out.Current)
	}
	if a.calls.Load() != 4 {
		t.Fatalf("expected builder/reviewer twice; calls=%d", a.calls.Load())
	}
	stale, err := runner.Drain(t.Context(), actor, start.Current.Revision)
	if err != nil || stale.Current.Phase != loopcore.Completed {
		t.Fatal(stale, err)
	}
	if a.calls.Load() != 4 {
		t.Fatal("stale drain repeated completed work")
	}
}

func TestWorkflowAutomaticSurfacesInvalidResultWithoutResubmitting(t *testing.T) {
	base := &drainAdapter{}
	_, runner, actor := drainFixture(t, 1, base)
	runner.sessions.submit = invalidAutomaticAdapter{base}
	runner.EnableAutomatic()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); runner.RunAutomatic(ctx, actor) }()
	defer func() { cancel(); <-done }()
	_, err := runner.Advance(t.Context(), actor, loopcore.Event{ID: "start", Actor: "main", Kind: "start"})
	if err != nil {
		t.Fatal(err)
	}
	out := waitAutomatic(t, runner, func(out WorkflowRunResult) bool { return out.DispatchError != nil })
	var public *store.MessagingError
	if !errors.As(out.DispatchError, &public) || public.Code != "WORKFLOW_RESULT_INVALID" {
		t.Fatal(out.DispatchError)
	}
	if base.calls.Load() != 1 {
		t.Fatalf("invalid result caused resubmit: %d", base.calls.Load())
	}
}

type invalidAutomaticAdapter struct{ *drainAdapter }

func (a invalidAutomaticAdapter) WorkflowReply(context.Context, SeatSnapshot, store.Message, loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	return ReplyMessage{}, loopcore.Event{}, &store.MessagingError{Code: "WORKFLOW_RESULT_INVALID", Message: "invalid workflow JSON"}
}
