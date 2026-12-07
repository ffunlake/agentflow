package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/runtime"
)

func initSmallProject(t *testing.T) string {
	t.Helper()
	root, err := projectRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	if code := initProject([]string{"--project", root, "--yes"}, strings.NewReader(""), false, &out, &diagnostic); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	return root
}

func TestProjectInitAndDryRunUseSmallWorkflow(t *testing.T) {
	root := initSmallProject(t)
	team, err := config.LoadProjectTeam(root)
	if err != nil {
		t.Fatal(err)
	}
	if team != config.DefaultProjectTeam() {
		t.Fatal(team)
	}
	var out, diagnostic bytes.Buffer
	if code := Run([]string{"start", "--project", root, "--change", "add-login", "--task", "add login", "--dry-run", "--json"}, &out, &diagnostic, "test"); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	var plan runtime.StartupPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	o := plan.Config.Workflow.OpenSpec
	if len(o.Definition.Artifacts) != 1 || o.Definition.Artifacts[0].Generates != "task.md" || o.Definition.Apply.Tracks != "" || len(o.Bindings) != 3 {
		t.Fatal(o)
	}
	if o.Bindings["verify"].Agent != "reviewer" || o.Bindings["verify"].Changes != "apply" || o.Bindings["apply"].Reviewer != "" {
		t.Fatal(o.Bindings)
	}
	for _, s := range plan.Config.Workflow.RuntimeSteps() {
		if s.MaxAttempts != 3 {
			t.Fatal(s)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "openspec", "changes")); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote change files", err)
	}
	out.Reset()
	diagnostic.Reset()
	if code := Run([]string{"workflow", "explain", "--project", root}, &out, &diagnostic, "test"); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	for _, text := range []string{"small-team v1", "task.md", "builder (codex)", "reviewer (codex)", "changes → apply"} {
		if !strings.Contains(out.String(), text) {
			t.Fatal(text, out.String())
		}
	}
}

func TestProjectInitSupportsClaudeWorkerAndMain(t *testing.T) {
	root := t.TempDir()
	var out, diagnostic bytes.Buffer
	if code := initProject([]string{"--project", root, "--yes", "--main", "claude", "--worker", "claude", "--reviewer", "opencode"}, strings.NewReader(""), false, &out, &diagnostic); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	_, r, err := resolveSmallTeam(root, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if r.Agents["main"].Tool != "claude" || r.Agents["builder"].Tool != "claude" {
		t.Fatal(r.Agents)
	}
}

func TestInitInteractivePreviewAndCancelDoNotWrite(t *testing.T) {
	for _, test := range []struct {
		answer string
		want   int
	}{{"\n\n\nn\n", 0}, {"\n", 2}, {"bogus\n\n\ny\n", 2}} {
		root := t.TempDir()
		var out, diagnostic bytes.Buffer
		code := initProject([]string{"--project", root}, strings.NewReader(test.answer), true, &out, &diagnostic)
		if code != test.want {
			t.Fatal(code, diagnostic.String())
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			t.Fatal("canceled init wrote files", entries, err)
		}
	}
	root := t.TempDir()
	var out, diagnostic bytes.Buffer
	if code := initProject([]string{"--project", root}, strings.NewReader("codex\ncodex\nopencode\ny\n"), true, &out, &diagnostic); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	team, err := config.LoadProjectTeam(root)
	if err != nil || team.Main != "codex" || team.Reviewer != "opencode" {
		t.Fatal(team, err)
	}
}

func TestInitDoesNotOverwriteOrFollowSymlinks(t *testing.T) {
	root := initSmallProject(t)
	file := filepath.Join(root, ".agentflow", "team.yaml")
	before, _ := os.ReadFile(file)
	var out, diagnostic bytes.Buffer
	if code := initProject([]string{"--project", root, "--yes", "--main", "codex"}, strings.NewReader(""), false, &out, &diagnostic); code == 0 {
		t.Fatal("overwrote existing config")
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(before, after) {
		t.Fatal("modified existing config")
	}
	project := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(project, ".agentflow")); err != nil {
		t.Fatal(err)
	}
	if code := initProject([]string{"--project", project, "--yes"}, strings.NewReader(""), false, &out, &diagnostic); code == 0 {
		t.Fatal("followed initialization symlink")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("wrote outside project")
	}
}

func TestStartRejectsBadOrExistingChangesBeforeLaunch(t *testing.T) {
	root := initSmallProject(t)
	for _, change := range []string{"../escape", "archive", "Bad Name"} {
		var out, diagnostic bytes.Buffer
		if code := Run([]string{"start", "--project", root, "--change", change, "--dry-run"}, &out, &diagnostic, "test"); code == 0 {
			t.Fatal("accepted invalid change", change)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "openspec", "changes", "existing"), 0700); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	if code := Run([]string{"start", "--project", root, "--change", "existing"}, &out, &diagnostic, "test"); code == 0 || !strings.Contains(diagnostic.String(), "already exists") {
		t.Fatal(code, diagnostic.String())
	}
}

func TestStartRejectsRegisteredChangeEvenWithDifferentRunID(t *testing.T) {
	root := initSmallProject(t)
	dir := filepath.Join(root, ".agentflow", "changes")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pending.json")
	receipt := []byte(`{"run":"original","run_dir":"/private/tmp/original"}`)
	if err := os.WriteFile(path, receipt, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	if code := Run([]string{"start", "--project", root, "--change", "pending", "--run", "different-run"}, &out, &diagnostic, "test"); code == 0 || !strings.Contains(diagnostic.String(), "already registered") {
		t.Fatal(code, diagnostic.String())
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, receipt) {
		t.Fatal("changed existing registration")
	}
}

func TestMissingToolsDoNotRegisterChange(t *testing.T) {
	root := initSmallProject(t)
	t.Setenv("PATH", t.TempDir())
	var out, diagnostic bytes.Buffer
	if code := Run([]string{"start", "--project", root, "--change", "missing-tools"}, &out, &diagnostic, "test"); code == 0 || !strings.Contains(diagnostic.String(), "executable unavailable") {
		t.Fatal(code, diagnostic.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".agentflow", "changes")); !os.IsNotExist(err) {
		t.Fatal("missing dependencies consumed change", err)
	}
}

func TestSmallTeamChangesRepeatOnlyApplyAndReview(t *testing.T) {
	root := initSmallProject(t)
	_, r, err := resolveSmallTeam(root, "sample")
	if err != nil {
		t.Fatal(err)
	}
	w := r.Workflow
	c := loopcore.Cursor{}
	advance := func(actor, kind, reason string) {
		t.Helper()
		e := loopcore.Event{ID: kind + string(rune('a'+c.Revision)), Revision: c.Revision, Kind: kind, Actor: actor, MessageID: c.DispatchID, Reason: reason}
		if kind == "start" {
			e.Task = "Implement feature"
		}
		if kind == "handoff" {
			e.Handoff = &loopcore.Handoff{Summary: "done", Evidence: []string{"actual result"}, Next: "review"}
		}
		next, intent, err := loopcore.Advance(w, "main", c, e)
		if err != nil {
			t.Fatal(c, e, err)
		}
		c = next
		if intent != nil {
			c.DispatchID = "dispatch" + e.ID
		}
	}
	advance("main", "start", "")
	if c.Step != "task" {
		t.Fatal(c)
	}
	advance("builder", "handoff", "")
	if c.Step != "apply" {
		t.Fatal(c)
	}
	advance("builder", "handoff", "")
	if c.Step != "verify" {
		t.Fatal(c)
	}
	advance("reviewer", "changes", "missing behavior")
	if c.Step != "apply" || !c.Artifacts["task"] || c.Artifacts["apply"] {
		t.Fatal(c)
	}
	advance("builder", "handoff", "")
	advance("reviewer", "changes", "tests fail")
	if c.Attempts["apply"] != 3 || c.Attempts["task"] != 1 {
		t.Fatal(c)
	}
	advance("builder", "handoff", "")
	advance("reviewer", "changes", "still fails")
	if c.Phase != loopcore.Exhausted || c.Attempts["task"] != 1 {
		t.Fatal(c)
	}
}
