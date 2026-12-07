package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"agentflow/internal/coordinator"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
)

func TestWorkflowBriefDistinguishesWorkerFromLeadAndCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, phase, action string
		awaiting            bool
		diagnostics         []runtime.Diagnostic
	}{
		{"working", loopcore.Executing, "WAIT_FOR_WORKER", false, nil},
		{"initial decision", loopcore.Reviewing, "DECIDE_NOW", true, nil},
		{"first review", loopcore.Reviewing, "DECIDE_NOW", true, nil},
		{"second review", loopcore.Reviewing, "DECIDE_NOW", true, nil},
		{"completed", loopcore.Completed, "REPORT_COMPLETION", false, nil},
		{"paused", loopcore.Paused, "RESOLVE_BLOCKER", false, nil},
		{"failed", loopcore.Executing, "INSPECT_ERROR", false, []runtime.Diagnostic{{Code: "ERROR"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := loopcore.Cursor{Revision: 15, Phase: tc.phase, LastAgent: "reviewer", Handoff: &loopcore.Handoff{Summary: "second review finished", Evidence: []string{"review.md"}}}
			r := coordinator.Result{Status: "WORKFLOW_STATUS", WorkflowCurrent: &c, AwaitingActor: tc.awaiting, Diagnostics: tc.diagnostics}
			out := briefWorkflowResult(r)
			if out.NextAction != tc.action || out.LastAgent != "reviewer" || out.LatestReport.Summary != "second review finished" || out.Revision != 15 {
				t.Fatal(out)
			}
		})
	}
}

func TestWorkflowBriefControlSurvivesLongReportsWithoutLosingFullEvidence(t *testing.T) {
	h := &loopcore.Handoff{Summary: strings.Repeat("审查报告", 5000), Evidence: []string{strings.Repeat("证据", 2000), "review.md", "extra.log"}, Next: strings.Repeat("下一步", 1000)}
	c := loopcore.Cursor{Revision: 15, Phase: loopcore.Reviewing, LastAgent: "reviewer", Handoff: h}
	r := coordinator.Result{Status: "WORKFLOW_STATUS", WorkflowCurrent: &c, AwaitingActor: true}
	out := briefWorkflowResult(r)
	body, err := json.Marshal(out)
	if err != nil || len([]rune(string(body))) > 1800 || !out.LatestReport.Truncated || out.NextAction != "DECIDE_NOW" || !out.AwaitingActor {
		t.Fatal(len(body), out, err)
	}
	if h.Summary != strings.Repeat("审查报告", 5000) || len(h.Evidence) != 3 {
		t.Fatal("presentation mutated original report")
	}
	if strings.Index(string(body), "next_action") > strings.Index(string(body), "latest_report") {
		t.Fatal("control facts must precede report text")
	}
}
