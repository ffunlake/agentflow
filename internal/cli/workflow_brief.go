package cli

import (
	"agentflow/internal/coordinator"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
)

// Keep control facts before report text. Full receipts stay available through
// the existing JSON API; the managed lead shouldn't parse repeated wire bodies.
type workflowBrief struct {
	Reason        string               `json:"reason,omitempty"`
	Stage         string               `json:"stage,omitempty"`
	Artifacts     map[string]bool      `json:"artifacts,omitempty"`
	Status        string               `json:"status"`
	Revision      int64                `json:"revision"`
	Phase         string               `json:"phase"`
	NextAction    string               `json:"next_action"`
	AwaitingActor bool                 `json:"awaiting_actor"`
	LastAgent     string               `json:"last_agent,omitempty"`
	Recipient     string               `json:"recipient,omitempty"`
	Delivery      string               `json:"delivery,omitempty"`
	LatestReport  *workflowBriefReport `json:"latest_report,omitempty"`
	Diagnostics   []runtime.Diagnostic `json:"diagnostics"`
}

type workflowBriefReport struct {
	Summary        string   `json:"summary"`
	Evidence       []string `json:"evidence"`
	Next           string   `json:"suggested_next,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
	DetailsCommand string   `json:"details_command"`
}

func briefWorkflowResult(r coordinator.Result) workflowBrief {
	out := workflowBrief{Status: r.Status, NextAction: "INSPECT_ERROR", AwaitingActor: r.AwaitingActor, Diagnostics: r.Diagnostics}
	c := r.WorkflowCurrent
	if c == nil && r.Workflow != nil {
		c = &r.Workflow.Cursor
	}
	if c == nil {
		return out
	}
	out.Revision, out.Phase, out.LastAgent = c.Revision, c.Phase, c.LastAgent
	out.Stage, out.Artifacts = c.Step, c.Artifacts
	out.Reason = c.Feedback
	switch {
	case r.Status == "FAILED" || len(r.Diagnostics) > 0:
		out.NextAction = "INSPECT_ERROR"
	case c.Phase == loopcore.Completed:
		out.NextAction = "REPORT_COMPLETION"
	case c.Phase == loopcore.Paused:
		out.NextAction = "RESOLVE_BLOCKER"
	case c.Phase == loopcore.Exhausted:
		out.NextAction = "REPORT_EXHAUSTED"
	case r.AwaitingActor:
		out.NextAction = "DECIDE_NOW"
	default:
		out.NextAction = "WAIT_FOR_WORKER"
	}
	if r.Dispatch != nil {
		out.Recipient = r.Dispatch.Message.Recipient
		out.Delivery = r.Dispatch.Delivery.Phase
	}
	if c.Handoff != nil {
		h := c.Handoff
		report := &workflowBriefReport{DetailsCommand: `"$AGENTFLOW_BIN" workflow status --json --brief=false`}
		report.Summary, report.Truncated = briefText(h.Summary, 700)
		var truncated bool
		report.Next, truncated = briefText(h.Next, 180)
		report.Truncated = report.Truncated || truncated
		for i, e := range h.Evidence {
			if i == 2 {
				report.Truncated = true
				break
			}
			text, cut := briefText(e, 220)
			report.Truncated = report.Truncated || cut
			report.Evidence = append(report.Evidence, text)
		}
		out.LatestReport = report
	}
	return out
}

func briefText(text string, limit int) (string, bool) {
	runes := []rune(text)
	if len(runes) <= limit {
		return text, false
	}
	return string(runes[:limit]) + "…", true
}
