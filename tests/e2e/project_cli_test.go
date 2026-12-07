package e2e_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmallTeamCLIFromCompiledBinary(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "agentflow")
	build := exec.Command("go", "build", "-mod=readonly", "-o", binary, "./cmd/agentflow")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	project := t.TempDir()
	invoke := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(args, err, string(out))
		}
		return out
	}
	invoke("init", "--project", project, "--yes")
	before, err := os.ReadFile(filepath.Join(project, ".agentflow", "team.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "context_dir") || strings.Contains(string(before), "layout") {
		t.Fatal("init exposed low-level runtime fields", string(before))
	}
	explained := invoke("workflow", "explain", "--project", project)
	if !strings.Contains(string(explained), "task.md") || !strings.Contains(string(explained), "独立审查") {
		t.Fatal(string(explained))
	}
	out := invoke("start", "--project", project, "--change", "first-task", "--dry-run", "--json")
	var plan struct {
		Status   string `json:"status"`
		Executed bool   `json:"executed"`
		Config   struct {
			Workflow struct {
				OpenSpec struct {
					Change   string         `json:"change"`
					Bindings map[string]any `json:"bindings"`
				} `json:"openspec"`
			} `json:"workflow"`
		} `json:"config"`
	}
	if err := json.Unmarshal(out, &plan); err != nil {
		t.Fatal(err, string(out))
	}
	if plan.Status != "PLANNED" || plan.Executed || plan.Config.Workflow.OpenSpec.Change != "first-task" || len(plan.Config.Workflow.OpenSpec.Bindings) != 3 {
		t.Fatal(string(out))
	}
	if _, err := os.Stat(filepath.Join(project, "openspec", "changes")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote change", err)
	}
	cmd := exec.Command(binary, "init", "--project", project, "--yes", "--main", "codex")
	if err := cmd.Run(); err == nil {
		t.Fatal("repeat init overwrote user config")
	}
	after, _ := os.ReadFile(filepath.Join(project, ".agentflow", "team.yaml"))
	if string(before) != string(after) {
		t.Fatal("repeat init changed team")
	}
	// Exercise the real start command up to its external launch boundary without
	// calling a model: the fake cmux fails immediately. The registration and
	// generated config must survive, and another run ID must not launch again.
	tools := t.TempDir()
	for _, name := range []string{"codex", "opencode", "cmux"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\nexit 7\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	runTemp := t.TempDir()
	start := exec.Command(binary, "start", "--project", project, "--change", "launch-failure", "--json")
	start.Env = append(os.Environ(), "PATH="+tools, "TMPDIR="+runTemp, "TMP="+runTemp, "TEMP="+runTemp)
	if out, err := start.CombinedOutput(); err == nil {
		t.Fatal("fake launch unexpectedly succeeded", string(out))
	}
	claimPath := filepath.Join(project, ".agentflow", "changes", "launch-failure.json")
	claim, err := os.ReadFile(claimPath)
	if err != nil {
		t.Fatal("failed startup lost registration", err)
	}
	var record struct {
		Run    string `json:"run"`
		RunDir string `json:"run_dir"`
		Reopen string `json:"reopen"`
	}
	if err := json.Unmarshal(claim, &record); err != nil || record.Run == "" || record.RunDir == "" || record.Reopen == "" {
		t.Fatal(string(claim), err)
	}
	if _, err := os.Stat(filepath.Join(record.RunDir, "team.generated.json")); err != nil {
		t.Fatal("missing generated execution config", err)
	}
	repeat := exec.Command(binary, "start", "--project", project, "--change", "launch-failure", "--run", "another-run")
	if out, err := repeat.CombinedOutput(); err == nil || !strings.Contains(string(out), "already registered") {
		t.Fatal("replayed registered change", err, string(out))
	}
}
