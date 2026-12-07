package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/coordinator"
	"agentflow/internal/runtime"
	"agentflow/internal/testutil"
)

func TestOrcaCLIStartupAndStatus(t *testing.T) {
	binary := testutil.BuildOrca(t, "../runtime/testdata/orca")
	dir := testutil.PrivateDir(t)
	cwd := testutil.PrivateDir(t)
	testutil.OrcaEnvironment(t, dir, cwd)
	tool, prompt := "opencode", "role instructions"
	c := config.Config{Version: 1, Name: "orca-cli", Terminal: "orca", Lead: "main", ContextDir: filepath.Join(dir, "context"), Defaults: config.Defaults{Cwd: &cwd, Tool: &tool}, Agents: map[string]config.Agent{"main": {Role: "Coordinator", Prompt: &prompt}, "builder": {Role: "Developer", Prompt: &prompt}}, Layout: &config.Layout{Split: "columns", Children: []config.Layout{{Agent: "main"}, {Agent: "builder"}}}}
	file := filepath.Join(dir, "team.json")
	body, _ := json.Marshal(c)
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "run")
	var out, diagnostic bytes.Buffer
	args := []string{"up", "-f", file, "--run", "orca-demo", "--run-dir", runDir, "--orca-binary", binary, "--opencode-binary", binary, "--json"}
	if code := Run(args, &out, &diagnostic, "test"); code != 0 {
		t.Fatal(code, out.String(), diagnostic.String())
	}
	var result coordinator.UpResult
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Orca == nil || len(result.Orca.Surfaces) != 2 {
		t.Fatal(out.String())
	}
	out.Reset()
	diagnostic.Reset()
	if code := Run([]string{"status", "--run", "orca-demo", "--run-dir", runDir, "--json"}, &out, &diagnostic, "test"); code != 0 {
		t.Fatal(code, out.String(), diagnostic.String())
	}
	if !strings.Contains(out.String(), `"terminal": "orca"`) || !strings.Contains(out.String(), `"agent_id": "builder"`) {
		t.Fatal(out.String())
	}
	for _, flags := range [][]string{{"--window", "window:1"}, {"--cmux-binary", binary}} {
		out.Reset()
		diagnostic.Reset()
		if code := Run(append(append([]string{}, args...), flags...), &out, &diagnostic, "test"); code == 0 || !strings.Contains(diagnostic.String(), "UP_OPTIONS_INVALID") {
			t.Fatal(code, out.String(), diagnostic.String())
		}
	}
}

func TestOrcaSmallTeamInitAndExplain(t *testing.T) {
	dir := testutil.PrivateDir(t)
	var out, diagnostic bytes.Buffer
	if code := initProject([]string{"--project", dir, "--yes", "--terminal", "orca", "--main", "codex"}, strings.NewReader(""), false, &out, &diagnostic); code != 0 {
		t.Fatal(code, diagnostic.String())
	}
	_, r, err := resolveSmallTeam(dir, "orca-task")
	if err != nil || r.Terminal != "orca" || r.Agents["main"].Tool != "codex" {
		t.Fatal(r, err)
	}
	out.Reset()
	diagnostic.Reset()
	if code := Run([]string{"start", "--project", dir, "--change", "orca-task", "--dry-run", "--json"}, &out, &diagnostic, "test"); code != 0 || !strings.Contains(out.String(), `"terminal": "orca"`) {
		t.Fatal(code, out.String(), diagnostic.String())
	}
}

func TestOrcaSeatExecutableUsesBoundRoleAndNativeTool(t *testing.T) {
	dir := testutil.PrivateDir(t)
	cwd := testutil.PrivateDir(t)
	orca := testutil.BuildOrca(t, "../runtime/testdata/orca")
	testutil.OrcaEnvironment(t, dir, cwd)
	app, tool := filepath.Join(dir, "agentflow app ' 中文"), filepath.Join(dir, "native tool ' 中文")
	for _, build := range []struct{ path, pkg string }{{app, "../../cmd/agentflow"}, {tool, "../runtime/testdata/cmux"}} {
		if out, err := exec.Command("go", "build", "-o", build.path, build.pkg).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	source, err := config.Load("../../examples/orca.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source.Defaults.Cwd = &cwd
	source.ContextDir = filepath.Join(dir, "context")
	main := source.Agents["main"]
	codex := "codex"
	main.Tool = &codex
	source.Agents["main"] = main
	r, err := config.Resolve(source, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := runtime.Compile(r, runtime.Options{WrapperBinary: app, SnapshotPath: filepath.Join(dir, "config.resolved.json")})
	if err != nil {
		t.Fatal(err)
	}
	_, started, err := coordinator.Up(t.Context(), plan, coordinator.UpOptions{RunID: "orca-seat", RunDir: dir, Orca: &runtime.OrcaWorkspaceOptions{Binary: orca, ToolBinaries: map[string]string{"opencode": tool, "codex": tool}}})
	if err != nil {
		t.Fatal(started, err)
	}
	for _, id := range []string{"main", "builder"} {
		log := filepath.Join(dir, id+"-native.json")
		cmd := exec.Command(app, "_orca-seat", "--snapshot", plan.SnapshotPath, "--agent", id, "--binary", tool)
		cmd.Env = append(os.Environ(), "CMUX_FAKE_TOOL=1", "CMUX_FAKE_TOOL_LOG="+log, "CMUX_SURFACE_ID=unrelated-cmux-surface")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(id, err, string(output))
		}
		body, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var observed struct {
			Cwd  string   `json:"cwd"`
			Args []string `json:"args"`
		}
		if json.Unmarshal(body, &observed) != nil || observed.Cwd != cwd {
			t.Fatal(string(body))
		}
		if id == "main" && (!strings.Contains(string(body), "AGENTFLOW_BIN") || !strings.Contains(string(body), "Coordinator")) {
			t.Fatal("main prompt lost", string(body))
		}
		if id == "builder" {
			endpoint, err := os.ReadFile(filepath.Join(dir, "opencode-api-builder.json"))
			if err != nil {
				t.Fatal(err)
			}
			var descriptor struct {
				Surface string `json:"surface_id"`
			}
			if json.Unmarshal(endpoint, &descriptor) != nil {
				t.Fatal(string(endpoint))
			}
			for _, surface := range started.Orca.Surfaces {
				if surface.AgentID == id && descriptor.Surface != surface.Handle {
					t.Fatal("wrong terminal endpoint", descriptor, surface)
				}
			}
			for _, arg := range observed.Args {
				if arg == "--prompt" {
					t.Fatal("worker started a model turn instead of waiting for dispatch")
				}
			}
		}
	}
}

func TestOrcaCoordinatorFlagsAndWorkerRestrictionsFailBeforeCreation(t *testing.T) {
	for _, args := range [][]string{
		{"coordinator", "--run", "run", "--orca-transport", "--cmux-transport"},
		{"coordinator", "--run", "run", "--orca-transport", "--headless-codex"},
		{"coordinator", "--run", "run", "--orca-binary", "/orca"},
	} {
		var out, diagnostic bytes.Buffer
		if code := Run(args, &out, &diagnostic, "test"); code != 2 {
			t.Fatal(code, out.String(), diagnostic.String())
		}
	}
	dir := testutil.PrivateDir(t)
	c, err := config.Load("../../examples/native-codex.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c.Terminal = "orca"
	body, _ := json.Marshal(c)
	file := filepath.Join(dir, "team.json")
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	runDir := filepath.Join(dir, "not-created")
	if code := Run([]string{"up", "-f", file, "--run", "rejected", "--run-dir", runDir, "--json"}, &out, &diagnostic, "test"); code == 0 || !strings.Contains(out.String(), "Orca workflow recipients") {
		t.Fatal(code, out.String(), diagnostic.String())
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatal("unsupported worker consumed run directory", err)
	}
}
