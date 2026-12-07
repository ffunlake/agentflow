# OpenSpec 多 Agent 工作流

AgentFlow 读取标准 OpenSpec v1 schema 和模板，以产物依赖驱动 Agent 派发。
OpenSpec 定义 `artifacts`、`generates`、`template`、`requires` 和 `apply`；
AgentFlow 的 `bindings` 定义谁执行、谁审查以及修改时退回哪里。

`openspec` 是 AgentFlow 支持的五类工作流之一。其它类型为 `lead_routed`、
`build_review`、`approval`、`pipeline`，完整比较见[工作流类型说明](../how-to-use.md#工作流类型)。
[small-team](small-team.md) 使用同一 OpenSpec 引擎，模板只定义 task.md 产物以及
`task`、`apply`、`verify` 三个阶段。本文的完整示例使用另一份 schema，阶段数量由 schema 和 bindings 决定。

## 启动

使用 `examples/openspec.yaml`（OpenCode main、Codex builder/reviewer）。把 `defaults.cwd` 和 `workflow.openspec.project`
指向目标项目，把 `change` 改成本次需求的名称。所有相对路径都相对于团队 YAML。
默认 `project: ..` 表示当前 AgentFlow 仓库。

```sh
make build
./bin/agentflow up -f examples/openspec.yaml --dry-run --json
./bin/agentflow up -f examples/openspec.yaml --run openspec-try-1 --json
```

在新 workspace 的 main 输入需求即可。也可以启动时加 `--task "需求"`。
每个 OpenSpec run 对应一个明确的 change；新需求使用新 change 和 run ID。
重开原 coordinator 保持原 change，不创建新工作。

## 谁决定流转

标准 schema 位于 `openspec/schemas/agentflow/schema.yaml`：

```yaml
name: agentflow
version: 1
description: Example dependency graph
artifacts:
  - id: proposal
    generates: proposal.md
    description: Problem and scope
    template: proposal.md
    requires: []
  - id: tasks
    generates: tasks.md
    description: Verifiable checklist
    template: tasks.md
    requires: [proposal]
apply:
  requires: [tasks]
  tracks: tasks.md
```

每个 `template` 对应 schema 同目录下 `templates/` 中的文件。
可以用社区自定义 schema，只需将 `workflow.openspec.schema` 指向其 schema.yaml。
运行时不会联网下载 schema，也不会安装或修改任何 Agent skill。
如果同时使用官方 CLI，需将相同 schema bundle 放到该项目的
`openspec/schemas/<name>/`，使 `.openspec.yaml` 中的名称也能由官方工具解析。

团队配置示例：

```yaml
workflow:
  type: openspec
  openspec:
    schema: ../openspec/schemas/agentflow/schema.yaml
    project: ..
    change: add-a-feature
    bindings:
      proposal: {agent: builder, reviewer: reviewer}
      specs: {agent: builder, reviewer: reviewer}
      design: {agent: builder, reviewer: reviewer}
      tasks: {agent: builder, reviewer: reviewer}
      apply: {agent: builder, reviewer: reviewer, changes: tasks}
      verify: {agent: reviewer, changes: apply}
```

`proposal/specs/design/tasks` 是本 schema 的 artifact ID；`apply/verify` 是执行阶段。
每个阶段必须有 binding，不能拼错或遗漏。执行者必须是非 main Agent；审查者可用 main，
但不能审查自己执行的阶段。省略 reviewer 时，执行者 handoff 直接推进。
`apply` 和 `verify` 为 AgentFlow 执行阶段保留名称，不能同时用作 schema artifact ID。

默认 schema 的依赖图为 proposal → specs/design → tasks → apply → verify。
`specs` 和 `design` 均只依赖 proposal；它们同时就绪时按 schema 声明顺序执行。
当前一次只派发一个阶段。所有 schema 产物完成后才进入 apply。

## 修改、重试、阻塞

- `handoff`：执行完成，进入该阶段 reviewer，或直接标记完成。
- `approve`：reviewer 逐项确认后，选择下一个依赖就绪阶段。
- `changes`：按 binding 的 `changes` 退回；缺省退回当前阶段，verify 缺省退回 apply。
  目标及其所有传递后继失效。文件保留用于修订，失效阶段必须重新派发、验证和审查。
- `retry`：重新执行当前阶段。`max_attempts` 缺省 3，范围 1–10；跨退回累计。
- `blocked`：暂停并保留原执行/审查阶段；main 通过 `workflow resume --reason ...` 继续。

`changes` 只能指向该阶段的上游依赖。AgentFlow 不会把 OpenSpec 的自由修订方式
伪装成社区自带的审批协议；以上 Agent 角色、回传和有界重试均属于本项目扩展。

## 实际产物门禁

产物写入 `<project>/openspec/changes/<change>/`。模型返回“已完成”不能代替文件：

- Artifact handoff/approve 要求对应 `generates` 匹配非空普通文件。
- `.openspec.yaml` 必须声明冻结 schema 的名称，保证 change 与运行快照一致。
- 输出支持 `specs/**/*.md`，禁止路径穿越和 change 内符号链接。
- apply/verify 再检查所有 schema 产物，并要求 `tracks` 文件存在且所有任务已勾选。
- 代码块中的 checkbox 不计入任务；没有任务也不能冒充实现完成。
- 失败保留原 dispatch 和诊断 `OPENSPEC_ARTIFACT_INVALID`，不会把缺失产物当成通过。

这些门禁只验证结构。规格语义、测试是否充分仍由 reviewer/verify 和真实证据判断。
verify 成功后 workflow 为 COMPLETED；不会自动 archive 或合并主 specs。
需要归档时，在核对结果后显式使用官方 OpenSpec CLI。

## 冻结与恢复

schema、模板、项目 context/rules、bindings、change 和 project 路径都写入 run 快照并参与 digest。
编辑源 YAML/schema 不会改变已运行的 run；重开从状态库恢复完成产物、尝试数和当前 dispatch。
原生提交结果未知时不重发，继续用 OpenCode message ID 或 Codex dispatch marker 对账。

无需全局 OpenSpec CLI 或 Node 才能运行 AgentFlow。可选的官方校验命令是：

```sh
OPENSPEC_TELEMETRY=0 npx --yes @fission-ai/openspec@2.2.0 schema validate agentflow --json
```

本版读取本地 schema，暂不自动解析 OpenSpec store/global schema registry，也不自动同步 specs。
旧 `build_review/approval/pipeline/lead_routed` 配置保留兼容；它们没有 OpenSpec 产物门禁。
