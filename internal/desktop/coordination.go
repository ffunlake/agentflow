package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

type CoordinationTask struct {
	ID                string   `json:"id"`
	DispatchID        string   `json:"dispatchId"`
	RequestID         string   `json:"requestId"`
	RoleID            string   `json:"roleId"`
	State             string   `json:"state"`
	Task              string   `json:"task"`
	Summary           string   `json:"summary"`
	Evidence          []string `json:"evidence"`
	NotificationState string   `json:"notificationState"`
	CreatedAt         string   `json:"createdAt"`
	UpdatedAt         string   `json:"updatedAt"`
}

type coordinationStatus struct {
	Supported bool               `json:"supported"`
	Detail    string             `json:"detail"`
	Tasks     []CoordinationTask `json:"tasks"`
}

type coordinationTaskRecord struct {
	CoordinationTask
	WorkspaceID           string   `json:"workspaceId"`
	Project               string   `json:"project"`
	MainRoleID            string   `json:"mainRoleId"`
	MainTerminalID        string   `json:"mainTerminalId"`
	MainSessionID         string   `json:"mainSessionId"`
	WorkerTerminalID      string   `json:"workerTerminalId"`
	WorkerSessionID       string   `json:"workerSessionId"`
	Acceptance            []string `json:"acceptance"`
	RequestDigest         string   `json:"requestDigest"`
	ReportDigest          string   `json:"reportDigest,omitempty"`
	WorkerMessageID       string   `json:"workerMessageId"`
	NotificationMessageID string   `json:"notificationMessageId,omitempty"`
	NotificationBody      string   `json:"notificationBody,omitempty"`
}

type coordinationContext struct {
	WorkspaceID string             `json:"workspaceId"`
	Supported   bool               `json:"supported"`
	Detail      string             `json:"detail"`
	Workflow    string             `json:"workflow"`
	Roles       []coordinationRole `json:"roles"`
	Tasks       []CoordinationTask `json:"tasks"`
}

type coordinationRole struct {
	RoleID        string `json:"roleId"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Tool          string `json:"tool"`
	InitialPrompt string `json:"initialPrompt"`
	TaskRules     string `json:"taskRules"`
	State         string `json:"state"`
	Busy          bool   `json:"busy"`
	Available     bool   `json:"available"`
	Detail        string `json:"detail"`
}

func coordinationDigest(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:]), nil
}

func coordinationActive(state string) bool {
	return state == "pending" || state == "submitted" || state == "unknown"
}

func coordinationTimestamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func publicCoordinationTasks(records []coordinationTaskRecord) []CoordinationTask {
	ordered := append([]coordinationTaskRecord(nil), records...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].CreatedAt > ordered[j].CreatedAt })
	if len(ordered) > 20 {
		ordered = ordered[:20]
	}
	tasks := make([]CoordinationTask, 0, len(ordered))
	for _, record := range ordered {
		task := record.CoordinationTask
		if task.Evidence == nil {
			task.Evidence = []string{}
		}
		tasks = append(tasks, task)
	}
	return tasks
}

func coordinationStatusFor(w Workspace, records []coordinationTaskRecord) coordinationStatus {
	supported, detail := false, "automatic coordination requires an OpenCode main role and at least one OpenCode worker"
	if main, ok := mainRole(w); ok && main.Tool == "opencode" && w.Workflow.Preset != nil && w.Workflow.Preset.Type == "lead_routed" {
		for _, role := range w.Roles {
			if role.Kind == "worker" && role.Tool == "opencode" {
				supported, detail = true, "OpenCode lead_routed coordination is available"
				break
			}
		}
	}
	return coordinationStatus{Supported: supported, Detail: detail, Tasks: publicCoordinationTasks(records)}
}

func mainRole(w Workspace) (Role, bool) {
	for _, role := range w.Roles {
		if role.Kind == "main" {
			return role, true
		}
	}
	return Role{}, false
}

func (s *workspaceStore) coordinationSnapshot(workspaceID string) (WorkspaceView, []coordinationTaskRecord, error) {
	var view WorkspaceView
	var records []coordinationTaskRecord
	err := s.withLock(false, func(f *workspaceFile) error {
		for _, w := range f.Workspaces {
			if w.ID == workspaceID {
				copy := w
				defaultMainWorkspace(&copy)
				view = viewOf(f, copy)
				for _, record := range f.CoordinationTasks {
					if record.WorkspaceID == w.ID {
						records = append(records, record)
					}
				}
				return nil
			}
		}
		return errors.New("WORKSPACE_NOT_FOUND")
	})
	return view, records, err
}

func (s *workspaceStore) coordinationStatus(workspaceID string) (coordinationStatus, error) {
	view, records, err := s.coordinationSnapshot(workspaceID)
	if err != nil {
		return coordinationStatus{}, err
	}
	status := coordinationStatusFor(view.Workspace, records)
	b, err := json.Marshal(status)
	if err != nil {
		return coordinationStatus{}, err
	}
	if len(b) > maxLine-1024 {
		return coordinationStatus{}, errors.New("COORDINATION_STATUS_TOO_LARGE")
	}
	return status, nil
}

func (s *workspaceStore) reserveCoordinationTask(workspaceID, requestID, requestDigest, roleID, task string, acceptance []string, mainTerminalID, mainSessionID, workerTerminalID, workerSessionID string) (coordinationTaskRecord, bool, error) {
	var result coordinationTaskRecord
	created := false
	err := s.withLock(true, func(f *workspaceFile) error {
		var workspace *Workspace
		for i := range f.Workspaces {
			if f.Workspaces[i].ID == workspaceID {
				workspace = &f.Workspaces[i]
				break
			}
		}
		if workspace == nil {
			return errors.New("WORKSPACE_NOT_FOUND")
		}
		if workspace.Workflow.Preset == nil || workspace.Workflow.Preset.Type != "lead_routed" {
			return errors.New("COORDINATION_UNSUPPORTED_WORKFLOW")
		}
		if canonical, err := canonicalProject(workspace.Project); err != nil || canonical != workspace.Project {
			return errors.New("COORDINATION_PROJECT_CHANGED")
		}
		main, ok := mainRole(*workspace)
		if !ok || main.Tool != "opencode" || main.ID == "" {
			return errors.New("COORDINATION_UNSUPPORTED_MAIN")
		}
		workerIndex, ok := roleByID(*workspace, roleID)
		if !ok || workspace.Roles[workerIndex].Kind != "worker" || workspace.Roles[workerIndex].Tool != "opencode" {
			return errors.New("COORDINATION_INVALID_WORKER")
		}
		mainRuntime := runtimeFromFile(f, workspace.ID, main.ID)
		workerRuntime := runtimeFromFile(f, workspace.ID, roleID)
		if !runtimeMatches(mainRuntime, mainTerminalID, mainSessionID) || !runtimeMatches(workerRuntime, workerTerminalID, workerSessionID) {
			return errors.New("COORDINATION_SESSION_CHANGED")
		}
		for _, existing := range f.CoordinationTasks {
			if existing.Project != workspace.Project {
				continue
			}
			if existing.WorkspaceID == workspaceID && existing.RequestID == requestID {
				if existing.RequestDigest != requestDigest {
					return errors.New("COORDINATION_REQUEST_CONFLICT")
				}
				result = existing
				return nil
			}
			if coordinationActive(existing.State) {
				return errors.New("COORDINATION_PROJECT_BUSY")
			}
		}
		now := coordinationTimestamp()
		result = coordinationTaskRecord{CoordinationTask: CoordinationTask{ID: uuid.NewString(), DispatchID: uuid.NewString(), RequestID: requestID, RoleID: roleID, State: "pending", Task: task, Evidence: []string{}, NotificationState: "none", CreatedAt: now, UpdatedAt: now}, WorkspaceID: workspaceID, Project: workspace.Project, MainRoleID: main.ID, MainTerminalID: mainTerminalID, MainSessionID: mainSessionID, WorkerTerminalID: workerTerminalID, WorkerSessionID: workerSessionID, Acceptance: append([]string{}, acceptance...), RequestDigest: requestDigest}
		result.WorkerMessageID = openCodeMessageID(result.DispatchID)
		f.CoordinationTasks = append(f.CoordinationTasks, result)
		created = true
		return nil
	})
	return result, created, err
}

func (s *workspaceStore) coordinationRequest(workspaceID, requestID string) (coordinationTaskRecord, bool, error) {
	var result coordinationTaskRecord
	found := false
	err := s.withLock(false, func(f *workspaceFile) error {
		for _, record := range f.CoordinationTasks {
			if record.WorkspaceID == workspaceID && record.RequestID == requestID {
				result, found = record, true
				return nil
			}
		}
		return nil
	})
	return result, found, err
}

func runtimeFromFile(f *workspaceFile, workspaceID, roleID string) RoleRuntime {
	if i, ok := runtimeByID(f, workspaceID, roleID); ok {
		return f.Bindings[i]
	}
	return RoleRuntime{}
}

func runtimeMatches(runtime RoleRuntime, terminalID, sessionID string) bool {
	return terminalID != "" && sessionID != "" && runtime.State == "running" && runtime.ResumeSupported && runtime.Terminal != nil && runtime.Terminal.TerminalID == terminalID && runtime.NativeSessionID == sessionID && runtime.Terminal.Tool == "opencode"
}

func (s *workspaceStore) updateCoordinationTask(project, dispatchID string, update func(*coordinationTaskRecord) error) (coordinationTaskRecord, error) {
	var result coordinationTaskRecord
	err := s.withLock(true, func(f *workspaceFile) error {
		for i := range f.CoordinationTasks {
			record := &f.CoordinationTasks[i]
			if record.Project == project && record.DispatchID == dispatchID {
				if err := update(record); err != nil {
					return err
				}
				record.UpdatedAt = coordinationTimestamp()
				result = *record
				return nil
			}
		}
		return errors.New("COORDINATION_TASK_NOT_FOUND")
	})
	return result, err
}

func (s *workspaceStore) reportCoordinationTask(project, dispatchID, roleID, terminalID, sessionID, reportDigest, outcome, summary string, evidence []string, notificationID string) (coordinationTaskRecord, bool, error) {
	var result coordinationTaskRecord
	duplicate := false
	err := s.withLock(true, func(f *workspaceFile) error {
		for i := range f.CoordinationTasks {
			record := &f.CoordinationTasks[i]
			if record.Project != project || record.DispatchID != dispatchID {
				continue
			}
			if record.RoleID != roleID || record.WorkerTerminalID != terminalID || record.WorkerSessionID != sessionID {
				return errors.New("COORDINATION_REPORT_ACTOR_MISMATCH")
			}
			if record.ReportDigest != "" {
				if record.ReportDigest != reportDigest {
					return errors.New("COORDINATION_REPORT_CONFLICT")
				}
				result, duplicate = *record, true
				return nil
			}
			if record.State != "submitted" && record.State != "unknown" {
				return errors.New("COORDINATION_REPORT_STALE")
			}
			record.ReportDigest = reportDigest
			record.Summary = summary
			record.Evidence = append([]string{}, evidence...)
			record.State = outcome
			if outcome == "succeeded" {
				record.State = "completed"
			} else {
				record.State = "failed"
			}
			record.NotificationState = "pending"
			record.NotificationMessageID = notificationID
			record.NotificationBody = fmt.Sprintf("AgentFlow worker report is ready for dispatch %s. Call agentflow_context to read and summarize it for the user.", dispatchID)
			record.UpdatedAt = coordinationTimestamp()
			result = *record
			return nil
		}
		return errors.New("COORDINATION_TASK_NOT_FOUND")
	})
	return result, duplicate, err
}

func (s *workspaceStore) claimCoordinationNotification(project, dispatchID string) (coordinationTaskRecord, bool, error) {
	claimed := false
	record, err := s.updateCoordinationTask(project, dispatchID, func(record *coordinationTaskRecord) error {
		if record.NotificationState != "pending" {
			return nil
		}
		record.NotificationState = "unknown" // intent is durable before the provider request
		claimed = true
		return nil
	})
	return record, claimed, err
}

func (s *workspaceStore) recoverCoordinationTasks() error {
	return s.withLock(true, func(f *workspaceFile) error {
		for i := range f.CoordinationTasks {
			record := &f.CoordinationTasks[i]
			changed := false
			if record.State == "pending" || record.State == "submitted" {
				record.State, changed = "interrupted", true
			}
			if record.NotificationState == "pending" {
				record.NotificationState, changed = "unknown", true
			}
			if changed {
				record.UpdatedAt = coordinationTimestamp()
			}
		}
		return nil
	})
}

func (s *workspaceStore) interruptTerminal(terminalID string, explicit bool) error {
	return s.withLock(true, func(f *workspaceFile) error {
		for i := range f.CoordinationTasks {
			record := &f.CoordinationTasks[i]
			if record.WorkerTerminalID != terminalID && record.MainTerminalID != terminalID {
				continue
			}
			if !coordinationActive(record.State) {
				continue
			}
			if record.State == "unknown" && !explicit {
				continue
			}
			record.State = "interrupted"
			record.UpdatedAt = coordinationTimestamp()
		}
		return nil
	})
}

func (s *workspaceStore) activeCoordinationRoles() (map[string]bool, error) {
	active := map[string]bool{}
	err := s.withLock(false, func(f *workspaceFile) error {
		for _, record := range f.CoordinationTasks {
			if coordinationActive(record.State) {
				active[record.WorkspaceID+"\x00"+record.MainRoleID] = true
				active[record.WorkspaceID+"\x00"+record.RoleID] = true
			}
		}
		return nil
	})
	return active, err
}

func canonicalProject(project string) (string, error) {
	canonical, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", errors.New("project is unavailable")
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", errors.New("project is unavailable")
	}
	return canonical, nil
}

func validateCoordinationInput(requestID, roleID, task string, acceptance []string) error {
	if len(requestID) == 0 || len(requestID) > 128 || !identity(requestID) || !identity(roleID) || strings.ContainsRune(task, '\x00') || strings.TrimSpace(task) == "" || len(task) > 32*1024 || len(acceptance) > 32 {
		return errors.New("invalid coordination dispatch input")
	}
	total := 0
	for _, criterion := range acceptance {
		if strings.TrimSpace(criterion) == "" || strings.ContainsRune(criterion, '\x00') || len(criterion) > 2048 {
			return errors.New("invalid coordination acceptance criterion")
		}
		total += len(criterion)
	}
	if total > 16*1024 {
		return errors.New("coordination acceptance is too large")
	}
	return nil
}
