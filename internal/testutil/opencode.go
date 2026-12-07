// Package testutil supplies protocol fixtures without contacting a model.
package testutil

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type OpenCode struct {
	mu            sync.Mutex
	URL           string
	Password      string
	Sessions      int
	Prompts       int
	Selections    int
	SetupMessages int
	FailSubmit    bool
	LoseResponse  bool
	Invalid       bool
	WrongParent   bool
	Gate          string
	selected      string
	messages      map[string][]any
	titles        map[string]string
}

func StartOpenCode(t *testing.T, dir, agent, cwd, surface string, changes bool) *OpenCode {
	t.Helper()
	f := &OpenCode{Password: "fixture-api-password", messages: map[string][]any{}, titles: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		user, password, _ := r.BasicAuth()
		if user != "opencode" || password != f.Password {
			w.WriteHeader(401)
			return
		}
		if r.URL.Query().Get("directory") != cwd {
			w.WriteHeader(400)
			return
		}
		write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.URL.Path == "/global/health":
			write(map[string]any{"healthy": true})
		case r.Method == "POST" && r.URL.Path == "/session":
			var body struct {
				Title string `json:"title"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.Sessions++
			id := fmt.Sprintf("ses_%s_%d", agent, f.Sessions)
			f.messages[id] = []any{}
			f.titles[id] = body.Title
			write(map[string]string{"id": id, "directory": cwd, "title": body.Title})
		case r.Method == "POST" && r.URL.Path == "/tui/select-session":
			var body struct {
				ID string `json:"sessionID"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.selected = body.ID
			f.Selections++
			if err := os.WriteFile(filepath.Join(dir, surface+"-api-session"), []byte(body.ID), 0600); err != nil {
				t.Error(err)
			}
			// The hook observes the event before the TUI has subscribed. Model the
			// startup race: first selection returns true and updates metadata but
			// leaves the screen on Home. Repeating navigation changes the view.
			if f.Selections > 1 {
				if err := os.WriteFile(filepath.Join(dir, surface+"-api-screen"), []byte(f.titles[body.ID]), 0600); err != nil {
					t.Error(err)
				}
			}
			write(true)
		case r.URL.Path == "/session/status":
			write(map[string]any{})
		case len(p) == 2 && p[0] == "session":
			write(map[string]string{"id": p[1], "directory": cwd, "title": f.titles[p[1]]})
		case len(p) == 3 && p[2] == "prompt_async":
			f.Prompts++
			if f.FailSubmit {
				w.WriteHeader(409)
				return
			}
			var body struct {
				ID    string `json:"messageID"`
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			text := body.Parts[0].Text
			response := `{"kind":"handoff","handoff":{"summary":"done","evidence":["test"],"next":"review"}}`
			_, intentText, _ := strings.Cut(text, "\n")
			first, _, _ := strings.Cut(intentText, "\nAgentFlow result protocol:")
			var intent struct {
				Purpose    string   `json:"purpose"`
				Acceptance []string `json:"acceptance"`
				Attempt    int      `json:"attempt"`
			}
			_ = json.Unmarshal([]byte(first), &intent)
			if intent.Purpose == "review" {
				accepted := make([]bool, len(intent.Acceptance))
				for i := range accepted {
					accepted[i] = true
				}
				b, _ := json.Marshal(map[string]any{"kind": "approve", "accepted": accepted})
				response = string(b)
				if changes && intent.Attempt == 1 {
					response = `{"kind":"changes","reason":"fix requested detail"}`
				}
			}
			if f.Invalid {
				response = "DONE"
			}
			parent := body.ID
			if f.WrongParent {
				parent = "msg_unrelated"
			}
			f.messages[p[1]] = append(f.messages[p[1]], map[string]any{"info": map[string]any{"id": body.ID, "role": "user", "sessionID": p[1]}, "parts": []any{map[string]string{"type": "text", "text": text}}}, map[string]any{"info": map[string]any{"id": "msg_reply_" + body.ID, "role": "assistant", "sessionID": p[1], "parentID": parent, "finish": "stop", "time": map[string]int{"completed": 1}}, "parts": []any{map[string]string{"type": "text", "text": response}}})
			if f.LoseResponse {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(204)
		case r.Method == "POST" && len(p) == 3 && p[2] == "message":
			var body struct {
				ID      string `json:"messageID"`
				NoReply bool   `json:"noReply"`
				Parts   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"parts"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || !body.NoReply || len(body.Parts) != 1 {
				w.WriteHeader(400)
				return
			}
			f.SetupMessages++
			m := map[string]any{"info": map[string]any{"id": body.ID, "role": "user", "sessionID": p[1]}, "parts": []any{map[string]string{"type": "text", "text": body.Parts[0].Text}}}
			f.messages[p[1]] = append(f.messages[p[1]], m)
			write(m)
		case len(p) == 3 && p[2] == "message":
			if f.Gate != "" {
				if _, err := os.Stat(f.Gate); err != nil {
					write([]any{})
					return
				}
			}
			write(f.messages[p[1]])
		case len(p) == 4 && p[2] == "message":
			for _, raw := range f.messages[p[1]] {
				message := raw.(map[string]any)
				if message["info"].(map[string]any)["id"] == p[3] {
					write(message)
					return
				}
			}
			w.WriteHeader(404)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	body, _ := json.Marshal(map[string]string{"url": f.URL, "password": f.Password, "directory": cwd, "surface_id": surface})
	if err := os.WriteFile(filepath.Join(dir, "opencode-api-"+agent+".json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	return f
}
