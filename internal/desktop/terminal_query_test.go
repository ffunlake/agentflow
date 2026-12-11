package desktop

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTerminalRespondWorksForUnregisteredShellAndFreshClearsDraft(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	terminal := &terminal{id: "shell", file: w}
	coord := &coordinationService{input: map[string]*terminalInputState{}}
	coord.trackTerminal(terminal.id)
	coord.observeTerminalOutput(terminal.id, "before\x1b[6nafter")
	if err := coord.respondTerminal(terminal, "\x1b[12;31R"); err != nil {
		t.Fatalf("shell query response rejected: %v", err)
	}
	_ = w.Close()
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "\x1b[12;31R" {
		t.Fatalf("query response bytes: %q %v", got, err)
	}

	coord.mu.Lock()
	coord.input[terminal.id].manualPending = true
	coord.mu.Unlock()
	if err := coord.acquireDispatchGuard(terminal.id); err == nil || err.Error() != "COORDINATION_UNSUBMITTED_INPUT" {
		t.Fatalf("draft was not fail-closed: %v", err)
	}
	coord.forgetTerminal(terminal.id) // role.fresh uses a new terminal identity and clean input state.
	coord.trackTerminal("fresh")
	if err := coord.acquireDispatchGuard("fresh"); err != nil {
		t.Fatalf("fresh terminal inherited old draft state: %v", err)
	}
	coord.releaseDispatchGuard("fresh")
}

func TestRespondRequiresMatchingUnexpiredQuery(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	terminal := &terminal{id: "t", file: w}
	coord := &coordinationService{input: map[string]*terminalInputState{"t": {pendingQueries: map[string][]time.Time{"cpr": {time.Now().Add(-time.Second)}}}}}
	if err := coord.respondTerminal(terminal, "\x1b[1;2R"); err == nil {
		t.Fatal("expired query accepted")
	}
	coord.observeTerminalOutput("t", "\x1b[5n")
	if err := coord.respondTerminal(terminal, "\x1b[1;2R"); err == nil {
		t.Fatal("mismatched query accepted")
	}
	if err := coord.respondTerminal(terminal, "\x1b[0n"); err != nil {
		t.Fatalf("matching DSR response rejected: %v", err)
	}
	if err := coord.respondTerminal(terminal, "\x1b[0n"); err == nil {
		t.Fatal("query response was reusable")
	}
}

func TestTerminalFocusReportsOnlyRespondWhen1004Enabled(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	terminal := &terminal{id: "focus", file: w}
	coord := &coordinationService{input: map[string]*terminalInputState{"focus": {pendingQueries: map[string][]time.Time{}}}}
	if err := coord.respondTerminal(terminal, "\x1b[I"); err == nil {
		t.Fatal("focus report without DECSET 1004 was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?2004;100")
	if coord.input[terminal.id].focusReports {
		t.Fatal("partial DECSET 1004 was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "4h")
	if !coord.input[terminal.id].focusReports {
		t.Fatal("split DECSET 1004 was not recognized")
	}
	coord.input[terminal.id].busyTask = "dispatch"
	for _, data := range []string{"\x1b[I", "\x1b[O"} {
		if err := coord.respondTerminal(terminal, data); err != nil {
			t.Fatalf("focus report rejected while dispatch is guarded: %v", err)
		}
	}
	if coord.manualInputPending(terminal.id) {
		t.Fatal("focus reports were marked as manual input")
	}
	coord.input[terminal.id].busyTask = ""
	if err := coord.acquireDispatchGuard(terminal.id); err != nil {
		t.Fatalf("focus changes blocked dispatch readiness: %v", err)
	}
	coord.releaseDispatchGuard(terminal.id)
	coord.observeTerminalOutput(terminal.id, "\x1b[?1004l")
	if coord.input[terminal.id].focusReports {
		t.Fatal("DECRST 1004 did not disable focus reports")
	}
	if err := coord.respondTerminal(terminal, "\x1b[I"); err == nil {
		t.Fatal("focus report after DECRST 1004 was accepted")
	}
	coord.forgetTerminal(terminal.id)
	coord.trackTerminal(terminal.id)
	if coord.input[terminal.id].focusReports {
		t.Fatal("new terminal inherited focus report mode")
	}
	if err := coord.writeTerminal(terminal, "unsubmitted draft"); err != nil {
		t.Fatalf("ordinary input write failed: %v", err)
	}
	if err := coord.acquireDispatchGuard(terminal.id); err == nil || err.Error() != "COORDINATION_UNSUBMITTED_INPUT" {
		t.Fatalf("ordinary draft was not rejected: %v", err)
	}
}

func TestTerminalNoButtonSGRMotionRequiresEnabledTrackingModes(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	terminal := &terminal{id: "mouse", file: w}
	coord := &coordinationService{input: map[string]*terminalInputState{"mouse": {pendingQueries: map[string][]time.Time{}}}}
	const motion = "\x1b[<35;18;24M"
	coord.observeTerminalOutput(terminal.id, "\x1b[?1003h")
	if err := coord.respondTerminal(terminal, motion); err == nil {
		t.Fatal("no-button motion without SGR encoding was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?1003l\x1b[?1006h")
	if err := coord.respondTerminal(terminal, motion); err == nil {
		t.Fatal("SGR encoding without any-event tracking was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?1003;100")
	coord.observeTerminalOutput(terminal.id, "6h")
	for _, button := range []int{35, 39, 43, 47, 51, 55, 59, 63} {
		packet := fmt.Sprintf("\x1b[<%d;18;24M", button)
		if err := coord.respondTerminal(terminal, packet); err != nil {
			t.Fatalf("valid no-button motion %q rejected: %v", packet, err)
		}
	}
	if coord.manualInputPending(terminal.id) {
		t.Fatal("no-button motion was marked as manual input")
	}
	if err := coord.acquireDispatchGuard(terminal.id); err != nil {
		t.Fatalf("no-button motion blocked dispatch readiness: %v", err)
	}
	coord.releaseDispatchGuard(terminal.id)
	coord.observeTerminalOutput(terminal.id, "\x1b[?1006l")
	if err := coord.respondTerminal(terminal, motion); err == nil {
		t.Fatal("motion after SGR mode was disabled was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?1016h")
	if err := coord.respondTerminal(terminal, "\x1b[<35;3000;2000M"); err != nil {
		t.Fatalf("SGR pixel motion was rejected: %v", err)
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?1003l")
	if err := coord.respondTerminal(terminal, motion); err == nil {
		t.Fatal("motion after any-event tracking was disabled was accepted")
	}
	for _, packet := range []string{
		"\x1b[<0;18;24M", "\x1b[<32;18;24M", "\x1b[<34;18;24M",
		"\x1b[<67;18;24M", "\x1b[<35;0;24M", "\x1b[<35;18;65536M",
		"\x1b[<35;18;24m", "\x1b[<35;18;24M\x1b[<35;18;24M",
	} {
		if terminalResponseKind(packet) != "" {
			t.Fatalf("unsupported mouse frame was allowlisted: %q", packet)
		}
	}
	if err := coord.writeTerminal(terminal, "\x1b[<0;18;24M"); err != nil {
		t.Fatalf("ordinary button event write failed: %v", err)
	}
	if err := coord.acquireDispatchGuard(terminal.id); err == nil || err.Error() != "COORDINATION_UNSUBMITTED_INPUT" {
		t.Fatalf("button input did not retain the draft guard: %v", err)
	}
}

func TestTerminalRespondMatchesDECRQMAndOSC4Queries(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	terminal := &terminal{id: "queries", file: w}
	coord := &coordinationService{input: map[string]*terminalInputState{"queries": {pendingQueries: map[string][]time.Time{}}}}
	statuses := map[int]int{1016: 2, 2027: 0, 2031: 0, 1004: 2, 2004: 2, 2026: 2}
	var modeQueries strings.Builder
	for mode := range statuses {
		for range 2 {
			fmt.Fprintf(&modeQueries, "\x1b[?%d$p", mode)
		}
	}
	coord.observeTerminalOutput(terminal.id, modeQueries.String())
	for range 2 {
		for mode, status := range statuses {
			response := fmt.Sprintf("\x1b[?%d;%d$y", mode, status)
			if err := coord.respondTerminal(terminal, response); err != nil {
				t.Fatalf("DECRQM response %q was not matched: %v", response, err)
			}
		}
	}
	if err := coord.respondTerminal(terminal, "\x1b[?1016;2$y"); err == nil {
		t.Fatal("DECRQM response was reusable")
	}
	if err := coord.respondTerminal(terminal, "\x1b[?9999;2$y"); err == nil {
		t.Fatal("unqueried DECRQM response was accepted")
	}

	var paletteQuery strings.Builder
	paletteQuery.WriteString("\x1b]4;")
	for index := 0; index < 16; index++ {
		if index != 0 {
			paletteQuery.WriteByte(';')
		}
		fmt.Fprintf(&paletteQuery, "%d;?", index)
	}
	paletteQuery.WriteString("\x1b\\")
	for range 2 {
		coord.observeTerminalOutput(terminal.id, paletteQuery.String())
		coord.observeTerminalOutput(terminal.id, "\x1b]4;0;?\x07")
		for index := 0; index < 16; index++ {
			response := fmt.Sprintf("\x1b]4;%d;rgb:2020/2525/2b2b\x1b\\", index)
			if err := coord.respondTerminal(terminal, response); err != nil {
				t.Fatalf("OSC 4 response for queried index %d was rejected: %v", index, err)
			}
			if index == 0 {
				if err := coord.respondTerminal(terminal, response); err != nil {
					t.Fatalf("duplicate OSC 4 query response for index 0 was rejected: %v", err)
				}
			}
		}
	}
	if err := coord.respondTerminal(terminal, "\x1b]4;16;rgb:2020/2525/2b2b\x1b\\"); err == nil {
		t.Fatal("OSC 4 response for unqueried index was accepted")
	}
	coord.observeTerminalOutput(terminal.id, "\x1b[?1016$")
	coord.observeTerminalOutput(terminal.id, "p")
	if err := coord.respondTerminal(terminal, "\x1b[?1016;2$y"); err != nil {
		t.Fatalf("split DECRQM query was not matched: %v", err)
	}
	coord.observeTerminalOutput(terminal.id, "\x1b]4;17;?")
	coord.observeTerminalOutput(terminal.id, "\x07")
	if err := coord.respondTerminal(terminal, "\x1b]4;17;rgb:2020/2525/2b2b\x1b\\"); err != nil {
		t.Fatalf("split OSC 4 query was not matched: %v", err)
	}
	if coord.manualInputPending(terminal.id) {
		t.Fatal("matched protocol replies were marked as manual input")
	}
}

func TestDynamicTerminalQueriesHaveTTLAndCountBounds(t *testing.T) {
	state := &terminalInputState{pendingQueries: map[string][]time.Time{}}
	coord := &coordinationService{input: map[string]*terminalInputState{"t": state}}
	coord.observeTerminalOutput("t", strings.Repeat("\x1b[?1000$p", terminalQueryLimit+1))
	if got := len(state.pendingQueries["decrqm:1000"]); got != terminalQueryLimit {
		t.Fatalf("same-query allowance = %d, want %d", got, terminalQueryLimit)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	terminal := &terminal{id: "t", file: w}
	for i := 0; i < terminalQueryLimit; i++ {
		if err := coord.respondTerminal(terminal, "\x1b[?1000;2$y"); err != nil {
			t.Fatalf("query response %d/%d rejected: %v", i+1, terminalQueryLimit, err)
		}
	}
	if err := coord.respondTerminal(terminal, "\x1b[?1000;2$y"); err == nil {
		t.Fatal("response exceeded matching-query quota")
	}
	for mode := 2000; mode < 2000+terminalQueryKindLimit+1; mode++ {
		coord.observeTerminalOutput("t", fmt.Sprintf("\x1b[?%d$p", mode))
	}
	if got := len(state.pendingQueries); got > terminalQueryKindLimit {
		t.Fatalf("dynamic query key count = %d, exceeds %d", got, terminalQueryKindLimit)
	}
	if err := coord.respondTerminal(terminal, fmt.Sprintf("\x1b[?%d;2$y", 2000+terminalQueryKindLimit)); err == nil {
		t.Fatal("response for query beyond kind quota was accepted")
	}
	state.pendingQueries["decrqm:2000"] = []time.Time{time.Now().Add(-time.Second)}
	if err := coord.respondTerminal(terminal, "\x1b[?2000;2$y"); err == nil {
		t.Fatal("expired dynamic query response was accepted")
	}
}

func TestTerminalWriteRPCAfterRevocationStillUsesGuardAndAllowsQueryReply(t *testing.T) {
	t.Setenv("AGENTFLOW_DESKTOP_DATA_DIR", t.TempDir())
	store, err := newWorkspaceStore()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	term := &terminal{id: "worker-terminal", file: w, waited: make(chan struct{})}
	state := &terminalInputState{busyTask: "dispatch", pendingQueries: map[string][]time.Time{}}
	coord := &coordinationService{store: store, byTerminal: map[string]string{term.id: "revoked-token"}, input: map[string]*terminalInputState{term.id: state}}
	coord.observeTerminalOutput(term.id, "\x1b[6n")
	coord.revokeTerminal(term.id, true)
	if rpcErr := terminalWriteRPC(coord, term, "unsafe injected user input"); rpcErr == nil {
		t.Fatal("terminal.write passed the dispatch guard after token revocation")
	}
	term.beginClose()
	if rpcErr := terminalIO(term, func(t *terminal) error { return coord.respondTerminal(t, "\x1b[4;9R") }); rpcErr != nil {
		t.Fatalf("terminal.respond was lost during close intent: %+v", rpcErr)
	}
	_ = w.Close()
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "\x1b[4;9R" {
		t.Fatalf("only the matched query response should reach the PTY: %q %v", got, err)
	}
}
