# Orca terminal adapter

Select the visible terminal backend with `terminal: cmux|orca`. Orca creates a new
terminal tab in an already registered local workspace, then recursively splits
only terminals created for this run. The adapter never targets an active pane.
Agent IDs map to the exact handles returned by create/split and checked with show.
Creation attempts are durable and never replayed after ambiguous CLI results.

Use Orca's documented JSON RPC envelopes (`ok`, `result`, `_meta.runtimeId`). Bind
the runtime ID, worktree ID, tab ID, leaf ID and PTY incarnation, and recheck them
before dispatch. Closed, replaced, remote or stale terminals fail verification.
The existing surface journal and seat table hold opaque coordinates; retain the
legacy journal event names for compatibility and mark registrations `terminal`.

Reuse the OpenCode session HTTP adapter and workflow engine. Extract the visible
session observation behind a terminal-view interface. For Orca, validate the
private per-seat endpoint against the saved terminal handle, require an observed
local live terminal, and verify the selected session's unique title on the actual
rendered screen. Stream fallback is not acceptable evidence. Codex/OpenCode can
be the lead. Workflow recipients initially require OpenCode: Orca terminal.show
does not expose a Codex provider thread checkpoint, so reject Codex recipients
before launching instead of inferring their identity from titles or cwd. Runs
without a workflow can launch any existing supported TUI.

The small-team configuration gains an optional terminal field (default cmux),
and init exposes --terminal. Orca small teams explicitly select OpenCode workers.
Coordinator --orca-transport reopens existing bindings without creating panes.
CLI split does not expose a ratio; preserve topology/direction, use equal splits,
and document that custom ratios cannot be applied.

Validation: protocol fixtures for nested layouts, role ordering, explicit target
selection, quoting, malformed/error/truncated replies, duplicate handles,
runtime/incarnation changes, screen fallback, partial launches and no replay;
coordinator persistence/reopen plus native OpenCode workflow tests; project
configuration and command validation; make check. Real desktop/model validation
is separate because this development machine has no Orca CLI.

Protocol references: https://orca.dev/docs/cli/reference and stablyai/orca main
src/cli/terminals/terminal.ts, src/shared/terminal/runtime/runtime-terminal-contracts.ts,
src/shared/remote-runtime/rpc/runtime-rpc-envelope.ts (read 2026-12-03).
