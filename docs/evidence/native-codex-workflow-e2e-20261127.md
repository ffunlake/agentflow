# Native Codex workflow E2E

Date: 2026-11-27

## Scope

The rebuilt `bin/agentflow` launched a real cmux workspace from `/private/tmp/af-e2e-5/team.yaml` with:

- OpenCode 1.19.5 as `main`.
- Codex CLI 0.172.0 as `codex-worker`.
- A persistent pipeline `main -> codex-worker -> main`.
- An empty isolated cwd at `/private/tmp/af-e2e-5/workspace`.

The worker was instructed not to call tools or modify files. The workspace remained empty.

## Result

Run `af-e2e-5` launched successfully with `coordinator_ready=true`, `workflow_started=true`, and `runtime_communication=VERIFIED`.

Two real tasks completed. The second task is the authoritative wording check:

- Dispatch message: `QAOZZ3KVWOI3C4EWO3RGEZOCME`.
- Native Codex thread: `01a21c27-859d-7302-baaf-aa073cff8e48`.
- Native Codex turn: `01a21c2a-8ab8-7401-8b6c-9d83bab8a515`.
- Delivery channel: `codex-native-queue:agentflow-8a6e6ac19f1e1cc85db012f48d2be338`.
- Final workflow revision: 4.
- Final phase: `COMPLETED`.
- Summary: `NATIVE_CODEX_QUEUE_E2E_OK`.
- Evidence: `dispatch received through codex queue and result collected through app-server history`.
- Next: `return to main`.

The visible Codex TUI showed the dispatch ID, complete assignment text, and exact final JSON. The private result receipt at `/private/tmp/af-e2e-5/run/cmux-codex-result-8a6e6ac19f1e1cc85db012f48d2be3388cfaf9c2793ee08b516de9ae34bdf796.json` records the same thread, turn, final text, and `completed=true`.

## No cmux business messages

The state database contained two sent worker deliveries, both with `codex-native-queue:*` channels. The journal query returned zero events matching:

```text
CMUX_SEND%
CMUX_INBOX%
CMUX_WORKFLOW%
```

cmux was used only to create the workspace and verify the visible Codex checkpoint. The four E2E workspaces created while diagnosing startup constraints were closed after the run. Existing workspaces were not changed.

## Findings fixed during E2E

1. macOS rejects non-canonical run directories and Unix socket paths longer than the platform limit. The successful run used short canonical paths under `/private/tmp`.
2. `codex app-server proxy` connected to an older installed daemon in this environment. AgentFlow now starts an owned same-version `codex app-server --stdio` reader.
3. A separately owned stdio app-server sees an active TUI thread as `notLoaded` and cannot own its execution queue. AgentFlow now sends through native `codex queue` and uses stdio app-server only for persisted result history.
4. Codex must launch through the cmux official wrapper to publish the visible thread checkpoint. The wrapper does not carry workflow task or result bodies.

## Verification after E2E fixes

`make check` passed, including module verification, `go vet ./...`, `go test ./...`, and the production build. Focused race tests for Codex API, Codex workflow adapter, and coordinator integration also passed.
