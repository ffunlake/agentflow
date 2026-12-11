# AgentFlow 桌面版一期设计

## 目标与已确认决策

AgentFlow 是独立的 macOS 桌面应用。用户打开本地项目，在应用内运行原生 Agent 终端，动态添加或删除角色，并通过可视化连线配置角色之间的工作流。

已确认：

- Electron 提供桌面窗口，React 提供界面，Go sidecar 提供本地运行服务。
- 一期提供分屏、动态角色和用户定义工作流三项能力。
- 原生 CLI 显示在应用自己的终端中，不依赖 Orca 或 cmux 管理窗口。
- 主 Agent 是系统默认角色，打开项目后自动加入，不要求用户创建。
- 主 Agent 是协调入口，负责接收用户任务、按工作流派发并汇总结果。
- 用户可配置主 Agent 使用的工具和模型，但不能删除主 Agent。
- 工作角色由用户动态添加、改名和删除。UI、Review、Backend 都只是示例。
- 除主 Agent 外，所有角色之间的工作流由用户配置。
- 左侧导航列出 AgentFlow 工作会话，不列出角色终端。
- 用户可以新建多个 AgentFlow 会话，并重新打开已有会话。
- 每个 AgentFlow 会话独立保存项目路径、主 Agent、工作角色、终端布局和工作流配置。
- 主 Agent 和工作角色均可配置初始化提示词，包括每次任务前使用指定 skill 的指令。
- 关闭桌面应用时停止其 Agent 进程，保存原生 session ID，下次打开时优先恢复原对话。
- 所有角色共享当前 AgentFlow 会话绑定的项目目录。修改代码的任务顺序执行。

暂用以下实现默认值，不能将它们描述成用户已经逐项确认：

- 自动任务逐个执行，支持具名结果分支和有限循环，不包含并行合流。
- 运行中的配置冻结。角色和连线编辑保存在草稿中，下次运行生效。
- 先适配 Codex 和 OpenCode。终端可以启动不代表自动协作协议已经通过验证。
- 切换左栏会话只切换视图，已运行的任务继续执行。需要暂停时由用户显式操作。
- 多个工作会话使用同一实际项目目录时，代码修改任务仍需在运行服务中协调，不能因会话隔离而并发改写。

## 进程与数据所有权

```text
React renderer
  → 窄 Electron preload API
  → Electron main
  → JSONL 本地 RPC
  → Go sidecar
      ├─ PTY 与子进程
      ├─ Agent 会话适配
      ├─ 工作流规则与调度
      └─ 配置、事件与运行记录
```

Electron main 只管理应用窗口和 sidecar。Go 是 Agent 进程的唯一所有者。renderer 不获得 Node、文件系统或任意 IPC 通道访问权限。

关闭或隐藏终端视图不改变 Agent 会话。停止会话、删除角色和隐藏面板是不同操作。调整大小传递到原 PTY，不重新创建进程。

终端字节流用于显示。结构化 Agent 结果用于自动流转。终端不再输出、出现提示符或进程退出都不是业务成功事件。

## 三项产品能力

### AgentFlow 工作会话

AgentFlow 工作会话是用户打开和切换的顶层对象。左栏列出会话名称和项目路径，并提供新建、打开和重命名操作。打开会话后，中间工作区显示该会话的画布与终端。

角色属于当前工作会话，只显示在会话内部的角色面板中。切换工作会话不把角色当成顶层会话，也不把一个会话的角色、布局或工作流混入另一个会话。

每个工作会话保存稳定 ID、显示名称、项目目录、主 Agent 设置、工作角色、布局、工作流草稿及运行记录。各 CLI 的原生 session ID 单独保存在角色运行绑定中，用于恢复 Agent 对话。

切换工作会话的默认行为是切换视图，运行服务继续管理后台任务，不因点击导航自动暂停工作流。此行为是实现建议。回到该会话时，界面显示实际存活状态。关闭整个应用时停止全部工作会话的 PTY/CLI 进程，但保留可恢复的原生 session ID。

AgentFlow 会话 ID、角色 ID、CLI 原生 session ID 和本次终端实例 ID 分开保存。恢复对话会创建新进程和终端实例，不能沿用旧 PID 或将恢复对话当成自动重新执行中断任务。原生 ID 在确认后及时落盘，不能只在窗口关闭瞬间获取。

### 分屏

使用可递归的二叉布局树。叶子引用稳定角色 ID；分支包含方向、比例和两个子节点。支持左右拆分、上下拆分、拖动分隔线、聚焦和隐藏。布局变化不改变终端实例身份。

### 默认主 Agent 与动态工作角色

主 Agent 是项目工作区中的固定入口角色。首次打开项目时，应用自动添加主 Agent 卡片和终端，不要求用户手动创建。主 Agent 可选择已安装的 Codex 或 OpenCode 工具，并配置模型与协调指令。主 Agent 不能删除；用户可以停止或重启它的会话。

用户可动态添加工作角色。每个角色包含稳定 ID、名称、职责、Agent 工具和可选模型。改名不改变 ID，删除后重建同名角色使用新 ID。

主 Agent 和工作角色都提供初始化提示词编辑器。提示词可以定义职责、工作范围和每次任务前调用的 skill。保存提示词不执行其中的命令；通过对应工具支持的原生配置或消息接口将指令交给 Agent。Shell 不支持 Agent 提示词，不把提示词当成 shell 命令执行。

初始化与每次任务规则需要分开处理。初始化提示词在新对话建立时应用；恢复原对话不重复提交初始化任务。每次自动派发时附加当前角色的固定工作规则，包括指定 skill 的要求。skill 必须在该 Agent 的运行环境可访问，提示词指令不能等同于已调用成功。只有可验证的调用证据才能报告 skill 已执行；强制门禁需要另行实现。

角色定义、运行会话和面板布局分别保存。删除草稿角色时同步处理引用连线；当前运行保留自己的快照与结果归属。主 Agent 不计入可删除工作角色。

### 内置工作流选择与预览

用户选择 AgentFlow 已有的五类 workflow，并绑定实际工作角色。界面展示只读流程预览，不再要求拖动节点、编辑出口或手工连线。

- `lead_routed`：主 Agent 协调。每次工作角色回报后，由主 Agent 决定下一步。
- `build_review`：实现与独立审查。不通过退回实现。
- `pipeline`：按用户指定的工作角色顺序流转，最后交回主 Agent。
- `approval`：执行与审批。执行者和审批者不能是同一角色。
- `openspec`：采用已实现的 small-team 预设，先任务说明，再实现与独立验证。

角色名称不决定模板职责。用户从当前工作会话中选择实现者、审查者、审批者或参与顺序。缺少合适角色时提示添加角色，不自动创建虚构角色。切换模板后立即更新预览，保存才改变持久配置。旧版自定义图在确认替换前保留。

具体配置和兼容规则见[桌面内置工作流契约](../desktop-workflow-presets.md)。桌面自动派发尚未开放，模板保存与校验不能被描述为已执行工作流。

## 暂停、接管与结果校验

- 调度暂停只冻结后续派发。当前任务仍可执行，结果仍需校验并持久化。
- 继续时执行已保存的待派发边，不重做已完成任务。
- 接管先冻结自动调度，再等待当前任务结束或确认停止。
- 自动运行时，普通任务输入受接管控制。原生权限交互属于当前任务。
- 人工接管增加控制代际。旧任务结果不得推进新的控制状态。
- 审查对象发生代码变更时，旧审查结论失效。
- 结果绑定 run、role、session、dispatch 和 generation。`outcome` 必须属于节点声明的出口。
- 未知提交结果、无效结果和中断都保留原身份，不能自动重发。

首个终端切片不实现自动工作流，因此不会声称拥有上述调度能力。

## 与现有 Go 代码的关系

可复用布局树、角色字段、确定性状态转换、SQLite 事务、原子 outbox 和回执防重放原则。具体入口见 `internal/layout`、`internal/config`、`internal/loopcore`、`internal/store` 和 `internal/runtime`。

现有运行路径要求 cmux 或 Orca，且 workflow 含固定 lead 假设。动态图不是现有 workflow 的直接配置映射。需要新增桌面入口和图规则，拆出依赖窗口宿主的会话校验。

Codex 当前路径通过 queue 派发，由同版本 app-server 读取结果；可见线程依赖 cmux 检查点。OpenCode 当前路径使用可见 TUI 的私有 HTTP 服务。两者都必须重新验证桌面 PTY 与原生接口指向同一会话和回合。

## 技术选择与参考

Electron 提供与项目需求相符的窗口、键盘、打包和进程隔离机制。React 与 xterm.js 用于首个界面和终端；工作流画布计划使用 React Flow。Go PTY 库须支持 macOS 输入、输出、resize、信号和退出回收。

Go sidecar 复用既有核心，避免立即移植持久化和运行规则。代价是维护本地 RPC、服务生命周期和双架构打包。若以后更换服务实现，应保留同一进程所有权与协议边界。

本次核对的上游版本：

- Orca：`22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6`。
- T3 Code：`0923c440905207e6e924d87db074eb22909031f0`。

参考：

- [Orca package.json](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/package.json)
- [Orca PTY 生命周期](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/main/daemon/pty-subprocess/native-pty-spawn.ts)
- [Orca 布局树](https://github.com/stablyai/orca/blob/22b4c67ebc6d2f1e9b42460fa63f2d32e3a9e1e6/src/shared/workspace-layout/terminal-topology/terminal-pane-layout-tree.ts)
- [T3 Code 架构与所有权](https://github.com/pingdotgg/t3code/blob/0923c440905207e6e924d87db074eb22909031f0/docs/internals/01_architecture.md)
- [T3 Code 终端适配](https://github.com/pingdotgg/t3code/blob/0923c440905207e6e924d87db074eb22909031f0/apps/server/src/terminal/NodePtyAdapter.ts)
- [T3 Code Ghostty 渲染层](https://github.com/pingdotgg/t3code/blob/0923c440905207e6e924d87db074eb22909031f0/apps/web/src/terminal/ghostty/README.md)

这些来源支持桌面与运行服务分层的选择，不构成对 AgentFlow 性能或兼容性的实测。
