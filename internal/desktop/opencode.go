//go:build darwin || linux

package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type openCodeClient struct {
	base, password, directory string
	agent                     string
	model, prompt             string
	sessionID                 string
	transport                 http.RoundTripper
}

type openCodeSession struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
}

type openCodeHTTPError struct{ status int }

func (e *openCodeHTTPError) Error() string {
	return fmt.Sprintf("OpenCode API returned HTTP %d", e.status)
}

func newOpenCodeClient(p openParams) (*openCodeClient, []string, []string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return prepareOpenCode(p, port, rand.Text())
}

func prepareOpenCode(p openParams, port int, password string) (*openCodeClient, []string, []string, error) {
	sum := sha256.Sum256([]byte(p.RoleID))
	agent := "agentflow-" + hex.EncodeToString(sum[:6])
	prompt := strings.TrimSpace(p.InitialPrompt)
	if rules := strings.TrimSpace(p.TaskRules); rules != "" {
		if prompt != "" {
			prompt += "\n\n"
		}
		prompt += "Task rules:\n" + rules
	}
	if context := strings.TrimSpace(p.ProviderContext); context != "" {
		if prompt != "" {
			prompt += "\n\n"
		}
		prompt += "Current AgentFlow workspace context:\n" + context
	}
	configValues := map[string]any{"agent": map[string]any{agent: map[string]string{"mode": "primary", "prompt": prompt}}}
	if p.MCPURL != "" && p.MCPToken != "" {
		configValues["mcp"] = map[string]any{"agentflow": map[string]any{"type": "remote", "url": p.MCPURL,
			"headers": map[string]string{"Authorization": "Bearer " + p.MCPToken}, "oauth": false, "enabled": true}}
	}
	config, err := json.Marshal(configValues)
	if err != nil {
		return nil, nil, nil, err
	}
	args := []string{"--hostname", "127.0.0.1", "--port", strconv.Itoa(port), "--agent", agent}
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	if p.NativeSessionID != "" {
		args = append(args, "--session", p.NativeSessionID)
	}
	client := &openCodeClient{base: "http://127.0.0.1:" + strconv.Itoa(port), password: password, directory: p.Cwd, agent: agent, model: p.Model, prompt: prompt, sessionID: p.NativeSessionID}
	env := []string{"OPENCODE_SERVER_USERNAME=opencode", "OPENCODE_SERVER_PASSWORD=" + password, "OPENCODE_CONFIG_CONTENT=" + string(config)}
	return client, args, env, nil
}

func (c *openCodeClient) call(ctx context.Context, method, path string, body, result any) error {
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+separator+"directory="+url.QueryEscape(c.directory), input)
	if err != nil {
		return errors.New("invalid OpenCode request")
	}
	req.SetBasicAuth("opencode", c.password)
	req.Header.Set("Content-Type", "application/json")
	transport := c.transport
	if transport == nil {
		transport = &http.Transport{Proxy: nil}
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("OpenCode API unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &openCodeHTTPError{status: resp.StatusCode}
	}
	if result == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, result) != nil {
		return errors.New("invalid OpenCode response")
	}
	return nil
}

func (c *openCodeClient) sessionStatus(ctx context.Context, sessionID string) (string, error) {
	if sessionID == "" || sessionID != c.sessionID {
		return "", errors.New("OpenCode session identity mismatch")
	}
	var statuses map[string]struct {
		Type string `json:"type"`
	}
	if err := c.call(ctx, "GET", "/session/status", nil, &statuses); err != nil {
		return "", err
	}
	if statuses == nil {
		return "", errors.New("OpenCode session status is unknown")
	}
	status, ok := statuses[sessionID]
	if !ok {
		var session openCodeSession
		if err := c.call(ctx, "GET", "/session/"+url.PathEscape(sessionID), nil, &session); err != nil {
			return "", err
		}
		if session.ID != sessionID || session.Directory != c.directory {
			return "", errors.New("OpenCode session identity mismatch")
		}
		return "idle", nil
	}
	if status.Type == "retry" {
		return "busy", nil
	}
	if status.Type != "idle" && status.Type != "busy" {
		return "", errors.New("OpenCode session status is unknown")
	}
	return status.Type, nil
}

func (c *openCodeClient) promptAsync(ctx context.Context, sessionID, messageID, text, model string) error {
	if sessionID == "" || sessionID != c.sessionID || !strings.HasPrefix(messageID, "msg_") || text == "" {
		return errors.New("OpenCode prompt identity is invalid")
	}
	body := map[string]any{"messageID": messageID, "agent": c.agent, "parts": []map[string]string{{"type": "text", "text": text}}}
	if model != "" {
		provider, modelID, ok := strings.Cut(model, "/")
		if !ok || provider == "" || modelID == "" {
			return errors.New("OpenCode model must be provider/model")
		}
		body["model"] = map[string]string{"providerID": provider, "modelID": modelID}
	}
	return c.call(ctx, "POST", "/session/"+url.PathEscape(sessionID)+"/prompt_async", body, nil)
}

func (c *openCodeClient) messageExists(ctx context.Context, sessionID, messageID string) (bool, error) {
	var message struct {
		Info struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionID"`
			Role      string `json:"role"`
		} `json:"info"`
	}
	err := c.call(ctx, "GET", "/session/"+url.PathEscape(sessionID)+"/message/"+url.PathEscape(messageID), nil, &message)
	if err != nil {
		var status *openCodeHTTPError
		if errors.As(err, &status) && status.status == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	if message.Info.ID != messageID || message.Info.SessionID != sessionID || message.Info.Role != "user" {
		return false, errors.New("OpenCode message identity mismatch")
	}
	return true, nil
}

func (c *openCodeClient) hasUnexpectedUserMessage(ctx context.Context, sessionID string, allowed map[string]bool) (bool, error) {
	if sessionID == "" || sessionID != c.sessionID {
		return false, errors.New("OpenCode session identity mismatch")
	}
	var messages []struct {
		Info struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionID"`
			Role      string `json:"role"`
			ParentID  string `json:"parentID"`
		} `json:"info"`
	}
	if err := c.call(ctx, "GET", "/session/"+url.PathEscape(sessionID)+"/message?limit=100", nil, &messages); err != nil {
		return false, err
	}
	completed := make(map[string]bool, len(messages))
	for _, message := range messages {
		if message.Info.ID == "" || message.Info.SessionID != sessionID {
			return false, errors.New("OpenCode message history identity mismatch")
		}
		if message.Info.Role == "assistant" && message.Info.ParentID != "" {
			completed[message.Info.ParentID] = true
		}
	}
	for _, message := range messages {
		if message.Info.Role != "user" {
			continue
		}
		if !allowed[message.Info.ID] && !completed[message.Info.ID] {
			return true, nil
		}
	}
	return false, nil
}

func (c *openCodeClient) bind(ctx context.Context, roleName string) (string, string, error) {
	deadline := time.Now().Add(15 * time.Second)
	var last error
	healthy := false
	for time.Now().Before(deadline) {
		var health struct {
			Healthy bool `json:"healthy"`
		}
		last = c.call(ctx, "GET", "/global/health", nil, &health)
		if last == nil && health.Healthy {
			healthy = true
			break
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !healthy {
		if last == nil {
			last = errors.New("health endpoint reported not ready")
		}
		return "", "", fmt.Errorf("OpenCode startup failed: %w", last)
	}
	markerText := ""
	if c.sessionID == "" {
		var created openCodeSession
		if err := c.call(ctx, "POST", "/session", map[string]string{"title": "AgentFlow " + roleName}, &created); err != nil {
			return "", "", err
		}
		if !strings.HasPrefix(created.ID, "ses_") || created.Directory != c.directory {
			return "", "", errors.New("OpenCode session identity mismatch")
		}
		c.sessionID = created.ID
		markerText = openCodeMarker(created.Title, created.ID)
		messageID := openCodeMessageID("navigation:" + created.ID)
		marker := map[string]any{"messageID": messageID, "noReply": true, "parts": []map[string]string{{"type": "text", "text": markerText}}}
		if err := c.call(ctx, "POST", "/session/"+url.PathEscape(created.ID)+"/message", marker, nil); err != nil {
			if verifyErr := c.verifyMarker(ctx, created.ID, markerText); verifyErr != nil {
				return "", markerText, err
			}
		}
	}
	var session openCodeSession
	if err := c.call(ctx, "GET", "/session/"+url.PathEscape(c.sessionID), nil, &session); err != nil {
		return "", markerText, err
	}
	if session.ID != c.sessionID || session.Directory != c.directory {
		return "", markerText, errors.New("OpenCode resume identity mismatch")
	}
	if markerText == "" {
		markerText = openCodeMarker(session.Title, session.ID)
		if err := c.verifyMarker(ctx, session.ID, markerText); err != nil {
			return "", markerText, err
		}
	}
	selectDeadline := time.Now().Add(10 * time.Second)
	var selected bool
	var selectErr error
	for time.Now().Before(selectDeadline) {
		selected, selectErr = c.selectExistingSession(ctx, c.sessionID)
		if selectErr == nil && selected {
			break
		}
		select {
		case <-ctx.Done():
			return "", markerText, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !selected {
		if selectErr != nil {
			return "", markerText, fmt.Errorf("OpenCode TUI session selection failed: %w", selectErr)
		}
		return "", markerText, errors.New("OpenCode TUI refused exact session selection")
	}
	return c.sessionID, markerText, nil
}

func (c *openCodeClient) selectExistingSession(ctx context.Context, sessionID string) (bool, error) {
	if sessionID == "" || sessionID != c.sessionID {
		return false, errors.New("OpenCode session identity mismatch")
	}
	var selected bool
	err := c.call(ctx, "POST", "/tui/select-session", map[string]string{"sessionID": sessionID}, &selected)
	return selected, err
}

func openCodeVisibleMarker(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return "AFVIEW-" + hex.EncodeToString(sum[:6])
}

func openCodeMarker(title, sessionID string) string {
	return title + "\n" + openCodeVisibleMarker(sessionID) + "\nAgentFlow session marker only; no task is assigned."
}

func (c *openCodeClient) verifyMarker(ctx context.Context, sessionID, markerText string) error {
	messageID := openCodeMessageID("navigation:" + sessionID)
	var observed struct {
		Info struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionID"`
			Role      string `json:"role"`
		} `json:"info"`
		Parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := c.call(ctx, "GET", "/session/"+url.PathEscape(sessionID)+"/message/"+url.PathEscape(messageID), nil, &observed); err != nil {
		return err
	}
	if observed.Info.ID != messageID || observed.Info.SessionID != sessionID || observed.Info.Role != "user" {
		return errors.New("OpenCode navigation marker identity mismatch")
	}
	for _, part := range observed.Parts {
		if part.Type == "text" && part.Text == markerText {
			return nil
		}
	}
	return errors.New("OpenCode navigation marker is missing")
}

func openCodeMessageID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "msg_" + hex.EncodeToString(sum[:16])
}
