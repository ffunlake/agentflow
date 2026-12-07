package runtime

import (
	"context"
	"errors"
	"sort"
	"sync"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
	"agentflow/internal/store"
)

type nativeWorkflowAdapter interface {
	ResetAdapter
	SubmitAdapter
	WorkflowResultAdapter
	ResolveSubmission(context.Context, SeatSnapshot, store.Message) (Submission, error)
}

// SessionAdapterRouter delegates each workflow recipient to its provider-native
// adapter. It never falls back to a terminal or cmux message transport.
type SessionAdapterRouter struct {
	byAgent map[string]nativeWorkflowAdapter
	closers []interface{ Close() error }
	once    sync.Once
	err     error
}

func (*SessionAdapterRouter) ManagedSessionAPI() bool { return true }

// NativeWorkflowRecipients validates the provider-native visible workflow and
// returns every non-lead recipient grouped by tool.
func NativeWorkflowRecipients(resolved *config.Resolved) (map[string][]string, error) {
	if resolved == nil || resolved.Workflow == nil {
		return nil, errors.New("native workflow configuration is required")
	}
	if lead := resolved.Agents[resolved.Lead]; lead.Tool == "claude" && len(lead.Args) != 0 {
		return nil, &store.MessagingError{Code: "CLAUDE_VISIBLE_MODE_UNSUPPORTED", Path: "agents." + resolved.Lead + ".args", Message: "Claude visible main requires normal mode; bare/safe-mode are headless-only"}
	}
	set := map[string]bool{}
	add := func(id string) {
		if id != "" && id != resolved.Lead {
			set[id] = true
		}
	}
	if resolved.Workflow.Kind() == config.WorkflowLeadRouted {
		for _, id := range resolved.Workflow.Workers {
			add(id)
		}
	} else {
		for _, step := range resolved.Workflow.RuntimeSteps() {
			if step.Execute.Agent == resolved.Lead {
				return nil, &store.MessagingError{Code: "NATIVE_LEAD_EXECUTOR_UNSUPPORTED", Path: "workflow.steps." + step.ID + ".execute.agent", Message: "visible native workflow requires a non-lead execution agent"}
			}
			add(step.Execute.Agent)
			if resolved.Workflow.Kind() == config.WorkflowApproval {
				add(step.Approver)
			} else {
				add(step.Reviewer)
			}
		}
	}
	if len(set) == 0 {
		return nil, errors.New("workflow has no provider-native recipients")
	}
	byTool := map[string][]string{}
	for id := range set {
		role, ok := resolved.Agents[id]
		if !ok {
			return nil, errors.New("workflow recipient is not configured")
		}
		if resolved.Terminal == "orca" && role.Tool != "opencode" {
			return nil, &store.MessagingError{Code: "ORCA_NATIVE_ADAPTER_UNAVAILABLE", Path: "agents." + id + ".tool", Message: "Orca workflow recipients currently require OpenCode; Codex thread checkpoints are unavailable through the Orca terminal CLI"}
		}
		switch role.Tool {
		case "opencode":
		case "codex":
			if role.Session != "persistent" {
				return nil, &store.MessagingError{Code: "CODEX_FRESH_UNSUPPORTED", Path: "agents." + id + ".session", Message: "Codex native workflow recipients require persistent sessions"}
			}
		case "claude":
			if role.Session != "persistent" {
				return nil, &store.MessagingError{Code: "CLAUDE_FRESH_UNSUPPORTED", Path: "agents." + id + ".session", Message: "Claude visible workflow recipients require persistent sessions"}
			}
			if len(role.Args) != 0 {
				return nil, &store.MessagingError{Code: "CLAUDE_VISIBLE_MODE_UNSUPPORTED", Path: "agents." + id + ".args", Message: "Claude visible inbox needs normal mode and managed launch hooks; bare/safe-mode are headless-only"}
			}
		default:
			return nil, &store.MessagingError{Code: "NATIVE_ADAPTER_UNAVAILABLE", Path: "agents." + id + ".tool", Message: "workflow recipient requires an OpenCode, Codex or Claude native adapter"}
		}
		byTool[role.Tool] = append(byTool[role.Tool], id)
	}
	for tool := range byTool {
		sort.Strings(byTool[tool])
	}
	return byTool, nil
}

func DirectNativeWorkflow(resolved *config.Resolved) bool {
	_, err := NativeWorkflowRecipients(resolved)
	return err == nil
}

func NewCMUXSessionAdapterRouter(ctx context.Context, transport *CMUXTransport, runDir string, resolved *config.Resolved, codexBinary string) (*SessionAdapterRouter, error) {
	recipients, err := NativeWorkflowRecipients(resolved)
	if err != nil {
		return nil, err
	}
	adapters := map[string]nativeWorkflowAdapter{}
	var openCode *CMUXOpenCode
	if ids := recipients["opencode"]; len(ids) != 0 {
		openCode, err = NewCMUXOpenCode(ctx, transport, runDir, resolved, ids...)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			adapters[id] = openCode
		}
	}
	var codex *CMUXCodex
	if ids := recipients["codex"]; len(ids) != 0 {
		if codexBinary == "" {
			for _, id := range ids {
				var endpoint CodexEndpoint
				readErr := waitOpenCode(ctx, func(context.Context) error {
					var err error
					endpoint, err = readCodexEndpoint(runDir, id)
					if err != nil {
						return err
					}
					if endpoint.Directory != resolved.Agents[id].Cwd {
						return errors.New("Codex app-server descriptor cwd mismatch")
					}
					return nil
				})
				if readErr != nil {
					return nil, errors.Join(&store.MessagingError{Code: "CODEX_APP_SERVER_UNAVAILABLE", Path: "codex.app_server", Message: "Codex worker has no matching private app-server descriptor"}, closeIfPresent(openCode))
				}
				if codexBinary == "" {
					codexBinary = endpoint.Binary
				} else if codexBinary != endpoint.Binary {
					return nil, errors.Join(&store.MessagingError{Code: "CODEX_APP_SERVER_UNAVAILABLE", Path: "codex.app_server", Message: "Codex workers use different native executables"}, closeIfPresent(openCode))
				}
			}
		}
		codex, err = NewCMUXCodex(ctx, transport, runDir, resolved, codexBinary, ids)
		if err != nil {
			return nil, errors.Join(err, closeIfPresent(openCode))
		}
		for _, id := range ids {
			adapters[id] = codex
		}
	}
	if ids := recipients["claude"]; len(ids) != 0 {
		claude, err := NewCMUXClaude(ctx, transport, runDir, resolved, ids)
		if err != nil {
			return nil, errors.Join(err, closeIfPresent(codex), closeIfPresent(openCode))
		}
		for _, id := range ids {
			adapters[id] = claude
		}
	}
	router, err := NewSessionAdapterRouter(adapters)
	if err != nil {
		return nil, errors.Join(err, closeIfPresent(codex), closeIfPresent(openCode))
	}
	return router, nil
}

func closeIfPresent(value any) error {
	if closer, ok := value.(interface{ Close() error }); ok && closer != nil {
		return closer.Close()
	}
	return nil
}

func NewSessionAdapterRouter(adapters map[string]nativeWorkflowAdapter) (*SessionAdapterRouter, error) {
	if len(adapters) == 0 {
		return nil, errors.New("native workflow requires at least one recipient adapter")
	}
	r := &SessionAdapterRouter{byAgent: make(map[string]nativeWorkflowAdapter, len(adapters))}
	seenCloser := map[interface{ Close() error }]bool{}
	for id, adapter := range adapters {
		if id == "" || adapter == nil {
			return nil, errors.New("native workflow recipient adapter is invalid")
		}
		r.byAgent[id] = adapter
		if closer, ok := adapter.(interface{ Close() error }); ok && !seenCloser[closer] {
			seenCloser[closer] = true
			r.closers = append(r.closers, closer)
		}
	}
	return r, nil
}

func (r *SessionAdapterRouter) adapter(id string) (nativeWorkflowAdapter, error) {
	adapter := r.byAgent[id]
	if adapter == nil {
		return nil, &store.MessagingError{Code: "NATIVE_ADAPTER_UNAVAILABLE", Path: "workflow.recipient", Message: "recipient has no provider-native workflow adapter"}
	}
	return adapter, nil
}

func (r *SessionAdapterRouter) SupportsFresh() bool { return true }

func (r *SessionAdapterRouter) Inspect(ctx context.Context, seat SeatSnapshot) (InputState, error) {
	a, err := r.adapter(seat.AgentID)
	if err != nil {
		return InputState{}, err
	}
	return a.Inspect(ctx, seat)
}

func (r *SessionAdapterRouter) Reset(ctx context.Context, request ResetRequest) (NativeBinding, error) {
	a, err := r.adapter(request.Previous.AgentID)
	if err != nil {
		return NativeBinding{}, err
	}
	if policy, ok := a.(interface{ SupportsFresh() bool }); ok && !policy.SupportsFresh() {
		return NativeBinding{}, &store.MessagingError{Code: "RESET_ADAPTER_UNIMPLEMENTED", Path: "session.reset", Message: "recipient provider does not support fresh sessions"}
	}
	return a.Reset(ctx, request)
}

func (r *SessionAdapterRouter) WaitReady(ctx context.Context, request ResetRequest, native NativeBinding) (Registration, error) {
	a, err := r.adapter(request.Previous.AgentID)
	if err != nil {
		return Registration{}, err
	}
	return a.WaitReady(ctx, request, native)
}

func (r *SessionAdapterRouter) Submit(ctx context.Context, seat SeatSnapshot, message store.Message) (Submission, error) {
	a, err := r.adapter(seat.AgentID)
	if err != nil {
		return Submission{}, err
	}
	return a.Submit(ctx, seat, message)
}

func (r *SessionAdapterRouter) ResolveSubmission(ctx context.Context, seat SeatSnapshot, message store.Message) (Submission, error) {
	a, err := r.adapter(seat.AgentID)
	if err != nil {
		return Submission{}, err
	}
	return a.ResolveSubmission(ctx, seat, message)
}

func (r *SessionAdapterRouter) WorkflowReply(ctx context.Context, seat SeatSnapshot, message store.Message, cursor loopcore.Cursor) (ReplyMessage, loopcore.Event, error) {
	a, err := r.adapter(seat.AgentID)
	if err != nil {
		return ReplyMessage{}, loopcore.Event{}, err
	}
	return a.WorkflowReply(ctx, seat, message, cursor)
}

func (r *SessionAdapterRouter) Close() error {
	r.once.Do(func() {
		for _, closer := range r.closers {
			r.err = errors.Join(r.err, closer.Close())
		}
	})
	return r.err
}

var _ ResetAdapter = (*SessionAdapterRouter)(nil)
var _ SubmitAdapter = (*SessionAdapterRouter)(nil)
var _ WorkflowResultAdapter = (*SessionAdapterRouter)(nil)
