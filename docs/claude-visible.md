# Claude 可见工作流

cmux workflow 和小团队入口可以把 Claude Code 配置为 main、builder 或 reviewer。
worker 的任务和结果使用 Claude 自己的 inbox Unix socket 与 hooks。
目前实测版本为 **Claude Code 2.1.336**：真实 socket 投递、输入关联与失败回收通过；
provider 返回 HTTP 403，成功模型回合及完整 task → apply → verify 尚未验收。
见[现场证据](evidence/claude-visible-socket-20261204.md)。其它版本的 wire 兼容性尚未验证。

## 使用

先安装 Claude Code，并确认同一用户在目标项目能正常使用其原生界面。
小团队示例：

```sh
make build
./bin/agentflow init --project /absolute/path/to/project --yes \
  --main opencode --worker claude --reviewer claude
./bin/agentflow workflow explain --project /absolute/path/to/project
./bin/agentflow start --project /absolute/path/to/project \
  --change first-claude-task --task "具体任务和验收要求"
```

main 也可使用 `--main claude`。独立 YAML 示例为
[native-claude.yaml](../examples/native-claude.yaml)：

```sh
./bin/agentflow up -f examples/native-claude.yaml --run claude-demo --json
```

Claude worker 必须使用 `session: persistent`，所有可见 workflow 的 Claude 角色须将
`args` 留空。Orca 的 workflow worker 仍要求 OpenCode。
`default` 权限保留原生确认，必要时在对应 worker 界面处理；明确选择 `full` 才追加已有的
`--dangerously-skip-permissions`。本次现场测试未验证工具执行或有效权限。

## 认证和启动

可见 workflow 在 run 私有目录中创建本次启动的 settings 和固定 session UUID，
显式传入 `--session-id`、`--settings`。正常 CLI 认证允许复用已有原生登录；
程序不复制凭据、不修改全局配置、不根据认证结果切换 provider 或登录方式。
仍禁用 user/project settings discovery，使用本次显式 settings。

本次 settings 设置 `crossSessionInbound: accept`，并安装
`SessionStart`、`UserPromptSubmit`、`Stop`、`StopFailure`、`SessionEnd` 五个观察 hook。
这允许同一用户凭原生 inbox token 向该会话投递消息，不会批准工具调用。
hook 从 Claude 提供的 `CLAUDE_CODE_MESSAGING_SOCKET` 和
`CLAUDE_CODE_MESSAGING_TOKEN` 登记私有 endpoint，校验冻结的 session/cwd，忽略 subagent。
socket 及其父目录须属于当前用户，父目录不可由其它用户写入。
socket token 留在 0600 私有文件中，不能随公共日志或证据导出。

bare/safe-mode 会关闭需要的 inbox/hooks，因此该可见路径拒绝这些显式 args。
**headless 继续默认严格 bare**；`--headless-claude` 的显式 safe-mode OAuth 选择见
[使用说明](../how-to-use.md#1-准备)。无 workflow 的 TUI 布局保留原有模式。

coordinator 最多等待每个 Claude endpoint 登记 60 秒，并遵守调用方的取消与截止时间。
启动超时后保留 run、快照和分屏；先检查本次原生界面的登录、信任、权限或 provider 错误，
再按原输出重开 coordinator，不要重复 start/up 创建同一任务。

## 投递、结果与恢复

每次 dispatch 在发送前保存独占 intent、原生 message UUID 和 dispatch marker。
原生 socket 接收 auth 和 user 两个 JSONL frame，任务正文不进入 shell 或发送子进程 argv。
cmux 仅核对已登记 pane 的 surface/workspace；业务正文不经 cmux message/inbox。

只有匹配当前 dispatch 的 `UserPromptSubmit` 才确认输入被接纳。
socket 写入成功但 hook 未确认时返回 `CLAUDE_SUBMIT_UNKNOWN`，不标记 SENT。
coordinator 可根据迟到的输入 hook 恢复确认，正常重开也使用同一 receipt；未知任务不会重发。
私有文件锁串行化不同 hook 进程和派发的读写，防止覆盖另一个 active dispatch。

关联的 `Stop` 最终 assistant 文本必须是合法 workflow JSON，才可推进阶段。
无关用户输入、subagent、错误 session/cwd、旧代际及重复终止 hook 不能替换已完成结果。
`StopFailure` 返回 `CLAUDE_TURN_FAILED`；非法最终 JSON 返回 `WORKFLOW_RESULT_INVALID`。
失败不会被包装成成功 handoff。分屏关闭、session 改变或 socket 不可用会明确报错，
不自动创建替代会话。

CLI 重开方式与其它 cmux 工作流一致：

```sh
./bin/agentflow coordinator --run <原run-id> --run-dir <原run_dir> \
  --cmux-transport --json
```

公开 Claude 文档说明 [cross-session messaging](https://code.claude.com/docs/en/cross-session-messaging)
和 [hooks](https://code.claude.com/docs/en/hooks)。本 adapter 的原生 socket frame 是按本机
2.1.336 的实现核对并实测的版本范围，不把它视为跨版本稳定的公共协议。
