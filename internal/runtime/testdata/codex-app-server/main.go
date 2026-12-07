package main

import (
	"bufio"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		_, _ = os.Stdout.WriteString("codex-cli fake-0.172.0\n")
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "queue" {
		if len(os.Args) == 3 && os.Args[2] == "--help" {
			return
		}
		_ = increment(os.Getenv("CODEX_FAKE_QUEUE_STATE"))
		message := argument("--message")
		thread := argument("--thread")
		if message == "" || thread == "" {
			os.Exit(2)
		}
		if os.Getenv("CODEX_FAKE_QUEUE_FAIL") == "1" {
			os.Exit(7)
		}
		if path := os.Getenv("CODEX_FAKE_QUEUE"); path != "" {
			_ = os.WriteFile(path, []byte(message), 0600)
		}
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "app-server" || (os.Args[2] != "proxy" && os.Args[2] != "--stdio") {
		os.Exit(2)
	}
	invocation := increment(os.Getenv("CODEX_FAKE_STATE"))
	log(map[string]any{"invocation": invocation, "args": os.Args[1:]})
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 8*1024*1024)
	encoder := json.NewEncoder(os.Stdout)
	threadID := os.Getenv("CODEX_FAKE_THREAD")
	if threadID == "" {
		threadID = "thr-1"
	}
	cwd := os.Getenv("CODEX_FAKE_CWD")
	if cwd == "" {
		cwd = "/project"
	}
	clientID := "client-1"
	queueID := "queue-1"
	hasQueue := false
	for scanner.Scan() {
		raw := append([]byte(nil), scanner.Bytes()...)
		log(json.RawMessage(raw))
		var request message
		if json.Unmarshal(raw, &request) != nil {
			os.Exit(3)
		}
		if request.Method == "initialize" {
			var params struct {
				ClientInfo struct {
					Name    string `json:"name"`
					Title   string `json:"title"`
					Version string `json:"version"`
				} `json:"clientInfo"`
				Capabilities struct {
					ExperimentalAPI bool `json:"experimentalApi"`
				} `json:"capabilities"`
			}
			if json.Unmarshal(request.Params, &params) != nil || params.ClientInfo.Name != "agentflow" || params.ClientInfo.Title == "" || params.ClientInfo.Version == "" || !params.Capabilities.ExperimentalAPI {
				os.Exit(4)
			}
			_ = encoder.Encode(map[string]any{"id": "server-request", "method": "item/permissions/requestApproval", "params": map[string]any{"private": "provider-body"}})
			if !scanner.Scan() {
				os.Exit(5)
			}
			var rejected message
			if json.Unmarshal(scanner.Bytes(), &rejected) != nil || rejected.Error == nil || rejected.Error.Code != -32601 || rejected.Error.Message == "" {
				os.Exit(6)
			}
			log(json.RawMessage(append([]byte(nil), scanner.Bytes()...)))
			_ = encoder.Encode(map[string]any{"method": "account/updated", "params": map[string]any{}})
			_ = encoder.Encode(map[string]any{"id": 999999, "result": map[string]any{}})
			respond(encoder, request.ID, map[string]any{"userAgent": "fake"})
			continue
		}
		if request.Method == "" {
			continue
		}
		_ = encoder.Encode(map[string]any{"method": "thread/status/changed", "params": map[string]any{}})
		_ = encoder.Encode(map[string]any{"id": 999999, "result": map[string]any{}})
		mode := os.Getenv("CODEX_FAKE_MODE")
		if request.Method == "thread/read" && mode == "eof-once" && invocation == 1 {
			return
		}
		if request.Method == "thread/read" && mode == "timeout" {
			time.Sleep(time.Hour)
		}
		if request.Method == "thread/read" && mode == "oversized" {
			_, _ = os.Stdout.WriteString(`{"id":` + string(request.ID) + `,"result":{"private":"` + strings.Repeat("x", 4*1024*1024) + `"}}` + "\n")
			continue
		}
		if request.Method == "thread/read" && mode == "error" {
			_ = encoder.Encode(struct {
				ID    json.RawMessage `json:"id"`
				Error map[string]any  `json:"error"`
			}{request.ID, map[string]any{"code": -32000, "message": "provider response: " + os.Getenv("CODEX_FAKE_SECRET"), "data": map[string]any{"body": "private-body"}}})
			continue
		}
		if request.Method == "thread/read" && mode == "notification-flood" {
			for i := 0; i < 100; i++ {
				_ = encoder.Encode(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"index": i}})
			}
		}
		switch request.Method {
		case "thread/read":
			status := map[string]any{"type": "active", "activeFlags": []string{"waitingOnApproval"}}
			if mode == "workflow" {
				status = map[string]any{"type": "idle"}
			}
			respond(encoder, request.ID, map[string]any{"thread": map[string]any{"id": threadID, "cwd": cwd, "status": status}})
		case "thread/queue/add":
			var params struct {
				ClientUserMessageID string `json:"clientUserMessageId"`
			}
			_ = json.Unmarshal(request.Params, &params)
			clientID = params.ClientUserMessageID
			hasQueue = true
			respond(encoder, request.ID, map[string]any{"queuedSubmission": map[string]any{"id": queueID, "clientUserMessageId": clientID}})
		case "thread/queue/list":
			if mode == "queue-empty-object" {
				respond(encoder, request.ID, map[string]any{})
				continue
			}
			data := []any{}
			if hasQueue {
				data = append(data, map[string]any{"id": queueID, "clientUserMessageId": clientID})
			}
			respond(encoder, request.ID, map[string]any{"data": data, "nextCursor": nil})
		case "thread/queue/start":
			hasQueue = false
			respond(encoder, request.ID, map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}}})
		case "thread/turns/list":
			result := "result"
			if value := os.Getenv("CODEX_FAKE_RESULT"); value != "" {
				result = value
			}
			respond(encoder, request.ID, map[string]any{
				"data": []any{map[string]any{
					"id":     "turn-1",
					"status": "completed",
					"items":  []any{map[string]any{"id": "agent-1", "type": "agentMessage", "text": result, "phase": "final_answer"}},
				}},
				"nextCursor": nil, "backwardsCursor": "newer",
			})
		case "thread/items/list":
			result := "result"
			if value := os.Getenv("CODEX_FAKE_RESULT"); value != "" {
				result = value
			}
			user := map[string]any{"id": "user-1", "type": "userMessage", "clientId": clientID}
			if prompt, err := os.ReadFile(os.Getenv("CODEX_FAKE_QUEUE")); err == nil {
				user["clientId"] = ""
				user["content"] = []any{map[string]any{"type": "text", "text": string(prompt)}}
			}
			respond(encoder, request.ID, map[string]any{"data": []any{
				map[string]any{"turnId": "turn-1", "item": user},
				map[string]any{"turnId": "turn-1", "item": map[string]any{"id": "agent-1", "type": "agentMessage", "text": result, "phase": "final_answer"}},
			}, "nextCursor": nil, "backwardsCursor": nil})
		default:
			_ = encoder.Encode(struct {
				ID    json.RawMessage `json:"id"`
				Error map[string]any  `json:"error"`
			}{request.ID, map[string]any{"code": -32601, "message": "unknown"}})
		}
	}
}

func argument(name string) string {
	for i, value := range os.Args {
		if value == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func respond(encoder *json.Encoder, id json.RawMessage, result any) {
	_ = encoder.Encode(struct {
		ID     json.RawMessage `json:"id"`
		Result any             `json:"result"`
	}{id, result})
}

func increment(path string) int {
	if path == "" {
		return 1
	}
	data, _ := os.ReadFile(path)
	value, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	value++
	_ = os.WriteFile(path, []byte(strconv.Itoa(value)), 0600)
	return value
}

func log(value any) {
	path := os.Getenv("CODEX_FAKE_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_ = json.NewEncoder(file).Encode(value)
	_ = file.Close()
}
