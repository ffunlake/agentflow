import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WorkflowEditor } from "../src/WorkflowEditor";
import { JSONLines, StartupEvents } from "../electron/host";
import {
  emptyPreset,
  presetIssues,
  removePresetRole,
} from "../src/workflow-presets";
import {
  arrange,
  removeLeaf,
  setRatio,
  splitLeaf,
  type Layout,
} from "../src/layout";
import {
  openSchema,
  responseSchema,
  roleIdSchema,
  terminalEventSchema,
  terminalIdSchema,
  writeSchema,
  roleSchema,
  roleRuntimeSchema,
  workspaceListSchema,
  workspaceSchema,
  workflowPresetSchema,
  workspaceCreateSchema,
  isTerminalResponse,
  coordinationStatusSchema,
} from "../src/protocol";

test("recursive split, hide and ratio changes preserve stable leaf identities", () => {
  const a = roleIdSchema.parse("a"),
    b = roleIdSchema.parse("b"),
    c = roleIdSchema.parse("c");
  const initial: Layout = { kind: "leaf", roleId: a };
  let tree = splitLeaf(initial, a, b, "horizontal");
  tree = splitLeaf(tree, b, c, "vertical");
  assert.deepEqual([...arrange(tree).panes.keys()], [a, b, c]);
  assert.equal(arrange(tree).panes.get(c)?.height, 50);
  if (tree.kind !== "split") assert.fail("expected a split");
  tree = setRatio(tree, tree.id, 2);
  assert.equal(arrange(tree).panes.get(a)?.width, 85);
  tree = removeLeaf(tree, b) ?? initial;
  assert.deepEqual([...arrange(tree).panes.keys()], [a, c]);
  assert.equal(removeLeaf(initial, a), null);
});
test("D2 boundaries keep summaries, configuration and native runtime identities separate", () => {
  const summary = {
    id: "workspace-a",
    name: "会话甲",
    project: "/tmp/project",
    revision: 1,
    createdAt: "2026-12-10T00:00:00Z",
    updatedAt: "2026-12-10T00:00:00Z",
  };
  const main = {
    id: "main-a",
    kind: "main",
    name: "主 Agent",
    tool: "opencode",
    model: "",
    initialPrompt: "职责",
    taskRules: "使用 skill",
  };
  assert.equal(
    workspaceListSchema.safeParse({
      workspaces: [summary],
      nextCursor: "workspace-a",
    }).success,
    true,
  );
  assert.equal(
    workspaceListSchema.safeParse({ workspaces: [summary] }).success,
    false,
  );
  const workspace = {
    ...summary,
    roles: [main],
    layout: { kind: "leaf", roleId: "main-a" },
    workflow: { nodes: [], edges: [], maxDispatches: 20 },
  };
  assert.equal(workspaceSchema.safeParse(workspace).success, true);
  assert.equal(
    workspaceSchema.safeParse({ ...workspace, nativeSessionId: "forged" })
      .success,
    false,
  );
  assert.equal(roleSchema.safeParse({ ...main, tool: "shell" }).success, false);
  assert.equal(
    roleSchema.safeParse({ ...main, initialPrompt: "中".repeat(11000) })
      .success,
    false,
  );
  const runtime = {
    workspaceId: "workspace-a",
    roleId: "main-a",
    state: "running",
    terminal: null,
    nativeSessionId: "",
    resumeSupported: false,
    detail: "pending",
  };
  assert.equal(roleRuntimeSchema.safeParse(runtime).success, false);
  assert.equal(
    roleRuntimeSchema.safeParse({ ...runtime, state: "stopped" }).success,
    true,
  );
});
test("preset bindings enforce worker ownership and independent review, retaining type when a role is deleted", () => {
  const roles = [
    roleSchema.parse({
      id: "main",
      kind: "main",
      name: "主Agent",
      tool: "opencode",
      model: "",
      initialPrompt: "协调",
      taskRules: "汇总",
    }),
    roleSchema.parse({
      id: "build",
      kind: "worker",
      name: "实现",
      tool: "shell",
      model: "",
      initialPrompt: "",
      taskRules: "",
    }),
    roleSchema.parse({
      id: "review",
      kind: "worker",
      name: "审查",
      tool: "shell",
      model: "",
      initialPrompt: "",
      taskRules: "",
    }),
  ];
  const main = roleIdSchema.parse("main"),
    build = roleIdSchema.parse("build"),
    review = roleIdSchema.parse("review");
  assert.deepEqual(presetIssues(emptyPreset("lead_routed"), roles), []);
  assert.deepEqual(
    presetIssues(
      { ...emptyPreset("approval"), executor: build, approver: main },
      roles,
    ),
    [],
  );
  assert.ok(
    presetIssues(
      { ...emptyPreset("build_review"), executor: build, reviewer: build },
      roles,
    ).some((issue) => issue.includes("不能自审")),
  );
  assert.ok(
    presetIssues(
      { ...emptyPreset("pipeline"), workers: [roleIdSchema.parse("outside")] },
      roles,
    ).length > 0,
  );
  assert.ok(
    presetIssues(
      { ...emptyPreset("pipeline"), workers: [build, build] },
      roles,
    ).some((issue) => issue.includes("重复")),
  );
  const preset = { ...emptyPreset("pipeline"), workers: [review, build] };
  assert.deepEqual(removePresetRole(preset, review), {
    ...preset,
    workers: [build],
  });
  assert.equal(
    workflowPresetSchema.safeParse({ ...preset, type: "unknown" }).success,
    false,
  );
  assert.equal(
    workflowPresetSchema.safeParse({ ...preset, maxAttempts: 11 }).success,
    false,
  );
  assert.equal(
    workspaceCreateSchema.safeParse({
      name: "a",
      project: "/tmp",
      mainTool: "codex",
    }).success,
    true,
  );
  assert.equal(
    workspaceCreateSchema.safeParse({
      name: "a",
      project: "/tmp",
      mainTool: "shell",
    }).success,
    false,
  );
});
test("OpenSpec small-team preview assigns task.md and apply to executor, with main coordinating only", () => {
  const roles = [
    roleSchema.parse({
      id: "main",
      kind: "main",
      name: "协调者",
      tool: "opencode",
      model: "",
      initialPrompt: "协调",
      taskRules: "汇总",
    }),
    roleSchema.parse({
      id: "builder",
      kind: "worker",
      name: "实现者",
      tool: "shell",
      model: "",
      initialPrompt: "",
      taskRules: "",
    }),
    roleSchema.parse({
      id: "reviewer",
      kind: "worker",
      name: "验证者",
      tool: "shell",
      model: "",
      initialPrompt: "",
      taskRules: "",
    }),
  ];
  const preset = {
    ...emptyPreset("openspec"),
    executor: roleIdSchema.parse("builder"),
    reviewer: roleIdSchema.parse("reviewer"),
  };
  const html = renderToStaticMarkup(
    createElement(WorkflowEditor, {
      roles,
      workflow: { nodes: [], edges: [], maxDispatches: 100, preset },
      busy: false,
      validation: null,
      onApply: async () => true,
      onDirty: () => {},
    }),
  );
  assert.match(html, /task · 实现者/);
  assert.match(html, /apply · 实现者/);
  assert.match(html, /verify · 验证者/);
  assert.match(html, /主 Agent 澄清目标，由实现角色产出 task\.md 任务说明/);
  assert.doesNotMatch(html, /task · 协调者/);
});
test("lead-routed candidates are the live role list without a second binding or execution promise", () => {
  const main = roleSchema.parse({
    id: "main",
    kind: "main",
    name: "协调者",
    tool: "opencode",
    model: "",
    initialPrompt: "协调",
    taskRules: "汇总",
  });
  const worker = roleSchema.parse({
    id: "worker",
    kind: "worker",
    name: "当前核验员",
    tool: "opencode",
    model: "",
    initialPrompt: "检查空目录",
    taskRules: "只读",
  });
  const render = (roles: (typeof main)[]) =>
    renderToStaticMarkup(
      createElement(WorkflowEditor, {
        roles,
        workflow: {
          nodes: [],
          edges: [],
          maxDispatches: 100,
          preset: emptyPreset("lead_routed"),
        },
        busy: false,
        validation: null,
        onApply: async () => true,
        onDirty: () => {},
      }),
    );
  const html = render([main, worker]);
  assert.match(html, /自动使用当前工作角色/);
  assert.match(html, /当前核验员/);
  assert.match(html, /检查空目录/);
  assert.doesNotMatch(html, /type="checkbox"/);
  assert.doesNotMatch(render([main]), /当前核验员/);
  assert.match(
    render([main, { ...worker, name: "改名后的核验员" }]),
    /改名后的核验员/,
  );
});
test("terminal query response allowlist excludes user input and coordination notification unknown stays explicit", () => {
  for (const value of [
    "\u001b[1;2R",
    "\u001b[?1;2c",
    "\u001b[>0;276;0c",
    "\u001b[0n",
    "\u001b]11;rgb:2020/2525/2b2b\u001b\\",
    "\u001b[8;30;100t",
    "\u001b[I",
    "\u001b[O",
    "\u001b[?1016;2$y",
    "\u001b[?2027;0$y",
    "\u001b[?2031;0$y",
    "\u001b[?1004;2$y",
    "\u001b[?2004;2$y",
    "\u001b[?2026;2$y",
    "\u001b[<35;18;24M",
    "\u001b[<39;65535;65535M",
    "\u001b[<63;1;1M",
    "\u001b]4;0;rgb:2020/2525/2b2b\u001b\\",
    "\u001b]4;15;rgb:eeee/eeee/ecec\u0007",
    "\u001b]4;255;rgb:f/00/ffff\u001b\\",
  ])
    assert.equal(isTerminalResponse(value), true);
  for (const value of [
    "echo hello\r",
    "\n",
    "\u001b[1;2Rtouch file\r",
    "\u001b[A",
    "\u001b[200~task\u001b[201~",
    "\u001b[1;2R\u001b[0n",
    "\u001b[2;3",
    "\u001b[999n",
    "\u001b[1;2c",
    "\u001b[I\u001b[O",
    "\u001b[Itext",
    "text\u001b[O",
    "\u001b[I\n",
    "\u001b[O\r",
    "\u001b[",
    "\u001b[<0;1;1M",
    "\u001b[<32;1;1M",
    "\u001b[<34;1;1M",
    "\u001b[<67;1;1M",
    "\u001b[<35;0;1M",
    "\u001b[<35;1;65536M",
    "\u001b[<35;1;1m",
    "\u001b[<35;1;1M\n",
    "\u001b[<35;1;1M\r",
    "\u001b[<35;1;1Mtext",
    "text\u001b[<35;1;1M",
    "\u001b[<35;1;1M\u001b[<35;2;2M",
    "\u001b[<35;1;1",
    "\u001b[<35;100000;1M",
    "\u001b[<99;1;1M",
    "\u001b[?1016;5$y",
    "\u001b[?1016;22$y",
    "\u001b[?;2$y",
    "\u001b[1016;2$y",
    "\u001b[?1016;2$",
    "\u001b[?1016;2$y\n",
    "\u001b[?1016;2$y\u001b[O",
    "\u001b]4;256;rgb:f/f/f\u0007",
    "\u001b]4;-1;rgb:f/f/f\u0007",
    "\u001b]4;1;rgb:ff/gg/ff\u0007",
    "\u001b]4;1;rgb:f/f\u0007",
    "\u001b]4;1;rgb:f/f/f",
    "\u001b]4;1;rgb:f/f/f\u0007\n",
    "\u001b]4;1;rgb:f/f/f\u0007text",
    "\u001b]4;0;rgb:f/f/f\u0007\u001b]4;1;rgb:f/f/f\u0007",
    "\u001b]10;rgb:" + "f".repeat(257) + "/f/f\u0007",
  ])
    assert.equal(isTerminalResponse(value), false);
  for (const mode of [1016, 2027, 2031, 1004, 2004, 2026]) {
    for (let status = 0; status <= 4; status++) {
      assert.equal(isTerminalResponse(`\u001b[?${mode};${status}$y`), true);
    }
  }
  for (const modifier of [0, 4, 8, 12, 16, 20, 24, 28]) {
    assert.equal(isTerminalResponse(`\u001b[<${35 | modifier};18;24M`), true);
    for (const button of [0, 1, 2, 3, 32, 33, 34]) {
      assert.equal(isTerminalResponse(`\u001b[<${button | modifier};18;24M`), false);
    }
    assert.equal(isTerminalResponse(`\u001b[<${35 | modifier};18;24m`), false);
  }
  for (const index of [0, 1, 15, 16, 99, 100, 199, 200, 249, 250, 255]) {
    for (const terminator of ["\u0007", "\u001b\\"]) {
      assert.equal(isTerminalResponse(`\u001b]4;${index};rgb:2020/2525/2b2b${terminator}`), true);
    }
  }
  assert.equal(
    coordinationStatusSchema.safeParse({
      supported: true,
      detail: "ready",
      tasks: [
        {
          id: "task",
          dispatchId: "dispatch",
          requestId: "request",
          roleId: "worker",
          state: "completed",
          task: "check",
          summary: "done",
          evidence: [],
          notificationState: "unknown",
          createdAt: "now",
          updatedAt: "now",
        },
      ],
    }).success,
    true,
  );
});
test("JSONL decoder preserves split UTF-8, interleaved records, and rejects corruption", () => {
  const messages: unknown[] = [];
  const reader = new JSONLines((message) => messages.push(message));
  const bytes = Buffer.from('{"data":"真实终端"}\n{"id":"2","result":{}}\n');
  for (const byte of bytes) reader.push(Buffer.from([byte]));
  reader.end();
  assert.deepEqual(messages, [{ data: "真实终端" }, { id: "2", result: {} }]);
  assert.throws(() => new JSONLines(() => {}).push(Buffer.from("invalid\n")));
  assert.throws(() =>
    new JSONLines(() => {}).push(Buffer.alloc(1024 * 1024 + 1, 65)),
  );
  const incomplete = new JSONLines(() => {});
  incomplete.push(Buffer.from("{}"));
  assert.throws(() => incomplete.end());
});
test("startup cache keeps fast exit and marks bounded output truncation", () => {
  const queue = new StartupEvents(),
    terminalId = terminalIdSchema.parse("terminal-1");
  queue.push({
    event: "terminal.output",
    params: { terminalId, data: "a".repeat(256 * 1024) },
  });
  queue.push({
    event: "terminal.output",
    params: { terminalId, data: "最后输出" },
  });
  queue.push({ event: "terminal.exit", params: { terminalId, exitCode: 7 } });
  const events = queue.drain();
  assert.equal(events.length, 3);
  assert.match(JSON.stringify(events[0]), /截断/);
  assert.match(JSON.stringify(events[1]), /最后输出/);
  assert.deepEqual(events[2], {
    event: "terminal.exit",
    params: { terminalId, exitCode: 7 },
  });
  assert.deepEqual(queue.drain(), []);
});
test("protocol rejects extra IPC capabilities, invalid sizes, UTF-8 byte overflow and ambiguous replies", () => {
  assert.equal(
    openSchema.safeParse({
      roleId: "r",
      cwd: "/tmp",
      tool: "shell",
      cols: 80,
      rows: 24,
      argv: ["anything"],
    }).success,
    false,
  );
  assert.equal(
    openSchema.safeParse({
      roleId: "r",
      cwd: "/tmp",
      tool: "shell",
      cols: 501,
      rows: 24,
    }).success,
    false,
  );
  assert.equal(
    writeSchema.safeParse({ terminalId: "t", data: "中".repeat(22000) })
      .success,
    false,
  );
  assert.equal(
    responseSchema.safeParse({
      id: "1",
      result: {},
      error: { code: "x", message: "x" },
    }).success,
    false,
  );
  assert.equal(responseSchema.safeParse({ id: "1" }).success, false);
  assert.equal(
    terminalEventSchema.safeParse({
      event: "terminal.exit",
      params: { terminalId: "t", exitCode: "0" },
    }).success,
    false,
  );
});
