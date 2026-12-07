package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agentflow/internal/config"
	"agentflow/internal/loopcore"
)

func TestOpenSpecStoreRequiresArtifactsAndTasksAcrossRestart(t *testing.T) {
	source, err := config.Load("../../examples/openspec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	schema, _ := filepath.Abs("../../openspec/schemas/agentflow/schema.yaml")
	source.Workflow.OpenSpec.Project = project
	source.Workflow.OpenSpec.Schema = schema
	for id, b := range source.Workflow.OpenSpec.Bindings {
		b.Reviewer = ""
		source.Workflow.OpenSpec.Bindings[id] = b
	}
	r, err := config.Resolve(source, config.ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	db := newTestStore(t)
	body, _ := json.Marshal(r)
	if err := db.CreateRun(t.Context(), Run{RunID: "run-1", ConfigSnapshot: string(body), ConfigDigest: r.Digest}); err != nil {
		t.Fatal(err)
	}
	for id, role := range r.Agents {
		if err := db.CreateSeat(t.Context(), Seat{RunID: "run-1", AgentID: id, Generation: 1, Current: true, Tool: role.Tool, Status: "READY"}); err != nil {
			t.Fatal(err)
		}
	}
	lead := MessageActor{RunID: "run-1", AgentID: "main", Generation: 1}
	result, err := db.AdvanceWorkflow(t.Context(), lead, loopcore.Event{ID: "start", Kind: "start", Actor: "main", Task: "implement"})
	if err != nil {
		t.Fatal(err)
	}
	change := r.Workflow.OpenSpec.ChangeDir()
	for i, id := range []string{"proposal", "specs", "design", "tasks", "apply", "verify"} {
		c := result.Cursor
		if c.Step != id {
			t.Fatal(c)
		}
		actor := r.Workflow.OpenSpec.Bindings[id].Agent
		e := loopcore.Event{ID: "reply-" + id, Revision: c.Revision, Kind: "handoff", Actor: actor, MessageID: c.DispatchID, Handoff: &loopcore.Handoff{Summary: "done", Evidence: []string{"output"}, Next: "continue"}}
		reply := MessageCommand{Actor: MessageActor{RunID: "run-1", AgentID: actor, Generation: 1}, RequestID: e.ID, Kind: "reply", ReplyTo: c.DispatchID, Body: "result", ReportStatus: "DONE"}
		if i < 4 {
			if _, err := db.ReplyWorkflow(t.Context(), reply, e); err == nil {
				t.Fatal("accepted absent artifact", id)
			}
			file := map[string]string{"proposal": "proposal.md", "specs": "specs/feature/spec.md", "design": "design.md", "tasks": "tasks.md"}[id]
			full := filepath.Join(change, file)
			if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
				t.Fatal(err)
			}
			if id == "proposal" {
				if err := os.WriteFile(filepath.Join(change, ".openspec.yaml"), []byte("schema: agentflow\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			text := "verified output"
			if id == "tasks" {
				text = "- [ ] implement and test"
			}
			if err := os.WriteFile(full, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if id == "apply" {
			if _, err := db.ReplyWorkflow(t.Context(), reply, e); err == nil {
				t.Fatal("accepted unchecked tasks")
			}
			if err := os.WriteFile(filepath.Join(change, "tasks.md"), []byte("- [x] implement and test"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		result, err = db.ReplyWorkflow(t.Context(), reply, e)
		if err != nil {
			t.Fatal(id, err)
		}
		// Re-read the journal through a distinct DB connection as a restart would.
		var dbPath string
		if err := db.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
			t.Fatal(err)
		}
		other, err := OpenExisting(dbPath, false)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := other.WorkflowCursor(t.Context(), "run-1")
		_ = other.Close()
		if err != nil || saved.Revision != result.Cursor.Revision || !saved.Artifacts[id] {
			t.Fatal(saved, err)
		}
	}
	if result.Cursor.Phase != loopcore.Completed || len(result.Cursor.Artifacts) != 6 {
		t.Fatal(result)
	}
}
