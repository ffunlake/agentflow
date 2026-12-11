package desktop

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const terminalQueryTTL = 5 * time.Second

const (
	terminalQueryLimit     = 8
	terminalQueryKindLimit = 32
)

var (
	queryPatterns = []struct {
		kind    string
		pattern *regexp.Regexp
	}{
		{"cpr", regexp.MustCompile(`\x1b\[6n`)},
		{"dsr", regexp.MustCompile(`\x1b\[5n`)},
		{"da", regexp.MustCompile(`\x1b\[(?:0|>)?c`)},
		{"window18", regexp.MustCompile(`\x1b\[18t`)},
		{"window19", regexp.MustCompile(`\x1b\[19t`)},
		{"osc10", regexp.MustCompile(`\x1b\]10;\?(?:\x07|\x1b\\)`)},
		{"osc11", regexp.MustCompile(`\x1b\]11;\?(?:\x07|\x1b\\)`)},
		{"osc12", regexp.MustCompile(`\x1b\]12;\?(?:\x07|\x1b\\)`)},
	}
	responsePatterns = map[string]*regexp.Regexp{
		"cpr":      regexp.MustCompile(`^\x1b\[[0-9]{1,4};[0-9]{1,4}R$`),
		"dsr":      regexp.MustCompile(`^\x1b\[(?:0|3)n$`),
		"da":       regexp.MustCompile(`^\x1b\[(?:\?[0-9;]+|>[0-9;]+)c$`),
		"window18": regexp.MustCompile(`^\x1b\[8;[0-9]{1,4};[0-9]{1,4}t$`),
		"window19": regexp.MustCompile(`^\x1b\[9;[0-9]{1,4};[0-9]{1,4}t$`),
		"osc10":    regexp.MustCompile(`^\x1b\]10;rgb:[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$`),
		"osc11":    regexp.MustCompile(`^\x1b\]11;rgb:[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$`),
		"osc12":    regexp.MustCompile(`^\x1b\]12;rgb:[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$`),
	}
	focusModePattern      = regexp.MustCompile(`\x1b\[\?([0-9;]+)([hl])`)
	sgrMousePattern       = regexp.MustCompile(`^\x1b\[<([0-9]{1,2});([0-9]{1,5});([0-9]{1,5})M$`)
	decrqmQueryPattern    = regexp.MustCompile(`\x1b\[\?([0-9]{1,4})\$p`)
	decrqmResponsePattern = regexp.MustCompile(`^\x1b\[\?([0-9]{1,4});[0-4]\$y$`)
	osc4QueryPattern      = regexp.MustCompile(`\x1b\]4;([^\x07\x1b]*)(?:\x07|\x1b\\)`)
	osc4ResponsePattern   = regexp.MustCompile(`^\x1b\]4;([0-9]{1,3});rgb:[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$`)
)

func (s *coordinationService) observeTerminalOutput(terminalID, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[terminalID]
	if state == nil {
		return
	}
	combined := state.queryTail + text
	for _, match := range focusModePattern.FindAllStringSubmatchIndex(combined, -1) {
		if match[1] <= len(state.queryTail) {
			continue
		}
		for _, mode := range strings.Split(combined[match[2]:match[3]], ";") {
			enabled := combined[match[4]:match[5]] == "h"
			switch mode {
			case "1004":
				state.focusReports = enabled
			case "1003":
				state.mouseAny = enabled
			case "1006":
				state.mouseSGR = enabled
			case "1016":
				state.mousePixel = enabled
			}
		}
	}
	for _, match := range decrqmQueryPattern.FindAllStringSubmatchIndex(combined, -1) {
		if match[1] > len(state.queryTail) {
			mode, err := strconv.Atoi(combined[match[2]:match[3]])
			if err == nil {
				trackTerminalQuery(state, "decrqm:"+strconv.Itoa(mode), time.Now())
			}
		}
	}
	for _, match := range osc4QueryPattern.FindAllStringSubmatchIndex(combined, -1) {
		if match[1] <= len(state.queryTail) {
			continue
		}
		fields := strings.Split(combined[match[2]:match[3]], ";")
		for i := 0; i+1 < len(fields); i += 2 {
			if fields[i+1] != "?" {
				continue
			}
			index, err := strconv.Atoi(fields[i])
			if err == nil && index >= 0 && index <= 255 {
				trackTerminalQuery(state, "osc4:"+strconv.Itoa(index), time.Now())
			}
		}
	}
	for _, query := range queryPatterns {
		for _, match := range query.pattern.FindAllStringIndex(combined, -1) {
			if match[1] <= len(state.queryTail) {
				continue
			}
			trackTerminalQuery(state, query.kind, time.Now())
		}
	}
	if len(combined) > 256 {
		combined = combined[len(combined)-256:]
	}
	state.queryTail = combined
}

func trackTerminalQuery(state *terminalInputState, kind string, now time.Time) {
	for key, deadlines := range state.pendingQueries {
		active := deadlines[:0]
		for _, deadline := range deadlines {
			if deadline.After(now) {
				active = append(active, deadline)
			}
		}
		if len(active) == 0 {
			delete(state.pendingQueries, key)
		} else {
			state.pendingQueries[key] = active
		}
	}
	if state.pendingQueries == nil {
		state.pendingQueries = map[string][]time.Time{}
	}
	if _, exists := state.pendingQueries[kind]; !exists && len(state.pendingQueries) >= terminalQueryKindLimit {
		return
	}
	deadlines := append(state.pendingQueries[kind], now.Add(terminalQueryTTL))
	if len(deadlines) > terminalQueryLimit {
		deadlines = deadlines[len(deadlines)-terminalQueryLimit:]
	}
	state.pendingQueries[kind] = deadlines
}

func terminalResponseKind(data string) string {
	if len(data) == 0 || len(data) > 256 || strings.ContainsAny(data, "\r\n") {
		return ""
	}
	if data == "\x1b[I" || data == "\x1b[O" {
		return "focus"
	}
	if match := sgrMousePattern.FindStringSubmatch(data); match != nil {
		button, _ := strconv.Atoi(match[1])
		x, _ := strconv.Atoi(match[2])
		y, _ := strconv.Atoi(match[3])
		if button <= 63 && button&32 != 0 && button&3 == 3 && x > 0 && x <= 65535 && y > 0 && y <= 65535 {
			return "mouse-motion"
		}
		return ""
	}
	if match := decrqmResponsePattern.FindStringSubmatch(data); match != nil {
		mode, _ := strconv.Atoi(match[1])
		return "decrqm:" + strconv.Itoa(mode)
	}
	if match := osc4ResponsePattern.FindStringSubmatch(data); match != nil {
		index, err := strconv.Atoi(match[1])
		if err == nil && index >= 0 && index <= 255 {
			return "osc4:" + strconv.Itoa(index)
		}
		return ""
	}
	for kind, pattern := range responsePatterns {
		if pattern.MatchString(data) {
			return kind
		}
	}
	return ""
}

func (s *coordinationService) respondTerminal(t *terminal, data string) error {
	kind := terminalResponseKind(data)
	if kind == "" {
		return errors.New("terminal.respond accepts one complete terminal query response")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[t.id]
	if state == nil {
		return errors.New("terminal has no coordination query state")
	}
	if kind == "focus" {
		if !state.focusReports {
			return errors.New("terminal focus event has no enabled focus tracking mode")
		}
		return t.writeQueryResponse(data)
	}
	if kind == "mouse-motion" {
		if !state.mouseAny || (!state.mouseSGR && !state.mousePixel) {
			return errors.New("terminal mouse motion has no enabled SGR tracking mode")
		}
		return t.writeQueryResponse(data)
	}
	now := time.Now()
	deadlines := state.pendingQueries[kind]
	for len(deadlines) > 0 && now.After(deadlines[0]) {
		deadlines = deadlines[1:]
	}
	if len(deadlines) == 0 {
		state.pendingQueries[kind] = deadlines
		return errors.New("terminal response has no unexpired matching query")
	}
	state.pendingQueries[kind] = deadlines[1:]
	return t.writeQueryResponse(data)
}

func (s *coordinationService) tracksTerminal(terminalID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.input[terminalID] != nil
}

func (s *coordinationService) writeTerminal(t *terminal, data string) error {
	s.mu.Lock()
	state := s.input[t.id]
	if state == nil {
		s.mu.Unlock()
		return t.write(data)
	}
	if state.guarded || state.busyTask != "" {
		s.mu.Unlock()
		return errors.New("ROLE_BUSY: terminal input is locked by an AgentFlow dispatch")
	}
	wasPending := state.manualPending
	state.manualPending = true
	startWatcher := !state.watching
	if startWatcher {
		state.watching = true
	}
	err := t.write(data)
	if err != nil {
		state.manualPending = wasPending
	}
	s.mu.Unlock()
	if startWatcher {
		s.startInputWatcher(t.id)
	}
	return err
}

func (s *coordinationService) manualInputPending(terminalID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[terminalID]
	return state != nil && state.manualPending
}

func (s *coordinationService) observeProviderStatus(terminalID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[terminalID]
	if state == nil {
		return
	}
	if status == "busy" {
		state.seenBusy = true
	} else if status == "idle" && state.seenBusy {
		state.manualPending = false
		state.seenBusy = false
	}
}

func (s *coordinationService) startInputWatcher(terminalID string) {
	identity, ok := s.identityForTerminal(terminalID)
	if !ok {
		s.mu.Lock()
		if state := s.input[terminalID]; state != nil {
			state.watching = false
		}
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		deadline := time.NewTimer(30 * time.Minute)
		defer deadline.Stop()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			s.mu.Lock()
			if state := s.input[terminalID]; state != nil {
				state.watching = false
			}
			s.mu.Unlock()
		}()
		for {
			status, err := identity.Terminal.openCode.sessionStatus(s.ctx, identity.SessionID)
			if err == nil {
				s.observeProviderStatus(terminalID, status)
				if !s.manualInputPending(terminalID) {
					return
				}
			}
			select {
			case <-s.ctx.Done():
				return
			case <-deadline.C:
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *coordinationService) identityForTerminal(terminalID string) (coordinationIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token := s.byTerminal[terminalID]
	identity := s.identities[token]
	if identity == nil || identity.SessionID == "" || identity.Terminal == nil {
		return coordinationIdentity{}, false
	}
	return *identity, true
}

func (s *coordinationService) acquireDispatchGuard(terminalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[terminalID]
	if state == nil || state.guarded || state.busyTask != "" {
		return errors.New("COORDINATION_WORKER_BUSY")
	}
	if state.manualPending {
		return errors.New("COORDINATION_UNSUBMITTED_INPUT")
	}
	state.guarded = true
	return nil
}

func (s *coordinationService) reserveTaskInputGuard(terminalID, dispatchID string) {
	s.mu.Lock()
	if state := s.input[terminalID]; state != nil {
		state.guarded = false
		state.busyTask = dispatchID
	}
	s.mu.Unlock()
}

func (s *coordinationService) releaseTaskInputGuard(terminalID, dispatchID string) {
	s.mu.Lock()
	if state := s.input[terminalID]; state != nil && state.busyTask == dispatchID {
		state.busyTask = ""
		state.guarded = false
	}
	s.mu.Unlock()
}

func (s *coordinationService) releaseDispatchGuard(terminalID string) {
	s.mu.Lock()
	if state := s.input[terminalID]; state != nil && state.busyTask == "" {
		state.guarded = false
	}
	s.mu.Unlock()
}

func (s *coordinationService) acquireNotifyGuard(terminalID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.input[terminalID]
	if state == nil || state.guarded || state.busyTask != "" || state.manualPending {
		return false
	}
	state.guarded = true
	return true
}

func (s *coordinationService) releaseNotifyGuard(terminalID string) {
	s.releaseDispatchGuard(terminalID)
}

func (s *coordinationService) scheduleWatcherAfterBind(terminalID string) {
	s.mu.Lock()
	state := s.input[terminalID]
	if state == nil || !state.manualPending || state.watching {
		s.mu.Unlock()
		return
	}
	state.watching = true
	s.mu.Unlock()
	s.startInputWatcher(terminalID)
}
