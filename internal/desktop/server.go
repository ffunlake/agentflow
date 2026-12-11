// Package desktop owns desktop PTYs and their private JSONL transport.
package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxLine = 1 << 20

type request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type response struct {
	ID     string    `json:"id"`
	Result any       `json:"result,omitempty"`
	Error  *rpcError `json:"error,omitempty"`
}

type event struct {
	Event  string `json:"event"`
	Params any    `json:"params"`
}

type output struct {
	value any
	done  chan error
}

// The sole writer goroutine completes each record before acknowledging it.
type jsonWriter struct {
	queue   chan output
	failed  chan struct{}
	err     error
	stopped chan struct{}
}

func newJSONWriter(w io.Writer) *jsonWriter {
	j := &jsonWriter{queue: make(chan output), failed: make(chan struct{}), stopped: make(chan struct{})}
	go func() {
		for {
			var item output
			select {
			case item = <-j.queue:
			case <-j.stopped:
				return
			}
			data, err := json.Marshal(item.value)
			if err == nil {
				_, err = io.Copy(w, bytes.NewReader(append(data, '\n')))
			}
			if err != nil {
				j.err = err
				close(j.failed)
			}
			item.done <- err
			if err != nil {
				return
			}
		}
	}()
	return j
}

func (j *jsonWriter) send(value any) error {
	item := output{value: value, done: make(chan error, 1)}
	select {
	case <-j.stopped:
		return io.ErrClosedPipe
	case <-j.failed:
		return j.err
	case j.queue <- item:
		return <-item.done
	}
}

func decode(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("JSON must be UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

func params(raw json.RawMessage, dst any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return errors.New("params must be an object")
	}
	return decode(raw, dst)
}

type openParams struct {
	RoleID          string `json:"roleId"`
	Cwd             string `json:"cwd"`
	Tool            string `json:"tool"`
	Cols            int    `json:"cols"`
	Rows            int    `json:"rows"`
	Model           string `json:"-"`
	InitialPrompt   string `json:"-"`
	TaskRules       string `json:"-"`
	NativeSessionID string `json:"-"`
	TerminalID      string `json:"-"`
	ProviderContext string `json:"-"`
	MCPURL          string `json:"-"`
	MCPToken        string `json:"-"`
}

type terminalParams struct {
	TerminalID string `json:"terminalId"`
}

type writeParams struct {
	TerminalID string  `json:"terminalId"`
	Data       *string `json:"data"`
}

type resizeParams struct {
	TerminalID string `json:"terminalId"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
}
type workspaceIDParams struct {
	WorkspaceID string `json:"workspaceId"`
}
type workspaceListParams struct {
	Cursor string `json:"cursor"`
	Limit  *int   `json:"limit"`
}
type workspaceCreateParams struct {
	Name     string `json:"name"`
	Project  string `json:"project"`
	MainTool string `json:"mainTool"`
}
type workspaceSaveParams struct {
	Workspace Workspace `json:"workspace"`
}
type roleParams struct {
	WorkspaceID string `json:"workspaceId"`
	RoleID      string `json:"roleId"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
}

func dimensions(cols, rows int) bool { return cols >= 2 && cols <= 500 && rows >= 1 && rows <= 300 }
func identity(s string) bool         { return strings.TrimSpace(s) != "" && !strings.ContainsRune(s, 0) }

// Serve stops and reaps its children on shutdown, input EOF, transport error,
// or context cancellation. It never infers Agent task completion from PTY data.
func Serve(ctx context.Context, in io.Reader, out io.Writer) (retErr error) {
	workspaces, err := newWorkspaceStore()
	if err != nil {
		return err
	}
	runtime, err := acquireRuntimeLock(workspaces.dir)
	if err != nil {
		return err
	}
	w := newJSONWriter(out)
	runCtx, cancelRun := context.WithCancel(ctx)
	terminals := map[string]*terminal{}
	if err := workspaces.recoverCoordinationTasks(); err != nil {
		cancelRun()
		_ = runtime.close()
		return err
	}
	coord, err := newCoordinationService(runCtx, workspaces, w)
	if err != nil {
		cancelRun()
		_ = runtime.close()
		return err
	}
	defer func() {
		cancelRun()
		retErr = errors.Join(retErr, coord.close(), closeTerminals(terminals), runtime.close())
		close(w.stopped)
	}()
	type line struct {
		data []byte
		err  error
		eof  bool
	}
	lines := make(chan line)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		s := bufio.NewScanner(in)
		s.Buffer(make([]byte, 4096), maxLine+2)
		for s.Scan() {
			item := line{data: bytes.Clone(s.Bytes())}
			select {
			case lines <- item:
			case <-finished:
				return
			}
		}
		select {
		case lines <- line{err: s.Err(), eof: true}:
		case <-finished:
		}
		close(lines)
	}()
	seen := map[string]bool{}
	for {
		var l line
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.failed:
			return w.err
		case item, ok := <-lines:
			if !ok {
				return nil
			}
			l = item
		}
		if l.eof {
			if l.err != nil {
				_ = w.send(response{Error: &rpcError{"INVALID_PARAMS", "request line exceeds 1 MiB or input failed"}})
			}
			return l.err
		}
		var req request
		resp := response{}
		invalid := func(message string) { resp.Result = nil; resp.Error = &rpcError{"INVALID_PARAMS", message} }
		var opened *terminal
		shutdown := false
		if len(l.data) > maxLine || decode(l.data, &req) != nil {
			invalid("expected a UTF-8 JSON request of at most 1 MiB")
		} else {
			resp.ID = req.ID
			if !identity(req.ID) || seen[req.ID] {
				invalid("id must be non-empty and unique")
			} else {
				seen[req.ID] = true
				resp.Result = struct{}{}
				switch req.Method {
				case "host.hello", "host.shutdown":
					if params(req.Params, &struct{}{}) != nil {
						invalid("params must be empty")
					} else if req.Method == "host.hello" {
						resp.Result = map[string]int{"protocolVersion": 1}
					} else {
						shutdown = true
					}
				case "terminal.open":
					var p openParams
					if params(req.Params, &p) != nil || !identity(p.RoleID) || !dimensions(p.Cols, p.Rows) {
						invalid("roleId and valid cols/rows are required")
					} else if info, err := os.Stat(p.Cwd); !filepath.IsAbs(p.Cwd) || strings.ContainsRune(p.Cwd, 0) || err != nil || !info.IsDir() {
						invalid("cwd must be an existing absolute directory")
					} else if p.Tool != "shell" && p.Tool != "codex" && p.Tool != "opencode" {
						invalid("tool must be shell, codex or opencode")
					} else {
						var e *rpcError
						opened, e = openTerminal(p, w)
						if e != nil {
							resp.Result, resp.Error = nil, e
						} else {
							opened.coord = coord
							coord.trackTerminal(opened.id)
							terminals[opened.id] = opened
							resp.Result = map[string]any{"terminalId": opened.id, "pid": opened.cmd.Process.Pid, "cwd": p.Cwd, "tool": p.Tool}
						}
					}
				case "terminal.write":
					var p writeParams
					if params(req.Params, &p) != nil || !identity(p.TerminalID) || p.Data == nil || len(*p.Data) > 64*1024 || !utf8.ValidString(*p.Data) {
						invalid("terminalId and UTF-8 data of at most 64 KiB are required")
					} else {
						resp.Error = terminalWriteRPC(coord, terminals[p.TerminalID], *p.Data)
					}
				case "terminal.respond":
					var p writeParams
					if params(req.Params, &p) != nil || !identity(p.TerminalID) || p.Data == nil || len(*p.Data) > 256 || !utf8.ValidString(*p.Data) {
						invalid("terminalId and one UTF-8 query response of at most 256 bytes are required")
					} else {
						resp.Error = terminalIO(terminals[p.TerminalID], func(t *terminal) error { return coord.respondTerminal(t, *p.Data) })
					}
				case "terminal.resize":
					var p resizeParams
					if params(req.Params, &p) != nil || !identity(p.TerminalID) || !dimensions(p.Cols, p.Rows) {
						invalid("terminalId and valid cols/rows are required")
					} else {
						resp.Error = terminalIO(terminals[p.TerminalID], func(t *terminal) error { return t.resize(p.Cols, p.Rows) })
					}
				case "terminal.close":
					var p terminalParams
					if params(req.Params, &p) != nil || !identity(p.TerminalID) {
						invalid("terminalId is required")
					} else if t := terminals[p.TerminalID]; t != nil {
						t.beginClose()
						coord.revokeTerminal(t.id, true)
						if err := t.close(); err != nil {
							resp.Error = &rpcError{"INTERNAL_ERROR", err.Error()}
						} else {
							coord.forgetTerminal(t.id)
						}
					}
				case "workspace.list":
					var p workspaceListParams
					if params(req.Params, &p) != nil {
						invalid("invalid list parameters")
					} else {
						limit := 20
						if p.Limit != nil {
							limit = *p.Limit
						}
						if !summaryLimit(p.Cursor, limit) {
							invalid("limit must be 1..50 and cursor must be a workspace ID")
						} else if page, e := workspaces.list(p.Cursor, limit); e != nil {
							resp.Error = &rpcError{"INTERNAL_ERROR", e.Error()}
						} else {
							resp.Result = page
						}
					}
				case "workspace.create":
					var p workspaceCreateParams
					if params(req.Params, &p) != nil || !identity(p.Name) || len([]rune(p.Name)) > 120 || !filepath.IsAbs(p.Project) || (p.MainTool != "" && p.MainTool != "opencode" && p.MainTool != "codex") {
						invalid("name, absolute project and optional mainTool opencode|codex are required")
					} else {
						var v WorkspaceView
						v, err = workspaces.create(p.Name, p.Project, p.MainTool)
						if err != nil {
							code := "INVALID_PARAMS"
							if err.Error() == "WORKSPACE_TOO_LARGE" {
								code = err.Error()
							}
							resp.Error = &rpcError{code, err.Error()}
						} else {
							resp.Result = v
						}
					}
				case "workspace.get":
					var p workspaceIDParams
					if params(req.Params, &p) != nil || !identity(p.WorkspaceID) {
						invalid("workspaceId is required")
					} else {
						var v WorkspaceView
						v, err = workspaces.get(p.WorkspaceID)
						if err != nil {
							resp.Error = &rpcError{"WORKSPACE_NOT_FOUND", err.Error()}
						} else {
							resp.Result = v
						}
					}
				case "workspace.save":
					var p workspaceSaveParams
					if params(req.Params, &p) != nil {
						invalid("workspace is required")
					} else {
						active := map[string]bool{}
						for _, t := range terminals {
							if t.workspaceID != "" && !t.settled() {
								active[t.workspaceID+"\x00"+t.roleID] = true
							}
						}
						if roles, e := workspaces.activeCoordinationRoles(); e == nil {
							for key, value := range roles {
								active[key] = value
							}
						}
						var v WorkspaceView
						v, err = workspaces.save(p.Workspace, active)
						if err != nil {
							code := "INVALID_PARAMS"
							switch err.Error() {
							case "REVISION_CONFLICT", "ROLE_ACTIVE", "MAIN_ROLE_IMMUTABLE", "WORKSPACE_IDENTITY_IMMUTABLE", "WORKSPACE_TOO_LARGE":
								code = err.Error()
							}
							resp.Error = &rpcError{code, err.Error()}
						} else {
							resp.Result = v
						}
					}
				case "workflow.validate":
					var p workspaceIDParams
					if params(req.Params, &p) != nil || !identity(p.WorkspaceID) {
						invalid("workspaceId is required")
					} else {
						var v WorkspaceView
						v, err = workspaces.get(p.WorkspaceID)
						if err != nil {
							resp.Error = &rpcError{"WORKSPACE_NOT_FOUND", err.Error()}
						} else {
							errs := validateGraph(v.Workspace)
							if errs == nil {
								errs = []string{}
							}
							resp.Result = map[string]any{"valid": len(errs) == 0, "errors": errs}
						}
					}
				case "coordination.status":
					var p workspaceIDParams
					if params(req.Params, &p) != nil || !identity(p.WorkspaceID) {
						invalid("workspaceId is required")
					} else if _, e := workspaces.get(p.WorkspaceID); e != nil {
						resp.Error = &rpcError{"WORKSPACE_NOT_FOUND", e.Error()}
					} else {
						coord.reconcileNotifications(p.WorkspaceID)
						resp.Result, err = workspaces.coordinationStatus(p.WorkspaceID)
						if err != nil {
							resp.Error = &rpcError{"INTERNAL_ERROR", err.Error()}
						}
					}
				case "role.start", "role.fresh", "role.stop":
					var p roleParams
					if params(req.Params, &p) != nil || !identity(p.WorkspaceID) || !identity(p.RoleID) {
						invalid("workspaceId and roleId are required")
					} else {
						resp.Result, resp.Error = roleOperation(req.Method, p, workspaces, terminals, w, coord, &opened)
					}
				case "workspace.delete":
					var p workspaceIDParams
					if params(req.Params, &p) != nil || !identity(p.WorkspaceID) {
						invalid("workspaceId is required")
					} else {
						failed := false
						var owned []*terminal
						for _, t := range terminals {
							if t.workspaceID == p.WorkspaceID {
								owned = append(owned, t)
							}
						}
						for _, t := range owned {
							t.beginClose()
							coord.revokeTerminal(t.id, true)
						}
						type closeResult struct {
							t   *terminal
							err error
						}
						closeErrs := make(chan closeResult, len(owned))
						for _, t := range owned {
							go func(t *terminal) { closeErrs <- closeResult{t, t.close()} }(t)
						}
						for range owned {
							result := <-closeErrs
							t, e := result.t, result.err
							if e != nil {
								failed = true
								_ = workspaces.setRuntime(runtimeFor(Workspace{ID: p.WorkspaceID}, Role{ID: t.roleID}, t, "unknown", e.Error()))
							} else {
								coord.forgetTerminal(t.id)
								_ = workspaces.setRuntime(runtimeFor(Workspace{ID: p.WorkspaceID}, Role{ID: t.roleID}, nil, "stopped", ""))
							}
						}
						if failed {
							resp.Error = &rpcError{"CLEANUP_UNCONFIRMED", "workspace terminals could not be confirmed stopped"}
						} else {
							for _, t := range owned {
								if t.exited() {
									delete(terminals, t.id)
								}
							}
							if err = workspaces.delete(p.WorkspaceID); err != nil {
								resp.Error = &rpcError{"WORKSPACE_NOT_FOUND", err.Error()}
							}
						}
					}
				default:
					resp.Error = &rpcError{"METHOD_NOT_FOUND", "unknown method"}
				}
			}
		}
		if shutdown {
			cancelRun()
			for _, t := range terminals {
				t.beginClose()
				coord.revokeTerminal(t.id, false)
			}
			if err := closeTerminals(terminals); err != nil {
				resp.Error = &rpcError{"INTERNAL_ERROR", err.Error()}
				retErr = errors.Join(retErr, err)
			}
		}
		if resp.Error != nil {
			resp.Result = nil
		}
		err := w.send(resp)
		if err != nil {
			if opened != nil {
				opened.terminateUnstarted()
				delete(terminals, opened.id)
			}
			return err
		}
		if state, ok := resp.Result.(RoleRuntime); ok {
			if err := w.send(event{"role.state", state}); err != nil {
				return err
			}
		}
		if opened != nil {
			opened.start()
			if opened.onStarted != nil {
				opened.onStarted(runCtx)
			}
		}
		if shutdown {
			return retErr
		}
	}
}

// All terminals share the TERM grace window, including on EOF or signal exit.
func closeTerminals(terminals map[string]*terminal) error {
	results := make(chan error, len(terminals))
	for _, t := range terminals {
		go func() { results <- t.close() }()
	}
	var result error
	for range terminals {
		result = errors.Join(result, <-results)
	}
	return result
}

func terminalWriteRPC(coord *coordinationService, t *terminal, data string) *rpcError {
	return terminalIO(t, func(t *terminal) error {
		if coord.tracksTerminal(t.id) {
			return coord.writeTerminal(t, data)
		}
		return t.write(data)
	})
}

func terminalIO(t *terminal, action func(*terminal) error) *rpcError {
	if t == nil || t.exited() {
		return &rpcError{"TERMINAL_NOT_FOUND", "terminal is not running"}
	}
	if err := action(t); err != nil {
		return &rpcError{"INTERNAL_ERROR", fmt.Sprintf("terminal I/O: %v", err)}
	}
	return nil
}
