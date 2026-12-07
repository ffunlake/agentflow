package loopcore

import (
	"encoding/json"
	"fmt"
	"testing"

	"agentflow/internal/config"
)

func openSpecWorkflow(t *testing.T) *config.Workflow {
	t.Helper()
	source, err := config.Load("../../examples/openspec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.Resolve(source, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return resolved.Workflow
}

func openSpecEvent(c Cursor, actor, kind string) Event {
	e := Event{ID: fmt.Sprintf("e%d", c.Revision+1), Revision: c.Revision, Actor: actor, Kind: kind, MessageID: c.DispatchID}
	if kind == "handoff" {
		e.Handoff = &Handoff{Summary: "verified", Evidence: []string{"result.md"}, Next: "continue"}
	}
	if kind == "approve" {
		e.Accepted = []bool{true}
	}
	return e
}

func nextOpenSpec(t *testing.T, w *config.Workflow, c Cursor, e Event) (Cursor, *Intent) {
	t.Helper()
	next, intent, err := Advance(w, "main", c, e)
	if err != nil {
		t.Fatal(err, c, e)
	}
	if intent != nil {
		next.DispatchID = fmt.Sprintf("d%d", next.Revision)
	}
	return next, intent
}

func TestOpenSpecDependencySchedulingAndRejectionInvalidation(t *testing.T) {
	w := openSpecWorkflow(t)
	c, intent := nextOpenSpec(t, w, Cursor{}, Event{ID: "start", Kind: "start", Actor: "main", Task: "change"})
	for _, id := range []string{"proposal", "specs", "design", "tasks"} {
		if c.Step != id || intent.Recipient != "builder" {
			t.Fatal(c, intent)
		}
		c, intent = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
		if c.Phase != Reviewing || intent.Recipient != "reviewer" {
			t.Fatal(c, intent)
		}
		c, intent = nextOpenSpec(t, w, c, openSpecEvent(c, "reviewer", "approve"))
	}
	if c.Step != "apply" || !c.Artifacts["tasks"] {
		t.Fatal(c)
	}
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
	reject := openSpecEvent(c, "reviewer", "changes")
	reject.Reason = "revise task breakdown"
	c, intent = nextOpenSpec(t, w, c, reject)
	if c.Step != "tasks" || c.Artifacts["tasks"] || c.Artifacts["apply"] || !c.Artifacts["design"] || c.Attempts["tasks"] != 2 {
		t.Fatal(c, intent)
	}
	// Restoring from persistent JSON must preserve dependency state and attempts.
	body, _ := json.Marshal(c)
	var restored Cursor
	if err := json.Unmarshal(body, &restored); err != nil {
		t.Fatal(err)
	}
	c = restored
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "reviewer", "approve"))
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "reviewer", "approve"))
	if c.Step != "verify" || c.Attempts["apply"] != 2 {
		t.Fatal(c)
	}
	c, intent = nextOpenSpec(t, w, c, openSpecEvent(c, "reviewer", "handoff"))
	if c.Phase != Completed || len(c.Artifacts) != 6 || intent != nil {
		t.Fatal(c, intent)
	}
}

func TestOpenSpecPauseReviewResumeAndStaleReply(t *testing.T) {
	w := openSpecWorkflow(t)
	c, _ := nextOpenSpec(t, w, Cursor{}, Event{ID: "start", Kind: "start", Actor: "main", Task: "change"})
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
	stale := openSpecEvent(c, "reviewer", "approve")
	block := openSpecEvent(c, "reviewer", "blocked")
	block.Reason = "need a decision"
	c, _ = nextOpenSpec(t, w, c, block)
	if c.Phase != Paused || c.ResumePhase != Reviewing {
		t.Fatal(c)
	}
	c, intent := nextOpenSpec(t, w, c, Event{ID: "resume", Revision: c.Revision, Kind: "resume", Actor: "main", Reason: "decision"})
	if c.Phase != Reviewing || intent.Recipient != "reviewer" || c.Attempt != 1 {
		t.Fatal(c, intent)
	}
	if _, _, err := Advance(w, "main", c, stale); err == nil {
		t.Fatal("accepted stale review")
	}
}

func TestOpenSpecReadyOrderUsesSchemaDeclarationNotLinearChain(t *testing.T) {
	w := openSpecWorkflow(t)
	o := w.OpenSpec
	o.Definition.Artifacts[1], o.Definition.Artifacts[2] = o.Definition.Artifacts[2], o.Definition.Artifacts[1]
	c, _ := nextOpenSpec(t, w, Cursor{}, Event{ID: "start", Kind: "start", Actor: "main", Task: "change"})
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "builder", "handoff"))
	c, _ = nextOpenSpec(t, w, c, openSpecEvent(c, "reviewer", "approve"))
	if c.Step != "design" {
		t.Fatal("did not preserve schema ready order", c)
	}
}

func TestOpenSpecRetriesExhaustWithoutResettingAttempts(t *testing.T) {
	w := openSpecWorkflow(t)
	binding := w.OpenSpec.Bindings["proposal"]
	binding.MaxAttempts = 2
	w.OpenSpec.Bindings["proposal"] = binding
	c, _ := nextOpenSpec(t, w, Cursor{}, Event{ID: "start", Kind: "start", Actor: "main", Task: "change"})
	retry := openSpecEvent(c, "builder", "retry")
	retry.Reason = "temporary failure"
	c, _ = nextOpenSpec(t, w, c, retry)
	if c.Attempt != 2 {
		t.Fatal(c)
	}
	retry = openSpecEvent(c, "builder", "retry")
	retry.Reason = "still failing"
	c, intent := nextOpenSpec(t, w, c, retry)
	if c.Phase != Exhausted || c.Attempts["proposal"] != 3 || intent != nil {
		t.Fatal(c, intent)
	}
}
