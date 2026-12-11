//go:build darwin || linux

package desktop

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/creack/pty"
)

type terminal struct {
	id            string
	workspaceID   string
	roleID        string
	cmd           *exec.Cmd
	file          *os.File
	w             *jsonWriter
	waited        chan struct{}
	done          chan struct{}
	stopOnce      sync.Once
	stopErr       error
	readErr       error
	onExit        func()
	onStarted     func(context.Context)
	openCode      *openCodeClient
	coord         *coordinationService
	writeMu       sync.Mutex
	closing       bool
	bindMu        sync.Mutex
	bindCancel    context.CancelFunc
	bindDone      chan struct{}
	bindClosed    bool
	outputMu      sync.Mutex
	outputTail    string
	outputChanged chan struct{}
}

func openTerminal(p openParams, w *jsonWriter) (*terminal, *rpcError) {
	binary := p.Tool
	args := []string{}
	var openCode *openCodeClient
	providerEnv := []string{}
	needsOpenCode := false
	var err error
	if p.Tool == "shell" {
		binary = os.Getenv("SHELL")
		info, err := os.Stat(binary)
		if !filepath.IsAbs(binary) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			binary = "/bin/zsh"
		}
		args = []string{"-i"}
	} else if p.Tool == "codex" {
		args, err = prepareCodex(p)
		if err != nil {
			return nil, &rpcError{"INTERNAL_ERROR", "could not prepare private Codex instructions"}
		}
	} else if p.Tool == "opencode" {
		needsOpenCode = true
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, &rpcError{"TOOL_NOT_FOUND", "tool executable is unavailable"}
	}
	if needsOpenCode {
		openCode, args, providerEnv, err = newOpenCodeClient(p)
		if err != nil {
			return nil, &rpcError{"INTERNAL_ERROR", "could not prepare private OpenCode session"}
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = p.Cwd
	cmd.Env = mergeEnv(os.Environ(), append(providerEnv, "TERM=xterm-256color"))
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)})
	if err != nil {
		return nil, &rpcError{"INTERNAL_ERROR", "could not start terminal: " + err.Error()}
	}
	// NewFile must see O_NONBLOCK at construction to register the Go poller.
	fd, err := syscall.Dup(int(f.Fd()))
	_ = f.Close()
	if err == nil {
		syscall.CloseOnExec(fd)
		err = syscall.SetNonblock(fd, true)
	}
	if err != nil {
		if fd >= 0 {
			_ = syscall.Close(fd)
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		return nil, &rpcError{"INTERNAL_ERROR", "could not configure terminal"}
	}
	f = os.NewFile(uintptr(fd), "desktop-pty")
	id := p.TerminalID
	if id == "" {
		id = rand.Text()
	}
	return &terminal{id: id, cmd: cmd, file: f, w: w, waited: make(chan struct{}), done: make(chan struct{}), openCode: openCode, outputChanged: make(chan struct{})}, nil
}

func prepareCodex(p openParams) ([]string, error) {
	var instructions strings.Builder
	if prompt := strings.TrimSpace(p.InitialPrompt); prompt != "" {
		instructions.WriteString(prompt)
	}
	if rules := strings.TrimSpace(p.TaskRules); rules != "" {
		if instructions.Len() > 0 {
			instructions.WriteString("\n\n")
		}
		instructions.WriteString("Task rules:\n" + rules)
	}
	if workspace := strings.TrimSpace(p.ProviderContext); workspace != "" {
		if instructions.Len() > 0 {
			instructions.WriteString("\n\n")
		}
		instructions.WriteString("Current AgentFlow workspace context:\n" + workspace)
	}
	args := []string{}
	if instructions.Len() > 0 {
		value, err := json.Marshal(instructions.String())
		if err != nil {
			return nil, err
		}
		args = append(args, "-c", "developer_instructions="+string(value))
	}
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	return args, nil
}

func mergeEnv(base, overrides []string) []string {
	keys := make(map[string]bool, len(overrides))
	for _, item := range overrides {
		if i := strings.IndexByte(item, '='); i > 0 {
			keys[item[:i]] = true
		}
	}
	result := make([]string, 0, len(base)+len(overrides))
	for _, item := range base {
		if i := strings.IndexByte(item, '='); i > 0 && !keys[item[:i]] {
			result = append(result, item)
		}
	}
	return append(result, overrides...)
}

func (t *terminal) exited() bool {
	select {
	case <-t.waited:
		return true
	default:
		return false
	}
}

func (t *terminal) settled() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

func (t *terminal) write(data string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.closing {
		return errTerminalClosing
	}
	return t.writeLocked(data)
}

var errTerminalClosing = errors.New("terminal is closing")

func (t *terminal) beginClose() {
	t.writeMu.Lock()
	t.closing = true
	t.writeMu.Unlock()
}

func (t *terminal) writeQueryResponse(data string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	return t.writeLocked(data)
}

func (t *terminal) writeLocked(data string) error {
	if err := t.file.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	_, err := io.Copy(t.file, strings.NewReader(data))
	return err
}

func (t *terminal) resize(cols, rows int) error {
	return pty.Setsize(t.file, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// decodeOutput retains incomplete code points until the next read. Invalid
// bytes, including an incomplete tail at EOF, become one replacement per byte.
func decodeOutput(pending []byte, final bool) (string, []byte) {
	var text strings.Builder
	i := 0
	for i < len(pending) {
		if !final && !utf8.FullRune(pending[i:]) {
			break
		}
		r, n := utf8.DecodeRune(pending[i:])
		text.WriteRune(r)
		i += n
	}
	return text.String(), append([]byte(nil), pending[i:]...)
}

func (t *terminal) read() error {
	pending := []byte{}
	buf := make([]byte, 16*1024)
	for {
		if t.exited() {
			_ = t.file.SetReadDeadline(time.Now().Add(time.Second))
		}
		n, err := t.file.Read(buf)
		pending = append(pending, buf[:n]...)
		text, tail := decodeOutput(pending, err != nil)
		pending = tail
		if text != "" {
			t.recordOutput(text)
			if t.w.send(event{"terminal.output", map[string]any{"terminalId": t.id, "data": text}}) != nil {
				return nil // The transport failure is reported by Serve.
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.EIO) && !errors.Is(err, os.ErrClosed) {
				return fmt.Errorf("desktop PTY read: %w", err)
			}
			return nil
		}
	}
}

func (t *terminal) recordOutput(text string) {
	t.outputMu.Lock()
	t.outputTail += text
	if len(t.outputTail) > 64*1024 {
		t.outputTail = t.outputTail[len(t.outputTail)-(64*1024):]
	}
	close(t.outputChanged)
	t.outputChanged = make(chan struct{})
	t.outputMu.Unlock()
	if t.coord != nil {
		t.coord.observeTerminalOutput(t.id, text)
	}
}

func (t *terminal) waitForOutput(ctx context.Context, expected string) error {
	for {
		t.outputMu.Lock()
		if strings.Contains(t.outputTail, expected) {
			t.outputMu.Unlock()
			return nil
		}
		changed := t.outputChanged
		t.outputMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.done:
			return errors.New("terminal exited before the expected text was rendered")
		case <-changed:
		}
	}
}

func (t *terminal) waitForOpenCodeSession(ctx context.Context, client *openCodeClient, sessionID string) error {
	expected := openCodeVisibleMarker(sessionID)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		t.outputMu.Lock()
		if strings.Contains(t.outputTail, expected) {
			t.outputMu.Unlock()
			return nil
		}
		changed := t.outputChanged
		t.outputMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.done:
			return errors.New("terminal exited before the expected OpenCode session was rendered")
		case <-changed:
		case <-ticker.C:
			// Selection can be accepted before the TUI subscribes; repeat only navigation of this exact existing session.
			_, _ = client.selectExistingSession(ctx, sessionID)
		}
	}
}

func (t *terminal) startBinding(parent context.Context, bind func(context.Context)) {
	t.bindMu.Lock()
	if t.bindClosed || t.exited() {
		t.bindMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	done := make(chan struct{})
	t.bindCancel, t.bindDone = cancel, done
	t.bindMu.Unlock()
	go func() { defer close(done); bind(ctx) }()
}

func (t *terminal) finishBinding() {
	t.bindMu.Lock()
	t.bindClosed = true
	cancel, done := t.bindCancel, t.bindDone
	t.bindMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (t *terminal) start() {
	go func() {
		defer close(t.done)
		readDone := make(chan struct{})
		go func() { defer close(readDone); t.readErr = t.read() }()
		err := t.cmd.Wait()
		close(t.waited)
		// A shell may leave children holding the slave after its own exit.
		_ = t.stop()
		// Bound an idle read without truncating buffered output on a slow pipe.
		_ = t.file.SetReadDeadline(time.Now().Add(time.Second))
		<-readDone
		_ = t.file.Close()
		t.finishBinding()
		t.finishBinding()
		code := 0
		if err != nil {
			code = 1
			if state := t.cmd.ProcessState; state != nil {
				code = state.ExitCode()
				if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					code = 128 + int(status.Signal())
				}
			}
		}
		_ = t.w.send(event{"terminal.exit", map[string]any{"terminalId": t.id, "exitCode": code}})
		if t.onExit != nil {
			t.onExit()
		}
	}()
}

type process struct {
	pid, parent, group, session int
	zombie                      bool
}

// Read session IDs from the kernel: macOS ps hides its sess pointer as zero.
func processTable() ([]process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,pgid=,stat=")
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("inspect terminal process groups: %w", err)
	}
	var result []process
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		group, e3 := strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || e3 != nil {
			return nil, errors.New("invalid process table")
		}
		session, err := processSession(pid)
		if err != nil {
			if errors.Is(err, syscall.ESRCH) {
				continue
			}
			return nil, fmt.Errorf("inspect process session: %w", err)
		}
		result = append(result, process{pid, parent, group, session, strings.HasPrefix(fields[3], "Z")})
	}
	return result, nil
}

func (t *terminal) groups() (map[int]bool, error) {
	groups := map[int]bool{t.cmd.Process.Pid: true}
	var foreground int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, t.file.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&foreground)))
	if errno == 0 && foreground > 0 {
		groups[int(foreground)] = true
	}
	processes, err := processTable()
	if err != nil {
		return groups, err
	}
	// StartWithSize creates a dedicated session whose ID is the launch PID.
	// Session membership survives leader exit and reparenting of shell jobs.
	for _, p := range processes {
		if p.session == t.cmd.Process.Pid {
			groups[p.group] = true
		}
	}
	return groups, nil
}

func (t *terminal) stop() error {
	t.stopOnce.Do(func() {
		groups, inspectErr := t.groups()
		signal := func(sig syscall.Signal) {
			for group := range groups {
				if group <= 1 || group == syscall.Getpgrp() {
					t.stopErr = errors.Join(t.stopErr, errors.New("unsafe terminal process group"))
					continue
				}
				if err := syscall.Kill(-group, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
					t.stopErr = errors.Join(t.stopErr, err)
				}
			}
		}
		signal(syscall.SIGTERM)
		time.Sleep(200 * time.Millisecond)
		signal(syscall.SIGKILL)
		select {
		case <-t.waited:
		case <-time.After(2 * time.Second):
			t.stopErr = errors.Join(t.stopErr, errors.New("terminal process was not reaped"))
		}
		if inspectErr != nil {
			t.stopErr = errors.Join(t.stopErr, inspectErr)
			return
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			processes, err := processTable()
			if err != nil {
				t.stopErr = errors.Join(t.stopErr, err)
				return
			}
			live := false
			for _, p := range processes {
				if (groups[p.group] || p.session == t.cmd.Process.Pid) && !p.zombie {
					groups[p.group] = true
					live = true
				}
			}
			if !live {
				return
			}
			signal(syscall.SIGKILL)
			if time.Now().After(deadline) {
				t.stopErr = errors.Join(t.stopErr, errors.New("terminal process group is still running"))
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	return t.stopErr
}

func (t *terminal) close() error {
	t.beginClose()
	t.finishBinding()
	err := t.stop()
	select {
	case <-t.done:
		return errors.Join(err, t.readErr)
	case <-time.After(3 * time.Second):
		return errors.Join(err, errors.New("terminal output did not drain"))
	}
}

func (t *terminal) terminateUnstarted() {
	if t == nil || t.cmd == nil || t.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	t.finishBinding()
	_ = t.cmd.Wait()
	close(t.waited)
	_ = t.file.Close()
	close(t.done)
}
