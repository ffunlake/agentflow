package runtime

import (
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
)

func TestLeadHandoffDecisionIsDurableAcrossRoundsAndReopen(t *testing.T) {
	a := &drainAdapter{}
	_, runner, actor := drainFixture(t, 1, a, config.WorkflowLeadRouted)
	runner.yieldLeadActor = true
	runner.EnableAutomatic()
	start, err := runner.Advance(t.Context(), actor, loopcore.Event{ID: "start", Actor: "main", Kind: "start", Task: "fix and review twice"})
	if err != nil {
		t.Fatal(err)
	}
	if !start.AwaitingActor {
		t.Fatal("start hid the initial lead decision", start)
	}
	assertDecision := func(revision int64) {
		t.Helper()
		// No scheduler tick or cached observation may be necessary to hand control
		// back. A reopened owner must derive exactly the same decision from store.
		for _, owner := range []*WorkflowRunner{runner, {sessions: runner.sessions, yieldLeadActor: true, automatic: true}} {
			status, err := owner.Status(t.Context(), actor)
			if err != nil || !status.AwaitingActor || status.Current.Revision != revision {
				t.Fatalf("lead handoff lost: %+v %v", status, err)
			}
			wait, err := owner.Drain(t.Context(), actor, revision-1)
			if err != nil || !wait.AwaitingActor || wait.Current.Revision != revision {
				t.Fatalf("stale wait hides lead handoff: %+v %v", wait, err)
			}
		}
	}
	assertDecision(start.Current.Revision)
	for i, worker := range []string{"builder", "reviewer", "builder", "reviewer"} {
		status, err := runner.Status(t.Context(), actor)
		if err != nil {
			t.Fatal(err)
		}
		c := status.Current
		e := loopcore.Event{ID: "route-" + worker + string(rune('a'+i)), Actor: "main", Kind: "dispatch", Revision: c.Revision, MessageID: c.DispatchID, Recipient: worker, Instruction: "scoped work"}
		routed, err := runner.Reply(t.Context(), ReplyMessage{Actor: actor, RequestID: e.ID, MessageID: e.MessageID, Body: "assignment", Status: "DONE"}, e)
		if err != nil {
			t.Fatal(err)
		}
		working, err := runner.Status(t.Context(), actor)
		if err != nil || working.AwaitingActor {
			t.Fatal("lead control leaked into worker turn", working, err)
		}
		out, err := runner.Drain(t.Context(), actor, routed.Current.Revision)
		if err != nil || out.DispatchError != nil || !out.AwaitingActor {
			t.Fatal(out, err)
		}
		// Simulate an absent/stale automatic status cache after atomic reply commit.
		runner.lastAutomatic = WorkflowRunResult{Current: out.Current, AwaitingActor: false}
		assertDecision(out.Current.Revision)
	}
	if a.calls.Load() != 4 {
		t.Fatal("status or stale wait repeated work", a.calls.Load())
	}
}
