import {
  test,
  expect,
  _electron,
  type Page,
  type Locator,
  type ElectronApplication,
} from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  chmod,
  mkdtemp,
  mkdir,
  readFile,
  rm,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { resolve, join } from "node:path";
import { z } from "zod";
import { privateMCP } from "./provider-api";
import { openSchema, type TerminalEvent, type Workflow } from "../src/protocol";

function alive(pid: number) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
function hostPID(parent: number) {
  const rows = execFileSync("ps", ["-axo", "pid=,ppid=,command="], {
    encoding: "utf8",
  }).split("\n");
  const row = rows.find((line) => {
    const match = line.trim().match(/^(\d+)\s+(\d+)\s+(.+)$/);
    return (
      match &&
      Number(match[2]) === parent &&
      match[3]?.includes("agentflow-desktop-host")
    );
  });
  const match = row?.trim().match(/^(\d+)/);
  if (!match?.[1]) throw new Error("real Go sidecar PID not found");
  return Number(match[1]);
}
async function fixture() {
  const root = await mkdtemp(join(tmpdir(), "agentflow-d2-"));
  const project = join(root, "项目 with spaces");
  const bin = join(root, "bin");
  await mkdir(project);
  await mkdir(bin);
  await writeFile(
    join(bin, "opencode"),
    `#!/bin/sh\nexec "${process.execPath}" "${resolve("tests/provider-stub.cjs")}" "$@"\n`,
    { mode: 0o755 },
  );
  await writeFile(
    join(bin, "codex"),
    "#!/bin/sh\nif [ -n \"$AF_STUB_LAUNCH_LOG\" ]; then printf 'codex\\n' >> \"$AF_STUB_LAUNCH_LOG\"; fi\nprintf 'AF_STUB_READY\\n'\nexec /bin/sh\n",
    { mode: 0o755 },
  );
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env))
    if (value !== undefined && key !== "ELECTRON_RUN_AS_NODE") env[key] = value;
  env.AGENTFLOW_DESKTOP_HOST =
    process.env.AGENTFLOW_DESKTOP_HOST ??
    resolve("../bin/agentflow-desktop-host");
  env.AGENTFLOW_DESKTOP_DATA_DIR = join(root, "state");
  env.PATH = `${bin}:/usr/bin:/bin`;
  env.SHELL = "/bin/sh";
  env.AF_STUB_STATE = join(root, "provider-sessions.json");
  env.AF_STUB_LAUNCH_LOG = join(root, "provider-launches.log");
  return { root, project, env };
}
async function launch(env: Record<string, string>) {
  const app = await _electron.launch({
    args: [resolve(".")],
    env,
    timeout: 30000,
  });
  const page = await app.firstWindow();
  await expect(page.getByText("本地服务已连接", { exact: true })).toBeVisible();
  return { app, page };
}
async function createWorkspace(
  page: Page,
  name: string,
  project: string,
  waitForBinding = true,
  mainTool: "codex" | "opencode" = "opencode",
) {
  await page.getByRole("button", { name: "新建会话", exact: true }).click();
  await page.getByRole("textbox", { name: "会话名称", exact: true }).fill(name);
  await page
    .getByRole("textbox", { name: "项目目录", exact: true })
    .fill(project);
  await page
    .getByRole("combobox", { name: "主 Agent 工具", exact: true })
    .selectOption(mainTool);
  await page.getByRole("button", { name: "创建工作会话", exact: true }).click();
  const workspace = page.getByRole("region", {
    name: `${name} 工作区`,
    exact: true,
  });
  await expect(workspace).toBeVisible();
  await expect(
    workspace.getByRole("region", { name: "主 Agent 终端", exact: true }),
  ).toContainText("AF_STUB_READY");
  if (waitForBinding)
    await expect(
      workspace.getByRole("region", { name: "主 Agent 终端", exact: true }),
    ).toContainText("支持恢复");
  return workspace;
}
async function typeCommand(page: Page, pane: Locator, command: string) {
  await pane.locator(".xterm-screen").click({ position: { x: 25, y: 20 } });
  await page.keyboard.type(command, { delay: 1 });
  await page.keyboard.press("Enter");
}
async function addShell(page: Page, name: string) {
  const editor = page.getByRole("dialog");
  await editor
    .getByRole("textbox", { name: "角色名称", exact: true })
    .fill(name);
  await editor
    .getByRole("combobox", { name: "终端工具", exact: true })
    .selectOption("shell");
  await expect(
    editor.getByRole("textbox", { name: "初始化提示词", exact: true }),
  ).toBeDisabled();
  await editor.getByRole("button", { name: "保存角色", exact: true }).click();
  await page.getByRole("tab", { name: "终端", exact: true }).click();
  const pane = page.getByRole("region", { name: `${name} 终端`, exact: true });
  await expect(pane).toBeVisible();
  await expect(pane).toHaveAttribute("data-pid", /\d+/);
  return pane;
}
async function collectPIDs(page: Page, pids: Set<number>) {
  for (const value of await page
    .getByTestId("terminal-pane")
    .evaluateAll((nodes) =>
      nodes
        .map((node) => Number(node.getAttribute("data-pid")))
        .filter(Boolean),
    ))
    pids.add(value);
}

test("D2 real Electron: isolated workspaces, main, prompts, splits, presets, restart and cleanup", async () => {
  test.setTimeout(180000);
  const f = await fixture();
  const pids = new Set<number>();
  let app: ElectronApplication | null = null;
  try {
    let session = await launch(f.env);
    app = session.app;
    let page = session.page;
    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    pids.add(hostPID(app.process().pid ?? 0));
    expect(await page.evaluate(() => typeof window.require)).toBe("undefined");
    const api = await page.evaluate(() => Object.keys(window.agentflow));
    expect(api).toContain("startRole");
    expect(api).toContain("saveWorkspace");
    expect(api).not.toContain("invoke");
    let workspaceA = await createWorkspace(page, "工作会话甲", f.project);
    const main = workspaceA.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    await expect(workspaceA.getByTestId("role-card")).toHaveCount(1);
    await expect(
      workspaceA.getByRole("button", { name: "删除 主 Agent", exact: true }),
    ).toHaveCount(0);
    await expect(main).toContainText("原生会话 ses_");
    const firstID = await main.getAttribute("data-terminal-id");
    const firstPID = Number(await main.getAttribute("data-pid"));
    pids.add(firstPID);
    await typeCommand(
      page,
      main,
      "export AF_SESSION=preserved; printf 'AF_ONE_\\347\\234\\237\\345\\256\\236\\350\\276\\223\\345\\207\\272\\n'",
    );
    await expect(main).toContainText("AF_ONE_真实输出");
    await main
      .getByRole("button", { name: "停止 主 Agent", exact: true })
      .click();
    await expect.poll(() => alive(firstPID)).toBe(false);
    await main
      .getByRole("button", { name: "编辑 主 Agent", exact: true })
      .click();
    const roleEditor = page.getByRole("dialog");
    await roleEditor
      .getByRole("textbox", { name: "模型", exact: true })
      .fill("stub/model");
    await roleEditor
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill("负责协调；保留中文与 $(literal) `data`");
    await roleEditor
      .getByRole("textbox", { name: "每次任务规则", exact: true })
      .fill("每任务使用指定 skill，再汇报证据");
    await roleEditor
      .getByRole("button", { name: "保存角色", exact: true })
      .click();
    await main
      .getByRole("button", { name: "启动 主 Agent", exact: true })
      .click();
    await expect(main).toContainText("AF_STUB_READY");
    await expect(main).not.toHaveAttribute("data-terminal-id", firstID ?? "");
    await workspaceA
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    const second = await addShell(page, "工作角色乙");
    const secondID = await second.getAttribute("data-terminal-id");
    const secondPID = Number(await second.getAttribute("data-pid"));
    pids.add(secondPID);
    await typeCommand(
      page,
      second,
      "export AF_SESSION=worker; printf 'AF_WORKER_READY\\n'",
    );
    await expect(second).toContainText("AF_WORKER_READY");
    await second
      .getByRole("button", { name: "工作角色乙 上下拆分", exact: true })
      .click();
    const third = await addShell(page, "工作角色丙");
    const thirdPID = Number(await third.getAttribute("data-pid"));
    pids.add(thirdPID);
    await expect(workspaceA.getByRole("separator")).toHaveCount(2);
    const divider = workspaceA.getByRole("separator", {
      name: "调整左右分屏比例",
      exact: true,
    });
    await divider.focus();
    await page.keyboard.press("ArrowRight");
    await expect(divider).toHaveAttribute("aria-valuenow", "55");
    const box = await divider.boundingBox();
    if (!box) throw new Error("divider missing");
    await page.mouse.move(box.x + box.width / 2, box.y + 20);
    await page.mouse.down();
    await page.mouse.move(box.x + 35, box.y + 20);
    await page.mouse.up();
    await second
      .getByRole("button", { name: "工作角色乙 隐藏", exact: true })
      .click();
    expect(alive(secondPID)).toBe(true);
    await workspaceA
      .getByRole("button", { name: "显示 工作角色乙", exact: true })
      .click();
    await expect(second).toBeVisible();
    await expect(second).toContainText("AF_WORKER_READY");
    await page.screenshot({ path: "test-results/d2-01-splits.png" });
    await collectPIDs(page, pids);
    const workspaceB = await createWorkspace(page, "工作会话丁", f.project);
    await expect(workspaceB.getByTestId("role-card")).toHaveCount(1);
    await expect(
      workspaceB.getByRole("region", { name: "工作角色乙 终端", exact: true }),
    ).toHaveCount(0);
    const mainB = workspaceB.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    await typeCommand(
      page,
      mainB,
      "printf 'AF%s:%s\\n' '_ISOLATED_' \"${AF_SESSION-unset}\"",
    );
    await expect(mainB).toContainText("AF_ISOLATED_:unset");
    await collectPIDs(page, pids);
    await page
      .getByRole("button", { name: "打开会话 工作会话甲", exact: true })
      .click();
    await expect(second).toHaveAttribute("data-terminal-id", secondID ?? "");
    await typeCommand(
      page,
      second,
      "printf 'AF%s:%s\\n' '_PRESERVED_' \"$AF_SESSION\"",
    );
    await expect(second).toContainText("AF_PRESERVED_:worker");
    await workspaceA
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await workspaceA
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspaceA.getByText("配置校验通过。协调能力以实际会话和任务状态为准。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspaceA.getByRole("button", { name: /^顺序流水线/ }).click();
    await workspaceA
      .getByRole("checkbox", { name: "工作角色乙", exact: true })
      .check();
    await workspaceA
      .getByRole("checkbox", { name: "工作角色丙", exact: true })
      .check();
    await workspaceA
      .getByRole("button", { name: "上移 工作角色丙", exact: true })
      .click();
    await page.evaluate(async () => {
      const workspace = (await window.agentflow.listWorkspaces()).find(
        (item) => item.name === "工作会话甲",
      );
      if (!workspace) throw new Error("workspace missing");
      const view = await window.agentflow.getWorkspace(workspace.id);
      const role = view.workspace.roles.find(
        (item) => item.name === "工作角色丙",
      );
      if (!role) throw new Error("role missing");
      await window.agentflow.stopRole({
        workspaceId: workspace.id,
        roleId: role.id,
      });
    });
    await expect(
      workspaceA
        .getByRole("list", { name: "流水线角色顺序" })
        .locator("li")
        .first(),
    ).toContainText("工作角色丙");
    await workspaceA.getByRole("tab", { name: "终端", exact: true }).click();
    await workspaceA
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await expect(
      workspaceA.getByRole("checkbox", { name: "工作角色丙", exact: true }),
    ).toBeChecked();
    await workspaceA
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspaceA.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await page.screenshot({ path: "test-results/d2-02-workflow.png" });
    const saved = await page.evaluate(async () => {
      const list = await window.agentflow.listWorkspaces();
      const summary = list.find((item) => item.name === "工作会话甲");
      if (!summary) throw new Error("workspace missing");
      return window.agentflow.getWorkspace(summary.id);
    });
    expect(saved.workspace.roles[0]?.initialPrompt).toContain("$(literal)");
    expect(saved.workspace.roles[0]?.taskRules).toContain("skill");
    expect(saved.workspace.workflow.edges).toHaveLength(0);
    expect(saved.workspace.workflow.nodes).toHaveLength(0);
    expect(saved.workspace.workflow.preset?.type).toBe("pipeline");
    expect(saved.workspace.workflow.preset?.workers).toEqual([
      saved.workspace.roles.find((role) => role.name === "工作角色丙")?.id,
      saved.workspace.roles.find((role) => role.name === "工作角色乙")?.id,
    ]);
    expect(saved.workspace.roles[0]?.tool).toBe("opencode");
    expect(
      saved.runtimes.find(
        (runtime) => runtime.roleId === saved.workspace.roles[0]?.id,
      )?.resumeSupported,
    ).toBe(true);
    const nativeID = saved.runtimes.find(
      (runtime) => runtime.roleId === saved.workspace.roles[0]?.id,
    )?.nativeSessionId;
    const providerHistory = await readFile(f.env.AF_STUB_STATE ?? "", "utf8");
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
    session = await launch(f.env);
    app = session.app;
    page = session.page;
    pids.add(hostPID(app.process().pid ?? 0));
    await expect(page.getByTestId("terminal-pane")).toHaveCount(0);
    await page
      .getByRole("button", { name: "打开会话 工作会话甲", exact: true })
      .click();
    workspaceA = page.getByRole("region", {
      name: "工作会话甲 工作区",
      exact: true,
    });
    await expect(workspaceA.getByTestId("role-card")).toHaveCount(3);
    await expect(workspaceA.getByRole("separator")).toHaveCount(2);
    const restored = await page.evaluate(
      async (workspaceId) => window.agentflow.getWorkspace(workspaceId),
      saved.workspace.id,
    );
    expect(restored.workspace.layout).toEqual(saved.workspace.layout);
    expect(restored.workspace.workflow).toEqual(saved.workspace.workflow);
    expect(restored.workspace.roles).toEqual(saved.workspace.roles);
    expect(
      restored.runtimes.find(
        (runtime) => runtime.roleId === saved.workspace.roles[0]?.id,
      )?.nativeSessionId,
    ).toBe(nativeID);
    expect(await readFile(f.env.AF_STUB_STATE ?? "", "utf8")).toBe(
      providerHistory,
    );
    await workspaceA
      .getByRole("region", { name: "主 Agent 终端", exact: true })
      .getByRole("button", { name: "编辑 主 Agent", exact: true })
      .click();
    await expect(
      page
        .getByRole("dialog")
        .getByRole("textbox", { name: "初始化提示词", exact: true }),
    ).toHaveValue("负责协调；保留中文与 $(literal) `data`");
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "取消", exact: true })
      .click();
    await workspaceA
      .getByRole("region", { name: "工作角色乙 终端", exact: true })
      .getByRole("button", { name: "启动 工作角色乙", exact: true })
      .click();
    await collectPIDs(page, pids);
    await page
      .getByRole("button", { name: "重命名会话 工作会话甲", exact: true })
      .click();
    await page
      .getByRole("textbox", { name: "会话新名称", exact: true })
      .fill("会话已改名");
    await page.getByRole("button", { name: "保存名称", exact: true }).click();
    await expect(
      page.getByRole("heading", { name: "会话已改名", exact: true }),
    ).toBeVisible();
    await page
      .getByRole("button", { name: "删除会话 会话已改名", exact: true })
      .click();
    await page
      .getByRole("button", { name: "停止全部并删除会话", exact: true })
      .click();
    await expect(
      page.getByRole("button", { name: "打开会话 会话已改名", exact: true }),
    ).toHaveCount(0);
    await expect(
      page.getByRole("button", { name: "打开会话 工作会话丁", exact: true }),
    ).toBeVisible();
    expect(errors).toEqual([]);
    await app.close();
    app = null;
    for (const pid of pids) await expect.poll(() => alive(pid)).toBe(false);
  } finally {
    await app?.close();
    await rm(f.root, { recursive: true, force: true });
  }
});

test("five built-in workflows bind existing roles, protect legacy config, preview and persist", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    let workspace = await createWorkspace(page, "内置工作流", f.project);
    await workspace
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await expect(
      workspace
        .getByRole("group", { name: "内置工作流类型" })
        .getByRole("button"),
    ).toHaveCount(5);
    await expect(
      workspace.getByText("当前没有工作角色。", { exact: false }),
    ).toBeVisible();
    await expect(
      workspace.getByRole("spinbutton", { name: "最多尝试次数" }),
    ).toHaveCount(0);
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置需要补充", { exact: true }),
    ).toBeVisible();
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    await addShell(page, "实现者");
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    await addShell(page, "验证者");
    const view = await page.evaluate(async () => {
      const item = (await window.agentflow.listWorkspaces())[0];
      if (!item) throw new Error("workspace missing");
      return window.agentflow.getWorkspace(item.id);
    });
    const mainId = view.workspace.roles.find(
      (role) => role.kind === "main",
    )?.id;
    const buildId = view.workspace.roles.find(
      (role) => role.name === "实现者",
    )?.id;
    const reviewId = view.workspace.roles.find(
      (role) => role.name === "验证者",
    )?.id;
    if (!mainId || !buildId || !reviewId) throw new Error("roles missing");
    const legacy: Workflow = {
      nodes: [
        {
          roleId: mainId,
          x: 20,
          y: 30,
          outcomes: ["完成"],
          instruction: "历史配置",
        },
      ],
      edges: [
        { id: "legacy-end", source: mainId, outcome: "完成", target: "$end" },
      ],
      maxDispatches: 17,
    };
    await page.evaluate(
      async ({ id, workflow }) => {
        const latest = await window.agentflow.getWorkspace(id);
        await window.agentflow.saveWorkspace({ ...latest.workspace, workflow });
      },
      { id: view.workspace.id, workflow: legacy },
    );
    await page.reload();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    await page
      .getByRole("button", { name: "打开会话 内置工作流", exact: true })
      .click();
    workspace = page.getByRole("region", {
      name: "内置工作流 工作区",
      exact: true,
    });
    await workspace
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await expect(
      workspace.getByText("旧版自定义配置，选择模板后替换", { exact: true }),
    ).toBeVisible();
    await workspace.getByRole("button", { name: /^顺序流水线/ }).click();
    await workspace
      .getByRole("checkbox", { name: "实现者", exact: true })
      .check();
    await workspace
      .getByRole("checkbox", { name: "验证者", exact: true })
      .check();
    await workspace
      .getByRole("button", { name: "上移 验证者", exact: true })
      .click();
    await workspace
      .getByRole("button", { name: "应用并保存工作流", exact: true })
      .click();
    await page.getByRole("button", { name: "保留旧配置", exact: true }).click();
    const unchanged = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    expect(unchanged.workspace.workflow).toEqual(legacy);
    await expect(
      workspace.getByRole("checkbox", { name: "实现者", exact: true }),
    ).toBeChecked();
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await page
      .getByRole("button", { name: "确认替换并保存", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      workspace
        .getByRole("region", { name: "只读工作流预览" })
        .locator(".preview-steps li")
        .nth(1),
    ).toContainText("验证者");
    await workspace.getByRole("button", { name: /^主 Agent 协调/ }).click();
    await expect(workspace.getByRole("checkbox")).toHaveCount(0);
    await expect(
      workspace.getByRole("list", { name: "自动候选工作角色" }),
    ).toContainText("实现者");
    await expect(
      workspace.getByRole("list", { name: "自动候选工作角色" }),
    ).toContainText("验证者");
    await expect(
      workspace.getByRole("region", { name: "只读工作流预览" }),
    ).toContainText("每次派发一个角色");
    await expect(
      workspace.getByRole("spinbutton", { name: "最多尝试次数" }),
    ).toHaveCount(0);
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。协调能力以实际会话和任务状态为准。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspace.getByRole("button", { name: /^实现与独立审查/ }).click();
    await workspace
      .getByRole("combobox", { name: "实现角色", exact: true })
      .selectOption(buildId);
    await workspace
      .getByRole("combobox", { name: "独立审查角色", exact: true })
      .selectOption(buildId);
    await expect(workspace.getByText(/不能自审/)).toBeVisible();
    await workspace
      .getByRole("combobox", { name: "独立审查角色", exact: true })
      .selectOption(reviewId);
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspace.getByRole("button", { name: /^执行与审批/ }).click();
    await workspace
      .getByRole("combobox", { name: "执行角色", exact: true })
      .selectOption(buildId);
    await workspace
      .getByRole("combobox", { name: "审批角色", exact: true })
      .selectOption(mainId);
    await expect(
      workspace.getByText("仅配置一个执行与审批步骤，不是多步骤审批编辑器。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspace
      .getByRole("button", { name: /^任务说明、实现与验证/ })
      .click();
    await workspace
      .getByRole("combobox", { name: "实现角色", exact: true })
      .selectOption(buildId);
    await workspace
      .getByRole("combobox", { name: "验证角色", exact: true })
      .selectOption(reviewId);
    await workspace
      .getByRole("spinbutton", { name: "最多尝试次数", exact: true })
      .fill("4");
    await expect(
      workspace.getByRole("region", { name: "只读工作流预览" }),
    ).toContainText("task · 实现者");
    await expect(
      workspace.getByRole("region", { name: "只读工作流预览" }),
    ).toContainText("主 Agent 澄清目标，由实现角色产出 task.md 任务说明");
    await expect(
      workspace.getByRole("region", { name: "只读工作流预览" }),
    ).toContainText("verify · 验证者");
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await workspace.locator(".preset-scroll").evaluate((element) => {
      element.scrollTop = 0;
    });
    await page.screenshot({ path: "test-results/d2-04-openspec-preset.png" });
    await workspace
      .getByRole("button", { name: "删除 验证者", exact: true })
      .click();
    await page.getByRole("button", { name: "停止并删除", exact: true }).click();
    await expect(
      workspace.getByRole("combobox", { name: "验证角色", exact: true }),
    ).toHaveValue("");
    const removed = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    expect(removed.workspace.workflow.preset?.type).toBe("openspec");
    expect(removed.workspace.workflow.preset?.reviewer).toBe("");
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置需要补充", { exact: true }),
    ).toBeVisible();
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    await addShell(page, "新验证者");
    const last = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    const lastId = last.workspace.roles.find(
      (role) => role.name === "新验证者",
    )?.id;
    if (!lastId) throw new Error("worker missing");
    await workspace
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await workspace
      .getByRole("combobox", { name: "验证角色", exact: true })
      .selectOption(lastId);
    await workspace
      .getByRole("button", { name: "应用并校验", exact: true })
      .click();
    await expect(
      workspace.getByText("配置校验通过。此模板尚不支持自动执行。", {
        exact: true,
      }),
    ).toBeVisible();
    await app.close();
    app = null;
  } finally {
    if (app) {
      await app
        .evaluate(({ dialog }) => {
          dialog.showMessageBoxSync = () => 1;
        })
        .catch(() => undefined);
      await app.close();
    }
    await rm(f.root, { recursive: true, force: true });
  }
});

test("Codex main tool is saved before the first launch without starting OpenCode", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  await chmod(join(f.root, "bin", "opencode"), 0o644);
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    const workspace = await createWorkspace(
      page,
      "首次选择Codex",
      f.project,
      false,
      "codex",
    );
    const view = await page.evaluate(async () => {
      const item = (await window.agentflow.listWorkspaces())[0];
      if (!item) throw new Error("missing workspace");
      return window.agentflow.getWorkspace(item.id);
    });
    expect(view.workspace.roles[0]?.tool).toBe("codex");
    expect(view.runtimes[0]?.terminal?.tool).toBe("codex");
    expect(view.workspace.roles[0]?.initialPrompt).not.toBe("");
    expect(view.workspace.roles[0]?.taskRules).not.toBe("");
    expect(view.workspace.workflow.preset?.type).toBe("lead_routed");
    expect(await readFile(f.env.AF_STUB_LAUNCH_LOG ?? "", "utf8")).toBe(
      "codex\n",
    );
    await workspace
      .getByRole("button", { name: "设置 主 Agent", exact: true })
      .click();
    await expect(
      page.getByRole("dialog").getByText("协调职责", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("dialog", { name: "主 Agent 设置" }),
    ).toContainText("其他模板仅预览");
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "取消", exact: true })
      .click();
    await app.close();
    app = null;
  } finally {
    await app?.close();
    await rm(f.root, { recursive: true, force: true });
  }
});

test("offline coordination uses private MCP and exact native sessions with idempotent reports and input guards", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  const contextSchema = z.object({
    roles: z.array(
      z.object({
        roleId: z.string(),
        name: z.string(),
        initialPrompt: z.string(),
      }),
    ),
  });
  function toolValue(value: unknown): unknown {
    const result = z
      .object({
        result: z
          .object({
            content: z.array(
              z.object({ type: z.string(), text: z.string().optional() }),
            ),
            isError: z.boolean().optional(),
          })
          .optional(),
        error: z.unknown().optional(),
      })
      .parse(value);
    if (!result.result || result.result.isError)
      throw new Error(JSON.stringify(value));
    const text = result.result.content
      .filter((item) => item.type === "text")
      .map((item) => item.text ?? "")
      .join("\n");
    return JSON.parse(text);
  }
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    pids.add(hostPID(app.process().pid ?? 0));
    const workspace = await createWorkspace(page, "离线原生派发", f.project);
    const mainPane = workspace.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    let view = await page.evaluate(async () => {
      const item = (await window.agentflow.listWorkspaces())[0];
      if (!item) throw new Error("workspace missing");
      return window.agentflow.getWorkspace(item.id);
    });
    const mainRuntime = view.runtimes.find(
      (item) =>
        item.roleId ===
        view.workspace.roles.find((role) => role.kind === "main")?.id,
    );
    if (!mainRuntime?.terminal) throw new Error("main missing");
    const mainMCP = await privateMCP(
      mainRuntime.terminal.pid,
      view.workspace.project,
    );
    const firstContext = contextSchema.parse(
      toolValue(
        await mainMCP.rpc("tools/call", {
          name: "agentflow_context",
          arguments: {},
        }),
      ),
    );
    expect(
      firstContext.roles.filter((role) => role.roleId !== mainRuntime.roleId),
    ).toHaveLength(0);
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    const editor = page.getByRole("dialog", { name: "工作角色设置" });
    await editor
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("新建只读核验员");
    await editor
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill("仅只读检查目录并报告");
    await editor
      .getByRole("textbox", { name: "每次任务规则", exact: true })
      .fill("不要修改任何文件");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    const workerPane = workspace.getByRole("region", {
      name: "新建只读核验员 终端",
      exact: true,
    });
    await expect(workerPane).toContainText("支持恢复");
    view = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    const worker = view.workspace.roles.find(
        (role) => role.name === "新建只读核验员",
      ),
      workerRuntime = view.runtimes.find(
        (item) =>
          item.roleId ===
          view.workspace.roles.find((role) => role.name === "新建只读核验员")
            ?.id,
      );
    if (!worker || !workerRuntime?.terminal) throw new Error("worker missing");
    await collectPIDs(page, pids);
    const workerMCP = await privateMCP(
      workerRuntime.terminal.pid,
      view.workspace.project,
    );
    const unsolicitedResponseRejected = await page.evaluate(
      async (terminalId) => {
        try {
          await window.agentflow.respondTerminal({
            terminalId,
            data: "\u001b[1;1R",
          });
          return false;
        } catch {
          return true;
        }
      },
      workerRuntime.terminal.terminalId,
    );
    expect(unsolicitedResponseRejected).toBe(true);
    const context = contextSchema.parse(
      toolValue(
        await mainMCP.rpc("tools/call", {
          name: "agentflow_context",
          arguments: {},
        }),
      ),
    );
    expect(
      context.roles.find((item) => item.roleId === worker.id)?.initialPrompt,
    ).toContain("只读");
    await workspace
      .getByRole("tab", { name: "工作流配置", exact: true })
      .click();
    await expect(workspace.getByRole("checkbox")).toHaveCount(0);
    await expect(
      workspace.getByRole("list", { name: "自动候选工作角色" }),
    ).toContainText("新建只读核验员");
    const args = {
      requestId: "offline-request-once",
      roleId: worker.id,
      task: "AF_OFFLINE_READ_ONLY 检查目录",
      acceptance: ["只读检查一次", "提交证据"],
    };
    toolValue(
      await mainMCP.rpc("tools/call", {
        name: "agentflow_dispatch",
        arguments: args,
      }),
    );
    await expect
      .poll(
        async () =>
          (
            await page.evaluate(
              async (id) => window.agentflow.coordinationStatus(id),
              view.workspace.id,
            )
          ).tasks[0]?.state,
      )
      .toBe("submitted");
    const firstStatus = await page.evaluate(
      async (id) => window.agentflow.coordinationStatus(id),
      view.workspace.id,
    );
    const task = firstStatus.tasks[0];
    if (!task) throw new Error("task missing");
    await mainMCP.rpc("tools/call", {
      name: "agentflow_dispatch",
      arguments: args,
    });
    const conflict = await mainMCP.rpc("tools/call", {
      name: "agentflow_dispatch",
      arguments: { ...args, task: "different task" },
    });
    expect(JSON.stringify(conflict)).toMatch(
      /conflict|CONFLICT|isError.*true/i,
    );
    const providerState = z
      .record(
        z.string(),
        z.object({
          prompts: z
            .array(
              z.object({
                messageID: z.string(),
                parts: z.array(z.object({ text: z.string() })),
              }),
            )
            .optional(),
        }),
      )
      .parse(JSON.parse(await readFile(f.env.AF_STUB_STATE ?? "", "utf8")));
    expect(providerState[workerRuntime.nativeSessionId]?.prompts).toHaveLength(
      1,
    );
    expect(
      providerState[workerRuntime.nativeSessionId]?.prompts?.[0]?.parts[0]
        ?.text,
    ).toContain(task.dispatchId);
    expect(
      providerState[workerRuntime.nativeSessionId]?.prompts?.[0]?.parts[0]
        ?.text,
    ).toContain(worker.taskRules);
    await workspace.getByRole("tab", { name: "终端", exact: true }).click();
    await expect(workerPane).toContainText("普通键入与粘贴已禁用");
    const rejected = await page.evaluate(async (terminalId) => {
      try {
        await window.agentflow.writeTerminal({
          terminalId,
          data: "should-not-enter-worker",
        });
        return false;
      } catch {
        return true;
      }
    }, workerRuntime.terminal.terminalId);
    expect(rejected).toBe(true);
    const report = {
      dispatchId: task.dispatchId,
      outcome: "succeeded",
      summary: "AF_OFFLINE_REPORTED 条目数为0",
      evidence: ["只读目录查询：0 entries"],
    };
    const forbiddenReport = await mainMCP.rpc("tools/call", {
      name: "agentflow_report",
      arguments: report,
    });
    expect(JSON.stringify(forbiddenReport)).toMatch(
      /forbidden|worker|denied|isError.*true/i,
    );
    await workerMCP.rpc("tools/call", {
      name: "agentflow_report",
      arguments: report,
    });
    await workerMCP.rpc("tools/call", {
      name: "agentflow_report",
      arguments: report,
    });
    await expect
      .poll(
        async () =>
          (
            await page.evaluate(
              async (id) => window.agentflow.coordinationStatus(id),
              view.workspace.id,
            )
          ).tasks[0]?.notificationState,
      )
      .toBe("sent");
    const finalStatus = await page.evaluate(
      async (id) => window.agentflow.coordinationStatus(id),
      view.workspace.id,
    );
    expect(finalStatus.tasks).toHaveLength(1);
    expect(finalStatus.tasks[0]?.state).toBe("completed");
    await workspace.getByRole("tab", { name: "任务状态", exact: true }).click();
    await expect(workspace.getByTestId("coordination-task")).toContainText(
      report.summary,
    );
    await expect(workspace.getByTestId("coordination-task")).toContainText(
      "已通知主 Agent",
    );
    await page.screenshot({
      path: "test-results/d2-05-offline-coordination.png",
    });
    const after = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    expect(
      after.runtimes.find((item) => item.roleId === worker.id)?.nativeSessionId,
    ).toBe(workerRuntime.nativeSessionId);
    const finalProvider = z
      .record(
        z.string(),
        z.object({ prompts: z.array(z.unknown()).optional() }),
      )
      .parse(JSON.parse(await readFile(f.env.AF_STUB_STATE ?? "", "utf8")));
    expect(finalProvider[workerRuntime.nativeSessionId]?.prompts).toHaveLength(
      1,
    );
    expect(finalProvider[mainRuntime.nativeSessionId]?.prompts).toHaveLength(1);
    await workspace.getByRole("tab", { name: "终端", exact: true }).click();
    await page.evaluate(
      async (terminalId) =>
        window.agentflow.writeTerminal({
          terminalId,
          data: "AF_MANUAL_DRAFT_RETAIN",
        }),
      workerRuntime.terminal.terminalId,
    );
    const draftRejected = await mainMCP.rpc("tools/call", {
      name: "agentflow_dispatch",
      arguments: { ...args, requestId: "draft-must-not-dispatch" },
    });
    expect(JSON.stringify(draftRejected)).toMatch(
      /draft|manual|input|isError.*true/i,
    );
    await expect(workerPane).toContainText("AF_MANUAL_DRAFT_RETAIN");
    expect(
      (
        await page.evaluate(
          async (id) => window.agentflow.coordinationStatus(id),
          view.workspace.id,
        )
      ).tasks,
    ).toHaveLength(1);
    await workerPane
      .getByRole("button", { name: "编辑 新建只读核验员", exact: true })
      .click();
    await page
      .getByRole("dialog")
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("改名后的只读核验员");
    await page.getByRole("button", { name: "保存角色", exact: true }).click();
    const renamedContext = contextSchema.parse(
      toolValue(
        await mainMCP.rpc("tools/call", {
          name: "agentflow_context",
          arguments: {},
        }),
      ),
    );
    expect(
      renamedContext.roles.find((item) => item.roleId === worker.id)?.name,
    ).toBe("改名后的只读核验员");
    await workspace.getByRole("tab", { name: "任务状态", exact: true }).click();
    await workspace
      .getByText("输入草稿未确认，无法派发？", { exact: true })
      .click();
    await workspace
      .getByRole("button", {
        name: "为 改名后的只读核验员 确认另开对话",
        exact: true,
      })
      .click();
    await expect(page.getByRole("alertdialog")).toContainText(
      "原生历史不会删除",
    );
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: "取消", exact: true })
      .click();
    const cancelled = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    expect(
      cancelled.runtimes.find((item) => item.roleId === worker.id)
        ?.nativeSessionId,
    ).toBe(workerRuntime.nativeSessionId);
    await workspace
      .getByRole("button", {
        name: "为 改名后的只读核验员 确认另开对话",
        exact: true,
      })
      .click();
    await page.getByRole("button", { name: "确认新对话", exact: true }).click();
    await expect
      .poll(
        async () =>
          (
            await page.evaluate(
              async (id) => window.agentflow.getWorkspace(id),
              view.workspace.id,
            )
          ).runtimes.find((item) => item.roleId === worker.id)?.resumeSupported,
      )
      .toBe(true);
    const recovered = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      view.workspace.id,
    );
    expect(
      recovered.runtimes.find((item) => item.roleId === worker.id)
        ?.nativeSessionId,
    ).not.toBe(workerRuntime.nativeSessionId);
    expect(
      (
        await page.evaluate(
          async (id) => window.agentflow.coordinationStatus(id),
          view.workspace.id,
        )
      ).tasks,
    ).toHaveLength(1);
    await collectPIDs(page, pids);
    await workspace.getByRole("tab", { name: "终端", exact: true }).click();
    await mainPane
      .getByRole("button", { name: "停止 主 Agent", exact: true })
      .click();
    await expect(
      mainPane.getByRole("button", { name: "启动 主 Agent", exact: true }),
    ).toBeVisible();
    const revoked = await mainMCP
      .rpc("tools/call", { name: "agentflow_context", arguments: {} })
      .then(
        (value) => JSON.stringify(value),
        (error) => String(error),
      );
    expect(revoked).toMatch(
      /401|403|revok|unauthor|invalid|expired|denied|not found|isError.*true/i,
    );
    await app.close();
    app = null;
    for (const pid of pids) await expect.poll(() => alive(pid)).toBe(false);
  } finally {
    if (app) {
      await app
        .evaluate(({ dialog }) => {
          dialog.showMessageBoxSync = () => 1;
        })
        .catch(() => undefined);
      await app.close();
    }
    await rm(f.root, { recursive: true, force: true });
  }
});

test("D1 lifecycle retained: startup tail, fast exit, reload invalidates old IDs and reaps PTYs", async ({}, info) => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  let phase = "launch";
  let diagnostics = "";
  const checkpoint = async (value: string) => {
    phase = value;
    await writeFile(
      info.outputPath("lifecycle-progress.json"),
      JSON.stringify({ phase, pids: [...pids], diagnostics }, null, 2),
    );
  };
  try {
    const session = await launch(f.env);
    app = session.app;
    app.process().stderr?.on("data", (chunk) => {
      diagnostics = (diagnostics + String(chunk)).slice(-16000);
    });
    const page = session.page;
    const firstHost = hostPID(app.process().pid ?? 0);
    pids.add(firstHost);
    await checkpoint("create-workspace");
    const workspace = await createWorkspace(page, "重载回归", f.project);
    await collectPIDs(page, pids);
    await checkpoint("fast-terminal-open-write");
    const fast = await page.evaluate(
      async (params) => {
        const terminal = await window.agentflow.openTerminal(params);
        await window.agentflow.writeTerminal({
          terminalId: terminal.terminalId,
          data: "printf 'AF_FAST_EXIT\\n'; exit 7\r",
        });
        return terminal;
      },
      openSchema.parse({
        roleId: "fast-exit-role",
        cwd: f.project,
        tool: "shell",
        cols: 80,
        rows: 24,
      }),
    );
    pids.add(fast.pid);
    await checkpoint("fast-terminal-await-exit");
    await expect.poll(() => alive(fast.pid)).toBe(false);
    await checkpoint("late-subscription");
    const buffered = await page.evaluate(
      (terminal) =>
        new Promise<TerminalEvent[]>((resolve, reject) => {
          const events: TerminalEvent[] = [];
          const timer = setTimeout(() => {
            off();
            reject(
              new Error(
                `terminal exit subscription timed out: ${JSON.stringify(events)}`,
              ),
            );
          }, 5000);
          const off = window.agentflow.onTerminalEvent(
            terminal.terminalId,
            (event) => {
              events.push(event);
              if (event.event === "terminal.exit") {
                off();
                clearTimeout(timer);
                resolve(events);
              }
            },
          );
        }),
      fast,
    );
    expect(JSON.stringify(buffered)).toContain("AF_FAST_EXIT");
    expect(buffered.at(-1)).toEqual({
      event: "terminal.exit",
      params: { terminalId: fast.terminalId, exitCode: 7 },
    });
    await expect(workspace).toBeVisible();
    await checkpoint("renderer-reload");
    await page.reload();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("terminal-pane")).toHaveCount(0);
    await expect.poll(() => alive(firstHost)).toBe(false);
    for (const pid of pids) await expect.poll(() => alive(pid)).toBe(false);
    pids.add(hostPID(app.process().pid ?? 0));
    expect(
      await page.evaluate(async (terminal) => {
        try {
          await window.agentflow.writeTerminal({
            terminalId: terminal.terminalId,
            data: "echo old\r",
          });
          return false;
        } catch {
          return true;
        }
      }, fast),
    ).toBe(true);
    await checkpoint("reopen-workspace");
    await page
      .getByRole("button", { name: "打开会话 重载回归", exact: true })
      .click();
    await expect(
      page.getByRole("region", { name: "主 Agent 终端", exact: true }),
    ).toContainText("AF_STUB_READY");
    await collectPIDs(page, pids);
    await checkpoint("app-close");
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
  } finally {
    await checkpoint(`cleanup-after-${phase}`);
    if (app) {
      const running = app;
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        await Promise.race([
          running.close(),
          new Promise<never>((_resolve, reject) => {
            timer = setTimeout(
              () =>
                reject(
                  new Error(
                    `Electron cleanup timed out after phase ${phase}; pid=${running.process().pid}; ${diagnostics}`,
                  ),
                ),
              10000,
            );
          }),
        ]);
      } catch (error) {
        const pid = running.process().pid;
        if (pid && alive(pid)) process.kill(pid, "SIGTERM");
        throw error;
      } finally {
        if (timer) clearTimeout(timer);
      }
    }
    await rm(f.root, { recursive: true, force: true });
  }
});

test("missing tool keeps main editable; explicit fresh and worker prompts/delete use role RPC", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  await chmod(join(f.root, "bin", "opencode"), 0o644);
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    pids.add(hostPID(app.process().pid ?? 0));
    await page.getByRole("button", { name: "新建会话", exact: true }).click();
    await page
      .getByRole("textbox", { name: "会话名称", exact: true })
      .fill("修复入口");
    await page
      .getByRole("textbox", { name: "项目目录", exact: true })
      .fill(f.project);
    await page
      .getByRole("button", { name: "创建工作会话", exact: true })
      .click();
    const workspace = page.getByRole("region", {
      name: "修复入口 工作区",
      exact: true,
    });
    await expect(workspace).toBeVisible();
    await expect(page.getByRole("alert")).toContainText("TOOL_NOT_FOUND");
    await expect(workspace.getByTestId("role-card")).toHaveCount(1);
    const main = workspace.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    await main
      .getByRole("button", { name: "编辑 主 Agent", exact: true })
      .click();
    await page
      .getByRole("dialog")
      .getByRole("combobox", { name: "终端工具", exact: true })
      .selectOption("codex");
    await page
      .getByRole("dialog")
      .getByRole("button", { name: "保存角色", exact: true })
      .click();
    await main
      .getByRole("button", { name: "启动 主 Agent", exact: true })
      .click();
    await expect(workspace.getByRole("alert")).toContainText("RESUME_FAILED");
    await expect(main).toHaveAttribute("data-terminal-id", "");
    await main
      .getByRole("button", { name: "新对话 主 Agent", exact: true })
      .click();
    await page.getByRole("button", { name: "确认新对话", exact: true }).click();
    await expect(main).toContainText("AF_STUB_READY");
    const oldID = await main.getAttribute("data-terminal-id"),
      oldPID = Number(await main.getAttribute("data-pid"));
    pids.add(oldPID);
    await main
      .getByRole("button", { name: "新对话 主 Agent", exact: true })
      .click();
    await page.getByRole("button", { name: "确认新对话", exact: true }).click();
    await expect(main).not.toHaveAttribute("data-terminal-id", oldID ?? "");
    await expect(main).toContainText("AF_STUB_READY");
    await expect.poll(() => alive(oldPID)).toBe(false);
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    let editor = page.getByRole("dialog");
    await editor
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("审查角色");
    await editor
      .getByRole("combobox", { name: "终端工具", exact: true })
      .selectOption("codex");
    await editor
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill("检查变更");
    await editor
      .getByRole("textbox", { name: "每次任务规则", exact: true })
      .fill("使用 review skill");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    const worker = workspace.getByRole("region", {
      name: "审查角色 终端",
      exact: true,
    });
    await expect(worker).toContainText("AF_STUB_READY");
    const workerPID = Number(await worker.getAttribute("data-pid"));
    pids.add(workerPID);
    await worker
      .getByRole("button", { name: "编辑 审查角色", exact: true })
      .click();
    editor = page.getByRole("dialog");
    await expect(
      editor.getByRole("textbox", { name: "初始化提示词", exact: true }),
    ).toHaveValue("检查变更");
    await expect(
      editor.getByRole("textbox", { name: "初始化提示词", exact: true }),
    ).toBeDisabled();
    await editor
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("改名审查");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    await expect(
      workspace.getByRole("region", { name: "改名审查 终端", exact: true }),
    ).toHaveAttribute("data-pid", String(workerPID));
    await collectPIDs(page, pids);
    await workspace
      .getByRole("button", { name: "删除 改名审查", exact: true })
      .click();
    await page.getByRole("button", { name: "停止并删除", exact: true }).click();
    await expect(workspace.getByTestId("role-card")).toHaveCount(1);
    await expect.poll(() => alive(workerPID)).toBe(false);
    await expect.poll(() => alive(-workerPID)).toBe(false);
    await app.close();
    app = null;
    for (const pid of pids) await expect.poll(() => alive(pid)).toBe(false);
  } finally {
    await app?.close();
    await rm(f.root, { recursive: true, force: true });
  }
});

test("changing provider requires explicit native unbind and Shell has an explicit fresh start", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    pids.add(hostPID(app.process().pid ?? 0));
    const workspace = await createWorkspace(page, "切换工具", f.project);
    const main = workspace.getByRole("region", {
      name: "主 Agent 终端",
      exact: true,
    });
    await collectPIDs(page, pids);
    const before = await page.evaluate(async () => {
      const workspace = (await window.agentflow.listWorkspaces())[0];
      if (!workspace) throw new Error("workspace missing");
      return window.agentflow.getWorkspace(workspace.id);
    });
    const oldNativeID = before.runtimes[0]?.nativeSessionId;
    expect(oldNativeID).toMatch(/^ses_/);
    await main
      .getByRole("button", { name: "停止 主 Agent", exact: true })
      .click();
    await main
      .getByRole("button", { name: "编辑 主 Agent", exact: true })
      .click();
    const editor = page.getByRole("dialog");
    await editor
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("Shell主角色");
    await editor
      .getByRole("combobox", { name: "终端工具", exact: true })
      .selectOption("shell");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    await expect(editor.getByRole("alertdialog")).toContainText(
      oldNativeID ?? "",
    );
    let saved = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      before.workspace.id,
    );
    expect(saved.workspace.roles[0]?.tool).toBe("opencode");
    expect(saved.runtimes[0]?.nativeSessionId).toBe(oldNativeID);
    await editor.getByRole("button", { name: "返回设置", exact: true }).click();
    await expect(
      editor.getByRole("textbox", { name: "角色名称", exact: true }),
    ).toHaveValue("Shell主角色");
    await editor.getByRole("button", { name: "保存角色", exact: true }).click();
    await editor
      .getByRole("button", { name: "确认解绑并保存", exact: true })
      .click();
    const shell = workspace.getByRole("region", {
      name: "Shell主角色 终端",
      exact: true,
    });
    saved = await page.evaluate(
      async (id) => window.agentflow.getWorkspace(id),
      before.workspace.id,
    );
    expect(saved.workspace.roles[0]?.tool).toBe("shell");
    expect(saved.runtimes[0]?.nativeSessionId).toBe("");
    await shell
      .getByRole("button", { name: "启动 Shell主角色", exact: true })
      .click();
    await expect(workspace.getByRole("alert")).toContainText("RESUME_FAILED");
    await shell
      .getByRole("button", { name: "新终端 Shell主角色", exact: true })
      .click();
    await page
      .getByRole("button", { name: "确认启动新终端", exact: true })
      .click();
    await expect(shell).toHaveAttribute("data-pid", /\d+/);
    await typeCommand(page, shell, "printf 'AF_SHELL_FRESH_READY\\n'");
    await expect(shell).toContainText("AF_SHELL_FRESH_READY");
    await collectPIDs(page, pids);
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
  } finally {
    await app?.close();
    await rm(f.root, { recursive: true, force: true });
  }
});

test("unsaved role prompts require explicit discard before quit or reload", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  let pid = 0;
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    const workspace = await createWorkspace(page, "草稿保护", f.project);
    pid = Number(
      await workspace.getByTestId("terminal-pane").getAttribute("data-pid"),
    );
    await workspace
      .getByRole("button", { name: "添加工作角色", exact: true })
      .click();
    await page
      .getByRole("dialog")
      .getByRole("textbox", { name: "角色名称", exact: true })
      .fill("尚未保存的角色");
    await page
      .getByRole("dialog")
      .getByRole("textbox", { name: "初始化提示词", exact: true })
      .fill("不要静默丢失此提示词");
    const quitPrompt = await app.evaluate(({ app, dialog }) => {
      const original = dialog.showMessageBoxSync;
      let prompted = false;
      dialog.showMessageBoxSync = () => {
        prompted = true;
        return 0;
      };
      app.quit();
      dialog.showMessageBoxSync = original;
      return prompted;
    });
    expect(quitPrompt).toBe(true);
    expect(alive(pid)).toBe(true);
    await expect(
      page
        .getByRole("dialog")
        .getByRole("textbox", { name: "初始化提示词", exact: true }),
    ).toHaveValue("不要静默丢失此提示词");
    const reloadPrompt = await app.evaluate(
      ({ BrowserWindow, dialog }) =>
        new Promise<boolean>((resolve) => {
          const original = dialog.showMessageBoxSync;
          dialog.showMessageBoxSync = () => {
            dialog.showMessageBoxSync = original;
            resolve(true);
            return 0;
          };
          BrowserWindow.getAllWindows()[0]?.webContents.reload();
        }),
    );
    expect(reloadPrompt).toBe(true);
    expect(alive(pid)).toBe(true);
    await expect(
      page
        .getByRole("dialog")
        .getByRole("textbox", { name: "初始化提示词", exact: true }),
    ).toHaveValue("不要静默丢失此提示词");
    await app.evaluate(({ dialog }) => {
      dialog.showMessageBoxSync = () => 1;
    });
    await app.close();
    app = null;
    await expect.poll(() => alive(pid)).toBe(false);
    await expect.poll(() => alive(-pid)).toBe(false);
  } finally {
    if (app) {
      await app
        .evaluate(({ dialog }) => {
          dialog.showMessageBoxSync = () => 1;
        })
        .catch(() => undefined);
      await app.close();
    }
    await rm(f.root, { recursive: true, force: true });
  }
});

test("pending provider startup is cancelled and reaped on reload and app exit", async () => {
  const f = await fixture();
  f.env.AF_STUB_HEALTH_DELAY_MS = "10000";
  let app: ElectronApplication | null = null;
  const pids = new Set<number>();
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    pids.add(hostPID(app.process().pid ?? 0));
    const first = await createWorkspace(page, "启动中重载", f.project, false);
    await expect(first.getByTestId("terminal-pane")).toContainText(
      "原生会话待确认",
    );
    await collectPIDs(page, pids);
    await page.reload();
    await expect(
      page.getByText("本地服务已连接", { exact: true }),
    ).toBeVisible();
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
    pids.add(hostPID(app.process().pid ?? 0));
    const second = await createWorkspace(page, "启动中退出", f.project, false);
    await expect(second.getByTestId("terminal-pane")).toContainText(
      "原生会话待确认",
    );
    await collectPIDs(page, pids);
    await app.close();
    app = null;
    for (const pid of pids) {
      await expect.poll(() => alive(pid)).toBe(false);
      await expect.poll(() => alive(-pid)).toBe(false);
    }
  } finally {
    await app?.close();
    await rm(f.root, { recursive: true, force: true });
  }
});

test("host failure stays unknown and blocks replacement across two reloads", async () => {
  const f = await fixture();
  let app: ElectronApplication | null = null;
  let shellPID = 0;
  try {
    const session = await launch(f.env);
    app = session.app;
    const page = session.page;
    const workspace = await createWorkspace(page, "中断现场", f.project);
    shellPID = Number(
      await workspace.getByTestId("terminal-pane").getAttribute("data-pid"),
    );
    const pid = hostPID(app.process().pid ?? 0);
    process.kill(pid, "SIGTERM");
    await expect(
      page.getByText("本地服务已断开", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("host-failure")).toContainText("状态未知");
    await expect(workspace.getByTestId("terminal-pane")).toBeVisible();
    await expect.poll(() => alive(pid)).toBe(false);
    await expect.poll(() => alive(shellPID)).toBe(false);
    await page.screenshot({ path: "test-results/d2-03-host-failure.png" });
    for (let reload = 1; reload <= 2; reload++) {
      await page.reload();
      await expect(page.getByTestId("host-failure")).toContainText(
        "回收未确认",
      );
      await expect(
        page.getByRole("button", { name: "新建会话", exact: true }),
      ).toBeDisabled();
      expect(
        await page.evaluate(
          async (params) => {
            try {
              await window.agentflow.openTerminal(params);
              return false;
            } catch {
              return true;
            }
          },
          openSchema.parse({
            roleId: `blocked-${reload}`,
            cwd: f.project,
            tool: "shell",
            cols: 80,
            rows: 24,
          }),
        ),
      ).toBe(true);
      expect(() => hostPID(app?.process().pid ?? 0)).toThrow(
        "real Go sidecar PID not found",
      );
    }
  } finally {
    await app?.close();
    if (shellPID) {
      await expect.poll(() => alive(shellPID)).toBe(false);
      await expect.poll(() => alive(-shellPID)).toBe(false);
    }
    await rm(f.root, { recursive: true, force: true });
  }
});
