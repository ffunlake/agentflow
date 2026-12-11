# 依据 Orca 补齐真实协调通路

## 当前问题

用户已经创建“后端开发”，主 Agent 却要求用户添加角色。桌面后端只在启动时生成 `workspaceCoordinatorContext`，后添加的角色不会更新已运行模型的静态指令。默认 `lead_routed.workers` 还独立于角色清单，新增角色不等于绑定，产生重复配置。

除此之外，当前桌面只有配置和终端 I/O，没有主 Agent 可调用的派发工具、worker 的报告入口或运行时完成通知。因此修复静态提示词不能让两个终端实际通信。

## 已核对的 Orca 机制

本轮核对官方文档、已安装 Orca 版本匹配指南，以及公开源码提交 `22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6`。

| 机制 | 原始证据 | AgentFlow 应借鉴的边界 |
| --- | --- | --- |
| 模型协调与运行时分开 | 官方 orchestration 的 Run 不负责自动调度；协调者调用 task/worker/dispatch 命令 | 模型判断交给谁，运行服务执行和记录实际派发 |
| 复用已有 worker | 官方 `worker-start --terminal <handle>` 与 `dispatch --task ... --to ... --inject` | 角色创建后可直接发现、复用，不要求用户重复指派 |
| 完整任务前导 | `workers/launch/worker-dispatch-preamble.ts` | 明确当前任务、范围、身份与报告方式，不把角色提示词当任务 |
| 持久化任务说明 | `workers/launch/dispatch-brief-delivery.ts` | 从当前保存的任务/派发记录生成任务包，而不是依赖聊天历史猜测 |
| 带身份的回传 | preamble 包含 taskId、dispatchId，并要求 worker_done | 每次尝试绑定正确工作角色与会话，旧结果不能完成新任务 |
| 消息与唤醒 | 官方 send/check；`mailbox/routing/mail-wake-invocations.ts` | 结果经过运行时投递并唤醒主 Agent，不要求用户复制粘贴 |
| 运行状态与身份 | `crew/orchestration-dispatch-context.ts` | 界面展示实际 task/dispatch 所属和状态，不把输入接受当执行完成 |

这不代表 Orca 提供了一个按角色中文名称自动分类任务的独立算法。已有证据表明，协调者模型结合任务、能力和上下文调用运行工具，Orca 承担通信和生命周期管理。

## 拟实施的最小闭环

此闭环已实现并通过一个真实 OpenCode 只读任务，当前状态见[验收记录](../evidence/desktop-coordination-20261210.md)。本节保留与上游机制的设计对应关系。

首先覆盖用户截图中的 OpenCode 主 Agent 与现有 OpenCode worker，默认 `lead_routed`。其他模板继续保留配置预览，不能默认为执行已接通。

1. 默认协调模式自动发现当前工作会话的所有 worker。动态增删角色立即体现在查询结果中，不要求再次编辑 workers 绑定。
2. 主 Agent 每次派发前调用只读工具查询最新角色、职责、会话状态与可用通信能力。启动时的角色摘要不是唯一信息源。
3. 主 Agent 调用派发工具，传入选定角色、任务、范围和验收条件。运行时验证同一工作会话、会话身份、工具能力和忙闲状态。
4. 运行时保存 task 与 dispatch，再通过 OpenCode 原生接口送入对应可见 session。正文附报告工具和派发身份。
5. worker 调用报告工具提交结果，服务验证身份并保存。结果投递到主 Agent 原生 session，主 Agent决定下一步或向用户汇总。
6. 所有工具只操作 AgentFlow 自己的运行服务，不调用 Orca，也不通过模拟键盘输入代替 provider 消息。

工具可采用进程私有 MCP 或受控 CLI 通道。选型需要根据当前 Go sidecar 和 provider 接口验证，不照搬 Orca 的整套 IDE。核心要求是动态发现、真实派发、可验证回传和运行时通知。

## 验收必须证明的行为

- 主 Agent 启动之后新增 worker，查询仍能看到最新角色及职责。
- 只有一个合适 worker 时，主 Agent 不要求用户再次创建或绑定角色。
- 一个只读分析任务真正到达 worker 的既有 session，并显示在对应终端。
- worker 的带身份报告到达主 Agent，用户无需手动转交。
- 拒绝跨工作会话访问、过期报告、重复派发和不支持的 provider。
- 应用退出和恢复保持已有进程清理、不自动重发未知任务的规则。
- fake provider 证明协议边界；真实模型最小任务才能证明模型会选择并使用工具，不能以无模型导航测试替代。

## 原始来源

- [Orca orchestration 官方说明](https://orca.dev/docs/cli/orchestration)
- [Orca 第一次多 Agent 使用流程](https://orca.dev/docs/first-session)
- [worker dispatch preamble](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/main/runtime/orchestration/workers/launch/worker-dispatch-preamble.ts)
- [持久化 dispatch brief](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/main/runtime/orchestration/workers/launch/dispatch-brief-delivery.ts)
- [消息唤醒](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/main/runtime/orchestration/mailbox/routing/mail-wake-invocations.ts)
- [dispatch 状态投影](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/main/runtime/orchestration/crew/orchestration-dispatch-context.ts)
