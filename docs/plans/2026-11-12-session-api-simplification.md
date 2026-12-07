# 将默认通信收缩到原生会话 API

用户已批准按 2026-11-12 的诊断建议修复。目标是保持原生分屏和同一会话执行，让主 agent 直接组织工作，消除正常使用中维护 revision、generation 和 dispatch ID 的要求。

## 实施边界

默认可靠路径先覆盖 Codex lead + OpenCode workers。每个 OpenCode TUI 用自己的 loopback HTTP server 提供 API；不启动另一个隐藏执行进程。窗口仍由 cmux 创建，cmux 的 session checkpoint 只用于核对可见会话。

- 启动 worker 不调用模型、不执行角色任务；由 API 创建空会话并选入原生 TUI。
- fresh 创建新 session 并调用 `/tui/select-session`，核对可见 checkpoint 后才确认新绑定。
- 派发调用 `/session/:id/prompt_async`，派发前保存确定的原生 message ID。
- 结果通过 session message API 读取，必须关联原 user message，且 assistant 已结束、finish=stop、结果 JSON 有效。
- 请求回执丢失后查询同一 message ID，不重发 prompt。HTTP 操作和状态码保留为可诊断信息，不输出认证值和提供商响应正文。
- 重开 coordinator 沿用当前会话和已接受任务。关闭的 worker 不自动重新创建。
- pane 的启动身份与 conversation generation 分离；fresh 不要求伪造一次新 pane 启动。

本轮退出默认路径的机制：业务文本粘贴、模拟回车、`/new` 命令、模型 READY 握手，以及 OpenCode 内部 SQL 查询。已有 headless/通用 inbox 模式保留兼容，不能把这次验证推广到其它工具组合。

## 使用与任务范围

managed lead 从环境获得身份，正常使用 `workflow start --task`、`workflow wait` 和 `workflow decide`。CLI 在命令内部读取当前并发 fence；并发变化仍由已有事务拒绝。旧显式参数保留兼容。

通用项目推荐 `lead_routed`：main 每次检查 worker 的报告后决定实现、审查或修正。`build_review` 等固定流程作为明确选择保留。videocopy 的旧 Qwen 任务配置另存，日常配置改为通用角色，避免旧验收覆盖本轮 HTTP/网页需求。

## 验证

协议回归覆盖异步 pending、无关 parent、非法 final、丢失提交回执、HTTP 拒绝，以及 fresh reviewer 已收到任务时重开协调器。真实验证覆盖长篇 builder handoff → fresh reviewer changes → builder 修正 → fresh reviewer approve，并在其间重启协调器；逐次核对会话与派发次数。
