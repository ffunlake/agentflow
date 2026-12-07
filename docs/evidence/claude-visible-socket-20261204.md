# Claude 可见 socket 接入与验证边界

**原生投递及失败回收已验证；成功模型闭环受 provider HTTP 403 阻断。**
本记录区分真实 Claude 2.1.336 现场结果与后续 adapter 加固的离线测试。

## 真实隔离运行

在隔离项目 `/private/tmp/af-cc1/project` 使用源码构建二进制执行：

```sh
agentflow init --project /private/tmp/af-cc1/project --yes \
  --main opencode --worker claude --reviewer claude --worker-permissions full
agentflow start --project /private/tmp/af-cc1/project \
  --change smoke --run claude-real-1 --task "隔离验收任务" --json
```

首次 start 在 Claude hook 登记前超时，保留 run 和分屏；稍后正常重开原 coordinator，
返回 `COORDINATOR_READY`。没有重复执行 start 或重新创建团队。
后续通过 workflow start 发出一次原生通信测试任务。

- Run：`claude-real-1`。
- Workspace：`2DA5CB93-6A2A-402F-BE82-5F304F95B282`。
- Builder surface：`1BE74650-0415-46D8-81CD-557BC5818A03`。
- Builder session：`f4c4889c-7f15-44da-88bc-4d13c66b6cf5`。
- Reviewer session：`376b4cfe-626b-49ab-8fcd-dfc20e776a74`。
- Dispatch：`QMBQXCDPS637GBORN3L3VYQD3H`。
- Native message UUID：`e3d858b9-2cc8-428e-9313-04f56fbee458`。

两个 Claude 均在原生 TUI 启动，私有 hooks 登记各自 socket/token。
builder 的 dispatch 通过原生 Unix socket 投递，在绑定的可见 TUI 展示，
匹配 `UserPromptSubmit` hook 确认 received=true。
随后原生界面显示：

```text
API Error: Request blocked before it reached Anthropic's API (HTTP 403)
the network this request came from isn't allowed
```

关联的 `StopFailure` 写入私有 dispatch receipt：

```json
{"received":true,"completed":false,"failure":"Claude reported a failed turn"}
```

最终通过运行中的 coordinator 查询，摘要为：

```json
{
  "stage": "task",
  "status": "WORKFLOW_STATUS",
  "revision": 1,
  "phase": "EXECUTING",
  "next_action": "INSPECT_ERROR",
  "recipient": "builder",
  "delivery": "SENT",
  "diagnostics": [{"code":"CLAUDE_TURN_FAILED","path":"claude.session","message":"Claude reported a failed turn"}]
}
```

只读 SQLite 核对 `SUBMIT_REQUESTED=1`、`MESSAGE_SENT=1`，
`CMUX_SEND*`、`CMUX_INBOX*`、`CMUX_WORKFLOW*` 业务事件均为 0。
工作流保持原 revision，没有伪造 handoff、审查或完成事件。
未修改认证、网络、全局设置或 provider 来绕过 403。

原始运行资料位于：

```text
/private/tmp/af-cc1/
/private/var/folders/wv/x8nwj9tj7xz5dhqf5f2mt3hw0000gn/T/agentflow-claude-real--96e497db9be9/
```

这些是本机临时资料，后者包含私有 token，不随仓库公开。
本文 JSON 是脱敏字段摘要，不能替代完整原始证据。

## 后续离线加固

现场测试后，adapter 增加以下验证，均使用本地 socket/hook fixture，未再次调用模型：

- 单纯 socket 写入不确认 SENT，必须收到匹配输入 hook；迟到的输入可用于恢复。
- 派发与 hook 使用跨进程文件锁，保留独占 intent，未知任务不重发。
- 重复及并发 hook 不能擦除 completed/failure 终态 receipt。
- 拒绝旧代际、错误 session/cwd、关闭会话、无关输入和非法最终 JSON。
- production router、真实 SQLite 与 coordinator IPC 测试覆盖 busy Claude 重开，
  回收迟到结果、完成 pipeline、重放原请求，验证 native submission 只有 1 次且零 cmux 业务消息。
- 小团队 init 支持 Claude；可见 Claude 的 bare/safe-mode、fresh worker 及 Orca Claude worker 提前拒绝。
- endpoint 等待改为每席位最多 60 秒并遵守调用取消；首次冷启动改善尚无新的真实模型验收。

实现与本地 fixture 通过不等于本机 provider 已恢复。
完整 task → apply → verify、真实工具权限、其它 Claude 版本和系统崩溃恢复仍未验收。

## 最终工程检查与清理

- `make check`：通过格式、依赖校验、go vet、全仓库测试和最终二进制构建。
- `CGO_ENABLED=1 go test -race ./internal/runtime ./internal/coordinator ./internal/cli -run 'Test(Claude|PrepareClaude|NativeClaude|NativeWorkflowRecipients|VisibleWorkflowExamples|ProjectInitSupportsClaude)' -count=1`：三个 package 均通过。
- `git diff --check`：通过。
- 向隔离 coordinator PID 86090 发送 SIGINT，随后查询确认进程退出。
- 关闭本轮隔离 workspace `2DA5CB93-6A2A-402F-BE82-5F304F95B282`，cmux 返回 `OK workspace:1000070053`。
  首次关闭提示仍有原生进程，随后仅对此已核对的测试 workspace 使用 `--force` 关闭。
- 原 run 和项目的临时证据保留；没有为验证最新加固重复提交真实模型任务。
