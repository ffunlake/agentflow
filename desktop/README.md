# AgentFlow 桌面协作工作台（D2）

独立的 Electron + React + TypeScript 应用，通过本地 Go sidecar 在 xterm.js 中显示真实 PTY。左栏管理 AgentFlow 工作会话，每个会话独立保存项目、角色、指令、布局和工作流配置。界面不依赖 Orca/cmux。

## 启动

需要 macOS、Node.js 22+、npm 和 Go。先在仓库根目录构建 host：

```sh
make desktop-host
cd desktop
npm ci
npm run build
npm run start
```

主进程默认启动根目录 `bin/agentflow-desktop-host`，可通过绝对路径覆盖：

```sh
AGENTFLOW_DESKTOP_HOST=/absolute/path/agentflow-desktop-host npm run start
```

从左栏新建工作会话，选择目录或输入本地绝对路径，并选择主 Agent 使用 OpenCode 或 Codex。服务直接保存所选工具，再首次启动；默认选项为 OpenCode。没有安装或启动失败时保留会话和角色，界面提供工具设置、启动重试与错误提示。Codex/OpenCode 需本机安装并登录。

- 通过左栏切换或打开已保存的会话。切换只改变视图，已有终端组件保持挂载，继续接收输出和退出状态。
- 角色位于当前会话内部。主 Agent 与工作角色均可配置工具、模型、初始化提示词、每任务规则。运行时可改名；停止后可更改工具和指令。Shell 不支持模型和 Agent 指令。
- 左右／上下拆分创建新角色；拖动分隔线或按方向键调整比例。拆分、隐藏与比例变化持久保存，不替换存活终端的身份。
- 隐藏／聚焦保留终端。停止结束进程；删除工作角色前确认并停止进程，再移除布局和图引用。主 Agent 没有删除入口。
- 关闭应用停止全部受控进程，配置由 Go 保存在用户数据目录。下次打开时可重新打开会话，主 Agent 请求启动，其余角色可手动启动。测试使用独立的 `AGENTFLOW_DESKTOP_DATA_DIR`。
- 角色状态区区分 CLI 运行、原生会话待确认、恢复能力与错误原因。原生 ID 不包含在配置保存请求中。恢复失败保留身份，只有用户确认“新对话”后才调用 fresh；不静默降级为新对话。
- 切换工具且已有原生会话绑定时，保存前会明确确认解绑，返回设置保留草稿；原生历史不会删除。Shell 提供单独确认的“启动新终端”，用于用户显式开始新的终端环境。
- 工作流页选择 AgentFlow 内置协作方式并查看只读中文流程预览。主 Agent 协调模式自动发现当前全部工作角色，不需要再次勾选参与者；主 Agent 通过实时工具查询职责后选择合适角色。其他固定模式仍绑定角色，包括实现与独立审查、顺序流水线、执行与审批、OpenSpec small-team。顺序流水线可排序；审批仅配置最小单步骤，OpenSpec 不提供任意 schema 编辑器。
- “任务状态”页读取服务的实际协调能力与最近任务，显示派发角色、提交状态、报告、证据和通知结果。当前执行范围为已确认原生绑定的 OpenCode 主 Agent 与 OpenCode worker、主 Agent 协调模板；其他工具和模板仅配置预览。提交或通知结果未知时明确标记，不自动重发。报告来源由服务验证，界面不把终端静默或进程退出当成任务完成。
- 自动任务处理中禁止 worker 普通键入与粘贴，终端查询应答通过窄 `terminal.respond` 通道保持。xterm 公开 onData 不带来源元数据，前端通过 DOM 捕获标记用户输入；服务的待答查询白名单、次数、期限、手动草稿和派发原子 guard 是权威边界。
- 主 Agent 负责理解任务、安排角色和汇总结果，不直接承担实现。设置页显示协调职责，并说明停止后重启原对话才会加载修改后的指令；提示词本身不代表通信已发生。
- 旧版自定义图仅保留用于兼容，选择模板后必须确认替换才清空原节点和连线；取消保留旧配置和本次绑定草稿。新会话默认主 Agent 协调，当前工作角色自动成为候选；没有工作角色时提示添加，不会替用户创建角色。其他固定模板仍需绑定相应职责。删除角色会清除相应绑定并保留模板类型。
- 会话删除会先停止全部角色，再删除 AgentFlow 配置；项目代码和 provider 历史保留。停止未确认时保留会话并刷新实际运行状态。
- 有未保存的提示词或工作流草稿时，退出和重载必须选择返回编辑或明确丢弃。取消退出不会先停止服务或终端，也不会自动覆盖冲突草稿。

## 验证

```sh
npm run typecheck
npm test
npm run test:smoke
```

`test:smoke` 先构建，再通过 Playwright Electron API 启动真实应用和真实 Go host，**不是浏览器页面测试**。测试需要可访问 macOS 图形会话；host 不存在时会失败。测试将 OpenCode/Codex 的 PATH 替换为临时 stub，并隔离数据目录，不调用付费模型。OpenCode fixture 提供本地 Basic Auth HTTP 与 Shell PTY，保存精确 session ID 和项目目录，用于验证绑定协议；Codex fixture 使用 Shell。stub 仅验证桌面和协议集成，不能证明真实 provider 恢复能力。

Electron 首次启动可能需要下载运行时。若 GitHub 网络不可达，可以在本机安装时指定 `ELECTRON_MIRROR=https://npmmirror.com/mirrors/electron/`；安装器仍以 Electron 包内 checksum 验证下载。本仓库不修改 npm registry 或全局配置。

验收场景覆盖两个工作会话、默认不可删除的主 Agent、提示词保存、同项目会话隔离、递归分屏、隐藏保留终端、拖动／键盘调比例、五模板选择与角色绑定、只读流程语义、顺序调整、旧图替换确认、模板配置重启留存、Codex 首次启动选择，以及会话删除和应用退出回收。D1 回归继续覆盖延迟订阅的尾部输出与快速 exit、重载使旧终端 ID 失效、异常服务退出及两次重载后阻止替代服务。目录通过真实界面输入，未自动操作系统目录选择器。

交互回归还覆盖缺角色与同人自审提示、删除角色清除模板绑定、运行事件和切换视图保留模板草稿；工具未安装的修复入口；切换 provider 的解绑确认；Shell 显式 fresh；未保存提示词的退出／重载取消；原生绑定 pending 期间退出和重载的 PID／进程组回收。

单元测试补充跨管道 chunk UTF-8 解码、JSONL 行限制、启动缓存截断提示、exit 保留、协议参数边界、配置与运行身份隔离和布局树变换。截图与失败 trace 位于忽略的 `test-results/`。

Shell smoke 使用 `/bin/sh` 避开个人启动插件，输入使用 Playwright 键盘事件；中文输出由实际 shell 生成。中文输入法、粘贴组合行为和原生目录选择器仍需人工验收。

真实 OpenCode 的无模型验收另行显式运行：

```sh
npm run test:provider
```

此入口使用本机实际 OpenCode，不替换 PATH，在临时空项目与独立 AgentFlow/XDG 目录中创建导航标记；不向模型发送任务。它要求 xterm 显示确切会话标题，核对停止重启、应用重启后的同一原生 ID，并只读检查 `/agent` 的 primary agent 指令。截图与脱敏证据放在 `test-results/provider/`。协议接收选择请求和实际可见导航是不同断言，失败不得记作恢复通过。

真实模型协调需要另行显式运行：

```sh
AGENTFLOW_ALLOW_MODEL_CALLS=1 npm run test:coordination
```

此入口使用本机已配置的 OpenCode 模型，在临时空项目进行一次小型只读目录核验；会产生真实模型调用。可用 `AGENTFLOW_COORDINATION_MODEL` 显式指定已配置模型，不自动换模型或 fresh 重试。测试仅从主 Agent 的真实终端提交一次需求，要求主 Agent 自主调用 context/dispatch、现有 worker 调用 report、主 Agent 汇总；通过原生消息工具记录与持久化任务状态核对，不直接调用派发 API 替代模型决策。证据位于 `test-results/coordination/`。

2026-12-10 真实任务验收通过：OpenCode 主 Agent 在启动后发现新增 worker，自主派发只读目录核验。worker 在原 session 中执行检查并调用报告工具，服务通知主 Agent，主 Agent 在原 session 汇总。最终任务为 completed、通知为 sent；用户只提交一次需求，没有手动转交结果。详见 `docs/evidence/desktop-coordination-20261210.md`。

## 尝试自动协调

正常关闭旧版应用，在仓库根目录运行 `make desktop-run` 加载新版运行服务与指令。打开原工作会话后启动主 Agent 和需要的工作角色，全部使用 OpenCode，并等待原生会话确认。

工作流选择“主 Agent 协调”。已存在的工作角色自动成为候选，不需要再次勾选。角色初始化提示词写明职责，然后在主 Agent 终端输入任务，例如“请安排后端开发只读梳理当前项目的模块和调用关系，等报告后汇总”。主 Agent 实时查询角色并决定人选，不要求用户指定 role ID。

“任务状态”页显示实际派发对象、任务结果和通知状态。worker 正在处理用户手动任务或输入区存在未决草稿时，派发明确拒绝，不会混入同一回合。不能核对草稿为空时，界面提供确认后另开对话的恢复入口；不会自动丢弃原对话或重新执行未知任务。

2026-12-10 macOS 验证：真实 OpenCode 1.19.5 已通过三次可见会话检查（标题与按原生 ID 派生的唯一 AFVIEW 标记）、停止重启和应用重启后同一 session ID、primary agent 指令读取以及全部已登记 PID／进程组回收；消息历史只含一条 user 导航标记，没有 assistant 模型回复。Codex 真实原生恢复尚未通过验证；日常 Codex fixture 结果不替代该验证。

## 进程边界与已知限制

`electron/main.ts` 只管理窗口、窄 IPC 和自有 host。`electron/preload.ts` 在隔离沙箱中暴露具名方法；renderer 没有 Node、任意 IPC、文件系统或外部导航权限。main 校验发起页面、参数、JSONL 响应／事件和结果形状。

stdout 使用流式 UTF-8 解码；单行限 1 MiB。常规请求限 10 秒，role.start/fresh 为 provider 建立与核对身份预留 45 秒；最多 256 个在途请求。未订阅终端的启动输出每个最多 256 KiB、最多 256 个队列，同时保留最终 exit；超出输出缓存时显示截断提示。xterm 保留 5000 行滚动历史。会话列表读取摘要分页，完整配置在打开时读取。常规终端 I/O 无网络服务；OpenCode 的原生身份绑定使用服务管理的本地接口。

重载／renderer 崩溃不恢复终端：冻结旧页面请求，关闭旧 runtime，确认 shutdown 完成和 host 退出后才创建替代 runtime。旧 ID 和缓存失效，不自动重开 Agent。应用退出优先请求 shutdown，再关闭 stdin，超时仅对自己创建的 host 执行有限 TERM/KILL 等待。停止或协议异常会保留诊断；**host 退出不等于所有 PTY 回收已确认**，失败时不启动替代服务。外部 SIGKILL、操作系统崩溃、主进程强杀时的完整回收不在 D1 强保证范围。

协议以 `docs/desktop-v2-protocol.md` 的 workspace/role RPC 为准，并保留 D1 终端 I/O。角色运行事件只更新运行状态，不覆盖正在编辑的配置。保存使用 revision，冲突时保留草稿并提供显式重新加载入口。

除上述 OpenCode 主 Agent 协调闭环外，其他模板自动执行、通用暂停接管和 skill 强制门禁尚未提供。原生会话恢复能力取决于服务中的 provider 适配与实际身份校验，界面不以 CLI 存活作为恢复证据。未进行应用签名、安装包和双架构分发。
