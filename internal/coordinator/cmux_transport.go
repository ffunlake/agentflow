package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"

	"agentflow/internal/config"
	"agentflow/internal/ipc"
	"agentflow/internal/runtime"
	"agentflow/internal/store"
)

// OpenCMUXTransport installs explicit foreground message and workflow transport.
// Opening/serving never drains, creates surfaces, resets or inspects terminal UI.
func OpenCMUXTransport(ctx context.Context, dir, runID, binary string) (*Coordinator, error) {
	return openVisibleTransport(ctx, dir, runID, binary, "cmux")
}

func OpenOrcaTransport(ctx context.Context, dir, runID, binary string) (*Coordinator, error) {
	return openVisibleTransport(ctx, dir, runID, binary, "orca")
}

func openVisibleTransport(ctx context.Context, dir, runID, binary, terminal string) (*Coordinator, error) {
	c, dir, err := lockRun(dir, runID, []string{"agentflow", "coordinator", "--" + terminal + "-transport"})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Coordinator, error) { _ = c.Close(); return nil, err }
	c.db, err = store.OpenExisting(filepath.Join(dir, "state.db"), true)
	if err != nil {
		return fail(err)
	}
	run, err := c.db.GetRun(ctx)
	if err != nil {
		return fail(err)
	}
	if run.RunID != runID {
		return fail(&ipc.Error{Code: ipc.ActorMismatch, Message: "transport run differs from store"})
	}
	var resolved config.Resolved
	resolveErr := json.Unmarshal([]byte(run.ConfigSnapshot), &resolved)
	storedDigest := resolved.Digest
	resolved.Digest = ""
	canonical, encodeErr := json.Marshal(&resolved)
	computed := sha256.Sum256(canonical)
	resolved.Digest = storedDigest
	if resolveErr != nil || encodeErr != nil || storedDigest == "" || storedDigest != run.ConfigDigest || storedDigest != hex.EncodeToString(computed[:]) {
		return fail(errors.New("cmux transport snapshot differs from stored run"))
	}
	if resolved.Terminal != terminal {
		return fail(errors.New("requested terminal transport differs from the frozen run"))
	}
	bindings, err := c.db.CMUXRegistrations(ctx, runID)
	if err != nil {
		return fail(err)
	}
	if len(bindings) == 0 {
		return fail(&ipc.Error{Code: "SURFACE_UNBOUND", Message: "run has no cmux launcher registrations"})
	}
	for _, b := range bindings {
		backend := b.Terminal
		if backend == "" {
			backend = "cmux"
		}
		if backend != terminal {
			return fail(errors.New("surface registration belongs to another terminal backend"))
		}
	}
	t, err := runtime.NewCMUXTransport(c.db, binary)
	if err != nil {
		return fail(err)
	}
	if resolved.Workflow != nil {
		var adapter *runtime.SessionAdapterRouter
		if terminal == "orca" {
			adapter, err = runtime.NewOrcaSessionAdapterRouter(ctx, c.db, binary, dir, &resolved)
		} else {
			adapter, err = runtime.NewCMUXSessionAdapterRouter(ctx, t, dir, &resolved, "")
		}
		if err != nil {
			return fail(err)
		}
		c.adapter = adapter
		svc, err := runtime.NewMessageServiceWithAdapters(c.db, adapter, adapter)
		if err != nil {
			return fail(err)
		}
		sessions, err := runtime.NewSessionCoordinator(c.db, adapter, adapter)
		if err != nil {
			return fail(err)
		}
		runner, err := runtime.NewWorkflowRunner(sessions)
		if err != nil {
			return fail(err)
		}
		leadSeat, err := c.db.RecoverySeat(ctx, runID, resolved.Lead)
		if err != nil {
			return fail(err)
		}
		c.workflow, c.lead = runner, ipc.Actor{RunID: runID, AgentID: resolved.Lead, Generation: leadSeat.Generation}
		c.server, err = ipc.Listen(filepath.Join(dir, "ipc.sock"), handler(c.db, svc, runner), ipc.ServerOptions{ValidateActor: svc.ValidateActor})
		if err != nil {
			return fail(err)
		}
		return c, nil
	}
	// Runs without a workflow retain the explicit legacy cmux send/inbox API.
	svc, err := runtime.NewMessageService(c.db)
	if err != nil {
		return fail(err)
	}
	h := handler(c.db, svc, nil)
	if terminal == "cmux" {
		h = cmuxHandler(h, t)
	}
	c.server, err = ipc.Listen(filepath.Join(dir, "ipc.sock"), h, ipc.ServerOptions{ValidateActor: svc.ValidateActor})
	if err != nil {
		return fail(err)
	}
	return c, nil
}

func cmuxHandler(base ipc.Handler, t *runtime.CMUXTransport) ipc.Handler {
	return func(ctx context.Context, req ipc.Request) (any, error) {
		if req.Method != "cmux-send" && req.Method != "cmux-inbox" {
			return base(ctx, req)
		}
		method := "send"
		if req.Method == "cmux-inbox" {
			method = "stop"
		}
		p, err := decodeParams(method, req.Params)
		if err != nil {
			return nil, err
		}
		r := Result{Status: "QUERIED", CapabilityStatus: "PARTIAL", RuntimeCommunication: "UNVERIFIED", Diagnostics: []runtime.Diagnostic{}}
		if req.Method == "cmux-send" {
			w, e := t.Send(ctx, runtime.SendMessage{Actor: req.Actor, RequestID: req.RequestID, Recipient: p.Recipient, TargetGeneration: p.TargetGeneration, Body: p.Body})
			r.CMUXSend, err = &w, e
			r.Status = w.Record.Delivery.Phase
			if r.Status == "CMUX_SEND_REQUESTED" {
				r.Status = "UNVERIFIED"
			}
		} else {
			inbox, e := t.Inbox(ctx, req.Actor)
			r.CMUXInbox, err = &inbox, e
		}
		if err != nil {
			r.Status = "FAILED"
			d := runtime.Diagnostic{Code: "CMUX_TRANSPORT_FAILED", Path: "cmux.transport", Message: "transport failed; inspect retained raw evidence"}
			var public *store.MessagingError
			var wire *ipc.Error
			if errors.As(err, &public) {
				d.Code, d.Path, d.Message = public.Code, public.Path, public.Message
			} else if errors.Is(err, store.ErrIdempotencyConflict) {
				d.Code = ipc.IdempotencyConflict
			} else if errors.As(err, &wire) {
				d.Code, d.Message = wire.Code, wire.Message
			}
			r.Diagnostics = []runtime.Diagnostic{d}
		} else if r.Status == "UNVERIFIED" {
			code, message := "CMUX_SEND_UNVERIFIED", "send outcome unverified; durable intent forbids replay"
			if w := r.CMUXSend; w != nil && w.Evidence != nil && w.Evidence.RecipientHasAgent != nil && !*w.Evidence.RecipientHasAgent {
				code, message = "CMUX_RECIPIENT_INACTIVE", "cmux queued the message but found no active recipient agent; the durable intent will not be resent"
			}
			r.Diagnostics = []runtime.Diagnostic{{Code: code, Path: "cmux.transport", Message: message}}
		}
		return r, nil
	}
}
