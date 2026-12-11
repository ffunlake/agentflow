# 桌面内置工作流选择与预览

用户选择 AgentFlow 已有的五类工作流，查看系统生成的只读流程预览。不再要求用户编辑节点、出口或派发预算。角色仍由用户动态增删。主 Agent 协调模式实时发现全部现有 worker，OpenCode 主从已接通工具派发与报告；其他模板仍绑定相应职责，保存不表示任务执行。协调增量以[工具契约](desktop-coordination-protocol.md)为准。

## 配置契约

现有 `workflow` 对象新增可选 `preset` 字段：

```text
preset: {
  type: "lead_routed"|"build_review"|"pipeline"|"approval"|"openspec",
  workers: string[], executor: string, reviewer: string, approver: string,
  maxAttempts: integer 1..10
}
```

保留现有 nodes/edges/maxDispatches 只用于旧配置兼容。选择内置模板后清空这些旧图字段为 `[]/[]/100`，模板是权威来源，不根据旧节点猜测类型。无 preset 的旧图保持原数据，界面说明“旧版自定义配置，选择模板后替换”，未确认应用前不得丢弃。

`workflow.validate` 存在 preset 时按模板规则检查，不能再要求 nodes 有 main。主 Agent 始终取 workspace 的唯一 main。引用必须属于当前工作区；除 approval 的 approver 可以选 main，其他参与者均为 worker。草稿允许未绑定角色，保存可以成功；校验提示缺项。未知类型、重复/跨会话角色、超界次数是无效配置。

五种模式与参与字段：

| 类型 | 用户可读名称 | 配置 | 预览语义 |
| --- | --- | --- | --- |
| lead_routed | 主 Agent 协调 | workers 至少一个 | 主 Agent 每次选一个角色派发，结果回主 Agent，再决定下一步 |
| build_review | 实现与独立审查 | executor、reviewer，二者不同 | 主 Agent → 实现 → 审查，通过交付，不通过回实现 |
| pipeline | 顺序流水线 | workers 有序列表，至少一个，不重复 | 主 Agent → 按顺序各工作角色 → 主 Agent 汇总 |
| approval | 执行与审批 | executor、approver，二者不同 | 执行 → 审批，通过交付，退回执行；审批人可为主 Agent |
| openspec | 任务说明、实现与验证 | executor、reviewer，二者不同 | 使用已有 small-team 预设：task → apply → verify；验证失败返回 apply |

OpenSpec 在此选择的是项目已实现的 small-team schema 预设，必须直接标明范围，不把它当作任意 OpenSpec schema 的通用编辑器。

`maxAttempts` 是模板编辑数据，不是每类现有引擎的同名顶层字段。`lead_routed` 不显示或使用此值，不编译为 `max_attempts`。`pipeline` 映射为 workflow 顶层 `max_attempts`；`build_review` 和此处单步骤 `approval` 映射为步骤 `max_attempts`；small-team `openspec` 将值映射到 task、apply、verify 三个 binding 的 `max_attempts`。配置页必须按类型显示含义，不能给主 Agent 协调模式添加不存在的重试规则。单步骤审批是现有 approval 的最小有效实例，不声称此页可编辑任意多步骤审批。

新建工作会话默认 `lead_routed`，不保存独立 worker 子集；实时角色清单中的所有 worker 都是候选，实际人选由主 Agent 根据查询到的职责和状态决定。角色不足时不自动创建或按名称推测。其他固定模板删除工作角色后会移除相应绑定，保留模板类型并提示重新绑定。

## 主 Agent 初始化

主 Agent 应明确只协调、不直接实现；新建会话初始化提示词和每次规则不得为空。已有空指令和已知旧默认指令的 Agent 主角色迁移到工具驱动规则，保留用户自定义内容、原生 session ID 和 Shell 空指令。主 Agent 使用 `agentflow_context` 查询实时角色与能力，通过当前可用工具派发，不依赖启动时快照。不能注入旧 CLI workflow start 等未绑定命令，未确认提交时不能谎称已经派发。

`workspace.create` 参数增加可选 `mainTool:"opencode"|"codex"`，缺省 opencode。创建前界面允许选择工具，Go 直接保存选中工具，不能先启动默认 OpenCode 再修改。已保存会话保持原工具。

## 验收

- 五类均可选择、显示区别和只读预览，用户不必画线。
- 绑定实际角色，保存重启保持所选类型、顺序和角色。
- 缺角色、同人自审、跨会话引用得到明确错误，不能虚报已派发。
- 新建会话可选 Codex 或 OpenCode，首次启动即对应工具。
- 已有空主指令补默认，自定义和 Shell 配置不被覆盖，原生 session ID 保留。
