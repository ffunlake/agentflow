package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *coordinationService) liveIdentity(workspaceID, roleID string) (coordinationIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, identity := range s.identities {
		if identity.WorkspaceID == workspaceID && identity.RoleID == roleID && identity.SessionID != "" && identity.Terminal != nil && !identity.Terminal.exited() {
			return *identity, true
		}
	}
	return coordinationIdentity{}, false
}

func (s *coordinationService) contextTool(ctx context.Context, caller coordinationIdentity) (coordinationContext, error) {
	view, records, err := s.store.coordinationSnapshot(caller.WorkspaceID)
	if err != nil {
		return coordinationContext{}, err
	}
	callerIndex, ok := roleByID(view.Workspace, caller.RoleID)
	if !ok || view.Workspace.Roles[callerIndex].Tool != "opencode" {
		return coordinationContext{}, errors.New("caller role is no longer available")
	}
	byRuntime := make(map[string]RoleRuntime, len(view.Runtimes))
	for _, runtime := range view.Runtimes {
		byRuntime[runtime.RoleID] = runtime
	}
	activeRole := map[string]bool{}
	for _, record := range records {
		if coordinationActive(record.State) {
			activeRole[record.RoleID] = true
		}
	}
	result := coordinationContext{WorkspaceID: view.Workspace.ID, Supported: false, Detail: "automatic coordination requires an OpenCode lead_routed workspace and a bound OpenCode worker", Roles: []coordinationRole{}, Tasks: publicCoordinationTasks(records)}
	if view.Workspace.Workflow.Preset != nil {
		result.Workflow = view.Workspace.Workflow.Preset.Type
	}
	if main, ok := mainRole(view.Workspace); ok && main.Tool == "opencode" && result.Workflow == "lead_routed" {
		for _, role := range view.Workspace.Roles {
			if role.Kind == "worker" && role.Tool == "opencode" {
				result.Supported, result.Detail = true, "OpenCode lead_routed coordination is available"
				break
			}
		}
	}
	if !result.Supported {
		return result, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	type liveState struct {
		roleID string
		state  string
		err    error
	}
	states := make(chan liveState, len(view.Workspace.Roles))
	var count int
	for _, role := range view.Workspace.Roles {
		if role.Kind != "main" && role.Kind != "worker" {
			continue
		}
		item := coordinationRole{RoleID: role.ID, Name: role.Name, Kind: role.Kind, Tool: role.Tool, InitialPrompt: role.InitialPrompt, TaskRules: role.TaskRules}
		runtime := byRuntime[role.ID]
		item.State = runtime.State
		item.Busy = activeRole[role.ID]
		identity, bound := s.liveIdentity(view.Workspace.ID, role.ID)
		if bound && role.Tool == "opencode" {
			count++
			go func(id coordinationIdentity, roleID string) {
				status, err := id.Terminal.openCode.sessionStatus(queryCtx, id.SessionID)
				if err == nil {
					s.observeProviderStatus(id.TerminalID, status)
				}
				states <- liveState{roleID: roleID, state: status, err: err}
			}(identity, role.ID)
		} else {
			item.Detail = "OpenCode native session is not bound"
		}
		if manual := s.manualInputPending(runtimeTerminalID(runtime)); manual {
			item.Busy, item.Detail = true, "manual input may contain an unsubmitted draft; use role.fresh to clear it"
		}
		result.Roles = append(result.Roles, item)
	}
	for i := 0; i < count; i++ {
		select {
		case live := <-states:
			for index := range result.Roles {
				if result.Roles[index].RoleID != live.roleID {
					continue
				}
				if live.err != nil {
					result.Roles[index].Busy = true
					result.Roles[index].Detail = "OpenCode session status is unverified"
				} else {
					result.Roles[index].Busy = result.Roles[index].Busy || live.state != "idle"
					result.Roles[index].Available = live.state == "idle" && !result.Roles[index].Busy && result.Roles[index].Tool == "opencode"
					if live.state != "idle" {
						result.Roles[index].Detail = "OpenCode session is busy"
					}
				}
				break
			}
		case <-queryCtx.Done():
			for index := range result.Roles {
				if result.Roles[index].State == "running" && result.Roles[index].Detail == "" {
					result.Roles[index].Busy = true
					result.Roles[index].Detail = "OpenCode session status timed out"
				}
			}
			return result, nil
		}
	}
	return result, nil
}

func runtimeTerminalID(runtime RoleRuntime) string {
	if runtime.Terminal == nil {
		return ""
	}
	return runtime.Terminal.TerminalID
}

func (s *coordinationService) dispatchTool(ctx context.Context, caller coordinationIdentity, args dispatchToolArgs) (CoordinationTask, error) {
	if err := validateCoordinationInput(args.RequestID, args.RoleID, args.Task, args.Acceptance); err != nil {
		return CoordinationTask{}, err
	}
	view, records, err := s.store.coordinationSnapshot(caller.WorkspaceID)
	if err != nil {
		return CoordinationTask{}, err
	}
	mainIndex, ok := roleByID(view.Workspace, caller.RoleID)
	if !ok || view.Workspace.Roles[mainIndex].Kind != "main" || view.Workspace.Roles[mainIndex].Tool != "opencode" || view.Workspace.Workflow.Preset == nil || view.Workspace.Workflow.Preset.Type != "lead_routed" {
		return CoordinationTask{}, errors.New("COORDINATION_UNSUPPORTED_MAIN")
	}
	callerLive, ok := s.liveIdentity(caller.WorkspaceID, caller.RoleID)
	if !ok || callerLive.TerminalID != caller.TerminalID || callerLive.SessionID != caller.SessionID {
		return CoordinationTask{}, errors.New("COORDINATION_SESSION_CHANGED")
	}
	if existing, found, err := s.store.coordinationRequest(caller.WorkspaceID, args.RequestID); err != nil {
		return CoordinationTask{}, err
	} else if found {
		digest, digestErr := coordinationDigest(struct {
			RoleID     string
			Task       string
			Acceptance []string
		}{args.RoleID, args.Task, args.Acceptance})
		if digestErr != nil {
			return CoordinationTask{}, digestErr
		}
		if existing.RequestDigest != digest {
			return CoordinationTask{}, errors.New("COORDINATION_REQUEST_CONFLICT")
		}
		return existing.CoordinationTask, nil
	}
	workerIndex, ok := roleByID(view.Workspace, args.RoleID)
	if !ok || view.Workspace.Roles[workerIndex].Kind != "worker" || view.Workspace.Roles[workerIndex].Tool != "opencode" {
		return CoordinationTask{}, errors.New("COORDINATION_INVALID_WORKER")
	}
	worker, ok := s.liveIdentity(caller.WorkspaceID, args.RoleID)
	if !ok || worker.Terminal.openCode == nil {
		return CoordinationTask{}, errors.New("COORDINATION_WORKER_UNAVAILABLE")
	}
	if err := s.acquireDispatchGuard(worker.TerminalID); err != nil {
		if err.Error() == "COORDINATION_UNSUBMITTED_INPUT" {
			return CoordinationTask{}, errors.New("COORDINATION_UNSUBMITTED_INPUT: choose role.fresh to clear an unsubmitted terminal draft")
		}
		return CoordinationTask{}, err
	}
	keepGuard := false
	defer func() {
		if !keepGuard {
			s.releaseDispatchGuard(worker.TerminalID)
		}
	}()
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := worker.Terminal.openCode.sessionStatus(callCtx, worker.SessionID)
	if err != nil || status != "idle" {
		return CoordinationTask{}, errors.New("COORDINATION_WORKER_BUSY")
	}
	s.observeProviderStatus(worker.TerminalID, status)
	allowed := map[string]bool{openCodeMessageID("navigation:" + worker.SessionID): true}
	for _, prior := range records {
		if prior.WorkerSessionID == worker.SessionID && prior.WorkerMessageID != "" {
			allowed[prior.WorkerMessageID] = true
		}
	}
	unexpected, err := worker.Terminal.openCode.hasUnexpectedUserMessage(callCtx, worker.SessionID, allowed)
	if err != nil {
		return CoordinationTask{}, errors.New("COORDINATION_INPUT_STATE_UNKNOWN")
	}
	if unexpected || s.manualInputPending(worker.TerminalID) {
		return CoordinationTask{}, errors.New("COORDINATION_UNSUBMITTED_INPUT: choose role.fresh to clear an unsubmitted terminal draft")
	}
	project, err := canonicalProject(view.Workspace.Project)
	if err != nil || project != view.Workspace.Project {
		return CoordinationTask{}, errors.New("COORDINATION_PROJECT_CHANGED")
	}
	digest, err := coordinationDigest(struct {
		RoleID     string
		Task       string
		Acceptance []string
	}{args.RoleID, args.Task, args.Acceptance})
	if err != nil {
		return CoordinationTask{}, err
	}
	record, created, err := s.store.reserveCoordinationTask(caller.WorkspaceID, args.RequestID, digest, args.RoleID, args.Task, args.Acceptance, caller.TerminalID, caller.SessionID, worker.TerminalID, worker.SessionID)
	if err != nil {
		return CoordinationTask{}, err
	}
	if !created {
		return record.CoordinationTask, nil
	}
	s.reserveTaskInputGuard(worker.TerminalID, record.DispatchID)
	keepGuard = true
	// Persist unknown before the HTTP request; a lost response must never cause a replay.
	record, err = s.store.updateCoordinationTask(project, record.DispatchID, func(task *coordinationTaskRecord) error {
		task.State = "unknown"
		task.UpdatedAt = coordinationTimestamp()
		return nil
	})
	if err != nil {
		return CoordinationTask{}, err
	}
	s.publishStatus(caller.WorkspaceID)
	role := view.Workspace.Roles[workerIndex]
	brief := fmt.Sprintf("AgentFlow dispatch %s\nTask:\n%s\nAcceptance criteria:\n- %s\n\nRole task rules:\n%s\n\nWhen finished, call agentflow_report with this dispatchId, outcome, summary and evidence. Do not start unrelated work.", record.DispatchID, args.Task, strings.Join(args.Acceptance, "\n- "), role.TaskRules)
	submitCtx, submitCancel := context.WithTimeout(ctx, 2*time.Minute)
	err = worker.Terminal.openCode.promptAsync(submitCtx, worker.SessionID, record.WorkerMessageID, brief, role.Model)
	submitCancel()
	if err != nil {
		var statusErr *openCodeHTTPError
		if errors.As(err, &statusErr) && statusErr.status >= 400 && statusErr.status < 500 {
			record, err = s.store.updateCoordinationTask(project, record.DispatchID, func(task *coordinationTaskRecord) error {
				if task.State == "unknown" {
					task.State = "failed"
				}
				return nil
			})
			if err != nil {
				return CoordinationTask{}, err
			}
			s.releaseTaskInputGuard(worker.TerminalID, record.DispatchID)
			keepGuard = false
		} else if latest, found, readErr := s.store.coordinationRequest(caller.WorkspaceID, args.RequestID); readErr == nil && found {
			record = latest
		} // Network errors and server failures remain unknown and retain the claim.
		s.publishStatus(caller.WorkspaceID)
		return record.CoordinationTask, nil
	}
	record, err = s.store.updateCoordinationTask(project, record.DispatchID, func(task *coordinationTaskRecord) error {
		if task.State == "unknown" {
			task.State = "submitted"
		}
		return nil
	})
	if err != nil {
		return CoordinationTask{}, err
	}
	s.publishStatus(caller.WorkspaceID)
	return record.CoordinationTask, nil
}

func (s *coordinationService) reportTool(ctx context.Context, caller coordinationIdentity, args reportToolArgs) (CoordinationTask, error) {
	if caller.WorkspaceID == "" || caller.RoleID == "" || caller.SessionID == "" || caller.TerminalID == "" || caller.Terminal == nil {
		return CoordinationTask{}, errors.New("worker session is not bound")
	}
	if err := ctx.Err(); err != nil {
		return CoordinationTask{}, errors.New("COORDINATION_SESSION_REVOKED")
	}
	view, _, err := s.store.coordinationSnapshot(caller.WorkspaceID)
	if err != nil {
		return CoordinationTask{}, err
	}
	workerIndex, ok := roleByID(view.Workspace, caller.RoleID)
	if !ok || view.Workspace.Roles[workerIndex].Kind != "worker" || view.Workspace.Roles[workerIndex].Tool != "opencode" {
		return CoordinationTask{}, errors.New("reporting role is not an OpenCode worker in this workspace")
	}
	canonical, err := canonicalProject(view.Workspace.Project)
	if err != nil || canonical != view.Workspace.Project {
		return CoordinationTask{}, errors.New("workspace project binding changed")
	}
	digest, err := coordinationDigest(struct {
		Outcome  string
		Summary  string
		Evidence []string
	}{args.Outcome, args.Summary, args.Evidence})
	if err != nil {
		return CoordinationTask{}, err
	}
	s.mu.Lock()
	live := s.identities[caller.Token]
	if err := ctx.Err(); err != nil || caller.ctx != nil && caller.ctx.Err() != nil || live == nil || live.Token != caller.Token || live.TerminalID != caller.TerminalID || live.SessionID != caller.SessionID || live.Terminal != caller.Terminal || live.Terminal == nil || live.Terminal.exited() {
		s.mu.Unlock()
		return CoordinationTask{}, errors.New("COORDINATION_SESSION_REVOKED")
	}
	record, duplicate, err := s.store.reportCoordinationTask(canonical, args.DispatchID, caller.RoleID, caller.TerminalID, caller.SessionID, digest, args.Outcome, args.Summary, args.Evidence, openCodeMessageID("notification:"+args.DispatchID))
	s.mu.Unlock()
	if err != nil {
		return CoordinationTask{}, err
	}
	if !duplicate {
		s.releaseTaskInputGuard(caller.TerminalID, args.DispatchID)
		s.publishStatus(caller.WorkspaceID)
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.notifyMain(record) }()
	}
	return record.CoordinationTask, nil
}

func (s *coordinationService) publishStatus(workspaceID string) {
	status, err := s.store.coordinationStatus(workspaceID)
	if err == nil {
		_ = s.writer.send(event{"coordination.state", map[string]any{"workspaceId": workspaceID, "status": status}})
	}
}

func (s *coordinationService) notifyMain(record coordinationTaskRecord) {
	for {
		if s.ctx.Err() != nil {
			return
		}
		identity, ok := s.liveIdentity(record.WorkspaceID, record.MainRoleID)
		if ok && identity.SessionID == record.MainSessionID && identity.TerminalID == record.MainTerminalID {
			parent := identity.ctx
			if parent == nil {
				parent = s.ctx
			}
			ctx, cancel := context.WithTimeout(parent, 5*time.Second)
			status, err := identity.Terminal.openCode.sessionStatus(ctx, identity.SessionID)
			cancel()
			if err == nil {
				s.observeProviderStatus(identity.TerminalID, status)
				if status == "idle" && !s.manualInputPending(identity.TerminalID) && s.acquireNotifyGuard(identity.TerminalID) {
					defer s.releaseNotifyGuard(identity.TerminalID)
					record, claimed, err := s.store.claimCoordinationNotification(record.Project, record.DispatchID)
					if err != nil || !claimed {
						return
					}
					s.publishStatus(record.WorkspaceID)
					// The precommitted message ID is queried first; an unknown send is never replayed.
					parent := identity.ctx
					if parent == nil {
						parent = s.ctx
					}
					ctx, cancel = context.WithTimeout(parent, 10*time.Second)
					exists, err := identity.Terminal.openCode.messageExists(ctx, identity.SessionID, record.NotificationMessageID)
					if err == nil && !exists {
						err = identity.Terminal.openCode.promptAsync(ctx, identity.SessionID, record.NotificationMessageID, record.NotificationBody, "")
					}
					cancel()
					if err != nil {
						var statusErr *openCodeHTTPError
						next := "unknown"
						if errors.As(err, &statusErr) && statusErr.status >= 400 && statusErr.status < 500 {
							next = "failed"
						}
						_, _ = s.store.updateCoordinationTask(record.Project, record.DispatchID, func(task *coordinationTaskRecord) error { task.NotificationState = next; return nil })
						s.publishStatus(record.WorkspaceID)
						return
					}
					_, _ = s.store.updateCoordinationTask(record.Project, record.DispatchID, func(task *coordinationTaskRecord) error { task.NotificationState = "sent"; return nil })
					s.publishStatus(record.WorkspaceID)
					return
				}
			}
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *coordinationService) reconcileNotifications(workspaceID string) {
	_, records, err := s.store.coordinationSnapshot(workspaceID)
	if err != nil {
		return
	}
	for _, record := range records {
		if record.NotificationState != "unknown" {
			continue
		}
		identity, ok := s.liveIdentity(record.WorkspaceID, record.MainRoleID)
		if !ok || identity.SessionID != record.MainSessionID || identity.TerminalID != record.MainTerminalID {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
		exists, err := identity.Terminal.openCode.messageExists(ctx, identity.SessionID, record.NotificationMessageID)
		cancel()
		if err == nil && exists {
			_, _ = s.store.updateCoordinationTask(record.Project, record.DispatchID, func(task *coordinationTaskRecord) error {
				if task.NotificationState == "unknown" {
					task.NotificationState = "sent"
				}
				return nil
			})
			s.publishStatus(workspaceID)
		}
	}
}

func coordinationTaskActiveFor(records []coordinationTaskRecord, roleID string) bool {
	for _, record := range records {
		if record.RoleID == roleID && coordinationActive(record.State) {
			return true
		}
	}
	return false
}

var _ = fmt.Sprintf
var _ = strings.TrimSpace
