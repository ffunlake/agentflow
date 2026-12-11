package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

type Workspace struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Project   string   `json:"project"`
	Revision  int64    `json:"revision"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	Roles     []Role   `json:"roles"`
	Layout    *Layout  `json:"layout"`
	Workflow  Workflow `json:"workflow"`
}
type Role struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Tool          string `json:"tool"`
	Model         string `json:"model"`
	InitialPrompt string `json:"initialPrompt"`
	TaskRules     string `json:"taskRules"`
}
type Layout struct {
	Kind   string  `json:"kind"`
	RoleID string  `json:"roleId,omitempty"`
	ID     string  `json:"id,omitempty"`
	Axis   string  `json:"axis,omitempty"`
	Ratio  float64 `json:"ratio,omitempty"`
	First  *Layout `json:"first,omitempty"`
	Second *Layout `json:"second,omitempty"`
}
type Workflow struct {
	Nodes         []WorkflowNode  `json:"nodes"`
	Edges         []WorkflowEdge  `json:"edges"`
	MaxDispatches int             `json:"maxDispatches"`
	Preset        *WorkflowPreset `json:"preset,omitempty"`
}
type WorkflowPreset struct {
	Type        string   `json:"type"`
	Workers     []string `json:"workers"`
	Executor    string   `json:"executor"`
	Reviewer    string   `json:"reviewer"`
	Approver    string   `json:"approver"`
	MaxAttempts int      `json:"maxAttempts"`
}
type WorkflowNode struct {
	RoleID      string   `json:"roleId"`
	X           float64  `json:"x"`
	Y           float64  `json:"y"`
	Outcomes    []string `json:"outcomes"`
	Instruction string   `json:"instruction"`
}
type WorkflowEdge struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Outcome string `json:"outcome"`
	Target  string `json:"target"`
}
type RoleRuntime struct {
	WorkspaceID     string      `json:"workspaceId"`
	RoleID          string      `json:"roleId"`
	State           string      `json:"state"`
	Terminal        *OpenResult `json:"terminal"`
	NativeSessionID string      `json:"nativeSessionId"`
	ResumeSupported bool        `json:"resumeSupported"`
	Detail          string      `json:"detail"`
}
type OpenResult struct {
	TerminalID string `json:"terminalId"`
	PID        int    `json:"pid"`
	CWD        string `json:"cwd"`
	Tool       string `json:"tool"`
}
type WorkspaceView struct {
	Workspace Workspace     `json:"workspace"`
	Runtimes  []RoleRuntime `json:"runtimes"`
}
type WorkspaceSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Project   string `json:"project"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}
type WorkspacePage struct {
	Workspaces []WorkspaceSummary `json:"workspaces"`
	NextCursor string             `json:"nextCursor"`
}
type workspaceFile struct {
	Version           int                      `json:"version"`
	Workspaces        []Workspace              `json:"workspaces"`
	Bindings          []RoleRuntime            `json:"bindings"`
	CoordinationTasks []coordinationTaskRecord `json:"coordinationTasks,omitempty"`
}

type workspaceStore struct{ dir, path, lockPath string }

const defaultMainInitialPrompt = `你是 AgentFlow 工作会话的主协调 Agent，不是实现角色。
每次收到任务先调用 agentflow_context，读取当前工作会话中的最新角色、职责、工作流和能力，再决定是否以及派发给谁。
仅在工具明确报告任务已提交后才能说已派发；结果到达后检查报告并向用户汇总。若 context 显示不支持或 worker 忙，说明具体原因，不要声称任务已派发。
你不得为了方便而直接实现工作角色的任务、修改项目代码或把任务留在自己终端里完成。`

const defaultMainTaskRules = `主 Agent 只负责澄清、协调、接收汇报和汇总，不实现、不测试，也不代替工作角色修改文件。
每次任务先调用 agentflow_context 查询实时角色和能力；只从当前返回的 OpenCode worker 中选择合适角色，调用 agentflow_dispatch 后等待运行时回报。
只有工具明确确认提交时才能声称已派发。worker 完成后通过 agentflow_context 读取已保存结果；不要因通知、提交或输入状态 unknown 而重派。
不要因为初始化、提示词、历史上下文或用户询问“怎么做”就启动或执行开发任务。`

const legacyMainInitialPrompt = `你是 AgentFlow 工作会话的主协调 Agent，不是实现角色。
你的职责是理解用户目标和验收要求，检查当前已选择的工作流，按其定义协调工作角色，跟踪结果并向用户汇总。
你不得为了方便而直接实现工作角色的任务、修改项目代码或把任务留在自己终端里完成。
当前版本只支持配置与校验工作流，尚未开放自动派发。用户提出实现任务时，说明自动派发尚不可用，不要自行开始实现，也不要声称任务已分派。
如果工作流缺失或校验失败，指出具体配置问题并引导用户修正。`

const legacyMainTaskRules = `每次收到开发任务，先识别目标、验收条件和当前工作流。
主 Agent 只负责澄清、协调、接收汇报和汇总，不实现、不测试，也不代替工作角色修改文件。
只有 AgentFlow 工作流运行器明确派发时才可声称已派发。当前版本没有自动派发能力，必须如实告知用户并停止执行实现。
不要因为初始化、提示词、历史上下文或用户询问“怎么做”就启动或执行开发任务。`

func defaultMainInstructions(r Role) Role {
	if r.Kind != "main" || r.Tool == "shell" {
		return r
	}
	if r.InitialPrompt == legacyMainInitialPrompt {
		r.InitialPrompt = defaultMainInitialPrompt
	}
	if r.TaskRules == legacyMainTaskRules {
		r.TaskRules = defaultMainTaskRules
	}
	if strings.TrimSpace(r.InitialPrompt) == "" {
		r.InitialPrompt = defaultMainInitialPrompt
	}
	if strings.TrimSpace(r.TaskRules) == "" {
		r.TaskRules = defaultMainTaskRules
	}
	return r
}

func defaultMainWorkspace(w *Workspace) bool {
	changed := false
	for i, role := range w.Roles {
		updated := defaultMainInstructions(role)
		if updated != role {
			w.Roles[i] = updated
			changed = true
		}
	}
	return changed
}

type runtimeLock struct{ file *os.File }

func acquireRuntimeLock(dir string) (*runtimeLock, error) {
	path := filepath.Join(dir, ".runtime.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.New("desktop host already owns this data directory")
		}
		return nil, err
	}
	return &runtimeLock{file: f}, nil
}

func (l *runtimeLock) close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return errors.Join(err, l.file.Close())
}

func newWorkspaceStore() (*workspaceStore, error) {
	dir := os.Getenv("AGENTFLOW_DESKTOP_DATA_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "AgentFlow")
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("workspace data directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	return &workspaceStore{dir: dir, path: filepath.Join(dir, "workspaces.json"), lockPath: filepath.Join(dir, "workspaces.lock")}, nil
}
func (s *workspaceStore) withLock(write bool, fn func(*workspaceFile) error) error {
	f, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	mode := syscall.LOCK_SH
	if write {
		mode = syscall.LOCK_EX
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	d := workspaceFile{Version: 1, Workspaces: []Workspace{}, Bindings: []RoleRuntime{}}
	if b, e := os.ReadFile(s.path); e == nil {
		info, se := os.Stat(s.path)
		if se != nil || info.Mode().Perm()&0077 != 0 {
			return errors.New("workspace store is not private")
		}
		if json.Unmarshal(b, &d) != nil || d.Version != 1 {
			return errors.New("workspace store is invalid")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if err = fn(&d); err != nil {
		return err
	}
	if !write {
		return nil
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".workspaces-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	ce := tmp.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, s.path); err != nil {
		return err
	}
	dir, err := os.Open(s.dir)
	if err == nil {
		err = dir.Sync()
		_ = dir.Close()
	}
	return err
}

func roleByID(w Workspace, id string) (int, bool) {
	for i, r := range w.Roles {
		if r.ID == id {
			return i, true
		}
	}
	return 0, false
}
func runtimeByID(f *workspaceFile, wid, rid string) (int, bool) {
	for i, r := range f.Bindings {
		if r.WorkspaceID == wid && r.RoleID == rid {
			return i, true
		}
	}
	return 0, false
}
func viewOf(f *workspaceFile, w Workspace) WorkspaceView {
	v := WorkspaceView{Workspace: w, Runtimes: []RoleRuntime{}}
	for _, r := range w.Roles {
		if idx, ok := runtimeByID(f, w.ID, r.ID); ok {
			v.Runtimes = append(v.Runtimes, f.Bindings[idx])
		} else {
			v.Runtimes = append(v.Runtimes, RoleRuntime{WorkspaceID: w.ID, RoleID: r.ID, State: "stopped", Terminal: nil, NativeSessionID: "", ResumeSupported: false, Detail: ""})
		}
	}
	return v
}
func (s *workspaceStore) list(cursor string, limit int) (WorkspacePage, error) {
	out := WorkspacePage{Workspaces: []WorkspaceSummary{}, NextCursor: ""}
	err := s.withLock(false, func(f *workspaceFile) error {
		items := append([]Workspace(nil), f.Workspaces...)
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		start := 0
		if cursor != "" {
			start = sort.Search(len(items), func(i int) bool { return items[i].ID > cursor })
		}
		end := min(start+limit, len(items))
		for _, w := range items[start:end] {
			out.Workspaces = append(out.Workspaces, WorkspaceSummary{w.ID, w.Name, w.Project, w.Revision, w.CreatedAt, w.UpdatedAt})
		}
		if end < len(items) && end > start {
			out.NextCursor = items[end-1].ID
		}
		return nil
	})
	return out, err
}

func summaryLimit(cursor string, limit int) bool {
	return (cursor == "" || identity(cursor)) && limit >= 1 && limit <= 50
}
func (s *workspaceStore) get(id string) (WorkspaceView, error) {
	var out WorkspaceView
	err := s.withLock(false, func(f *workspaceFile) error {
		for _, w := range f.Workspaces {
			if w.ID == id {
				defaultMainWorkspace(&w)
				out = viewOf(f, w)
				return nil
			}
		}
		return errors.New("WORKSPACE_NOT_FOUND")
	})
	return out, err
}
func (s *workspaceStore) create(name, project string, requestedMainTool ...string) (WorkspaceView, error) {
	mainTool := "opencode"
	if len(requestedMainTool) > 0 && requestedMainTool[0] != "" {
		mainTool = requestedMainTool[0]
	}
	if mainTool != "opencode" && mainTool != "codex" {
		return WorkspaceView{}, errors.New("mainTool must be opencode or codex")
	}
	canonical, err := filepath.EvalSymlinks(project)
	if err != nil {
		return WorkspaceView{}, errors.New("project must exist")
	}
	st, err := os.Stat(canonical)
	if err != nil || !st.IsDir() {
		return WorkspaceView{}, errors.New("project must be a directory")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	main := defaultMainInstructions(Role{ID: uuid.NewString(), Kind: "main", Name: "主 Agent", Tool: mainTool, Model: "", InitialPrompt: "", TaskRules: ""})
	w := Workspace{ID: uuid.NewString(), Name: name, Project: canonical, Revision: 1, CreatedAt: now, UpdatedAt: now, Roles: []Role{main}, Layout: &Layout{Kind: "leaf", RoleID: main.ID}, Workflow: Workflow{Nodes: []WorkflowNode{}, Edges: []WorkflowEdge{}, MaxDispatches: 100, Preset: &WorkflowPreset{Type: "lead_routed", Workers: []string{}, Executor: "", Reviewer: "", Approver: "", MaxAttempts: 3}}}
	out := WorkspaceView{Workspace: w, Runtimes: []RoleRuntime{{WorkspaceID: w.ID, RoleID: main.ID, State: "stopped", Terminal: nil, NativeSessionID: "", ResumeSupported: false, Detail: ""}}}
	err = s.withLock(true, func(f *workspaceFile) error {
		if err := checkWorkspaceSize(out); err != nil {
			return err
		}
		f.Workspaces = append(f.Workspaces, w)
		return nil
	})
	return out, err
}

const maxWorkspaceViewBytes = 768 << 10

func checkWorkspaceSize(v WorkspaceView) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxWorkspaceViewBytes {
		return errors.New("WORKSPACE_TOO_LARGE")
	}
	return nil
}

func validatePresetStructure(w Workspace) []string {
	preset := w.Workflow.Preset
	if preset == nil {
		return nil
	}
	var errs []string
	add := func(path, message string) { errs = append(errs, path+": "+message) }
	validType := map[string]bool{"lead_routed": true, "build_review": true, "pipeline": true, "approval": true, "openspec": true}
	if !validType[preset.Type] {
		add("workflow.preset.type", "unknown type")
	}
	if preset.MaxAttempts < 1 || preset.MaxAttempts > 10 {
		add("workflow.preset.maxAttempts", "must be 1..10")
	}
	roles := map[string]Role{}
	for _, role := range w.Roles {
		roles[role.ID] = role
	}
	seenWorkers := map[string]bool{}
	for _, id := range preset.Workers {
		if preset.Type == "lead_routed" {
			break // Legacy worker bindings are ignored; live roles define candidates.
		}
		if seenWorkers[id] {
			add("workflow.preset.workers", "duplicate worker")
		}
		seenWorkers[id] = true
		role, ok := roles[id]
		if !ok {
			add("workflow.preset.workers", "unknown role")
			continue
		}
		if role.Kind != "worker" {
			add("workflow.preset.workers", "must reference worker roles")
		}
	}
	for _, binding := range []struct {
		field, id   string
		mainAllowed bool
	}{{"executor", preset.Executor, false}, {"reviewer", preset.Reviewer, false}, {"approver", preset.Approver, preset.Type == "approval"}} {
		if binding.id == "" {
			continue
		}
		role, ok := roles[binding.id]
		if !ok {
			add("workflow.preset."+binding.field, "unknown role")
			continue
		}
		if role.Kind != "worker" && !(binding.mainAllowed && role.Kind == "main") {
			add("workflow.preset."+binding.field, "must reference a worker role")
		}
	}
	return errs
}

func validatePresetComplete(w Workspace) []string {
	preset := w.Workflow.Preset
	if preset == nil {
		return nil
	}
	var errs []string
	add := func(path, message string) { errs = append(errs, path+": "+message) }
	switch preset.Type {
	case "lead_routed":
		workers := 0
		for _, role := range w.Roles {
			if role.Kind == "worker" {
				workers++
			}
		}
		if workers == 0 {
			add("workflow.preset.workers", "add at least one worker role")
		}
	case "pipeline":
		if len(preset.Workers) == 0 {
			add("workflow.preset.workers", "select at least one worker")
		}
	case "build_review", "openspec":
		if preset.Executor == "" {
			add("workflow.preset.executor", "select an executor")
		}
		if preset.Reviewer == "" {
			add("workflow.preset.reviewer", "select a reviewer")
		}
		if preset.Executor != "" && preset.Executor == preset.Reviewer {
			add("workflow.preset.reviewer", "must differ from executor")
		}
	case "approval":
		if preset.Executor == "" {
			add("workflow.preset.executor", "select an executor")
		}
		if preset.Approver == "" {
			add("workflow.preset.approver", "select an approver")
		}
		if preset.Executor != "" && preset.Executor == preset.Approver {
			add("workflow.preset.approver", "must differ from executor")
		}
	}
	return errs
}

func validateWorkspace(w Workspace) []string {
	var errs []string
	add := func(path, msg string) { errs = append(errs, path+": "+msg) }
	if !identity(w.ID) || !identity(w.Name) || len([]rune(w.Name)) > 120 || !filepath.IsAbs(w.Project) || w.Revision < 1 {
		add("workspace", "invalid identity/name/project/revision")
	}
	if _, err := time.Parse(time.RFC3339, w.CreatedAt); err != nil {
		add("workspace.createdAt", "must be RFC3339")
	}
	if _, err := time.Parse(time.RFC3339, w.UpdatedAt); err != nil {
		add("workspace.updatedAt", "must be RFC3339")
	}
	if len(w.Roles) < 1 || len(w.Roles) > 64 {
		add("roles", "must contain 1..64 roles")
	}
	known := map[string]Role{}
	mains := 0
	for i, r := range w.Roles {
		p := fmt.Sprintf("roles[%d]", i)
		if !identity(r.ID) {
			add(p+".id", "required")
		}
		if _, ok := known[r.ID]; ok {
			add(p+".id", "duplicate")
		}
		known[r.ID] = r
		if r.Kind == "main" {
			mains++
		}
		if r.Kind != "main" && r.Kind != "worker" {
			add(p+".kind", "invalid")
		}
		if len([]rune(r.Name)) < 1 || len([]rune(r.Name)) > 120 {
			add(p+".name", "must contain 1..120 characters")
		}
		if r.Tool != "shell" && r.Tool != "codex" && r.Tool != "opencode" {
			add(p+".tool", "invalid")
		}
		if len(r.InitialPrompt) > 32*1024 || len(r.TaskRules) > 32*1024 {
			add(p, "prompt and task rules are limited to 32 KiB")
		}
		if r.Tool == "shell" && (r.Model != "" || r.InitialPrompt != "" || r.TaskRules != "") {
			add(p, "shell does not accept model or prompts")
		}
	}
	if mains != 1 {
		add("roles", "must contain exactly one main role")
	}
	errs = append(errs, validatePresetStructure(w)...)
	seenNodes, seenEdges, seenOutcomes, seenEdgeOutcomes := map[string]int{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, n := range w.Workflow.Nodes {
		p := fmt.Sprintf("workflow.nodes[%d]", i)
		if _, ok := known[n.RoleID]; !ok {
			add(p+".roleId", "unknown role")
		}
		if _, ok := seenNodes[n.RoleID]; ok {
			add(p+".roleId", "duplicate node")
		}
		seenNodes[n.RoleID] = i
		if math.IsNaN(n.X) || math.IsInf(n.X, 0) || math.IsNaN(n.Y) || math.IsInf(n.Y, 0) {
			add(p, "coordinates must be finite")
		}
		for _, o := range n.Outcomes {
			key := n.RoleID + "\x00" + o
			if !identity(o) || seenOutcomes[key] {
				add(p+".outcomes", "names must be non-empty and unique")
			}
			seenOutcomes[key] = true
		}
	}
	for i, e := range w.Workflow.Edges {
		p := fmt.Sprintf("workflow.edges[%d]", i)
		if !identity(e.ID) || seenEdges[e.ID] {
			add(p+".id", "required and unique")
		}
		seenEdges[e.ID] = true
		if _, ok := seenNodes[e.Source]; !ok {
			add(p+".source", "unknown node")
		}
		if e.Target != "$end" {
			if _, ok := seenNodes[e.Target]; !ok {
				add(p+".target", "unknown node or $end")
			}
		}
		if !seenOutcomes[e.Source+"\x00"+e.Outcome] {
			add(p+".outcome", "not declared by source")
		}
		key := e.Source + "\x00" + e.Outcome
		if seenEdgeOutcomes[key] {
			add(p+".outcome", "multiple targets for outcome")
		}
		seenEdgeOutcomes[key] = true
	}
	if w.Workflow.MaxDispatches < 1 || w.Workflow.MaxDispatches > 1000 {
		add("workflow.maxDispatches", "must be 1..1000")
	}
	if w.Layout != nil {
		seen := map[string]bool{}
		var visit func(*Layout, string)
		visit = func(n *Layout, p string) {
			if n == nil {
				add(p, "required")
				return
			}
			switch n.Kind {
			case "leaf":
				if _, ok := known[n.RoleID]; !ok {
					add(p+".roleId", "unknown role")
				}
				if seen[n.RoleID] {
					add(p+".roleId", "duplicate")
				}
				seen[n.RoleID] = true
				if n.ID != "" || n.Axis != "" || n.First != nil || n.Second != nil {
					add(p, "leaf has split fields")
				}
			case "split":
				if !identity(n.ID) || (n.Axis != "horizontal" && n.Axis != "vertical") || math.IsNaN(n.Ratio) || math.IsInf(n.Ratio, 0) || n.Ratio < .1 || n.Ratio > .9 {
					add(p, "invalid split")
				}
				visit(n.First, p+".first")
				visit(n.Second, p+".second")
			default:
				add(p+".kind", "invalid")
			}
		}
		visit(w.Layout, "layout")
	}
	return errs
}

func validateGraph(w Workspace) []string {
	errs := validateWorkspace(w)
	if w.Workflow.Preset != nil {
		return append(errs, validatePresetComplete(w)...)
	}
	nodes := map[string]int{}
	roles := map[string]Role{}
	for _, r := range w.Roles {
		roles[r.ID] = r
	}
	main := ""
	for _, r := range w.Roles {
		if r.Kind == "main" {
			main = r.ID
		}
	}
	for i, n := range w.Workflow.Nodes {
		p := fmt.Sprintf("workflow.nodes[%d]", i)
		if _, ok := roles[n.RoleID]; !ok {
			errs = append(errs, p+".roleId: unknown role")
		}
		if _, ok := nodes[n.RoleID]; ok {
			errs = append(errs, p+".roleId: duplicate node")
		}
		nodes[n.RoleID] = i
		if math.IsNaN(n.X) || math.IsNaN(n.Y) || math.IsInf(n.X, 0) || math.IsInf(n.Y, 0) {
			errs = append(errs, p+": coordinates must be finite")
		}
		out := map[string]bool{}
		for _, o := range n.Outcomes {
			if !identity(o) || out[o] {
				errs = append(errs, p+".outcomes: names must be non-empty and unique")
			}
			out[o] = true
		}
	}
	if _, ok := nodes[main]; !ok {
		errs = append(errs, "workflow: main node is missing")
	}
	adj := map[string][]string{}
	edgeSeen := map[string]bool{}
	outCount := map[string]int{}
	for i, e := range w.Workflow.Edges {
		p := fmt.Sprintf("workflow.edges[%d]", i)
		if edgeSeen[e.ID] || !identity(e.ID) {
			errs = append(errs, p+".id: required and unique")
		}
		edgeSeen[e.ID] = true
		si, sok := nodes[e.Source]
		_, tok := nodes[e.Target]
		if !sok {
			errs = append(errs, p+".source: unknown node")
		}
		if e.Target != "$end" && !tok {
			errs = append(errs, p+".target: unknown node or $end")
		}
		if sok {
			n := w.Workflow.Nodes[si]
			ok := false
			for _, o := range n.Outcomes {
				if o == e.Outcome {
					ok = true
				}
			}
			if !ok {
				errs = append(errs, p+".outcome: not declared by source")
			}
			k := e.Source + "\x00" + e.Outcome
			outCount[k]++
			if e.Target != "$end" {
				adj[e.Source] = append(adj[e.Source], e.Target)
			}
		}
	}
	for _, n := range w.Workflow.Nodes {
		for _, o := range n.Outcomes {
			if outCount[n.RoleID+"\x00"+o] != 1 {
				errs = append(errs, fmt.Sprintf("workflow.nodes[%d].outcomes: each outcome must have exactly one edge", nodes[n.RoleID]))
			}
		}
	}
	if _, ok := nodes[main]; ok {
		seen := map[string]bool{}
		q := []string{main}
		for len(q) > 0 {
			x := q[0]
			q = q[1:]
			if seen[x] {
				continue
			}
			seen[x] = true
			for _, y := range adj[x] {
				q = append(q, y)
			}
		}
		for id, i := range nodes {
			if !seen[id] {
				errs = append(errs, fmt.Sprintf("workflow.nodes[%d].roleId: unreachable from main", i))
			}
		}
		canEnd := map[string]bool{}
		for _, e := range w.Workflow.Edges {
			if e.Target == "$end" {
				canEnd[e.Source] = true
			}
		}
		for changed := true; changed; {
			changed = false
			for x, ys := range adj {
				if canEnd[x] {
					continue
				}
				for _, y := range ys {
					if canEnd[y] {
						canEnd[x] = true
						changed = true
						break
					}
				}
			}
		}
		for id, i := range nodes {
			if !canEnd[id] {
				errs = append(errs, fmt.Sprintf("workflow.nodes[%d].roleId: cannot reach $end", i))
			}
		}
	}
	return errs
}

func (s *workspaceStore) save(next Workspace, active map[string]bool) (WorkspaceView, error) {
	defaultMainWorkspace(&next)
	if next.Workflow.Preset != nil {
		if next.Workflow.Preset.Type == "lead_routed" {
			next.Workflow.Preset.Workers = []string{}
		}
		next.Workflow.Nodes = []WorkflowNode{}
		next.Workflow.Edges = []WorkflowEdge{}
		next.Workflow.MaxDispatches = 100
		if next.Workflow.Preset.Workers == nil {
			next.Workflow.Preset.Workers = []string{}
		}
	}
	if next.Workflow.Nodes == nil {
		next.Workflow.Nodes = []WorkflowNode{}
	}
	if next.Workflow.Edges == nil {
		next.Workflow.Edges = []WorkflowEdge{}
	}
	for i := range next.Workflow.Nodes {
		if next.Workflow.Nodes[i].Outcomes == nil {
			next.Workflow.Nodes[i].Outcomes = []string{}
		}
	}
	var out WorkspaceView
	err := s.withLock(true, func(f *workspaceFile) error {
		idx := -1
		for i, w := range f.Workspaces {
			if w.ID == next.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return errors.New("WORKSPACE_NOT_FOUND")
		}
		old := f.Workspaces[idx]
		if next.Revision != old.Revision {
			return errors.New("REVISION_CONFLICT")
		}
		if next.Project != old.Project || next.ID != old.ID || next.CreatedAt != old.CreatedAt {
			return errors.New("WORKSPACE_IDENTITY_IMMUTABLE")
		}
		var oldMain, newMain Role
		for _, r := range old.Roles {
			if r.Kind == "main" {
				oldMain = r
			}
		}
		for _, r := range next.Roles {
			if r.Kind == "main" {
				newMain = r
			}
		}
		if oldMain.ID == "" || newMain.ID != oldMain.ID {
			return errors.New("MAIN_ROLE_IMMUTABLE")
		}
		removedRoles := map[string]bool{}
		for _, role := range old.Roles {
			if _, ok := roleByID(next, role.ID); !ok {
				removedRoles[role.ID] = true
			}
		}
		if preset := next.Workflow.Preset; preset != nil {
			workers := make([]string, 0, len(preset.Workers))
			for _, id := range preset.Workers {
				if !removedRoles[id] {
					workers = append(workers, id)
				}
			}
			preset.Workers = workers
			if removedRoles[preset.Executor] {
				preset.Executor = ""
			}
			if removedRoles[preset.Reviewer] {
				preset.Reviewer = ""
			}
			if removedRoles[preset.Approver] {
				preset.Approver = ""
			}
		}
		for _, r := range old.Roles {
			if active[old.ID+"\x00"+r.ID] {
				i, ok := roleByID(next, r.ID)
				if !ok {
					return errors.New("ROLE_ACTIVE")
				}
				n := next.Roles[i]
				if r.Tool != n.Tool || r.Model != n.Model || r.InitialPrompt != n.InitialPrompt || r.TaskRules != n.TaskRules {
					return errors.New("ROLE_ACTIVE")
				}
			}
		}
		if errs := validateWorkspace(next); len(errs) > 0 {
			return fmt.Errorf("INVALID_PARAMS: %s", strings.Join(errs, "; "))
		}
		candidate := next
		candidate.Revision++
		candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		newRoles := map[string]Role{}
		for _, role := range candidate.Roles {
			newRoles[role.ID] = role
		}
		oldRoles := map[string]Role{}
		for _, role := range old.Roles {
			oldRoles[role.ID] = role
		}
		storeCandidate := *f
		storeCandidate.Bindings = make([]RoleRuntime, 0, len(f.Bindings))
		for _, binding := range f.Bindings {
			if binding.WorkspaceID != old.ID {
				storeCandidate.Bindings = append(storeCandidate.Bindings, binding)
				continue
			}
			newRole, exists := newRoles[binding.RoleID]
			if !exists {
				continue
			}
			if oldRole, exists := oldRoles[binding.RoleID]; exists && oldRole.Tool != newRole.Tool {
				binding = RoleRuntime{WorkspaceID: old.ID, RoleID: binding.RoleID, State: "stopped", Terminal: nil, NativeSessionID: "", ResumeSupported: false, Detail: "provider changed; prior native session detached; choose fresh to start"}
			}
			storeCandidate.Bindings = append(storeCandidate.Bindings, binding)
		}
		out = viewOf(&storeCandidate, candidate)
		if err := checkWorkspaceSize(out); err != nil {
			return err
		}
		f.Workspaces[idx] = candidate
		f.Bindings = storeCandidate.Bindings
		return nil
	})
	return out, err
}

func (s *workspaceStore) delete(id string) error {
	return s.withLock(true, func(f *workspaceFile) error {
		for i, w := range f.Workspaces {
			if w.ID == id {
				f.Workspaces = append(f.Workspaces[:i], f.Workspaces[i+1:]...)
				b := f.Bindings[:0]
				for _, r := range f.Bindings {
					if r.WorkspaceID != id {
						b = append(b, r)
					}
				}
				f.Bindings = b
				return nil
			}
		}
		return errors.New("WORKSPACE_NOT_FOUND")
	})
}

func (s *workspaceStore) setRuntime(rt RoleRuntime) error {
	if len([]rune(rt.Detail)) > 1024 || len(rt.NativeSessionID) > 200 {
		return errors.New("runtime field exceeds limit")
	}
	return s.withLock(true, func(f *workspaceFile) error {
		var workspace *Workspace
		for i := range f.Workspaces {
			if f.Workspaces[i].ID == rt.WorkspaceID {
				workspace = &f.Workspaces[i]
				break
			}
		}
		if workspace == nil {
			return errors.New("WORKSPACE_NOT_FOUND")
		}
		candidate := *f
		candidate.Bindings = append([]RoleRuntime(nil), f.Bindings...)
		if i, ok := runtimeByID(f, rt.WorkspaceID, rt.RoleID); ok {
			candidate.Bindings[i] = rt
		} else {
			candidate.Bindings = append(candidate.Bindings, rt)
		}
		if err := checkWorkspaceSize(viewOf(&candidate, *workspace)); err != nil {
			return err
		}
		f.Bindings = candidate.Bindings
		return nil
	})
}

func (s *workspaceStore) setRuntimeForTerminal(rt RoleRuntime, terminalID string) (bool, error) {
	if len([]rune(rt.Detail)) > 1024 || len(rt.NativeSessionID) > 200 {
		return false, errors.New("runtime field exceeds limit")
	}
	updated := false
	err := s.withLock(true, func(f *workspaceFile) error {
		workspaceIndex := -1
		for i := range f.Workspaces {
			if f.Workspaces[i].ID == rt.WorkspaceID {
				workspaceIndex = i
				break
			}
		}
		if workspaceIndex < 0 {
			return errors.New("WORKSPACE_NOT_FOUND")
		}
		index, ok := runtimeByID(f, rt.WorkspaceID, rt.RoleID)
		if !ok || f.Bindings[index].Terminal == nil || f.Bindings[index].Terminal.TerminalID != terminalID {
			return nil
		}
		candidate := *f
		candidate.Bindings = append([]RoleRuntime(nil), f.Bindings...)
		candidate.Bindings[index] = rt
		if err := checkWorkspaceSize(viewOf(&candidate, f.Workspaces[workspaceIndex])); err != nil {
			return err
		}
		f.Bindings = candidate.Bindings
		updated = true
		return nil
	})
	return updated, err
}

func (s *workspaceStore) finishRuntimeForTerminal(workspaceID, roleID, terminalID string) (RoleRuntime, bool, error) {
	var runtime RoleRuntime
	updated := false
	err := s.withLock(true, func(f *workspaceFile) error {
		workspaceIndex := -1
		for i := range f.Workspaces {
			if f.Workspaces[i].ID == workspaceID {
				workspaceIndex = i
				break
			}
		}
		if workspaceIndex < 0 {
			return errors.New("WORKSPACE_NOT_FOUND")
		}
		index, ok := runtimeByID(f, workspaceID, roleID)
		if !ok || f.Bindings[index].Terminal == nil || f.Bindings[index].Terminal.TerminalID != terminalID {
			return nil
		}
		runtime = f.Bindings[index]
		runtime.State, runtime.Terminal, runtime.Detail = "exited", nil, "CLI process exited"
		candidate := *f
		candidate.Bindings = append([]RoleRuntime(nil), f.Bindings...)
		candidate.Bindings[index] = runtime
		if err := checkWorkspaceSize(viewOf(&candidate, f.Workspaces[workspaceIndex])); err != nil {
			return err
		}
		f.Bindings = candidate.Bindings
		updated = true
		return nil
	})
	return runtime, updated, err
}
