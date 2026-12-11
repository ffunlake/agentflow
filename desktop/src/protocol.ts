import { z } from "zod";

export const roleIdSchema = z.string().min(1).max(200).brand<"RoleId">();
export const terminalIdSchema = z
  .string()
  .min(1)
  .max(200)
  .brand<"TerminalId">();
export type RoleId = z.infer<typeof roleIdSchema>;
export type TerminalId = z.infer<typeof terminalIdSchema>;
export const toolSchema = z.enum(["shell", "codex", "opencode"]);
export type Tool = z.infer<typeof toolSchema>;
export const mainToolSchema = z.enum(["opencode", "codex"]);
export const sizeSchema = z.object({
  cols: z.number().int().min(2).max(500),
  rows: z.number().int().min(1).max(300),
});
export const openSchema = sizeSchema
  .extend({
    roleId: roleIdSchema,
    cwd: z.string().min(1).max(32768),
    tool: toolSchema,
  })
  .strict();
export const writeSchema = z
  .object({
    terminalId: terminalIdSchema,
    data: z
      .string()
      .refine(
        (value) => new TextEncoder().encode(value).length <= 65536,
        "输入超过 64 KiB",
      ),
  })
  .strict();
export const resizeSchema = sizeSchema
  .extend({ terminalId: terminalIdSchema })
  .strict();
export function isTerminalResponse(data: string): boolean {
  if (data === "\x1b[I" || data === "\x1b[O") return true;
  const mouse = /^\x1b\[<([0-9]{1,2});([0-9]{1,5});([0-9]{1,5})M(?![\s\S])/.exec(data);
  if (mouse) {
    const button = Number(mouse[1]);
    const x = Number(mouse[2]);
    const y = Number(mouse[3]);
    return (
      button <= 63 &&
      (button & 32) !== 0 &&
      (button & 3) === 3 &&
      x > 0 &&
      x <= 65535 &&
      y > 0 &&
      y <= 65535
    );
  }
  return (
    new TextEncoder().encode(data).length <= 256 &&
    /^(?:\x1b\[(?:[0-9]+;[0-9]+R|[03]n|[?>][0-9]+(?:;[0-9]+)*c|[89];[0-9]+;[0-9]+t|\?[0-9]{1,4};[0-4]\$y)|\x1b\](?:(?:10|11|12);|4;(?:[0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5]);)rgb:[0-9a-fA-F]{1,4}\/[0-9a-fA-F]{1,4}\/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\))(?![\s\S])/.test(
      data,
    )
  );
}
export const terminalResponseSchema = writeSchema.refine(
  (value) => isTerminalResponse(value.data),
  "仅接受终端查询应答",
);
export const terminalSchema = z
  .object({ terminalId: terminalIdSchema })
  .strict();
export const openResultSchema = z.object({
  terminalId: terminalIdSchema,
  pid: z.number().int().positive(),
  cwd: z.string().min(1),
  tool: toolSchema,
});
export type OpenResult = z.infer<typeof openResultSchema>;
export const terminalEventSchema = z.discriminatedUnion("event", [
  z
    .object({
      event: z.literal("terminal.output"),
      params: z.object({ terminalId: terminalIdSchema, data: z.string() }),
    })
    .strict(),
  z
    .object({
      event: z.literal("terminal.exit"),
      params: z.object({
        terminalId: terminalIdSchema,
        exitCode: z.number().int(),
      }),
    })
    .strict(),
]);
export type TerminalEvent = z.infer<typeof terminalEventSchema>;
export const hostEventSchema = z
  .object({ event: z.literal("host.failure"), message: z.string() })
  .strict();
export type HostEvent = z.infer<typeof hostEventSchema>;
export const responseSchema = z.union([
  z
    .object({ id: z.string().min(1), result: z.unknown() })
    .strict()
    .refine((value) => Object.hasOwn(value, "result")),
  z
    .object({
      id: z.string().min(1),
      error: z.object({ code: z.string(), message: z.string() }),
    })
    .strict(),
]);
export const emptySchema = z.object({}).strict();

export const workspaceIdSchema = z
  .string()
  .min(1)
  .max(200)
  .brand<"WorkspaceId">();
export type WorkspaceId = z.infer<typeof workspaceIdSchema>;
const promptSchema = z
  .string()
  .refine(
    (value) => new TextEncoder().encode(value).length <= 32768,
    "指令超过 32 KiB",
  );
export const roleSchema = z
  .object({
    id: roleIdSchema,
    kind: z.enum(["main", "worker"]),
    name: z.string().trim().min(1).max(120),
    tool: toolSchema,
    model: z.string(),
    initialPrompt: promptSchema,
    taskRules: promptSchema,
  })
  .strict()
  .refine(
    (role) =>
      role.tool !== "shell" ||
      (!role.model && !role.initialPrompt && !role.taskRules),
    "Shell 不支持模型或 Agent 指令",
  );
export type Role = z.infer<typeof roleSchema>;
export type Layout =
  | { kind: "leaf"; roleId: RoleId }
  | {
      kind: "split";
      id: string;
      axis: "horizontal" | "vertical";
      ratio: number;
      first: Layout;
      second: Layout;
    };
export const layoutSchema: z.ZodType<Layout> = z.lazy(() =>
  z.discriminatedUnion("kind", [
    z.object({ kind: z.literal("leaf"), roleId: roleIdSchema }).strict(),
    z
      .object({
        kind: z.literal("split"),
        id: z.string().min(1),
        axis: z.enum(["horizontal", "vertical"]),
        ratio: z.number().min(0.15).max(0.85),
        first: layoutSchema,
        second: layoutSchema,
      })
      .strict(),
  ]),
);
export const presetTypeSchema = z.enum([
  "lead_routed",
  "build_review",
  "pipeline",
  "approval",
  "openspec",
]);
export const workflowPresetSchema = z
  .object({
    type: presetTypeSchema,
    workers: z.array(roleIdSchema),
    executor: z.union([roleIdSchema, z.literal("")]),
    reviewer: z.union([roleIdSchema, z.literal("")]),
    approver: z.union([roleIdSchema, z.literal("")]),
    maxAttempts: z.number().int().min(1).max(10),
  })
  .strict();
export type WorkflowPreset = z.infer<typeof workflowPresetSchema>;
export type PresetType = WorkflowPreset["type"];
export const workflowSchema = z
  .object({
    nodes: z.array(
      z
        .object({
          roleId: roleIdSchema,
          x: z.number().finite(),
          y: z.number().finite(),
          outcomes: z.array(z.string().min(1)),
          instruction: z.string(),
        })
        .strict(),
    ),
    edges: z.array(
      z
        .object({
          id: z.string().min(1),
          source: roleIdSchema,
          outcome: z.string().min(1),
          target: z.union([roleIdSchema, z.literal("$end")]),
        })
        .strict(),
    ),
    maxDispatches: z.number().int().min(1).max(1000),
    preset: workflowPresetSchema.optional(),
  })
  .strict();
export type Workflow = z.infer<typeof workflowSchema>;
export const workspaceSchema = z
  .object({
    id: workspaceIdSchema,
    name: z.string().trim().min(1),
    project: z.string().min(1),
    revision: z.number().int().min(1),
    createdAt: z.string(),
    updatedAt: z.string(),
    roles: z.array(roleSchema).min(1).max(64),
    layout: layoutSchema.nullable(),
    workflow: workflowSchema,
  })
  .strict();
export type Workspace = z.infer<typeof workspaceSchema>;
export const workspaceSummarySchema = workspaceSchema.pick({
  id: true,
  name: true,
  project: true,
  revision: true,
  createdAt: true,
  updatedAt: true,
});
export type WorkspaceSummary = z.infer<typeof workspaceSummarySchema>;
export const roleRuntimeSchema = z
  .object({
    workspaceId: workspaceIdSchema,
    roleId: roleIdSchema,
    state: z.enum(["stopped", "running", "exited", "unknown"]),
    terminal: openResultSchema.nullable(),
    nativeSessionId: z.string(),
    resumeSupported: z.boolean(),
    detail: z.string(),
  })
  .strict()
  .refine(
    (value) => value.state !== "running" || value.terminal !== null,
    "运行中的角色缺少终端绑定",
  );
export type RoleRuntime = z.infer<typeof roleRuntimeSchema>;
export const workspaceViewSchema = z
  .object({ workspace: workspaceSchema, runtimes: z.array(roleRuntimeSchema) })
  .strict();
export type WorkspaceView = z.infer<typeof workspaceViewSchema>;
export const workspaceListSchema = z
  .object({
    workspaces: z.array(workspaceSummarySchema),
    nextCursor: z.string(),
  })
  .strict();
export const workspaceRefSchema = z
  .object({ workspaceId: workspaceIdSchema })
  .strict();
export const workspaceCreateSchema = z
  .object({
    name: z.string().trim().min(1),
    project: z.string().min(1).max(32768),
    mainTool: mainToolSchema.optional(),
  })
  .strict();
export const workspaceSaveSchema = z
  .object({ workspace: workspaceSchema })
  .strict();
export const roleRefSchema = workspaceRefSchema
  .extend({ roleId: roleIdSchema })
  .strict();
export const roleStartSchema = roleRefSchema.extend(sizeSchema.shape).strict();
export const validationSchema = z
  .object({ valid: z.boolean(), errors: z.array(z.string()) })
  .strict();
export const roleStateEventSchema = z
  .object({ event: z.literal("role.state"), params: roleRuntimeSchema })
  .strict();
export const coordinationTaskSchema = z
  .object({
    id: z.string().min(1),
    dispatchId: z.string().min(1),
    requestId: z.string().min(1),
    roleId: roleIdSchema,
    state: z.enum([
      "pending",
      "submitted",
      "completed",
      "failed",
      "unknown",
      "interrupted",
    ]),
    task: z.string(),
    summary: z.string(),
    evidence: z.array(z.string()),
    notificationState: z.enum(["pending", "sent", "failed", "unknown", "none"]),
    createdAt: z.string(),
    updatedAt: z.string(),
  })
  .strict();
export const coordinationStatusSchema = z
  .object({
    supported: z.boolean(),
    detail: z.string(),
    tasks: z.array(coordinationTaskSchema).max(20),
  })
  .strict();
export type CoordinationStatus = z.infer<typeof coordinationStatusSchema>;
export type CoordinationTask = z.infer<typeof coordinationTaskSchema>;
export const coordinationStateEventSchema = z
  .object({
    event: z.literal("coordination.state"),
    params: z
      .object({
        workspaceId: workspaceIdSchema,
        status: coordinationStatusSchema,
      })
      .strict(),
  })
  .strict();
export type CoordinationState = z.infer<
  typeof coordinationStateEventSchema
>["params"];
export const serviceEventSchema = z.union([
  terminalEventSchema,
  roleStateEventSchema,
  coordinationStateEventSchema,
]);
export type ServiceEvent = z.infer<typeof serviceEventSchema>;

export interface DesktopAPI {
  setUnsavedChanges(dirty: boolean): Promise<void>;
  chooseProject(): Promise<string | null>;
  hostReady(): Promise<void>;
  openTerminal(params: z.infer<typeof openSchema>): Promise<OpenResult>;
  writeTerminal(params: z.infer<typeof writeSchema>): Promise<void>;
  respondTerminal(
    params: z.infer<typeof terminalResponseSchema>,
  ): Promise<void>;
  resizeTerminal(params: z.infer<typeof resizeSchema>): Promise<void>;
  closeTerminal(terminalId: TerminalId): Promise<void>;
  listWorkspaces(): Promise<WorkspaceSummary[]>;
  createWorkspace(
    params: z.infer<typeof workspaceCreateSchema>,
  ): Promise<WorkspaceView>;
  getWorkspace(workspaceId: WorkspaceId): Promise<WorkspaceView>;
  saveWorkspace(workspace: Workspace): Promise<WorkspaceView>;
  deleteWorkspace(workspaceId: WorkspaceId): Promise<void>;
  startRole(params: z.infer<typeof roleStartSchema>): Promise<RoleRuntime>;
  stopRole(params: z.infer<typeof roleRefSchema>): Promise<RoleRuntime>;
  freshRole(params: z.infer<typeof roleStartSchema>): Promise<RoleRuntime>;
  validateWorkflow(
    workspaceId: WorkspaceId,
  ): Promise<z.infer<typeof validationSchema>>;
  onRoleState(listener: (runtime: RoleRuntime) => void): () => void;
  coordinationStatus(workspaceId: WorkspaceId): Promise<CoordinationStatus>;
  onCoordinationState(listener: (event: CoordinationState) => void): () => void;
  onTerminalEvent(
    terminalId: TerminalId,
    listener: (event: TerminalEvent) => void,
  ): () => void;
  onHostFailure(listener: (event: HostEvent) => void): () => void;
}
declare global {
  interface Window {
    agentflow: DesktopAPI;
  }
}
