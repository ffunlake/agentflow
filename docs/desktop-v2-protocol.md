# 桌面第二版共同契约

第二版实现会话导航、默认主 Agent、可编辑角色指令、持久化和工作流画布配置。工作流执行不由画布模拟。没有可验证的原生会话绑定时，必须显示恢复不可用。D1 的终端协议和退出清理保持有效。

## 分工与协议所有权

Go 拥有持久化、角色配置、原生 session 绑定和 PTY。Electron 管理 sidecar 和窄 IPC。UI 编辑配置并调用服务，不能用 localStorage 代替后端存储。单个 sidecar 同时管理所有工作会话，切换左栏只切视图，不停止后台进程。

Backend 编辑 Go 文件与本契约的 Go 实现。UI 编辑 `desktop/`，负责 TypeScript schema、Electron 接线和界面。契约变动先通知主协调和另一方，禁止单方面改字段。

## 数据结构

所有字段均使用下列 camelCase，JSON 不省略空字符串或空数组。时间用 RFC3339 字符串。

```text
Workspace {
  id: string, name: string, project: string,
  revision: integer >= 1, createdAt: string, updatedAt: string,
  roles: Role[], layout: Layout | null, workflow: Workflow
}
Role {
  id: string, kind: "main" | "worker", name: string,
  tool: "shell" | "codex" | "opencode", model: string,
  initialPrompt: string, taskRules: string
}
Layout = {kind:"leaf",roleId:string}
  | {kind:"split",id:string,axis:"horizontal"|"vertical",
     ratio:number,first:Layout,second:Layout}
Workflow {
  nodes: {roleId:string,x:number,y:number,outcomes:string[],instruction:string}[],
  edges: {id:string,source:string,outcome:string,target:string}[],
  maxDispatches: integer 1..1000
}
RoleRuntime {
  workspaceId:string, roleId:string,
  state:"stopped"|"running"|"exited"|"unknown",
  terminal: OpenResult | null,
  nativeSessionId:string, resumeSupported:boolean,
  detail:string
}
WorkspaceView {workspace:Workspace,runtimes:RoleRuntime[]}
WorkspaceSummary {id:string,name:string,project:string,revision:integer,
  createdAt:string,updatedAt:string}
```

`target` 是角色 ID 或特殊值 `$end`。图入口为唯一 `kind:main` 角色。草稿允许缺少连线，保存不能误称图已经可执行。独立 `workflow.validate` 检查完整图，返回错误列表；无运行入口。

初始主 Agent 的稳定 ID 为服务生成，名称“主 Agent”，工具默认 `opencode`。没有安装时保留角色和终端占位，展示启动失败并允许选择 Codex；不能静默改为 Shell。新会话返回主 Agent 和叶子布局，前端自动请求启动主 Agent。重开已有会话按已保存身份请求启动，不自动新增其他工作角色。

Shell 不接受 model、initialPrompt 或 taskRules，界面禁用并解释。Agent 指令必须通过原生参数或配置作为数据传递，不能拼入 shell 命令。初始化提示词与每任务规则各 32 KiB 上限，角色名 1..120 字符，单会话最多 64 个角色。

## 新增 JSONL 方法

以下沿用 D1 的 `{id,method,params}`、`{id,result}` 或 `{id,error}` 外壳。

| method | params | result |
| --- | --- | --- |
| `workspace.list` | `{cursor?:string,limit?:integer}` | `{workspaces:WorkspaceSummary[],nextCursor:string}` |
| `workspace.create` | `{name,project}` | `WorkspaceView` |
| `workspace.get` | `{workspaceId}` | `WorkspaceView` |
| `workspace.save` | `{workspace:Workspace}` | `WorkspaceView` |
| `workspace.delete` | `{workspaceId}` | `{}` |
| `role.start` | `{workspaceId,roleId,cols,rows}` | `RoleRuntime` |
| `role.stop` | `{workspaceId,roleId}` | `RoleRuntime` |
| `role.fresh` | `{workspaceId,roleId,cols,rows}` | `RoleRuntime` |
| `workflow.validate` | `{workspaceId}` | `{valid:boolean,errors:string[]}` |

前端为新增工作角色生成 UUID，保存完整配置。save 必须使用最新 revision，成功后 revision 加一。冲突返回 `REVISION_CONFLICT`，不覆盖他人的更新。保存时验证主角色 ID 与 kind 不变、不可删除；活跃角色不可删除或更改其 tool、model、initialPrompt、taskRules。先停止再编辑；改名和布局可在运行中保存。删除会话必须先回收它的全部终端，失败则保留配置。

list 默认每页 20，limit 范围 1..50；nextCursor 空字符串表示结束。按稳定 ID 排序，cursor 是上页最后一个 ID，不对内容做模糊匹配。list 只返回摘要，get 才取完整配置。完整 WorkspaceView 的 UTF-8 JSON 编码不超过 768 KiB，save/create 写前检查配置与当前 runtime 封装，超限 `WORKSPACE_TOO_LARGE`，不修改版本或持久化。运行 detail 限 1024 字符，原生 ID 限 200 字符。保持全部 RPC 响应小于原 1 MiB JSONL 帧上限；不是只按各提示词独立长度判断。

运行绑定不包含在前端提交的配置中。workspace.save 不允许前端伪造原生 session ID。role.start 已运行则返回同一 terminal，不创建重复进程。role.fresh 必须显式由用户选择新对话，先停止旧进程，不能因 resume 失败自动调用。

`workspace.delete` 删除的是当前 AgentFlow 工作会话，禁止删除项目代码或原生 provider 历史。服务先冻结该工作会话的新启动请求，再并发停止全部受控终端并确认回收，之后才删除保存的配置。任何角色停止未确认时，整个会话配置与原生绑定保留，返回 `CLEANUP_UNCONFIRMED`，客户端重新 get 展示各角色的实际状态；不能丢掉仍存活或未知终端的寻址信息。未运行的其他工作会话不受影响。

项目路径、workspace ID、角色 ID 和主角色 kind 属于持久身份，不允许 save 修改项目路径、替换主角色或客户端改写 createdAt。新工作会话可指向同一 canonical 项目路径，但不能混用角色与终端绑定。

## 工作流校验

后续用户反馈将默认交互改为选择内置 workflow 并查看预览。模板配置、主 Agent 协调指令和初始化工具选择以[增量契约](desktop-workflow-presets.md)为准。以下 nodes/edges 规则仍用于读取第二版已保存的自定义图，不再作为默认编辑界面。

保存草稿时校验基本结构：节点引用本会话角色、节点 roleId 唯一、边 id 唯一、数字有限、坐标可序列化、maxDispatches 在范围内。节点出口名非空且唯一；边 source/target 必须存在，target 也可为 `$end`，边的 outcome 必须属于 source 的出口。相同 source/outcome 不可连接多个目标。草稿允许出口未连线和未参与的角色。

`workflow.validate` 在此基础上检查：主 Agent 必须有唯一节点且从它出发；所有图上节点都可从主节点到达；每个已声明出口恰有一个目标；至少有一条可达 `$end` 的路径；每个可达节点都能到达 `$end`，避免只有封闭循环而没有出口。主节点可作为其他节点的返回目标，它仍只有一个角色节点。允许带退出路径的循环，maxDispatches 是全运行的新派发总预算，不以图无环作为校验条件。

角色存在但未放入图时，不报错。空图可保存，validate 返回主节点缺失错误。`errors` 每项使用 `workflow.nodes[序号].outcomes: 原因` 或 `workflow.edges[序号].target: 原因`，全图问题用 `workflow: 原因`。没有执行能力时，只能显示“配置校验通过”，不能显示“执行成功”。

Go 使用用户级 Application Support 私有数据目录，环境变量 `AGENTFLOW_DESKTOP_DATA_DIR` 可为测试覆盖。持久化需原子写入、版本和单实例锁。JSON 或 SQLite 由 Backend 决定；不覆盖已有 D1 运行文件，不写目标项目的规则配置。

## 事件与终端归属

保留 `terminal.output`、`terminal.exit`。新增：

```json
{"event":"role.state","params":{"workspaceId":"...","roleId":"...","state":"stopped","terminal":null,"nativeSessionId":"","resumeSupported":false,"detail":"..."}}
```

事件 params 为完整 RoleRuntime。Go 完成新绑定或退出更新后发送。`role.start` 响应先于本次终端及 role.state 事件；state running 时 terminal 必须非 null。原生 ID 确认后立即持久化，不只在关闭时保存。

启动先返回 CLI 与 terminal 的 pending 状态，响应后立即启动 PTY reader 和 reaper，使真实终端可以处理 TUI 查询与绘制。随后异步完成原生绑定，并发送 role.state 更新。不得在 reader 和 renderer 建立之前阻塞等待 TUI 已显示。绑定使用总期限和可取消上下文；stop、fresh、删除会话、shutdown、stdin EOF 都必须取消并等待相关绑定任务，不留下额外进程或让旧任务写入新绑定。

`/tui/select-session` 的 true 是选择请求已被接受，不是可见完成确认。绑定与恢复只能在可见 TUI 的后置条件通过验证后标记 resumeSupported；真实终端仍显示 home 时不得报告恢复成功。失败通过 role.state 的 detail 显示，已保存的原生 ID 保留，不自动 fresh。

`running` 仅说明 CLI 进程存活。nativeSessionId 尚未确认时可为空，但必须显示“原生会话待确认”，resumeSupported 为 false。确认原生 ID 后发新的 role.state。不能仅凭 PID 存活显示“恢复成功”。

Electron 在成功 role.start/fresh 后登记 terminal ID，再允许 write/resize/subscribe。role.start 获取已运行 terminal 不应清空其输出。隐藏会话的 terminal 组件保持挂载或使用有界缓存，不能在后台切换时丢失 exit 状态。

响应与事件由同一个 JSONL 读取器按顺序处理。启动响应到达后至 IPC promise 返回 renderer 前的事件，main 仍使用 D1 有界缓存按 terminalId 保存，订阅时依次交付 output 和 exit。role.state 按 workspaceId+roleId 更新内存缓存并转发；客户端刚打开会话时 get 返回最新快照，后续事件覆盖运行状态，不覆盖配置草稿。未知 ID 不可据此向任何终端发输入。

## 恢复与能力诚实性

OpenCode 原生 session 使用确切 ID；Codex 使用确切 thread ID。不得匹配最近会话、全局最新文件、角色名称或同目录的其他会话。支持每种工具的恢复前都必须验证项目路径与 provider 的原生身份。

首版可以对未适配工具返回 `resumeSupported:false` 和原因，但不能把普通重新启动标成恢复成功。有已保存 ID 但验证失败时返回 `RESUME_FAILED`，保留该 ID，用户可显式选择新对话。

每次工作固定 skill 的提示属于 Agent 固定指令，能否强制执行取决于原生配置与可验证调用记录。第二版可保存这些规则并让已适配工具使用，不能声称已实现工作流派发或 skill 强制门禁。

## 验收

真实 Electron 测试覆盖两个工作会话、默认主 Agent、不可删除、工作角色编辑与提示词保存、会话切换不串状态、布局和图重新打开保持、校验图错误、正常退出杀全部终端、重启配置恢复。原生 session 恢复分工具记录真实验证，不能以 stub 代替 provider 通过。日常 smoke 用 Shell/stub 保持无模型调用。
