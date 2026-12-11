# AgentFlow 文档入口

当前路径：OpenCode worker 使用可见 TUI 的 Session HTTP API；Codex 使用 `codex queue` 和同版本 stdio app-server；Claude 使用原生 inbox Unix socket 和私有 launch hooks。workflow 业务消息不经过 cmux。OpenCode 支持 fresh/persistent，Codex/Claude worker 仅支持 persistent。Claude 2.1.336 的真实投递与失败回收已验证，成功模型闭环受 provider HTTP 403 阻断；具体边界见下方报告。

| 文档 | 用途 |
|---|---|
| [Orca 协调机制对照](plans/2026-12-10-orca-coordination-reference.md) / [协调工具契约](desktop-coordination-protocol.md) / [真实闭环验收](evidence/desktop-coordination-20261210.md) | 已接通 OpenCode 主 Agent 协调：实时角色发现、既有 worker 原生派发、带身份报告与主 Agent 自动汇总 |
| [内置工作流契约](desktop-workflow-presets.md) / [验收记录](evidence/desktop-workflow-presets-20261210.md) | 五类 workflow 选择、角色绑定与只读预览；主 Agent 初始化工具选择与协调指令修复 |
| [第二版实施](plans/2026-12-10-desktop-v2-implementation.md) / [第二版共同协议](desktop-v2-protocol.md) / [验证记录](evidence/desktop-v2-20261210.md) | 已实现：工作会话导航、默认主 Agent、角色提示词、持久化、工作流画布配置和 OpenCode 原生恢复；自动执行尚未实现 |
| [桌面版一期设计](plans/2026-12-10-desktop-v1-design.md) / [实施计划](plans/2026-12-10-desktop-v1-implementation.md) / [D1 验证记录](evidence/desktop-d1-20261210.md) / [桌面协议](desktop-protocol.md) | Electron＋React＋Go sidecar；D1 自有终端已实现，角色持久化、工作流画布和自动协作尚未实现 |
| [五类工作流参考](../how-to-use.md#工作流类型) / [示例索引](../examples/README.md) | openspec、lead_routed、build_review、approval、pipeline 的用途、字段、流转与启动方式；模板、角色和阶段的区别 |
| [小团队入口](small-team.md) | init/start/explain、单份任务说明、实现与独立审查、失败退回及 3 次尝试上限 |
| [Claude 可见工作流](claude-visible.md) / [实测证据](evidence/claude-visible-socket-20261204.md) | Claude 原生 socket 与 hooks、正常认证、persistent 限制、未知回执恢复及 HTTP 403 验收阻塞 |
| [Orca 终端后端](orca.md) | Orca CLI、角色分屏绑定、OpenCode 原生工作流、重开与能力边界 |
| [小团队全 OpenCode 实测](evidence/small-team-opencode-e2e-20261130.md) | 编译后二进制、真实 init/start、独立审查、主 Agent 自然语言交付、零 cmux 业务消息 |
| [OpenSpec 工作流](openspec-workflows.md) / [新引擎设计](plans/2026-11-30-openspec-engine-design.md) | 标准 schema、阶段/Agent 映射、产物门禁、依赖失效、恢复与新示例 |
| [OpenSpec 引擎真实 E2E](evidence/openspec-engine-e2e-20261130.md) | 官方 CLI 校验、真实产物/实现/独立验证、正常重开无重复派发及现场限制 |
| [会话 API 修复与真实验收](evidence/session-api-fix-20261112.md) / [收缩设计](plans/2026-11-12-session-api-simplification.md) | 当前默认通信、简化的 managed CLI、长 handoff、fresh 退回闭环、重开恢复与 videocopy 真实项目证据 |
| [Codex 原生工作流设计](plans/2026-11-27-native-codex-workflow-design.md) | Codex 原生 queue 投递、app-server 结果关联、未知回执恢复，以及 workflow 消息移出 cmux 的边界 |
| [Codex 原生工作流真实 E2E](evidence/native-codex-workflow-e2e-20261127.md) | 重编译二进制、真实 YAML、OpenCode main、Codex worker、两次真实模型回合和零 cmux 业务消息证据 |
| [访谈决策](plans/2026-11-02-agentflow-interview-decisions.md) | 已确认需求和取舍，是后续文档的需求依据 |
| [架构设计](plans/2026-11-02-agentflow-design.md) | 产品边界、通信模式、会话策略和文件上下文 |
| [技术实现文档](plans/2026-11-02-agentflow-technical-spec.md) | 模块、配置、五张表、IPC、适配器及恢复规则 |
| [分步实施计划](plans/2026-11-02-agentflow-implementation-plan.md) | S0–S7 分步实施、局部交付与真实阶段出口、22 项验收场景 |
| [Go 工程使用说明](../README.md) | 构建、格式、测试、check、CLI 范围和退出码 |
| [S5 thin coordinator](../internal/coordinator/README.md) / [设计](plans/2026-11-03-s5-thin-coordinator-design.md) / [结果](evidence/s5-thin-coordinator-result.md) | 已有 run 的单实例前台 IPC、消息/stop 转发、代际与共享幂等；本地验证 PASS，原生能力 PARTIAL |
| [单 OpenCode 真实 up](evidence/s4-real-up-single-seat-3117cc8e/README.md) / [设计](plans/2026-11-03-s4-real-up-single-seat-design.md) | 先持锁、私有 snapshot/context、exact JSONL/nonce READY、同锁 coordinator IPC；一次现场验证 PASS，整体能力 PARTIAL |
| [Workflow 配置与冻结](../internal/config/README.md#可选-workflow-配置与冻结) / [loop-core](../internal/loopcore/README.md) / [IPC 接线](../internal/coordinator/README.md#workflow-event-flow) / [lead_routed 示例](../examples/lead-routed.yaml) | `build_review`、有限退回的 `approval`、固定顺序 `pipeline`、主 agent 动态选择下一个 worker 的 `lead_routed`；共用纯 reducer 与原子 reply/派发/cursor journal |
| [可注入 Workflow runner](../internal/runtime/README.md#workflow-runner) / [fake e2e 结果](evidence/workflow-runner-fake-e2e-result.md) | 显式注入 adapter 后同步消费新事件 outbox，三角色两步 fake IPC 完成；未知/失败/stop/旧代际不自动重放，默认 CLI 与真实 native 能力仍 PARTIAL |
| [CMUX OpenCode 结果采集修复](evidence/cmux-opencode-result-collection-fix-20261106.md) | 长 session export 截断导致工作流死等；改为定向只读 session DB 查询与唯一 dispatch ID 关联；本地全量检查通过，已运行旧 run 不自动重放 |
| [cmux 输入 ownership 调查](evidence/cmux-input-ownership-guard-2026-11-04.md) | cmux 0.65.2 实时 API 与同版本源码核对；exactly-once/屏幕检查不构成独占 lease，真实 NativeSubmitGuard 保持 UNIMPLEMENTED |
| [S0 结果报告](evidence/S0-result.md) | 实际执行的命令、结果、证据与未解决项 |
| [S1 结果报告](evidence/S1-result.md) / [能力矩阵](evidence/S1-capability-matrix.md) | 三工具真实版本、只读检查与运行时未验证项 |
| [S2 结果报告](evidence/S2-result.md) | 配置、布局与 validate/plan/doctor CLI 的验证及后续阶段 |
| [S6.1 结果报告](evidence/S6.1-result.md) / [上下文 API](../internal/context/README.md) / [局部实施计划](plans/2026-11-03-s6.1-context-plan.md) | run/agent 私有上下文、角色协议、manifest 与隔离/故障测试；S6 整体保持 PARTIAL |
| [S6.2 结果报告](evidence/S6.2-result.md) / [报告实施计划](plans/2026-11-03-s6.2-report-plan.md) | 独立报告、证据校验、当前代际门禁与主 agent 精简合并；跨进程/独立数据库验证，真实协作仍为 PARTIAL |
| [S6.3 结果报告](evidence/S6.3-result.md) / [恢复包实施计划](plans/2026-11-03-s6.3-bootstrap-plan.md) | 当前代际 Bootstrap/Rebuild API 与 CLI、幂等文件恢复包、fresh/persistent 和跨进程继续；真实 native 会话仍为 UNVERIFIED |
| [S7.1 结果报告](evidence/S7.1-result.md) / [有限恢复实施计划](plans/2026-11-03-s7.1-recovery-plan.md) | 有限退避、依赖门禁、持久恢复凭据与取消/stop/未知结果测试；S7 整体 PARTIAL |
| [S7.2 结果报告](evidence/S7.2-result.md) / [会话恢复实施计划](plans/2026-11-03-s7.2-session-recovery-plan.md) | 原会话优先、READY 重绑定、检查点新代际、部分启动及主动关闭门禁；fake 验证，S7 整体 PARTIAL |
| [S7.3 最终报告](evidence/S7.3-result.md) / [本地矩阵实施计划](plans/2026-11-03-s7.3-final-matrix-plan.md) | 本地故障矩阵 PASS、复现命令、最终能力/风险/未完成项；真实三工具最终出口仍 PARTIAL/UNVERIFIED |
| [probe 使用说明](../probes/README.md) | 独立检查、结构化证据、退出码和临时会话实验计划 |
| [YAML 示例](../examples/team.yaml) / [JSON 示例](../examples/team.json) | 等价的三工具嵌套分屏配置 |
| [架构说明草稿](agentflow-explainer.md) | 可视化页面的 Markdown 内容 |
| [实施路线草稿](agentflow-implementation-explainer.md) | 可视化实施页面的 Markdown 内容 |

先读最新会话 API 验收报告了解当前默认路径及限制，再按访谈决策和历史阶段报告核对其它能力；本地测试通过不替代对应工具组合的真实验收。
