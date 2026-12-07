# OpenSpec workflow engine

OpenSpec v1 `schema.yaml` defines artifacts, output globs, templates, instructions,
dependencies and apply/task tracking. It does not define multi-agent transport.
AgentFlow imports that standard file and freezes it, template contents and project
context/rules into the run snapshot. Team YAML adds only project/change identity
and stage-to-agent/reviewer bindings. External OpenSpec stores are out of scope.

The new reducer schedules the first dependency-ready artifact in declaration order,
then apply and verify. There is one active dispatch, durable artifact completion,
per-stage attempt counts, optional independent approval and explicit pause/resume.
Changes invalidate the target and all transitive dependents; attempts are never
reset by rollback. Native generation, revision, outbox and result identity checks
continue to fence all actions. Existing run snapshots keep the legacy reducers.

A successful report cannot substitute for a missing artifact. Before accepting
handoff/approval the store checks nonempty outputs under the change directory.
Apply/verify additionally require every tracked task to be checked. Output globs
support ** and reject symlink traversal. These are structural gates, not semantic
spec compliance; reviewer assignments and tests establish semantic evidence.
Archive/spec merging remains an explicit OpenSpec operation after verification.

Validation covers schema cycles/paths/template freezing, dependency order,
rollback invalidation, pause/resume, retry limits, stale replies, missing outputs,
incomplete tasks, store restart, official OpenSpec CLI compatibility, and a real
YAML with visible native agents. OpenSpec CLI is a verification tool; the Go
runtime does not require Node or a globally installed npm package.

References:
- https://github.com/Fission-AI/OpenSpec/blob/main/docs/customization.md
- https://github.com/Fission-AI/OpenSpec/blob/main/schemas/spec-driven/schema.yaml
