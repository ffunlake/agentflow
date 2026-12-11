# 桌面主从协调验证记录

## 问题与参考依据

用户已创建工作角色，但主 Agent 报告角色为空并要求重复添加或指派。原因有两项：启动时角色上下文是旧快照；`lead_routed` 的候选绑定与工作角色清单分开维护。桌面版同时缺少可供主 Agent 调用的真实派发和报告工具。

本轮核对了 Orca 官方 orchestration 文档、安装版本指南和公开源码。模型负责查询上下文后决定人选；运行时负责工具调用、任务与派发记录、报告和唤醒。源码引用及区别见[参考记录](../plans/2026-12-10-orca-coordination-reference.md)。

## 实现目标

只接通 OpenCode 主 Agent 与已有 OpenCode worker 的 `lead_routed` 闭环。用户创建工作角色后自动成为候选，不必二次勾选。固定实现审查、流水线、审批和 OpenSpec 模板仍保持明确配置范围。

主 Agent 每次调用 `agentflow_context` 取得最新角色职责，使用 `agentflow_dispatch` 选择并派发。worker 通过 `agentflow_report` 报告，运行时将结果交回主 Agent 的既有原生会话。不得用手动复制粘贴或测试代码直接调用派发，冒充模型自主使用工具。

## 当前状态

已完成本轮范围并通过真实任务验收及独立复核。支持范围是 OpenCode 主 Agent、OpenCode 工作角色和主 Agent 协调模板，其他工具或模板不能据此宣称可自动执行。

- [x] 核对 Orca 官方资料与 dispatch preamble、stored brief、mail wake 源码。
- [x] 冻结动态工具、身份范围、持久化和事件契约。
- [x] 主 Agent 与 worker 的 MCP 工具注入和原生派发实现。
- [x] 幂等、跨会话拒绝、输入 guard、同目录互斥和退出恢复测试。
- [x] 真实 Electron 中的一次用户任务自主选择 worker 并回传。
- [x] 独立审查与最终集成检查。

## 最终结果

- `make check` 通过，覆盖原有 CLI 与新增桌面服务。
- `make desktop-check` 通过，包含类型检查、9 项单元测试和 10 项真实 Electron 离线协议测试。
- 完整 `go test -race ./internal/desktop/...` 及后续终端协议补丁的 race 回归通过。
- 正常本机配置下，真实 OpenCode 无模型恢复和中文草稿输入验证通过。
- `AGENTFLOW_ALLOW_MODEL_CALLS=1 npm run test:coordination` 通过，1 项真实模型闭环，不是 stub。
- 独立审查确认本轮已报问题关闭，未发现遗留 P1/P2。

真实任务使用本机已配置的 `openai/gpt-6.1-sol`。测试在主 Agent 启动后添加只读目录核验员，先核对其原生绑定和空闲状态，然后只向主 Agent 的终端提交一次简短中文任务。模型自主查询最新角色、派发检查；worker 在其原 session 运行只读 Python 命令并通过工具回报条目数 0；运行服务通知主 Agent，主 Agent 自动汇总。

| 证据 | 值 |
| --- | --- |
| main session | `ses_d9fc1c13cffe9E9b7XX34cSqkh` |
| worker session | `ses_d9fc1bd59ffe2T7f983TpzO7xK` |
| dispatch | `cb3668e4-030d-48ba-8f8b-dc66e67bd1c8` |
| 任务终态 | `completed` |
| 通知状态 | `sent` |
| 汇总标记 | `AF_COORDINATION_FINAL` |

原生消息中存在 main 的 context/dispatch、worker 的 report，以及回到 main 的汇总。测试未直接调用派发 API 代替模型决定，也未手动复制 worker 输出。退出后登记 PID 和进程组均已回收。

原始 JSON、两张截图和 Playwright 结果保存在本地忽略目录 `desktop/test-results/coordination/`，重跑可能覆盖。主协调与 Review 均已读取结果和实际工具记录。历史失败诊断记录如下，不能把先前局部通过回溯称为已通过真实闭环。

## 验收方式

### 协议与生命周期

离线 provider 测试分别验证最新角色查询、任务写入正确 session、原生 message ID 关联、报告身份、过期 token、request/report 去重、忙闲输入冲突、跨工作会话和同目录互斥、退出中断，以及通知已接受但响应丢失的 unknown 对账。

### 真实任务

在临时空项目中创建一个 OpenCode 主 Agent 和工作角色。在主 Agent 启动后添加工作角色，只向主 Agent 输入一次只读小任务。证据须包含模型的 context/dispatch/report 工具记录、工作角色终端中实际任务、同一个 dispatch 的持久结果、主 Agent 的原生汇总消息，以及退出后登记进程已回收。

该验收需要真实模型请求，必须与此前无模型导航和恢复测试区分。不能以 stub 或测试直接调用 provider 接口代替模型选择角色。

本轮真实模型任务仅针对临时项目的只读检查。各失败尝试及原生调用情况保留在下方诊断记录，不将成本为零或无模型导航等同于真实任务通过。

## 审查跟踪

以下问题来自独立代码审查，尚不能因已有离线 happy path 通过而忽略：

| 问题 | 修复要求 | 状态 |
| --- | --- | --- |
| 已完成手动历史被当作未提交草稿 | 根据精确 user/assistant 回合关联区分已完成历史与当前未决输入 | 已修复，Review 定向测试通过 |
| 停止失败后 MCP 权限仍可用 | 先撤销凭据和取消请求，再清理进程；报告提交前再次验证实例 | 已修复，Review 定向测试通过 |
| Shell/Codex 无查询状态导致 respond 失败 | 所有受控 PTY 都支持受限终端查询应答，不依赖协调身份注册 | 已修复，Review 定向测试通过 |
| 清空但未提交的草稿仍阻止派发 | 明确提示输入所有权未确认，提供保留历史的显式新对话恢复入口 | 显式新对话恢复路径已加入，非原地草稿识别 |
| 主 Agent 长时间忙导致通知停在 pending | idle 后可继续调度 pending 通知；unknown 按 message ID 对账不重发 | 已修复，Review 定向测试通过 |
| 凭据撤销后普通写入绕过仍有效的任务输入锁 | 根据终端输入状态而非有效 token 路由，并在关闭意图后拒绝普通输入 | 已修复，Review 独立 race 复验通过 |
| 迟到的提交回执覆盖先到的完成报告 | 仅在记录仍为 unknown 时更新提交状态，保留已完成或失败终态 | 已修复，Review 独立 race 复验通过 |

真实 MCP 首启曾出现认证弹窗和导航确认失败。该轮没有输入任务，也没有模型调用，不记作真实协调通过。认证和工具发现通过后，才运行临时项目中的最小只读模型闭环。

## 真实测试与输入验证进展

正常本机配置的无模型 provider 测试已通过：首次打开、停止重启和应用重启均显示确切 AFVIEW 标记和同一原生 session，MCP 连接与工具发现通过。

其后真实协调测试未形成预期 user 任务：测试点击终端输出区域后输入并按 Enter，原生消息中没有任务正文，仅出现对导航标记的 assistant 回复。该轮实际模型为 `openai/gpt-6.1-sol`，返回记录 cost 为 `0.0098873`；没有 worker 任务，也没有派发工具调用，不能记录成自主协调通过。

UI 随后在无模型 input probe 中聚焦主终端的 `textarea.xterm-helper-textarea` 并逐字符输入唯一正文。底部 composer 与无障碍文本都出现完整正文；未按 Enter，Ctrl+u 取消后原生消息 ID 集合未变，没有新增 user 或 assistant。修订的真实协调用例将在提交后先核对新增原生 user 消息正文完全等于输入任务，再检查派发和报告。

主协调完整 `go test -race ./internal/desktop/...` 已通过。独立审查额外复验了关闭期输入锁和提交回执的终态条件更新，两个定向 race 用例通过。主协调 `make check` 与 `make desktop-host` 也已通过，最新服务供修订后的真实任务测试使用。

真实任务测试先核对原生 user 消息正文，再判定是否调用派发工具，避免把焦点错误或导航标记回复当成有效任务；最终结果见上方。

### 中文输入与首次真实工具调用

测试中的 `keyboard.type` 未完整传入中文；`insertText` 又被 xterm 读屏模式的输入事件条件忽略。改为正确聚焦 xterm textarea 后走终端粘贴事件，中文草稿无模型验证通过：完整正文可见，取消后原生消息不变。长粘贴会被 OpenCode 折叠，最终改用简短中文只读任务；视觉文本比对去除 TUI 每行装饰，提交后仍要求原生 user 消息与任务正文精确相等。

此后首次有效任务已进入主 Agent。实际模型主动调用 `agentflow_agentflow_context`，但 MCP 服务返回 `invalid tool call`，没有创建 dispatch，worker 未收到任务。这是协议解析兼容缺陷，不是模型未尝试协调。后端已修复标准 `tools/call` 元数据解析，并保留严格业务参数校验。

后端已补标准 `_meta` 处理，并在 `prompt_async` 明确传递进程专属 agent，独立审查和定向 race 测试通过。随后的真实任务中角色查询成功，主 Agent 读到了在它启动后创建的 worker。

真实 OpenCode 1.19.5 的状态接口在会话空闲时返回空 map。修复前这被误当作未知状态；现根据确切 session ID 与项目目录验证存在后判定空闲，retry 仍为忙。该语义经过本机无模型探测和回归验证。

下一次真实查询发现零人工输入的 worker 被标为有草稿。核对 xterm 源码和实际 Electron IPC 后，发现自动焦点、DECRQM 模式查询、OSC4 调色板回执，以及纯无按键鼠标移动被当作普通输入。前后端已根据真实查询或启用模式处理这些完整协议帧，未直接清除用户草稿。按钮、拖拽、粘贴与普通文字仍走原输入保护。各项修复通过独立 race 复验后，真实任务闭环通过。

## 当前限制

- 自动执行只覆盖 OpenCode `lead_routed`。Codex、实现审查、流水线、审批和 OpenSpec 的桌面自动执行尚未验收。
- 无法可靠核对空草稿时，明确阻止派发并要求用户确认新的对话，不以猜测复位输入所有权。
- 未确认提交保留 unknown，不自动重发；重新打开配置不等于恢复执行中任务。
- 真实任务验收证明了一个只读任务的完整往返，不构成任意并发任务、原生权限弹窗或任意模型均通过。
- 没有应用签名、公证、双架构或系统崩溃下完整进程监督的新增验收。
