//go:build darwin || linux

package desktop

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareCodexUsesProcessPrivateInstructionsAndModel(t *testing.T) {
	p := openParams{
		Model:           "local/model",
		InitialPrompt:   "Coordinate only: \"never implement\"",
		TaskRules:       "Report evidence",
		ProviderContext: "Selected workflow: lead_routed",
	}
	args, err := prepareCodex(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 4 || args[0] != "-c" || args[2] != "--model" || args[3] != p.Model {
		t.Fatalf("unexpected Codex argv: %#v", args)
	}
	config := args[1]
	const key = "developer_instructions="
	if len(config) <= len(key) || config[:len(key)] != key {
		t.Fatalf("Codex config override missing: %q", config)
	}
	var instructions string
	if err := json.Unmarshal([]byte(config[len(key):]), &instructions); err != nil {
		t.Fatalf("developer instructions are not a quoted config string: %v", err)
	}
	for _, expected := range []string{"Coordinate only: \"never implement\"", "Task rules:\nReport evidence", "Selected workflow: lead_routed"} {
		if !strings.Contains(instructions, expected) {
			t.Fatalf("developer instructions missing %q: %q", expected, instructions)
		}
	}

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nprintf 'ARG:%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	cmd := exec.Command("codex", args...)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"ARG:-c\n", "ARG:" + config + "\n", "ARG:--model\n", "ARG:" + p.Model + "\n"} {
		if !strings.Contains(string(output), expected) {
			t.Fatalf("Codex stub did not receive %q: %s", expected, output)
		}
	}
}

func TestPrepareCodexDoesNotTurnInstructionsIntoPromptArgs(t *testing.T) {
	args, err := prepareCodex(openParams{InitialPrompt: "This must not become a positional user prompt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 2 || args[0] != "-c" || args[1] == "This must not become a positional user prompt" {
		t.Fatalf("instructions were passed as a prompt argument: %#v", args)
	}
}
