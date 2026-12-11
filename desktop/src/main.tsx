import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { createRoot } from "react-dom/client";
import { Modal } from "./Modal";
import { WorkspacePanel } from "./WorkspacePanel";
import {
  type RoleRuntime,
  type Workspace,
  type WorkspaceSummary,
  type WorkspaceId,
  type WorkspaceView,
  mainToolSchema,
} from "./protocol";
import "@xterm/xterm/css/xterm.css";
import "./style.css";

type Dialog =
  | { kind: "closed" }
  | { kind: "create" }
  | { kind: "open" }
  | { kind: "rename" | "delete"; workspace: WorkspaceSummary };
function App() {
  const [workspaces, setWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [opened, setOpened] = useState<Workspace[]>([]);
  const [runtimes, setRuntimes] = useState<RoleRuntime[]>([]);
  const [active, setActive] = useState<WorkspaceId | null>(null);
  const [dialog, setDialog] = useState<Dialog>({ kind: "closed" });
  const [project, setProject] = useState("");
  const [ready, setReady] = useState(false);
  const [failure, setFailure] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const working = useRef(false);
  const [dirtyWorkspaces, setDirtyWorkspaces] = useState(
    new Map<WorkspaceId, boolean>(),
  );
  const hasDirty = [...dirtyWorkspaces.values()].some(Boolean);
  const onDirty = useCallback((id: WorkspaceId, dirty: boolean) => {
    setDirtyWorkspaces((items) => {
      if ((items.get(id) ?? false) === dirty) return items;
      const next = new Map(items);
      if (dirty) next.set(id, true);
      else next.delete(id);
      return next;
    });
  }, []);
  useEffect(() => {
    void window.agentflow.setUnsavedChanges(hasDirty);
    const prevent = (event: BeforeUnloadEvent) => {
      if (hasDirty) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", prevent);
    return () => window.removeEventListener("beforeunload", prevent);
  }, [hasDirty]);
  const onRuntime = useCallback(
    (runtime: RoleRuntime) =>
      setRuntimes((items) => {
        const rest = items.filter(
          (item) =>
            item.workspaceId !== runtime.workspaceId ||
            item.roleId !== runtime.roleId,
        );
        return [...rest, runtime];
      }),
    [],
  );
  const onSaved = useCallback(
    (view: WorkspaceView) => {
      setWorkspaces((items) => [
        ...items.filter((item) => item.id !== view.workspace.id),
        view.workspace,
      ]);
      setOpened((items) =>
        items.map((item) =>
          item.id === view.workspace.id ? view.workspace : item,
        ),
      );
      view.runtimes.forEach(onRuntime);
    },
    [onRuntime],
  );
  const onTerminalExit = useCallback((terminalId: string, code: number) => {
    setRuntimes((items) =>
      items.map((item) =>
        item.terminal?.terminalId === terminalId && item.state === "running"
          ? { ...item, state: "exited", detail: `终端已退出，退出码 ${code}` }
          : item,
      ),
    );
  }, []);
  useEffect(() => {
    const offFailure = window.agentflow.onHostFailure((event) => {
      setFailure(event.message);
      setReady(false);
    });
    const offRole = window.agentflow.onRoleState(onRuntime);
    void window.agentflow
      .hostReady()
      .then(async () => {
        const list = await window.agentflow.listWorkspaces();
        setWorkspaces(list);
        setReady(true);
      })
      .catch((reason) => setFailure(String(reason)));
    return () => {
      offFailure();
      offRole();
    };
  }, [onRuntime]);
  async function action(run: () => Promise<void>) {
    if (working.current || !ready) return;
    working.current = true;
    setBusy(true);
    setError("");
    try {
      await run();
    } catch (reason) {
      setError(String(reason));
    } finally {
      working.current = false;
      setBusy(false);
    }
  }
  async function activate(view: WorkspaceView) {
    onSaved(view);
    setOpened((items) =>
      items.some((item) => item.id === view.workspace.id)
        ? items
        : [...items, view.workspace],
    );
    setActive(view.workspace.id);
    setDialog({ kind: "closed" });
    const main = view.workspace.roles.find((role) => role.kind === "main");
    if (!main) throw new Error("工作会话缺少主 Agent，请检查保存的配置");
    try {
      onRuntime(
        await window.agentflow.startRole({
          workspaceId: view.workspace.id,
          roleId: main.id,
          cols: 80,
          rows: 24,
        }),
      );
    } catch (reason) {
      try {
        const latest = await window.agentflow.getWorkspace(view.workspace.id);
        latest.runtimes.forEach(onRuntime);
      } catch {
        /* Keep the workspace addressable after startup failure. */
      }
      throw new Error(
        `主 Agent 启动失败：${String(reason)}。请在主 Agent 设置中选择已安装工具，检查登录和权限后点击启动。`,
      );
    }
  }
  async function open(id: WorkspaceId) {
    if (opened.some((item) => item.id === id)) {
      setActive(id);
      setDialog({ kind: "closed" });
      return;
    }
    await activate(await window.agentflow.getWorkspace(id));
  }
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    await action(async () => {
      await activate(
        await window.agentflow.createWorkspace({
          name: String(data.get("name") ?? "").trim(),
          project,
          mainTool: mainToolSchema.parse(data.get("mainTool")),
        }),
      );
    });
  }
  async function deleteWorkspace(workspace: WorkspaceSummary) {
    await action(async () => {
      try {
        await window.agentflow.deleteWorkspace(workspace.id);
      } catch (reason) {
        try {
          const latest = await window.agentflow.getWorkspace(workspace.id);
          onSaved(latest);
        } catch {
          /* Retain the saved identity if cleanup could not be confirmed. */
        }
        throw reason;
      }
      setWorkspaces((items) =>
        items.filter((item) => item.id !== workspace.id),
      );
      setOpened((items) => items.filter((item) => item.id !== workspace.id));
      setRuntimes((items) =>
        items.filter((item) => item.workspaceId !== workspace.id),
      );
      if (active === workspace.id) setActive(null);
      setDialog({ kind: "closed" });
    });
  }
  return (
    <div className="app">
      <header className="titlebar">
        <span className="brand">AgentFlow</span>
        <span className="titlebar-label">本地协作工作台</span>
        <span className={`connection ${ready ? "online" : ""}`}>
          {ready
            ? "本地服务已连接"
            : failure
              ? "本地服务已断开"
              : "正在连接本地服务"}
        </span>
      </header>
      {failure && (
        <div className="failure" role="alert" data-testid="host-failure">
          {failure}。终端状态未知；请确认进程状态后重新启动应用。
        </div>
      )}
      {error && dialog.kind === "closed" && (
        <div className="error-banner" role="alert">
          <span>{error}</span>
          <button onClick={() => setError("")}>关闭提示</button>
        </div>
      )}
      <main className="main">
        <aside className="sidebar session-sidebar">
          <div className="sidebar-heading">
            <h2>工作会话</h2>
            <span>{workspaces.length}</span>
          </div>
          <div className="session-nav-actions">
            <button
              className="primary"
              disabled={!ready || busy}
              onClick={() => {
                setError("");
                setProject("");
                setDialog({ kind: "create" });
              }}
            >
              新建会话
            </button>
            <button
              disabled={!ready || busy}
              onClick={() => {
                setError("");
                setDialog({ kind: "open" });
              }}
            >
              打开会话
            </button>
          </div>
          <nav aria-label="AgentFlow 工作会话">
            <ul className="session-list">
              {[...workspaces]
                .sort((a, b) => a.createdAt.localeCompare(b.createdAt))
                .map((workspace) => {
                  const currentRuntimes = runtimes.filter(
                    (runtime) => runtime.workspaceId === workspace.id,
                  );
                  const running = currentRuntimes.filter(
                    (runtime) => runtime.state === "running",
                  ).length;
                  const unknown =
                    failure ||
                    currentRuntimes.some(
                      (runtime) => runtime.state === "unknown",
                    );
                  return (
                    <li
                      key={workspace.id}
                      className={active === workspace.id ? "selected" : ""}
                    >
                      <button
                        aria-label={`打开会话 ${workspace.name}`}
                        aria-current={
                          active === workspace.id ? "page" : undefined
                        }
                        disabled={!ready || busy}
                        onClick={() => void action(() => open(workspace.id))}
                      >
                        <strong>{workspace.name}</strong>
                        <span title={workspace.project}>
                          {workspace.project}
                        </span>
                        <small>
                          {unknown
                            ? "状态未知"
                            : running
                              ? `${running} 个角色运行中`
                              : currentRuntimes.length
                                ? "已停止"
                                : "状态未查询"}
                        </small>
                      </button>
                      <div className="session-actions">
                        <button
                          aria-label={`重命名会话 ${workspace.name}`}
                          disabled={!ready || busy}
                          onClick={() => {
                            setError("");
                            setDialog({ kind: "rename", workspace });
                          }}
                        >
                          改名
                        </button>
                        <button
                          aria-label={`删除会话 ${workspace.name}`}
                          disabled={!ready || busy}
                          onClick={() => {
                            setError("");
                            setDialog({ kind: "delete", workspace });
                          }}
                        >
                          删除
                        </button>
                      </div>
                    </li>
                  );
                })}
            </ul>
          </nav>
          {workspaces.length === 0 && (
            <p className="sidebar-empty">
              为一个项目建立工作会话。角色、终端布局与工作流独立保存。
            </p>
          )}
          <div className="future">
            <p>配置留存，进程可控</p>
            <small>
              切换会话时终端继续运行。退出应用会停止全部进程并保留配置和已确认的原生会话绑定。
            </small>
          </div>
        </aside>
        <div className="sessions-workspace">
          {!active && (
            <div className="empty">
              <div className="empty-terminal" aria-hidden="true">
                &gt;_
              </div>
              <h2>把协作留在一个工作会话里</h2>
              <p>
                选择项目，设置主 Agent 和工作角色，画出任务交接路径。
                <br />
                已有工作会话可以从左栏重新打开。
              </p>
              <button
                className="primary"
                disabled={!ready || busy}
                onClick={() => {
                  setProject("");
                  setDialog({ kind: "create" });
                }}
              >
                新建工作会话
              </button>
            </div>
          )}
          {opened.map((workspace) => (
            <WorkspacePanel
              key={workspace.id}
              initial={workspace}
              runtimes={runtimes.filter(
                (runtime) => runtime.workspaceId === workspace.id,
              )}
              visible={active === workspace.id}
              failed={!!failure}
              onSaved={onSaved}
              onRuntime={onRuntime}
              onTerminalExit={onTerminalExit}
              onDirty={onDirty}
            />
          ))}
        </div>
      </main>
      <footer>
        <span>{ready ? "本地执行" : "连接不可用"}</span>
        <span>OpenCode 主 Agent 协调 · 实际能力见任务状态</span>
        <span>D2 · 工作会话</span>
      </footer>
      {dialog.kind === "create" && (
        <Modal
          onCancel={() => {
            if (!busy) setDialog({ kind: "closed" });
          }}
        >
          <form
            className="dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="create-title"
            onSubmit={(event) => void create(event)}
          >
            <h2 id="create-title">新建工作会话</h2>
            <p>
              主 Agent
              负责协调和汇总。请选择首次启动使用的工具；项目代码不会被移动或复制。
            </p>
            <label>
              会话名称
              <input
                name="name"
                autoFocus
                required
                maxLength={120}
                disabled={busy}
                placeholder="例如：AgentFlow 桌面开发"
              />
            </label>
            <label>
              项目目录
              <input
                aria-label="项目目录"
                value={project}
                onChange={(event) => setProject(event.target.value)}
                required
                disabled={busy}
                placeholder="本地绝对目录"
              />
            </label>
            <label>
              主 Agent 工具
              <select name="mainTool" defaultValue="opencode" disabled={busy}>
                <option value="opencode">OpenCode</option>
                <option value="codex">Codex</option>
              </select>
            </label>
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void window.agentflow
                  .chooseProject()
                  .then((path) => {
                    if (path) setProject(path);
                  })
                  .catch((reason) => setError(String(reason)))
              }
            >
              选择目录
            </button>
            {error && (
              <p className="inline-error" role="alert">
                {error}
              </p>
            )}
            <div className="dialog-actions">
              <button
                type="button"
                disabled={busy}
                onClick={() => setDialog({ kind: "closed" })}
              >
                取消
              </button>
              <button className="primary" disabled={busy || !project}>
                创建工作会话
              </button>
            </div>
          </form>
        </Modal>
      )}
      {dialog.kind === "open" && (
        <Modal onCancel={() => setDialog({ kind: "closed" })}>
          <div
            className="dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="open-title"
          >
            <h2 id="open-title">打开已有工作会话</h2>
            <p>从本机已保存的工作会话中选择。</p>
            <div className="open-list">
              {workspaces.map((workspace) => (
                <button
                  key={workspace.id}
                  disabled={busy}
                  onClick={() => void action(() => open(workspace.id))}
                >
                  <strong>{workspace.name}</strong>
                  <small>{workspace.project}</small>
                </button>
              ))}
            </div>
            {!workspaces.length && <p>还没有保存的会话，请先新建。</p>}
            {error && (
              <p className="inline-error" role="alert">
                {error}
              </p>
            )}
            <div className="dialog-actions">
              <button onClick={() => setDialog({ kind: "closed" })}>
                关闭
              </button>
            </div>
          </div>
        </Modal>
      )}
      {dialog.kind === "rename" && (
        <Modal
          onCancel={() => {
            if (!busy) setDialog({ kind: "closed" });
          }}
        >
          <form
            className="dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="rename-title"
            onSubmit={(event) => {
              event.preventDefault();
              const name = String(
                new FormData(event.currentTarget).get("name") ?? "",
              ).trim();
              const id = dialog.workspace.id;
              void action(async () => {
                const latest = await window.agentflow.getWorkspace(id);
                onSaved(
                  await window.agentflow.saveWorkspace({
                    ...latest.workspace,
                    name,
                  }),
                );
                setDialog({ kind: "closed" });
              });
            }}
          >
            <h2 id="rename-title">重命名工作会话</h2>
            <label>
              会话新名称
              <input
                name="name"
                autoFocus
                required
                maxLength={120}
                defaultValue={dialog.workspace.name}
                disabled={busy}
              />
            </label>
            {error && (
              <p className="inline-error" role="alert">
                {error}
              </p>
            )}
            <div className="dialog-actions">
              <button
                type="button"
                disabled={busy}
                onClick={() => setDialog({ kind: "closed" })}
              >
                取消
              </button>
              <button className="primary" disabled={busy}>
                保存名称
              </button>
            </div>
          </form>
        </Modal>
      )}
      {dialog.kind === "delete" && (
        <Modal
          onCancel={() => {
            if (!busy) setDialog({ kind: "closed" });
          }}
        >
          <div
            className="dialog"
            role="alertdialog"
            aria-modal="true"
            aria-labelledby="delete-title"
          >
            <h2 id="delete-title">停止全部角色并删除工作会话？</h2>
            <p>
              删除「{dialog.workspace.name}」的 AgentFlow 配置。项目代码与原生
              Agent 历史保留；终端回收失败时保留此工作会话。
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
                onClick={() => void deleteWorkspace(dialog.workspace)}
              >
                停止全部并删除会话
              </button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}
const root = document.getElementById("root");
if (!root) throw new Error("工作台根节点不存在");
createRoot(root).render(<App />);
