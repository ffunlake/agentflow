package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/layout"
	"agentflow/internal/store"
)

type OrcaWorkspaceOptions struct {
	Binary       string            `json:"binary"`
	ToolBinaries map[string]string `json:"tool_binaries"`
}

type OrcaLaunchStep struct {
	AgentID   string `json:"agent_id"`
	Source    string `json:"source_agent_id,omitempty"`
	Direction string `json:"direction,omitempty"`
	Command   string `json:"command"`
}

type OrcaSurfaceLaunch struct {
	AgentID       string `json:"agent_id"`
	Tool          string `json:"tool"`
	Handle        string `json:"handle"`
	LeafID        string `json:"leaf_id"`
	PtyID         string `json:"pty_id"`
	IncarnationID string `json:"incarnation_id"`
}

type OrcaWorkspaceResult struct {
	Attempted    bool                `json:"attempted"`
	RuntimeID    string              `json:"runtime_id"`
	WorktreeID   string              `json:"worktree_id"`
	WorktreePath string              `json:"worktree_path"`
	TabID        string              `json:"tab_id"`
	Surfaces     []OrcaSurfaceLaunch `json:"surfaces"`
}

type orcaClient struct {
	binary, cwd, runtimeID string
}

// Every CLI reply is an RPC envelope. Runtime changes invalidate all saved
// handles; never reacquire a pane by its title, order or the active selection.
func (c *orcaClient) call(ctx context.Context, args []string, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	args = append(append([]string(nil), args...), "--host", "local", "--json")
	body, _, truncated, err := captureNative(ctx, Command{Binary: c.binary, Args: args}, c.cwd, "")
	if err != nil || truncated {
		return errors.New("Orca CLI failed or output was truncated; inspect retained launch evidence before retrying")
	}
	var reply struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Meta   struct {
			RuntimeID string `json:"runtimeId"`
		} `json:"_meta"`
	}
	if uniqueJSON(body) != nil || json.Unmarshal(body, &reply) != nil || !reply.OK || !orcaIdentity(reply.Meta.RuntimeID) ||
		(c.runtimeID != "" && c.runtimeID != reply.Meta.RuntimeID) || len(reply.Result) == 0 || string(reply.Result) == "null" || json.Unmarshal(reply.Result, result) != nil {
		return errors.New("Orca returned an invalid reply or a different runtime; saved terminal handles cannot be reused")
	}
	c.runtimeID = reply.Meta.RuntimeID
	return nil
}

func orcaIdentity(value string) bool {
	return value != "" && len(value) <= 4096 && !strings.HasPrefix(value, "-") && cmuxCommandText(value) && !strings.ContainsAny(value, " \t\r\n")
}

func BuildOrcaWorkspacePlan(plan *StartupPlan, o OrcaWorkspaceOptions) ([]OrcaLaunchStep, error) {
	if plan == nil || plan.Config == nil || plan.Config.Terminal != "orca" || len(plan.Seats) == 0 || !filepath.IsAbs(plan.SnapshotPath) ||
		!filepath.IsAbs(plan.Seats[0].Wrapper.Binary) || !filepath.IsAbs(o.Binary) || !cmuxCommandText(o.Binary) {
		return nil, errors.New("Orca startup requires an orca plan and absolute executables and snapshot")
	}
	canonical, err := Compile(plan.Config, Options{WrapperBinary: plan.Seats[0].Wrapper.Binary, SnapshotPath: plan.SnapshotPath})
	if err != nil || !reflect.DeepEqual(canonical, plan) {
		return nil, errors.New("Orca startup plan differs from canonical layout")
	}
	if _, err := NewSnapshot(plan, "orca-validation"); err != nil {
		return nil, err
	}
	if plan.Config.Workflow != nil {
		if _, err := NativeWorkflowRecipients(plan.Config); err != nil {
			return nil, err
		}
	}
	steps := []OrcaLaunchStep{}
	first := func(n *layout.Node) string {
		for n.Agent == nil {
			n = &n.Children[0]
		}
		return n.Agent.ID
	}
	add := func(id, source, direction string) error {
		role := plan.Config.Agents[id]
		if !cmuxCommandText(role.Role) || !cmuxCommandText(role.Cwd) {
			return errors.New("invalid Orca role or cwd")
		}
		if _, err := TUICommand(role, o.ToolBinaries[role.Tool]); err != nil {
			return err
		}
		command, err := ShellCommand(Command{Binary: plan.Seats[0].Wrapper.Binary, Args: []string{"_orca-seat", "--snapshot", plan.SnapshotPath, "--agent", id, "--binary", o.ToolBinaries[role.Tool]}})
		if err != nil {
			return err
		}
		steps = append(steps, OrcaLaunchStep{AgentID: id, Source: source, Direction: direction, Command: command})
		return nil
	}
	if err := add(first(plan.Layout), "", ""); err != nil {
		return nil, err
	}
	var split func(*layout.Node) error
	split = func(n *layout.Node) error {
		if n.Agent != nil {
			return nil
		}
		if err := add(first(&n.Children[1]), first(&n.Children[0]), string(n.Direction)); err != nil {
			return err
		}
		if err := split(&n.Children[0]); err != nil {
			return err
		}
		return split(&n.Children[1])
	}
	if err := split(plan.Layout); err != nil {
		return nil, err
	}
	return steps, nil
}

func PreflightOrcaWorkspace(ctx context.Context, plan *StartupPlan, o OrcaWorkspaceOptions) error {
	if _, err := BuildOrcaWorkspacePlan(plan, o); err != nil {
		return err
	}
	paths := []string{o.Binary, plan.Seats[0].Wrapper.Binary}
	for _, seat := range plan.Seats {
		info, err := os.Stat(seat.Cwd)
		if err != nil || !info.IsDir() {
			return errors.New("Orca requires existing agent cwd directories")
		}
		paths = append(paths, o.ToolBinaries[seat.Tool])
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errors.New("Orca requires executable terminal, wrapper and tool binaries")
		}
	}
	_, err := orcaWorkspace(ctx, plan, o)
	return err
}

func orcaWorkspace(ctx context.Context, plan *StartupPlan, o OrcaWorkspaceOptions) (OrcaWorkspaceResult, error) {
	r := OrcaWorkspaceResult{Surfaces: []OrcaSurfaceLaunch{}}
	c := orcaClient{binary: o.Binary, cwd: plan.Seats[0].Cwd}
	for _, seat := range plan.Seats {
		var reply struct {
			Worktree struct {
				ID   string `json:"id"`
				Path string `json:"path"`
			} `json:"worktree"`
		}
		if err := c.call(ctx, []string{"worktree", "show", "--worktree", "path:" + seat.Cwd}, &reply); err != nil {
			return r, err
		}
		w := reply.Worktree
		if !orcaIdentity(w.ID) || !filepath.IsAbs(w.Path) || (r.WorktreeID != "" && (r.WorktreeID != w.ID || r.WorktreePath != w.Path)) {
			return r, errors.New("all Orca agents must belong to the same registered local workspace")
		}
		r.RuntimeID, r.WorktreeID, r.WorktreePath = c.runtimeID, w.ID, w.Path
	}
	return r, nil
}

type orcaTerminal struct {
	Handle        string `json:"handle"`
	WorktreeID    string `json:"worktreeId"`
	WorktreePath  string `json:"worktreePath"`
	TabID         string `json:"tabId"`
	LeafID        string `json:"leafId"`
	PtyID         string `json:"ptyId"`
	IncarnationID string `json:"incarnationId"`
	Host          string `json:"executionHostId"`
	Connected     bool   `json:"connected"`
	Writable      bool   `json:"writable"`
	Orphaned      bool   `json:"orphaned"`
	Verdict       string `json:"verdict"`
}

func (c *orcaClient) show(ctx context.Context, handle string) (orcaTerminal, error) {
	var reply struct {
		Terminal orcaTerminal `json:"terminal"`
	}
	if err := c.call(ctx, []string{"terminal", "show", "--terminal", handle}, &reply); err != nil {
		return orcaTerminal{}, err
	}
	t := reply.Terminal
	if t.Handle != handle || !orcaIdentity(t.TabID) || !orcaIdentity(t.LeafID) || !orcaIdentity(t.PtyID) || !orcaIdentity(t.IncarnationID) ||
		t.Host != "local" || !t.Connected || !t.Writable || t.Orphaned || t.Verdict == "dead" || t.Verdict == "unverifiable" {
		return t, errors.New("Orca terminal identity or local live process could not be verified")
	}
	return t, nil
}

func LaunchOrcaWorkspace(ctx context.Context, plan *StartupPlan, o OrcaWorkspaceOptions) (OrcaWorkspaceResult, error) {
	var r OrcaWorkspaceResult
	steps, err := BuildOrcaWorkspacePlan(plan, o)
	if err != nil {
		return r, err
	}
	snapshot, err := ReadSnapshot(plan.SnapshotPath)
	if err != nil {
		return r, err
	}
	expected, err := NewSnapshot(plan, snapshot.RunID)
	if err != nil || !reflect.DeepEqual(expected, snapshot) {
		return r, errors.New("Orca snapshot differs from launch plan")
	}
	r, err = orcaWorkspace(ctx, plan, o)
	if err != nil {
		return r, err
	}
	c := orcaClient{binary: o.Binary, cwd: plan.Seats[0].Cwd, runtimeID: r.RuntimeID}
	byAgent, seen := map[string]string{}, map[string]bool{}
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		args := []string{"terminal", "create", "--worktree", "id:" + r.WorktreeID, "--title", plan.Run.Name, "--command", step.Command, "--focus"}
		if step.Source != "" {
			args = []string{"terminal", "split", "--terminal", byAgent[step.Source], "--direction", step.Direction, "--command", step.Command}
		}
		var reply struct {
			Terminal struct {
				Handle string `json:"handle"`
			} `json:"terminal"`
			Split struct {
				Handle string `json:"handle"`
			} `json:"split"`
		}
		r.Attempted = true
		if err := c.call(ctx, args, &reply); err != nil {
			return r, err
		}
		handle := reply.Terminal.Handle
		if step.Source != "" {
			handle = reply.Split.Handle
		}
		if !orcaIdentity(handle) || seen[handle] {
			return r, errors.New("Orca returned a missing or duplicate terminal handle; startup must not be replayed")
		}
		t, err := c.show(ctx, handle)
		if err != nil {
			return r, err
		}
		if t.WorktreeID != r.WorktreeID || t.WorktreePath != r.WorktreePath || (r.TabID != "" && t.TabID != r.TabID) || seen["leaf:"+t.LeafID] || seen["pty:"+t.PtyID] {
			return r, errors.New("Orca created a terminal outside the owned workspace/tab or reused a pane")
		}
		r.TabID = t.TabID
		seen[handle], seen["leaf:"+t.LeafID], seen["pty:"+t.PtyID] = true, true, true
		byAgent[step.AgentID] = handle
		r.Surfaces = append(r.Surfaces, OrcaSurfaceLaunch{step.AgentID, plan.Config.Agents[step.AgentID].Tool, handle, t.LeafID, t.PtyID, t.IncarnationID})
		var title struct {
			PaneTitle struct {
				Handle string `json:"handle"`
				Title  string `json:"title"`
			} `json:"paneTitle"`
		}
		label := step.AgentID + " · " + plan.Config.Agents[step.AgentID].Role
		if err := c.call(ctx, []string{"terminal", "set-pane-title", "--terminal", handle, "--title", label}, &title); err != nil {
			return r, err
		}
		if title.PaneTitle.Handle != handle || title.PaneTitle.Title != label {
			return r, errors.New("Orca did not confirm the role pane title")
		}
	}
	return r, nil
}

// ReadOrcaLaunch is shared by the terminal wrapper and coordinator. The wrapper
// waits for this private receipt before starting its native tool.
func ReadOrcaLaunch(dir string) (OrcaWorkspaceResult, error) {
	var r struct {
		Status string               `json:"status"`
		RunID  string               `json:"run_id"`
		Orca   *OrcaWorkspaceResult `json:"orca"`
	}
	path := filepath.Join(dir, "orca.launch.json")
	info, err := os.Lstat(path)
	if err != nil {
		return OrcaWorkspaceResult{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1024*1024 {
		return OrcaWorkspaceResult{}, errors.New("Orca launch receipt is not private or exceeds size limit")
	}
	body, err := os.ReadFile(path)
	if err != nil || uniqueJSON(body) != nil || json.Unmarshal(body, &r) != nil || r.Status != "LAUNCHED" || r.Orca == nil || !r.Orca.Attempted ||
		!orcaIdentity(r.Orca.RuntimeID) || !orcaIdentity(r.Orca.WorktreeID) || !orcaIdentity(r.Orca.TabID) || !filepath.IsAbs(r.Orca.WorktreePath) || len(r.Orca.Surfaces) == 0 {
		return OrcaWorkspaceResult{}, errors.New("Orca launch did not complete; inspect retained receipt")
	}
	snapshot, err := ReadSnapshot(filepath.Join(dir, "config.resolved.json"))
	if err != nil || snapshot.RunID != r.RunID || snapshot.Config.Terminal != "orca" || len(snapshot.Seats) != len(r.Orca.Surfaces) {
		return OrcaWorkspaceResult{}, errors.New("Orca receipt differs from the frozen run")
	}
	seen := map[string]bool{}
	for _, s := range r.Orca.Surfaces {
		role, ok := snapshot.Config.Agents[s.AgentID]
		if !ok || role.Tool != s.Tool || seen["agent:"+s.AgentID] || seen["handle:"+s.Handle] || seen["leaf:"+s.LeafID] || seen["pty:"+s.PtyID] ||
			!orcaIdentity(s.Handle) || !orcaIdentity(s.LeafID) || !orcaIdentity(s.PtyID) || !orcaIdentity(s.IncarnationID) {
			return OrcaWorkspaceResult{}, errors.New("Orca receipt contains missing, duplicate or mismatched role bindings")
		}
		seen["agent:"+s.AgentID], seen["handle:"+s.Handle], seen["leaf:"+s.LeafID], seen["pty:"+s.PtyID] = true, true, true, true
	}
	return *r.Orca, nil
}

type OrcaOpenCodeView struct {
	Binary string
	Launch OrcaWorkspaceResult
}

func (v *OrcaOpenCodeView) VerifySession(ctx context.Context, b store.SurfaceRegistration, endpoint OpenCodeEndpoint, session string) error {
	if b.Terminal != "orca" || b.WorkspaceID != v.Launch.WorktreeID || endpoint.SurfaceID != b.SurfaceID || !strings.HasPrefix(session, "ses_") {
		return errors.New("Orca OpenCode endpoint differs from launch binding")
	}
	c := orcaClient{binary: v.Binary, cwd: endpoint.Directory, runtimeID: v.Launch.RuntimeID}
	t, err := c.show(ctx, b.SurfaceID)
	if err != nil {
		return err
	}
	for _, saved := range v.Launch.Surfaces {
		if saved.AgentID == b.AgentID && saved.Tool == "opencode" && saved.Handle == t.Handle && saved.LeafID == t.LeafID && saved.PtyID == t.PtyID && saved.IncarnationID == t.IncarnationID &&
			t.WorktreeID == v.Launch.WorktreeID && t.WorktreePath == v.Launch.WorktreePath && t.TabID == v.Launch.TabID {
			return nil
		}
	}
	return errors.New("Orca terminal process or pane changed since launch")
}

func (v *OrcaOpenCodeView) VerifyVisible(ctx context.Context, b store.SurfaceRegistration, endpoint OpenCodeEndpoint, session, title string) error {
	if err := v.VerifySession(ctx, b, endpoint, session); err != nil {
		return err
	}
	marker := strings.Fields(title)
	if len(marker) == 0 || !strings.HasPrefix(marker[0], "AF-") {
		return errors.New("OpenCode visible session marker missing")
	}
	c := orcaClient{binary: v.Binary, cwd: endpoint.Directory, runtimeID: v.Launch.RuntimeID}
	var reply struct {
		Terminal struct {
			Handle    string   `json:"handle"`
			Source    string   `json:"source"`
			Tail      []string `json:"tail"`
			Truncated bool     `json:"truncated"`
			Limited   bool     `json:"limited"`
		} `json:"terminal"`
	}
	if err := c.call(ctx, []string{"terminal", "read", "--terminal", b.SurfaceID, "--screen"}, &reply); err != nil {
		return err
	}
	t := reply.Terminal
	if t.Handle != b.SurfaceID || t.Source != "screen" || t.Truncated || t.Limited || !strings.Contains(strings.Join(t.Tail, "\n"), marker[0]) {
		return fmt.Errorf("OpenCode session is not visible in Orca pane %s; a rendered screen with its session marker is required", b.AgentID)
	}
	return nil
}

func NewOrcaSessionAdapterRouter(ctx context.Context, db *store.Store, binary, dir string, resolved *config.Resolved) (*SessionAdapterRouter, error) {
	if resolved == nil || resolved.Terminal != "orca" {
		return nil, errors.New("Orca requires an orca configuration")
	}
	recipients, err := NativeWorkflowRecipients(resolved)
	if err != nil {
		return nil, err
	}
	launch, err := ReadOrcaLaunch(dir)
	if err != nil {
		return nil, err
	}
	// This holder shares only the store with the existing provider adapter. Orca
	// observations use the view interface and never invoke a cmux command.
	holder, err := NewCMUXTransport(db, binary)
	if err != nil {
		return nil, err
	}
	a, err := newVisibleOpenCode(ctx, holder, &OrcaOpenCodeView{Binary: binary, Launch: launch}, dir, resolved, recipients["opencode"]...)
	if err != nil {
		return nil, err
	}
	adapters := map[string]nativeWorkflowAdapter{}
	for _, id := range recipients["opencode"] {
		adapters[id] = a
	}
	return NewSessionAdapterRouter(adapters)
}
