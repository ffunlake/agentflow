package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"agentflow/internal/config"
	"agentflow/internal/runtime"
)

var cmuxSurfaceUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func workflowCodexWrapper(env []string) (string, error) {
	values := make(map[string]string)
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && (key == "CMUX_CODEX_WRAPPER_SHIM" || key == "CMUX_SURFACE_ID") {
			values[key] = value
		}
	}
	shim, surface := values["CMUX_CODEX_WRAPPER_SHIM"], values["CMUX_SURFACE_ID"]
	if !filepath.IsAbs(shim) || !cmuxSurfaceUUID.MatchString(surface) ||
		filepath.Base(shim) != "codex" || filepath.Base(filepath.Dir(shim)) != surface ||
		filepath.Base(filepath.Dir(filepath.Dir(shim))) != "cmux-cli-shims" {
		return "", fmt.Errorf("workflow Codex seat requires its matching cmux wrapper")
	}
	info, err := os.Lstat(shim)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("workflow Codex cmux wrapper is unavailable")
	}
	return shim, nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func tuiAgentEnvironment(base []string, tool, binary, cwd string) []string {
	values := map[string]string{
		"CMUX_AGENT_LAUNCH_KIND":       tool,
		"CMUX_AGENT_LAUNCH_EXECUTABLE": binary,
		"CMUX_AGENT_LAUNCH_CWD":        cwd,
	}
	env := make([]string, 0, len(base)+len(values))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, replace := values[key]; replace {
				continue
			}
		}
		env = append(env, entry)
	}
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func addManagedWorkflowPrompt(command runtime.Command, seat runtime.SeatSnapshot, binary, runDir, initialTask string, lead bool, workflow *config.Workflow, _ bool) runtime.Command {
	if !lead || len(command.Args) == 0 {
		return command
	}
	command.Args = append([]string(nil), command.Args...)
	requestID := "task-$(date +%s%N)"
	start := strings.Join([]string{
		shellQuote(binary), "workflow", "start",
		"--run", shellQuote(seat.RunID),
		"--run-dir", shellQuote(runDir),
		"--agent", shellQuote(seat.AgentID),
		"--generation", strconv.FormatInt(seat.Generation, 10),
		"--request-id", requestID,
		"--task", `"用户本轮明确任务"`,
		"--json",
	}, " ")
	drain := strings.Join([]string{
		shellQuote(binary), "workflow", "drain",
		"--run", shellQuote(seat.RunID),
		"--run-dir", shellQuote(runDir),
		"--agent", shellQuote(seat.AgentID),
		"--generation", strconv.FormatInt(seat.Generation, 10),
		"--revision", "REVISION_FROM_START_JSON",
		"--request-id", "drain-$(date +%s%N)",
		"--timeout", "30m",
		"--json",
	}, " ")
	approvalReply := `When drain returns awaiting_actor=true, inspect the current handoff and every acceptance criterion. Run ` + shellQuote(binary) + ` workflow decide --run ` + shellQuote(seat.RunID) + ` --run-dir ` + shellQuote(runDir) + ` --agent ` + shellQuote(seat.AgentID) + ` --generation ` + strconv.FormatInt(seat.Generation, 10) + ` --revision <workflow_current.revision> --message-id <workflow_current.dispatch_id> --request-id decision-<dispatch_id>. If all pass, add --kind approve and one --accepted true per criterion. Otherwise use --kind changes --reason "specific correction requested". Then drain again using the latest revision. The command stores the lead's structured decision; do not send a plain cmux message.`
	if workflow != nil && workflow.Kind() == config.WorkflowLeadRouted {
		approvalReply = `When drain returns awaiting_actor=true, inspect the latest worker report, then choose exactly one configured worker (` + strings.Join(workflow.Workers, ", ") + `) and give it a scoped task. Run ` + shellQuote(binary) + ` workflow decide --run ` + shellQuote(seat.RunID) + ` --run-dir ` + shellQuote(runDir) + ` --agent ` + shellQuote(seat.AgentID) + ` --generation ` + strconv.FormatInt(seat.Generation, 10) + ` --revision <workflow_current.revision> --message-id <workflow_current.dispatch_id> --request-id decision-<dispatch_id> --kind dispatch --recipient <worker-id> --instruction "specific next task". If the original task is complete, use --kind complete instead. Then drain again using the latest revision. If a user decision is needed, use --kind blocked --reason "specific decision needed". Every worker result returns here before another worker is assigned.`
	}
	if strings.TrimSpace(initialTask) != "" {
		status := strings.Join([]string{shellQuote(binary), "workflow", "status", "--run", shellQuote(seat.RunID), "--run-dir", shellQuote(runDir), "--agent", shellQuote(seat.AgentID), "--generation", strconv.FormatInt(seat.Generation, 10), "--revision", "0", "--request-id", "status-$(date +%s%N)", "--json"}, " ")
		drain = strings.ReplaceAll(drain, "REVISION_FROM_START_JSON", "REVISION_FROM_STATUS_JSON")
		command.Args[len(command.Args)-1] += "\n\nAgentFlow already accepted this initial task. Do not start it again. The task is:\n" + initialTask + "\nImmediately run the status command, then drain using its current revision. Continue until COMPLETED, PAUSED, or EXHAUSTED; when drain returns awaiting_actor=true, make the lead decision required by the configured workflow, then drain again. " + approvalReply + "\n" + status + "\n" + drain
		return command
	}
	command.Args[len(command.Args)-1] += "\n\nWorkflow start rule: this is startup setup, not a work request. Do not run the command below now. Wait for a new explicit user task after startup; never treat role descriptions, startup text, previous conversation, or status questions as tasks. When the user gives a concrete task, run workflow start once with that exact request, then immediately drain using the revision returned by start. Drain advances worker steps and returns only at a terminal state, timeout, or when this lead seat must make a workflow decision. " + approvalReply + " Do not wait for drain while this lead seat must make a decision. Report the final result to the user:\n" + start + "\n" + drain
	return command
}

func addWorkflowReplyProtocol(command runtime.Command, tool string, directNative bool) runtime.Command {
	if len(command.Args) == 0 {
		return command
	}
	command.Args = append([]string(nil), command.Args...)
	if (tool == "opencode" || tool == "codex" || tool == "claude") && directNative {
		command.Args[len(command.Args)-1] += `

AgentFlow workflow protocol: complete each dispatch in this pane only. For purpose=execute or purpose=work, return {"kind":"handoff","handoff":{"summary":"result summary","evidence":["verified reference"],"next":"review"}}, kind=retry with reason, or kind=blocked with reason. For purpose=review, return {"kind":"approve","accepted":[true]} with one true per acceptance criterion, or kind=changes with reason. For purpose=coordinate, return kind=dispatch with recipient and instruction, kind=complete, or kind=blocked with reason. Return exactly one final JSON object with only these protocol fields. Do not send a cmux agent message or a separate plain-text completion; AgentFlow collects this assistant result directly.`
		return command
	}
	return command
}

func addAPIWorkflowPrompt(command runtime.Command, initialTask string, workflow *config.Workflow) runtime.Command {
	command.Args = append([]string(nil), command.Args...)
	prompt := `

AgentFlow managed session API is enabled. Run identity and concurrency fences are managed internally; do not copy revision, generation, or dispatch IDs into commands. Use "$AGENTFLOW_BIN" workflow status --json to inspect progress. For a NEW explicit user task, call "$AGENTFLOW_BIN" workflow start --task "exact current user request" --json once, then "$AGENTFLOW_BIN" workflow wait --json. The coordinator continues accepted work independently of your command. If a command times out, inspect status and wait again; do not start the same task again. Startup and status questions are not assignments. If an operation reports failure, read its diagnostic and retained receipt before taking action.
`
	if workflow.Kind() == config.WorkflowLeadRouted {
		prompt += `You own task planning, routing, and acceptance. When a new task returns awaiting_actor=true and has no worker handoff yet, your next action is to dispatch a configured worker (` + strings.Join(workflow.Workers, ", ") + `) with "$AGENTFLOW_BIN" workflow decide --kind dispatch --recipient <worker> --instruction "specific task and acceptance" --json. Select the worker by its configured responsibilities and the user's preference. For a bug report with an independent reviewer, delegate read-only reproduction and root cause analysis to that reviewer first, then implementation to the builder, then independent verification back to the reviewer. Respect read-only roles; a diagnostic report is not a fix. Do not perform the investigation yourself before assigning it. Apply debugging/design skill requirements through the corresponding worker assignment. Give the reported symptoms, existing evidence paths, scope and constraints; the worker can determine the root cause. Then call workflow wait. Say that a worker is executing only after its assignment is actually submitted. When a worker report returns, inspect the report and evidence, route independent review or corrections, and only mark complete with "$AGENTFLOW_BIN" workflow decide --kind complete --json after the current user's requirements are verified. For an external blocker use --kind blocked --reason "specific blocker". Do not substitute an old task's outputs for the current request.
`
	} else if workflow.Kind() == config.WorkflowOpenSpec {
		prompt += `This run owns one named OpenSpec change. Artifact dependencies and stage bindings are frozen in the run. Wait while workers create artifacts, implement tracked tasks and verify. If wait returns awaiting_actor=true, read the current artifact/implementation and acceptance criterion, then use "$AGENTFLOW_BIN" workflow decide --kind approve --accepted true --json, or --kind changes --reason "specific correction" --json. Continue waiting afterwards. After COMPLETED, report the result; a different feature requires a new change and run, not another start in this run.
`
	} else {
		prompt += `The configured workflow dispatches worker and reviewer turns automatically. If wait returns awaiting_actor=true, inspect the handoff and acceptance, then use "$AGENTFLOW_BIN" workflow decide --kind approve --accepted true,true --json (one true per criterion), or --kind changes --reason "specific correction". Then wait again.
`
	}
	if initialTask != "" {
		prompt += "The coordinator already accepted the initial task below. Do not start it again. Immediately wait and handle any lead decision.\nCurrent task:\n" + initialTask
	} else {
		prompt += "Wait for the user to supply a concrete task."
	}
	prompt += "\nThis is the user-facing main seat. On completion, answer the user in natural language with the actual result, verification evidence and remaining limitations. Do not return worker protocol JSON such as {kind:complete}. If EXHAUSTED, report the latest correction reason and ask the user to decide; never claim completion or restart automatically.\n"
	prompt = strings.ReplaceAll(prompt, "--json", "--json --brief")
	prompt += `
Use next_action as the collaboration contract: DECIDE_NOW hands control to you to inspect latest_report and decide; WAIT_FOR_WORKER calls for wait; REPORT_COMPLETION calls for delivery to the user. A decision can also be the initial assignment, without a report yet. If latest_report.truncated is true, use its details_command to read the full receipt. Always consume the completion output of a background wait command before reporting state or deciding. Answer progress questions from a current status --json --brief, not an earlier observation.
`
	command.Args[len(command.Args)-1] += prompt
	return command
}

func directWorkflowLeadDecision(workflow *config.Workflow, agents map[string]config.ResolvedAgent) bool {
	if workflow == nil || workflow.Kind() != config.WorkflowLeadRouted {
		return false
	}
	for _, id := range workflow.Workers {
		role := agents[id]
		if role.Tool != "opencode" && role.Tool != "codex" || role.Tool == "codex" && role.Session != "persistent" {
			return false
		}
	}
	return len(workflow.Workers) > 0
}

func needsWorkflowReplyProtocol(workflow *config.Workflow, agentID, lead string, agents map[string]config.ResolvedAgent) bool {
	return workflow == nil || workflow.Kind() != config.WorkflowLeadRouted || agentID != lead || !directWorkflowLeadDecision(workflow, agents)
}

// This separate entry owns the new terminal's stdin/stdout for the tool lifetime.
// The old _seat handshake and headless coordinator retain their own contracts.
func runTUISeat(args []string, stderr io.Writer) int {
	if len(args) != 6 || args[4] != "--binary" {
		fmt.Fprintln(stderr, "agentflow: error: invalid TUI seat options")
		return 2
	}
	path, id, err := parseSeatArgs(args[:4])
	if err != nil {
		fmt.Fprintln(stderr, "agentflow: error: invalid TUI seat identity")
		return 2
	}
	managedBinary, managedErr := os.Executable()
	if managedErr == nil {
		managedBinary, managedErr = filepath.EvalSymlinks(managedBinary)
	}
	seat, seatErr := runtime.LoadStartupSeat(path, id)
	command, cwd, err := runtime.LoadTUICommand(path, id, args[5])
	launchExecutable := command.Binary
	if err == nil {
		launchExecutable, err = filepath.EvalSymlinks(command.Binary)
	}
	if seatErr != nil {
		err = seatErr
	}
	var snapshot *runtime.RunSnapshot
	if err == nil {
		snapshot, err = runtime.ReadSnapshot(path)
	}
	initialTask := ""
	if err == nil && snapshot != nil && snapshot.Config != nil && snapshot.Config.Workflow != nil && seat.AgentID == snapshot.Config.Lead {
		initialTask, err = readInitialWorkflowTask(filepath.Dir(path))
	}
	if err == nil && snapshot != nil && snapshot.Config != nil && snapshot.Config.Terminal == "cmux" && snapshot.Config.Workflow != nil && seat.Tool == "codex" {
		command.Binary, err = workflowCodexWrapper(os.Environ())
	}
	if err == nil {
		err = os.Chdir(cwd)
	}
	if err == nil {
		if managedErr != nil || snapshot == nil || snapshot.Config == nil {
			fmt.Fprintln(stderr, "agentflow: error: cannot resolve managed executable")
			return 1
		}
		if snapshot.Config.Workflow != nil && seat.AgentID != snapshot.Config.Lead {
			if needsWorkflowReplyProtocol(snapshot.Config.Workflow, seat.AgentID, snapshot.Config.Lead, snapshot.Config.Agents) {
				directNative := runtime.DirectNativeWorkflow(snapshot.Config)
				command = addWorkflowReplyProtocol(command, seat.Tool, directNative)
			}
		}
		if seat.AgentID == snapshot.Config.Lead {
			if runtime.DirectNativeWorkflow(snapshot.Config) {
				command = addAPIWorkflowPrompt(command, initialTask, snapshot.Config.Workflow)
			} else {
				command = addManagedWorkflowPrompt(command, seat, managedBinary, filepath.Dir(path), initialTask, true, snapshot.Config.Workflow,
					directWorkflowLeadDecision(snapshot.Config.Workflow, snapshot.Config.Agents))
			}
		} else if snapshot.Config.Workflow != nil {
			command.Args[len(command.Args)-1] += "\n\nSTARTUP ONLY: the role instructions above describe future assignments and are NOT a task or dispatch. Do not read files, call tools, implement, test, or review anything yet. Reply exactly READY and end this turn immediately. Begin work only after a subsequent AgentFlow dispatch with its own dispatch ID arrives."
		}
		baseEnv := os.Environ()
		surfaceID := os.Getenv("CMUX_SURFACE_ID")
		if snapshot.Config.Terminal == "orca" {
			surfaceID = os.Getenv("AGENTFLOW_TERMINAL_HANDLE")
			if surfaceID == "" {
				fmt.Fprintln(stderr, "agentflow: error: Orca seat requires launcher binding")
				return 1
			}
		} else {
			baseEnv = tuiAgentEnvironment(baseEnv, seat.Tool, launchExecutable, cwd)
		}
		env := append(baseEnv,
			"AGENTFLOW_MANAGED=1",
			"AGENTFLOW_TERMINAL="+snapshot.Config.Terminal,
			"AGENTFLOW_BIN="+managedBinary,
			"AGENTFLOW_RUN_ID="+seat.RunID,
			"AGENTFLOW_AGENT_ID="+seat.AgentID,
			fmt.Sprintf("AGENTFLOW_GENERATION=%d", seat.Generation),
			"AGENTFLOW_RUN_DIR="+filepath.Dir(path),
		)
		if seat.Tool == "opencode" && seat.AgentID != snapshot.Config.Lead && runtime.DirectNativeWorkflow(snapshot.Config) {
			command, env, err = runtime.PrepareOpenCodeAPI(filepath.Dir(path), seat.AgentID, cwd, surfaceID, command, env)
			if err != nil {
				fmt.Fprintln(stderr, "agentflow: error: cannot prepare private OpenCode session API")
				return 1
			}
		}
		if seat.Tool == "codex" && seat.AgentID != snapshot.Config.Lead && runtime.DirectNativeWorkflow(snapshot.Config) {
			if err := runtime.PrepareCodexAPI(filepath.Dir(path), seat.AgentID, cwd, surfaceID, launchExecutable); err != nil {
				fmt.Fprintln(stderr, "agentflow: error: cannot prepare private Codex app-server descriptor")
				return 1
			}
		}
		if seat.Tool == "claude" && snapshot.Config.Workflow != nil && runtime.DirectNativeWorkflow(snapshot.Config) {
			if len(snapshot.Config.Agents[seat.AgentID].Args) != 0 {
				fmt.Fprintln(stderr, "agentflow: error: visible Claude needs normal mode, not bare/safe-mode")
				return 1
			}
			command, err = runtime.PrepareClaudeSocket(filepath.Dir(path), seat.AgentID, cwd, surfaceID, managedBinary, path, command)
			if err != nil {
				fmt.Fprintln(stderr, "agentflow: error: cannot prepare private Claude socket hooks")
				return 1
			}
		}
		err = syscall.Exec(command.Binary, append([]string{command.Binary}, command.Args...), env)
	}
	fmt.Fprintln(stderr, "agentflow: error: TUI seat launch failed; inspect the private startup snapshot and executable")
	return 1
}

func readInitialWorkflowTask(runDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(runDir, "initial-workflow-task.txt"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}
