# 小团队入口：全部 OpenCode 验证

## 命令与范围

使用重编译的 `bin/agentflow`，在隔离项目执行：

```sh
agentflow init --project /private/tmp/af-small-oc1/project --yes \
  --main opencode --worker opencode --reviewer opencode --worker-permissions full
agentflow workflow explain --project /private/tmp/af-small-oc1/project
agentflow start --project /private/tmp/af-small-oc1/project --change smoke --run small-opencode-1 --task "隔离验收任务" --json
```

main、builder、reviewer 均为真实 OpenCode 1.19.5 TUI，两个 worker 为不同的原生 session。
本轮用户要求后停止 Codex 测试会话，后续真实验证只用 OpenCode。
测试显式选择 full 权限以免无人值守时等待权限确认；产品默认 worker_permissions 仍为 default。

## 第一次完整流程

- Run：`small-opencode-1`。
- 状态：revision 4 / COMPLETED / diagnostics=[]。
- 顺序：task → apply → verify → done。
- Planning：只有 `task.md` 和 `.openspec.yaml`，没有额外 proposal/design/tasks 文档。
- Implementation：`result.txt` 精确为 `OPENCODE_SMALL_TEAM_OK\n`，23 字节。
- Review：独立 reviewer 读取 task.md 和结果文件，执行自己的 Python 字节比较并返回证据。
- main 的 workflow wait 收到 COMPLETED；初版主提示仍让它输出 JSON，随后已修复为自然语言交付。
- SQL：3 条 SUBMIT_REQUESTED；各 delivery attempt=1、channel=opencode-session-api。
- SQL：CMUX_SEND/CMUX_INBOX/CMUX_WORKFLOW 业务事件计数为 0。
- 证据目录：`/private/tmp/af-small-oc1/`；运行数据位于该目录 start.stdout.json 的 run_dir。

## 窄窗口问题与恢复验证

第二个 change `final-check`，run `st-e27e44b810d5e635` 自动生成，并写入
`.agentflow/changes/final-check.json`，内含 run_dir 和重开命令。

任务说明和实际实现已完成时，响应式窗口隐藏了会话标题。旧适配器把这个展示变化
当成会话失效，挡住结果收集或下一次派发。修复后：新 session 导航仍需确认渲染标题；
已验证的 seat 按 surface/checkpoint/API session 持续核验，结果再以 parent message ID 关联。
标题隐藏不再废弃该绑定。

正常停止并用最新二进制重开同一 coordinator 后，原 dispatch 没有重发，
reviewer 完成独立验证，revision 4 / COMPLETED / diagnostics=[]。
`final.txt` 精确为 `ALL_OPENCODE_FINAL_OK\n`，22 字节。
该次恢复是正常重开，不宣称覆盖操作系统崩溃恢复。

## 自动化与官方 schema 校验

- 编译后的 CLI 测试覆盖 init/explain/dry-run、真实 start 的外部启动失败边界、持久登记、
  同名 change 换 run ID 仍拒绝再次启动。
- 单元测试覆盖交互选择/取消、重复 init 不覆盖、符号链接拒绝、缺少工具不登记、
  审查退回只重做 apply/verify、三次尝试后 EXHAUSTED、窄窗口绑定和收集。
- `make check` 与定向 `go test -race` 通过。
- 官方 OpenSpec CLI 2.2.0 验证生成的 small-team schema：valid=true，issues=[]。

实际 reviewer 驳回和三轮耗尽由自动化测试覆盖，现场正常路径不宣称执行了故意失败循环。

## 最终二进制正常路径

最终 change `ready-check` 使用相同全 OpenCode 项目配置，通过真正的顶层 start 命令启动，
未手填 run ID。自动生成 run `st-6d2f17827099ba37`，正常完成：

- task → apply → verify → done；revision 4；COMPLETED；diagnostics=[]。
- builder session：`ses_dd4a95a6effeWR3FF1HB3YHcx6`。
- reviewer session：`ses_dd4a9599effe44bBNR645362U0`。
- 仅 task.md 和 .openspec.yaml 为 change planning 文件。
- `ready.txt` 精确字节为 `ALL_OPENCODE_READY_OK\n`，22 字节。
- builder 自测、reviewer 独立 Python 字节比较均通过。
- main 的 wait 返回 COMPLETED 后以自然语言汇报文件、独立验证和无剩余阻塞。
- 3 次 native submit，所有业务 channel 为 opencode-session-api，attempt=1；cmux 业务事件为 0。
- 自动登记文件为 `.agentflow/changes/ready-check.json`，包含原 run_dir 和重开命令。
- 官方 OpenSpec CLI status 将 task artifact 识别为 done，planning complete。

该次运行使用空会话修复：新 session 先通过 API 写入 noReply=true 的唯一导航标记，
不触发模型，再选择 TUI session 并检查 marker/checkpoint。绑定建立后，窗口隐藏标题不再
阻断提交或结果回收；仍持续核对原 surface、checkpoint、API session 和 parent message ID。

记录位于 `/private/tmp/af-small-oc1/ready-start.stdout.json`、ready-final-status.json、
ready-journal.json、ready-main-screen.txt。完成后重开仍保持 COMPLETED 和 3 次提交。
