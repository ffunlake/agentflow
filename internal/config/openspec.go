package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentflow/internal/openspec"
	"gopkg.in/yaml.v3"
)

// OpenSpecWorkflow uses the community schema unchanged. bindings are the
// AgentFlow extension that assigns artifact/apply/verify work to native seats.
type OpenSpecWorkflow struct {
	Schema            string                     `yaml:"schema" json:"schema"`
	Project           string                     `yaml:"project" json:"project"`
	Change            string                     `yaml:"change" json:"change"`
	Bindings          map[string]OpenSpecBinding `yaml:"bindings" json:"bindings"`
	Definition        *openspec.Schema           `yaml:"definition,omitempty" json:"definition,omitempty"`
	Context           string                     `yaml:"context,omitempty" json:"context,omitempty"`
	Rules             map[string][]string        `yaml:"rules,omitempty" json:"rules,omitempty"`
	OperationGuidance map[string][]string        `yaml:"operation_guidance,omitempty" json:"operation_guidance,omitempty"`
}

type OpenSpecBinding struct {
	Agent       string `yaml:"agent" json:"agent"`
	Reviewer    string `yaml:"reviewer,omitempty" json:"reviewer,omitempty"`
	MaxAttempts int    `yaml:"max_attempts,omitempty" json:"max_attempts,omitempty"`
	Changes     string `yaml:"changes,omitempty" json:"changes,omitempty"`
}

func validateOpenSpec(w *Workflow, ids []string, lead string) error {
	if w.OpenSpec == nil || w.Flow != "" || len(w.Workers) != 0 || w.MaxAttempts != nil || w.Entry != "" || w.Completion != "" || len(w.Steps) != 0 {
		return invalid("workflow", "openspec requires only type and openspec settings")
	}
	o := w.OpenSpec
	if o.Schema == "" || o.Project == "" || !openspec.ID.MatchString(o.Change) || o.Change == "archive" {
		return invalid("workflow.openspec", "schema path, project path and kebab-case change are required")
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	if len(o.Bindings) < 3 {
		return invalid("workflow.openspec.bindings", "map every artifact, apply and verify to agents")
	}
	for stage, b := range o.Bindings {
		if !openspec.ID.MatchString(stage) || !known[b.Agent] || b.Agent == lead || b.Reviewer != "" && (!known[b.Reviewer] || b.Reviewer == b.Agent) || b.MaxAttempts < 0 || b.MaxAttempts > 10 {
			return invalid("workflow.openspec.bindings."+stage, "requires a non-lead agent, a different optional reviewer, and max_attempts in 1–10")
		}
	}
	if o.Definition == nil {
		return nil
	} // Source paths are frozen by Resolve.
	if !filepath.IsAbs(o.Project) || !filepath.IsAbs(o.Schema) {
		return invalid("workflow.openspec", "resolved paths must be absolute")
	}
	if err := o.Definition.Validate(); err != nil {
		return invalid("workflow.openspec.schema", err.Error())
	}
	stages := map[string]bool{"apply": true, "verify": true}
	for _, a := range o.Definition.Artifacts {
		stages[a.ID] = true
		if a.TemplateText == "" {
			return invalid("workflow.openspec.definition", "frozen artifact templates are required")
		}
	}
	for stage := range stages {
		if _, ok := o.Bindings[stage]; !ok {
			return invalid("workflow.openspec.bindings."+stage, "missing agent binding")
		}
	}
	for stage, b := range o.Bindings {
		if !stages[stage] {
			return invalid("workflow.openspec.bindings."+stage, "unknown OpenSpec stage")
		}
		target := b.Changes
		if target == "" {
			continue
		}
		if !stages[target] || target == stage || !o.DependsOn(stage, target) {
			return invalid("workflow.openspec.bindings."+stage+".changes", "must target an upstream dependency")
		}
	}
	return nil
}

func resolveOpenSpec(w *Workflow, base string) error {
	if w == nil || w.Kind() != WorkflowOpenSpec {
		return nil
	}
	o := w.OpenSpec
	if o.Definition != nil || o.Context != "" || len(o.Rules) != 0 || len(o.OperationGuidance) != 0 {
		return invalid("workflow.openspec", "definition/context/rules are reserved for the frozen snapshot; use OpenSpec project config")
	}
	o.Schema = absolute(base, o.Schema)
	o.Project = absolute(base, o.Project)
	definition, err := openspec.Load(o.Schema)
	if err != nil {
		return &FieldError{Path: "workflow.openspec.schema", Message: "load OpenSpec schema", Cause: err}
	}
	o.Definition = definition
	file := filepath.Join(o.Project, "openspec", "config.yaml")
	body, err := openspec.ReadFile(file)
	if err == nil {
		var project struct {
			Context    string              `yaml:"context"`
			Rules      map[string][]string `yaml:"rules"`
			Store      string              `yaml:"store"`
			Operations map[string]struct {
				Guidance []string `yaml:"guidance"`
			} `yaml:"operations"`
		}
		if len(body) > 256*1024 {
			return invalid("workflow.openspec.project", "project config exceeds 256 KiB")
		}
		if err := yaml.Unmarshal(body, &project); err != nil {
			return err
		}
		if project.Store != "" {
			return invalid("workflow.openspec.project", "external stores are not supported; select a local OpenSpec project")
		}
		o.Context, o.Rules = project.Context, project.Rules
		for artifact, rules := range o.Rules {
			o.Rules[artifact] = append([]string{}, rules...)
		}
		o.OperationGuidance = map[string][]string{}
		for operation, value := range project.Operations {
			o.OperationGuidance[operation] = append([]string{}, value.Guidance...)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func cloneOpenSpecWorkflow(w *Workflow) *Workflow {
	body, _ := json.Marshal(w)
	var clone Workflow
	_ = json.Unmarshal(body, &clone)
	return &clone
}

func (o *OpenSpecWorkflow) Stages() []string {
	if o == nil || o.Definition == nil {
		return nil
	}
	ids := make([]string, 0, len(o.Definition.Artifacts)+2)
	for _, a := range o.Definition.Artifacts {
		ids = append(ids, a.ID)
	}
	return append(ids, "apply", "verify")
}

func (o *OpenSpecWorkflow) Dependencies(stage string) []string {
	if stage == "verify" {
		return []string{"apply"}
	}
	if stage == "apply" {
		ids := []string{}
		for _, a := range o.Definition.Artifacts {
			ids = append(ids, a.ID)
		}
		return ids
	}
	for _, a := range o.Definition.Artifacts {
		if a.ID == stage {
			return a.Requires
		}
	}
	return nil
}

func (o *OpenSpecWorkflow) DependsOn(stage, target string) bool {
	seen := map[string]bool{}
	pending := append([]string{}, o.Dependencies(stage)...)
	for len(pending) > 0 {
		dep := pending[0]
		pending = pending[1:]
		if dep == target {
			return true
		}
		if seen[dep] {
			continue
		}
		seen[dep] = true
		pending = append(pending, o.Dependencies(dep)...)
	}
	return false
}

func (o *OpenSpecWorkflow) ChangeDir() string {
	return filepath.Join(o.Project, "openspec", "changes", o.Change)
}

func (w *Workflow) openSpecSteps() []WorkflowStep {
	o := w.OpenSpec
	if o == nil || o.Definition == nil {
		return nil
	}
	steps := []WorkflowStep{}
	for _, id := range o.Stages() {
		binding := o.Bindings[id]
		attempts := binding.MaxAttempts
		if attempts == 0 {
			attempts = 3
		}
		text := ""
		acceptance := []string{}
		for _, a := range o.Definition.Artifacts {
			if a.ID == id {
				text = fmt.Sprintf("OpenSpec artifact: %s\nWrite output: %s\n%s\n%s\nTemplate:\n%s", id, a.Generates, a.Description, a.Instruction, a.TemplateText)
				acceptance = []string{"The declared OpenSpec output exists and satisfies the artifact instructions and template."}
			}
		}
		if id == "apply" {
			text = "OpenSpec apply: implement the change from the completed artifacts. Read the schema's task tracker and mark only verified tasks [x].\nTask tracker: " + o.Definition.Apply.Tracks + "\n" + o.Definition.Apply.Instruction
			acceptance = []string{"All tracked tasks are complete and implementation evidence is verified."}
			if o.Definition.Apply.Tracks == "" {
				text = "OpenSpec apply: implement the scope and acceptance checks in the completed artifact. Run relevant checks and return actual implementation evidence.\n" + o.Definition.Apply.Instruction
				acceptance = []string{"The task scope is implemented and relevant checks have verified its acceptance criteria."}
			}
		}
		if id == "verify" {
			text = "OpenSpec verify: independently verify the specification scenarios, implementation and task checklist. Run relevant checks and return truthful evidence. Report blocked when necessary. Do not archive the change or merge specs automatically."
			acceptance = []string{"Specification scenarios and implementation are verified, with no unfinished tasks."}
			if o.Definition.Apply.Tracks == "" {
				text = "OpenSpec verify: independently read the task brief and actual implementation. Run relevant acceptance checks and report truthful evidence. Do not modify the implementation or brief. Return changes with concrete correction requests when acceptance fails, blocked for a user decision, or handoff only after verification. Do not create additional planning documents, archive or merge specs."
				acceptance = []string{"Independent review confirms the task brief's acceptance criteria against the actual implementation and check results."}
			}
		}
		outputs := []string{}
		for _, a := range o.Definition.Artifacts {
			outputs = append(outputs, a.ID+" = "+a.Generates)
		}
		text = "OpenSpec project: " + o.Project + "\nChange directory: " + o.ChangeDir() + "\nCurrent stage: " + id + "\nRead dependencies: " + strings.Join(o.Dependencies(id), ", ") + "\nFrozen artifact paths:\n" + strings.Join(outputs, "\n") + "\nTask tracker: " + o.Definition.Apply.Tracks + "\n" + text
		if o.Context != "" {
			text += "\nProject context:\n" + o.Context
		}
		if id != "apply" && id != "verify" && len(o.Rules[id]) != 0 {
			text += "\nArtifact rules:\n- " + strings.Join(o.Rules[id], "\n- ")
		}
		if len(o.OperationGuidance[id]) != 0 {
			text += "\nAdvisory operation guidance (follow only when compatible with the assigned task):\n- " + strings.Join(o.OperationGuidance[id], "\n- ")
		}
		if id != "verify" {
			text += "\nWhen executing (not reviewing), create the change metadata .openspec.yaml with schema: " + o.Definition.Name + " if missing."
		}
		text += " Preserve existing artifacts unless this assignment requests revision. Resolve artifact paths relative to the change directory; implementation paths follow the project root and original task. Return the AgentFlow result protocol after verifying the output."
		steps = append(steps, WorkflowStep{ID: id, Execute: WorkflowExecute{Agent: binding.Agent}, Reviewer: binding.Reviewer, Instruction: text, Acceptance: acceptance, HandoffRequired: true, MaxAttempts: attempts})
	}
	return steps
}
