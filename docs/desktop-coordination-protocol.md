# 桌面主 Agent 协调闭环契约

机制依据：[Orca 文档与源码核对](plans/2026-12-10-orca-coordination-reference.md)。本轮只接通 `lead_routed`，主 Agent 和被派发 worker 均使用已确认原生绑定的 OpenCode。其他模板保留配置预览，不假装执行。

## 用户行为

用户创建工作角色后，不需要再次在主 Agent 协调模板中指派参与者。该模式使用当前工作会话内全部 worker 作为候选。主 Agent 查询当前角色职责，再决定实际派给谁。角色名不是路由算法，也不能把不合适的唯一 worker 强行当作任何任务的执行者。

角色清单从运行服务实时读取。主 Agent 启动后新增、改名、修改指令、删除工作角色，查询必须返回最新数据，不依赖启动快照。其他固定模板仍需按职责绑定执行者和审查者。

## 主从工具

通过 OpenCode 进程私有配置注入本机 MCP 服务。服务仅监听 loopback，随机调用凭据绑定 workspace、role、terminal instance 和原生 session；renderer 不持有凭据。关闭或替换该终端立即撤销凭据。不得用传入的 role ID 代替服务验证调用者身份。

最小工具：

- `agentflow_context`：本工作会话最新角色、名称、职责、工具、运行/忙闲状态、工作流类型和真实派发能力。
- `agentflow_dispatch`：仅主 Agent 可用，输入 `requestId`、`roleId`、`task`、`acceptance`。返回已持久化的 task/dispatch 身份及真实提交状态。
- `agentflow_report`：仅当前 worker 可提交属于自己的 dispatch。输入 `dispatchId`、`outcome` 为 `succeeded` 或 `failed`、`summary`、`evidence` 字符串数组。

查询无需访问目标项目代码。职责通过已保存的初始化提示词和固定规则提供。派发必须包含角色固定规则、任务正文、验收标准、报告工具用法和 dispatch ID。

worker 的任务正文通过原生 `prompt_async` 送入它已有的 session，不新建替代会话，不模拟键盘输入。完成报告提交到运行服务，服务持久化后通过主 Agent 原生 session 通知主 Agent。主 Agent 得到派发确认后结束当前回合，收到结果后继续汇总或派发下一项。

## 生命周期与持久记录

复用已有调度代码中的状态转换、原子记录、防重放与消息关联能力，provider 适配独立于 cmux。实现可选择拆出可复用组件，不能以第二个进程所有者绕开桌面服务。

本轮每个工作会话最多一个在途派发；同一 canonical 项目目录也不得存在两个自动派发。worker 原生会话忙时返回忙，不能将任务混入用户正在手动输入的回合。

canonical 项目路径必须由 Go 对实际项目目录规范化。项目 claim 与 request/dispatch 记录在同一持久化锁或事务中创建，跨工作会话竞争只有一个胜者。unknown 任务保留 claim，直到核对终态或用户明确中断；重启不能直接释放未知任务然后自动重派。

派发在原生提交边界再次检查精确 session 的 busy 状态，并持有覆盖检查与提交的终端输入 guard。guard 期间普通人工键入不得提交，终端渲染查询应答不能被误拦。不能获得输入所有权、不能确认是否存在未提交草稿时拒绝派发并说明原因，不得仅依赖先前 context 查询中的 idle。界面和工具需显示本次 worker 被占用的原因。

终端查询应答使用单独的 `terminal.respond`，params `{terminalId,data}`，preload 提供具名 `respondTerminal` 方法。Electron 与 Go 都校验完整数据仅包含受支持的 DA、DSR、CPR、颜色和窗口尺寸协议应答，拒绝普通文本、换行和任意控制序列。普通键入与粘贴继续走 `terminal.write`，由 Go 的输入 guard 决定是否可接受。不能仅通过 renderer 的禁用输入声称关闭竞态，也不能为渲染查询开放任意 PTY 写入通道。

Go 从实际 PTY 输出记录待答查询类别、次数和有限有效期。`terminal.respond` 必须对应同终端尚未使用的查询额度，每次只接受完整应答帧，不能跨普通输入片段拼接。无待答查询、混合文本、截断或迟到的应答拒绝。renderer 还需区分人工键盘与粘贴来源，不能把用户提交的合法形状 CSI 仅按正则自动改送应答通道。

焦点报告属于终端模式事件，不是人工草稿。Go 从实际 PTY 输出跟踪 DECSET/DECRST 1004，只在该终端启用焦点报告时接受完整 `ESC[I` 或 `ESC[O`，通过同一受限 respond 路径发送，不修改人工输入标记。模式关闭或终端替换后拒绝旧授权，混合文本一律拒绝。UI 中人工键盘、粘贴形成的字节仍不能仅凭形状绕过普通输入锁。

OpenCode 当前接入不提供可靠的 TUI 草稿查询。Go 对未能证明已提交或清空的人工输入保留未决标记；这类 worker 不能接受自动派发。错误说明必须指出是输入所有权未确认，并提供显式新对话的恢复路径，不能把状态标为“没有工作角色”。新对话重置草稿状态，不自动重做之前任务。

先持久化 request 和 dispatch，再做 provider 提交。相同 requestId 与相同内容只执行一次；内容不同报冲突。提交结果不确定时标记 unknown，不重发。报告按 task/dispatch、原生 session 与终端实例验证，过期结果不得完成新任务。重复同一报告返回原回执，不能重复通知。

通知主 Agent 不得打断它仍在执行的当前回合。等待原生 idle 后提交通知；通知失败保留结果，主 Agent 查询 context 可看到未汇总报告。不能因通知失败重做 worker 任务。

通知先持久化稳定 message ID 与提交意图。HTTP 超时或响应丢失是 unknown，不是明确失败；应按确切 message ID 查询 native session 对账，已存在则确认 sent。无法确认时保留 unknown，不自动再次提交通知。应用重启遵循同一规则，不能把旧 pending 通知当作未提交直接重发。

停止角色、删除会话和应用退出需要撤销工具权限、取消在途 HTTP、回收进程并保存中断/未知状态。重新打开不能自动重发旧派发。任务中的角色不得直接删除或更改 provider；先明确终止本次任务。

## 桌面可见状态

新增 JSONL `coordination.status`：params `{workspaceId}`，返回：

```text
{ supported:boolean, detail:string, tasks:CoordinationTask[] }
CoordinationTask {
  id:string, dispatchId:string, requestId:string, roleId:string,
  state:"pending"|"submitted"|"completed"|"failed"|"unknown"|"interrupted",
  task:string, summary:string, evidence:string[],
  notificationState:"pending"|"sent"|"failed"|"unknown"|"none",
  createdAt:string, updatedAt:string
}
```

返回最近 20 项，字段正文长度限制使完整消息小于 1 MiB。新增事件 `coordination.state`，params 为 `{workspaceId,status:<上述status>}`。不把事件顺序当作持久来源，get/status 查询可以重新对账。

界面在主 Agent 协调模式显示“自动使用当前工作角色”，不再让用户勾选已有角色。显示实际派发对象、状态、报告和通知结果。仅支持的工具与模板显示能力开启，其他情形显示明确原因。

## 必须验证

真实 Electron 与离线 provider 覆盖最新角色发现、任务到达确切原生 session、worker 报告回主 Agent、重复 request/report、忙闲/跨会话/旧实例拒绝、退出中断不重发。

真实 OpenCode 小任务验证主 Agent 在自己的终端收到用户需求后，查询角色、选择现有 worker、调用派发；worker 在其终端执行只读小任务并调用报告；主 Agent 无人工转交即可汇总结果。不得以导航标记或手动测试调用 dispatch 冒充模型自主工具使用成功。
