//go:build darwin || linux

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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type record struct {
	ID     string         `json:"id"`
	Result map[string]any `json:"result"`
	Error  *rpcError      `json:"error"`
	Event  string         `json:"event"`
	Params struct {
		TerminalID string `json:"terminalId"`
		Data       string `json:"data"`
		ExitCode   int    `json:"exitCode"`
	} `json:"params"`
}

type harness struct {
	t      *testing.T
	in     *io.PipeWriter
	lines  chan record
	done   chan error
	cancel context.CancelFunc
	seq    int
	all    []record
	text   map[string]string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	t.Setenv("PS1", "")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, in: inW, lines: make(chan record, 1024), done: make(chan error, 1), cancel: cancel, text: map[string]string{}}
	go func() { err := Serve(ctx, inR, outW); _ = inR.Close(); _ = outW.Close(); h.done <- err }()
	go func() {
		defer close(h.lines)
		defer outR.Close()
		s := bufio.NewScanner(outR)
		s.Buffer(make([]byte, 4096), maxLine)
		for s.Scan() {
			var r record
			if err := json.Unmarshal(s.Bytes(), &r); err != nil {
				t.Errorf("invalid JSONL: %v", err)
				continue
			}
			h.lines <- r
		}
		if err := s.Err(); err != nil {
			t.Errorf("read protocol: %v", err)
		}
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		cancel()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			t.Error("host cleanup timed out")
		}
	})
	return h
}

func (h *harness) next() record {
	h.t.Helper()
	select {
	case r, ok := <-h.lines:
		if !ok {
			h.t.Fatal("unexpected host EOF")
		}
		h.all = append(h.all, r)
		if r.Event == "terminal.output" {
			h.text[r.Params.TerminalID] += r.Params.Data
		}
		return r
	case <-time.After(8 * time.Second):
		h.t.Fatalf("protocol response timed out; output: %#v", h.text)
		return record{}
	}
}

func (h *harness) call(method string, params any) record {
	h.t.Helper()
	h.seq++
	id := strconv.Itoa(h.seq)
	data, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.in.Write(append(data, '\n')); err != nil {
		h.t.Fatal(err)
	}
	for {
		r := h.next()
		if r.ID == id {
			return r
		}
	}
}

func (h *harness) ok(method string, p any) record {
	h.t.Helper()
	r := h.call(method, p)
	if r.Error != nil {
		h.t.Fatalf("%s: %+v", method, r.Error)
	}
	if r.Result == nil {
		h.t.Fatal("missing result")
	}
	return r
}

func (h *harness) open() (string, int) {
	h.t.Helper()
	r := h.ok("terminal.open", openParams{RoleID: "role", Cwd: h.t.TempDir(), Tool: "shell", Cols: 80, Rows: 24})
	return r.Result["terminalId"].(string), int(r.Result["pid"].(float64))
}

func (h *harness) write(id, text string) {
	h.t.Helper()
	h.ok("terminal.write", map[string]any{"terminalId": id, "data": text})
}
func (h *harness) untilText(id, text string) {
	h.t.Helper()
	for !strings.Contains(h.text[id], text) {
		h.next()
	}
}

func (h *harness) finish(shutdown bool) {
	h.t.Helper()
	if shutdown {
		h.ok("host.shutdown", struct{}{})
	} else {
		_ = h.in.Close()
	}
	for {
		select {
		case r, ok := <-h.lines:
			if !ok {
				h.assertOrder()
				return
			}
			h.all = append(h.all, r)
		case <-time.After(8 * time.Second):
			h.t.Fatal("host did not shut down")
		}
	}
}

func (h *harness) assertOrder() {
	h.t.Helper()
	opened := map[string]bool{}
	exited := map[string]int{}
	for _, r := range h.all {
		if id, ok := r.Result["terminalId"].(string); ok {
			opened[id] = true
		}
		if r.Event == "" {
			continue
		}
		id := r.Params.TerminalID
		if !opened[id] {
			h.t.Errorf("event before open response: %s", id)
		}
		if exited[id] != 0 {
			h.t.Errorf("event after terminal exit: %s", id)
		}
		if r.Event == "terminal.exit" {
			exited[id]++
		}
	}
	for id := range opened {
		if exited[id] != 1 {
			h.t.Errorf("%s: exit count %d", id, exited[id])
		}
	}
}

func assertGone(t *testing.T, ids ...int) {
	t.Helper()
	processes, err := processTable()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range processes {
		for _, id := range ids {
			if !p.zombie && (p.pid == id || p.group == id) {
				t.Errorf("owned PID/group still alive: %+v", p)
			}
		}
	}
}

func TestShellIOResizeIndependentTerminalsAndClose(t *testing.T) {
	h := newHarness(t)
	if r := h.ok("host.hello", struct{}{}); r.Result["protocolVersion"] != float64(1) {
		t.Fatal(r)
	}
	a, pidA := h.open()
	b, pidB := h.open()
	if a == b || pidA == pidB {
		t.Fatal("terminal identities reused")
	}
	h.write(a, "AF_D1=ONE; printf 'ENV_%s\\n' \"$AF_D1\"\n")
	h.write(b, "printf 'ENV_%s\\n' \"${AF_D1:-TWO}\"\n")
	h.untilText(a, "ENV_ONE")
	h.untilText(b, "ENV_TWO")
	if strings.Contains(h.text[a], "ENV_TWO") || strings.Contains(h.text[b], "ENV_ONE") {
		t.Fatal("terminal streams mixed")
	}
	h.ok("terminal.resize", resizeParams{TerminalID: a, Cols: 92, Rows: 31})
	h.write(a, "stty size\n")
	h.untilText(a, "31 92")
	h.ok("terminal.close", terminalParams{a})
	h.ok("terminal.close", terminalParams{a})
	if r := h.call("terminal.write", map[string]any{"terminalId": a, "data": "x"}); r.Error == nil || r.Error.Code != "TERMINAL_NOT_FOUND" {
		t.Fatal(r)
	}
	assertGone(t, pidA)
	h.finish(true)
	assertGone(t, pidA, pidB)
}

func TestEOFStopsTERMResistantChildAndShellGroups(t *testing.T) {
	h := newHarness(t)
	id, pid := h.open()
	ready := filepath.Join(t.TempDir(), "ready")
	// The interactive shell gives this background job a separate process group.
	h.write(id, fmt.Sprintf("/bin/sh -c 'trap \"\" TERM; echo $$ > \"%s\"; while :; do sleep 1; done' &\n", ready))
	child := 0
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if body, err := os.ReadFile(ready); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		}
		if child > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("child PID not observed")
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatal("child did not install TERM handler")
	}
	h.finish(false)
	assertGone(t, pid, child)
}

func TestFastExitDrainsSplitUTF8AndInvalidTail(t *testing.T) {
	h := newHarness(t)
	shell := filepath.Join(t.TempDir(), "quick-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nprintf '\\344'\nsleep 0.03\nprintf '\\270\\255\\377\\342'\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	id, _ := h.open()
	for {
		r := h.next()
		if r.Event == "terminal.exit" && r.Params.TerminalID == id {
			if r.Params.ExitCode != 7 {
				t.Fatal(r)
			}
			break
		}
	}
	if h.text[id] != "中��" {
		t.Fatalf("UTF-8/tail: %q", h.text[id])
	}
	h.ok("terminal.close", terminalParams{id})
	h.finish(true)
}

func TestParameterAndToolValidation(t *testing.T) {
	h := newHarness(t)
	t.Setenv("PATH", t.TempDir())
	valid := openParams{RoleID: "r", Cwd: t.TempDir(), Tool: "shell", Cols: 80, Rows: 24}
	for i, mutate := range []func(*openParams){
		func(p *openParams) { p.Cols = 1 }, func(p *openParams) { p.Cols = 501 }, func(p *openParams) { p.Rows = 0 }, func(p *openParams) { p.Rows = 301 },
		func(p *openParams) { p.Cwd = "relative" }, func(p *openParams) { p.Cwd = "/does-not-exist-agentflow" }, func(p *openParams) { p.Cwd = "/dev/null" },
		func(p *openParams) { p.RoleID = "" }, func(p *openParams) { p.Tool = "sh -c anything" },
	} {
		p := valid
		mutate(&p)
		if r := h.call("terminal.open", p); r.Error == nil || r.Error.Code != "INVALID_PARAMS" {
			t.Fatalf("invalid parameter case %d: %+v", i, r.Error)
		}
	}
	for _, tool := range []string{"codex", "opencode"} {
		p := valid
		p.Tool = tool
		if r := h.call("terminal.open", p); r.Error == nil || r.Error.Code != "TOOL_NOT_FOUND" {
			t.Fatalf("tool %s error: %+v", tool, r.Error)
		}
	}
	for _, tc := range []struct {
		method string
		p      any
		code   string
	}{
		{"terminal.open", map[string]any{"roleId": "r", "cwd": valid.Cwd, "tool": "shell", "cols": 80, "rows": 24, "argv": []string{"-c", "anything"}}, "INVALID_PARAMS"},
		{"terminal.write", map[string]any{"terminalId": "missing", "data": strings.Repeat("中", 22000)}, "INVALID_PARAMS"},
		{"terminal.write", map[string]any{"terminalId": "missing"}, "INVALID_PARAMS"},
		{"terminal.write", map[string]any{"terminalId": "missing", "data": "x"}, "TERMINAL_NOT_FOUND"},
		{"terminal.resize", resizeParams{"missing", 80, 24}, "TERMINAL_NOT_FOUND"},
		{"terminal.resize", resizeParams{"missing", 0, 24}, "INVALID_PARAMS"},
		{"host.hello", map[string]int{"extra": 1}, "INVALID_PARAMS"},
		{"unknown", struct{}{}, "METHOD_NOT_FOUND"},
	} {
		if r := h.call(tc.method, tc.p); r.Error == nil || r.Error.Code != tc.code {
			t.Fatalf("%s: %+v", tc.method, r)
		}
	}
	h.finish(true)
}

func TestWorkspaceCreateMainToolAndDefaultLeadPreset(t *testing.T) {
	h := newHarness(t)
	project := t.TempDir()
	r := h.ok("workspace.create", map[string]any{"name": "Codex main", "project": project, "mainTool": "codex"})
	data, _ := json.Marshal(r.Result)
	var codex WorkspaceView
	if err := json.Unmarshal(data, &codex); err != nil {
		t.Fatal(err)
	}
	main := codex.Workspace.Roles[0]
	if main.Tool != "codex" || !strings.Contains(main.InitialPrompt, "主协调 Agent") || !strings.Contains(main.TaskRules, "agentflow_context") {
		t.Fatalf("selected main tool/default instructions: %+v", main)
	}
	if preset := codex.Workspace.Workflow.Preset; preset == nil || preset.Type != "lead_routed" || len(preset.Workers) != 0 || preset.MaxAttempts < 1 || preset.MaxAttempts > 10 {
		t.Fatalf("default lead preset: %+v", preset)
	}
	r = h.ok("workspace.create", map[string]any{"name": "OpenCode main", "project": project})
	data, _ = json.Marshal(r.Result)
	var opencode WorkspaceView
	if err := json.Unmarshal(data, &opencode); err != nil {
		t.Fatal(err)
	}
	if opencode.Workspace.Roles[0].Tool != "opencode" {
		t.Fatalf("optional mainTool default: %s", opencode.Workspace.Roles[0].Tool)
	}
	h.finish(true)
}

func TestNativeToolsUsePATHWithoutExtraArguments(t *testing.T) {
	for _, tool := range []string{"codex", "opencode"} {
		t.Run(tool, func(t *testing.T) {
			h := newHarness(t)
			bin := t.TempDir()
			cwd := t.TempDir()
			cwd, err := filepath.EvalSymlinks(cwd)
			if err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nprintf 'STUB:%s:%s\\n' \"$#\" \"$PWD\"\nprintf 'ARG:%s\\n' \"$@\"\n"
			if tool == "opencode" {
				script += "[ -n \"$OPENCODE_SERVER_PASSWORD\" ] && echo AUTH_CONFIGURED\ncase \"$OPENCODE_CONFIG_CONTENT\" in *'\"mode\":\"primary\"'*) echo PRIMARY_AGENT_CONFIGURED;; esac\n"
			}
			if err := os.WriteFile(filepath.Join(bin, tool), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			r := h.ok("terminal.open", openParams{RoleID: "r", Cwd: cwd, Tool: tool, Cols: 80, Rows: 24})
			id := r.Result["terminalId"].(string)
			if tool == "codex" {
				h.untilText(id, "STUB:0:"+cwd)
			} else {
				h.untilText(id, "STUB:6:"+cwd)
				h.untilText(id, "PRIMARY_AGENT_CONFIGURED")
				for _, arg := range []string{"ARG:--hostname", "ARG:127.0.0.1", "ARG:--port", "ARG:--agent", "AUTH_CONFIGURED", "PRIMARY_AGENT_CONFIGURED"} {
					if !strings.Contains(h.text[id], arg) {
						t.Fatalf("OpenCode stub did not receive %s: %q", arg, h.text[id])
					}
				}
			}
			h.finish(true)
		})
	}
}

func TestNaturalExitStopsReparentedBackgroundJob(t *testing.T) {
	h := newHarness(t)
	id, pid := h.open()
	ready := filepath.Join(t.TempDir(), "ready")
	h.write(id, fmt.Sprintf("trap '' HUP; /bin/sh -c 'trap \"\" HUP TERM; echo $$ > \"%s\"; while :; do /bin/sleep 1; done' &\n", ready))
	child := 0
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if body, err := os.ReadFile(ready); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		}
		if child > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("background job was not ready")
	}
	// Keep the regression safe even against the implementation that leaks it.
	t.Cleanup(func() { _ = syscall.Kill(-child, syscall.SIGKILL) })
	h.write(id, "exec /usr/bin/true\n")
	for {
		r := h.next()
		if r.Event == "terminal.exit" && r.Params.TerminalID == id {
			if r.Params.ExitCode != 0 {
				t.Fatal(r)
			}
			break
		}
	}
	assertGone(t, pid, child)
	h.finish(true)
	assertGone(t, pid, child)
}

func TestShutdown32TerminalsSharesStopWindow(t *testing.T) {
	h := newHarness(t)
	var pids []int
	for i := 0; i < 32; i++ {
		_, pid := h.open()
		pids = append(pids, pid)
	}
	started := time.Now()
	h.finish(true)
	elapsed := time.Since(started)
	assertGone(t, pids...)
	if elapsed >= 3*time.Second {
		t.Fatalf("32-terminal shutdown took %s; must fit Electron's 4s grace period", elapsed)
	}
	t.Logf("32-terminal shutdown and exit drain: %s", elapsed)
}

func TestDecodeOutputEveryUTF8Boundary(t *testing.T) {
	data := []byte("a中€🙂z")
	for split := 0; split <= len(data); split++ {
		first, tail := decodeOutput(data[:split], false)
		second, tail := decodeOutput(append(tail, data[split:]...), true)
		if first+second != string(data) || len(tail) != 0 {
			t.Fatalf("split %d: %q/%q", split, first, second)
		}
	}
	if text, tail := decodeOutput([]byte{0xff, 0xe2, 0x82}, true); text != "���" || len(tail) != 0 {
		t.Fatalf("%q %x", text, tail)
	}
}

func TestMalformedDuplicateIDsAndFrameLimit(t *testing.T) {
	var out bytes.Buffer
	input := "{bad}\n" + `{"id":"a","method":"host.hello","params":{}}` + "\n" + `{"id":"a","method":"host.hello","params":{}}` + "\n" + strings.Repeat("x", maxLine+10) + "\n"
	if err := Serve(context.Background(), strings.NewReader(input), &out); err == nil {
		t.Fatal("oversized frame should terminate input")
	}
	s := bufio.NewScanner(&out)
	codes := []string{}
	for s.Scan() {
		var r record
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.Error != nil {
			codes = append(codes, r.Error.Code)
		} else {
			codes = append(codes, "OK")
		}
	}
	if strings.Join(codes, ",") != "INVALID_PARAMS,OK,INVALID_PARAMS,INVALID_PARAMS" {
		t.Fatal(codes)
	}
}

type failingOutput struct{ pid int }

func (w *failingOutput) Write(data []byte) (int, error) {
	if w.pid != 0 {
		return 0, io.ErrClosedPipe
	}
	var r record
	if err := json.Unmarshal(data, &r); err != nil {
		return 0, err
	}
	w.pid = int(r.Result["pid"].(float64))
	return len(data), nil
}

func TestBrokenOutputStopsOwnedShellWithoutInputEOF(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	inR, inW := io.Pipe()
	defer inR.Close()
	defer inW.Close()
	w := &failingOutput{}
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	go func() { done <- Serve(ctx, inR, w) }()
	data, _ := json.Marshal(map[string]any{"id": "open", "method": "terminal.open", "params": openParams{RoleID: "r", Cwd: t.TempDir(), Tool: "shell", Cols: 80, Rows: 24}})
	if _, err := inW.Write(append(data, '\n')); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("expected transport failure, got %v", err)
		}
		if w.pid <= 0 {
			t.Fatal("open did not respond")
		}
		assertGone(t, w.pid)
	case <-time.After(10 * time.Second):
		t.Fatal("broken output left host running")
	}
}
