import { contextBridge, ipcRenderer, type IpcRendererEvent } from "electron";
import {
  type DesktopAPI,
  type HostEvent,
  hostEventSchema,
  terminalEventSchema,
  roleStateEventSchema,
  coordinationStateEventSchema,
} from "../src/protocol";

const api: DesktopAPI = {
  setUnsavedChanges: (dirty) =>
    ipcRenderer.invoke("workspace:dirty", { dirty }),
  chooseProject: () => ipcRenderer.invoke("project:choose"),
  hostReady: () => ipcRenderer.invoke("host:ready"),
  openTerminal: (params) => ipcRenderer.invoke("terminal:open", params),
  writeTerminal: (params) => ipcRenderer.invoke("terminal:write", params),
  respondTerminal: (params) => ipcRenderer.invoke("terminal:respond", params),
  resizeTerminal: (params) => ipcRenderer.invoke("terminal:resize", params),
  closeTerminal: (terminalId) =>
    ipcRenderer.invoke("terminal:close", { terminalId }),
  listWorkspaces: () => ipcRenderer.invoke("workspace:list"),
  createWorkspace: (params) => ipcRenderer.invoke("workspace:create", params),
  getWorkspace: (workspaceId) =>
    ipcRenderer.invoke("workspace:get", { workspaceId }),
  saveWorkspace: (workspace) =>
    ipcRenderer.invoke("workspace:save", { workspace }),
  deleteWorkspace: (workspaceId) =>
    ipcRenderer.invoke("workspace:delete", { workspaceId }),
  startRole: (params) => ipcRenderer.invoke("role:start", params),
  stopRole: (params) => ipcRenderer.invoke("role:stop", params),
  freshRole: (params) => ipcRenderer.invoke("role:fresh", params),
  validateWorkflow: (workspaceId) =>
    ipcRenderer.invoke("workflow:validate", { workspaceId }),
  onRoleState: (listener) => {
    const receive = (_event: IpcRendererEvent, value: unknown) => {
      const parsed = roleStateEventSchema.safeParse(value);
      if (parsed.success) listener(parsed.data.params);
    };
    ipcRenderer.on("role:state", receive);
    return () => {
      ipcRenderer.removeListener("role:state", receive);
    };
  },
  coordinationStatus: (workspaceId) =>
    ipcRenderer.invoke("coordination:status", { workspaceId }),
  onCoordinationState: (listener) => {
    const receive = (_event: IpcRendererEvent, value: unknown) => {
      const parsed = coordinationStateEventSchema.safeParse(value);
      if (parsed.success) listener(parsed.data.params);
    };
    ipcRenderer.on("coordination:state", receive);
    return () => {
      ipcRenderer.removeListener("coordination:state", receive);
    };
  },
  onTerminalEvent: (terminalId, listener) => {
    const receive = (_event: IpcRendererEvent, value: unknown) => {
      const parsed = terminalEventSchema.safeParse(value);
      if (parsed.success && parsed.data.params.terminalId === terminalId)
        listener(parsed.data);
    };
    ipcRenderer.on("terminal:event", receive);
    void ipcRenderer
      .invoke("terminal:subscribe", { terminalId })
      .catch((error) => {
        const event: HostEvent = {
          event: "host.failure",
          message: String(error),
        };
        for (const notify of failureListeners) notify(event);
      });
    return () => {
      ipcRenderer.removeListener("terminal:event", receive);
      void ipcRenderer
        .invoke("terminal:unsubscribe", { terminalId })
        .catch(() => undefined);
    };
  },
  onHostFailure: (listener) => {
    failureListeners.add(listener);
    return () => {
      failureListeners.delete(listener);
    };
  },
};
const failureListeners = new Set<(event: HostEvent) => void>();
ipcRenderer.on("host:failure", (_event: IpcRendererEvent, value: unknown) => {
  const parsed = hostEventSchema.safeParse(value);
  if (parsed.success)
    for (const listener of failureListeners) listener(parsed.data);
});
contextBridge.exposeInMainWorld("agentflow", api);
