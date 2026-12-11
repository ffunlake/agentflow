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

func TestNotifyMainRetriesIdleWaitAndSendsStableMessageOnce(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	store, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.create("notify", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := view.Workspace.Roles[0]
	record := coordinationTaskRecord{
		CoordinationTask: CoordinationTask{ID: "task", DispatchID: "dispatch", RequestID: "request", RoleID: "worker", State: "completed", NotificationState: "pending", CreatedAt: coordinationTimestamp(), UpdatedAt: coordinationTimestamp()},
		WorkspaceID:      view.Workspace.ID, Project: view.Workspace.Project, MainRoleID: main.ID, MainTerminalID: "main-terminal", MainSessionID: "ses_main",
		WorkerTerminalID: "worker-terminal", WorkerSessionID: "ses_worker", NotificationMessageID: openCodeMessageID("notification:dispatch"), NotificationBody: "report ready",
	}
	if err := store.withLock(true, func(f *workspaceFile) error { f.CoordinationTasks = append(f.CoordinationTasks, record); return nil }); err != nil {
		t.Fatal(err)
	}
	checks, sends := 0, 0
	client := &openCodeClient{base: "http://opencode.test", directory: view.Workspace.Project, agent: "agentflow-main", sessionID: "ses_main"}
	client.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, "{}"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/session/status":
			checks++
			if checks >= 6 {
				body = `{}`
			} else {
				body = `{"ses_main":{"type":"busy"}}`
			}
		case r.Method == http.MethodGet && r.URL.Path == "/session/ses_main":
			body = `{"id":"ses_main","directory":` + mustJSON(view.Workspace.Project) + `}`
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/session/ses_main/message/"):
			status, body = http.StatusNotFound, "{}"
		case r.Method == http.MethodPost && r.URL.Path == "/session/ses_main/prompt_async":
			var prompt struct {
				Agent string `json:"agent"`
			}
			if err := json.NewDecoder(r.Body).Decode(&prompt); err != nil || prompt.Agent != client.agent {
				t.Fatalf("main notification lost its configured agent: %+v %v", prompt, err)
			}
			sends++
			status, body = http.StatusNoContent, ""
		default:
			t.Fatalf("unexpected OpenCode request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	identityCtx, identityCancel := context.WithCancel(ctx)
	defer identityCancel()
	mainTerminal := &terminal{id: "main-terminal", openCode: client, waited: make(chan struct{})}
	writer := newJSONWriter(io.Discard)
	defer close(writer.stopped)
	service := &coordinationService{store: store, writer: writer, ctx: ctx, identities: map[string]*coordinationIdentity{"main-token": {WorkspaceID: view.Workspace.ID, RoleID: main.ID, TerminalID: mainTerminal.id, SessionID: client.sessionID, Token: "main-token", Terminal: mainTerminal, ctx: identityCtx, cancel: identityCancel}}, byTerminal: map[string]string{mainTerminal.id: "main-token"}, input: map[string]*terminalInputState{mainTerminal.id: {}}}
	service.notifyMain(record)
	if checks < 6 || sends != 1 {
		t.Fatalf("idle retry did not submit once: checks=%d sends=%d", checks, sends)
	}
	var notificationState string
	if err := store.withLock(false, func(f *workspaceFile) error { notificationState = f.CoordinationTasks[0].NotificationState; return nil }); err != nil {
		t.Fatal(err)
	}
	if notificationState != "sent" {
		t.Fatalf("notification state = %s, want sent", notificationState)
	}
}

func TestNotifyMainWaitLoopStopsWhenHostContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := &coordinationService{ctx: ctx, identities: map[string]*coordinationIdentity{}}
	done := make(chan struct{})
	go func() { service.notifyMain(coordinationTaskRecord{}); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("notification idle scheduler did not stop on cancellation")
	}
}

func TestDispatchAckDoesNotOverwriteReportCommittedBeforeResponse(t *testing.T) {
	for _, statusCode := range []int{http.StatusNoContent, http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
			store, err := newWorkspaceStore()
			if err != nil {
				t.Fatal(err)
			}
			view, err := store.create("ack-race", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			view.Workspace.Roles = append(view.Workspace.Roles, Role{ID: "worker", Kind: "worker", Name: "Worker", Tool: "opencode"})
			view, err = store.save(view.Workspace, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			mainContext, cancelMain := context.WithCancel(ctx)
			workerContext, cancelWorker := context.WithCancel(ctx)
			mainTerminal := &terminal{id: "main-terminal", waited: make(chan struct{})}
			workerTerminal := &terminal{id: "worker-terminal", waited: make(chan struct{})}
			mainClient := &openCodeClient{base: "http://main.test", directory: view.Workspace.Project, agent: "agentflow-main", sessionID: "ses_main"}
			workerClient := &openCodeClient{base: "http://worker.test", directory: view.Workspace.Project, agent: "agentflow-worker", sessionID: "ses_worker"}
			mainTerminal.openCode, workerTerminal.openCode = mainClient, workerClient
			mainRole := view.Workspace.Roles[0]
			caller := coordinationIdentity{WorkspaceID: view.Workspace.ID, RoleID: mainRole.ID, TerminalID: mainTerminal.id, SessionID: mainClient.sessionID, Token: "main-token", Terminal: mainTerminal, ctx: mainContext, cancel: cancelMain}
			worker := coordinationIdentity{WorkspaceID: view.Workspace.ID, RoleID: "worker", TerminalID: workerTerminal.id, SessionID: workerClient.sessionID, Token: "worker-token", Terminal: workerTerminal, ctx: workerContext, cancel: cancelWorker}
			writer := newJSONWriter(io.Discard)
			service := &coordinationService{store: store, writer: writer, ctx: ctx,
				identities: map[string]*coordinationIdentity{"main-token": &caller, "worker-token": &worker},
				byTerminal: map[string]string{mainTerminal.id: "main-token", workerTerminal.id: "worker-token"},
				input:      map[string]*terminalInputState{mainTerminal.id: {}, workerTerminal.id: {pendingQueries: map[string][]time.Time{}}}}
			for _, identity := range []coordinationIdentity{caller, worker} {
				runtime := RoleRuntime{WorkspaceID: view.Workspace.ID, RoleID: identity.RoleID, State: "running", Terminal: &OpenResult{TerminalID: identity.TerminalID, PID: 123, CWD: view.Workspace.Project, Tool: "opencode"}, NativeSessionID: identity.SessionID, ResumeSupported: true}
				if err := store.setRuntime(runtime); err != nil {
					t.Fatal(err)
				}
			}
			workerClient.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/session/status":
					return fakeOpenCodeResponse(r, http.StatusOK, `{}`), nil
				case r.Method == http.MethodGet && r.URL.Path == "/session/ses_worker":
					return fakeOpenCodeResponse(r, http.StatusOK, `{"id":"ses_worker","directory":`+mustJSON(view.Workspace.Project)+`}`), nil
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/message"):
					return fakeOpenCodeResponse(r, http.StatusOK, `[]`), nil
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/prompt_async"):
					var prompt struct {
						Agent string `json:"agent"`
					}
					if err := json.NewDecoder(r.Body).Decode(&prompt); err != nil || prompt.Agent != workerClient.agent {
						t.Fatalf("worker dispatch lost its configured agent: %+v %v", prompt, err)
					}
					if _, err := service.reportTool(ctx, worker, reportToolArgs{DispatchID: mustDispatchID(t, store, view.Workspace.ID, "request-race"), Outcome: "succeeded", Summary: "worker finished before ACK"}); err != nil {
						t.Fatalf("early worker report: %v", err)
					}
					return fakeOpenCodeResponse(r, statusCode, ""), nil
				default:
					t.Fatalf("unexpected worker API request: %s %s", r.Method, r.URL)
					return nil, errors.New("unexpected request")
				}
			})
			mainClient.transport = openCodeRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet && r.URL.Path == "/session/status" {
					return fakeOpenCodeResponse(r, http.StatusOK, `{"ses_main":{"type":"busy"}}`), nil
				}
				t.Fatalf("unexpected main API request: %s %s", r.Method, r.URL)
				return nil, errors.New("unexpected request")
			})
			dispatch, err := service.dispatchTool(ctx, caller, dispatchToolArgs{RequestID: "request-race", RoleID: "worker", Task: "test race", Acceptance: []string{"report before ack"}})
			if err != nil {
				t.Fatal(err)
			}
			if dispatch.State != "completed" {
				t.Fatalf("late HTTP ACK overwrote report terminal state: %+v", dispatch)
			}
			cancel()
			service.wg.Wait()
			close(writer.stopped)
		})
	}
}

func mustDispatchID(t *testing.T, store *workspaceStore, workspaceID, requestID string) string {
	t.Helper()
	record, found, err := store.coordinationRequest(workspaceID, requestID)
	if err != nil || !found {
		t.Fatalf("dispatch record not reserved before provider call: found=%v err=%v", found, err)
	}
	return record.DispatchID
}

func fakeOpenCodeResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}
}
