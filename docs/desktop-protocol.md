# 桌面终端协议 v1

本协议用于 Electron main 与 `agentflow-desktop-host` 的私有标准输入和标准输出。stdout 只输出 JSONL，诊断写 stderr。Electron renderer 只使用 preload 暴露的具名方法。

## 传输

每行一个 UTF-8 JSON 对象。请求 `id` 是非空字符串，在 sidecar 生命周期内唯一。请求响应可与事件交错，Electron 按 `id` 关联响应。

请求：

```json
{"id":"request-1","method":"terminal.open","params":{"roleId":"role-1","cwd":"/absolute/project","tool":"shell","cols":80,"rows":24}}
```

成功响应：

```json
{"id":"request-1","result":{"terminalId":"opaque-instance-id","pid":1234,"cwd":"/absolute/project","tool":"shell"}}
```

失败响应：

```json
{"id":"request-1","error":{"code":"INVALID_PARAMS","message":"cwd must be an existing absolute directory"}}
```

每个响应只包含 `result` 或 `error`。不得同时出现两者。

## 方法

| 方法 | params | result |
| --- | --- | --- |
| `host.hello` | `{}` | `{protocolVersion:1}` |
| `terminal.open` | `{roleId,cwd,tool,cols,rows}` | `{terminalId,pid,cwd,tool}` |
| `terminal.write` | `{terminalId,data}` | `{}` |
| `terminal.resize` | `{terminalId,cols,rows}` | `{}` |
| `terminal.close` | `{terminalId}` | `{}` |
| `host.shutdown` | `{}` | `{}` |

`tool` 是 `shell`、`codex` 或 `opencode`。D1 不接受任意命令字符串和额外 argv；Go 通过 PATH 查找 Agent。`shell` 使用现有绝对 `$SHELL`，无可用值时使用 `/bin/zsh`。进程通过 argv 启动，不将用户项目路径拼进 shell 命令。

`cwd` 必须是实际存在的绝对目录。尺寸范围为 `cols: 2..500`，`rows: 1..300`。`data` 是 UTF-8 字符串，每次输入上限 64 KiB。按 UTF-8 字节数校验请求，整行上限 1 MiB。

重复关闭一个已经退出或已关闭的终端返回成功。write 或 resize 不存在的终端返回 `TERMINAL_NOT_FOUND`。无效参数返回 `INVALID_PARAMS`，未知方法返回 `METHOD_NOT_FOUND`，工具不存在返回 `TOOL_NOT_FOUND`，启动或内部 I/O 失败返回 `INTERNAL_ERROR`。

## 事件

输出事件：

```json
{"event":"terminal.output","params":{"terminalId":"opaque-instance-id","data":"terminal output"}}
```

退出事件：

```json
{"event":"terminal.exit","params":{"terminalId":"opaque-instance-id","exitCode":0}}
```

`exitCode` 为整数。信号终止可使用 `128 + signal`。输出将跨 PTY read 的不完整 UTF-8 字符拼接后发送，不能逐块直接替换为错误字符。非法 UTF-8 序列用 U+FFFD 替换；EOF 时的残缺序列也替换，不无限等待或丢弃尾部。Electron 使用流式 UTF-8 解码再切分 JSONL，不能对每个管道 chunk 单独转字符串。

sidecar 必须先发送 `terminal.open` 响应，再发送该终端的任何事件。Electron preload/main 应保留有限的启动输出和最终退出状态，直到 renderer 建立订阅，不能丢掉 shell 首屏或快速退出事件。输出缓存溢出应明确显示截断，不静默伪装完整历史。

`terminal.close` 必须停止终端进程组并回收进程，不能仅删除内存映射。每个成功打开的终端最终恰有一次退出事件；先读完该 PTY 的尾部输出再发 exit，exit 后不再发 output。传输中断则标记状态未知，不能伪造正常 exit。进程组退出前不声明停止完成。stdout 写入单线程串行化，避免并发终端交错破坏 JSON 行。

`host.shutdown` 和 stdin EOF 都停止并回收全部受控终端。正常 shutdown 的响应在清理后写出，随后退出。Electron 退出先请求 shutdown，并用有限超时处理 sidecar 异常，禁止按端口或名称误杀其他应用。

## 页面重载与异常退出

D1 不恢复活动终端。renderer 重载或崩溃时，main 冻结新 open 请求，关闭当前 runtime 并等待其回收；完成后才允许新 renderer 使用新的 runtime。旧 terminal ID 和缓存全部失效，不自动重开原 Agent。停止未确认时显示连接故障，不继续启动替代会话。

停止按有限 TERM 等待、KILL、等待回收执行。main 只管理自己创建的 sidecar。sidecar 异常或超时不等于所有 PTY 已清理，诊断必须保留未知状态。D1 不承诺在 Go 服务被外部 SIGKILL 或操作系统崩溃时保持完整回收；这类保证需要额外进程监督，后续单独验收。

Electron 主进程退出导致 stdin 关闭时，Go 应走同一清理路径。测试需验证实际登记的 PID 与进程组，而不是只验证窗口已消失。

## 首版能力边界

本协议用于终端 I/O，不报告 Agent 业务完成。D1 打开 Codex 或 OpenCode 只显示原生交互。自动任务身份、结果校验、角色持久化和工作流执行在后续协议中单独增加。

D1 不返回或持久化 provider 原生 session ID。后续 Agent 会话协议必须把 provider、原生 session ID 和稳定角色 ID 绑定，并在关闭应用时停止 PTY/CLI 进程、保留该绑定。恢复时必须确认 provider 恢复的是同一对话；不能确认时报告恢复失败，不能静默启动新对话。
