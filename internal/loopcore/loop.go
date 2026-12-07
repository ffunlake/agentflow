// Package loopcore implements deterministic workflow decisions without I/O.
package loopcore

import (
	"errors"
	"strings"

	"agentflow/internal/config"
)

const (
	Executing = "EXECUTING"
	Reviewing = "REVIEWING"
	Paused    = "PAUSED"
	Exhausted = "EXHAUSTED"
	Completed = "COMPLETED"
)

var ErrTransition = errors.New("WORKFLOW_INVALID_TRANSITION")

// Cursor is the durable state after one accepted event. Revision also fences
// late results from earlier attempts, even when the logical agent is unchanged.
type Cursor struct {
	Artifacts   map[string]bool `json:"artifacts,omitempty"`
	ResumePhase string          `json:"resume_phase,omitempty"`
	Revision    int64           `json:"revision"`
	Step        string          `json:"step"`
	Attempt     int             `json:"attempt"`
	Attempts    map[string]int  `json:"attempts,omitempty"`
	Phase       string          `json:"phase"`
	DispatchID  string          `json:"dispatch_id,omitempty"`
	Task        string          `json:"task,omitempty"`
	Instruction string          `json:"instruction,omitempty"`
	LastAgent   string          `json:"last_agent,omitempty"`
	Feedback    string          `json:"feedback,omitempty"`
	Handoff     *Handoff        `json:"handoff,omitempty"`
}

// Handoff is an explicit agent claim, never an automatic acceptance result.
type Handoff struct {
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
	Next     string   `json:"next"`
}

type Event struct {
	ID          string   `json:"id"`
	Revision    int64    `json:"revision"`
	Kind        string   `json:"kind"` // start, handoff, approve, changes, dispatch, complete, retry, blocked, resume
	Actor       string   `json:"actor"`
	Task        string   `json:"task,omitempty"` // optional user task on the initial start event
	Recipient   string   `json:"recipient,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	MessageID   string   `json:"message_id,omitempty"`
	Handoff     *Handoff `json:"handoff,omitempty"`
	Accepted    []bool   `json:"accepted,omitempty"` // one explicit judgment per criterion
	Reason      string   `json:"reason,omitempty"`
}

// Intent describes an outbox item; persistence assigns its message identity.
type Intent struct {
	Revision        int64    `json:"revision"`
	Recipient       string   `json:"recipient"`
	Purpose         string   `json:"purpose"`
	Step            string   `json:"step"`
	Attempt         int      `json:"attempt"`
	Instruction     string   `json:"instruction"`
	Acceptance      []string `json:"acceptance"`
	HandoffRequired bool     `json:"handoff_required"`
	Handoff         *Handoff `json:"handoff,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

// Advance consumes exactly one event and returns detached state and at most one
// intent. Caller authenticates generations and persists the result atomically.
func Advance(w *config.Workflow, lead string, current Cursor, event Event) (Cursor, *Intent, error) {
	if w == nil || strings.TrimSpace(lead) == "" || strings.TrimSpace(event.ID) == "" || event.Revision != current.Revision {
		return Cursor{}, nil, ErrTransition
	}
	ids := append([]string{lead}, w.ParticipantIDs()...)
	if err := config.ValidateWorkflow(w, ids, lead); err != nil {
		return Cursor{}, nil, err
	}
	if w.Kind() == config.WorkflowOpenSpec {
		return advanceOpenSpec(w, lead, current, event)
	}
	if w.Kind() == config.WorkflowLeadRouted {
		return advanceLeadRouted(w, lead, current, event)
	}
	if event.Recipient != "" || event.Instruction != "" || current.Instruction != "" || current.LastAgent != "" || current.Feedback != "" {
		return Cursor{}, nil, ErrTransition
	}
	steps := w.RuntimeSteps()
	next := current
	next.Handoff = cloneHandoff(current.Handoff)
	next.Attempts = cloneAttempts(current.Attempts)
	next.Revision++
	var step config.WorkflowStep
	for _, s := range steps {
		if s.ID == current.Step {
			step = s
			break
		}
	}
	dispatch := func(cursor Cursor, purpose string) (Cursor, *Intent, error) {
		var target config.WorkflowStep
		for _, s := range steps {
			if s.ID == cursor.Step {
				target = s
				break
			}
		}
		if target.ID == "" {
			return Cursor{}, nil, ErrTransition
		}
		recipient := target.Execute.Agent
		if purpose == "review" {
			if w.Kind() == config.WorkflowApproval {
				recipient = target.Approver
			} else {
				recipient = target.Reviewer
			}
		}
		cursor.DispatchID = ""
		instruction := target.Instruction
		if w.Kind() == config.WorkflowPipeline {
			instruction = cursor.Task
		} else if strings.TrimSpace(cursor.Task) != "" {
			instruction = "Original task:\n" + cursor.Task + "\n\nStep instruction:\n" + target.Instruction
		}
		return cursor, &Intent{Revision: cursor.Revision, Recipient: recipient, Purpose: purpose, Step: cursor.Step, Attempt: cursor.Attempt,
			Instruction: instruction, Acceptance: append([]string{}, target.Acceptance...), HandoffRequired: target.HandoffRequired,
			Handoff: cloneHandoff(cursor.Handoff), Reason: event.Reason}, nil
	}
	if w.Kind() == config.WorkflowPipeline {
		return advancePipeline(w, lead, current, event, steps, dispatch)
	}
	if current.Revision == 0 {
		if !zeroCursor(current) || event.Kind != "start" || event.Actor != lead || event.MessageID != "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Step, next.Attempt, next.Phase, next.Task = w.Entry, 1, Executing, event.Task
		if w.Kind() == config.WorkflowApproval {
			next.Attempts = map[string]int{w.Entry: 1}
		}
		return dispatch(next, "execute")
	}
	// A completed workflow is a reusable team, not a one-shot run. Preserve the
	// monotonic revision fence while starting the next user task from entry.
	if current.Phase == Completed {
		if event.Kind != "start" || event.Actor != lead || event.MessageID != "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Step, next.Attempt, next.Phase, next.DispatchID, next.Handoff, next.Task = w.Entry, 1, Executing, "", nil, event.Task
		next.Attempts = nil
		if w.Kind() == config.WorkflowApproval {
			next.Attempts = map[string]int{w.Entry: 1}
		}
		return dispatch(next, "execute")
	}
	if step.ID == "" || current.Attempt < 1 || current.Attempt > step.MaxAttempts ||
		(current.Phase != Executing && current.Phase != Reviewing && current.Phase != Paused) {
		return Cursor{}, nil, ErrTransition
	}
	if w.Kind() == config.WorkflowApproval && current.Attempts[current.Step] != current.Attempt {
		return Cursor{}, nil, ErrTransition
	}
	if event.Kind == "resume" {
		if current.Phase != Paused || event.Actor != lead || strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
	} else {
		expected := step.Execute.Agent
		if current.Phase == Reviewing {
			if w.Kind() == config.WorkflowApproval {
				expected = step.Approver
			} else {
				expected = step.Reviewer
			}
		}
		if current.Phase == Paused || event.Actor != expected || current.DispatchID == "" || event.MessageID != current.DispatchID {
			return Cursor{}, nil, ErrTransition
		}
	}
	switch event.Kind {
	case "handoff":
		if current.Phase != Executing || !validHandoff(event.Handoff) {
			return Cursor{}, nil, ErrTransition
		}
		next.Handoff, next.Phase = cloneHandoff(event.Handoff), Reviewing
		return dispatch(next, "review")
	case "approve":
		if current.Phase != Reviewing || !validHandoff(current.Handoff) || len(event.Accepted) != len(step.Acceptance) {
			return Cursor{}, nil, ErrTransition
		}
		for _, accepted := range event.Accepted {
			if !accepted {
				return Cursor{}, nil, ErrTransition
			}
		}
		next.Step, next.Handoff, next.DispatchID = step.Next, nil, ""
		if step.Next == w.Completion {
			next.Phase = Completed
			return next, nil, nil
		}
		next.Phase = Executing
		if w.Kind() == config.WorkflowApproval {
			var ok bool
			next, ok = enterApprovalStep(next, step.Next, steps)
			if !ok {
				return next, nil, nil
			}
		} else {
			next.Attempt = 1
		}
		return dispatch(next, "execute")
	case "blocked":
		if strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Phase = Paused
		return next, nil, nil
	case "changes":
		if strings.TrimSpace(event.Reason) == "" || current.Phase != Reviewing {
			return Cursor{}, nil, ErrTransition
		}
		if w.Kind() == config.WorkflowApproval {
			target := step.Transitions.Changes
			if target == "self" {
				target = step.ID
			}
			next.Step, next.Handoff, next.DispatchID, next.Phase = target, cloneHandoff(current.Handoff), "", Executing
			var ok bool
			next, ok = enterApprovalStep(next, target, steps)
			if !ok {
				return next, nil, nil
			}
			return dispatch(next, "execute")
		}
		return repeatStep(w, next, steps, dispatch)
	case "retry", "resume":
		if strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
		return repeatStep(w, next, steps, dispatch)
	default:
		return Cursor{}, nil, ErrTransition
	}
}

func advancePipeline(w *config.Workflow, lead string, current Cursor, event Event, steps []config.WorkflowStep,
	dispatch func(Cursor, string) (Cursor, *Intent, error)) (Cursor, *Intent, error) {
	next := current
	next.Handoff = cloneHandoff(current.Handoff)
	next.Attempts = cloneAttempts(current.Attempts)
	next.Revision++
	var step config.WorkflowStep
	for _, candidate := range steps {
		if candidate.ID == current.Step {
			step = candidate
			break
		}
	}
	if current.Revision == 0 || current.Phase == Completed {
		if (current.Revision == 0 && !zeroCursor(current)) || (current.Revision != 0 && current.Phase != Completed) || event.Kind != "start" || event.Actor != lead ||
			event.MessageID != "" || strings.TrimSpace(event.Task) == "" {
			return Cursor{}, nil, ErrTransition
		}
		steps = w.RuntimeSteps()
		if len(steps) == 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Step, next.Attempt, next.Phase, next.Task, next.DispatchID, next.Handoff = steps[0].ID, 1, Executing, event.Task, "", nil
		return dispatch(next, "execute")
	}
	if step.ID == "" || current.Attempt < 1 || current.Attempt > step.MaxAttempts {
		return Cursor{}, nil, ErrTransition
	}
	if event.Kind == "resume" {
		if current.Phase != Paused || event.Actor != lead || strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
	} else if current.Phase != Executing || event.Actor != step.Execute.Agent || current.DispatchID == "" || event.MessageID != current.DispatchID {
		return Cursor{}, nil, ErrTransition
	}
	switch event.Kind {
	case "handoff":
		if !validHandoff(event.Handoff) {
			return Cursor{}, nil, ErrTransition
		}
		next.Handoff = cloneHandoff(event.Handoff)
		if step.Next == "done" {
			next.Step, next.Phase, next.DispatchID = "done", Completed, ""
			return next, nil, nil
		}
		next.Step, next.Attempt, next.Phase = step.Next, 1, Executing
		return dispatch(next, "execute")
	case "blocked":
		if strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Phase = Paused
		return next, nil, nil
	case "retry", "resume":
		if strings.TrimSpace(event.Reason) == "" {
			return Cursor{}, nil, ErrTransition
		}
		if current.Attempt == step.MaxAttempts {
			next.Phase = Exhausted
			return next, nil, nil
		}
		next.Attempt++
		next.Phase = Executing
		return dispatch(next, "execute")
	default:
		return Cursor{}, nil, ErrTransition
	}
}

func validHandoff(h *Handoff) bool {
	if h == nil || strings.TrimSpace(h.Summary) == "" || strings.TrimSpace(h.Next) == "" || len(h.Evidence) == 0 {
		return false
	}
	for _, ref := range h.Evidence {
		if strings.TrimSpace(ref) == "" {
			return false
		}
	}
	return true
}

func repeatStep(w *config.Workflow, next Cursor, steps []config.WorkflowStep,
	dispatch func(Cursor, string) (Cursor, *Intent, error)) (Cursor, *Intent, error) {
	if w.Kind() == config.WorkflowApproval {
		next.DispatchID, next.Phase = "", Executing
		var ok bool
		next, ok = enterApprovalStep(next, next.Step, steps)
		if !ok {
			return next, nil, nil
		}
		return dispatch(next, "execute")
	}
	var step config.WorkflowStep
	for _, candidate := range steps {
		if candidate.ID == next.Step {
			step = candidate
			break
		}
	}
	if step.ID == "" {
		return Cursor{}, nil, ErrTransition
	}
	next.DispatchID = ""
	if next.Attempt == step.MaxAttempts {
		next.Phase = Exhausted
		return next, nil, nil
	}
	next.Attempt++
	next.Phase = Executing
	return dispatch(next, "execute")
}

func enterApprovalStep(cursor Cursor, id string, steps []config.WorkflowStep) (Cursor, bool) {
	var target config.WorkflowStep
	for _, candidate := range steps {
		if candidate.ID == id {
			target = candidate
			break
		}
	}
	if target.ID == "" {
		return cursor, false
	}
	if cursor.Attempts == nil {
		cursor.Attempts = make(map[string]int)
	}
	cursor.Attempts[id]++
	cursor.Attempt = cursor.Attempts[id]
	if cursor.Attempt > target.MaxAttempts {
		cursor.Phase, cursor.DispatchID = Exhausted, ""
		return cursor, false
	}
	return cursor, true
}

func zeroCursor(cursor Cursor) bool {
	return cursor.Revision == 0 && cursor.Step == "" && cursor.Attempt == 0 && len(cursor.Attempts) == 0 &&
		cursor.Phase == "" && cursor.DispatchID == "" && cursor.Task == "" && cursor.Instruction == "" && cursor.LastAgent == "" && cursor.Feedback == "" && cursor.Handoff == nil && len(cursor.Artifacts) == 0 && cursor.ResumePhase == ""
}

func advanceLeadRouted(w *config.Workflow, lead string, current Cursor, event Event) (Cursor, *Intent, error) {
	next := current
	next.Attempts = cloneAttempts(current.Attempts)
	next.Handoff = cloneHandoff(current.Handoff)
	next.Revision++
	allowed := func(id string) bool {
		for _, worker := range w.Workers {
			if worker == id {
				return true
			}
		}
		return false
	}
	coordinate := func(cursor Cursor, reason string) (Cursor, *Intent, error) {
		cursor.DispatchID = ""
		text := "Original task:\n" + cursor.Task + "\n\nAvailable workers: " + strings.Join(w.Workers, ", ") + "\n\nChoose one worker and return kind=dispatch with recipient and a scoped instruction, or return kind=complete if the task is finished."
		if cursor.LastAgent != "" {
			text += "\n\nLast report from " + cursor.LastAgent + ". Previous assignment:\n" + cursor.Instruction
		}
		if cursor.Handoff != nil {
			text += "\n\nLatest handoff:\n" + cursor.Handoff.Summary + "\nNext suggestion: " + cursor.Handoff.Next + "\nEvidence: " + strings.Join(cursor.Handoff.Evidence, ", ")
		}
		if cursor.Feedback != "" {
			text += "\n\nLatest feedback or pause reason:\n" + cursor.Feedback
		}
		if reason != "" {
			text += "\n\nResume decision:\n" + reason
		}
		return cursor, &Intent{Revision: cursor.Revision, Recipient: lead, Purpose: "coordinate", Step: "coordinate", Attempt: cursor.Attempt,
			Instruction: text, Handoff: cloneHandoff(cursor.Handoff), Reason: reason}, nil
	}
	assign := func(cursor Cursor, recipient, instruction string) (Cursor, *Intent, error) {
		if !allowed(recipient) || strings.TrimSpace(instruction) == "" || strings.ContainsRune(instruction, '\x00') {
			return Cursor{}, nil, ErrTransition
		}
		cursor.Step, cursor.Phase, cursor.Attempt = recipient, Executing, 1
		cursor.Instruction, cursor.Feedback, cursor.DispatchID = instruction, "", ""
		text := "Original task:\n" + cursor.Task + "\n\nYour assignment:\n" + instruction
		if cursor.Handoff != nil {
			text += "\n\nPrevious worker handoff:\n" + cursor.Handoff.Summary + "\nNext suggestion: " + cursor.Handoff.Next + "\nEvidence: " + strings.Join(cursor.Handoff.Evidence, ", ")
		}
		if cursor.LastAgent != "" {
			text += "\n\nPrevious result from " + cursor.LastAgent + "."
		}
		return cursor, &Intent{Revision: cursor.Revision, Recipient: recipient, Purpose: "work", Step: recipient, Attempt: cursor.Attempt,
			Instruction: text, HandoffRequired: true, Handoff: cloneHandoff(cursor.Handoff)}, nil
	}
	if current.Revision == 0 || current.Phase == Completed {
		if (current.Revision == 0 && !zeroCursor(current)) || (current.Revision > 0 && current.Phase != Completed) || event.Kind != "start" || event.Actor != lead ||
			event.MessageID != "" || strings.TrimSpace(event.Task) == "" || event.Recipient != "" || event.Instruction != "" || event.Handoff != nil || len(event.Accepted) != 0 || event.Reason != "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Step, next.Attempt, next.Phase, next.Task = "coordinate", 0, Reviewing, event.Task
		next.Instruction, next.LastAgent, next.Feedback, next.Handoff, next.DispatchID, next.Attempts = "", "", "", nil, "", nil
		return coordinate(next, "")
	}
	if current.Phase == Reviewing && current.Step == "coordinate" && event.Actor == lead && current.DispatchID != "" && event.MessageID == current.DispatchID {
		switch event.Kind {
		case "dispatch":
			if event.Task != "" || event.Handoff != nil || len(event.Accepted) != 0 || event.Reason != "" {
				return Cursor{}, nil, ErrTransition
			}
			return assign(next, event.Recipient, event.Instruction)
		case "complete":
			if event.Task != "" || event.Recipient != "" || event.Instruction != "" || event.Handoff != nil || len(event.Accepted) != 0 || event.Reason != "" {
				return Cursor{}, nil, ErrTransition
			}
			next.Step, next.Phase, next.DispatchID = "done", Completed, ""
			return next, nil, nil
		case "blocked":
			if strings.TrimSpace(event.Reason) == "" || event.Task != "" || event.Recipient != "" || event.Instruction != "" || event.Handoff != nil || len(event.Accepted) != 0 {
				return Cursor{}, nil, ErrTransition
			}
			next.Phase, next.DispatchID, next.Feedback = Paused, "", event.Reason
			return next, nil, nil
		default:
			return Cursor{}, nil, ErrTransition
		}
	}
	if current.Phase == Paused {
		if event.Kind != "resume" || event.Actor != lead || strings.TrimSpace(event.Reason) == "" || event.MessageID != "" || event.Task != "" ||
			event.Recipient != "" || event.Instruction != "" || event.Handoff != nil || len(event.Accepted) != 0 {
			return Cursor{}, nil, ErrTransition
		}
		next.Step, next.Phase, next.DispatchID = "coordinate", Reviewing, ""
		return coordinate(next, event.Reason)
	}
	if current.Phase != Executing || !allowed(current.Step) || event.Actor != current.Step || current.DispatchID == "" || event.MessageID != current.DispatchID {
		return Cursor{}, nil, ErrTransition
	}
	if event.Task != "" || event.Recipient != "" || event.Instruction != "" || len(event.Accepted) != 0 {
		return Cursor{}, nil, ErrTransition
	}
	switch event.Kind {
	case "handoff":
		if !validHandoff(event.Handoff) || event.Reason != "" {
			return Cursor{}, nil, ErrTransition
		}
		next.Handoff, next.Feedback = cloneHandoff(event.Handoff), ""
	case "retry", "blocked":
		if strings.TrimSpace(event.Reason) == "" || event.Handoff != nil {
			return Cursor{}, nil, ErrTransition
		}
		next.Feedback = event.Reason
	default:
		return Cursor{}, nil, ErrTransition
	}
	next.LastAgent, next.Step, next.Phase = event.Actor, "coordinate", Reviewing
	return coordinate(next, "")
}

func cloneAttempts(attempts map[string]int) map[string]int {
	if len(attempts) == 0 {
		return nil
	}
	copy := make(map[string]int, len(attempts))
	for step, count := range attempts {
		copy[step] = count
	}
	return copy
}

func cloneHandoff(h *Handoff) *Handoff {
	if h == nil {
		return nil
	}
	return &Handoff{Summary: h.Summary, Evidence: append([]string{}, h.Evidence...), Next: h.Next}
}
