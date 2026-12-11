# 内置工作流选择与主 Agent 职责修复

## 用户反馈与原因

主 Agent 默认初始化指令为空，因此原生 CLI 沿用通用开发者行为，回答默认在本终端实现任务。原工作流页要求用户编辑节点和出口，未提供已有 workflow 类型的选择入口。

本次改为内置模板选择、当前角色绑定和只读预览。同时，新建工作会话允许先选主 Agent 工具，首次启动使用所选工具。

## 验收范围

- 五类工作流：`lead_routed`、`build_review`、`pipeline`、`approval`、small-team `openspec`。
- 模板配置与实际角色绑定保存，流水线顺序保留，旧自定义图需确认后替换。
- 主 Agent 默认只协调、不自行实现；不能虚报当前桌面端尚未提供的派发能力。
- 已有空指令的 Agent 主角色补默认，Shell 和自定义指令保留。
- 主 Agent 初始化可选 OpenCode 或 Codex，创建前选择，首次直接启动对应 CLI。

## 回归证据

主协调先添加 `TestMainAgentDefaultsToCoordinatorInstructionsAndMigratesBlankWorkspace`，确认修复前因默认指令为空失败。默认指令和已有空配置兼容处理加入后，通过该用例。后端进一步补充自定义内容保留和 Shell 不注入 Agent 指令的验证。

UI 的模板用例覆盖五类切换、绑定、流水线顺序、旧图取消替换和重启恢复。Review 独立执行了多会话主体、五模板和 Codex 首次启动三个真实 Electron 定向用例，3/3 通过。

截图检查发现 OpenSpec 的 task 阶段错误显示为主 Agent。已改为 task 与 apply 均由实现角色负责，verify 由独立验证角色负责，与已有 small-team binding 一致。新增实际组件渲染回归和真实 Electron 断言，均通过。

Codex 原路径只启动 CLI，未传入已保存的角色指令。后端已加入进程级 developer instructions，包含初始化提示词、固定规则和主 Agent 的角色清单及模板摘要。`--model` 同时生效。指令作为单个 argv 数据传入，不提交启动任务，不改全局或项目配置。后端用 `codex debug prompt-input` 无模型核对模型可见指令，Review 复核了转义与 argv 回归。

## 最终状态

模板 UI 与主 Agent 指令修复已通过验收，独立审查问题已关闭：

- `make check` 通过。
- `make desktop-check` 通过，包含类型检查、7 项单元测试和 9 项真实 Electron 测试。
- `go test -race ./internal/desktop/...` 通过。
- UI 另行复跑真实 OpenCode 无模型创建和恢复测试，1 项通过。

已有空指令的主 Agent 在读取配置时补上默认指令，不覆盖用户自定义内容。已运行进程不会被静默替换；用户正常关闭应用、`make desktop-run` 打开新版后，重新打开原工作会话即可加载。也可以停止主 Agent 再启动，OpenCode 保留原对话。角色清单和工作流摘要在启动时生成，修改参与角色或模板后需重启主 Agent 才能更新上下文。

配置预览不等于自动执行，当前不提供自动派发或角色间业务结果推进。提示词用于明确职责，不是操作系统层面的写权限限制，也没有用付费模型任务证明 Agent 在所有输入下都会服从指令。
