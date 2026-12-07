# 小团队入口

默认流程只有：**任务说明 → 实现并自测 → 独立审查 → 交付**。
审查失败直接退回实现；任务说明保留，默认最多 3 次实现尝试。
耗尽后停止自动修改，main 向用户汇报原因并等待决定，不会偷偷重启循环。

small-team 是 `workflow.type: openspec` 的预设模板。
`task`、`apply`、`verify` 分别是任务说明、实现、独立审查三个阶段，不是三类工作流。
项目共支持 `openspec`、`lead_routed`、`build_review`、`approval`、`pipeline` 五类，
选择与配置规则见[工作流类型说明](../how-to-use.md#工作流类型)。

## 第一次使用

当前源码构建已提供这组命令，旧 Release 二进制可能没有：

```sh
make build
./bin/agentflow init --project /absolute/path/to/my-project
```

向导只问主 Agent、实现 Agent、独立审查 Agent 使用哪种工具，然后展示流程、
尝试上限和权限，确认后保存。默认是 OpenCode main 和两个独立 Codex 会话。
初始化不调用模型，不创建分屏，不需要 OpenSpec CLI/Node 或网络。

脚本使用：

```sh
./bin/agentflow init --project /absolute/path/to/my-project --yes
```

全部使用 OpenCode（仍是三个独立会话）：

```sh
./bin/agentflow init --project /absolute/path/to/my-project --yes \
  --main opencode --worker opencode --reviewer opencode
```

cmux 中使用 Claude 实现与审查：

```sh
./bin/agentflow init --project /absolute/path/to/my-project --yes \
  --main opencode --worker claude --reviewer claude
```

三个角色均可选 `opencode`、`codex` 或 `claude`。Claude 可见工作流使用正常 CLI 认证和
本次启动的私有 inbox/hooks；只支持 persistent，不使用 headless 的 bare/safe-mode args。
已在 Claude Code 2.1.336 验证真实投递和失败回收，完整模型闭环仍受本机 provider HTTP 403
阻断。权限、恢复和版本范围见 [Claude 可见工作流](claude-visible.md)。
Orca 的 worker/reviewer 仍要求 OpenCode，见 [Orca 说明](orca.md)。

生成的 `.agentflow/team.yaml`：

```yaml
version: 1
main: opencode
worker: codex
reviewer: codex
max_attempts: 3
worker_permissions: default
```

可以直接修改工具和尝试上限。worker 权限保持默认；main 使用 full 以调用本地协调器。
需要 worker 的工具操作时，在其原生界面处理权限提示；如明确需要 full，可初始化时加
`--worker-permissions full` 或修改配置。`init --help` 列出全部选项。
重复 init 不覆盖已有文件；存在用户配置时请直接编辑它。

另生成标准 OpenSpec `openspec/schemas/small-team/schema.yaml` 和一个 task.md 模板。
不改写现有 `openspec/config.yaml`，不会覆盖项目其它 schema 或安装 Agent skills。
模板内嵌在二进制中，下载或复制单个二进制也能初始化项目。

OpenCode worker 启动通过 noReply 导航标记建立可见会话，不调用模型执行工作。
首次导航核对 marker 和 checkpoint；之后按已建立的 session 绑定核验，窄窗口隐藏标题
不会阻断同一已提交任务的回收。

## 每次开发

先查看真实解析后的执行规则：

```sh
./bin/agentflow workflow explain --project /absolute/path/to/my-project
```

在 cmux 终端启动：

```sh
./bin/agentflow start --project /absolute/path/to/my-project \
  --change add-login --task "增加登录功能；明确说明验收要求"
```

进入目标项目目录后可省略 `--project`。不提供 `--task` 时，在新 workspace 的 main 输入需求。
带 `--task` 表示已经明确授权该任务，程序会立即派发；需求不清楚时可在工作流中 blocked 暂停。

`start --dry-run` 只预览，不创建运行目录、分屏或模型请求；`--json` 返回完整解析计划。
实际 start 自动管理 cwd、context_dir、session、layout 和运行身份，不要求填写底层 YAML。

builder 先写 `openspec/changes/<change>/task.md`：目标、范围、非目标和可验证的验收要求。
再进入 apply 实现并运行相关检查。reviewer 独立读改动、对照 task.md 并验证：

- 成功：handoff，流程完成，由 main 汇报。
- 问题：changes，附具体修正原因，重新派给 builder，完成后必须再次审查。
- 外部决策：blocked，暂停，main/用户明确决定后恢复。

Codex 重连期间若出现暂时的 interrupted 历史状态，wait 对已确认提交的同一 dispatch
最多再等 30 秒对账，不重新发送任务。持续失败和其它错误仍明确返回；status 始终显示原始诊断。

不强制生成 proposal.md、specs、design.md、tasks.md。复杂改动可补必要设计，或选择高级
[OpenSpec 工作流](openspec-workflows.md)，小团队入口不会自动切到重流程。

文件存在检查属于程序门禁；业务语义和测试是否充分由独立 reviewer 的实际验证负责。
没有 engine 级“代码一定正确”保证。

## 停止与继续

start 保持前台 coordinator 运行。按 Ctrl-C 停止 coordinator，之后可关闭测试分屏。
保留启动输出中的 run ID 和 run_dir。同名 change 不能通过换 run ID重复创建团队。
登记信息在 `.agentflow/changes/<change>.json`，其中包含原 run 的重开命令。

```sh
./bin/agentflow coordinator --run <run-id> --run-dir <原运行目录> --cmux-transport --json
```

重开继续使用原快照，不再执行 init/start，不自动重新创建已关闭的 worker。
新独立任务使用新 change 名称。修改 team/schema 只影响下一次新任务。

配置可提交到版本库供团队复用；`.agentflow/changes/`、`.agentflow/context/` 是本机运行资料，
按项目习惯加入忽略规则。程序不会自动修改用户的 `.gitignore`。
