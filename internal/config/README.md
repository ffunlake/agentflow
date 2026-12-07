# S2.1 配置 API

```go
source, err := config.Load("examples/team.yaml")
// 检查 err 后：
snapshot, err := config.Resolve(source, config.ResolveOptions{Tool: "codex"})
```

- `Load(path) (*Config, error)` 支持 `.yaml`、`.yml`、`.json`，只接受单个文档；完成严格 schema 和值校验，记录绝对 `SourcePath`，保留源配置中的相对路径。
- `Validate(*Config) error` 也可用于程序构造或修改后的配置；不读取文件。`version=1`，`name`、`terminal`、`lead`、`context_dir` 必填；至少一个 agent；role 非空，prompt/prompt_file 恰选一个且非空。
- `Resolve(*Config, ResolveOptions) (*Resolved, error)` 再次校验，读取 prompt 文件并复制角色、参数及布局，返回独立快照。手动构造 Config 时需要设置 `SourcePath`。
- `FieldError` 提供 `Path`、`Message`，文件错误可通过 `errors.Is/As` 获取原因，例如 `agents.main.prompt_file`、`layout.children[1].agent`。

缺省 tool/permissions/session 为 `opencode`/`full`/`fresh`，缺省 cwd 为配置文件目录。工具优先级为 agent → `ResolveOptions.Tool` → defaults → opencode；其他选项为 agent → defaults → 文档缺省值。model/args 仅属于 agent。

context_dir、defaults.cwd、agent.cwd 和 prompt_file 都相对配置文件目录解析，角色 cwd 覆盖不以 defaults.cwd 为基准。路径仅作绝对化与清理，不展开环境变量、`~` 或符号链接。args 原样复制，不推测其中的路径或执行 shell 插值；cwd、context_dir 不要求已经存在。

拒绝未知字段、重复对象键、隐式字符串类型转换、null、YAML alias/merge、自定义容器标签、非法枚举及非法角色 ID。ID 为 `[a-z][a-z0-9_-]{0,47}`。布局 agent/split 字段出现时不得为空字符串，避免空值掩盖字段冲突。布局使用强类型树，检查每个 agent 恰好引用一次；S2.2 已实现的 `internal/layout.Validate/Compile` 负责叶子/split 形态、方向、二叉 children、ratio 的默认值与 0.1–0.9 范围及纯数据编译。因此 S2.1 的成功不能表示布局合法，有限数值的非法 ratio 会原样保留供布局 API 拒绝。

快照保存绝对路径、内联提示文本、工具、权限、session、model、args 和源布局。`Digest` 为快照 JSON 去掉 digest 字段后的 SHA-256；`SourcePath` 是诊断元数据，不参与 JSON/摘要，使同目录内等价 YAML/JSON 产生相同摘要。编辑源文件或输入对象不改变已有快照；重新 Resolve 才会读取新内容。当前包不保存快照到磁盘。

Claude headless/native 的认证选择由冻结 args 决定：缺省/空 args 或 `["--bare"]` 为严格 bare，不读取 OAuth/keychain；只有精确的 `["--safe-mode"]` 显式选择 non-bare 并允许官方 CLI 复用已有 OAuth。runtime 在启动前拒绝其他 Claude args；其他工具不能使用这个 opt-in。该选择参与 Digest，随 startup snapshot 与 DB config 保存，resume 和 coordinator 正常重开复用原选择，不重读源配置或根据认证结果自动回退。

可见 cmux workflow 使用单独的 Claude socket/hooks 路径：Claude args 必须为空、worker session 必须为 persistent。启动使用正常 CLI 认证及本次私有 settings，bare/safe-mode 会禁用所需能力，提前拒绝。headless 的严格默认不受此路径影响。见 [Claude 可见工作流](../../docs/claude-visible.md)。

本包不启动进程。布局编译属于 S2.2，validate/plan/doctor CLI 和工具可用性检查属于 S2.3。

## 可选 workflow 配置与冻结

顶层 `workflow` 可省略，旧配置的 JSON 和 Digest 计算保持原约定；显式 `null`、`{}` 均拒绝。build_review 等价示例见 [workflow.yaml](../../examples/workflow.yaml) 和 [workflow.json](../../examples/workflow.json)。`validate` / `up --dry-run` 可检查并显示冻结配置；真实执行由 `up`、前台 coordinator、workflow runner 与所选 native adapter 驱动。工具组合的 live 验收状态以[使用说明](../../how-to-use.md#工作流类型)为准。

`type` 支持五个值：`openspec`、`lead_routed`、`build_review`、`approval`、`pipeline`。
省略 `type` 默认 `build_review`。类型定义与校验见 [workflow.go](workflow.go)。

| type | 专用字段 | 配置规则 |
| --- | --- | --- |
| `openspec` | `openspec.schema/project/change/bindings` | 每个产物和 apply、verify 都必须绑定非 lead 执行者，可选不同的 reviewer |
| `lead_routed` | `workers` | 非空、不重复的已配置非 lead agent 列表，由 main 决定每次派发 |
| `build_review` | `entry/completion/steps`，每步 `reviewer` | 非空步骤链，执行者与 reviewer 不同，changes 固定 self |
| `approval` | `entry/completion/steps`，每步 `approver` | 非空步骤链，执行者与 approver 不同，changes 可为 self 或更早步骤 |
| `pipeline` | `flow`、可选 `max_attempts` | flow 首尾必须是 lead，中间角色必须已配置，max_attempts 默认 3、范围 1–10 |

五种类型不能混用专用字段。small-team 是 `ProjectConfig` 生成的 `openspec` 模板，
其中 `task/apply/verify` 是阶段 ID，不是额外类型。
完整配置及示例见[工作流类型说明](../../how-to-use.md#工作流类型)。

OpenSpec 源配置必须显式指定 schema 路径、project 路径、kebab-case change 和 bindings。
binding 的 `max_attempts` 省略或为 0 时默认 3，显式有效上限为 10。
`changes` 只能指向当前阶段的上游依赖，不能指向自身或后继。
`Resolve` 读取本地 schema、模板以及可选的 `openspec/config.yaml`，冻结产物图与项目规则。
快照保留的 `definition/context/rules/operation_guidance` 不接受源 YAML 直接填写。
每个阶段必须有 binding，未知阶段和遗漏阶段均拒绝。
OpenSpec 校验及冻结实现见 [openspec.go](openspec.go)，运行时产物门禁见[OpenSpec 说明](../../docs/openspec-workflows.md)。

build_review 的 `steps` 是非空数组，每步必填 `id`、`execute.agent`、`reviewer`、`instruction`、非空字符串数组 `acceptance`、`handoff_required`、`max_attempts`、`transitions`、`next`。执行者、审查者须为已有且不同的 agent。`handoff_required` 必须为布尔值 `true`，不接受字符串、数字或 YAML `yes/on`；每步 `max_attempts` 必须是 1–10 的整数。

approval 使用相同的有序 `entry`→`next` 步骤链，但每步以必填 `approver` 代替 `reviewer`。`transitions.approve` 固定为 `next`；`transitions.changes` 可为 `self` 或任意更早的 step ID；`retry` 固定 `self`，`blocked` 固定 `pause`。`changes` 的结构化事件必须带原因，退回目标按本任务累计访问次数消费该目标的 `max_attempts`，超限进入 `EXHAUSTED`。显式 lead/main 审批时，CMUX drain 在 dispatch 到 lead 后返回 `awaiting_actor`；审批响应后用最新 revision 继续 drain。

`build_review` 的 transitions 为固定枚举：`approve: next`、`changes: self`、`retry: self`、`blocked: pause`。
`approval` 仅放宽 changes，可写更早步骤 ID；其它动作同 build_review。
`completion` 是与全部 step ID 区分的终点字符串。`entry` 必须指向一个 step；
从 entry 沿 next 必须恰好经过所有 steps，再到 completion。
重复 ID、未知 agent/目标、断链、孤立步骤、多个 completion 入边及前进环均拒绝。
这些 steps/transitions 规则不用于配置 OpenSpec、lead_routed 或 pipeline。

`ValidateWorkflow(workflow, agentIDs, lead)` 是源配置与 `layout.Compile` / `runtime.Compile` / `RunSnapshot.Validate` 共用的纯校验器；程序构造配置也必须满足同样规则。严格 loader 递归处理 workflow 的未知字段、重复键、null、alias、merge 与类型错误。恢复 resolved JSON 时，顶层字段按 JSON 标签严格区分大小写并拒绝重复键；workflow 的原始节点也递归检查，防止大小写变体绕过检查，或重复键、null 在解码时丢失。省略 workflow 的旧快照仍可恢复。

`Resolve` 深复制 workflow、workers 及 acceptance 数组；build_review 和 approval 按 entry→next 排列 steps，pipeline 规范化 `flow` 中的空格，OpenSpec 冻结完整 schema 和模板，然后一并纳入 Digest。`StartupPlan.Config`、私有 `RunSnapshot.Config` 和既有 `runs.config_snapshot` 保留同一 workflow；它们独立复制，后续修改源文件、输入对象或上游 plan 不改变既有 run。快照读取校验 Digest 与 workflow 规则，无须重读源配置或提示文件。配置包本身只负责冻结；loop-core/store 与 coordinator IPC 负责显式事件推进和 journal 进度。
