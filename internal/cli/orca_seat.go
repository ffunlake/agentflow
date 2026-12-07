package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"agentflow/internal/runtime"
)

func runOrcaSeat(args []string, stderr io.Writer) int {
	if len(args) != 6 || args[4] != "--binary" {
		return projectError(stderr, 2, fmt.Errorf("invalid Orca seat options"))
	}
	path, id, err := parseSeatArgs(args[:4])
	if err != nil {
		return projectError(stderr, 2, err)
	}
	seat, err := runtime.LoadStartupSeat(path, id)
	if err != nil {
		return projectError(stderr, 1, err)
	}
	snapshot, err := runtime.ReadSnapshot(path)
	if err != nil || snapshot.Config.Terminal != "orca" {
		return projectError(stderr, 1, fmt.Errorf("Orca seat requires an Orca snapshot"))
	}
	// CLI creation returns handles after the terminal process starts. Wait for
	// the durable complete layout receipt before exposing the native tool.
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		launch, err := runtime.ReadOrcaLaunch(filepath.Dir(path))
		if err == nil {
			for _, surface := range launch.Surfaces {
				if surface.AgentID == id && surface.Tool == seat.Tool {
					if err := os.Setenv("AGENTFLOW_TERMINAL_HANDLE", surface.Handle); err != nil {
						return projectError(stderr, 1, err)
					}
					return runTUISeat(args, stderr)
				}
			}
			return projectError(stderr, 1, fmt.Errorf("Orca launch receipt has no matching agent"))
		}
		if !os.IsNotExist(err) {
			return projectError(stderr, 1, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return projectError(stderr, 1, fmt.Errorf("Orca layout binding timed out; inspect launch receipt"))
}
