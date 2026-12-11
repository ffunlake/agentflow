package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMCPInitializationAndToolDiscoveryBeforeSessionBind(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	store, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := store.create("mcp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token := "pending-test-token"
	service := &coordinationService{store: store, identities: map[string]*coordinationIdentity{
		token: {WorkspaceID: workspace.Workspace.ID, RoleID: workspace.Workspace.Roles[0].ID, TerminalID: "terminal-pending", Token: token},
	}, byTerminal: map[string]string{"terminal-pending": token}}
	path := "/mcp/" + token
	postWithToken := func(body, bearerToken string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		service.serveMCP(recorder, req)
		return recorder
	}
	post := func(body string) *httptest.ResponseRecorder { return postWithToken(body, token) }
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"progressToken":2}}}`,
	} {
		resp := post(body)
		if resp.Code != http.StatusOK && resp.Code != http.StatusAccepted {
			t.Fatalf("pending-session MCP handshake failed (%d): %s", resp.Code, resp.Body.String())
		}
	}
	call := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agentflow_context","arguments":{}}}`)
	if call.Code != http.StatusUnauthorized {
		t.Fatalf("tool call before exact session bind should be rejected, got %d: %s", call.Code, call.Body.String())
	}
	var decoded struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(post(`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{}}`).Body.String()), &decoded); err != nil {
		t.Fatalf("tools/list response is not JSON: %v", err)
	}
	if len(decoded.Result.Tools) != 2 || decoded.Result.Tools[0].Name != "agentflow_context" || decoded.Result.Tools[1].Name != "agentflow_dispatch" {
		t.Fatalf("pending session should expose workspace tools before binding: %+v", decoded.Result.Tools)
	}
	if response := postWithToken(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agentflow_context","arguments":{},"_meta":{"progressToken":5}}}`, "wrong-token"); response.Code != http.StatusUnauthorized {
		t.Fatalf("invalid bearer token accepted: %d", response.Code)
	}
	client := &openCodeClient{sessionID: "ses_pending"}
	terminal := &terminal{id: "terminal-pending", openCode: client, waited: make(chan struct{})}
	if err := service.bind(token, terminal, client.sessionID); err != nil {
		t.Fatal(err)
	}
	var contextResponse struct {
		Error  *mcpError `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	response := post(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agentflow_context","_meta":{"progressToken":6}}}`)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &contextResponse) != nil || contextResponse.Error != nil || contextResponse.Result.IsError {
		t.Fatalf("standard metadata/missing empty arguments rejected: %d %s", response.Code, response.Body.String())
	}
	response = post(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"agentflow_context","arguments":{"unexpected":true},"_meta":{"progressToken":7}}}`)
	if json.Unmarshal(response.Body.Bytes(), &contextResponse) != nil || contextResponse.Error != nil || !contextResponse.Result.IsError {
		t.Fatalf("tool argument schema was not enforced: %s", response.Body.String())
	}
	response = post(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"agentflow_context","_meta":{"progressToken":8},"businessField":true}}`)
	if json.Unmarshal(response.Body.Bytes(), &contextResponse) != nil || contextResponse.Error == nil {
		t.Fatalf("unknown call envelope business field was silently accepted: %s", response.Body.String())
	}
}

func TestRevokeStopsToolsButRetainsQueryStateUntilTerminalEnds(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	store, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	input := &terminalInputState{pendingQueries: map[string][]time.Time{"cpr": {time.Now().Add(time.Second)}}}
	service := &coordinationService{store: store, ctx: ctx, identities: map[string]*coordinationIdentity{}, byTerminal: map[string]string{"t": "secret"}, input: map[string]*terminalInputState{"t": input}}
	identityCtx, identityCancel := context.WithCancel(ctx)
	service.identities["secret"] = &coordinationIdentity{TerminalID: "t", SessionID: "ses", Token: "secret", ctx: identityCtx, cancel: identityCancel}
	service.revokeTerminal("t", true) // close intent happens before waiting for PTY cleanup.
	defer cancel()
	if identityCtx.Err() == nil {
		t.Fatal("in-flight MCP request was not cancelled")
	}
	if _, err := service.identity("secret"); err == nil {
		t.Fatal("revoked MCP token remained usable")
	}
	if service.input["t"] != input {
		t.Fatal("query response state was discarded before PTY cleanup")
	}
}

func TestReportCommitRequiresCurrentExactTerminalSession(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	store, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.create("report", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	view.Workspace.Roles = append(view.Workspace.Roles, Role{ID: "worker", Kind: "worker", Name: "Worker", Tool: "opencode"})
	view, err = store.save(view.Workspace, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	caller := coordinationIdentity{WorkspaceID: view.Workspace.ID, RoleID: "worker", TerminalID: "worker-terminal", SessionID: "ses_current", Token: "worker-token", Terminal: &terminal{id: "worker-terminal"}, ctx: ctx}
	service := &coordinationService{store: store, identities: map[string]*coordinationIdentity{"worker-token": {WorkspaceID: view.Workspace.ID, RoleID: "worker", TerminalID: "worker-terminal", SessionID: "ses_old", Token: "worker-token", Terminal: caller.Terminal, ctx: ctx}}}
	_, err = service.reportTool(ctx, caller, reportToolArgs{DispatchID: "dispatch", Outcome: "succeeded", Summary: "done"})
	if err == nil || err.Error() != "COORDINATION_SESSION_REVOKED" {
		t.Fatalf("stale session report was not rejected at commit: %v", err)
	}
}
