//go:build darwin || linux

package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceStoreRevisionPaginationAndSizeBoundary(t *testing.T) {
	dir := t.TempDir()
	project := t.TempDir()
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", dir)
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.create("one", project)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.create("two", project)
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.list("", 1)
	if err != nil || len(page.Workspaces) != 1 || page.NextCursor == "" {
		t.Fatalf("first page: %#v, %v", page, err)
	}
	page2, err := s.list(page.NextCursor, 1)
	if err != nil || len(page2.Workspaces) != 1 || page2.NextCursor != "" || page.Workspaces[0].ID == page2.Workspaces[0].ID {
		t.Fatalf("second page: %#v, %v", page2, err)
	}
	first.Workspace.Name = "updated"
	updated, err := s.save(first.Workspace, nil)
	if err != nil || updated.Workspace.Revision != 2 {
		t.Fatalf("save: %#v, %v", updated, err)
	}
	if _, err = s.save(first.Workspace, nil); err == nil || err.Error() != "REVISION_CONFLICT" {
		t.Fatalf("stale revision accepted: %v", err)
	}
	tooLarge := updated.Workspace
	tooLarge.Workflow.Preset = nil // exercise the legacy graph payload; preset saves discard graph fields
	tooLarge.Workflow.Nodes = []WorkflowNode{{RoleID: tooLarge.Roles[0].ID, Instruction: strings.Repeat("x", maxWorkspaceViewBytes)}}
	if _, err = s.save(tooLarge, nil); err == nil || err.Error() != "WORKSPACE_TOO_LARGE" {
		t.Fatalf("oversized view accepted: %v", err)
	}
	unchanged, err := s.get(updated.Workspace.ID)
	if err != nil || unchanged.Workspace.Revision != updated.Workspace.Revision || unchanged.Workspace.Workflow.Preset == nil || unchanged.Workspace.Workflow.Preset.Type != "lead_routed" || len(unchanged.Workspace.Workflow.Nodes) != 0 {
		t.Fatalf("rejected oversized save changed stored workspace: %+v, %v", unchanged.Workspace, err)
	}
	reopened, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := reopened.get(second.Workspace.ID)
	if err != nil || restored.Workspace.Name != "two" {
		t.Fatalf("persisted workspace: %#v, %v", restored, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("data directory permissions: %v, %v", info, err)
	}
}

func TestMainAgentDefaultsToCoordinatorInstructionsAndMigratesBlankWorkspace(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.create("new", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := created.Workspace.Roles[0]
	if main.Kind != "main" || !strings.Contains(main.InitialPrompt, "主协调 Agent") || !strings.Contains(main.InitialPrompt, "不得为了方便而直接实现") || !strings.Contains(main.TaskRules, "agentflow_context") {
		t.Fatalf("new main lacks coordinator-only instructions: %+v", main)
	}

	legacy := created.Workspace
	legacy.ID, legacy.Name = "legacy", "legacy"
	legacy.Roles[0].ID = "legacy-main"
	legacy.Layout = &Layout{Kind: "leaf", RoleID: "legacy-main"}
	legacy.Roles[0].InitialPrompt, legacy.Roles[0].TaskRules = "", ""
	data, err := json.Marshal(workspaceFile{Version: 1, Workspaces: []Workspace{legacy}, Bindings: []RoleRuntime{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path, data, 0600); err != nil {
		t.Fatal(err)
	}
	view, err := s.get("legacy")
	if err != nil {
		t.Fatal(err)
	}
	main = view.Workspace.Roles[0]
	if !strings.Contains(main.InitialPrompt, "主协调 Agent") || !strings.Contains(main.TaskRules, "agentflow_context") {
		t.Fatalf("legacy blank main did not receive coordinator instructions: %+v", main)
	}
	if view.Workspace.Revision != legacy.Revision {
		t.Fatalf("get changed revision while applying in-memory defaults: got %d want %d", view.Workspace.Revision, legacy.Revision)
	}
	var persisted workspaceFile
	data, err = os.ReadFile(s.path)
	if err != nil || json.Unmarshal(data, &persisted) != nil || persisted.Workspaces[0].Roles[0].InitialPrompt != "" {
		t.Fatalf("get should not write migration defaults: %s %v", data, err)
	}
	custom := legacy
	custom.ID, custom.Name = "custom", "custom"
	custom.Roles[0].ID = "custom-main"
	custom.Roles[0].InitialPrompt, custom.Roles[0].TaskRules = "Keep this custom prompt", ""
	if err := s.withLock(true, func(f *workspaceFile) error { f.Workspaces = append(f.Workspaces, custom); return nil }); err != nil {
		t.Fatal(err)
	}
	customView, err := s.get("custom")
	if err != nil || customView.Workspace.Roles[0].InitialPrompt != "Keep this custom prompt" || !strings.Contains(customView.Workspace.Roles[0].TaskRules, "agentflow_context") {
		t.Fatalf("custom main instruction was overwritten or missing default: %+v %v", customView.Workspace.Roles[0], err)
	}
	shell := defaultMainInstructions(Role{Kind: "main", Tool: "shell"})
	if shell.InitialPrompt != "" || shell.TaskRules != "" {
		t.Fatalf("Shell main should retain empty instructions: %+v", shell)
	}
}

func TestKnownLegacyMainInstructionsMigrateAndKeepNativeSession(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.create("legacy-default", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := created.Workspace.Roles[0]
	main.InitialPrompt, main.TaskRules = legacyMainInitialPrompt, legacyMainTaskRules
	created.Workspace.Roles[0] = main
	runtime := created.Runtimes[0]
	runtime.NativeSessionID, runtime.ResumeSupported = "ses_persisted", true
	if err := s.setRuntime(runtime); err != nil {
		t.Fatal(err)
	}
	updated, err := s.save(created.Workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Workspace.Roles[0].InitialPrompt != defaultMainInitialPrompt || updated.Workspace.Roles[0].TaskRules != defaultMainTaskRules {
		t.Fatalf("known legacy default was not migrated: %+v", updated.Workspace.Roles[0])
	}
	if updated.Runtimes[0].NativeSessionID != "ses_persisted" || !updated.Runtimes[0].ResumeSupported {
		t.Fatalf("instruction migration detached native session: %+v", updated.Runtimes[0])
	}
}

func TestWorkflowValidationAllowsCycleWithExit(t *testing.T) {
	main := Role{ID: "main", Kind: "main", Name: "main", Tool: "shell"}
	worker := Role{ID: "worker", Kind: "worker", Name: "worker", Tool: "shell"}
	w := Workspace{ID: "workspace", Name: "test", Project: t.TempDir(), Revision: 1, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Roles: []Role{main, worker}, Workflow: Workflow{MaxDispatches: 10, Nodes: []WorkflowNode{{RoleID: main.ID, Outcomes: []string{"next"}}, {RoleID: worker.ID, Outcomes: []string{"again", "done"}}}, Edges: []WorkflowEdge{{ID: "a", Source: main.ID, Outcome: "next", Target: worker.ID}, {ID: "b", Source: worker.ID, Outcome: "again", Target: main.ID}, {ID: "c", Source: worker.ID, Outcome: "done", Target: "$end"}}}}
	if errs := validateGraph(w); len(errs) != 0 {
		t.Fatalf("cycle with exit should be valid: %v", errs)
	}
	w.Workflow.Edges = w.Workflow.Edges[:2]
	if errs := validateGraph(w); len(errs) == 0 {
		t.Fatal("closed cycle without an end should be invalid")
	}
}

func TestServeOwnsRuntimeLockForLifetime(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	firstDone := make(chan error, 1)
	go func() { firstDone <- Serve(context.Background(), inR, outW) }()
	scanner := bufio.NewScanner(outR)
	if _, err := fmt.Fprintln(inW, `{"id":"hello","method":"host.hello","params":{}}`); err != nil {
		t.Fatal(err)
	}
	if !scanner.Scan() {
		t.Fatalf("first host did not respond: %v", scanner.Err())
	}
	var hello response
	if err := json.Unmarshal(scanner.Bytes(), &hello); err != nil || hello.Error != nil {
		t.Fatalf("hello response: %+v %v", hello, err)
	}
	var blocked bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader("{}\n"), &blocked); err == nil || !strings.Contains(err.Error(), "already owns") {
		t.Fatalf("second host was not rejected: %v", err)
	}
	if _, err := fmt.Fprintln(inW, `{"id":"shutdown","method":"host.shutdown","params":{}}`); err != nil {
		t.Fatal(err)
	}
	if !scanner.Scan() {
		t.Fatalf("shutdown response missing: %v", scanner.Err())
	}
	_ = inW.Close()
	_ = outR.Close()
	if err := <-firstDone; err != nil {
		t.Fatalf("first host shutdown: %v", err)
	}
	var restarted bytes.Buffer
	err := Serve(context.Background(), strings.NewReader("{\"id\":\"hello\",\"method\":\"host.hello\",\"params\":{}}\n"), &restarted)
	if err != nil {
		t.Fatalf("lock was not released: %v", err)
	}
}

func TestWorkspaceToolChangeDetachesOldProviderSession(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.create("one", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime := created.Runtimes[0]
	runtime.NativeSessionID, runtime.ResumeSupported = "ses_old", true
	if err := s.setRuntime(runtime); err != nil {
		t.Fatal(err)
	}
	created.Workspace.Roles[0].Tool = "shell"
	created.Workspace.Roles[0].InitialPrompt = ""
	created.Workspace.Roles[0].TaskRules = ""
	updated, err := s.save(created.Workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Runtimes[0]; got.NativeSessionID != "" || got.ResumeSupported || got.State != "stopped" || !strings.Contains(got.Detail, "provider changed") {
		t.Fatalf("old provider binding survived tool change: %+v", got)
	}
}

func presetWorkspace(t *testing.T, preset any) Workspace {
	t.Helper()
	w := Workspace{ID: "w", Name: "test", Project: t.TempDir(), Revision: 1, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Roles: []Role{{ID: "main", Kind: "main", Name: "Main", Tool: "codex"}, {ID: "a", Kind: "worker", Name: "A", Tool: "codex"}, {ID: "b", Kind: "worker", Name: "B", Tool: "opencode"}}}
	data, err := json.Marshal(map[string]any{"id": w.ID, "name": w.Name, "project": w.Project, "revision": w.Revision, "createdAt": w.CreatedAt, "updatedAt": w.UpdatedAt, "roles": w.Roles, "workflow": map[string]any{"nodes": []any{}, "edges": []any{}, "maxDispatches": 100, "preset": preset}})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWorkflowPresetKindsAndBindingRules(t *testing.T) {
	tests := []struct {
		name          string
		preset        map[string]any
		wantSaveValid bool
		wantValid     bool
		wantError     string
	}{
		{"lead routed", map[string]any{"type": "lead_routed", "workers": []string{"a"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, true, true, ""},
		{"no worker roles", map[string]any{"type": "lead_routed", "workers": []string{}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, true, false, "workflow.preset.workers"},
		{"build review", map[string]any{"type": "build_review", "workers": []string{}, "executor": "a", "reviewer": "b", "approver": "", "maxAttempts": 3}, true, true, ""},
		{"pipeline ordered", map[string]any{"type": "pipeline", "workers": []string{"b", "a"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 4}, true, true, ""},
		{"approval main approver", map[string]any{"type": "approval", "workers": []string{}, "executor": "a", "reviewer": "", "approver": "main", "maxAttempts": 2}, true, true, ""},
		{"openspec", map[string]any{"type": "openspec", "workers": []string{}, "executor": "a", "reviewer": "b", "approver": "", "maxAttempts": 3}, true, true, ""},
		{"legacy lead worker binding ignored", map[string]any{"type": "lead_routed", "workers": []string{"foreign"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, true, true, ""},
		{"duplicate workers", map[string]any{"type": "pipeline", "workers": []string{"a", "a"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, false, false, "duplicate"},
		{"self review", map[string]any{"type": "build_review", "workers": []string{}, "executor": "a", "reviewer": "a", "approver": "", "maxAttempts": 3}, true, false, "differ"},
		{"unknown role", map[string]any{"type": "pipeline", "workers": []string{"foreign"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, false, false, "unknown role"},
		{"unknown type", map[string]any{"type": "arbitrary", "workers": []string{}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3}, false, false, "unknown type"},
		{"attempts range", map[string]any{"type": "lead_routed", "workers": []string{"a"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 11}, false, false, "maxAttempts"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := presetWorkspace(t, tc.preset)
			if tc.name == "no worker roles" {
				w.Roles = w.Roles[:1]
			}
			draftErrs := validateWorkspace(w)
			if tc.wantSaveValid && len(draftErrs) != 0 {
				t.Fatalf("preset draft should save: %v", draftErrs)
			}
			if !tc.wantSaveValid && !strings.Contains(strings.Join(draftErrs, "; "), tc.wantError) {
				t.Fatalf("invalid preset should fail save validation %q: %v", tc.wantError, draftErrs)
			}
			errs := validateGraph(w)
			if tc.wantValid && len(errs) != 0 {
				t.Fatalf("valid preset rejected: %v", errs)
			}
			if !tc.wantValid && !strings.Contains(strings.Join(errs, "; "), tc.wantError) {
				t.Fatalf("missing expected validation %q: %v", tc.wantError, errs)
			}
		})
	}
}

func TestLeadRoutedUsesLiveRolesAndRetainsPresetWhenWorkersChange(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.create("preset", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	created.Workspace.Roles = append(created.Workspace.Roles, Role{ID: "worker", Kind: "worker", Name: "Worker", Tool: "opencode"})
	created.Workspace.Workflow.Preset = &WorkflowPreset{Type: "lead_routed", Workers: []string{"worker"}, MaxAttempts: 3}
	configured, err := s.save(created.Workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	if configured.Workspace.Workflow.Preset == nil || len(configured.Workspace.Workflow.Preset.Workers) != 0 || !coordinationStatusFor(configured.Workspace, nil).Supported {
		t.Fatalf("lead_routed should persist without worker bindings and discover roles live: %+v", configured.Workspace.Workflow.Preset)
	}
	configured.Workspace.Roles = configured.Workspace.Roles[:1]
	deleted, err := s.save(configured.Workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Workspace.Workflow.Preset == nil || deleted.Workspace.Workflow.Preset.Type != "lead_routed" || len(deleted.Workspace.Workflow.Preset.Workers) != 0 {
		t.Fatalf("removed worker binding should clear while retaining preset: %+v", deleted.Workspace.Workflow.Preset)
	}
	if coordinationStatusFor(deleted.Workspace, nil).Supported {
		t.Fatal("lead_routed should be unavailable when no worker roles remain")
	}
}

func TestRuntimeUpdateRejectsLateOldTerminalAndBindCancels(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	s, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.create("one", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := created.Runtimes[0]
	rt.State, rt.Terminal = "running", &OpenResult{TerminalID: "old", PID: 123, CWD: created.Workspace.Project, Tool: "opencode"}
	if err := s.setRuntime(rt); err != nil {
		t.Fatal(err)
	}
	rt.Terminal = &OpenResult{TerminalID: "new", PID: 124, CWD: created.Workspace.Project, Tool: "opencode"}
	if err := s.setRuntime(rt); err != nil {
		t.Fatal(err)
	}
	if updated, err := s.setRuntimeForTerminal(RoleRuntime{WorkspaceID: rt.WorkspaceID, RoleID: rt.RoleID, State: "exited", Terminal: nil}, "old"); err != nil || updated {
		t.Fatalf("late old runtime update applied: updated=%v err=%v", updated, err)
	}

	terminal := &terminal{waited: make(chan struct{}), done: make(chan struct{})}
	started := make(chan struct{})
	terminal.startBinding(context.Background(), func(ctx context.Context) { close(started); <-ctx.Done() })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("bind task did not start")
	}
	terminal.finishBinding()
	select {
	case <-terminal.bindDone:
	default:
		t.Fatal("bind task was not awaited after cancellation")
	}
}

func TestVisibleSessionRequiresMarkerFromPTYOutput(t *testing.T) {
	term := &terminal{done: make(chan struct{}), outputChanged: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- term.waitForOutput(ctx, "AgentFlow session marker only") }()
	select {
	case err := <-result:
		t.Fatalf("marker confirmed before PTY output: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	term.recordOutput("AgentFlow session ")
	term.recordOutput("marker only; no task is assigned.")
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("visible marker was not detected")
	}
}
