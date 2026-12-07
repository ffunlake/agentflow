package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenSpecConfigFreezesSchemaTemplatesAndBindings(t *testing.T) {
	source, err := Load("../../examples/openspec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Resolve(source, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	o := r.Workflow.OpenSpec
	if o.Definition == nil || o.Definition.Artifacts[0].TemplateText == "" || o.Context == "" || len(r.Workflow.RuntimeSteps()) != 6 {
		t.Fatal(o)
	}
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var restored Resolved
	if err := json.Unmarshal(body, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Digest != r.Digest || len(restored.Workflow.OpenSpec.Definition.Artifacts) != 4 {
		t.Fatal("frozen schema lost")
	}
	bad := *source
	bad.Workflow = cloneWorkflow(source.Workflow)
	bad.Workflow.OpenSpec.Bindings["apply"] = OpenSpecBinding{Agent: "unknown"}
	if _, err := Resolve(&bad, ResolveOptions{}); err == nil {
		t.Fatal("accepted unknown agent")
	}
}

func TestOpenSpecFrozenDefinitionSurvivesSourceRemoval(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "templates"), 0700); err != nil {
		t.Fatal(err)
	}
	schema := filepath.Join(root, "schema.yaml")
	text := "name: small\nversion: 1\ndescription: Small workflow\nartifacts:\n  - id: proposal\n    generates: proposal.md\n    description: Proposal\n    template: proposal.md\napply:\n  requires: [proposal]\n"
	if err := os.WriteFile(schema, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	template := filepath.Join(root, "templates", "proposal.md")
	if err := os.WriteFile(template, []byte("# Frozen proposal template\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := Load("../../examples/openspec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source.Workflow.OpenSpec.Schema = schema
	source.Workflow.OpenSpec.Project = root
	source.Workflow.OpenSpec.Bindings = map[string]OpenSpecBinding{"proposal": {Agent: "builder"}, "apply": {Agent: "builder"}, "verify": {Agent: "reviewer"}}
	r, err := Resolve(source, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(r)
	if err := os.Remove(schema); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(template); err != nil {
		t.Fatal(err)
	}
	var restored Resolved
	if err := json.Unmarshal(body, &restored); err != nil {
		t.Fatal(err)
	}
	if err := ValidateWorkflow(restored.Workflow, []string{"main", "builder", "reviewer"}, "main"); err != nil {
		t.Fatal(err)
	}
	if restored.Workflow.OpenSpec.Definition.Artifacts[0].TemplateText != "# Frozen proposal template\n" {
		t.Fatal("template was not frozen")
	}
}
