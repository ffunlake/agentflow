import {
  app,
  BrowserWindow,
  dialog,
  ipcMain,
  type IpcMainInvokeEvent,
} from "electron";
import { join, isAbsolute } from "node:path";
import { realpath, stat } from "node:fs/promises";
import { pathToFileURL } from "node:url";
import { Host, StartupEvents } from "./host";
import { z } from "zod";
import {
  emptySchema,
  openSchema,
  openResultSchema,
  resizeSchema,
  terminalSchema,
  writeSchema,
  type TerminalEvent,
  type TerminalId,
  workspaceListSchema,
  workspaceViewSchema,
  workspaceCreateSchema,
  workspaceRefSchema,
  workspaceSaveSchema,
  roleRefSchema,
  roleStartSchema,
  roleRuntimeSchema,
  validationSchema,
  type RoleRuntime,
  type WorkspaceSummary,
  type WorkspaceView,
  coordinationStatusSchema,
  type CoordinationStatus,
  terminalResponseSchema,
} from "../src/protocol";

const desktopRoot = join(__dirname, "../..");
const pagePath = join(desktopRoot, "dist/renderer/index.html");
let window: BrowserWindow | null = null;
let host: Host | null = null;
let runtime: Promise<Host> | null = null;
let cleanupFailure: Error | null = null;
let quitting = false;
let mayQuit = false;
let generation = 0;
let failure = "";
let unsavedChanges = false;
const known = new Set<TerminalId>();
const subscribed = new Set<TerminalId>();
const buffers = new Map<TerminalId, StartupEvents>();
const runtimeEvents = new Map<
  string,
  { value: RoleRuntime; sequence: number }
>();
let runtimeEventSequence = 0;
const coordinationEvents = new Map<
  string,
  { status: CoordinationStatus; sequence: number }
>();
let coordinationSequence = 0;

function report(message: string) {
  failure = message;
  console.error(JSON.stringify({ event: "desktop.host_failure", message }));
  if (window && !window.isDestroyed())
    window.webContents.send("host:failure", { event: "host.failure", message });
}
function deliver(event: TerminalEvent) {
  const id = event.params.terminalId;
  if (subscribed.has(id)) {
    if (window && !window.isDestroyed())
      window.webContents.send("terminal:event", event);
  } else {
    let queue = buffers.get(id);
    if (!queue) {
      if (buffers.size >= 256) {
        report("启动事件缓冲已满，终端状态未知");
        return;
      }
      queue = new StartupEvents();
      buffers.set(id, queue);
    }
    queue.push(event);
  }
}
function replaceRuntime() {
  const previous = host;
  const epoch = ++generation;
  known.clear();
  subscribed.clear();
  buffers.clear();
  runtimeEvents.clear();
  coordinationEvents.clear();
  const previousRuntime = runtime;
  runtime = (async () => {
    if (cleanupFailure) throw cleanupFailure;
    // Serialize reloads, including a reload that interrupts host startup.
    const old = previous ?? (previousRuntime ? await previousRuntime : null);
    if (old) {
      try {
        await old.stop();
      } catch (error) {
        cleanupFailure =
          error instanceof Error ? error : new Error(String(error));
        throw cleanupFailure;
      }
      if (host === old) host = null;
    }
    if (epoch !== generation || quitting) throw new Error("窗口已重载");
    known.clear();
    subscribed.clear();
    buffers.clear();
    failure = "";
    const next = new Host(
      process.env.AGENTFLOW_DESKTOP_HOST ??
        join(desktopRoot, "../bin/agentflow-desktop-host"),
      (event) => {
        if (event.event === "coordination.state") {
          coordinationEvents.set(event.params.workspaceId, {
            status: event.params.status,
            sequence: ++coordinationSequence,
          });
          if (window && !window.isDestroyed())
            window.webContents.send("coordination:state", event);
          return;
        }
        if (event.event !== "role.state") {
          deliver(event);
          return;
        }
        runtimeEvents.set(
          `${event.params.workspaceId}:${event.params.roleId}`,
          { value: event.params, sequence: ++runtimeEventSequence },
        );
        if (window && !window.isDestroyed())
          window.webContents.send("role:state", event);
      },
      report,
    );
    host = next;
    await next.ready;
    return next;
  })();
  void runtime.catch((error) => {
    if (epoch === generation)
      report(error instanceof Error ? error.message : String(error));
  });
}
function currentRuntime(): Promise<Host> {
  if (!runtime) throw new Error("窗口尚未就绪");
  return runtime;
}
function checkSender(event: IpcMainInvokeEvent) {
  if (
    !window ||
    event.sender !== window.webContents ||
    event.senderFrame !== window.webContents.mainFrame ||
    event.senderFrame.url !== pathToFileURL(pagePath).href
  )
    throw new Error("拒绝未知页面请求");
  if (quitting) throw new Error("应用正在退出");
}
function handle(name: string, action: (params: unknown) => unknown) {
  ipcMain.handle(name, (event, params: unknown) => {
    checkSender(event);
    return action(params);
  });
}
function assertKnown(id: TerminalId) {
  if (!known.has(id)) throw new Error("终端 ID 已失效");
}
function confirmDiscard(): boolean {
  if (!unsavedChanges || !window) return true;
  const choice = dialog.showMessageBoxSync(window, {
    type: "question",
    title: "仍有未保存的配置",
    message: "提示词或工作流草稿尚未保存。",
    detail: "返回编辑并保存，或明确丢弃本次修改。已保存的配置不会被覆盖。",
    buttons: ["返回编辑", "丢弃修改并继续"],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  });
  if (choice !== 1) return false;
  unsavedChanges = false;
  return true;
}
handle("workspace:dirty", (params) => {
  unsavedChanges = z
    .object({ dirty: z.boolean() })
    .strict()
    .parse(params).dirty;
});
function registerRuntime(value: RoleRuntime) {
  if (value.terminal) known.add(value.terminal.terminalId);
}
function latestRuntime(value: RoleRuntime, sequence: number): RoleRuntime {
  const recent = runtimeEvents.get(`${value.workspaceId}:${value.roleId}`);
  return recent && recent.sequence > sequence ? recent.value : value;
}
function latestView(view: WorkspaceView, sequence: number): WorkspaceView {
  return {
    ...view,
    runtimes: view.runtimes.map((value) => latestRuntime(value, sequence)),
  };
}
async function serviceRequest<T>(
  method: string,
  params: unknown,
  schema: z.ZodType<T>,
): Promise<T> {
  const epoch = generation;
  const current = await currentRuntime();
  if (epoch !== generation) throw new Error("窗口已重载，取消旧页面请求");
  const result = await current.request(method, params, schema);
  if (epoch !== generation || host !== current)
    throw new Error("窗口已重载，旧请求已失效");
  return result;
}
handle("workspace:list", async () => {
  const workspaces: WorkspaceSummary[] = [];
  const cursors = new Set<string>();
  let cursor = "";
  do {
    const result = await serviceRequest(
      "workspace.list",
      { cursor, limit: 50 },
      workspaceListSchema,
    );
    workspaces.push(...result.workspaces);
    cursor = result.nextCursor;
    if (cursor && cursors.has(cursor))
      throw new Error("工作会话分页游标重复，请重新启动服务");
    cursors.add(cursor);
  } while (cursor);
  return workspaces;
});
handle("coordination:status", async (params) => {
  const value = workspaceRefSchema.parse(params);
  const sequence = coordinationSequence;
  const result = await serviceRequest(
    "coordination.status",
    value,
    coordinationStatusSchema,
  );
  const latest = coordinationEvents.get(value.workspaceId);
  return latest && latest.sequence > sequence ? latest.status : result;
});
handle("workspace:create", async (params) => {
  const sequence = runtimeEventSequence;
  const value = workspaceCreateSchema.parse(params);
  if (!isAbsolute(value.project) || !(await stat(value.project)).isDirectory())
    throw new Error("请选择实际存在的绝对项目目录");
  const view = await serviceRequest(
    "workspace.create",
    { ...value, project: await realpath(value.project) },
    workspaceViewSchema,
  );
  view.runtimes.forEach(registerRuntime);
  return latestView(view, sequence);
});
handle("workspace:get", async (params) => {
  const sequence = runtimeEventSequence;
  const view = await serviceRequest(
    "workspace.get",
    workspaceRefSchema.parse(params),
    workspaceViewSchema,
  );
  view.runtimes.forEach(registerRuntime);
  return latestView(view, sequence);
});
handle("workspace:save", async (params) => {
  const sequence = runtimeEventSequence;
  const view = await serviceRequest(
    "workspace.save",
    workspaceSaveSchema.parse(params),
    workspaceViewSchema,
  );
  view.runtimes.forEach(registerRuntime);
  return latestView(view, sequence);
});
handle("workspace:delete", (params) =>
  serviceRequest(
    "workspace.delete",
    workspaceRefSchema.parse(params),
    emptySchema,
  ),
);
for (const method of ["start", "fresh", "stop"] satisfies (
  "start" | "fresh" | "stop"
)[]) {
  handle(`role:${method}`, async (params) => {
    const sequence = runtimeEventSequence;
    const parsed =
      method === "stop"
        ? roleRefSchema.parse(params)
        : roleStartSchema.parse(params);
    const result = await serviceRequest(
      `role.${method}`,
      parsed,
      roleRuntimeSchema,
    );
    registerRuntime(result);
    return latestRuntime(result, sequence);
  });
}
handle("workflow:validate", (params) =>
  serviceRequest(
    "workflow.validate",
    workspaceRefSchema.parse(params),
    validationSchema,
  ),
);

handle("project:choose", async () => {
  if (!window) throw new Error("窗口不可用");
  const result = await dialog.showOpenDialog(window, {
    title: "选择共享项目目录",
    properties: ["openDirectory"],
  });
  return result.canceled ? null : (result.filePaths[0] ?? null);
});
handle("host:ready", async () => {
  await currentRuntime();
  if (failure) throw new Error(failure);
});
handle("terminal:open", async (params) => {
  const epoch = generation;
  const value = openSchema.parse(params);
  if (!isAbsolute(value.cwd) || !(await stat(value.cwd)).isDirectory())
    throw new Error("请选择实际存在的绝对项目目录");
  const current = await currentRuntime();
  if (epoch !== generation) throw new Error("窗口已重载，取消旧页面的启动请求");
  const result = await current.request(
    "terminal.open",
    { ...value, cwd: await realpath(value.cwd) },
    openResultSchema,
  );
  if (host !== current) throw new Error("窗口已重载，旧终端 ID 已失效");
  known.add(result.terminalId);
  return result;
});
handle("terminal:write", async (params) => {
  const value = writeSchema.parse(params);
  assertKnown(value.terminalId);
  await (await currentRuntime()).request("terminal.write", value, emptySchema);
});
handle("terminal:respond", async (params) => {
  const value = terminalResponseSchema.parse(params);
  assertKnown(value.terminalId);
  await serviceRequest("terminal.respond", value, emptySchema);
});
handle("terminal:resize", async (params) => {
  const value = resizeSchema.parse(params);
  assertKnown(value.terminalId);
  await (await currentRuntime()).request("terminal.resize", value, emptySchema);
});
handle("terminal:close", async (params) => {
  const value = terminalSchema.parse(params);
  assertKnown(value.terminalId);
  await (await currentRuntime()).request("terminal.close", value, emptySchema);
});
handle("terminal:subscribe", (params) => {
  const { terminalId } = terminalSchema.parse(params);
  assertKnown(terminalId);
  subscribed.add(terminalId);
  const queued = buffers.get(terminalId);
  buffers.delete(terminalId);
  for (const event of queued?.drain() ?? []) deliver(event);
});
handle("terminal:unsubscribe", (params) => {
  const { terminalId } = terminalSchema.parse(params);
  subscribed.delete(terminalId);
});

async function createWindow() {
  window = new BrowserWindow({
    width: 1400,
    height: 900,
    minWidth: 900,
    minHeight: 600,
    title: "AgentFlow",
    backgroundColor: "#20252b",
    titleBarStyle: "hiddenInset",
    webPreferences: {
      preload: join(__dirname, "preload.cjs"),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      webSecurity: true,
    },
  });
  window.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
  window.webContents.on("will-navigate", (event) => event.preventDefault());
  window.webContents.on("will-attach-webview", (event) =>
    event.preventDefault(),
  );
  window.webContents.on("will-prevent-unload", (event) => {
    if (confirmDiscard()) event.preventDefault();
  });
  window.webContents.on(
    "did-start-navigation",
    (_event, _url, inPlace, mainFrame) => {
      if (mainFrame && !inPlace) replaceRuntime();
    },
  );
  window.webContents.on("render-process-gone", () => {
    ++generation;
    if (host) void host.stop().catch((error) => report(String(error)));
  });
  window.on("closed", () => {
    window = null;
    app.quit();
  });
  await window.loadFile(pagePath);
}
app.on("before-quit", (event) => {
  if (mayQuit) return;
  event.preventDefault();
  if (quitting) return;
  if (!confirmDiscard()) return;
  quitting = true;
  ++generation;
  void (async () => {
    try {
      const current = host ?? (runtime ? await runtime : null);
      await current?.stop();
    } catch (error) {
      report(String(error));
    }
    mayQuit = true;
    app.quit();
  })();
});
app.on("window-all-closed", () => app.quit());
void app
  .whenReady()
  .then(() => {
    app.setName("AgentFlow");
    app.on("web-contents-created", (_event, contents) => {
      contents.session.setPermissionRequestHandler(
        (_contents, _permission, callback) => callback(false),
      );
      contents.session.setPermissionCheckHandler(() => false);
    });
    return createWindow();
  })
  .catch((error) => {
    report(String(error));
    app.quit();
  });
