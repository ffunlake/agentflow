//go:build darwin || linux

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type openCodeRoundTrip func(*http.Request) (*http.Response, error)

func (f openCodeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenCodeNoReplyCreateAndExactResume(t *testing.T) {
	directory := t.TempDir()
	p := openParams{RoleID: "role-1", Cwd: directory, Tool: "opencode", Model: "local/test", InitialPrompt: "Role prompt", TaskRules: "Always report evidence", MCPURL: "http://127.0.0.1:43210/mcp/token", MCPToken: "token"}
	c, args, env, err := prepareOpenCode(p, 43123, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	if !containsArgs(args, "--agent", c.agent) || !containsArgs(args, "--model", "local/test") {
		t.Fatalf("OpenCode argv: %v", args)
	}
	var configJSON string
	for _, entry := range env {
		if strings.HasPrefix(entry, "OPENCODE_CONFIG_CONTENT=") {
			configJSON = strings.TrimPrefix(entry, "OPENCODE_CONFIG_CONTENT=")
		}
	}
	var config struct {
		Agent map[string]struct {
			Mode   string `json:"mode"`
			Prompt string `json:"prompt"`
		} `json:"agent"`
		MCP map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			OAuth   *bool             `json:"oauth"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		t.Fatal(err)
	}
	if config.Agent[c.agent].Mode != "primary" || config.Agent[c.agent].Prompt != "Role prompt\n\nTask rules:\nAlways report evidence" {
		t.Fatalf("native agent configuration: %#v", config.Agent)
	}
	if config.MCP["agentflow"].Type != "remote" || config.MCP["agentflow"].URL != p.MCPURL || config.MCP["agentflow"].OAuth == nil || *config.MCP["agentflow"].OAuth || config.MCP["agentflow"].Headers["Authorization"] != "Bearer token" {
		t.Fatalf("private AgentFlow MCP configuration: %#v", config.MCP)
	}
	created, markers, selected := 0, 0, 0
	c.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if u, pass, ok := r.BasicAuth(); !ok || u != "opencode" || pass != "test-secret" {
			t.Fatalf("missing loopback API auth")
		}
		if r.URL.Query().Get("directory") != directory {
			t.Fatalf("wrong project directory: %q", r.URL.Query().Get("directory"))
		}
		status, body := http.StatusOK, "{}"
		switch {
		case r.Method == "GET" && r.URL.Path == "/global/health":
			body = `{"healthy":true}`
		case r.Method == "POST" && r.URL.Path == "/session":
			created++
			body = `{"id":"ses_stub","directory":` + mustJSON(directory) + `,"title":"AgentFlow main"}`
		case r.Method == "POST" && r.URL.Path == "/session/ses_stub/message":
			markers++
			var marker struct {
				MessageID string `json:"messageID"`
				NoReply   bool   `json:"noReply"`
				Parts     []struct {
					Text string `json:"text"`
				} `json:"parts"`
			}
			if err := json.NewDecoder(r.Body).Decode(&marker); err != nil || !marker.NoReply || len(marker.Parts) != 1 || !strings.Contains(marker.Parts[0].Text, "no task is assigned") {
				t.Fatalf("marker was not inert/noReply: %+v %v", marker, err)
			}
			status, body = http.StatusNoContent, ""
		case r.Method == "GET" && r.URL.Path == "/session/ses_stub":
			body = `{"id":"ses_stub","directory":` + mustJSON(directory) + `,"title":"AgentFlow main"}`
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/session/ses_stub/message/"):
			messageID := strings.TrimPrefix(r.URL.Path, "/session/ses_stub/message/")
			body = `{"info":{"id":` + mustJSON(messageID) + `,"sessionID":"ses_stub","role":"user"},"parts":[{"type":"text","text":` + mustJSON(openCodeMarker("AgentFlow main", "ses_stub")) + `}]}`
		case r.Method == "POST" && r.URL.Path == "/tui/select-session":
			selected++
			var selection map[string]string
			_ = json.NewDecoder(r.Body).Decode(&selection)
			if selection["sessionID"] != "ses_stub" {
				t.Fatalf("selected session mismatch: %v", selection)
			}
			body = `true`
		default:
			t.Fatalf("unexpected OpenCode request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})
	id, markerText, err := c.bind(t.Context(), "main")
	if err != nil || id != "ses_stub" || markerText != openCodeMarker("AgentFlow main", "ses_stub") {
		t.Fatalf("new session binding: %q %q %v", id, markerText, err)
	}
	resumed := *c
	if got, marker, err := resumed.bind(t.Context(), "main"); err != nil || got != "ses_stub" || marker != markerText {
		t.Fatalf("exact session resume: %q %q %v", got, marker, err)
	}
	if created != 1 || markers != 1 || selected != 2 {
		t.Fatalf("unexpected provider operations: create=%d marker=%d select=%d", created, markers, selected)
	}
}

func TestOpenCodeSessionStatusMissingRequiresExactSession(t *testing.T) {
	directory := t.TempDir()
	for _, test := range []struct {
		name       string
		session    string
		status     int
		want       string
		wantErr    bool
		wantLookup bool
	}{
		{name: "idle after exact lookup", session: `{"id":"ses_bound","directory":` + mustJSON(directory) + `}`, status: http.StatusOK, want: "idle", wantLookup: true},
		{name: "session missing", status: http.StatusNotFound, wantErr: true, wantLookup: true},
		{name: "session id mismatch", session: `{"id":"ses_other","directory":` + mustJSON(directory) + `}`, status: http.StatusOK, wantErr: true, wantLookup: true},
		{name: "directory mismatch", session: `{"id":"ses_bound","directory":"/other"}`, status: http.StatusOK, wantErr: true, wantLookup: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &openCodeClient{base: "http://opencode.test", directory: directory, sessionID: "ses_bound"}
			lookups := 0
			client.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/session/status":
					return fakeOpenCodeResponse(r, http.StatusOK, `{}`), nil
				case "/session/ses_bound":
					lookups++
					return fakeOpenCodeResponse(r, test.status, test.session), nil
				default:
					t.Fatalf("unexpected OpenCode request: %s %s", r.Method, r.URL)
					return nil, errors.New("unexpected request")
				}
			})
			got, err := client.sessionStatus(t.Context(), "ses_bound")
			if (err != nil) != test.wantErr || got != test.want || (lookups > 0) != test.wantLookup {
				t.Fatalf("sessionStatus() = %q, %v; lookups=%d", got, err, lookups)
			}
		})
	}
}

func TestOpenCodeSessionRetryIsBusy(t *testing.T) {
	client := &openCodeClient{base: "http://opencode.test", directory: t.TempDir(), sessionID: "ses_retry"}
	client.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/session/status" {
			t.Fatalf("retry should not be treated idle or trigger lookup: %s %s", r.Method, r.URL)
		}
		return fakeOpenCodeResponse(r, http.StatusOK, `{"ses_retry":{"type":"retry","attempt":1,"message":"retrying","next":1}}`), nil
	})
	got, err := client.sessionStatus(t.Context(), "ses_retry")
	if err != nil || got != "busy" {
		t.Fatalf("retry status = %q, %v; want busy", got, err)
	}
}

func TestOpenCodeMainPromptUsesLiveCoordinationTools(t *testing.T) {
	w := presetWorkspace(t, map[string]any{"type": "lead_routed", "workers": []string{"a"}, "executor": "", "reviewer": "", "approver": "", "maxAttempts": 3})
	w.Roles[0].Tool = "opencode"
	p := openParams{RoleID: "main", Cwd: w.Project, Tool: "opencode", InitialPrompt: "custom prompt", TaskRules: "custom rules", ProviderContext: workspaceCoordinatorContext(w)}
	c, _, env, err := prepareOpenCode(p, 43123, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	var configJSON string
	for _, entry := range env {
		if strings.HasPrefix(entry, "OPENCODE_CONFIG_CONTENT=") {
			configJSON = strings.TrimPrefix(entry, "OPENCODE_CONFIG_CONTENT=")
		}
	}
	var config struct {
		Agent map[string]struct {
			Prompt string `json:"prompt"`
		} `json:"agent"`
	}
	if err := json.Unmarshal([]byte(configJSON), &config); err != nil {
		t.Fatal(err)
	}
	prompt := config.Agent[c.agent].Prompt
	for _, expected := range []string{"custom prompt", "custom rules", "agentflow_context", "agentflow_dispatch"} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("OpenCode main prompt missing %q: %s", expected, prompt)
		}
	}
	if strings.Contains(prompt, `"A"`) || strings.Contains(prompt, "Automatic dispatch is not implemented") {
		t.Fatalf("OpenCode prompt should not freeze role roster or claim dispatch is unavailable: %s", prompt)
	}
}

func TestUnexpectedUserMessageOnlyRejectsUnansweredTurn(t *testing.T) {
	c := &openCodeClient{base: "http://opencode.test", directory: t.TempDir(), sessionID: "ses"}
	var response string
	c.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		response = `[{"info":{"id":"u-old","sessionID":"ses","role":"user"}},{"info":{"id":"a-old","sessionID":"ses","role":"assistant","parentID":"u-old"}},{"info":{"id":"u-current","sessionID":"ses","role":"user"}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header), Request: r}, nil
	})
	blocked, err := c.hasUnexpectedUserMessage(t.Context(), "ses", nil)
	if err != nil || !blocked {
		t.Fatalf("unanswered current user turn should block dispatch: blocked=%v err=%v", blocked, err)
	}
	c.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		response = `[{"info":{"id":"u-old","sessionID":"ses","role":"user"}},{"info":{"id":"a-old","sessionID":"ses","role":"assistant","parentID":"u-old"}}]`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header), Request: r}, nil
	})
	blocked, err = c.hasUnexpectedUserMessage(t.Context(), "ses", nil)
	if err != nil || blocked {
		t.Fatalf("completed historical turn should not block dispatch: blocked=%v err=%v", blocked, err)
	}
}

func TestOpenCodeSessionNavigationRetriesUntilVisibleMarker(t *testing.T) {
	selected := 0
	client := &openCodeClient{base: "http://opencode.test", sessionID: "ses_existing"}
	client.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.Path != "/tui/select-session" {
			t.Fatalf("retry must only navigate the existing session: %s %s", r.Method, r.URL)
		}
		var body struct {
			SessionID string `json:"sessionID"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SessionID != client.sessionID {
			t.Fatalf("wrong session selected: %+v %v", body, err)
		}
		selected++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("true")), Header: make(http.Header), Request: r}, nil
	})
	term := &terminal{outputChanged: make(chan struct{}), done: make(chan struct{})}
	go func() {
		time.Sleep(2100 * time.Millisecond)
		term.recordOutput(openCodeVisibleMarker(client.sessionID))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := term.waitForOpenCodeSession(ctx, client, client.sessionID); err != nil {
		t.Fatal(err)
	}
	if selected < 2 {
		t.Fatalf("session selection was not retried until visible: attempts=%d", selected)
	}
}

func containsArgs(args []string, key, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == key && args[i+1] == value {
			return true
		}
	}
	return false
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
