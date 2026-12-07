# 选择工作流示例

小团队优先使用 **agentflow init / start**，无需编辑示例 YAML；见[简化入口](../docs/small-team.md)。
高级研发流程使用 **openspec.yaml**。它读取标准 OpenSpec schema；用 bindings 控制阶段交给哪个 Agent、由谁审查、修改时退回哪一个上游阶段。

当前支持 `openspec`、`lead_routed`、`build_review`、`approval`、`pipeline` 五类，
字段和流转规则见[工作流类型说明](../how-to-use.md#工作流类型)。
small-team 是 `openspec` 的模板，`task/apply/verify` 是该模板的阶段。
`native-codex`、`native-claude`、`orca` 和 `headless` 表示工具或运行方式，不增加工作流类型。

```sh
./bin/agentflow up -f examples/openspec.yaml --run openspec-try-1 --json
```

启动前修改 `workflow.openspec.change` 为本次独立需求的名称。`defaults.cwd` 和
`workflow.openspec.project` 均相对于 YAML；默认 `..` 为本仓库。
配置、产物门禁和恢复规则见 [OpenSpec 工作流](../docs/openspec-workflows.md)。

| 文件 | 工作流类型 | 用途 |
|---|---|---|
| [openspec.yaml](openspec.yaml) | `openspec` | 按产物依赖完成规格、设计、任务清单、apply 和 verify |
| [lead-routed.yaml](lead-routed.yaml) | `lead_routed` | main 根据每次回报动态选择下一位 worker 或结束 |
| [team.yaml](team.yaml) / [team.json](team.json) | `build_review` | 固定实现后独立审查，不通过退回本步 |
| [approval.yaml](approval.yaml) / [approval.json](approval.json) | `approval` | 各步骤独立配置审批人，可退回更早步骤 |
| [pipeline.yaml](pipeline.yaml) / [pipeline.json](pipeline.json) | `pipeline` | 固定 Agent 顺序，不插入独立审查 |
| [workflow.yaml](workflow.yaml) / [workflow.json](workflow.json) | `build_review` | 两步执行审查，OpenCode fresh 会话 |
| [native-codex.yaml](native-codex.yaml) | `pipeline` | OpenCode main + Codex worker，演示原生通信 |
| [native-claude.yaml](native-claude.yaml) | `pipeline` | OpenCode main + Claude persistent worker；真实成功模型闭环受 HTTP 403 阻断 |
| [orca.yaml](orca.yaml) | `build_review` | Orca 可见三角色分屏，OpenCode 实现与审查 |
| headless-*.yaml | `build_review`，省略 type 使用默认值 | 配合对应 `--headless-*` 标志，无 TUI 运行 |
| [single-opencode.yaml](single-opencode.yaml) | 无 workflow | 单席位启动 |

`build_review`、`approval`、`pipeline`、`lead_routed` 不具备 OpenSpec 的产物检查和依赖失效规则。
不能通过给已有 run 编辑源 YAML 完成迁移；新建 run 才会冻结新的 OpenSpec 配置。
