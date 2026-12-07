# OpenSpec 引擎验证

## 实现范围

读取标准 OpenSpec v1 schema/模板；AgentFlow bindings 指定执行者、可选审查者和退回目标。
依赖调度、完成状态、重试次数、暂停恢复和后继失效由新 reducer 执行，现有 native transport
和持久身份/幂等门禁继续复用。旧 workflow 类型保留兼容。

## 官方工具兼容

使用 `@fission-ai/openspec@2.2.0`：

- 仓库 `agentflow` schema 校验为 valid=true、issues=[]。
- 隔离测试 `smoke` schema 校验为 valid=true、issues=[]。
- 真实产物完成后，官方 status 返回 proposal/tasks 均 done，isPlanningComplete=true。
- 官方 instructions apply 返回 complete=1、remaining=0、state=all_done。

## 真实 YAML E2E

- 二进制：重新编译的 `bin/agentflow`。
- YAML：`/private/tmp/af-os1/team2.yaml`。
- Run：`os-real-2`，状态目录 `/private/tmp/af-os1/run2`。
- 项目：`/private/tmp/af-os1/project`，change：`smoke-check`。
- 拓扑：OpenCode main；两个独立 Codex worker，分别为 builder/reviewer。
- 顺序：proposal → tasks → apply → verify → done。
- 最终 revision：5；phase：COMPLETED；四个阶段完成标志均 true；diagnostics=[]。
- 结果文件：`result.txt`，精确内容 `OPEN_SPEC_REAL_OK\n`，18 字节。
- planning 产物：`.openspec.yaml`、proposal.md、tasks.md；task 1.1 为 [x]。
- reviewer 独立读取实际文件，确认内容、metadata schema 和任务完成情况后回传。

SQL journal 观察到一次 start 和四次 handoff；四条 native submit，各 attempt=1，
通道均为 `codex-native-queue:*`。CMUX_SEND/CMUX_INBOX/CMUX_WORKFLOW 业务事件为零。
cmux 审计 wrapper 遇到任何 agent 子命令即退出失败；本次没有触发。

已完成状态下正常停止 coordinator，使用最新二进制重开同一 run；仍为 revision 5/COMPLETED，
原生 submit 数仍为 4，没有重复投递。运行中重开及退回后失效的行为另由自动化测试覆盖，
本次现场不宣称验证了运行中崩溃恢复。

核验后正常停止重开的 coordinator，并关闭本次创建的 workspace:1000070042/1000070043；
保留隔离项目、状态库和原生 result receipt，原有 workspace 未改动。

## 现场限制

第一次 all-OpenCode 席位启动停在既有的空会话可见性检查：checkpoint/API 已有 session，
但 TUI 不显示唯一标题，select-session 随后超时，未派发 OpenSpec 任务。
随后改用已验证的 Codex worker 原生队列通道完成上述真实测试。
Codex 启动期间发生 provider 重连和一次临时 interrupted 诊断，最终持久 turn 完成后
正常回收，没有重发。

## 自动化验证

覆盖 schema 循环/路径、模板冻结、未知 Agent、依赖顺序、审查退回和后继失效、
累计尝试耗尽、暂停审查后恢复、旧回复拒绝、缺失产物、未完成任务和数据库重开。
全量 `make check` 与新模块定向 race 检查通过。
