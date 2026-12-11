# AgentFlow

让实现 Agent 完成任务，独立审查 Agent 检查结果；有问题就退回修改，通过后交付。

## 桌面版开发预览

桌面版采用 Electron＋React＋Go sidecar，目标是自有终端分屏、动态角色和可配置工作流。
第二版提供工作会话导航、主 Agent、可编辑角色提示词与固定规则、配置持久化、原生终端分屏和内置工作流选择。新建会话时可选择主 Agent 使用 OpenCode 或 Codex；工作角色可选择 Shell、Codex 或 OpenCode。主 Agent 协调模式自动发现当前工作角色，无需重复绑定。OpenCode 主 Agent 与 OpenCode worker 已接通真实工具派发、报告和自动汇总；其他四类模板仍提供配置与预览。

需要 macOS、Node.js 22+、npm 和 Go 1.25+。在仓库根目录运行：

```sh
npm --prefix desktop ci
make desktop-run
```

运行桌面验证：`make desktop-check`。真实 OpenCode 的无模型恢复验证使用 `npm --prefix desktop run test:provider`。Codex 原生会话恢复尚未验证。
详见[桌面使用说明](desktop/README.md)、[桌面设计](docs/plans/2026-12-10-desktop-v1-design.md)和[阶段计划](docs/plans/2026-12-10-desktop-v1-implementation.md)。
当前验证证据见 [D1 桌面终端记录](docs/evidence/desktop-d1-20261210.md)。
第二版验证进度见 [D2 记录](docs/evidence/desktop-v2-20261210.md)。
主 Agent 协调职责与模板选择更新见[修复记录](docs/evidence/desktop-workflow-presets-20261210.md)。
自动协调的实现依据和真实任务验证见[Orca 机制对照](docs/plans/2026-12-10-orca-coordination-reference.md)与[协调验收记录](docs/evidence/desktop-coordination-20261210.md)。

## 快速启动

需要 macOS、cmux 或 Orca，以及已安装并登录的 Codex 和 OpenCode。Orca 入口与能力范围见 [Orca 使用说明](docs/orca.md)。下面会下载 Apple Silicon 版本；Intel Mac 请把链接末尾改为 `agentflow_darwin_amd64`。

也可以在 [GitHub Releases](https://github.com/ffunlake/agentflow/releases/latest) 选择 Intel/Apple Silicon 二进制并下载校验文件。

```sh
git clone https://github.com/ffunlake/agentflow.git
cd agentflow
mkdir -p bin
curl -fL https://github.com/ffunlake/agentflow/releases/latest/download/agentflow_darwin_arm64 -o bin/agentflow
chmod +x bin/agentflow
```

小团队使用新入口（当前从源码构建；已发布旧版可能尚无 init/start）：

```sh
make build
./bin/agentflow init --project /absolute/path/to/my-project
./bin/agentflow workflow explain --project /absolute/path/to/my-project
./bin/agentflow start --project /absolute/path/to/my-project \
  --change first-task --task "具体任务与验收要求"
```

默认流程是 **一份任务说明 → 实现并自测 → 独立审查**。不通过直接退回实现，最多 3 次尝试；
耗尽后交 main 汇报和等待决定。无需填写 schema 路径、context_dir 或分屏布局。
详见[小团队使用说明](docs/small-team.md)。高级 YAML 仍可用 `up -f examples/openspec.yaml`。

想从源码构建而不是下载二进制：安装 Go 1.25+，在仓库目录运行 `make build`。

停止时，在运行 `up` 的终端按 `Ctrl-C`；之后可在 cmux 中手动关闭 workspace。要重开同一个 run，使用 `up` 输出的 `run_dir` 启动 `coordinator --cmux-transport`，不要再次运行 `up`。

```sh
./bin/agentflow coordinator --run first-run --run-dir "/实际/run_dir" --cmux-transport --json
```

完整安装步骤、JSON 配置、运行目录和故障处理见[安装与使用说明](how-to-use.md)。新版本推送 `v*` 标签后会自动发布 macOS 两种架构的二进制和 `checksums.txt`。

## 工作流

当前源码支持五类工作流。`workflow.type` 选择流转规则，`agents` 定义参与角色，
`layout` 定义分屏。类型数量与角色数量、执行阶段数量无关。

| 类型 | 流转方式 | 适用任务 | 示例 |
| --- | --- | --- | --- |
| `openspec` | 按 schema 的产物依赖推进，bindings 指定执行者、可选审查者和退回目标；检查实际产物 | 需要任务说明、规格或设计产物的研发任务 | [openspec.yaml](examples/openspec.yaml) |
| `lead_routed` | 每个 worker 结果交回 main，由 main 决定下一次派发、修正或结束 | 需要根据中间结果调整安排的通用任务 | [lead-routed.yaml](examples/lead-routed.yaml) |
| `build_review` | 每步执行后交独立 reviewer；不通过退回本步修改 | 预先明确的实现与审查任务 | [team.yaml](examples/team.yaml) |
| `approval` | 每步指定审批人；可退回当前或之前步骤 | 多步骤办理与审批 | [approval.yaml](examples/approval.yaml) |
| `pipeline` | 按 `flow` 中的角色顺序交接，不插入独立审查 | 固定顺序的分析、实现、测试任务 | [pipeline.yaml](examples/pipeline.yaml) |

小团队默认使用 `init/start` 的 **small-team 模板**，底层类型为 `openspec`。
它包含 `task`、`apply`、`verify` 三个阶段，分别生成 task.md、实现并自测、独立审查。
small-team 是模板名称，这三个名称是阶段名称，都不是新增工作流类型。
需要完整规格流程时，使用 [OpenSpec 示例](examples/openspec.yaml) 生成 proposal、specs、design、tasks，再进入 apply 和 verify。

省略 `workflow.type` 默认使用 `build_review`。五类的字段、退回规则和启动命令见
[工作流类型说明](how-to-use.md#工作流类型)，全部示例见[示例索引](examples/README.md)。
已发布旧版可能只支持 `build_review`、`approval`、`pipeline`，使用新增类型前请从当前源码构建。

## 运行模式与限制

- **cmux：** 按布局创建分屏、保存 surface 绑定并核对可见原生会话。workflow 的任务正文和结果不经过 cmux 消息通道。
- **Orca：** 配置 `terminal: orca`，在已有本地 workspace 中创建新的角色 tab 和嵌套分屏，保存每个角色的终端句柄与进程身份。main 可使用 Codex/OpenCode，workflow worker 当前使用 OpenCode；支持 fresh/persistent。见 [示例](examples/orca.yaml) 和 [说明](docs/orca.md)。
- **原生通信：** cmux 中的 OpenCode worker 使用 Session HTTP API；Codex 使用原生 `codex queue` 和同版本 stdio app-server；Claude 使用原生 inbox Unix socket 和本次启动的私有 hooks。三种 worker 可混合，main 也可选 Claude。Codex/Claude worker 仅支持 `session: persistent`。Claude 可见模式要求空 args，使用正常 CLI 认证；接入方式和验收边界见 [Claude 使用说明](docs/claude-visible.md)。
- **Headless：** 可用 `--headless-codex`、`--headless-opencode` 或 `--headless-claude`，不创建 cmux 分屏，配置示例见 [`examples/`](examples/)。
- **Codex worker 示例：** [`examples/native-codex.yaml`](examples/native-codex.yaml) 使用 OpenCode main + Codex worker，覆盖原生 Codex queue 与 app-server 结果收集链路。
- **Claude worker 示例：** [`examples/native-claude.yaml`](examples/native-claude.yaml) 使用 OpenCode main + Claude worker。Claude Code 2.1.336 已实测 socket 投递与失败回收；成功模型闭环仍受本机 provider HTTP 403 阻断。
- `up` 默认把运行数据放在系统临时目录；需要长期保留时指定 `--run-dir`。
- 每个 run ID 只能启动一次。重复运行同一 `up` 不会另开 workspace。
- 本项目的 cmux 分屏路径以 macOS + cmux 为目标；Windows 完整运行尚未支持。native 权限强制效果和崩溃后自动恢复也未全部验证。

## 开发

```sh
make build   # 构建 bin/agentflow
make check   # 格式、依赖、静态检查、测试与构建
```

更多资料：[架构说明](docs/architecture.md) · [文档索引](docs/README.md) · [CMUX workflow 验证范围](docs/evidence/cmux-workflow-transport-v1-result.md)
