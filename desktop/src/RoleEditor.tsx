import { useEffect, useState, type FormEvent } from "react";
import { Modal } from "./Modal";
import { roleSchema, toolSchema, type Role } from "./protocol";

export function RoleEditor({
  role,
  running,
  busy,
  error,
  onSave,
  onCancel,
  onDirty,
  nativeSessionId,
}: {
  role: Role;
  running: boolean;
  busy: boolean;
  error: string;
  onSave: (role: Role) => void;
  onCancel: () => void;
  onDirty: (dirty: boolean) => void;
  nativeSessionId: string;
}) {
  useEffect(() => () => onDirty(false), [onDirty]);
  const [tool, setTool] = useState(role.tool);
  const [invalid, setInvalid] = useState("");
  const [pending, setPending] = useState<Role | null>(null);
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const value = roleSchema.safeParse({
      ...role,
      name: String(data.get("name") ?? "").trim(),
      tool,
      model: tool === "shell" ? "" : String(data.get("model") ?? role.model),
      initialPrompt:
        tool === "shell"
          ? ""
          : String(data.get("initialPrompt") ?? role.initialPrompt),
      taskRules:
        tool === "shell" ? "" : String(data.get("taskRules") ?? role.taskRules),
    });
    if (!value.success) {
      setInvalid(value.error.issues.map((issue) => issue.message).join("；"));
      return;
    }
    if (value.data.tool !== role.tool && nativeSessionId)
      setPending(value.data);
    else onSave(value.data);
  }
  return (
    <Modal
      onCancel={() => {
        if (!busy) onCancel();
      }}
    >
      <form
        className="dialog role-dialog"
        onSubmit={submit}
        onChange={() => onDirty(true)}
        role="dialog"
        aria-modal="true"
        aria-labelledby="role-title"
      >
        <h2 id="role-title">
          {role.kind === "main" ? "主 Agent 设置" : "工作角色设置"}
        </h2>
        <p>
          {running
            ? "角色运行中，可改名；停止后可修改工具和指令。"
            : "指令将作为数据交给所选 Agent。保存设置不会启动任务。"}
        </p>
        {role.kind === "main" && (
          <div className="main-responsibility">
            <strong>协调职责</strong>
            <p>
              主 Agent
              只负责理解任务、安排工作角色和汇总结果，不直接承担实现。主 Agent
              协调模式的 OpenCode
              通信能力以任务状态为准，其他模板仅预览；提示词本身不代表消息已发送。
            </p>
            <small>
              修改工具指令后，需先停止，再启动原对话加载配置；已保存的原生身份会保留，恢复失败时不会静默创建新对话。
            </small>
          </div>
        )}
        <label>
          角色名称
          <input
            name="name"
            autoFocus
            required
            maxLength={120}
            defaultValue={role.name}
            disabled={busy || !!pending}
          />
        </label>
        <div className="form-row">
          <label>
            终端工具
            <select
              name="tool"
              value={tool}
              disabled={running || busy || !!pending}
              onChange={(event) =>
                setTool(toolSchema.parse(event.target.value))
              }
            >
              <option value="opencode">OpenCode</option>
              <option value="codex">Codex</option>
              <option value="shell">Shell</option>
            </select>
          </label>
          <label>
            模型
            <input
              name="model"
              placeholder="使用工具默认模型"
              defaultValue={role.model}
              disabled={tool === "shell" || running || busy || !!pending}
            />
          </label>
        </div>
        <label>
          初始化提示词
          <textarea
            name="initialPrompt"
            rows={4}
            defaultValue={role.initialPrompt}
            disabled={tool === "shell" || running || busy || !!pending}
            placeholder="新对话的职责与工作范围"
          />
        </label>
        <label>
          每次任务规则
          <textarea
            name="taskRules"
            rows={4}
            defaultValue={role.taskRules}
            disabled={tool === "shell" || running || busy || !!pending}
            placeholder="例如：每次任务前使用指定 skill；当前保存规则，自动派发在后续阶段提供。"
          />
        </label>
        <small>
          {tool === "shell"
            ? "Shell 不支持模型、初始化提示词或每任务规则；选择 Shell 将清空这些 Agent 设置。"
            : "两种指令各限 32 KiB。恢复原对话不重复发送初始化任务；skill 执行以可验证记录为准。"}
        </small>
        {(invalid || error) && (
          <p className="inline-error" role="alert">
            {invalid || error}
          </p>
        )}
        {pending && (
          <section
            className="provider-confirm"
            role="alertdialog"
            aria-labelledby="provider-change-title"
          >
            <h3 id="provider-change-title">切换工具并解绑原生会话？</h3>
            <p>
              从 {role.tool} 切换到 {pending.tool} 将解除此角色与原生会话「
              {nativeSessionId}」的绑定。原生历史不会删除；保存后需显式
              {pending.tool === "shell" ? "启动新终端" : "新建对话"}。
            </p>
            <div className="dialog-actions">
              <button
                type="button"
                disabled={busy}
                onClick={() => setPending(null)}
              >
                返回设置
              </button>
              <button
                className="danger"
                type="button"
                disabled={busy}
                onClick={() => onSave(pending)}
              >
                确认解绑并保存
              </button>
            </div>
          </section>
        )}
        <div className="dialog-actions">
          <button type="button" disabled={busy} onClick={onCancel}>
            取消
          </button>
          <button className="primary" disabled={busy || !!pending}>
            保存角色
          </button>
        </div>
      </form>
    </Modal>
  );
}
