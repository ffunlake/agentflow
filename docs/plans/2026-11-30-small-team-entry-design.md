# Small-team entry

The accepted default is one concise task.md, implementation with self-checks,
then independent review. A changes result returns to implementation; the brief
remains accepted. Each stage has a default budget of three attempts; exhaustion
stops automation and reports to main, without automatic restart.

`agentflow init` asks only which tools perform main/implementation/review, previews
the route/permissions/budget, and exclusively writes a six-field team.yaml plus an
embedded standard OpenSpec schema/template. It does not call models, install tools,
modify existing project config or launch panes. `--yes` provides script operation.

`agentflow start --change NAME [--task TEXT]` expands this config into the existing
resolved native workflow. It manages session, cwd, layout and context paths. The
generated source is private run data; project/change registration prevents another
run ID from creating a duplicate team. Registration retains the original run_dir
and coordinator reopen command. Missing tools fail before registration.

`workflow explain` and `start --dry-run` resolve the same schema/roles as start.
The small-team schema has one artifact (task.md), no mandatory task tracker and
the existing apply/verify execution stages; this avoids artificial proposal,
specs, design and tasks.md files. Verify supplies actual independent test evidence.

Validation includes interactive acceptance/cancel, existing file/symlink refusal,
compiled CLI init/explain/dry-run, startup failure receipts, duplicate prevention,
missing tools and retry/changes/exhaustion. Real E2E uses only OpenCode as requested
and validates file creation, independent review, main delivery and zero cmux
business messaging. Worker permissions are default; the isolated test explicitly
uses full permissions to avoid human approvals during unattended verification.
