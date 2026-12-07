package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ProjectTeam is the small-team user-facing config. The complete execution config
// is generated for each run; paths, layout, roles and session policy are managed.
type ProjectTeam struct {
	Version           int    `yaml:"version" json:"version"`
	Terminal          string `yaml:"terminal,omitempty" json:"terminal,omitempty"`
	Main              string `yaml:"main" json:"main"`
	Worker            string `yaml:"worker" json:"worker"`
	Reviewer          string `yaml:"reviewer" json:"reviewer"`
	MaxAttempts       int    `yaml:"max_attempts" json:"max_attempts"`
	WorkerPermissions string `yaml:"worker_permissions" json:"worker_permissions"`
}

func DefaultProjectTeam() ProjectTeam {
	return ProjectTeam{Version: 1, Main: "opencode", Worker: "codex", Reviewer: "codex", MaxAttempts: 3, WorkerPermissions: "default"}
}

func (t ProjectTeam) Validate() error {
	if t.Version != 1 {
		return fmt.Errorf("team version must be 1")
	}
	if t.Terminal != "" && t.Terminal != "cmux" && t.Terminal != "orca" {
		return fmt.Errorf("terminal must be cmux or orca")
	}
	if t.Terminal == "orca" && (t.Worker != "opencode" || t.Reviewer != "opencode") {
		return fmt.Errorf("Orca small teams currently require opencode worker and reviewer")
	}
	for _, tool := range []string{t.Main, t.Worker, t.Reviewer} {
		if tool != "opencode" && tool != "codex" && tool != "claude" {
			return fmt.Errorf("small-team tools must be opencode, codex or claude")
		}
	}
	if t.MaxAttempts < 1 || t.MaxAttempts > 10 {
		return fmt.Errorf("max_attempts must be between 1 and 10")
	}
	if t.WorkerPermissions != "default" && t.WorkerPermissions != "full" {
		return fmt.Errorf("worker_permissions must be default or full")
	}
	return nil
}

func LoadProjectTeam(project string) (ProjectTeam, error) {
	var team ProjectTeam
	file, err := os.Open(filepath.Join(project, ".agentflow", "team.yaml"))
	if err != nil {
		return team, fmt.Errorf("read .agentflow/team.yaml (run agentflow init first): %w", err)
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if err != nil || len(body) > 64*1024 {
		return team, fmt.Errorf("team config unreadable or exceeds 64 KiB")
	}
	d := yaml.NewDecoder(bytes.NewReader(body))
	d.KnownFields(true)
	if err := d.Decode(&team); err != nil {
		return team, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return team, fmt.Errorf("team config must contain exactly one YAML document")
	}
	return team, team.Validate()
}

// ProjectConfig expands the concise config into the existing native/OpenSpec
// execution model. Explain, dry-run and start all resolve this same config.
func ProjectConfig(project, change string, team ProjectTeam) (*Config, error) {
	if err := team.Validate(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(project) {
		return nil, fmt.Errorf("project must be absolute")
	}
	permissions, session, mainPermissions := team.WorkerPermissions, "persistent", "full"
	mainPrompt := "Clarify the user's current task and acceptance criteria before starting if they are ambiguous. Use AgentFlow workflow commands to coordinate the configured small-team process. Do not perform worker assignments yourself. Report verified results or the exact blocker. If the change exhausts its attempt budget, report the feedback to the user and wait for a decision; never restart it automatically."
	workerPrompt := "Perform only your current small-team stage. Keep task.md concise: goal, scope, non-goals and acceptance checks. Implement and self-test during apply, addressing any review feedback. Return concrete evidence and use blocked for decisions you cannot make. Routine work does not need additional planning documents."
	reviewerPrompt := "Independently review the implementation against task.md. Read the actual changes and run relevant checks. Do not modify implementation or task.md. Return handoff with verified evidence if acceptable, changes with specific corrections otherwise, or blocked for a user decision."
	ratio := 0.4
	terminal := team.Terminal
	if terminal == "" {
		terminal = "cmux"
	}
	if terminal == "orca" {
		ratio = 0.5
	}
	c := &Config{Version: 1, Name: "small-team", Terminal: terminal, Lead: "main", ContextDir: filepath.Join(project, ".agentflow", "context"), SourcePath: filepath.Join(project, ".agentflow", "team.yaml"),
		Defaults: Defaults{Cwd: &project, Session: &session, Permissions: &permissions},
		Agents: map[string]Agent{
			"main":     {Tool: &team.Main, Role: "Coordinator", Prompt: &mainPrompt, Permissions: &mainPermissions},
			"builder":  {Tool: &team.Worker, Role: "Implementation", Prompt: &workerPrompt},
			"reviewer": {Tool: &team.Reviewer, Role: "Independent review", Prompt: &reviewerPrompt},
		},
		Layout: &Layout{Split: "columns", Ratio: &ratio, Children: []Layout{{Agent: "main"}, {Split: "rows", Children: []Layout{{Agent: "builder"}, {Agent: "reviewer"}}}}},
		Workflow: &Workflow{Type: WorkflowOpenSpec, OpenSpec: &OpenSpecWorkflow{
			Schema: filepath.Join(project, "openspec", "schemas", "small-team", "schema.yaml"), Project: project, Change: change,
			Bindings: map[string]OpenSpecBinding{"task": {Agent: "builder", MaxAttempts: team.MaxAttempts}, "apply": {Agent: "builder", MaxAttempts: team.MaxAttempts}, "verify": {Agent: "reviewer", Changes: "apply", MaxAttempts: team.MaxAttempts}},
		}},
	}
	return c, Validate(c)
}
