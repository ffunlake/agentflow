package loopcore

import (
	"strings"

	"agentflow/internal/config"
)

// advanceOpenSpec schedules the artifact dependency graph independently of the
// legacy linear reducers. Exactly one native assignment is active at a time.
func advanceOpenSpec(w *config.Workflow, lead string, current Cursor, event Event) (Cursor, *Intent, error) {
	o := w.OpenSpec
	if o == nil || o.Definition == nil || event.Recipient != "" || event.Instruction != "" {
		return Cursor{}, nil, ErrTransition
	}
	steps := map[string]config.WorkflowStep{}
	for _, s := range w.RuntimeSteps() {
		steps[s.ID] = s
	}
	next := current
	next.Revision++
	next.Attempts = cloneAttempts(current.Attempts)
	next.Handoff = cloneHandoff(current.Handoff)
	next.Artifacts = map[string]bool{}
	for id, done := range current.Artifacts {
		if _, ok := steps[id]; !ok || !done {
			return Cursor{}, nil, ErrTransition
		}
		next.Artifacts[id] = done
	}
	dispatch := func(state Cursor, phase string) (Cursor, *Intent, error) {
		s, ok := steps[state.Step]
		if !ok {
			return Cursor{}, nil, ErrTransition
		}
		state.Phase = phase
		state.DispatchID = ""
		state.ResumePhase = ""
		recipient, purpose := s.Execute.Agent, "execute"
		if phase == Reviewing {
			recipient, purpose = s.Reviewer, "review"
			if recipient == "" {
				return Cursor{}, nil, ErrTransition
			}
		}
		text := "Original task:\n" + state.Task + "\n\n" + s.Instruction
		if state.Feedback != "" {
			text += "\nRevision feedback:\n" + state.Feedback
		}
		return state, &Intent{Revision: state.Revision, Recipient: recipient, Purpose: purpose, Step: state.Step, Attempt: state.Attempt, Instruction: text, Acceptance: append([]string{}, s.Acceptance...), HandoffRequired: true, Handoff: cloneHandoff(state.Handoff), Reason: state.Feedback}, nil
	}
	enter := func(state Cursor, id string) (Cursor, *Intent, error) {
		if state.Attempts == nil {
			state.Attempts = map[string]int{}
		}
		state.Attempts[id]++
		state.Step = id
		state.Attempt = state.Attempts[id]
		state.DispatchID = ""
		if state.Attempt > steps[id].MaxAttempts {
			state.Phase = Exhausted
			return state, nil, nil
		}
		return dispatch(state, Executing)
	}
	schedule := func(state Cursor) (Cursor, *Intent, error) {
		for _, id := range o.Stages() {
			if state.Artifacts[id] {
				continue
			}
			ready := true
			for _, dep := range o.Dependencies(id) {
				ready = ready && state.Artifacts[dep]
			}
			if ready {
				return enter(state, id)
			}
		}
		if len(state.Artifacts) != len(steps) {
			return Cursor{}, nil, ErrTransition
		}
		state.Step, state.Phase, state.DispatchID = "done", Completed, ""
		return state, nil, nil
	}
	if current.Phase == Completed {
		return Cursor{}, nil, ErrTransition
	} // One named OpenSpec change per run.
	if current.Revision == 0 {
		if current.Revision == 0 && !zeroCursor(current) || event.Kind != "start" || event.Actor != lead || event.MessageID != "" || strings.TrimSpace(event.Task) == "" || event.Handoff != nil || len(event.Accepted) != 0 || event.Reason != "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Task, next.Artifacts, next.Attempts, next.Feedback, next.Handoff = event.Task, map[string]bool{}, nil, "", nil
		return schedule(next)
	}
	s, ok := steps[current.Step]
	if !ok || current.Attempt < 1 || current.Attempts[current.Step] != current.Attempt || current.Attempt > s.MaxAttempts || next.Artifacts[current.Step] {
		return Cursor{}, nil, ErrTransition
	}
	for _, dep := range o.Dependencies(current.Step) {
		if !next.Artifacts[dep] {
			return Cursor{}, nil, ErrTransition
		}
	}
	if current.Phase == Paused {
		if event.Kind != "resume" || event.Actor != lead || strings.TrimSpace(event.Reason) == "" || event.MessageID != "" || event.Task != "" || event.Handoff != nil || len(event.Accepted) != 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Feedback = event.Reason
		if current.ResumePhase == Reviewing {
			return dispatch(next, Reviewing)
		}
		return enter(next, current.Step)
	}
	expected := s.Execute.Agent
	if current.Phase == Reviewing {
		expected = s.Reviewer
	}
	if (current.Phase != Executing && current.Phase != Reviewing) || expected == "" || event.Actor != expected || current.DispatchID == "" || event.MessageID != current.DispatchID || event.Task != "" {
		return Cursor{}, nil, ErrTransition
	}
	switch event.Kind {
	case "blocked":
		if strings.TrimSpace(event.Reason) == "" || event.Handoff != nil || len(event.Accepted) != 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Phase, next.ResumePhase, next.Feedback, next.DispatchID = Paused, current.Phase, event.Reason, ""
		return next, nil, nil
	case "retry":
		if strings.TrimSpace(event.Reason) == "" || event.Handoff != nil || len(event.Accepted) != 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Feedback = event.Reason
		return enter(next, current.Step)
	case "changes":
		if strings.TrimSpace(event.Reason) == "" || event.Handoff != nil || len(event.Accepted) != 0 || current.Phase != Reviewing && current.Step != "verify" {
			return Cursor{}, nil, ErrTransition
		}
		target := o.Bindings[current.Step].Changes
		if target == "" {
			target = current.Step
			if target == "verify" {
				target = "apply"
			}
		}
		for id := range next.Artifacts {
			if id == target || o.DependsOn(id, target) {
				delete(next.Artifacts, id)
			}
		}
		next.Feedback = event.Reason
		next.Handoff = nil
		return enter(next, target)
	case "handoff":
		if current.Phase != Executing || !validHandoff(event.Handoff) || event.Reason != "" || len(event.Accepted) != 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Handoff = cloneHandoff(event.Handoff)
		if s.Reviewer != "" {
			return dispatch(next, Reviewing)
		}
	case "approve":
		if current.Phase != Reviewing || !validHandoff(current.Handoff) || event.Handoff != nil || event.Reason != "" || len(event.Accepted) != len(s.Acceptance) {
			return Cursor{}, nil, ErrTransition
		}
		for _, accepted := range event.Accepted {
			if !accepted {
				return Cursor{}, nil, ErrTransition
			}
		}
	default:
		return Cursor{}, nil, ErrTransition
	}
	next.Artifacts[current.Step] = true
	next.Feedback = ""
	next.LastAgent = event.Actor
	return schedule(next)
}
