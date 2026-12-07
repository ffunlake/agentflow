package cli

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/presets"
	"agentflow/internal/runtime"
	"gopkg.in/yaml.v3"
)

func projectRoot(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("project must be an existing directory")
	}
	return real, nil
}

func runInit(args []string, stdout, stderr io.Writer) int {
	interactive := false
	if stat, err := os.Stdin.Stat(); err == nil {
		interactive = stat.Mode()&os.ModeCharDevice != 0
	}
	return initProject(args, os.Stdin, interactive, stdout, stderr)
}

func initProject(args []string, input io.Reader, interactive bool, stdout, stderr io.Writer) int {
	team := config.DefaultProjectTeam()
	f := flag.NewFlagSet("init", flag.ContinueOnError)
	f.SetOutput(stderr)
	project := f.String("project", ".", "existing project directory")
	yes := f.Bool("yes", false, "save the displayed default/flag configuration without prompting")
	f.StringVar(&team.Main, "main", team.Main, "coordinator tool: opencode, codex or claude")
	f.StringVar(&team.Terminal, "terminal", "", "terminal backend: cmux (default) or orca; Orca requires OpenCode workers")
	f.StringVar(&team.Worker, "worker", team.Worker, "implementation tool: opencode, codex or claude")
	f.StringVar(&team.Reviewer, "reviewer", team.Reviewer, "independent review tool: opencode, codex or claude")
	f.IntVar(&team.MaxAttempts, "max-attempts", team.MaxAttempts, "maximum implementation attempts, 1–10")
	f.StringVar(&team.WorkerPermissions, "worker-permissions", team.WorkerPermissions, "default or full; main uses full for coordinator IPC")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 {
		return projectError(stderr, 2, fmt.Errorf("init accepts flags only"))
	}
	if team.Terminal == "orca" {
		explicit := map[string]bool{}
		f.Visit(func(flag *flag.Flag) { explicit[flag.Name] = true })
		if !explicit["worker"] {
			team.Worker = "opencode"
		}
		if !explicit["reviewer"] {
			team.Reviewer = "opencode"
		}
	}
	root, err := projectRoot(*project)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	if !*yes {
		if !interactive {
			return projectError(stderr, 2, fmt.Errorf("init needs a terminal; use --yes with explicit tool flags for scripts"))
		}
		scanner := bufio.NewScanner(input)
		for _, prompt := range []struct {
			label string
			value *string
		}{{"主 Agent", &team.Main}, {"实现 Agent", &team.Worker}, {"独立审查 Agent", &team.Reviewer}} {
			fmt.Fprintf(stdout, "%s [opencode/codex/claude] (%s): ", prompt.label, *prompt.value)
			if !scanner.Scan() {
				return projectError(stderr, 2, fmt.Errorf("initialization canceled before saving"))
			}
			if value := strings.TrimSpace(scanner.Text()); value != "" {
				*prompt.value = value
			}
		}
		if err := team.Validate(); err != nil {
			return projectError(stderr, 2, err)
		}
		printSmallTeam(stdout, root, team)
		fmt.Fprint(stdout, "保存配置？[Y/n]: ")
		if !scanner.Scan() {
			return projectError(stderr, 2, fmt.Errorf("initialization canceled before saving"))
		}
		answer := strings.ToLower(strings.TrimSpace(scanner.Text()))
		if answer != "" && answer != "y" && answer != "yes" {
			fmt.Fprintln(stdout, "未保存配置。")
			return 0
		}
	} else {
		if err := team.Validate(); err != nil {
			return projectError(stderr, 2, err)
		}
		printSmallTeam(stdout, root, team)
	}
	files := map[string][]byte{}
	teamBody, err := yaml.Marshal(team)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	files[filepath.Join(root, ".agentflow", "team.yaml")] = teamBody
	for _, rel := range []string{"schema.yaml", "templates/task.md"} {
		body, err := presets.SmallTeam.ReadFile("small-team/" + rel)
		if err != nil {
			return projectError(stderr, 1, err)
		}
		files[filepath.Join(root, "openspec", "schemas", "small-team", filepath.FromSlash(rel))] = body
	}
	for path := range files {
		if err := newProjectFile(root, path); err != nil {
			return projectError(stderr, 1, err)
		}
	}
	paths := make([]string, 0, len(files))
	teamFile := filepath.Join(root, ".agentflow", "team.yaml")
	for path := range files {
		if path != teamFile {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	paths = append(paths, teamFile)
	for _, path := range paths {
		body := files[path]
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return projectError(stderr, 1, err)
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return projectError(stderr, 1, err)
		}
		_, writeErr := file.Write(body)
		err = errors.Join(writeErr, file.Close())
		if err != nil {
			return projectError(stderr, 1, err)
		}
	}
	fmt.Fprintln(stdout, "已初始化。配置：.agentflow/team.yaml；流程：openspec/schemas/small-team/")
	fmt.Fprintln(stdout, `下一步：agentflow start --change my-first-task --task "具体任务和验收要求"`)
	return 0
}

func newProjectFile(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("initialization path escapes project")
	}
	current := root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink initialization path: %s", current)
		}
		if i == len(parts)-1 {
			return fmt.Errorf("configuration already exists: %s; edit it directly; init does not overwrite files", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("configuration parent is not a directory: %s", current)
		}
	}
	return nil
}

func printSmallTeam(out io.Writer, root string, team config.ProjectTeam) {
	fmt.Fprintf(out, "项目：%s\nmain=%s；builder=%s；reviewer=%s（独立会话）\n", root, team.Main, team.Worker, team.Reviewer)
	if team.Terminal != "" {
		fmt.Fprintf(out, "终端：%s\n", team.Terminal)
	}
	fmt.Fprintf(out, "流程：任务说明 task.md → 实现并自测 → 独立审查 → 交付\n审查不通过 → 退回实现；最多 %d 次实现尝试，耗尽后报告 main 等待用户决定。\nworker 权限：%s；main 权限：full（调用协调器）。\n", team.MaxAttempts, team.WorkerPermissions)
}

func projectError(stderr io.Writer, code int, err error) int {
	fmt.Fprintln(stderr, "agentflow: error:", err)
	return code
}

func resolveSmallTeam(root, change string) (*config.Config, *config.Resolved, error) {
	team, err := config.LoadProjectTeam(root)
	if err != nil {
		return nil, nil, err
	}
	c, err := config.ProjectConfig(root, change, team)
	if err != nil {
		return nil, nil, err
	}
	r, err := config.Resolve(c, config.ResolveOptions{})
	if err != nil {
		return nil, nil, err
	}
	if _, err := runtime.NativeWorkflowRecipients(r); err != nil {
		return nil, nil, err
	}
	return c, r, nil
}

func runProjectExplain(args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("workflow explain", flag.ContinueOnError)
	f.SetOutput(stderr)
	project := f.String("project", ".", "project directory")
	asJSON := f.Bool("json", false, "resolved execution config as JSON")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 {
		return projectError(stderr, 2, fmt.Errorf("explain accepts flags only"))
	}
	root, err := projectRoot(*project)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	_, r, err := resolveSmallTeam(root, "preview")
	if err != nil {
		return projectError(stderr, 1, err)
	}
	if *asJSON {
		return writeTeamJSON(stdout, stderr, r)
	}
	printResolvedSmallTeam(stdout, r)
	return 0
}

func printResolvedSmallTeam(out io.Writer, r *config.Resolved) {
	fmt.Fprintf(out, "项目：%s\n流程：%s v%d\n", r.Workflow.OpenSpec.Project, r.Workflow.OpenSpec.Definition.Name, r.Workflow.OpenSpec.Definition.Version)
	for _, s := range r.Workflow.RuntimeSteps() {
		label := s.ID
		if label == "task" {
			label = "任务说明 task.md"
		}
		if label == "apply" {
			label = "实现并自测"
		}
		if label == "verify" {
			label = "独立审查"
		}
		fmt.Fprintf(out, "  %s → %s (%s)，最多 %d 次尝试\n", label, s.Execute.Agent, r.Agents[s.Execute.Agent].Tool, s.MaxAttempts)
		if s.ID == "task" {
			for _, a := range r.Workflow.OpenSpec.Definition.Artifacts {
				if a.ID == s.ID {
					fmt.Fprintf(out, "    产物：%s\n", a.Generates)
				}
			}
		}
		for _, criterion := range s.Acceptance {
			fmt.Fprintf(out, "    通过条件：%s\n", criterion)
		}
	}
	fmt.Fprintln(out, "审查通过 → 交付；changes → apply；耗尽 → 停止自动修改并报告 main。")
}

func runStart(args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("start", flag.ContinueOnError)
	f.SetOutput(stderr)
	project := f.String("project", ".", "project initialized with agentflow init")
	change := f.String("change", "", "new kebab-case task name, required")
	task := f.String("task", "", "task and acceptance criteria; omit to enter it in the main pane")
	dry := f.Bool("dry-run", false, "resolve and preview without writing or starting agents")
	asJSON := f.Bool("json", false, "output JSON")
	run := f.String("run", "", "optional new run ID")
	cmux := f.String("cmux-binary", "", "optional cmux executable")
	orca := f.String("orca-binary", "", "optional Orca executable for terminal: orca")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || *change == "" {
		return projectError(stderr, 2, fmt.Errorf("start requires --change <name> and accepts flags only"))
	}
	root, err := projectRoot(*project)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	c, r, err := resolveSmallTeam(root, *change)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	if (r.Terminal == "orca" && *cmux != "") || (r.Terminal == "cmux" && *orca != "") {
		return projectError(stderr, 2, fmt.Errorf("terminal executable flags must match team terminal"))
	}
	changeDir := r.Workflow.OpenSpec.ChangeDir()
	if _, err := os.Lstat(changeDir); !os.IsNotExist(err) {
		if err != nil {
			return projectError(stderr, 1, err)
		}
		return projectError(stderr, 1, fmt.Errorf("change %s already exists; reopen its coordinator or choose a new --change", *change))
	}
	if *run == "" {
		sum := sha256.Sum256([]byte(root + "\x00" + *change))
		*run = "st-" + hex.EncodeToString(sum[:8])
	}
	if !entryRunID(*run) {
		return projectError(stderr, 2, fmt.Errorf("invalid --run ID"))
	}
	plan, err := runtime.Compile(r, runtime.Options{})
	if err != nil {
		return projectError(stderr, 1, err)
	}
	if *dry {
		if *asJSON {
			return writeTeamJSON(stdout, stderr, plan)
		}
		printResolvedSmallTeam(stdout, r)
		fmt.Fprintln(stdout, "仅预览，未写入文件或启动 Agent。")
		return 0
	}
	claimPath := filepath.Join(root, ".agentflow", "changes", *change+".json")
	if err := newProjectFile(root, claimPath); err != nil {
		return projectError(stderr, 1, fmt.Errorf("change already registered or unavailable; inspect %s and reopen its coordinator: %w", claimPath, err))
	}
	// Missing executables must not consume a change registration.
	for _, tool := range []string{r.Agents["main"].Tool, r.Agents["builder"].Tool, r.Agents["reviewer"].Tool} {
		if _, err := runtime.NativeExecutable(tool); err != nil {
			return projectError(stderr, 1, fmt.Errorf("required %s executable unavailable: %w", tool, err))
		}
	}
	if (r.Terminal == "cmux" && *cmux == "") || (r.Terminal == "orca" && *orca == "") {
		if _, err := runtime.NativeExecutable(r.Terminal); err != nil {
			return projectError(stderr, 1, err)
		}
	}
	dir, _, err := createUpRunDir("", *run)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return projectError(stderr, 1, fmt.Errorf("run directory must be private (0700)"))
	}
	generated := filepath.Join(dir, "team.generated.json")
	body, err := json.Marshal(c)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	file, err := os.OpenFile(generated, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return projectError(stderr, 1, fmt.Errorf("run already prepared or unavailable: %w", err))
	}
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return projectError(stderr, 1, err)
	}
	if err := os.MkdirAll(filepath.Dir(claimPath), 0700); err != nil {
		return projectError(stderr, 1, err)
	}
	claim, err := os.OpenFile(claimPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return projectError(stderr, 1, fmt.Errorf("change is already registered: %w", err))
	}
	encodeErr := json.NewEncoder(claim).Encode(struct {
		Run    string `json:"run"`
		RunDir string `json:"run_dir"`
		Reopen string `json:"reopen"`
	}{*run, dir, "agentflow coordinator --run " + shellQuote(*run) + " --run-dir " + shellQuote(dir) + " --" + r.Terminal + "-transport --json"})
	if err := errors.Join(encodeErr, claim.Close()); err != nil {
		return projectError(stderr, 1, err)
	}
	if !*asJSON {
		printResolvedSmallTeam(stdout, r)
	}
	return runRealUp(generated, "", realUpOptions{runID: *run, runDir: dir, task: *task, cmuxBinary: *cmux, orcaBinary: *orca, timeout: 85 * time.Second}, *asJSON, stdout, stderr)
}
