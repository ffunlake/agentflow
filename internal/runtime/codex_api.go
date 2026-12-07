package runtime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	codexAPICallTimeout = 8 * time.Second
	codexAPIMaxMessage  = 4 * 1024 * 1024
)

type codexAPI struct {
	binary string
	gate   chan struct{}
	closed bool
	nextID int64
	proxy  *codexProxy
}

type CodexEndpoint struct {
	Binary    string `json:"binary"`
	Version   string `json:"version"`
	Directory string `json:"directory"`
	SurfaceID string `json:"surface_id"`
}

func codexEndpointPath(dir, agent string) string {
	return filepath.Join(dir, "codex-api-"+agent+".json")
}

// PrepareCodexAPI records the exact native executable used by the visible TUI.
// The coordinator later uses that same binary to start an owned stdio app-server.
func PrepareCodexAPI(dir, agent, cwd, surface, binary string) error {
	if !filepath.IsAbs(binary) || !filepath.IsAbs(cwd) || strings.TrimSpace(agent) == "" || strings.TrimSpace(surface) == "" || strings.ContainsRune(binary+cwd+agent+surface, '\x00') {
		return errors.New("Codex app-server descriptor requires exact native launch identity")
	}
	realBinary, err := filepath.EvalSymlinks(binary)
	if err != nil || !filepath.IsAbs(realBinary) {
		return errors.New("Codex app-server executable could not be resolved")
	}
	version, err := codexBinaryVersion(realBinary)
	if err != nil {
		return err
	}
	return writePrivateJSON(codexEndpointPath(dir, agent), CodexEndpoint{Binary: realBinary, Version: version, Directory: cwd, SurfaceID: surface}, true)
}

func codexBinaryVersion(binary string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	var output cmuxOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || output.buffer.Len() == 0 || output.buffer.Len() > 4096 || output.truncated || strings.ContainsRune(output.String(), '\x00') {
		return "", errors.New("Codex executable version could not be verified")
	}
	return strings.TrimSpace(output.String()), nil
}

func readCodexEndpoint(dir, agent string) (CodexEndpoint, error) {
	var endpoint CodexEndpoint
	path := codexEndpointPath(dir, agent)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64*1024 {
		return endpoint, errors.New("Codex app-server descriptor missing or not private")
	}
	body, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(body, &endpoint) != nil || !filepath.IsAbs(endpoint.Binary) || !filepath.IsAbs(endpoint.Directory) || endpoint.Version == "" || endpoint.SurfaceID == "" || strings.ContainsRune(endpoint.Binary+endpoint.Version+endpoint.Directory+endpoint.SurfaceID, '\x00') {
		return CodexEndpoint{}, errors.New("Codex app-server descriptor invalid")
	}
	if parsed, err := url.Parse(endpoint.Binary); err != nil || parsed.Scheme != "" {
		return CodexEndpoint{}, errors.New("Codex app-server executable must be a local absolute path")
	}
	return endpoint, nil
}

type codexProxy struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	writeMu  sync.Mutex
	events   chan codexRPCEvent
	done     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
}

type codexRPCEvent struct {
	message codexRPCMessage
	err     error
}

type codexRPCMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *codexRPCError  `json:"error"`
}

type codexRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type codexThreadStatus struct {
	Type        string   `json:"type"`
	ActiveFlags []string `json:"activeFlags,omitempty"`
}

type codexThread struct {
	ID     string            `json:"id"`
	Cwd    string            `json:"cwd"`
	Status codexThreadStatus `json:"status"`
}

type codexUserInput struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type codexQueuedSubmission struct {
	ID                  string `json:"id"`
	ClientUserMessageID string `json:"clientUserMessageId"`
}

type codexThreadItem struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	ClientID string           `json:"clientId,omitempty"`
	Text     string           `json:"text,omitempty"`
	Phase    string           `json:"phase,omitempty"`
	Content  []codexUserInput `json:"content,omitempty"`
}

type codexTurn struct {
	ID     string            `json:"id"`
	Status string            `json:"status"`
	Items  []codexThreadItem `json:"items,omitempty"`
}

type codexThreadItemEntry struct {
	TurnID string          `json:"turnId"`
	Item   codexThreadItem `json:"item"`
}

type codexQueuedSubmissionPage struct {
	Data       []codexQueuedSubmission `json:"data"`
	NextCursor *string                 `json:"nextCursor"`
}

func (p *codexQueuedSubmissionPage) UnmarshalJSON(data []byte) error {
	type page codexQueuedSubmissionPage
	var fields map[string]json.RawMessage
	var decoded page
	if uniqueJSON(data) != nil || json.Unmarshal(data, &fields) != nil || fields["data"] == nil || string(fields["data"]) == "null" || json.Unmarshal(data, &decoded) != nil {
		return errors.New("Codex queue response requires a data array")
	}
	*p = codexQueuedSubmissionPage(decoded)
	return nil
}

type codexTurnPage struct {
	Data            []codexTurn `json:"data"`
	NextCursor      *string     `json:"nextCursor"`
	BackwardsCursor *string     `json:"backwardsCursor"`
}

type codexThreadItemPage struct {
	Data            []codexThreadItemEntry `json:"data"`
	NextCursor      *string                `json:"nextCursor"`
	BackwardsCursor *string                `json:"backwardsCursor"`
}

type codexThreadReadParams struct {
	ThreadID string `json:"threadId"`
}

type codexThreadQueueAddParams struct {
	ThreadID            string           `json:"threadId"`
	ClientUserMessageID string           `json:"clientUserMessageId"`
	Input               []codexUserInput `json:"input"`
}

type codexThreadQueueListParams struct {
	ThreadID string `json:"threadId"`
	Cursor   string `json:"cursor,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type codexThreadQueueStartParams struct {
	ThreadID           string `json:"threadId"`
	QueuedSubmissionID string `json:"queuedSubmissionId"`
}

type codexThreadTurnsListParams struct {
	ThreadID      string `json:"threadId"`
	Cursor        string `json:"cursor,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	SortDirection string `json:"sortDirection,omitempty"`
	ItemsView     string `json:"itemsView,omitempty"`
}

type codexThreadItemsListParams struct {
	ThreadID      string `json:"threadId"`
	TurnID        string `json:"turnId,omitempty"`
	Cursor        string `json:"cursor,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	SortDirection string `json:"sortDirection,omitempty"`
}

func newCodexAPI(ctx context.Context, binary string) (*codexAPI, error) {
	if binary == "" {
		return nil, errors.New("Codex app-server binary is required")
	}
	c := &codexAPI{binary: binary, gate: make(chan struct{}, 1)}
	c.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(ctx, codexAPICallTimeout)
	defer cancel()
	if err := c.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.release()
	if err := c.connectLocked(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *codexAPI) threadRead(ctx context.Context, params codexThreadReadParams) (codexThread, error) {
	var response struct {
		Thread codexThread `json:"thread"`
	}
	err := c.call(ctx, "thread/read", params, &response)
	return response.Thread, err
}

func (c *codexAPI) threadQueueAdd(ctx context.Context, params codexThreadQueueAddParams) (codexQueuedSubmission, error) {
	var response struct {
		QueuedSubmission codexQueuedSubmission `json:"queuedSubmission"`
	}
	err := c.call(ctx, "thread/queue/add", params, &response)
	return response.QueuedSubmission, err
}

func (c *codexAPI) threadQueueList(ctx context.Context, params codexThreadQueueListParams) (codexQueuedSubmissionPage, error) {
	var response codexQueuedSubmissionPage
	err := c.call(ctx, "thread/queue/list", params, &response)
	return response, err
}

func (c *codexAPI) threadQueueStart(ctx context.Context, params codexThreadQueueStartParams) (codexTurn, error) {
	var response struct {
		Turn codexTurn `json:"turn"`
	}
	err := c.call(ctx, "thread/queue/start", params, &response)
	return response.Turn, err
}

func (c *codexAPI) threadTurnsList(ctx context.Context, params codexThreadTurnsListParams) (codexTurnPage, error) {
	var response codexTurnPage
	err := c.call(ctx, "thread/turns/list", params, &response)
	return response, err
}

func (c *codexAPI) threadItemsList(ctx context.Context, params codexThreadItemsListParams) (codexThreadItemPage, error) {
	var response codexThreadItemPage
	err := c.call(ctx, "thread/items/list", params, &response)
	return response, err
}

func (c *codexAPI) call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, codexAPICallTimeout)
	defer cancel()
	if err := c.acquire(ctx); err != nil {
		return fmt.Errorf("Codex app-server %s: timed out or canceled", method)
	}
	defer c.release()
	if c.closed {
		return errors.New("Codex app-server client is closed")
	}
	if c.proxy == nil {
		if err := c.connectLocked(ctx); err != nil {
			return err
		}
	}
	id := c.newIDLocked()
	fatal, err := c.exchange(ctx, c.proxy, id, method, params, result)
	if fatal {
		c.disconnectLocked(c.proxy)
	}
	return err
}

func (c *codexAPI) connectLocked(ctx context.Context) error {
	proxy, err := startCodexProxy(c.binary)
	if err != nil {
		return errors.New("Codex app-server failed to start")
	}
	id := c.newIDLocked()
	params := struct {
		ClientInfo struct {
			Name    string `json:"name"`
			Title   string `json:"title"`
			Version string `json:"version"`
		} `json:"clientInfo"`
		Capabilities struct {
			ExperimentalAPI bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}{}
	params.ClientInfo.Name = "agentflow"
	params.ClientInfo.Title = "AgentFlow"
	params.ClientInfo.Version = "0.0.0-dev"
	params.Capabilities.ExperimentalAPI = true
	if _, err := c.exchange(ctx, proxy, id, "initialize", params, &struct{}{}); err != nil {
		proxy.terminate()
		return errors.New("Codex app-server initialization failed")
	}
	if err := proxy.write(ctx, struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}{Method: "initialized", Params: map[string]any{}}); err != nil {
		proxy.terminate()
		return errors.New("Codex app-server initialization failed")
	}
	c.proxy = proxy
	return nil
}

func (c *codexAPI) exchange(ctx context.Context, proxy *codexProxy, id int64, method string, params, result any) (bool, error) {
	request := struct {
		Method string `json:"method"`
		ID     int64  `json:"id"`
		Params any    `json:"params"`
	}{Method: method, ID: id, Params: params}
	if err := proxy.write(ctx, request); err != nil {
		if ctx.Err() != nil {
			return true, fmt.Errorf("Codex app-server %s: timed out or canceled", method)
		}
		return true, fmt.Errorf("Codex app-server %s: connection failed or timed out", method)
	}
	for {
		select {
		case <-ctx.Done():
			return true, fmt.Errorf("Codex app-server %s: timed out or canceled", method)
		case event, ok := <-proxy.events:
			if !ok {
				if ctx.Err() != nil {
					return true, fmt.Errorf("Codex app-server %s: timed out or canceled", method)
				}
				return true, fmt.Errorf("Codex app-server %s: connection closed", method)
			}
			if event.err != nil {
				if ctx.Err() != nil {
					return true, fmt.Errorf("Codex app-server %s: timed out or canceled", method)
				}
				return true, fmt.Errorf("Codex app-server %s: invalid or oversized response", method)
			}
			message := event.message
			if message.Method != "" && hasCodexRPCID(message.ID) {
				response := struct {
					ID    json.RawMessage `json:"id"`
					Error codexRPCError   `json:"error"`
				}{ID: message.ID, Error: codexRPCError{Code: -32601, Message: "Client does not handle server requests"}}
				if err := proxy.write(ctx, response); err != nil {
					return true, fmt.Errorf("Codex app-server %s: connection failed or timed out", method)
				}
				continue
			}
			if message.Method != "" || !codexRPCIDMatches(message.ID, id) {
				continue
			}
			if message.Error != nil {
				return false, fmt.Errorf("Codex app-server %s: request failed (code %d)", method, message.Error.Code)
			}
			if len(message.Result) == 0 || json.Unmarshal(message.Result, result) != nil {
				return true, fmt.Errorf("Codex app-server %s: invalid or oversized response", method)
			}
			return false, nil
		}
	}
}

func (c *codexAPI) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.gate:
		return nil
	}
}

func (c *codexAPI) release() { c.gate <- struct{}{} }

func (c *codexAPI) newIDLocked() int64 {
	c.nextID++
	return c.nextID
}

func (c *codexAPI) disconnectLocked(proxy *codexProxy) {
	if c.proxy == proxy {
		c.proxy = nil
	}
	proxy.terminate()
}

func (c *codexAPI) Close() error {
	<-c.gate
	defer c.release()
	if c.closed {
		return nil
	}
	c.closed = true
	proxy := c.proxy
	c.proxy = nil
	if proxy != nil {
		proxy.terminate()
		<-proxy.done
	}
	return nil
}

func startCodexProxy(binary string) (*codexProxy, error) {
	cmd := exec.Command(binary, "app-server", "--stdio")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	proxy := &codexProxy{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan codexRPCEvent, 16),
		done:   make(chan struct{}),
		stop:   make(chan struct{}),
	}
	go proxy.read(stdout)
	return proxy, nil
}

func (p *codexProxy) read(stdout io.ReadCloser) {
	defer close(p.done)
	defer close(p.events)
	defer stdout.Close()
	defer p.cmd.Wait()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), codexAPIMaxMessage)
	for scanner.Scan() {
		var message codexRPCMessage
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			p.emit(codexRPCEvent{err: errors.New("invalid response")})
			p.terminate()
			return
		}
		if message.Method != "" {
			if hasCodexRPCID(message.ID) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				_ = p.write(ctx, struct {
					ID    json.RawMessage `json:"id"`
					Error codexRPCError   `json:"error"`
				}{ID: message.ID, Error: codexRPCError{Code: -32601, Message: "AgentFlow does not answer Codex interactive requests"}})
				cancel()
			}
			continue
		}
		if !p.emit(codexRPCEvent{message: message}) {
			return
		}
	}
	if scanner.Err() != nil {
		p.emit(codexRPCEvent{err: errors.New("invalid or oversized response")})
		p.terminate()
	}
}

func (p *codexProxy) emit(event codexRPCEvent) bool {
	select {
	case <-p.stop:
		return false
	case p.events <- event:
		return true
	}
}

func (p *codexProxy) write(ctx context.Context, value any) error {
	data, err := json.Marshal(value)
	if err != nil || len(data)+1 > codexAPIMaxMessage {
		return errors.New("invalid request")
	}
	data = append(data, '\n')
	done := make(chan error, 1)
	go func() {
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		_, err := io.Copy(p.stdin, bytes.NewReader(data))
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		p.terminate()
		return ctx.Err()
	case <-p.stop:
		return errors.New("proxy stopped")
	}
}

func (p *codexProxy) terminate() {
	p.stopOnce.Do(func() {
		close(p.stop)
		_ = p.stdin.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
	})
}

func hasCodexRPCID(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func codexRPCIDMatches(raw json.RawMessage, expected int64) bool {
	if !hasCodexRPCID(raw) {
		return false
	}
	var actual int64
	return json.Unmarshal(raw, &actual) == nil && actual == expected
}
