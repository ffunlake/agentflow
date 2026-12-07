# Orca 终端后端

配置 `terminal: orca` 后，AgentFlow 通过 Orca CLI 创建可见角色分屏，并继续使用
自己的工作流调度、独立审查和结果存储。需要从包含此适配的源码构建版本运行。

## 准备

打开 Orca，将目标本地项目添加为 workspace，并在 Orca 设置中注册 CLI。
检查当前 shell 能访问运行中的本地 Orca：

```sh
orca status --host local --json
orca worktree show --worktree path:/absolute/path/to/my-project --host local --json
```

当前适配依赖 CLI 的 `terminal create/split/show/set-pane-title/read --screen`，
以及响应中的 runtime ID、execution host 和 PTY incarnation 字段。旧版本缺失这些
能力时会明确失败；请更新 Orca。工作流 worker 还需要已登录的 OpenCode。

## 小团队入口

```sh
make build
./bin/agentflow init --project /absolute/path/to/my-project --terminal orca --yes
./bin/agentflow start --project /absolute/path/to/my-project \
  --change first-orca-task --task "具体任务和验收要求"
```

`init --terminal orca` 默认将 main、builder、reviewer 配成 OpenCode；可加
`--main codex` 使用 Codex 主席位。三个角色各自拥有独立会话。
已经初始化的项目可以直接编辑 `.agentflow/team.yaml`：

```yaml
version: 1
terminal: orca
main: opencode
worker: opencode
reviewer: opencode
max_attempts: 3
worker_permissions: default
```

## 高级 YAML

参考 [orca.yaml](../examples/orca.yaml)，把 `defaults.cwd` 改成目标项目目录，
并确保各角色 cwd 均属于同一个已注册的本地 Orca workspace。

```sh
./bin/agentflow up -f examples/orca.yaml --run orca-demo --json
```

可加 `--task "明确任务"` 立即开始，也可以在 main 分屏中输入任务。
如 CLI 不在 PATH，给 up/start 加 `--orca-binary /absolute/path/to/orca`。
按需使用 `--opencode-binary`、`--codex-binary` 指定原生工具。

AgentFlow 在该 workspace 中新建一个终端 tab，再按 `layout` 递归拆分，每个
pane 标题包含 agent ID 和角色。不会使用当前焦点定位角色。`columns` 对应
horizontal，`rows` 对应 vertical。Orca CLI 没有比例设置参数，因此每次按默认
等分创建，配置中的自定义 `ratio` 不会应用。

`up` 输出 `run_dir`、`orca.worktree_id`、`orca.tab_id`，以及
`orca.surfaces[]` 中每个角色的 handle、leaf、PTY 和 incarnation。运行目录的
`orca.launch.json` 保留启动证据，`state.db` 保存角色与会话的绑定。
启动过程中只有完整布局绑定落盘后才会启动原生工具。

## 查看与重开

在另一终端使用 up 输出的实际绝对路径：

```sh
./bin/agentflow status --run orca-demo --run-dir "$RUN_DIR" --json
orca terminal show --terminal '<handle-from-status>' --host local --json
orca terminal switch --terminal '<handle-from-status>' --host local --json
```

有 workflow 的 `up` 会保持前台协调器运行。在启动终端按 Ctrl-C 停止协调器后，
保持 Orca 及原来的角色分屏运行，再重开：

```sh
./bin/agentflow coordinator --run orca-demo --run-dir "$RUN_DIR" \
  --orca-transport --json
```

自定义 CLI 路径同样用 `--orca-binary`。重开不创建新分屏、不重复派发已接受的任务。
进程被替换、分屏关闭、Orca 重启或 runtime ID 改变时，绑定核验会失败，不能将
同名或同位置的窗口当成原角色。创建响应丢失或只创建了部分分屏时，保留证据，
不要对同一 run 重复执行 up。

## 当前范围与验证

- 可见 workflow 的 main 支持 OpenCode/Codex；worker 和 reviewer 支持 OpenCode
  fresh/persistent，业务通信使用其私有 Session HTTP API。
- Codex worker 暂不支持：Orca 终端 CLI 没有暴露可核验的 provider thread 检查点，
  启动前会拒绝；无 workflow 时可启动现有支持的 Codex/OpenCode/Claude TUI。
- 当前只适配本地运行中的 Orca。SSH、远端 runtime、Windows 完整运行未覆盖。
- 分屏是可见 TUI；headless 模式依然不创建分屏，也不会通过 Orca 管理角色窗口。
- 本次验证使用按官方 CLI JSON 协议实现的替身和 OpenCode HTTP 测试服务，覆盖
  嵌套布局、角色绑定、部分失败与禁止重放、fresh、实现审查闭环及正常重开。
  开发环境未安装 Orca CLI，尚未执行真实 Orca 桌面与模型端到端验收。

CLI 协议参考：[Orca 官方文档](https://orca.dev/docs/cli/reference)。
