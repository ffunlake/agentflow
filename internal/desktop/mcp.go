package desktop

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type coordinationIdentity struct {
	WorkspaceID string
	RoleID      string
	TerminalID  string
	SessionID   string
	Token       string
	Terminal    *terminal
	ctx         context.Context
	cancel      context.CancelFunc
}

type coordinationService struct {
	store      *workspaceStore
	writer     *jsonWriter
	ctx        context.Context
	cancel     context.CancelFunc
	listener   net.Listener
	server     *http.Server
	endpoint   string
	mu         sync.Mutex
	identities map[string]*coordinationIdentity
	byTerminal map[string]string
	input      map[string]*terminalInputState
	wg         sync.WaitGroup
}

type terminalInputState struct {
	guarded        bool
	manualPending  bool
	seenBusy       bool
	busyTask       string
	watching       bool
	queryTail      string
	focusReports   bool
	mouseAny       bool
	mouseSGR       bool
	mousePixel     bool
	pendingQueries map[string][]time.Time
}

func newCoordinationService(parent context.Context, store *workspaceStore, writer *jsonWriter) (*coordinationService, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &coordinationService{store: store, writer: writer, ctx: ctx, cancel: cancel, listener: listener,
		endpoint:   "http://127.0.0.1:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port),
		identities: map[string]*coordinationIdentity{}, byTerminal: map[string]string{}, input: map[string]*terminalInputState{}}
	s.server = &http.Server{Handler: http.HandlerFunc(s.serveMCP), ReadHeaderTimeout: 2 * time.Second, MaxHeaderBytes: 16 << 10}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = writer.send(event{"host.error", map[string]string{"detail": "coordination MCP server stopped"}})
		}
	}()
	return s, nil
}

func (s *coordinationService) close() error {
	s.cancel()
	_ = s.server.Close()
	s.mu.Lock()
	ids := make([]string, 0, len(s.identities))
	for _, identity := range s.identities {
		if identity == nil {
			continue
		}
		ids = append(ids, identity.TerminalID)
		if identity.cancel != nil {
			identity.cancel()
		}
	}
	s.identities = map[string]*coordinationIdentity{}
	s.byTerminal = map[string]string{}
	s.mu.Unlock()
	for _, id := range ids {
		_ = s.store.interruptTerminal(id, false)
	}
	s.wg.Wait()
	return nil
}

func (s *coordinationService) register(workspaceID, roleID, terminalID string) (string, string, error) {
	if workspaceID == "" || roleID == "" || terminalID == "" {
		return "", "", errors.New("coordination identity is incomplete")
	}
	token := uuid.NewString() + uuid.NewString()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.byTerminal[terminalID]; exists {
		return "", "", errors.New("terminal already has a coordination credential")
	}
	identityCtx, identityCancel := context.WithCancel(s.ctx)
	s.identities[token] = &coordinationIdentity{WorkspaceID: workspaceID, RoleID: roleID, TerminalID: terminalID, Token: token, ctx: identityCtx, cancel: identityCancel}
	s.byTerminal[terminalID] = token
	s.input[terminalID] = &terminalInputState{pendingQueries: map[string][]time.Time{}}
	return token, s.endpoint + "/mcp/" + token, nil
}

func (s *coordinationService) bind(token string, t *terminal, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	identity := s.identities[token]
	if identity == nil || identity.TerminalID != t.id || t.openCode == nil || t.openCode.sessionID != sessionID || sessionID == "" {
		return errors.New("coordination session binding mismatch")
	}
	identity.SessionID, identity.Terminal = sessionID, t
	return nil
}

func (s *coordinationService) identity(token string) (coordinationIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	identity := s.identities[token]
	if identity == nil || identity.SessionID == "" || identity.Terminal == nil || identity.Terminal.exited() {
		return coordinationIdentity{}, errors.New("coordination terminal is not bound")
	}
	return *identity, nil
}

func (s *coordinationService) registeredIdentity(token string) (coordinationIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	identity := s.identities[token]
	if identity == nil {
		return coordinationIdentity{}, errors.New("coordination token is not registered")
	}
	return *identity, nil
}

func (s *coordinationService) revokeTerminal(terminalID string, explicit bool) {
	s.mu.Lock()
	if token := s.byTerminal[terminalID]; token != "" {
		if identity := s.identities[token]; identity != nil && identity.cancel != nil {
			identity.cancel()
		}
		delete(s.identities, token)
		delete(s.byTerminal, terminalID)
	}
	s.mu.Unlock()
	_ = s.store.interruptTerminal(terminalID, explicit)
}

func (s *coordinationService) trackTerminal(terminalID string) {
	s.mu.Lock()
	if s.input[terminalID] == nil {
		s.input[terminalID] = &terminalInputState{pendingQueries: map[string][]time.Time{}}
	}
	s.mu.Unlock()
}

func (s *coordinationService) forgetTerminal(terminalID string) {
	s.mu.Lock()
	delete(s.input, terminalID)
	s.mu.Unlock()
}

func (s *coordinationService) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/mcp/") {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.TrimPrefix(r.URL.Path, "/mcp/")
	if token == "" || strings.Contains(token, "/") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	scheme, supplied, bearer := strings.Cut(r.Header.Get("Authorization"), " ")
	if !bearer || scheme != "Bearer" || !constantTokenEqual(token, strings.TrimSpace(supplied)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	identity, err := s.registeredIdentity(token)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLine)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 || !json.Valid(body) {
		http.Error(w, "invalid JSON-RPC request", http.StatusBadRequest)
		return
	}
	var req mcpRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		http.Error(w, "invalid JSON-RPC request", http.StatusBadRequest)
		return
	}
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if req.Method == "tools/call" {
		identity, err = s.identity(token)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	callCtx, cancel := context.WithCancel(r.Context())
	stopCancel := func() bool { return false }
	if identity.ctx != nil {
		stopCancel = context.AfterFunc(identity.ctx, cancel)
	}
	defer func() { stopCancel(); cancel() }()
	result, rpcErr := s.handleMCP(callCtx, identity, req)
	response := mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
	if rpcErr != nil {
		response.Result = nil
		response.Error = &mcpError{Code: -32603, Message: rpcErr.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("MCP-Protocol-Version", "2025-03-26")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *mcpError `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolResult struct {
	Content []map[string]string `json:"content"`
	IsError bool                `json:"isError,omitempty"`
}

func (s *coordinationService) handleMCP(ctx context.Context, identity coordinationIdentity, req mcpRequest) (any, error) {
	switch req.Method {
	case "initialize":
		return map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{"listChanged": false}}, "serverInfo": map[string]string{"name": "agentflow-desktop", "version": "1"}}, nil
	case "tools/list":
		return s.tools(identity)
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      json.RawMessage `json:"_meta"`
		}
		if err := decode(req.Params, &call); err != nil || call.Name == "" || !validMCPMeta(call.Meta) {
			return nil, errors.New("invalid tool call")
		}
		if call.Name == "agentflow_context" && len(call.Arguments) == 0 {
			call.Arguments = json.RawMessage(`{}`)
		}
		value, err := s.callTool(ctx, identity, call.Name, call.Arguments)
		if err != nil {
			return mcpToolResult{Content: []map[string]string{{"type": "text", "text": err.Error()}}, IsError: true}, nil
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return mcpToolResult{Content: []map[string]string{{"type": "text", "text": string(data)}}}, nil
	default:
		return nil, fmt.Errorf("unsupported MCP method %q", req.Method)
	}
}

func validMCPMeta(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var value map[string]json.RawMessage
	return json.Unmarshal(raw, &value) == nil && value != nil
}

func (s *coordinationService) tools(identity coordinationIdentity) (map[string]any, error) {
	view, _, err := s.store.coordinationSnapshot(identity.WorkspaceID)
	if err != nil {
		return nil, err
	}
	roleIndex, ok := roleByID(view.Workspace, identity.RoleID)
	if !ok {
		return nil, errors.New("role was removed from workspace")
	}
	role := view.Workspace.Roles[roleIndex]
	tools := []any{map[string]any{"name": "agentflow_context", "description": "Read current roles, workflow capability, task state and saved worker reports for this AgentFlow workspace. This tool never reads project files.", "inputSchema": emptyToolSchema()}}
	if role.Kind == "main" && role.Tool == "opencode" && view.Workspace.Workflow.Preset != nil && view.Workspace.Workflow.Preset.Type == "lead_routed" {
		tools = append(tools, map[string]any{"name": "agentflow_dispatch", "description": "Assign one scoped task to an existing OpenCode worker in this workspace. Always call agentflow_context first. Only report success when this tool confirms submission.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"requestId": map[string]string{"type": "string"}, "roleId": map[string]string{"type": "string"}, "task": map[string]string{"type": "string"}, "acceptance": map[string]any{"type": "array", "items": map[string]string{"type": "string"}}}, "required": []string{"requestId", "roleId", "task", "acceptance"}, "additionalProperties": false}})
	}
	if role.Kind == "worker" && role.Tool == "opencode" && view.Workspace.Workflow.Preset != nil && view.Workspace.Workflow.Preset.Type == "lead_routed" {
		tools = append(tools, map[string]any{"name": "agentflow_report", "description": "Submit the final outcome for the exact AgentFlow dispatch assigned to this worker. Do not use for other tasks.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"dispatchId": map[string]string{"type": "string"}, "outcome": map[string]any{"type": "string", "enum": []string{"succeeded", "failed"}}, "summary": map[string]string{"type": "string"}, "evidence": map[string]any{"type": "array", "items": map[string]string{"type": "string"}}}, "required": []string{"dispatchId", "outcome", "summary", "evidence"}, "additionalProperties": false}})
	}
	return map[string]any{"tools": tools}, nil
}

func emptyToolSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
}

func (s *coordinationService) callTool(ctx context.Context, identity coordinationIdentity, name string, raw json.RawMessage) (any, error) {
	switch name {
	case "agentflow_context":
		if len(raw) != 0 && string(raw) != "{}" {
			return nil, errors.New("agentflow_context accepts no arguments")
		}
		return s.contextTool(ctx, identity)
	case "agentflow_dispatch":
		var args dispatchToolArgs
		if err := decode(raw, &args); err != nil || validateCoordinationInput(args.RequestID, args.RoleID, args.Task, args.Acceptance) != nil {
			return nil, errors.New("invalid dispatch arguments")
		}
		return s.dispatchTool(ctx, identity, args)
	case "agentflow_report":
		var args reportToolArgs
		if err := decode(raw, &args); err != nil || args.DispatchID == "" || (args.Outcome != "succeeded" && args.Outcome != "failed") || strings.TrimSpace(args.Summary) == "" || len(args.Summary) > 16*1024 || len(args.Evidence) > 32 {
			return nil, errors.New("invalid report arguments")
		}
		for _, evidence := range args.Evidence {
			if strings.TrimSpace(evidence) == "" || len(evidence) > 2048 {
				return nil, errors.New("invalid report evidence")
			}
		}
		return s.reportTool(ctx, identity, args)
	default:
		return nil, errors.New("tool is not available to this role")
	}
}

type dispatchToolArgs struct {
	RequestID  string   `json:"requestId"`
	RoleID     string   `json:"roleId"`
	Task       string   `json:"task"`
	Acceptance []string `json:"acceptance"`
}

type reportToolArgs struct {
	DispatchID string   `json:"dispatchId"`
	Outcome    string   `json:"outcome"`
	Summary    string   `json:"summary"`
	Evidence   []string `json:"evidence"`
}

func (s *coordinationService) tokenForTerminal(terminalID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byTerminal[terminalID]
}

func constantTokenEqual(expected, supplied string) bool {
	return len(expected) == len(supplied) && subtle.ConstantTimeCompare([]byte(expected), []byte(supplied)) == 1
}
