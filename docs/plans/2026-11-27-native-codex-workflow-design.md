# Codex 原生工作流通信

## 目标

可见 cmux 工作流中的业务消息不再经过 `cmux agent message/inbox`。OpenCode worker 继续使用自身 TUI 的 Session HTTP API；Codex worker 使用原生 `codex queue` 投递，并用同版本 stdio app-server 读取 thread 历史和结果。cmux 仅创建分屏、保存 surface 绑定，并核对当前可见的原生 session/thread。

本轮覆盖 OpenCode 与 Codex。Codex 仅支持 `session: persistent`。Claude 或其它没有原生 adapter 的 workflow recipient 在启动时失败，不回退到 cmux 消息。显式旧 `cmux-send/inbox` 命令可以保留，但 workflow 不调用它。

Codex 0.172.0 的 `queue` 命令只接受 `--message`，没有 stdin 或文件参数。因此任务正文不会经过 cmux，但会在 `codex queue` 子进程存活期间出现在本机 argv 中。该边界不提供针对同机进程观察者的 prompt secrecy。

## 架构

协调器创建一个按 logical agent 委派的 session adapter router。OpenCode seat 使用现有 `CMUXOpenCode`；Codex seat 使用新的 `CMUXCodex`。router 实现现有的 inspect、reset、submit、submission reconciliation 和 workflow result collection 接口。

Codex TUI 通过 cmux 官方 wrapper 启动，以登记可见 thread checkpoint；wrapper 不承载业务消息。协调器使用同一个 Codex 二进制启动自有的 `codex app-server --stdio` 子进程，建立有界、可重连的 JSON-RPC v2 客户端，不依赖可能版本不同的全局 daemon。启动时从 cmux 的只读 resume checkpoint 取得可见 thread ID，再用 app-server `thread/read` 核对 thread、cwd 和状态。该绑定写入现有 seat `native_session_id`。

## Codex 派发

每个 AgentFlow dispatch 派生一个确定性的 `clientUserMessageId`。在任何原生写操作前，私有 receipt 保存 logical seat、dispatch ID、client message ID 和预期 thread。

1. cmux resume checkpoint 确认目标是当前可见 Codex thread。
2. `codex queue --thread <id> --message <prompt>` 将任务写入该原生 thread。
3. stdio app-server 分页读取 thread items，按 `AgentFlow dispatch ID` 找到对应 turn。
4. workflow runner 读取 completed turn 的最终 `agentMessage`，不读取 cmux inbox。

若 `codex queue` 回执丢失，不重放写操作。协调器用 `thread/items/list` 查找包含确定性 dispatch marker 的 user message 和所属 turn。只有持久 thread 历史能恢复 turn ID。

## 结果采集

结果恢复以持久 API 为准，不依赖通知。协调器分页读取 `thread/turns/list` 和 `thread/items/list`，只接受绑定 thread 中匹配 turn ID 的结果。turn 必须为 `completed`；`failed` 或 `interrupted` 返回明确错误。

最终文本优先使用 phase 为 `final_answer` 的最后一条 `agentMessage`。旧记录没有 phase 时，使用 completed turn 中最后一条 `agentMessage`。文本继续经过现有严格 workflow JSON 校验，非法结果不推进工作流。

## 故障与恢复

stdio app-server 连接失败、协议方法缺失、thread 不匹配或 visible checkpoint 不一致时失败关闭，不切换到 cmux 消息。子进程 EOF 只表示读取连接丢失；重连并重新 initialize 后，从持久 thread 历史恢复。

AgentFlow 在 native write 前保留原有 durable claim。未知结果不授权自动重发。认证信息、provider 响应正文和完整任务正文不进入公共诊断。

Codex `fresh` 在创建 workflow 之前被拒绝，避免留下无法完成的 `RESET_REQUESTED`。OpenCode 保持已有 fresh/persistent 能力。

## 验证

测试使用 fake Codex queue、fake stdio app-server 和 fake cmux，不调用真实模型。覆盖 initialize、thread inspection、queue 投递、pending、完成、失败 turn、回执丢失、重连、重复关联、错误 thread 和非法 workflow JSON。

混合工具验收使用 OpenCode main 与 Codex worker。fake cmux 遇到 `agent message` 或 `agent inbox` 时立即失败；只允许 surface resume/read-screen 等可见性命令。真实 YAML E2E 进一步验证 Codex TUI 显示 dispatch、模型返回结构化 handoff、app-server 历史收集结果，并且 journal 中 cmux 业务事件为零。
