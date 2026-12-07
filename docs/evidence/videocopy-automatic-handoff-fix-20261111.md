# videocopy 自动交接故障修复与验证

日期：2026-11-11。

## 原始故障证据

原 run：`videocopy-qwen-20261111-182108`。

保留目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-videocopy-qw-887c92c7b405`。

只读检查 state.db 与 OpenCode 会话得到：

- 正式 builder dispatch 为 `OU5AVGXEISJNZVIDG5TBX3DXW3`，游标一直停在 revision 1 / EXECUTING。
- delivery 为 QUEUED，attempt=0，排队原因 SEAT_BUSY。没有 MESSAGE_SENT，也没有 reviewer dispatch。
- builder 会话只有启动角色消息，没有带 dispatch ID 的正式任务，却已执行开发并输出完成摘要。
- builder 最终对象是顶层 summary/evidence/status，未遵循所需的嵌套 handoff 协议，也没有正式 dispatch 关联。该摘要不能被安全地当作工作流结果。
- 主 agent 在首次 drain 失败后主要执行状态/收件箱查询和等待。原协调器不持续重查排队任务，查询状态本身也不会推进。

根因是启动职责和任务混淆、流转依赖主 agent 的前台调用、提交与完成混在同一调用中。不能由“共享目录出现成果”推断工作流已收到结果。

## 实现

- managed OpenCode worker 启动只发送 READY 检查，具体角色要求随正式 dispatch 注入，fresh 会话同样如此。启动与 transport 使用同一选择规则。
- 常驻 CMUX up/coordinator 接受新工作流事件后持续调度。排队忙碌会重查，结果待完成会等待，收到结构化结果后推进下一 dispatch。
- OpenCode Submit 在 paste/Enter 确认后保存 pending capture 并返回；WorkflowReply 按 dispatch marker 找到 user turn，只收取其已结束的 assistant child。
- 完成证据经原子替换保存后再严格验证 JSON；格式错误通过 WORKFLOW_RESULT_INVALID 暴露，未知提交不重发。
- workflow status 返回当前持久 dispatch、发送次数、排队原因及最近自动收取诊断。
- 重开 owner、只查 status、重放历史事件仍不执行旧任务。显式 drain 可启用当前 owner 的持续推进；main 决策、暂停、耗尽和 stop 门禁保留。

## 真实 fresh 会话问题

首次真实 smoke 中，builder 已被正确收取并进入 REVIEWING，但 reviewer 的 `/new` 重置等待超时。现场显示 OpenCode 已回到空白页，cmux checkpoint 仍是旧 session。OpenCode 1.19.5 直到新页收到第一条 prompt 才创建新 session。

修复为 `/new` 后发送无业务动作的 READY prompt，再等待新 session 绑定和空闲确认。fixture 同步改为懒创建 session，避免再次用不真实的 fixture 掩盖此问题。

## 真实三分屏验收

组合与 videocopy 一致：main/Codex、builder/OpenCode persistent、reviewer/OpenCode fresh。

最终成功 run：`autoflow-fix-b-20261111`。

run 目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-autoflow-fix-d47ac78fa205`。

独立临时工作目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/opencode/agentflow-autoflow-20261111`。

任务先写 `draft\n`，reviewer 必须退回，builder 修改为 `approved\n` 后再审查。验证期间只查询状态和证据，没有手工转发任务或代写 worker 结果。

state.db 的 WORKFLOW_ADVANCED 序列：

| revision | actor | event | phase |
| --- | --- | --- | --- |
| 1 | main | start | EXECUTING |
| 2 | builder | handoff | REVIEWING |
| 3 | reviewer | changes | EXECUTING |
| 4 | builder | handoff | REVIEWING |
| 5 | reviewer | approve | COMPLETED |

四条正式 assignment 均 SENT、attempt=1。reviewer 首次审查 target_generation=2，第二次审查 target_generation=3，两个新 session 不同，reset_phase 均 READY。最终 result.txt 内容是 `approved\n`，状态查询 diagnostics 为空。测试用协调器及 workspace 在验收后关闭，run 证据保留。

## 自动化验证

- `go test ./... -timeout=5m`：全部通过，包括 integration/e2e。
- `go test -race ./internal/runtime ./internal/coordinator -run 'TestWorkflowAutomatic|TestCMUXWorkflowAutomaticFreshReviewAndChangesWithoutDrain' -count=1 -timeout=45s`：通过。
- `go vet ./...`、`git diff --check`：通过。
- 关闭 RunAutomatic 的调度分支后，TestWorkflowAutomaticQueuedPendingChangesAndCompletion 稳定失败在 revision 1 / EXECUTING；恢复实现后通过。
- IPC 回归只发送一次 start，连接结束后仅调用只读 status，验证 fresh reviewer 的 changes → builder → fresh reviewer approve 全程，无 drain 依赖。
- 补充覆盖 startup 不携带可执行业务要求、原生结果 pending、忙碌排队恢复及非法结果不重派。

验收使用隔离的小文件任务，没有重跑 videocopy 的付费视频分析。原 videocopy 的历史摘要未被补造成正式交接；其它工具组合没有在本次真实 smoke 中重新验收。
