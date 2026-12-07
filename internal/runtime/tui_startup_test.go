package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedWorkerStartupWithholdsActionableRole(t *testing.T) {
	_, resolved := workflowConfig(t)
	plan, err := Compile(resolved, Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewSnapshot(plan, "startup-test")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.resolved.json")
	if err := WriteSnapshot(path, snapshot); err != nil {
		t.Fatal(err)
	}
	command, _, err := LoadTUICommand(path, "builder", "/opt/bin/opencode")
	if err != nil {
		t.Fatal(err)
	}
	prompt := command.Args[len(command.Args)-1]
	if !strings.Contains(prompt, "STARTUP ONLY") || strings.Contains(prompt, snapshot.Config.Agents["builder"].Prompt) {
		t.Fatalf("worker can start implementing before a dispatch: %s", prompt)
	}
}
