package runtime

import (
	"errors"
	"path/filepath"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/store"
)

func TestVisibleWorkflowExamplesHaveNativeRecipients(t *testing.T) {
	for _, name := range []string{"openspec.yaml", "team.yaml", "approval.yaml", "pipeline.yaml", "workflow.yaml", "lead-routed.yaml", "native-codex.yaml", "native-claude.yaml", "headless-codex.yaml", "headless-opencode.yaml"} {
		t.Run(name, func(t *testing.T) {
			source, err := config.Load(filepath.Join("..", "..", "examples", name))
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := config.Resolve(source, config.ResolveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := NativeWorkflowRecipients(resolved); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClaudeVisibleRoutingAndModeBoundaries(t *testing.T) {
	r := &config.Resolved{Terminal: "cmux", Lead: "main", Agents: map[string]config.ResolvedAgent{"main": {Tool: "claude", Session: "persistent"}, "builder": {Tool: "claude", Session: "persistent"}}, Workflow: &config.Workflow{Type: config.WorkflowLeadRouted, Workers: []string{"builder"}}}
	if recipients, err := NativeWorkflowRecipients(r); err != nil || len(recipients["claude"]) != 1 {
		t.Fatal(recipients, err)
	}
	for _, id := range []string{"main", "builder"} {
		role := r.Agents[id]
		role.Args = []string{"--safe-mode"}
		r.Agents[id] = role
		if _, err := NativeWorkflowRecipients(r); err == nil {
			t.Fatal("accepted explicit headless mode for", id)
		}
		role.Args = nil
		r.Agents[id] = role
	}
	r.Terminal = "orca"
	if _, err := NativeWorkflowRecipients(r); err == nil {
		t.Fatal("Claude worker was routed through Orca")
	}
}

func TestNativeWorkflowRecipientsRoutesOpenCodeAndPersistentCodex(t *testing.T) {
	resolved := &config.Resolved{
		Lead: "main",
		Agents: map[string]config.ResolvedAgent{
			"main":     {Tool: "opencode", Session: "persistent"},
			"builder":  {Tool: "codex", Session: "persistent"},
			"reviewer": {Tool: "opencode", Session: "fresh"},
		},
		Workflow: &config.Workflow{Type: config.WorkflowLeadRouted, Workers: []string{"builder", "reviewer"}},
	}
	recipients, err := NativeWorkflowRecipients(resolved)
	if err != nil || len(recipients["codex"]) != 1 || recipients["codex"][0] != "builder" || len(recipients["opencode"]) != 1 || recipients["opencode"][0] != "reviewer" {
		t.Fatal(recipients, err)
	}
	for _, test := range []struct {
		name    string
		tool    string
		session string
		code    string
	}{
		{name: "Codex fresh", tool: "codex", session: "fresh", code: "CODEX_FRESH_UNSUPPORTED"},
		{name: "Claude fresh", tool: "claude", session: "fresh", code: "CLAUDE_FRESH_UNSUPPORTED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			copy := *resolved
			copy.Agents = map[string]config.ResolvedAgent{}
			for id, role := range resolved.Agents {
				copy.Agents[id] = role
			}
			role := copy.Agents["builder"]
			role.Tool, role.Session = test.tool, test.session
			copy.Agents["builder"] = role
			_, err := NativeWorkflowRecipients(&copy)
			var diagnostic *store.MessagingError
			if !errors.As(err, &diagnostic) || diagnostic.Code != test.code {
				t.Fatal(err)
			}
		})
	}
	approval := *resolved
	approval.Workflow = &config.Workflow{Type: config.WorkflowApproval, Entry: "work", Completion: "done", Steps: []config.WorkflowStep{{ID: "work", Execute: config.WorkflowExecute{Agent: "main"}, Approver: "reviewer"}}}
	_, err = NativeWorkflowRecipients(&approval)
	var diagnostic *store.MessagingError
	if !errors.As(err, &diagnostic) || diagnostic.Code != "NATIVE_LEAD_EXECUTOR_UNSUPPORTED" {
		t.Fatal(err)
	}
}
