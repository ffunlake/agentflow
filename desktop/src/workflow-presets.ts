import type { PresetType, Role, WorkflowPreset } from "./protocol";

export const presets: {
  type: PresetType;
  name: string;
  description: string;
}[] = [
  {
    type: "lead_routed",
    name: "主 Agent 协调",
    description: "主 Agent 每次选择一个工作角色，收到结果后再决定下一步。",
  },
  {
    type: "build_review",
    name: "实现与独立审查",
    description: "一个角色负责实现，另一个独立审查；不通过则返回实现。",
  },
  {
    type: "pipeline",
    name: "顺序流水线",
    description: "工作角色按你选择的顺序依次处理，最后由主 Agent 汇总。",
  },
  {
    type: "approval",
    name: "执行与审批",
    description: "执行后交给审批角色决定交付或退回；主 Agent 也可审批。",
  },
  {
    type: "openspec",
    name: "任务说明、实现与验证",
    description:
      "OpenSpec small-team：task → apply → verify，验证失败返回 apply。",
  },
];

export function emptyPreset(type: PresetType): WorkflowPreset {
  return {
    type,
    workers: [],
    executor: "",
    reviewer: "",
    approver: "",
    maxAttempts: 3,
  };
}

export function removePresetRole(
  preset: WorkflowPreset,
  roleId: Role["id"],
): WorkflowPreset {
  return {
    ...preset,
    workers: preset.workers.filter((id) => id !== roleId),
    executor: preset.executor === roleId ? "" : preset.executor,
    reviewer: preset.reviewer === roleId ? "" : preset.reviewer,
    approver: preset.approver === roleId ? "" : preset.approver,
  };
}

export function presetIssues(preset: WorkflowPreset, roles: Role[]): string[] {
  const issues: string[] = [];
  function requireRole(id: string, label: string, allowMain = false) {
    const role = roles.find((item) => item.id === id);
    if (!id) issues.push(`请选择${label}。`);
    else if (!role || (!allowMain && role.kind !== "worker"))
      issues.push(
        `${label}必须绑定当前会话的${allowMain ? "角色" : "工作角色"}。`,
      );
  }
  switch (preset.type) {
    case "lead_routed":
      if (!roles.some((role) => role.kind === "worker"))
        issues.push("请添加工作角色；协调模式会自动使用当前全部工作角色。");
      break;
    case "pipeline":
      if (!preset.workers.length)
        issues.push("请先添加工作角色，再选择参与角色。");
      preset.workers.forEach((id) => requireRole(id, "参与角色"));
      if (new Set(preset.workers).size !== preset.workers.length)
        issues.push("参与角色不能重复。");
      break;
    case "build_review":
    case "openspec":
      requireRole(preset.executor, "实现角色");
      requireRole(
        preset.reviewer,
        preset.type === "openspec" ? "验证角色" : "审查角色",
      );
      if (preset.executor && preset.executor === preset.reviewer)
        issues.push("实现与审查／验证必须由不同角色承担，不能自审。");
      break;
    case "approval":
      requireRole(preset.executor, "执行角色");
      requireRole(preset.approver, "审批角色", true);
      if (preset.executor && preset.executor === preset.approver)
        issues.push("执行与审批必须由不同角色承担，不能自批。");
      break;
  }
  return issues;
}
