import {
  test,
  expect,
  _electron,
  type ElectronApplication,
  type Page,
  type Locator,
  type TestInfo,
} from "@playwright/test";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { resolve, join } from "node:path";
import { z } from "zod";
import { nativeAPI, privateMCP } from "./provider-api";
import {currentTerminalText, typeNativeDraft} from "./terminal-input";

function alive(pid: number) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
async function snapshot(page: Page) {
  return page.evaluate(async () => {
    const workspace = (await window.agentflow.listWorkspaces()).find(
      (item) => item.name === "真实 OpenCode 无模型验收",
    );
    if (!workspace) throw new Error("workspace missing");
    const view = await window.agentflow.getWorkspace(workspace.id);
    const role = view.workspace.roles.find((item) => item.kind === "main");
    const runtime = view.runtimes.find((item) => item.roleId === role?.id);
    if (!role || !runtime?.terminal) throw new Error("main runtime missing");
    return {
      workspace: view.workspace,
      role,
      runtime,
      terminal: runtime.terminal,
    };
  });
}
async function visibleSession(
  page: Page,
  pane: Locator,
  info: TestInfo,
  name: string,
) {
  const current = await snapshot(page);
  const marker =
    "AFVIEW-" +
    createHash("sha256")
      .update(current.runtime.nativeSessionId)
      .digest("hex")
      .slice(0, 12);
  try {
    await expect
      .poll(
        async () => {
          const text =
            (await pane.locator(".terminal-content").textContent()) ?? "";
          return /AgentFlow\s*主\s*Agent/.test(text) && text.includes(marker);
        },
        {
          timeout: 30000,
          message:
            "real xterm must display the native session title and exact-ID AFVIEW marker",
        },
      )
      .toBe(true);
  } finally {
    await page.screenshot({ path: info.outputPath(name) });
  }
}

test("real OpenCode visible native session resumes without a model request", async ({}, info) => {
  test.skip(
    process.env.AGENTFLOW_REAL_PROVIDER !== "1",
    "Opt in with npm run test:provider; launches real OpenCode without model tasks",
  );
  const root = await mkdtemp(join(tmpdir(), "agentflow-real-provider-"));
  const project = join(root, "empty-project");
  await mkdir(project);
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env))
    if (
      value !== undefined &&
      key !== "ELECTRON_RUN_AS_NODE" &&
      key !== "AF_STUB_STATE"
    )
      env[key] = value;
  env.AGENTFLOW_DESKTOP_HOST =
    process.env.AGENTFLOW_DESKTOP_HOST ??
    resolve("../bin/agentflow-desktop-host");
  env.AGENTFLOW_DESKTOP_DATA_DIR = join(root, "agentflow-data");
  if (process.env.AGENTFLOW_PROVIDER_NORMAL_CONFIG !== "1") {
    env.XDG_DATA_HOME = join(root, "provider-data");
    env.XDG_CONFIG_HOME = join(root, "provider-config");
    env.XDG_CACHE_HOME = join(root, "provider-cache");
  }
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  try {
    app = await _electron.launch({ args: [resolve(".")], env });
    let page = await app.firstWindow();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    await page.getByRole("button", { name: "新建会话", exact: true }).click();
    await page
      .getByRole("textbox", { name: "会话名称", exact: true })
      .fill("真实 OpenCode 无模型验收");
    await page
      .getByRole("textbox", { name: "项目目录", exact: true })
      .fill(project);
    await page
      .getByRole("button", { name: "创建工作会话", exact: true })
      .click();
    let pane = page.getByRole("region", { name: "主 Agent 终端", exact: true });
    await expect(pane).toContainText("支持恢复", { timeout: 60000 });
    await page.screenshot({
      path: info.outputPath("00-real-opencode-after-bind.png"),
    });
    await visibleSession(page, pane, info, "01-real-opencode-visible.png");
    const first = await snapshot(page);
    pids.add(first.terminal.pid);
    expect(first.runtime.nativeSessionId).toMatch(/^ses_/);
    if (process.env.AGENTFLOW_PROVIDER_INPUT_PROBE === "1") {
      const api = nativeAPI(first.terminal.pid, first.workspace.project);
      const messageSchema = z.array(z.object({info: z.object({id: z.string(), role: z.string()}), parts: z.array(z.object({type: z.string(), text: z.string().optional()}))}));
      const beforeInput = messageSchema.parse(await api(`/session/${first.runtime.nativeSessionId}/message`));
      const draft = `只读中文草稿，不提交任务。AF_INPUT_PROBE_${Date.now()}_DO_NOT_SUBMIT`;
      await typeNativeDraft(page, pane, draft);
      await page.screenshot({path: info.outputPath("04-native-composer-draft-no-enter.png")});
      const duringInput = messageSchema.parse(await api(`/session/${first.runtime.nativeSessionId}/message`));
      expect(duringInput).toEqual(beforeInput);
      await page.keyboard.press("Control+u");
      await expect.poll(async () => (await currentTerminalText(pane)).includes(draft), {timeout: 5000, message: "Cancel the visible draft without submitting it"}).toBe(false);
      const afterInput = messageSchema.parse(await api(`/session/${first.runtime.nativeSessionId}/message`));
      expect(afterInput).toEqual(beforeInput);
      await page.screenshot({path: info.outputPath("05-native-composer-draft-cancelled.png")});
      await writeFile(info.outputPath("input-probe.json"), JSON.stringify({draft, focusedTextarea: true, visibleBeforeEnter: true, enterSent: false, cancelledWith: "Control+u", nativeMessageIdsBefore: beforeInput.map(item => item.info.id), nativeMessageIdsAfter: afterInput.map(item => item.info.id), modelTasksSent: 0}, null, 2));
    }
    await page.screenshot({
      path: info.outputPath("01-real-opencode-visible.png"),
    });
    await pane
      .getByRole("button", { name: "停止 主 Agent", exact: true })
      .click();
    await expect.poll(() => alive(first.terminal.pid)).toBe(false);
    await pane
      .getByRole("button", { name: "编辑 主 Agent", exact: true })
      .click();
    const initialPrompt =
      "Coordinate this empty local workspace. This configuration check assigns no task.";
    const taskRules =
      "Before any future task, consult the requested skill. Do not run a task during verification.";
    await page
      .getByRole("dialog")
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill(initialPrompt);
    await page
      .getByRole("dialog")
      .getByRole("textbox", { name: "每次任务规则", exact: true })
      .fill(taskRules);
    await page.getByRole("button", { name: "保存角色", exact: true }).click();
    await pane
      .getByRole("button", { name: "启动 主 Agent", exact: true })
      .click();
    await expect(pane).toHaveAttribute("data-pid", /\d+/, { timeout: 60000 });
    const second = await snapshot(page);
    pids.add(second.terminal.pid);
    expect(second.runtime.nativeSessionId).toBe(first.runtime.nativeSessionId);
    expect(second.terminal.terminalId).not.toBe(first.terminal.terminalId);
    expect(second.terminal.pid).not.toBe(first.terminal.pid);
    await visibleSession(page, pane, info, "02-real-opencode-resumed.png");
    const command = execFileSync(
      "ps",
      ["eww", "-p", String(second.terminal.pid), "-o", "command="],
      { encoding: "utf8" },
    );
    const port = command.match(/--port\s+(\d+)/)?.[1];
    const password = command.match(/OPENCODE_SERVER_PASSWORD=([^\s]+)/)?.[1];
    if (!port || !password)
      throw new Error(
        "Cannot address the exact owned provider API for read-only config verification",
      );
    const response = await fetch(
      `http://127.0.0.1:${port}/agent?directory=${encodeURIComponent(second.workspace.project)}`,
      {
        headers: {
          Authorization: `Basic ${Buffer.from(`opencode:${password}`).toString("base64")}`,
        },
      },
    );
    expect(response.ok).toBe(true);
    const agents = z
      .array(
        z.object({
          name: z.string(),
          mode: z.string(),
          prompt: z.string().nullable().optional(),
        }),
      )
      .parse(await response.json());
    const configured = agents.find((agent) =>
      agent.name.startsWith("agentflow-"),
    );
    expect(configured?.mode).toBe("primary");
    expect(configured?.prompt).toContain(initialPrompt);
    expect(configured?.prompt).toContain(taskRules);
    const ownedAPI = nativeAPI(second.terminal.pid, second.workspace.project);
    const mcpStatuses = z
      .record(z.string(), z.object({ status: z.string() }))
      .parse(await ownedAPI("/mcp"));
    expect(mcpStatuses.agentflow?.status).toBe("connected");
    const mcp = await privateMCP(second.terminal.pid, second.workspace.project);
    const list = z
      .object({
        result: z.object({ tools: z.array(z.object({ name: z.string() })) }),
      })
      .parse(await mcp.rpc("tools/list"));
    const discoveredTools = list.result.tools.map((tool) => tool.name);
    expect(
      discoveredTools.some((tool) => tool.includes("agentflow_context")),
    ).toBe(true);
    expect(
      discoveredTools.some((tool) => tool.includes("agentflow_dispatch")),
    ).toBe(true);
    await expect(pane.locator(".terminal-content")).not.toContainText(
      "MCP Authentication Required",
    );
    const historyResponse = await fetch(
      `http://127.0.0.1:${port}/session/${encodeURIComponent(second.runtime.nativeSessionId)}/message?directory=${encodeURIComponent(second.workspace.project)}`,
      {
        headers: {
          Authorization: `Basic ${Buffer.from(`opencode:${password}`).toString("base64")}`,
        },
      },
    );
    expect(historyResponse.ok).toBe(true);
    const messages = z
      .array(
        z.object({
          info: z.object({ role: z.string() }),
          parts: z.array(
            z.object({ type: z.string(), text: z.string().optional() }),
          ),
        }),
      )
      .parse(await historyResponse.json());
    expect(messages.length).toBe(1);
    expect(messages.every((message) => message.info.role === "user")).toBe(
      true,
    );
    expect(
      messages[0]?.parts.some((part) =>
        part.text?.includes(
          "AgentFlow session marker only; no task is assigned.",
        ),
      ),
    ).toBe(true);
    await page.screenshot({
      path: info.outputPath("02-real-opencode-resumed.png"),
    });
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
    app = await _electron.launch({ args: [resolve(".")], env });
    page = await app.firstWindow();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    await page
      .getByRole("button", {
        name: "打开会话 真实 OpenCode 无模型验收",
        exact: true,
      })
      .click();
    pane = page.getByRole("region", { name: "主 Agent 终端", exact: true });
    await expect(pane).toContainText("支持恢复", { timeout: 60000 });
    const third = await snapshot(page);
    pids.add(third.terminal.pid);
    expect(third.runtime.nativeSessionId).toBe(first.runtime.nativeSessionId);
    expect(third.terminal.terminalId).not.toBe(second.terminal.terminalId);
    await visibleSession(page, pane, info, "03-real-opencode-app-restart.png");
    await page.screenshot({
      path: info.outputPath("03-real-opencode-app-restart.png"),
    });
    const evidence = {
      nativeSessionId: first.runtime.nativeSessionId,
      terminalIds: [first, second, third].map(
        (value) => value.terminal.terminalId,
      ),
      pids: [...pids],
      configuredAgent: configured,
      visibleTitle: "AgentFlow 主 Agent",
      nativeMessages: messages.map((message) => ({
        role: message.info.role,
        parts: message.parts,
      })),
      modelTasksSent: 0,
      mcpStatus: mcpStatuses.agentflow,
      discoveredAgentflowTools: discoveredTools.filter((tool) =>
        tool.includes("agentflow"),
      ),
    };
    await writeFile(
      info.outputPath("evidence.json"),
      JSON.stringify(evidence, null, 2),
    );
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
  } finally {
    await app?.close();
    await rm(root, { recursive: true, force: true });
  }
});
