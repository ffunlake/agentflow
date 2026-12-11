import { useEffect, useRef, useState, type CSSProperties } from "react";
import { Modal } from "./Modal";
import { TerminalView } from "./TerminalPane";
import { RoleEditor } from "./RoleEditor";
import { WorkflowEditor } from "./WorkflowEditor";
import { CoordinationPanel } from "./CoordinationPanel";
import { removePresetRole } from "./workflow-presets";
import {
  arrange,
  removeLeaf,
  setRatio,
  splitLeaf,
  type Axis,
  type Bounds,
  type Layout,
} from "./layout";
import {
  roleIdSchema,
  workspaceSchema,
  type OpenResult,
  type Role,
  type RoleId,
  type RoleRuntime,
  type Workspace,
  type WorkspaceView,
  type CoordinationStatus,
} from "./protocol";

function position(bounds: Bounds): CSSProperties {
  return {
    left: `${bounds.x}%`,
    top: `${bounds.y}%`,
    width: `${bounds.width}%`,
    height: `${bounds.height}%`,
  };
}
function runtimeText(runtime: RoleRuntime | undefined, failed: boolean) {
  if (failed || runtime?.state === "unknown") return "状态未知";
  switch (runtime?.state) {
    case "running":
      return "运行中";
    case "exited":
      return "已退出";
    default:
      return "已停止";
  }
}
function TerminalSlot({
  runtime,
  visible,
  failed,
  onExit,
  inputBlocked,
}: {
  runtime: RoleRuntime | undefined;
  visible: boolean;
  failed: boolean;
  onExit: (id: string, code: number) => void;
  inputBlocked: boolean;
}) {
  const last = useRef<OpenResult | null>(null);
  if (runtime?.terminal) last.current = runtime.terminal;
  return last.current ? (
    <TerminalView
      key={last.current.terminalId}
      session={last.current}
      visible={visible}
      disconnected={failed || runtime?.state !== "running"}
      onExit={onExit}
      inputBlocked={inputBlocked}
    />
  ) : (
    <div className="terminal-placeholder">
      终端尚未启动。可在角色设置中选择已安装的 Agent，然后点击启动。
    </div>
  );
}
type DialogState =
  | { kind: "closed" }
  | {
      kind: "role";
      role: Role;
      adding: boolean;
      target: RoleId | null;
      axis: Axis;
    }
  | { kind: "delete" | "fresh"; role: Role };

export function WorkspacePanel({
  initial,
  runtimes,
  visible,
  failed,
  onSaved,
  onRuntime,
  onTerminalExit,
  onDirty,
}: {
  initial: Workspace;
  runtimes: RoleRuntime[];
  visible: boolean;
  failed: boolean;
  onSaved: (view: WorkspaceView) => void;
  onRuntime: (runtime: RoleRuntime) => void;
  onTerminalExit: (terminalId: string, code: number) => void;
  onDirty: (workspaceId: Workspace["id"], dirty: boolean) => void;
}) {
  const [draft, setDraftState] = useState(initial);
  const draftRef = useRef(initial);
  const persisted = useRef(initial);
  const [dirty, setDirty] = useState(false);
  const [editorDirty, setEditorDirty] = useState(false);
  const [workflowDirty, setWorkflowDirty] = useState(false);
  const [coordination, setCoordination] = useState<CoordinationStatus | null>(
    null,
  );
  useEffect(() => {
    onDirty(initial.id, dirty || editorDirty || workflowDirty);
    return () => onDirty(initial.id, false);
  }, [initial.id, dirty, editorDirty, workflowDirty, onDirty]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [tab, setTab] = useState<"terminal" | "workflow" | "coordination">(
    "terminal",
  );
  const [focus, setFocus] = useState<RoleId | null>(null);
  const [active, setActive] = useState<RoleId | null>(
    initial.roles.find((role) => role.kind === "main")?.id ?? null,
  );
  const [dialog, setDialog] = useState<DialogState>({ kind: "closed" });
  const [validation, setValidation] = useState<{
    valid: boolean;
    errors: string[];
  } | null>(null);
  const workarea = useRef<HTMLDivElement>(null);
  const working = useRef(false);
  useEffect(() => {
    if (initial.revision === persisted.current.revision) return;
    persisted.current = initial;
    const value = dirty
      ? { ...draftRef.current, name: initial.name, revision: initial.revision }
      : initial;
    draftRef.current = value;
    setDraftState(value);
  }, [initial, dirty]);
  const all = arrange(draft.layout);
  const view = focus ? arrange({ kind: "leaf", roleId: focus }) : all;
  function change(value: Workspace) {
    draftRef.current = value;
    setDraftState(value);
    setDirty(true);
    setValidation(null);
    setNotice("");
  }
  async function persist(value: Workspace) {
    const saved = await window.agentflow.saveWorkspace(
      workspaceSchema.parse({ ...value, revision: persisted.current.revision }),
    );
    persisted.current = saved.workspace;
    draftRef.current = saved.workspace;
    setDraftState(saved.workspace);
    setDirty(false);
    setNotice("配置已保存");
    onSaved(saved);
    return saved;
  }
  async function action(run: () => Promise<void>) {
    if (working.current || failed) return false;
    working.current = true;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await run();
      return true;
    } catch (reason) {
      setError(String(reason));
      try {
        const latest = await window.agentflow.getWorkspace(initial.id);
        latest.runtimes.forEach(onRuntime);
      } catch {
        // Preserve the last addressable runtime if the service is unavailable.
      }
      return false;
    } finally {
      working.current = false;
      setBusy(false);
    }
  }
  async function start(role: Role, fresh = false) {
    const params = {
      workspaceId: initial.id,
      roleId: role.id,
      cols: 80,
      rows: 24,
    };
    onRuntime(
      await (fresh
        ? window.agentflow.freshRole(params)
        : window.agentflow.startRole(params)),
    );
  }
  function newRole(target: RoleId | null = active, axis: Axis = "horizontal") {
    setError("");
    setDialog({
      kind: "role",
      adding: true,
      target,
      axis,
      role: {
        id: roleIdSchema.parse(crypto.randomUUID()),
        kind: "worker",
        name: "",
        tool: "opencode",
        model: "",
        initialPrompt: "",
        taskRules: "",
      },
    });
  }
  function showLayout(tree: Layout | null, id: RoleId): Layout {
    if (arrange(tree).panes.has(id))
      return tree ?? { kind: "leaf", roleId: id };
    return tree
      ? {
          kind: "split",
          id: crypto.randomUUID(),
          axis: "horizontal",
          ratio: 0.5,
          first: tree,
          second: { kind: "leaf", roleId: id },
        }
      : { kind: "leaf", roleId: id };
  }
  function show(role: Role) {
    setFocus(null);
    setActive(role.id);
    setTab("terminal");
    if (!all.panes.has(role.id))
      void action(async () => {
        await persist({
          ...draftRef.current,
          layout: showLayout(draftRef.current.layout, role.id),
        });
      });
  }
  async function saveRole(role: Role) {
    if (dialog.kind !== "role") return;
    const editing = dialog;
    await action(async () => {
      const current = draftRef.current;
      let layout = current.layout;
      if (editing.adding) {
        const target =
          editing.target && arrange(layout).panes.has(editing.target)
            ? editing.target
            : arrange(layout).panes.keys().next().value;
        layout =
          layout && target
            ? splitLeaf(layout, target, role.id, editing.axis)
            : showLayout(layout, role.id);
      }
      await persist({
        ...current,
        layout,
        roles: editing.adding
          ? [...current.roles, role]
          : current.roles.map((item) => (item.id === role.id ? role : item)),
      });
      setDialog({ kind: "closed" });
      setActive(role.id);
      setFocus(null);
      if (editing.adding) await start(role);
    });
  }
  async function deleteRole(role: Role) {
    if (role.kind === "main") return;
    await action(async () => {
      onRuntime(
        await window.agentflow.stopRole({
          workspaceId: initial.id,
          roleId: role.id,
        }),
      );
      const current = draftRef.current;
      await persist({
        ...current,
        roles: current.roles.filter((item) => item.id !== role.id),
        layout: removeLeaf(current.layout, role.id),
        workflow: {
          ...current.workflow,
          ...(current.workflow.preset
            ? { preset: removePresetRole(current.workflow.preset, role.id) }
            : {}),
          nodes: current.workflow.nodes.filter(
            (node) => node.roleId !== role.id,
          ),
          edges: current.workflow.edges.filter(
            (edge) => edge.source !== role.id && edge.target !== role.id,
          ),
        },
      });
      setDialog({ kind: "closed" });
      if (focus === role.id) setFocus(null);
    });
  }
  return (
    <section
      className="session-content"
      style={{ display: visible ? "flex" : "none" }}
      aria-label={`${draft.name} 工作区`}
      data-workspace-id={initial.id}
    >
      <div className="projectbar">
        <div className="project-info">
          <h1>{draft.name}</h1>
          <span className="project-path" title={draft.project}>
            {draft.project}
          </span>
        </div>
        <span className="save-state" role="status">
          {dirty || workflowDirty
            ? "有未保存配置"
            : notice || `已保存 · v${draft.revision}`}
        </span>
        <button
          disabled={busy || failed || !dirty}
          onClick={() =>
            void action(async () => {
              await persist(draftRef.current);
            })
          }
        >
          保存配置
        </button>
      </div>
      {error && (
        <div className="error-banner" role="alert">
          <span>
            {error}
            <small>
              {error.includes("RESUME_FAILED")
                ? "原对话恢复未确认。身份已保留；请使用该角色的“新对话”或“启动新终端”显式开始。"
                : "若为启动或权限问题，请检查工具安装与登录、项目访问权限，或在角色设置中选择已安装的工具后重试。"}
            </small>
          </span>
          <div className="error-actions">
            <button
              disabled={busy || failed}
              onClick={() =>
                void action(async () => {
                  const latest = await window.agentflow.getWorkspace(
                    initial.id,
                  );
                  latest.runtimes.forEach(onRuntime);
                  setNotice("运行状态已刷新，编辑草稿保留");
                })
              }
            >
              刷新状态
            </button>
            {error.includes("REVISION_CONFLICT") && (
              <button
                onClick={() =>
                  void action(async () => {
                    const latest = await window.agentflow.getWorkspace(
                      initial.id,
                    );
                    persisted.current = latest.workspace;
                    draftRef.current = latest.workspace;
                    setDraftState(latest.workspace);
                    setDirty(false);
                    onSaved(latest);
                  })
                }
              >
                放弃草稿并重新加载
              </button>
            )}
            <button onClick={() => setError("")}>关闭提示</button>
          </div>
        </div>
      )}
      <div className="session-body">
        <aside className="role-sidebar">
          <div className="sidebar-heading">
            <h2>当前会话角色</h2>
            <span>{draft.roles.length}/64</span>
          </div>
          <ul className="roles">
            {draft.roles.map((role) => {
              const runtime = runtimes.find((item) => item.roleId === role.id);
              return (
                <li
                  key={role.id}
                  className={active === role.id ? "selected" : ""}
                  data-testid="role-card"
                  data-kind={role.kind}
                >
                  <button
                    className="role-select"
                    onClick={() => show(role)}
                    aria-label={`显示 ${role.name}`}
                    aria-pressed={active === role.id}
                  >
                    <span className="role-name">
                      {role.name}
                      {role.kind === "main" && (
                        <span className="main-badge">主</span>
                      )}
                    </span>
                    <span className="role-meta">
                      <span
                        className={
                          runtime?.state === "running" && !failed
                            ? "live-dot"
                            : "idle-dot"
                        }
                      />
                      {role.tool} · {runtimeText(runtime, failed)}
                    </span>
                    {!all.panes.has(role.id) && (
                      <span className="hidden-label">面板已隐藏</span>
                    )}
                  </button>
                  <div className="role-actions">
                    <button
                      disabled={busy || failed}
                      aria-label={`设置 ${role.name}`}
                      onClick={() => {
                        setError("");
                        setDialog({
                          kind: "role",
                          role,
                          adding: false,
                          target: null,
                          axis: "horizontal",
                        });
                      }}
                    >
                      设置
                    </button>
                    {role.kind !== "main" && (
                      <button
                        aria-label={`删除 ${role.name}`}
                        disabled={busy || failed}
                        onClick={() => {
                          setError("");
                          setDialog({ kind: "delete", role });
                        }}
                      >
                        删除
                      </button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
          <button
            className="add-role"
            disabled={busy || failed || draft.roles.length >= 64}
            onClick={() => newRole()}
          >
            添加工作角色
          </button>
          <p className="sidebar-empty">
            主 Agent 是固定协调入口。隐藏面板会保留进程；停止后可修改 Agent
            指令。
          </p>
        </aside>
        <div className="workspace">
          <div
            className="workspace-heading"
            role="tablist"
            aria-label="工作区视图"
          >
            <button
              role="tab"
              aria-selected={tab === "terminal"}
              onClick={() => setTab("terminal")}
            >
              终端
            </button>
            <button
              role="tab"
              aria-selected={tab === "workflow"}
              onClick={() => setTab("workflow")}
            >
              工作流配置
            </button>
            <button
              role="tab"
              aria-selected={tab === "coordination"}
              onClick={() => setTab("coordination")}
            >
              任务状态
            </button>
            {focus && tab === "terminal" && (
              <button onClick={() => setFocus(null)}>恢复全部分屏</button>
            )}
          </div>
          <div
            className="workarea"
            ref={workarea}
            style={{ display: tab === "terminal" ? "block" : "none" }}
          >
            {!view.panes.size && (
              <div className="empty">
                <h2>面板已隐藏</h2>
                <p>从当前会话角色中选择一个角色重新显示。</p>
              </div>
            )}
            {draft.roles.map((role) => {
              const bounds = view.panes.get(role.id);
              const runtime = runtimes.find((item) => item.roleId === role.id);
              return (
                <section
                  key={role.id}
                  className={`terminal-pane ${active === role.id ? "active" : ""}`}
                  style={bounds ? position(bounds) : { display: "none" }}
                  aria-label={`${role.name} 终端`}
                  data-testid="terminal-pane"
                  data-role-id={role.id}
                  data-terminal-id={runtime?.terminal?.terminalId ?? ""}
                  data-pid={runtime?.terminal?.pid ?? ""}
                >
                  <div
                    className="pane-heading"
                    onClick={() => setActive(role.id)}
                  >
                    <button
                      className="pane-title"
                      onClick={() => setActive(role.id)}
                    >
                      {role.name}
                      <span>{role.tool}</span>
                    </button>
                    <span className="pane-state">
                      {runtimeText(runtime, failed)}
                    </span>
                    <div className="pane-tools">
                      <button
                        aria-label={`${role.name} 左右拆分`}
                        disabled={busy || failed || draft.roles.length >= 64}
                        onClick={() => newRole(role.id, "horizontal")}
                      >
                        左右拆分
                      </button>
                      <button
                        aria-label={`${role.name} 上下拆分`}
                        disabled={busy || failed || draft.roles.length >= 64}
                        onClick={() => newRole(role.id, "vertical")}
                      >
                        上下拆分
                      </button>
                      <button
                        aria-label={`${role.name} 聚焦`}
                        onClick={() =>
                          setFocus(focus === role.id ? null : role.id)
                        }
                      >
                        {focus === role.id ? "还原" : "聚焦"}
                      </button>
                      <button
                        aria-label={`${role.name} 隐藏`}
                        disabled={busy || failed}
                        onClick={() =>
                          void action(async () => {
                            await persist({
                              ...draftRef.current,
                              layout: removeLeaf(
                                draftRef.current.layout,
                                role.id,
                              ),
                            });
                            if (focus === role.id) setFocus(null);
                          })
                        }
                      >
                        隐藏
                      </button>
                    </div>
                  </div>
                  <div className="runtime-bar">
                    <span>
                      {role.tool === "shell"
                        ? "Shell 无原生 Agent 对话"
                        : runtime?.nativeSessionId
                          ? `原生会话 ${runtime.nativeSessionId} · ${runtime.resumeSupported ? "支持恢复" : "恢复不可用"}`
                          : "原生会话待确认 · 恢复不可用"}
                    </span>
                    <div>
                      {runtime?.state === "running" ? (
                        <button
                          disabled={busy || failed}
                          aria-label={`停止 ${role.name}`}
                          onClick={() =>
                            void action(async () => {
                              onRuntime(
                                await window.agentflow.stopRole({
                                  workspaceId: initial.id,
                                  roleId: role.id,
                                }),
                              );
                            })
                          }
                        >
                          停止
                        </button>
                      ) : (
                        <button
                          disabled={
                            busy || failed || runtime?.state === "unknown"
                          }
                          aria-label={`启动 ${role.name}`}
                          onClick={() => void action(() => start(role))}
                        >
                          {role.tool !== "shell" && runtime?.nativeSessionId
                            ? "请求恢复"
                            : "启动"}
                        </button>
                      )}
                      <button
                        disabled={busy || failed}
                        aria-label={`${role.tool === "shell" ? "新终端" : "新对话"} ${role.name}`}
                        onClick={() => {
                          setError("");
                          setDialog({ kind: "fresh", role });
                        }}
                      >
                        {role.tool === "shell" ? "启动新终端" : "新对话"}
                      </button>
                      <button
                        disabled={busy || failed}
                        aria-label={`编辑 ${role.name}`}
                        onClick={() => {
                          setError("");
                          setDialog({
                            kind: "role",
                            role,
                            adding: false,
                            target: null,
                            axis: "horizontal",
                          });
                        }}
                      >
                        设置
                      </button>
                    </div>
                  </div>
                  {runtime?.detail && (
                    <div className="runtime-detail">{runtime.detail}</div>
                  )}
                  <TerminalSlot
                    runtime={runtime}
                    visible={visible && tab === "terminal" && !!bounds}
                    failed={failed}
                    onExit={onTerminalExit}
                    inputBlocked={
                      coordination?.tasks.some(
                        (task) =>
                          task.roleId === role.id &&
                          (task.state === "pending" ||
                            task.state === "submitted" ||
                            task.state === "unknown"),
                      ) ?? false
                    }
                  />
                </section>
              );
            })}
            {!focus &&
              view.dividers.map((divider) => (
                <div
                  key={divider.id}
                  role="separator"
                  tabIndex={0}
                  aria-label={
                    divider.axis === "horizontal"
                      ? "调整左右分屏比例"
                      : "调整上下分屏比例"
                  }
                  aria-orientation={
                    divider.axis === "horizontal" ? "vertical" : "horizontal"
                  }
                  aria-valuenow={Math.round(divider.ratio * 100)}
                  aria-valuemin={15}
                  aria-valuemax={85}
                  className={`divider ${divider.axis}`}
                  style={
                    divider.axis === "horizontal"
                      ? {
                          left: `${divider.bounds.x + divider.bounds.width * divider.ratio}%`,
                          top: `${divider.bounds.y}%`,
                          height: `${divider.bounds.height}%`,
                        }
                      : {
                          top: `${divider.bounds.y + divider.bounds.height * divider.ratio}%`,
                          left: `${divider.bounds.x}%`,
                          width: `${divider.bounds.width}%`,
                        }
                  }
                  onKeyDown={(event) => {
                    const delta =
                      event.key === "ArrowLeft" || event.key === "ArrowUp"
                        ? -0.05
                        : event.key === "ArrowRight" ||
                            event.key === "ArrowDown"
                          ? 0.05
                          : 0;
                    if (delta && !busy && !failed) {
                      event.preventDefault();
                      const tree = draftRef.current.layout;
                      if (tree)
                        void action(async () => {
                          await persist({
                            ...draftRef.current,
                            layout: setRatio(
                              tree,
                              divider.id,
                              divider.ratio + delta,
                            ),
                          });
                        });
                    }
                  }}
                  onPointerDown={(event) => {
                    if (busy || failed) return;
                    event.preventDefault();
                    event.currentTarget.setPointerCapture(event.pointerId);
                  }}
                  onPointerMove={(event) => {
                    if (
                      !event.currentTarget.hasPointerCapture(event.pointerId) ||
                      !workarea.current ||
                      !draftRef.current.layout
                    )
                      return;
                    const rect = workarea.current.getBoundingClientRect();
                    const ratio =
                      divider.axis === "horizontal"
                        ? (((event.clientX - rect.left) / rect.width) * 100 -
                            divider.bounds.x) /
                          divider.bounds.width
                        : (((event.clientY - rect.top) / rect.height) * 100 -
                            divider.bounds.y) /
                          divider.bounds.height;
                    change({
                      ...draftRef.current,
                      layout: setRatio(
                        draftRef.current.layout,
                        divider.id,
                        ratio,
                      ),
                    });
                  }}
                  onPointerUp={(event) => {
                    if (!event.currentTarget.hasPointerCapture(event.pointerId))
                      return;
                    event.currentTarget.releasePointerCapture(event.pointerId);
                    void action(async () => {
                      await persist(draftRef.current);
                    });
                  }}
                />
              ))}
          </div>
          <div
            className="workflow-tab-content"
            style={{ display: tab === "workflow" ? "flex" : "none" }}
          >
            <WorkflowEditor
              roles={draft.roles}
              workflow={draft.workflow}
              busy={busy || failed}
              validation={validation}
              onDirty={setWorkflowDirty}
              onApply={(preset, validate) =>
                action(async () => {
                  await persist({
                    ...draftRef.current,
                    workflow: {
                      preset,
                      nodes: [],
                      edges: [],
                      maxDispatches: 100,
                    },
                  });
                  setValidation(
                    validate
                      ? await window.agentflow.validateWorkflow(initial.id)
                      : null,
                  );
                })
              }
            />
          </div>
          <div
            className="coordination-tab-content"
            style={{ display: tab === "coordination" ? "block" : "none" }}
          >
            <CoordinationPanel
              workspaceId={initial.id}
              roles={draft.roles}
              visible={visible}
              failed={failed}
              revision={draft.revision}
              runtimeKey={runtimes
                .map(
                  (runtime) =>
                    `${runtime.roleId}:${runtime.state}:${runtime.nativeSessionId}:${runtime.resumeSupported}`,
                )
                .join("|")}
              onStatus={setCoordination}
              onRecover={(role) => {
                setError("");
                setDialog({ kind: "fresh", role });
              }}
            />
          </div>
        </div>
      </div>
      {dialog.kind === "role" && (
        <RoleEditor
          role={dialog.role}
          running={
            runtimes.find((item) => item.roleId === dialog.role.id)?.state ===
            "running"
          }
          busy={busy}
          error={error}
          onCancel={() => setDialog({ kind: "closed" })}
          onSave={(role) => void saveRole(role)}
          onDirty={setEditorDirty}
          nativeSessionId={
            runtimes.find((item) => item.roleId === dialog.role.id)
              ?.nativeSessionId ?? ""
          }
        />
      )}
      {(dialog.kind === "delete" || dialog.kind === "fresh") && (
        <Modal
          onCancel={() => {
            if (!busy) setDialog({ kind: "closed" });
          }}
        >
          <div
            className="dialog"
            role="alertdialog"
            aria-modal="true"
            aria-labelledby="confirm-title"
          >
            <h2 id="confirm-title">
              {dialog.kind === "delete"
                ? "删除角色并停止终端？"
                : dialog.role.tool === "shell"
                  ? "停止当前终端并启动新终端？"
                  : "停止原会话并新建对话？"}
            </h2>
            <p>
              {dialog.kind === "delete"
                ? `将停止「${dialog.role.name}」并移除其角色、布局和工作流引用。`
                : dialog.role.tool === "shell"
                  ? `「${dialog.role.name}」将停止当前进程并启动新的 Shell 终端，不恢复原终端环境。`
                  : `「${dialog.role.name}」将停止当前进程，并清除 AgentFlow 的原生会话绑定以开始新对话。原生历史不会删除。`}
            </p>
            {error && (
              <p className="inline-error" role="alert">
                {error}
              </p>
            )}
            <div className="dialog-actions">
              <button
                autoFocus
                disabled={busy}
                onClick={() => setDialog({ kind: "closed" })}
              >
                取消
              </button>
              <button
                className="danger"
                disabled={busy}
                onClick={() => {
                  if (dialog.kind === "delete") void deleteRole(dialog.role);
                  else if (dialog.kind === "fresh") {
                    const role = dialog.role;
                    void action(async () => {
                      await start(role, true);
                      setDialog({ kind: "closed" });
                    });
                  }
                }}
              >
                {dialog.kind === "delete"
                  ? "停止并删除"
                  : dialog.role.tool === "shell"
                    ? "确认启动新终端"
                    : "确认新对话"}
              </button>
            </div>
          </div>
        </Modal>
      )}
    </section>
  );
}
