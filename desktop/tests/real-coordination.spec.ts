import {
  test,
  expect,
  _electron,
  type ElectronApplication,
} from "@playwright/test";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { z } from "zod";
import { nativeAPI, privateMCP } from "./provider-api";
import {typeNativeDraft} from "./terminal-input";

const nativeMessageSchema = z.array(
  z.object({
    info: z.object({
      id: z.string(),
      role: z.string(),
      modelID: z.string().optional(),
      providerID: z.string().optional(),
    }),
    parts: z.array(
      z.object({
        type: z.string(),
        text: z.string().optional(),
        tool: z.string().optional(),
        state: z
          .object({
            status: z.string().optional(),
            input: z.unknown().optional(),
            output: z.string().optional(),
          })
          .optional(),
      }),
    ),
  }),
);
function alive(pid: number) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
test("real main discovers an existing worker, dispatches a read-only task and summarizes its report", async ({}, info) => {
  test.skip(
    process.env.AGENTFLOW_REAL_COORDINATION !== "1" ||
      process.env.AGENTFLOW_ALLOW_MODEL_CALLS !== "1",
    "Requires explicit per-run model-call authorization in addition to coordination opt-in",
  );
  const root = await mkdtemp(join(tmpdir(), "agentflow-real-coordination-"));
  const project = join(root, "empty-project");
  await mkdir(project);
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env))
    if (
      value !== undefined &&
      key !== "ELECTRON_RUN_AS_NODE" &&
      !key.startsWith("AF_STUB")
    )
      env[key] = value;
  env.AGENTFLOW_DESKTOP_DATA_DIR = join(root, "desktop-data");
  env.AGENTFLOW_DESKTOP_HOST = resolve("../bin/agentflow-desktop-host");
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  let capture: (() => Promise<unknown>) | null = null;
  let submittedNativeMessageId = "";
  try {
    app = await _electron.launch({ args: [resolve(".")], env });
    const page = await app.firstWindow();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    await page.getByRole("button", { name: "新建会话", exact: true }).click();
    await page
      .getByRole("textbox", { name: "会话名称", exact: true })
      .fill("真实只读协调验收");
    await page
      .getByRole("textbox", { name: "项目目录", exact: true })
      .fill(project);
    await page
      .getByRole("button", { name: "创建工作会话", exact: true })
      .click();
    const workspace = page.getByRole("region", {
      name: "真实只读协调验收 工作区",
      exact: true,
    });
    const mainPane = workspace.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    await expect(mainPane).toContainText("支持恢复", { timeout: 60000 });
    if (process.env.AGENTFLOW_COORDINATION_MODEL) {
      await mainPane
        .getByRole("button", { name: "停止 主 Agent", exact: true })
        .click();
      await mainPane
        .getByRole("button", { name: "编辑 主 Agent", exact: true })
        .click();
      await page
        .getByRole("dialog")
        .getByRole("textbox", { name: "模型", exact: true })
        .fill(process.env.AGENTFLOW_COORDINATION_MODEL);
      await page.getByRole("button", { name: "保存角色", exact: true }).click();
      await mainPane
        .getByRole("button", { name: "启动 主 Agent", exact: true })
        .click();
      await expect(mainPane).toContainText("支持恢复", { timeout: 60000 });
    }
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    const editor = page.getByRole("dialog", { name: "工作角色设置" });
    await editor
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("只读目录核验员");
    if (process.env.AGENTFLOW_COORDINATION_MODEL)
      await editor
        .getByRole("textbox", { name: "模型", exact: true })
        .fill(process.env.AGENTFLOW_COORDINATION_MODEL);
    await editor
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill(
        "你是只读目录核验员。只读检查当前项目目录，不编辑任何文件。收到带dispatch身份的任务后，执行最少必要检查，通过agentflow_report工具提交实际结果与证据，不把回答聊天当成提交报告。",
      );
    await editor
      .getByRole("textbox", { name: "每次任务规则", exact: true })
      .fill("只读，不写文件，不访问外部服务。报告必须关联本次dispatchId。");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    const workerPane = workspace.getByRole("region", {
      name: "只读目录核验员 终端",
      exact: true,
    });
    await expect(workerPane).toContainText("支持恢复", { timeout: 60000 });
    const before = await page.evaluate(async () => {
      const item = (await window.agentflow.listWorkspaces()).find(
        (value) => value.name === "真实只读协调验收",
      );
      if (!item) throw new Error("workspace missing");
      return window.agentflow.getWorkspace(item.id);
    });
    const main = before.workspace.roles.find((role) => role.kind === "main"),
      worker = before.workspace.roles.find(
        (role) => role.name === "只读目录核验员",
      );
    const mainRuntime = before.runtimes.find(
        (value) => value.roleId === main?.id,
      ),
      workerRuntime = before.runtimes.find(
        (value) => value.roleId === worker?.id,
      );
    if (!main || !worker || !mainRuntime?.terminal || !workerRuntime?.terminal)
      throw new Error("native runtime missing");
    pids.add(mainRuntime.terminal.pid);
    pids.add(workerRuntime.terminal.pid);
    const mainAPI = nativeAPI(
        mainRuntime.terminal.pid,
        before.workspace.project,
      ),
      workerAPI = nativeAPI(
        workerRuntime.terminal.pid,
        before.workspace.project,
      );
    capture = async () => ({
      status: await page.evaluate(
        async (id) => window.agentflow.coordinationStatus(id),
        before.workspace.id,
      ),
      mainSessionId: mainRuntime.nativeSessionId,
      workerSessionId: workerRuntime.nativeSessionId,
      mainMessages: await mainAPI(
        `/session/${mainRuntime.nativeSessionId}/message`,
      ),
      workerMessages: await workerAPI(
        `/session/${workerRuntime.nativeSessionId}/message`,
      ),
      submittedNativeMessageId,
    });
    const mainTools = await privateMCP(mainRuntime.terminal.pid, before.workspace.project);
    const contextResultSchema = z.object({
      result: z.object({content: z.array(z.object({type: z.string(), text: z.string()})), isError: z.boolean().optional()}),
    });
    const roleAvailabilitySchema = z.object({roles: z.array(z.object({roleId: z.string(), available: z.boolean(), detail: z.string()}))});
    await expect.poll(async () => {
      // Read-only readiness gate. The model must still discover/select/dispatch on its own.
      const result = contextResultSchema.parse(await mainTools.rpc("tools/call", {name: "agentflow_context", arguments: {}}));
      expect(result.result.isError).not.toBe(true);
      const content = result.result.content.find(item => item.type === "text");
      if (!content) throw new Error("Context tool returned no text");
      const context = roleAvailabilitySchema.parse(JSON.parse(content.text));
      const candidate = context.roles.find(role => role.roleId === worker.id);
      return candidate?.available ? "ready" : candidate?.detail || "worker absent";
    }, {timeout: 15000, message: "Worker must be idle and free of manual draft before any model task is submitted"}).toBe("ready");
    await workspace.getByRole("tab", { name: "任务状态", exact: true }).click();
    await expect(
      workspace.getByText("协调能力已开启", { exact: true }),
    ).toBeVisible({ timeout: 30000 });
    await workspace.getByRole("tab", { name: "终端", exact: true }).click();
    const task =
      "请安排只读目录核验员检查当前目录（含隐藏文件）的条目数。不要自己代做，等报告后用 AF_COORDINATION_FINAL 汇总。只读，不写文件。";
    const originalMessages = nativeMessageSchema.parse(await mainAPI(`/session/${mainRuntime.nativeSessionId}/message`));
    const originalIds = new Set(originalMessages.map(message => message.info.id));
    await typeNativeDraft(page, mainPane, task);
    await page.screenshot({path: info.outputPath("00-main-draft-before-enter.png")});
    await page.keyboard.press("Enter");
    await expect.poll(async () => {
      const messages = nativeMessageSchema.parse(await mainAPI(`/session/${mainRuntime.nativeSessionId}/message`));
      const submitted = messages.find(message => !originalIds.has(message.info.id) && message.info.role === "user" && message.parts.filter(part => part.type === "text").map(part => part.text ?? "").join("\n") === task);
      submittedNativeMessageId = submitted?.info.id ?? "";
      return !!submitted;
    }, {timeout: 10000, message: "Native session must contain a new user message matching the complete submitted task exactly"}).toBe(true);
    await expect
      .poll(
        async () => {
          const status = await page.evaluate(
            async (id) => window.agentflow.coordinationStatus(id),
            before.workspace.id,
          );
          return status.tasks.some(
            (item) =>
              item.roleId === worker.id &&
              item.state === "completed" &&
              item.notificationState === "sent",
          );
        },
        {
          timeout: 120000,
          intervals: [1000, 2000, 3000],
          message: "real model must dispatch, worker report, and notify main",
        },
      )
      .toBe(true);
    let mainMessages = nativeMessageSchema.parse(
      await mainAPI(`/session/${mainRuntime.nativeSessionId}/message`),
    );
    await expect
      .poll(
        async () => {
          mainMessages = nativeMessageSchema.parse(
            await mainAPI(`/session/${mainRuntime.nativeSessionId}/message`),
          );
          return mainMessages.some(
            (message) =>
              message.info.role === "assistant" &&
              message.parts.some(
                (part) =>
                  part.type === "text" &&
                  part.text?.includes("AF_COORDINATION_FINAL"),
              ),
          );
        },
        { timeout: 45000, intervals: [1000, 2000] },
      )
      .toBe(true);
    const workerMessages = nativeMessageSchema.parse(
      await workerAPI(`/session/${workerRuntime.nativeSessionId}/message`),
    );
    const tools = mainMessages.flatMap((message) =>
      message.parts
        .filter((part) => part.type === "tool")
        .map((part) => part.tool ?? ""),
    );
    const workerTools = workerMessages.flatMap((message) =>
      message.parts
        .filter((part) => part.type === "tool")
        .map((part) => part.tool ?? ""),
    );
    expect(tools.some((tool) => tool.includes("agentflow_context"))).toBe(true);
    expect(tools.some((tool) => tool.includes("agentflow_dispatch"))).toBe(
      true,
    );
    expect(workerTools.some((tool) => tool.includes("agentflow_report"))).toBe(
      true,
    );
    const after = await page.evaluate(
      async (id) => ({
        view: await window.agentflow.getWorkspace(id),
        status: await window.agentflow.coordinationStatus(id),
      }),
      before.workspace.id,
    );
    expect(
      after.view.runtimes.find((value) => value.roleId === worker.id)
        ?.nativeSessionId,
    ).toBe(workerRuntime.nativeSessionId);
    expect(
      after.view.runtimes.find((value) => value.roleId === main.id)
        ?.nativeSessionId,
    ).toBe(mainRuntime.nativeSessionId);
    await workspace.getByRole("tab", { name: "任务状态", exact: true }).click();
    await page.screenshot({
      path: info.outputPath("01-real-coordination-status.png"),
    });
    await workspace.getByRole("tab", { name: "终端", exact: true }).click();
    await page.screenshot({
      path: info.outputPath("02-real-main-worker-terminals.png"),
    });
    await writeFile(
      info.outputPath("evidence.json"),
      JSON.stringify(
        {
          status: after.status,
          mainSessionId: mainRuntime.nativeSessionId,
          workerSessionId: workerRuntime.nativeSessionId,
          mainMessages,
          workerMessages,
          submittedNativeMessageId,
        },
        null,
        2,
      ),
    );
    await app.close();
    app = null;
  } finally {
    if (app) {
      if (capture)
        await capture()
          .then((value) =>
            writeFile(
              info.outputPath("failure-evidence.json"),
              JSON.stringify(value, null, 2),
            ),
          )
          .catch(() => undefined);
      const page = await app.firstWindow().catch(() => null);
      if (page)
        await page
          .screenshot({ path: info.outputPath("failure-current.png") })
          .catch(() => undefined);
      await app
        .evaluate(({ dialog }) => {
          dialog.showMessageBoxSync = () => 1;
        })
        .catch(() => undefined);
      await app.close();
    }
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
    await rm(root, { recursive: true, force: true });
  }
});
