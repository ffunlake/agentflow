# 默认会话 API 通信修复与真实验收

日期：2026-11-12。本报告记录 API 路径验证及随后 vc02 暴露的问题。早期闭环完成不能证明可见分屏已正确切换；以接下来的现场纠正和修复边界为准。整体其它工具组合仍保留各自验证边界。

## 后续现场纠正：vc02 默认首页未切换

随后用户启动 `vc02` 时发现 builder/reviewer 分屏停在 OpenCode 默认首页。API 已执行任务，cmux checkpoint 也正确，但这些证据不能证明 TUI 已实际导航。此前报告据此宣称可见会话验证充分，结论过宽。

现场重复调用 select-session 后，原有 builder 会话立即显示已进行的读取、规划和代码修改，未重发任务。确认是导航事件返回成功与实际画面显示不同步；启动时事件可能早于 TUI 消费，因此单次 HTTP true 和 hook checkpoint 均不构成显示确认。

补充修复：创建会话时指定唯一的短标题标识，确认 cmux read-screen 的实际画面显示该标题后才派发。若尚未显示，只重发导航到同一 session 的指令，不创建新会话或重复模型请求。20 秒内仍未显示则明确报错。回归 fixture 模拟“首次选择返回 true、checkpoint 已更新，但画面仍为首页”，原代码失败；修复后会等待导航成功，且首页不会被报告为 ready。

该 run 的 builder 完成后另有 evidence 格式差异：原始 handoff 的 evidence 是 reference/description 对象列表。原报告完整保留，收取器现在将这种明确格式规范化为字符串引用，不推断测试通过、改变 kind 或代写验收。未知字段、空引用和重复字段仍拒绝，派发提示同时给出完整的字符串列表示例。新 coordinator 接回原 `vc02` 后直接收取已完成的交付，推进到 revision 3 / main 决策，无需重新执行开发。

原现场后续 journal（UTC）：

| 时间 | revision | actor / event | 结果 |
| --- | --- | --- | --- |
| 07:21:13 | 2 | main / dispatch | builder 原始任务 |
| 07:29:58 | 3 | builder / handoff | 新解析器接受保留的原报告 |
| 07:32:02 | 4 | main / dispatch | fresh reviewer；实际画面已显示新会话并执行 |
| 07:37:30 | 5 | reviewer / handoff | 程序自动接收独立审查 |
| 07:38:15 | 6 | main / complete | COMPLETED；diagnostics=[] |

该 run 目录为 `/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-vc02-a65a331d415c`。builder/reviewer 的正式 assignment 都为 SENT、attempt=1，reviewer 为 generation 2 / reset READY。实际工作是网页与 CLI 桥接，独立审查回传 37 项离线测试和隔离浏览器验收结果。

人工介入边界：曾手动重发原 session 的界面导航，重新编译并替换 coordinator；还向 main 发过一条恢复状态通知（发送时 reviewer 已派出）。没有重发业务任务、代写 worker 回执或代替 main 作审查/结束决定。这是“修复后原现场恢复并完成”的证据，不是从启动开始零干预成功的证明。用户要求优先分析并修复原现场，因此没有另起小任务来替代此结论。

检查记录：`go test ./... -timeout=4m` 全部通过；`go vet ./...`、`git diff --check` 和针对 API/显示确认/结果解析/重开恢复的 race 测试通过。新增回归 `TestCMUXOpenCodeAPIWaitsForRenderedSessionAfterAcknowledgedSelection` 在改动前实际失败（仅一次 selection 即误报 ready），修改后通过。`TestNativeWorkflowEvidenceReferencesPreserveWorkerReport` 验证保留原文、规范化明确证据对象且拒绝歧义字段。

## 修复依据

### 多轮审查结果已到，main 仍报告等待

vc02 的后续 Bug 任务在 revision 15 已收到第二轮 reviewer，revision 16 才完成。核对 main 的原生 Codex rollout 得到：

- 08:05:37 UTC，第二轮 handoff 入库；08:05:38，`workflow wait` 的 shell 进程 86981 正常退出并包含第二轮审查报告。
- main 没有及时收取该后台 shell 的最终 stdout；08:07:53 仍向用户声称等待第二轮。
- 08:07:56，main 自行摘要 status 时误读 `workflow.last_agent` / `workflow.handoff`；实际字段位于 `workflow_current` 或 `workflow.cursor`，因此摘要丢掉回报者和结论。
- 08:08:02 才收取进程 86981 的输出，08:08:58 执行 complete。已有多次完整状态输出因重复长正文触发工具截断。

这是 main 消费后台工具输出与状态表达的问题，第二轮回复没有丢失，也没有第二轮专属派发规则出错。

通用修复采用同一交接视图：managed CLI 默认在顶层返回 revision、next_action、awaiting_actor、last_agent 和 latest_report，去掉重复的 wire 正文。全文仍保留，摘要截断会显式标记并提供读取命令。精简视图适用于 start/wait/status/decide，外部完整 JSON 保持兼容。

同时修正决策信号来源：`awaiting_actor` 从持久的当前派发收件人推导，接受初始任务后、回复入库后、重开协调器后和旧 revision wait 均可立即返回。调度线程缓存不再覆盖该事实。程序仍不推断 approve、也不替 main 决策。

回归覆盖四次实现/审查交接、缓存缺失/陈旧、重开、旧 revision wait、长报告下控制字段保持可读、managed wait 到 main 后退出，以及完整报告查询兼容。这个修复保证命令返回的交接状态明确一致；不能据此保证 LLM 必然及时轮询宿主工具的后台进程句柄。主 agent 指令要求收取后台 wait 的最终输出后再描述状态。

本次 `make check`（依赖校验、vet、全量测试与最终构建）及交接相关 race 检查通过。完成态的原 vc02 已用最终二进制重开 coordinator，managed `workflow wait --json` 立即返回 revision=16、next_action=REPORT_COMPLETION、last_agent=reviewer、latest_report 为第二轮结论，diagnostics=[]。没有发新业务任务或通知 main 催办；此现场查询验证返回契约，不冒充另一轮无人干预业务验收。日志为系统临时目录 `opencode/agentflow-handoff-contract-check.log`、`opencode/vc02-handoff-contract-coordinator.log`。

原 run `vc01` 已收取 builder handoff，进入 revision 2 / REVIEWING；fresh reviewer 已创建并绑定，但提交停在 SUBMIT_REQUESTED，结果文件为空。原实现丢弃了具体提交错误，不能从现有证据追溯究竟是 paste 还是 Enter 失败。旧窗口和协调器后来已不存在，本次未伪造原 run 的回执或改写其状态。

另一个独立问题是原 task 要求 HTTP 接口和上传预览页面，冻结角色与 acceptance 却仍是旧的单视频 CLI 目标。通信成功本身不能弥补这个范围错配。

## 实际实现

- `CMUXOpenCode` 使用可见 OpenCode TUI 自带的认证 loopback HTTP server。没有另起隐藏的工作会话。
- 启动创建空会话；fresh 使用 session create + tui/select-session，并核对 cmux 的可见 checkpoint。启动不调用模型回答 READY。
- 派发用 prompt_async；关联消息 ID 在发送前写入私有结果凭据。结果通过 API 读取，要求 parent/session 对应且 final 已完成，非法 JSON 不推进。
- HTTP 回执丢失时查询原消息 ID，可确认则继续；不再次发 prompt。诊断保留方法、路径、HTTP 状态码，省略认证与响应正文。
- 当前会话 generation 与 pane 启动注册分开：新会话沿用原 pane，重开 coordinator 可识别已绑定的 busy fresh reviewer。
- managed main 的 start/wait/decide 自动使用环境身份并读取并发 fence，正常使用无需复制 revision、generation 或 dispatch ID。旧参数兼容。
- 新默认路径不再粘贴业务任务、模拟 Enter、发送 `/new` 或查询 OpenCode 内部 SQL。现有 AgentFlow store 仍负责任务、消息与去重记录。
- videocopy 根 `agentflow.yaml` 改为 main 中心调度的通用团队；旧配置保存在 `agentflow.qwen-legacy.yaml`。固定 build_review 等流程作为可选模式保留。

设计边界见 [实施说明](../plans/2026-11-12-session-api-simplification.md)。

## 本机原生能力确认

OpenCode 版本：1.19.5。以原生 TUI 的 `--hostname 127.0.0.1 --port` 开放其自身 API。实际调用 session create 和 tui/select-session 后，cmux 的 resume checkpoint 与返回 session ID 一致。后续真实运行同时核对派发绑定、可见 session 及 API 结果。

每个 worker 使用独立随机认证值，仅存在 process environment 和私有 endpoint 文件，未写入业务 prompt、layout 参数或此报告。

## 真实长回执、退回及重开验收

- Run：`api-acceptance-20261112`。
- Run 目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-api-acceptan-6d4ae34e6ffc`。
- 工作目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/opencode/agentflow-api-acceptance`。
- 配置和产物：`team.yaml`、`result.json`、`evidence.md`、`review-attempt-1.md`、`review-attempt-2.md`。

首次 builder 必须写 draft，reviewer 必须独立退回。builder 收到实际退回后改为 approved 并加 reviewer_feedback_fixed=true，fresh reviewer 再核对文件批准。两次 builder summary 分别为 4,820 与 5,341 字符，覆盖较长中文 handoff 的收取与再派发。

持久 journal 的实际序列：

| revision | actor | event | phase |
| --- | --- | --- | --- |
| 1 | main | start | EXECUTING |
| 2 | builder | handoff | REVIEWING |
| 3 | reviewer | changes | EXECUTING |
| 4 | builder | handoff | REVIEWING |
| 5 | reviewer | approve | COMPLETED |

四条正式 worker assignment 全部 SENT、attempt=1、channel=opencode-session-api。reviewer 两次审查分别是 generation 2 / `ses_e31ac8d2cffeUjqujyiHYGFvBo`、generation 3 / `ses_e31aa1da5ffeW1NJk0NwpKhlAv`，reset_phase 均 READY。最终 cmux 可见 checkpoint 为第二个 session。

第一次审查已提交时，停止该 run 的 up/coordinator，保持 worker 原生进程与分屏，再用同 run 的 coordinator 重开。重开后自动继续并完成余下流转，没有手动转发任务或补写 worker 结果。测试结束后停止隔离 coordinator 并关闭其 workspace，run 与产物证据保留。

## videocopy 真实项目与 main 自主调度

- Run：`vc-api-20261112`。
- Run 目录：`/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-vc-api-20261-d1cc286c863b`。
- 当前 workspace：`workspace:1000070033`，UUID `CAEB6394-6978-49EC-9EC7-74FB869EADE6`，保留供继续工作。
- 使用项目新的 `lead_routed` 配置。验证任务仅要求离线自测、现有产物检查和独立审查，未要求实施 HTTP/网页功能。

main 的真实动作序列：

| revision | actor | event | recipient / result |
| --- | --- | --- | --- |
| 1 | main | start | main 决策 |
| 2 | main | dispatch | builder |
| 3 | builder | handoff | 交回 main |
| 4 | main | dispatch | fresh reviewer |
| 5 | reviewer | handoff | 交回 main |
| 6 | main | complete | COMPLETED |

两条 worker 派发均 SENT、attempt=1；reviewer 使用 generation 2 的新会话。main 的决策通知通过本地 IPC 处理，不是额外的 worker 模型派发，其 delivery 的 attempt=0 不表示失败。

实际项目报告：

- `/Users/funlake/Projects/videocopy/docs/evidence/agentflow-api-builder-check.md`：31 项离线自测通过，JSON 两阶段和 Markdown 渲染一致；记录执行命令、输出和哈希。
- `/Users/funlake/Projects/videocopy/docs/evidence/agentflow-api-review.md`：fresh reviewer 独立重跑 31 项，结果与 builder 一致，记录测试前后项目快照无变化和完整限制。

本次没有新增付费视频推理。复用现有 outputs，两个 worker 各自写独立报告。没有修改生产源码或原始视频。

最后用最终构建的二进制重开 videocopy coordinator，只查询 status，返回：

```json
{"status":"WORKFLOW_STATUS","runtime_communication":"VERIFIED","phase":"COMPLETED","revision":6,"diagnostics":[]}
```

此 coordinator 与项目分屏保持运行。`VERIFIED` 表示该 owner 已确认可见 session API 通信；任务结果仍以 phase 和独立证据判断，不代表其它工具组合均通过。

## 自动化检查

- `make check`：格式、依赖下载及完整性校验、go vet、所有 package 测试、integration/e2e 和构建均通过。
- `go test -race ./internal/runtime ./internal/coordinator ./internal/cli -run 'TestWorkflowAutomatic|TestCMUXWorkflowAutomatic|TestOpenCodeAPI|TestManagedWorkflowDecision|TestCMUXOpenCode' -count=1 -timeout=60s`：通过。
- `git diff --check`：通过。
- API 回归覆盖：pending、无关 parent 不消费、非法 final 不推进、HTTP 拒绝保留诊断、接受后丢失回执不重发、busy fresh reviewer 重开后继续、managed CLI 自动解析身份和 fence、启动不调用模型且认证不进入 argv。

日志保存在系统临时目录 `opencode/agentflow-api-make-check.log`、`opencode/agentflow-api-final-tests.log`；真实项目最后的 coordinator 日志为 `opencode/videocopy-api-final-coordinator.log`。源码和文档未提交或推送，保留会话开始前已有的未提交工作。

## 验证范围

本次真实验收针对本机 Codex lead + OpenCode 1.19.5 workers、persistent builder / fresh reviewer，以及协调器在原生任务已提交后重开的恢复。尚不能据此声称 Codex/Claude worker 的默认原生会话 API、所有 CLI 版本、端点进程崩溃或会话切换中任意时刻崩溃均已验证。旧 vc01 保持原失败证据；新 run 验证替换后的通信路径，不是将旧任务改记为完成。
