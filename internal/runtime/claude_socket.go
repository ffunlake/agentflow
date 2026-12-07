package runtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ClaudeLaunch is private, per-seat launch identity. Token and socket are emitted
// by Claude's SessionStart hook into ClaudeEndpoint, never public diagnostics.
type ClaudeLaunch struct {
	SessionID string `json:"session_id"`
	Directory string `json:"directory"`
	SurfaceID string `json:"surface_id"`
}

type ClaudeEndpoint struct {
	ClaudeLaunch
	Socket         string `json:"socket"`
	Token          string `json:"token"`
	Transcript     string `json:"transcript"`
	Busy           bool   `json:"busy"`
	Closed         bool   `json:"closed"`
	CurrentMessage string `json:"current_message,omitempty"`
}

func claudePath(dir, agent, kind string) string {
	return filepath.Join(dir, "claude-"+kind+"-"+agent+".json")
}

// Hooks run in separate processes. Serialize their read/modify/write operations
// with submission so a late hook cannot overwrite a newer endpoint or receipt.
func lockClaudeSeat(ctx context.Context, dir, agent string) (func(), error) {
	path := claudePath(dir, agent, "lock")
	if err := privateParent(path); err != nil {
		return nil, errors.New("Claude seat directory is not private")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, errors.New("Claude seat lock unavailable")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		_ = f.Close()
		return nil, errors.New("Claude seat lock is not private")
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			_ = f.Close()
			return nil, errors.New("Claude seat lock failed")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func readClaudeJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4*1024*1024 {
		return errors.New("Claude private receipt missing or invalid")
	}
	body, err := os.ReadFile(path)
	if err != nil || uniqueJSON(body) != nil {
		return errors.New("Claude private receipt unreadable or ambiguous")
	}
	if json.Unmarshal(body, value) != nil {
		return errors.New("Claude private receipt invalid")
	}
	return nil
}

func newClaudeUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// PrepareClaudeSocket uses explicit per-launch hooks. Bare/safe mode would turn
// those hooks (and bare's inbox) off, so managed visible Claude uses normal auth
// with user/project settings discovery disabled. Headless defaults are unchanged.
func PrepareClaudeSocket(dir, agent, cwd, surface, binary, snapshot string, command Command) (Command, error) {
	launch := ClaudeLaunch{SessionID: newClaudeUUID(), Directory: cwd, SurfaceID: surface}
	if !filepath.IsAbs(binary) || !filepath.IsAbs(snapshot) || surface == "" {
		return command, errors.New("Claude socket launch identity invalid")
	}
	if err := writePrivateJSON(claudePath(dir, agent, "launch"), launch, true); err != nil {
		return command, err
	}
	hooks := map[string]any{}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop", "StopFailure", "SessionEnd"} {
		hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": binary, "args": []string{"_claude-hook", "--snapshot", snapshot, "--agent", agent}, "timeout": 10}}}}
	}
	settings := map[string]any{"hooks": hooks, "crossSessionInbound": "accept"}
	settingsPath := claudePath(dir, agent, "settings")
	if err := writePrivateJSON(settingsPath, settings, true); err != nil {
		return command, err
	}
	args := []string{}
	for _, arg := range command.Args {
		if arg != "--bare" && arg != "--safe-mode" {
			args = append(args, arg)
		}
	}
	flags := []string{"--session-id", launch.SessionID, "--settings", settingsPath, "--name", "AF-" + agent + "-" + launch.SessionID[:8]}
	index := len(args)
	for i, arg := range args {
		if arg == "--" {
			index = i
			break
		}
	}
	command.Args = append(append(append([]string{}, args[:index]...), flags...), args[index:]...)
	return command, nil
}

func validateClaudeSocket(endpoint ClaudeEndpoint) error {
	if !claudeSessionID(endpoint.SessionID) || endpoint.Closed || !filepath.IsAbs(endpoint.Socket) || endpoint.Token == "" {
		return errors.New("Claude inbox unavailable or session closed")
	}
	info, err := os.Lstat(endpoint.Socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Claude inbox is not a live Unix socket")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		return errors.New("Claude inbox owner differs from current user")
	}
	parent, err := os.Stat(filepath.Dir(endpoint.Socket))
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0022 != 0 {
		return errors.New("Claude inbox directory is not owner-controlled")
	}
	parentStat, ok := parent.Sys().(*syscall.Stat_t)
	if !ok || int(parentStat.Uid) != os.Getuid() {
		return errors.New("Claude inbox directory owner differs")
	}
	return nil
}

func sendClaudeSocket(ctx context.Context, endpoint ClaudeEndpoint, messageID, prompt string) error {
	if err := validateClaudeSocket(endpoint); err != nil {
		return err
	}
	if len(prompt) > 256*1024 {
		return errors.New("Claude prompt exceeds 256 KiB")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", endpoint.Socket)
	if err != nil {
		return errors.New("Claude inbox connection failed")
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	encoder := json.NewEncoder(conn)
	if err := encoder.Encode(map[string]string{"type": "auth", "token": endpoint.Token}); err != nil {
		return errors.New("Claude inbox authentication write failed")
	}
	frame := map[string]any{"type": "user", "msgV": 1, "msg_id": messageID, "uuid": messageID, "session_id": endpoint.SessionID, "priority": "next", "from": "agentflow", "message": map[string]string{"role": "user", "content": prompt}}
	if err := encoder.Encode(frame); err != nil {
		return errors.New("Claude inbox message outcome unknown")
	}
	return nil
}

type ClaudeHookInput struct {
	Event         string `json:"hook_event_name"`
	SessionID     string `json:"session_id"`
	Cwd           string `json:"cwd"`
	Transcript    string `json:"transcript_path"`
	Prompt        string `json:"prompt"`
	LastAssistant string `json:"last_assistant_message"`
	AgentID       string `json:"agent_id"`
	Error         string `json:"error"`
}

// RecordClaudeHook is observational. It never approves a tool, supplies model
// instructions, or changes a provider setting. Only the main session is recorded.
func RecordClaudeHook(dir, agent string, input io.Reader, socket, token string) error {
	body, err := io.ReadAll(io.LimitReader(input, 2*1024*1024+1))
	if err != nil || len(body) > 2*1024*1024 || uniqueJSON(body) != nil {
		return errors.New("Claude hook input invalid or oversized")
	}
	var event ClaudeHookInput
	if json.Unmarshal(body, &event) != nil {
		return errors.New("Claude hook input invalid")
	}
	if event.AgentID != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	unlock, err := lockClaudeSeat(ctx, dir, agent)
	if err != nil {
		return err
	}
	defer unlock()
	var launch ClaudeLaunch
	if err := readClaudeJSON(claudePath(dir, agent, "launch"), &launch); err != nil {
		return err
	}
	if event.SessionID != launch.SessionID || event.Cwd != launch.Directory {
		return errors.New("Claude hook session or cwd differs from frozen launch")
	}
	var endpoint ClaudeEndpoint
	if err := readClaudeJSON(claudePath(dir, agent, "endpoint"), &endpoint); err != nil {
		if event.Event != "SessionStart" {
			return err
		}
		endpoint = ClaudeEndpoint{ClaudeLaunch: launch, Socket: socket, Token: token, Transcript: event.Transcript, Busy: true}
	}
	if endpoint.ClaudeLaunch != launch {
		return errors.New("Claude endpoint differs from launch")
	}
	if socket != "" {
		if endpoint.Socket != "" && endpoint.Socket != socket {
			return errors.New("Claude inbox changed")
		}
		endpoint.Socket = socket
	}
	if token != "" {
		endpoint.Token = token
	}
	if event.Transcript != "" {
		endpoint.Transcript = event.Transcript
	}
	var active claudeCapture
	activeErr := readClaudeJSON(claudePath(dir, agent, "active"), &active)
	validActive := activeErr == nil && active.Seat.Native.SessionID == launch.SessionID && active.Seat.Native.SurfaceID == launch.SurfaceID && active.Seat.AgentID == agent && active.Marker == "AgentFlow dispatch ID: "+active.MessageID+"\n"
	if validActive {
		var capture claudeCapture
		if err := readClaudeJSON(claudeResultPath(dir, active.MessageID), &capture); err != nil {
			return err
		}
		if capture.MessageID != active.MessageID || capture.Seat != active.Seat || capture.NativeID != active.NativeID || capture.Marker != active.Marker {
			return errors.New("Claude active receipt differs from dispatch")
		}
		active = capture
	}
	switch event.Event {
	case "SessionStart":
		endpoint.Busy = true
	case "UserPromptSubmit":
		endpoint.Busy = true
		endpoint.CurrentMessage = ""
		if validActive && !active.Completed && active.Failure == "" && strings.Contains(event.Prompt, active.Marker) {
			endpoint.CurrentMessage = active.MessageID
			active.Received = true
			if err := writePrivateJSON(claudeResultPath(dir, active.MessageID), active, false); err != nil {
				return err
			}
		}
	case "Stop", "StopFailure":
		endpoint.Busy = false
		if validActive && !active.Completed && active.Failure == "" && endpoint.CurrentMessage == active.MessageID {
			capture := active
			if !capture.Received || capture.Seat.Native.SessionID != event.SessionID {
				return errors.New("Claude result was not admitted for this session")
			}
			if event.Event == "StopFailure" {
				capture.Failure = "Claude reported a failed turn"
			} else if strings.TrimSpace(event.LastAssistant) != "" {
				capture.FinalText = event.LastAssistant
				capture.Completed = true
			}
			if err := writePrivateJSON(claudeResultPath(dir, active.MessageID), capture, false); err != nil {
				return err
			}
		}
		endpoint.CurrentMessage = ""
	case "SessionEnd":
		endpoint.Closed = true
		endpoint.Busy = false
	default:
		return errors.New("unsupported Claude hook event")
	}
	return writePrivateJSON(claudePath(dir, agent, "endpoint"), endpoint, false)
}
