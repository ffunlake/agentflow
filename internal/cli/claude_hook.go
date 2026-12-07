package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"agentflow/internal/runtime"
)

func runClaudeHook(args []string, stderr io.Writer) int {
	path, id, err := parseSeatArgs(args)
	if err != nil {
		return projectError(stderr, 2, err)
	}
	seat, err := runtime.LoadStartupSeat(path, id)
	if err != nil || seat.Tool != "claude" {
		return projectError(stderr, 1, fmt.Errorf("Claude hook requires matching frozen seat"))
	}
	if err := runtime.RecordClaudeHook(filepath.Dir(path), id, os.Stdin, os.Getenv("CLAUDE_CODE_MESSAGING_SOCKET"), os.Getenv("CLAUDE_CODE_MESSAGING_TOKEN")); err != nil {
		return projectError(stderr, 1, err)
	}
	return 0
}
