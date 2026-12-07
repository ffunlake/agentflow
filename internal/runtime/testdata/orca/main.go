// Deterministic Orca CLI protocol fixture. No desktop, PTY or model is contacted.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	args := os.Args[1:]
	if len(args) < 2 {
		os.Exit(2)
	}
	flag := func(key string) string {
		for i := range args {
			if args[i] == key && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	if flag("--host") != "local" {
		panic("missing explicit local host")
	}
	if log := os.Getenv("ORCA_FAKE_LOG"); log != "" {
		f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			panic(err)
		}
		_ = json.NewEncoder(f).Encode(args)
		_ = f.Close()
	}
	mode := os.Getenv("ORCA_FAKE_MODE")
	runtime := "runtime-one"
	if mode == "runtime-changed" {
		runtime = "runtime-two"
	}
	reply := func(result any) {
		if mode == "bad-json" {
			fmt.Print("{")
			return
		}
		if mode == "large" {
			fmt.Print(strings.Repeat("x", 2*1024*1024))
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": mode != "error-envelope", "id": "request", "result": result, "_meta": map[string]string{"runtimeId": runtime}})
	}
	path := os.Getenv("ORCA_FAKE_STATE")
	var terminals []map[string]any
	body, _ := os.ReadFile(path)
	_ = json.Unmarshal(body, &terminals)
	save := func() {
		body, _ := json.Marshal(terminals)
		if err := os.WriteFile(path, body, 0600); err != nil {
			panic(err)
		}
	}
	cwd := os.Getenv("ORCA_FAKE_CWD")
	if args[0] == "worktree" && args[1] == "show" {
		reply(map[string]any{"worktree": map[string]string{"id": "worktree-one", "path": cwd}})
		return
	}
	if args[0] != "terminal" {
		os.Exit(2)
	}
	switch args[1] {
	case "create", "split":
		if args[1] == "split" && mode == "fail-split" {
			os.Exit(1)
		}
		if args[1] == "create" && flag("--worktree") != "id:worktree-one" {
			panic("unscoped create")
		}
		if args[1] == "split" && flag("--terminal") == "" {
			panic("unscoped split")
		}
		n := len(terminals) + 1
		handle := fmt.Sprintf("terminal-%d", n)
		if mode == "duplicate" && n > 1 {
			handle = "terminal-1"
		}
		t := map[string]any{"handle": handle, "worktreeId": "worktree-one", "worktreePath": cwd, "tabId": "tab-one", "leafId": fmt.Sprintf("leaf-%d", n), "ptyId": fmt.Sprintf("pty-%d", n), "incarnationId": fmt.Sprintf("incarnation-%d", n), "executionHostId": "local", "connected": true, "writable": true}
		terminals = append(terminals, t)
		save()
		if args[1] == "create" {
			reply(map[string]any{"terminal": t})
		} else {
			reply(map[string]any{"split": t})
		}
	case "show":
		for _, t := range terminals {
			if t["handle"] != flag("--terminal") {
				continue
			}
			switch mode {
			case "remote":
				t["executionHostId"] = "ssh:other"
			case "unknown-host":
				delete(t, "executionHostId")
			case "stale":
				t["incarnationId"] = "replacement"
			case "closed":
				t["connected"] = false
			case "wrong-workspace":
				t["worktreeId"] = "unrelated"
			}
			reply(map[string]any{"terminal": t})
			return
		}
		os.Exit(1)
	case "set-pane-title":
		reply(map[string]any{"paneTitle": map[string]string{"handle": flag("--terminal"), "title": flag("--title")}})
	case "read":
		source := "screen"
		if mode == "screen-stream" {
			source = "screen-unavailable"
		}
		body, _ := os.ReadFile(filepath.Join(os.Getenv("ORCA_FAKE_API_DIR"), flag("--terminal")+"-api-screen"))
		reply(map[string]any{"terminal": map[string]any{"handle": flag("--terminal"), "source": source, "tail": []string{string(body)}, "truncated": false}})
	default:
		os.Exit(2)
	}
}
