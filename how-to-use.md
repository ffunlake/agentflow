# AgentFlow 使用说明

小团队优先使用 [init → start 简化入口](docs/small-team.md)：无需先编辑工作流 YAML。
默认只写 task.md，随后实现、独立审查；不通过退回实现，默认 3 次尝试。
下面保留高级配置与原有运行命令的完整说明。

## 安装与第一次启动

从 [GitHub Releases](https://github.com/ffunlake/agentflow/releases) 下载 macOS 二进制：Apple Silicon 使用 [`agentflow_darwin_arm64`](https://github.com/ffunlake/agentflow/releases/latest/download/agentflow_darwin_arm64)，Intel 使用 [`agentflow_darwin_amd64`](https://github.com/ffunlake/agentflow/releases/latest/download/agentflow_darwin_amd64)。下载后执行：

```sh
chmod +x agentflow_darwin_arm64
./agentflow_darwin_arm64 --help
```

如需从源码构建，需要 Go 1.25+：

```sh
git clone https://github.com/ffunlake/agentflow.git
cd agentflow
make build
```

CMUX 分屏模式需要 macOS、cmux 和配置中使用的 agent CLI；默认 `team.yaml` 使用 Codex 与 OpenCode。先在各 CLI 中自行完成登录。Release 二进制未进行 Apple Developer 签名或公证，macOS 首次运行可能显示安全提示。

运行前，把 `examples/team.yaml`（或 `team.json`）中的 `defaults.cwd` 改成你要让 agent 操作的、确实存在的项目目录；不要照搬示例里的本机路径。检查依赖：

```sh
command -v cmux
command -v codex
command -v opencode
```

在 cmux 的终端中启动三分屏 build-review 团队：

```sh
./bin/agentflow up -f examples/team.yaml --run my-first-run --json
```

`up` 会在当前 cmux window 创建一个新 workspace，启动协调器并保持前台运行。进入新 workspace 的 main 分屏后，直接用自然语言输入任务；完成后同一 run 可继续接收下一项任务。也可在启动命令中加 `--task "要做的任务"`，立即派发首项任务。任务启动后由协调器持续派发、收取结果和推进阶段；主 agent 的等待命令中断不会中断后台流转。每个 run ID 只能启动一次；重新创建一组分屏时请换一个新的 ID。

按 `Ctrl-C` 停止启动命令运行的协调器；这不会代替你关闭 cmux workspace。若要重开已创建的 run，不要再次执行 `up`，使用首次输出中的 `run_dir`：

```sh
./bin/agentflow coordinator --run my-first-run --run-dir "/实际/run_dir" --cmux-transport --json
```

默认 `run_dir` 位于系统临时目录，适合试用；需要长期保留时，启动时用 `--run-dir` 指定私有目录。确认协调器已停止后，可在 cmux 中手动关闭 workspace。

AgentFlow 默认 real `up` 按 YAML/JSON 布局创建新的 cmux workspace，并为每个 agent 启动对应的 Codex、OpenCode 或 Claude Code TUI。配置 `terminal: orca` 可在已有本地 Orca workspace 中创建新的角色分屏，启动、重开及限制见 [Orca 使用说明](docs/orca.md)。窗口创建后，主 agent 只复用这组已注册分屏，不得再次执行 `up`、`cmux new-workspace` 或 `cmux new-split`。cmux workflow recipient 支持 OpenCode、Codex 和 Claude；Orca recipient 当前支持 OpenCode。

workflow 按 worker 工具选择原生接口。OpenCode TUI 自带认证的 loopback HTTP server，协调器通过 Session API 派发并读取结果；Codex worker 通过原生 `codex queue` 接收任务，协调器用同版本 `codex app-server --stdio` 读取持久 thread 历史和结果。Claude worker 使用原生 inbox Unix socket，私有 hooks 校验固定 session/cwd，并关联输入与最终结果。cmux 负责分屏身份核对，任务正文和结果不会调用 `cmux agent message/inbox`。main 可选三种工具。Claude 的版本与验收限制见 [说明](docs/claude-visible.md)。

Codex `queue` 当前只提供 `--message` 参数，因此派发正文会在该短暂子进程的 argv 中可见。消息不经过 cmux，但同机进程观察者隔离不在该通道的保证范围内。

managed main 直接调用下面的命令；身份和并发版本由程序处理：

```sh
"$AGENTFLOW_BIN" workflow start --task "用户本轮明确任务" --json
"$AGENTFLOW_BIN" workflow wait --json
"$AGENTFLOW_BIN" workflow status --json
```

managed 分屏默认返回统一的精简交接视图：`next_action=WAIT_FOR_WORKER` 表示等待执行者，`DECIDE_NOW` 表示控制权已交给 main，`REPORT_COMPLETION` 表示任务已完成。`last_agent` 和 `latest_report` 在顶层提供最新回报者与结论；完整凭据用 `--brief=false --json` 获取，过长报告会显式标注截断并给出读取命令。外部命令默认仍保留完整 JSON，可用 `--brief` 选择精简视图。`wait` 即使查询时使用旧版本，遇到当前待 main 决策也会立即返回；该事实来自持久派发，不依赖调度缓存。shell 将等待命令转为后台进程时，main 必须收取该进程结束后的 stdout，再决定下一步。

推荐使用 [lead-routed 配置](examples/lead-routed.yaml)，让 main 按当前需求选择 worker、审查或修正。wait 返回 `awaiting_actor=true` 时，main 使用 `workflow decide --kind dispatch --recipient reviewer --instruction "具体审查要求" --json`；每个 worker 结果都交回 main，确认当前需求完成后使用 `--kind complete`。固定 build-review 示例仍可用于预先明确的执行与审查步骤。启动说明和状态问题不作为任务。

要让某个 OpenCode worker 每次收到 workflow 派发时从新会话开始，可设 `session: fresh`；每次派发通过 API 创建新会话并切换可见 TUI，保留分屏和项目文件，不再通过 `/new` 重置。只需清空指定 worker 时，不要改 `defaults.session`：

```yaml
agents:
  builder:
    session: fresh
  reviewer:
    session: persistent
```

当前只有 OpenCode worker 支持 `fresh`。Codex 和 Claude worker 必须设为 `persistent`；可见 Claude 的 args 必须留空。无原生 adapter 的配置在创建 run 目录和 cmux workspace 前失败，不会回退到 cmux 消息。

worker 启动只执行 readiness 回合；具体角色要求随正式派发发送。`SENT` 表示原生接口已接受任务，最终关联回复才触发交接；`QUEUED`/`SEAT_BUSY` 表示等待空闲。OpenCode 使用确定性 message ID，Codex 使用确定性 `clientUserMessageId` 和 turn ID。Claude 在发送前保存私有 intent，只有匹配 dispatch 的输入 hook 才确认 SENT；只写入 socket 仍是未知结果。未知回执按已有证据对账，禁止盲目重发。非法最终 JSON 返回 `WORKFLOW_RESULT_INVALID`。

常驻 coordinator 持续推进已接受的任务，重开后自动收取原会话的结果，无需手工填写 revision 或 drain。丢失提交回执时按预先保存的原生 message ID 查证，确认存在后继续收取，禁止重发未知任务。未确认的请求会显示明确诊断。暂停、耗尽和等待 main 决策仍保留；关闭的分屏不会自动复活。旧 run 若没有 API 描述文件，不能靠换一个 coordinator 自动升级通信路径；应保留旧证据，用新 run 建立 API 席位。

可见 workflow 按终端后端选择会话核验方式。cmux 支持 OpenCode、Codex、Claude worker，
Orca 当前支持 OpenCode worker。headless 使用同一工具和 `persistent` 会话，
支持 Codex、OpenCode、Claude Code，并同步采集原生结果，不创建分屏。

## 工作流类型

当前源码的 `workflow.type` 支持 **五种类型**。省略 `type` 等同 `build_review`。
顶层省略整个 `workflow` 表示只启动角色布局，不执行工作流。
已发布旧版可能只有 `build_review`、`approval`、`pipeline`；
使用 `lead_routed`、`openspec` 或 `init/start` 前，请从当前源码执行 `make build`。

| 类型 | 主要配置字段 | 谁决定下一步 | 修改或失败后的去向 | 完整示例 |
| --- | --- | --- | --- | --- |
| `openspec` | `openspec.schema/project/change/bindings` | schema 产物依赖和阶段 bindings | 按 `changes` 退回上游，并使后继阶段失效 | [openspec.yaml](examples/openspec.yaml) |
| `lead_routed` | `workers` | main 每轮选择一个 worker 或结束 | worker 报告交回 main 决定 | [lead-routed.yaml](examples/lead-routed.yaml) |
| `build_review` | `entry/completion/steps`，每步 `reviewer` | 固定步骤链，reviewer 决定是否通过 | 退回本步执行者 | [team.yaml](examples/team.yaml) |
| `approval` | `entry/completion/steps`，每步 `approver` | 固定步骤链，审批人决定是否通过 | 退回本步或某个更早步骤 | [approval.yaml](examples/approval.yaml) |
| `pipeline` | `flow`、可选 `max_attempts` | `flow` 中的固定角色顺序 | `retry` 重做本阶段，`blocked` 暂停 | [pipeline.yaml](examples/pipeline.yaml) |

`workflow.type`、角色和阶段是不同概念。三个分屏可以运行多步骤工作流。
small-team 是 `init/start` 生成的 OpenSpec 模板，它使用 `task`、`apply`、`verify`
三个阶段，分别完成任务说明、实现并自测、独立审查。它们不增加工作流类型数量。

### openspec：产物依赖驱动

需要可检查的任务说明、规格、设计或任务清单时，使用 `type: openspec`。
标准 schema 定义产物、模板和 `requires` 依赖，AgentFlow 的 `bindings` 定义阶段角色。
以下片段使用仓库提供的完整 schema，路径相对于团队 YAML：

```yaml
workflow:
  type: openspec
  openspec:
    schema: ../openspec/schemas/agentflow/schema.yaml
    project: ..
    change: add-login
    bindings:
      proposal: {agent: builder, reviewer: reviewer}
      specs: {agent: builder, reviewer: reviewer}
      design: {agent: builder, reviewer: reviewer}
      tasks: {agent: builder, reviewer: reviewer}
      apply: {agent: builder, reviewer: reviewer, changes: tasks}
      verify: {agent: reviewer, changes: apply}
```

每个 schema 产物以及 `apply`、`verify` 都需要 binding。执行者必须是非 lead agent，
可选 reviewer 必须与执行者不同。没有 reviewer 的阶段收到合法 handoff 后直接推进。
所有产物完成后进入 apply，再进入 verify。依赖同时就绪时按 schema 声明顺序执行，
当前一次只派发一个阶段。

`changes` 默认退回本阶段，verify 默认退回 apply；显式目标只能是上游依赖。
退回会使目标及其传递后继失效，保留文件供修订。`max_attempts` 按阶段累计，默认 3，
范围 1–10。产物必须实际存在。schema 配置 `apply.tracks` 时，还会检查任务清单是否全部完成。
完整规则见 [OpenSpec 工作流](docs/openspec-workflows.md)，精简模板见[小团队入口](docs/small-team.md)。

### lead_routed：main 动态派发

需要根据调查或实现结果调整下一步时，使用 `lead_routed`：

```yaml
workflow:
  type: lead_routed
  workers: [builder, tester]
```

`workers` 必须是非空、不重复的已配置非 lead agent 列表。启动任务先交回 main 决定首次派发。
每个 worker 的 handoff、retry 或 blocked 都交回 main。每次只运行一个 worker，
worker 之间不直接交接，也没有自动插入的审查步骤。需要独立审查时由 main 明确派发。

main 收到 `awaiting_actor=true` 后调用：

```sh
"$AGENTFLOW_BIN" workflow decide --kind dispatch --recipient builder \
  --instruction "当前任务、工作范围和验收要求" --json
"$AGENTFLOW_BIN" workflow wait --json
```

main 核实当前任务已完成后使用 `--kind complete`。需要用户决定时使用
`--kind blocked --reason "具体阻塞"`，恢复后重新由 main 决定。
此类型只配置 `workers`，不能混用 `flow`、顶层 `max_attempts` 或 `steps`。
原任务、当前分派、上一 handoff 和失败原因随工作流状态保存，供下一次决策使用。

### build_review：固定执行与审查

预先知道谁实现、谁审查时，使用 `build_review`。以下是 `workflow` 配置片段，
参与者还需要在顶层 `agents` 和 `layout` 中定义：

```yaml
workflow:
  type: build_review
  entry: implement
  completion: done
  steps:
    - id: implement
      execute: {agent: builder}
      reviewer: reviewer
      instruction: 实现当前任务并提供验证证据。
      acceptance:
        - 需求行为已实现。
        - 相关验证通过且证据可复核。
      handoff_required: true
      max_attempts: 3
      transitions:
        approve: next
        changes: self
        retry: self
        blocked: pause
      next: done
```

每步固定先执行、再交给 reviewer。执行者和 reviewer 必须是不同 agent。
reviewer 逐项确认 `acceptance` 后返回 approve，才进入 `next`。
`changes` 或 `retry` 都回到本步执行者，`blocked` 暂停。
每步 `max_attempts` 必填且范围为 1–10，耗尽后进入 `EXHAUSTED`。

可以定义多个步骤，但从 `entry` 沿 `next` 必须经过全部步骤，再到 `completion`。
声明顺序不决定执行顺序。完整示例见 [team.yaml](examples/team.yaml)，
多步骤示例见 [workflow.yaml](examples/workflow.yaml)。

### approval：逐步审批与退回

需要每个步骤分别配置办理人与审批人时，使用 `approval`。
它沿用 build_review 的 `entry`、`completion` 和 `steps` 结构，
每步用 `approver` 替代 `reviewer`。例如某一步可以配置为：

```yaml
id: deliver
execute: {agent: reviewer}
approver: main
instruction: 完成已批准的请求并提供交付证据。
acceptance:
  - 请求已完成，交付证据可复核。
handoff_required: true
max_attempts: 3
transitions:
  approve: next
  changes: prepare
  retry: self
  blocked: pause
next: done
```

这里的 `prepare` 必须是完整工作流中的更早步骤，见 [approval.yaml](examples/approval.yaml)。
审批人可以在其它步骤执行工作，同一步禁止自己审批自己的工作。
通过后进入 `next`；`changes` 必须带原因，退回 `self` 或某个更早步骤，
修正后重新经过后续步骤。每步尝试次数累计，不会因退回而重置。
`retry` 重做本步，`blocked` 暂停。此类型不支持任意分支或前进环。
审批人是配置中的 agent，人工决定由 main 向用户收集后提交。

### pipeline：固定角色流水线

需要按固定顺序交接、无需自动插入 reviewer 时，使用 `pipeline`：

```yaml
lead: main
workflow:
  type: pipeline
  flow: main -> analyst -> builder -> tester -> main
  max_attempts: 3 # 可省略，默认 3；范围 1–10
```

`flow` 的首尾必须是顶层 `lead`，中间每个 ID 必须存在于 `agents` 和 `layout`。
首尾的 main 表示发起任务和接收最终结果，不增加执行阶段。
中间角色按顺序收到原任务和上一角色的 handoff，各角色的 `prompt` 定义本阶段职责。
正常 handoff 自动交给下一个角色，最后一个角色完成后返回 `COMPLETED`。
`retry` 重做当前角色并消耗尝试次数；`blocked` 暂停，由 lead 显式 resume。
pipeline 不接受 approve 或 changes。需要自动审查与退回时，选择其它类型。
增减角色时同步修改 `agents`、`layout` 和 `flow`。示例见 [pipeline.yaml](examples/pipeline.yaml)。

### 启动示例与共用规则

先把各示例的 `cwd` 改成目标项目，确认工具已安装并完成认证。以下命令任选一个执行，
每次创建团队使用新的 run ID：

```sh
./bin/agentflow up -f examples/team.yaml --run build-review-demo --json
./bin/agentflow up -f examples/approval.yaml --run approval-demo --json
./bin/agentflow up -f examples/pipeline.yaml --run pipeline-demo --json
./bin/agentflow up -f examples/lead-routed.yaml --run lead-routed-demo --json
./bin/agentflow up -f examples/openspec.yaml --run openspec-demo --json
```

OpenSpec 还需确认 schema、project 和新 change 名称。启动后在 main 输入明确任务，
或在 up 命令上添加 `--task "任务和验收要求"`。示例默认用 cmux，Orca 接入见
[Orca 说明](docs/orca.md)。终端后端、agent 工具和工作流类型分别配置，worker 的可用工具仍受后端限制。

如果 main 是某步 reviewer 或 approver，`workflow wait` 会在轮到 main 时返回
`awaiting_actor=true`。main 使用 `workflow decide --kind approve --accepted true,...`
或 `--kind changes --reason "具体修正意见"` 决策，再继续 wait。
worker 的结构化结果由对应原生 adapter 收集。
五类工作流共用持久游标、待派发记录、generation 和请求幂等检查。
配置在启动时冻结，修改源 YAML 只影响新 run。

## 默认启动 cmux 布局

在 cmux 终端中执行，先确认配置中的各个 cwd 已存在、相应工具已安装并完成认证：

```sh
make build
./bin/agentflow up -f examples/team.yaml --dry-run --json
./bin/agentflow up -f examples/team.yaml --run cmux-demo --json
```

`examples/team.json` 是同一布局的 JSON 写法。`--task` 会把本轮任务直接写入首个 workflow 派发；不需要在主 agent 中再运行初始化或普通 assign。`layout.split: columns` 表示左右、`rows` 表示上下；每个 split 恰好两个 children，可嵌套。ratio 是第一个 child 的比例，默认 0.5、范围 0.1–0.9；每个 agent 恰好出现一次。工具优先级为 agent.tool → `--tool` → defaults.tool → opencode。相对 cwd 和 prompt_file 相对配置文件解析，role/prompt 冻结到私有快照。

默认在调用者所在 window 新建 workspace 并自动切换焦点到它；可加 `--window window:N` 或 window UUID。每个 run ID 只能启动一次；`--run-dir /absolute/private/new-run` 可指定目录，已有目录须为 0700 且为无 symlink 的规范路径。省略 `--run-dir` 时，cmux/headless real `up` 均在 `os.TempDir()` 下按 run ID 稳定定位私有目录，重复执行同一命令会命中原目录并返回 `UP_ALREADY_ATTEMPTED`，不会再创建 workspace。Go 按 Windows/macOS/Linux 规则选择系统临时根目录，不拼接 XDG/HOME 或写死某个临时路径；路径分隔符使用本机规则，临时根中的 symlink 会解析为规范路径。

保存 JSON 输出的实际绝对 `run_dir`（文本输出为 `Run directory`）。后续所有 status、coordinator、workflow、消息及 bootstrap 命令都应显式传同一 `--run-dir`，包括在第二个终端重开；已有 run 不会扫描或猜测其它目录。创建失败返回 `UP_DIRECTORY_INVALID`，不会静默回退。交给 runtime 前失败只移除本次新建的空目录；一旦交接，即使启动失败或进程正常退出也保留目录与证据。不会自动删除运行中的目录；确认所有相关进程/workspace 已停止并保存所需证据后再人工清理。需长期保留时显式指定持久目录，避免系统清理临时文件。

可选工具路径覆盖：

```sh
./bin/agentflow up -f examples/team.yaml --run cmux-custom \
  --cmux-binary "/absolute/path/cmux" \
  --codex-binary "/absolute/path/codex" \
  --opencode-binary "/absolute/path/opencode" \
  --claude-binary "/absolute/path/claude" --json
```

默认 PATH 查找跳过 cmux routing shims。单工具布局也支持 `--native-binary`，不能与该工具的专用 override 同时使用。TUI 扩展 args 支持 Codex 的 `--profile NAME`；OpenCode TUI 不接受额外 args。Claude 无 workflow 布局仍默认 bare，并允许精确的 `--bare` / `--safe-mode`；可见 workflow 要求空 args，由本次启动注入正常模式与私有 hooks/settings。headless OAuth 选择见后文。model 通过 argv 传递。session policy 保留在快照，启动不执行原会话 resume/reset。

没有 workflow 的配置成功后 `up` 输出 `status=LAUNCHED` 并退出；包含 workflow 的配置会在创建 workspace 后自动启动前台 coordinator，输出 `coordinator_ready=true` 并保持运行。只有提供 `--task` 才自动启动第一项任务；否则等待主席位调用 `workflow start --task`。`cmux.workspace_id/workspace_ref` 和 `cmux.surfaces[]` 返回真实坐标及 agent/tool 映射。run 目录的 `up.requested.json`、`config.resolved.json`、`cmux.launch.json` 保存请求、冻结角色和启动结果。`state.db` 的 seats 与 journal 持久保存每个 logical agent 的 generation、launch identity、workspace/surface UUID 与 refs。`executed=true` 表示 workspace 创建已确认；`native_process=LAUNCH_REQUESTED` 不证明工具仍存活或模型已就绪。

launcher 初始将 surface 记为 `LAUNCHED`、native session ID 留空；workflow coordinator 核对 OpenCode session、Codex thread 或 Claude 私有 launch/hooks 后才把 worker 升为 `READY`。含 workflow 时不需要另开 coordinator 命令。创建失败、超时或返回不可解析会保留 attempt，重复 up 不重放；先检查 retained evidence 和实际状态。

## 显式 cmux 消息通道

本节是显式手动 `cmux agent message` transport。任何当前 workflow 都不会使用它。

以下命令只适用于没有 workflow 的 run，或显式手动控制 transport 的场景。含 workflow 的 run 始终使用 provider-native adapter，不能切换到本通道。

```sh
RUN_DIR="<复制 up 输出的 run_dir 绝对路径>"
./bin/agentflow status --run cmux-demo --run-dir "$RUN_DIR" --json
./bin/agentflow coordinator --run cmux-demo --run-dir "$RUN_DIR" --cmux-transport --json
```

可加 `--cmux-binary /absolute/cmux` 指定可执行文件。`--cmux-transport` 与三个 headless 标志互斥。在另一个终端准备 UTF-8 正文文件 `next.md`，显式发送到配置中的 logical agent：

```sh
./bin/agentflow cmux-send builder --run cmux-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 --recipient-generation 1 \
  --request-id message-1 --body-file next.md --json
./bin/agentflow cmux-inbox --run cmux-demo --run-dir "$RUN_DIR" --agent builder --generation 1 --json
```

`cmux-send` 只使用持久绑定的 surface UUID，通过 `cmux agent message ... --from agentflow --json -- <text>` 交给 cmux hooks；不输入终端、不检查 provider TUI 屏幕。`CMUX_QUEUED` 要求 native message ID、目标、正文匹配且 cmux 报告目标存在活跃 agent；仍不证明接收、READY、执行或 workflow 完成。无活跃 agent 或 cmux 未提供该字段时为 `UNVERIFIED`，且不会重发。JSON 的 `cmux_send` 包含本地 message/delivery、launch binding 与 native ID/source/target/body/raw stdout/stderr/exit。失败、超时、回执异常返回 UNVERIFIED 和非零退出码；请保留原 request ID 查询原凭据，不换 ID 重发未知动作。相同 sender/request 的正文或 recipient 改变会拒绝，stop 或旧 generation 在调用 cmux 前拒绝。

`cmux-inbox` 按 caller 的绑定 surface 只读查询 native inbox，保留 native message ID、source/target/body 与原始 JSON；可接纳已登记来源 surface 的消息，或与已确认 outbound receipt 完全匹配的 agentflow 回显。跨调用读到历史 ID 时，source（名称与 surface/workspace）、target、body 及接收 agent/generation 一致则幂等跳过，原始凭据保留；同批新 ID 正常接纳，重开后的 `[old,new]` 和 `[new,old]` 语义相同。历史 ID 内容/身份冲突返回 `CMUX_EVENT_DUPLICATE`；同批重复 ID、未知新 source、错 surface 仍拒绝整批，事务失败整体回滚。native state/raw 元数据变化不会生成新事件，返回的 `messages` 包含本次观察到的历史与新消息，不能把每次返回都当作新工作。当前是最小、有限批次入口，每次最多读取最新 100 条、stdout/stderr 各最多 64 KiB；没有增量游标或自动 drain。不会 mark-read、自动 ACK、解释 READY/DONE 或推进 workflow。cmux hooks 是否支持当前工具、是否接收到消息仍需独立真实验收；本轮只用 fake cmux 验证产品接线。

普通 `send/inbox` 保持现有 store 消息接口。以上两个 cmux 消息命令只操作 transport 凭据，不推进 workflow。

## 已移除的 CMUX workflow 消息协议

以下内容仅记录旧版协议，当前版本不会为 workflow 调用 `cmux agent message/inbox`。OpenCode 与 Codex worker 都由原生 adapter 派发和收集结果；没有原生 adapter 的配置直接失败。不要按本节命令启动新的 workflow。

run 的冻结配置必须包含 `workflow`，例如默认 real `up -f examples/workflow.yaml --run cmux-workflow-demo --json` 创建的 run。可混用工具；此旧通用 transport 的 session policy 只作为启动元数据，不执行 fresh/reset，且 `session: fresh` 暂不支持。已有 run 无法通过编辑源配置补入或更换 workflow。

含 `workflow` 的 `up` 会自动执行以下 `start`；只有手动控制旧 run 时才需要在第二个终端执行。`RUN_DIR` 使用该 workflow run 的 up 输出路径：

```sh
./bin/agentflow workflow start --run cmux-workflow-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 --revision 0 --request-id start-1 --json
./bin/agentflow workflow status --run cmux-workflow-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 --request-id status-1 --json
./bin/agentflow workflow drain --run cmux-workflow-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 --revision CURRENT_REVISION --request-id drain-1 --json
```

`start` 原子保存 cursor 和第一条 outbox 后，向 recipient 的登记 surface 投递一次 `workflow_dispatch` JSON。正文包含版本、原 outbox request_id/message_id、完整 sender/recipient launch registration，以及 `workflow` 中的 instruction/acceptance/purpose/step/attempt/revision。回传目标是正文 `sender.surface_id`（lead inbox）；接收者使用 `recipient.agent_id/generation/run_id` 作为身份，保留 `message_id` 与 workflow revision。

`workflow drain` 在 CLI 端循环执行短 IPC 请求；服务端不会持有长轮询 handler。它处理当前 worker 的结构化结果并继续派发，直到完成、暂停、耗尽、`--timeout`，或当前 dispatch 的 recipient 是 lead。若返回 `awaiting_actor=true`，lead 检查结果后运行 `workflow decide --message-id <dispatch-id> --revision <revision> --request-id decision-<dispatch-id> --kind approve --accepted true,...`；退回时用 `--kind changes --reason <具体修改意见>`。之后以最新 revision 再次 drain。该命令通过同一 workflow reply IPC 原子记录决定与下一派发；不需要向 pane 发普通消息。`workflow status` 只读 cursor，不调用 cmux。历史 start/resume 请求只返回原始凭据；重复决定使用相同 request ID，不生成新 ID 重试未知结果。

若不维持常驻前台 coordinator，为每条 workflow 命令加 `--cmux-transport`，可选 `--cmux-binary /absolute/cmux`。命令会在同一个前台进程中取得既有 run lock、启动 IPC owner、完成一次请求并关闭。已有 coordinator/遗留锁时拒绝启动；此时使用已有前台 IPC 或先正常关闭它。未加此选项的 workflow CLI 只通过已有 IPC 调用，不直接写 store。

结构化回传正文示例（替换 run、message_id、revision 和证据引用）：

```json
{
  "v": 1,
  "type": "workflow_reply",
  "request_id": "builder-handoff-1",
  "actor": {"runId": "cmux-workflow-demo", "agentId": "builder", "generation": 1},
  "message_id": "ORIGINAL_DISPATCH_ID",
  "body": "实现已保存，等待审查",
  "status": "DONE",
  "workflow": {
    "revision": 1,
    "kind": "handoff",
    "handoff": {"summary": "完成实现", "evidence": ["test.log"], "next": "请审查"}
  }
}
```

该 JSON 作为 cmux agent message 的文本正文发送到 lead 的绑定 surface。消息必须由执行者/审查者的登记 surface 发出；native `sender_name` 必须精确等于 `actor.agentId`，native source surface/workspace 必须匹配其当前 generation 的登记 UUID，native target 必须匹配原 dispatch sender 的绑定 inbox。只有设置显示名称或 `--from` 而没有匹配的 source surface/workspace 不够。普通 `agentflow cmux-send` 固定使用 `--from agentflow`，不能充当 worker workflow 回传；它的 agentflow 回显不会被当作审查结果。实际工具 hooks 如何消费 dispatch、如何携带 source identity 回传，仍需单独真实验收。

| workflow kind | 必须匹配的 status | 结构化内容 |
| --- | --- | --- |
| handoff | DONE | 非空 summary、evidence 数组和 next |
| approve | DONE | accepted 数组逐项为 true，长度等于当前 acceptance 条数 |
| changes | DONE | 非空 reason，受原 max_attempts 限制 |
| retry | FAILED | 非空 reason，受原 max_attempts 限制 |
| blocked | BLOCKED_CONFIRM | 非空 reason，进入 PAUSED |

字段区分大小写；重复、未知、null 字段和缺少必需字段拒绝。普通文字 DONE、普通 reply、ACK、缺少 workflow 或终态 status 都不能验收。回传只能通过 cmux inbox evidence 推进；cmux 模式下直接 IPC 的 workflow reply 拒绝。Inbox 的原有整批 source/target/duplicate 门禁保留，结构化事件进一步核对 actor、generation、当前 dispatch/revision、工作角色和 status。成功事件的 reply、cursor、下一 outbox 与 `CMUX_WORKFLOW_APPLIED` 同事务提交，重复历史不会重复推进；历史冲突或无效结果需检查保留的 inbox evidence，不能解释为完成。

PAUSED 后由 lead 显式决策恢复：

```sh
./bin/agentflow workflow resume --run cmux-workflow-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 --revision CURRENT_REVISION \
  --reason "决策已保存，继续执行" --request-id resume-1 --json
```

发送先提交 `CMUX_SEND_REQUESTED` 再调用 cmux。失败、超时、响应未知、错目标或截断后保留证据；重开、重放 start/resume 和显式 drain 均不重发已领取动作。`drain` 仅可发送 attempt=0 的当前 outbox。旧代际、错目标、stop 或绑定变化不能覆盖门禁，stop 后不调用 transport。`CMUX_QUEUED` 只证明 cmux 队列回执；`LAUNCHED` 只证明 launcher 绑定，均不等于 native `READY`。workflow `COMPLETED` 来自受门禁约束的结构化审查声明，证据文件内容不自动验证；当前真实 hooks、工具接收与有效权限仍为 UNVERIFIED。

本轮 fake cmux/IPC 的三角色两步及回归验收见 [结果证据](docs/evidence/cmux-workflow-transport-v1-result.md)。后台服务/调度、队列、任务表、DAG、fresh/reset、屏幕解析和 ownership guard 均不属于该前台路径。

以下章节介绍显式 headless 自动协作。

## 1. 准备

安装并确认你要使用的 CLI 已认证：

```sh
codex --version
opencode --version
claude --version
make build
```

如果使用 Claude OAuth，把配置中每个 Claude agent 都加上：

```yaml
args: ["--safe-mode"]
```

默认 Claude 使用严格 `--bare`，不会读取 OAuth/keychain；`--safe-mode` 是显式 OAuth opt-in。

## 2. 启动一个 run

先选择一个配置和对应工具。下面以 Codex 为例。请使用一个新的、绝对路径的空目录；在两个终端中设置同一个 `RUN_DIR`：

```sh
RUN_DIR="/absolute/private/agentflow-codex-demo"
mkdir -p "$RUN_DIR"

./bin/agentflow up \
  -f examples/headless-codex.yaml \
  --headless-codex \
  --run codex-demo \
  --run-dir "$RUN_DIR" \
  --json
```

`up` 是前台进程。保持它运行，在另一个终端继续执行下面的命令。

也可以省略 up 的 `--run-dir`，使用同样的系统临时目录默认值；在第二个终端设置 `RUN_DIR` 为 up 首条 JSON 输出中的实际 `run_dir`。随后查询与重开仍必须传入该路径。若手工预建显式目录，Unix 上请使用 `mkdir -m 700` 或确保其权限为 0700。

OpenCode 使用：

```sh
RUN_DIR="/absolute/private/agentflow-opencode-demo"
mkdir -p "$RUN_DIR"
./bin/agentflow up -f examples/headless-opencode.yaml \
  --headless-opencode --run opencode-demo --run-dir "$RUN_DIR" --json
```

Claude Code 使用：

```sh
RUN_DIR="/absolute/private/agentflow-claude-demo"
mkdir -p "$RUN_DIR"
./bin/agentflow up -f examples/headless-claude.yaml \
  --headless-claude --run claude-demo --run-dir "$RUN_DIR" --json
```

三个 `--headless-*` 标志互斥。不同 run 使用不同的 run ID 和目录；不要复用已有 run 目录。

## 3. 开始自动协作

在第二个终端执行：

```sh
./bin/agentflow workflow start \
  --run codex-demo \
  --run-dir "$RUN_DIR" \
  --agent main \
  --generation 1 \
  --revision 0 \
  --request-id start-1 \
  --json
```

它会按配置执行：

```text
执行者 → handoff → 审查者 → approve/changes/retry → 下一步
```

正常完成时，结果会显示 `COMPLETED`。`request-id` 必须稳定；同一个请求重试不会重复调用工具。

## 4. 查看和继续

查询当前游标，不会调用工具：

```sh
./bin/agentflow workflow status \
  --run codex-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 \
  --request-id status-1 --json
```

如果 workflow 尚未结束，使用查询结果中的当前 `revision` 显式继续：

```sh
./bin/agentflow workflow drain \
  --run codex-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 \
  --revision CURRENT_REVISION \
  --request-id drain-1 --json
```

如果 workflow 处于暂停状态，使用：

```sh
./bin/agentflow workflow resume \
  --run codex-demo --run-dir "$RUN_DIR" \
  --agent main --generation 1 \
  --revision CURRENT_REVISION \
  --reason "继续执行" \
  --request-id resume-1 --json
```

## 5. 正常重开

先正常停止前台 `up/coordinator`，确保 run lock 已释放，再重开：

```sh
./bin/agentflow coordinator --headless-codex \
  --run codex-demo --run-dir "$RUN_DIR" --json
```

重开不会自动调用工具或自动 drain；需要再次显式执行 `workflow status` 和 `workflow drain`。

OpenCode 和 Claude 只需把上面的配置文件、headless 标志和 run ID 换成对应版本。

## 6. Headless 重要限制

- 当前只支持同一工具、`persistent`、generation 1 的 headless run。
- headless 不支持混合工具、fresh/reset、后台常驻调度；可见 cmux workflow 可混合 OpenCode 和 persistent Codex worker，但业务消息走 provider 原生接口。
- 强制杀进程后的 stale lock 不会自动接管；先人工核对。
- 超时或结果未知时不要换新的 `request-id` 重发，先用原 request 查询并检查 `status`。
- `permissions: full` 只表示请求更高权限，不等于权限实际生效。

更多阶段证据见：

- `docs/evidence/cmux-layout-launcher-v1-result.md`
- `docs/evidence/cmux-agent-message-transport-v1-result.md`
- `docs/evidence/cmux-workflow-transport-v1-result.md`
- `docs/evidence/real-opencode-v1-validation-20261104.md`
- `docs/evidence/claude-oauth-headless-compat-20261104.md`
- `docs/evidence/headless-codex-v1-result.md`
