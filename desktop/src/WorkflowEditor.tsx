import { useEffect, useRef, useState } from "react";
import { Modal } from "./Modal";
import {
  roleIdSchema,
  type Role,
  type Workflow,
  type WorkflowPreset,
  type PresetType,
} from "./protocol";
import { emptyPreset, presets, presetIssues } from "./workflow-presets";

export function WorkflowEditor({
  roles,
  workflow,
  busy,
  onApply,
  onDirty,
  validation,
}: {
  roles: Role[];
  workflow: Workflow;
  busy: boolean;
  onApply: (preset: WorkflowPreset, validate: boolean) => Promise<boolean>;
  onDirty: (dirty: boolean) => void;
  validation: { valid: boolean; errors: string[] } | null;
}) {
  const [candidate, setCandidate] = useState(
    workflow.preset ?? emptyPreset("lead_routed"),
  );
  const [dirty, setDirty] = useState(false);
  const [replacing, setReplacing] = useState<{ validate: boolean } | null>(
    null,
  );
  const stored = useRef(JSON.stringify(workflow));
  useEffect(() => {
    const next = JSON.stringify(workflow);
    if (next !== stored.current) {
      stored.current = next;
      setCandidate(workflow.preset ?? emptyPreset("lead_routed"));
      setDirty(false);
    }
  }, [workflow]);
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [dirty, onDirty]);
  const workers = roles.filter((role) => role.kind === "worker");
  const legacy = !workflow.preset;
  const issues = presetIssues(candidate, roles);
  const name = (id: string, fallback: string) =>
    roles.find((role) => role.id === id)?.name ?? fallback;
  const main = roles.find((role) => role.kind === "main")?.name ?? "主 Agent";
  function change(value: WorkflowPreset) {
    setCandidate(value);
    setDirty(true);
  }
  function select(type: PresetType) {
    if (type !== candidate.type) change(emptyPreset(type));
  }
  function apply(validate: boolean) {
    if (legacy) setReplacing({ validate });
    else void save(validate);
  }
  async function save(validate: boolean) {
    if (
      await onApply(
        candidate.type === "lead_routed"
          ? { ...candidate, workers: [] }
          : candidate,
        validate,
      )
    )
      setDirty(false);
  }
  function binding(
    label: string,
    field: "executor" | "reviewer" | "approver",
    allowMain = false,
  ) {
    return (
      <label>
        {label}
        <select
          aria-label={label}
          value={candidate[field]}
          disabled={busy}
          onChange={(event) =>
            change({
              ...candidate,
              [field]: event.target.value
                ? roleIdSchema.parse(event.target.value)
                : "",
            })
          }
        >
          <option value="">请选择角色</option>
          {(allowMain ? roles : workers).map((role) => (
            <option value={role.id} key={role.id}>
              {role.name}
              {role.kind === "main" ? "（主 Agent）" : ""}
            </option>
          ))}
        </select>
      </label>
    );
  }
  function reorder(index: number, delta: number) {
    const ids = [...candidate.workers];
    const value = ids[index],
      target = ids[index + delta];
    if (!value || !target) return;
    ids[index] = target;
    ids[index + delta] = value;
    change({ ...candidate, workers: ids });
  }
  let steps: { title: string; detail: string }[];
  switch (candidate.type) {
    case "lead_routed":
      steps = [
        { title: main, detail: "接收任务，决定交给哪个工作角色" },
        {
          title: "每次派发一个角色",
          detail: workers.length
            ? workers.map((role) => role.name).join("、")
            : "添加工作角色后会自动成为候选，无需再次绑定",
        },
        {
          title: `结果回到${main}`,
          detail: "主 Agent 决定继续派发或汇总交付；不是广播，也不是固定流水线",
        },
      ];
      break;
    case "build_review":
      steps = [
        { title: main, detail: "明确需求，交给实现角色" },
        {
          title: name(candidate.executor, "待绑定实现角色"),
          detail: "完成实现",
        },
        {
          title: name(candidate.reviewer, "待绑定审查角色"),
          detail: "独立审查；通过则交付，不通过则返回实现角色",
        },
        { title: main, detail: "汇总审查通过的结果" },
      ];
      break;
    case "pipeline":
      steps = [
        { title: main, detail: "接收任务并开始顺序处理" },
        ...candidate.workers.map((id, index) => ({
          title: name(id, "待绑定工作角色"),
          detail: `第 ${index + 1} 步，完成后交给下一步`,
        })),
        { title: main, detail: "收齐顺序处理的结果并汇总" },
      ];
      break;
    case "approval":
      steps = [
        { title: main, detail: "明确待执行的任务" },
        {
          title: name(candidate.executor, "待绑定执行角色"),
          detail: "执行任务，提交审批",
        },
        {
          title: name(candidate.approver, "待绑定审批角色"),
          detail:
            "审批通过则交付，退回则由执行角色修改；审批不等同于独立代码审查",
        },
      ];
      break;
    case "openspec":
      steps = [
        {
          title: `task · ${name(candidate.executor, "待绑定实现角色")}`,
          detail: "主 Agent 澄清目标，由实现角色产出 task.md 任务说明",
        },
        {
          title: `apply · ${name(candidate.executor, "待绑定实现角色")}`,
          detail: "按任务说明实现",
        },
        {
          title: `verify · ${name(candidate.reviewer, "待绑定验证角色")}`,
          detail: "验证通过则交付，失败返回 apply",
        },
      ];
      break;
  }
  return (
    <section className="workflow-editor preset-editor" aria-label="工作流配置">
      <div className="workflow-toolbar">
        <div>
          <strong>选择内置工作流</strong>
          <small>
            {candidate.type === "lead_routed"
              ? "自动使用当前工作角色，主 Agent 查询最新职责后选择合适角色。真实通信能力见任务状态。"
              : "选择协作方式并绑定角色。此模板目前仅提供配置预览，尚不支持自动执行。"}
          </small>
        </div>
        <button
          className="primary"
          disabled={busy}
          onClick={() => apply(false)}
        >
          应用并保存工作流
        </button>
        <button disabled={busy} onClick={() => apply(true)}>
          应用并校验
        </button>
      </div>
      <div className="preset-scroll">
        {legacy && (
          <div className="legacy-workflow" role="status">
            <strong>旧版自定义配置，选择模板后替换</strong>
            <p>
              当前保存的 {workflow.nodes.length} 个节点和{" "}
              {workflow.edges.length} 条连线保持原样。只有确认应用后才会替换。
            </p>
          </div>
        )}
        <div
          className="preset-options"
          role="group"
          aria-label="内置工作流类型"
        >
          {presets.map((preset) => (
            <button
              key={preset.type}
              className={`preset-option ${candidate.type === preset.type ? "chosen" : ""}`}
              aria-pressed={candidate.type === preset.type}
              disabled={busy}
              onClick={() => select(preset.type)}
            >
              <strong>{preset.name}</strong>
              <span>{preset.description}</span>
              {preset.type === "openspec" && <small>仅 small-team 预设</small>}
            </button>
          ))}
        </div>
        <div className="preset-detail">
          <section className="preset-bindings" aria-label="工作流角色绑定">
            <h3>
              {candidate.type === "lead_routed"
                ? "自动使用当前工作角色"
                : "绑定现有角色"}
            </h3>
            {!workers.length && (
              <p className="binding-hint">
                {candidate.type === "lead_routed"
                  ? "当前没有工作角色。添加后即可被主 Agent 实时查询，无需再次选择参与者。"
                  : "当前没有工作角色。请使用会话内的“添加工作角色”，再回来绑定；系统不会自动创建角色。"}
              </p>
            )}
            {candidate.type === "lead_routed" ? (
              <ul className="automatic-workers" aria-label="自动候选工作角色">
                {workers.map((role) => (
                  <li key={role.id}>
                    <strong>{role.name}</strong>
                    <span>{role.tool}</span>
                    <p>
                      {role.initialPrompt ||
                        "尚未填写职责，请在角色设置中补充。"}
                    </p>
                  </li>
                ))}
              </ul>
            ) : candidate.type === "pipeline" ? (
              <>
                <fieldset disabled={busy}>
                  <legend>
                    参与角色
                    {candidate.type === "pipeline"
                      ? "（按选择顺序加入）"
                      : "（可多选）"}
                  </legend>
                  {workers.map((role) => (
                    <label className="worker-choice" key={role.id}>
                      <input
                        type="checkbox"
                        checked={candidate.workers.includes(role.id)}
                        onChange={(event) =>
                          change({
                            ...candidate,
                            workers: event.target.checked
                              ? [...candidate.workers, role.id]
                              : candidate.workers.filter(
                                  (id) => id !== role.id,
                                ),
                          })
                        }
                      />
                      {role.name}
                    </label>
                  ))}
                </fieldset>
                {candidate.type === "pipeline" && (
                  <ol className="pipeline-order" aria-label="流水线角色顺序">
                    {candidate.workers.map((id, index) => (
                      <li key={id}>
                        <span>{name(id, "无效角色，请重新选择")}</span>
                        <button
                          disabled={busy || index === 0}
                          aria-label={`上移 ${name(id, id)}`}
                          onClick={() => reorder(index, -1)}
                        >
                          上移
                        </button>
                        <button
                          disabled={
                            busy || index === candidate.workers.length - 1
                          }
                          aria-label={`下移 ${name(id, id)}`}
                          onClick={() => reorder(index, 1)}
                        >
                          下移
                        </button>
                      </li>
                    ))}
                  </ol>
                )}
              </>
            ) : (
              <>
                {binding(
                  candidate.type === "approval" ? "执行角色" : "实现角色",
                  "executor",
                )}
                {candidate.type === "approval"
                  ? binding("审批角色", "approver", true)
                  : binding(
                      candidate.type === "openspec"
                        ? "验证角色"
                        : "独立审查角色",
                      "reviewer",
                    )}
              </>
            )}
            {candidate.type !== "lead_routed" && (
              <label>
                {candidate.type === "pipeline"
                  ? "流水线最多尝试次数"
                  : candidate.type === "openspec"
                    ? "各阶段最多尝试次数"
                    : "单步骤最多尝试次数"}
                <input
                  aria-label="最多尝试次数"
                  type="number"
                  min={1}
                  max={10}
                  value={candidate.maxAttempts}
                  disabled={busy}
                  onChange={(event) =>
                    change({
                      ...candidate,
                      maxAttempts: Number(event.target.value),
                    })
                  }
                />
                <small>
                  {candidate.type === "pipeline"
                    ? "作用于整条流水线。"
                    : candidate.type === "openspec"
                      ? "分别应用于 task、apply、verify 三个阶段。"
                      : candidate.type === "approval"
                        ? "仅配置一个执行与审批步骤，不是多步骤审批编辑器。"
                        : "作用于此实现与审查步骤。"}
                </small>
              </label>
            )}
            {issues.length > 0 && (
              <div className="binding-issues" role="status">
                <strong>还需要绑定角色</strong>
                <ul>
                  {issues.map((issue) => (
                    <li key={issue}>{issue}</li>
                  ))}
                </ul>
                <small>可以先保存草稿；缺项补齐前配置校验不会通过。</small>
              </div>
            )}
          </section>
          <section className="preset-preview" aria-label="只读工作流预览">
            <h3>
              {presets.find((item) => item.type === candidate.type)?.name}
            </h3>
            <p>
              只读流程预览
              {candidate.type === "openspec"
                ? " · OpenSpec small-team，非通用 schema 编辑器"
                : ""}
            </p>
            <ol className="preview-steps">
              {steps.map((step, index) => (
                <li key={index}>
                  <div className="step-index">{index + 1}</div>
                  <div>
                    <strong>{step.title}</strong>
                    <p>{step.detail}</p>
                  </div>
                </li>
              ))}
            </ol>
            {candidate.type !== "pipeline" &&
              candidate.type !== "lead_routed" && (
                <p className="return-path">
                  退回后重新处理，最多 {candidate.maxAttempts}{" "}
                  次尝试。当前仅保存配置，不会发起任务。
                </p>
              )}
          </section>
        </div>
      </div>
      {validation && !dirty && (
        <div className="validation" role="status">
          {validation.valid ? (
            candidate.type === "lead_routed" ? (
              "配置校验通过。协调能力以实际会话和任务状态为准。"
            ) : (
              "配置校验通过。此模板尚不支持自动执行。"
            )
          ) : (
            <>
              <strong>配置需要补充</strong>
              <ul>
                {validation.errors.map((error) => (
                  <li key={error}>{error}</li>
                ))}
              </ul>
            </>
          )}
        </div>
      )}
      {replacing && (
        <Modal onCancel={() => setReplacing(null)}>
          <div
            className="dialog"
            role="alertdialog"
            aria-labelledby="replace-title"
          >
            <h2 id="replace-title">替换旧版自定义工作流？</h2>
            <p>
              将用“{presets.find((item) => item.type === candidate.type)?.name}
              ”及本次角色绑定替换原有自定义节点和连线。取消会保留旧配置。
            </p>
            <div className="dialog-actions">
              <button disabled={busy} onClick={() => setReplacing(null)}>
                保留旧配置
              </button>
              <button
                className="danger"
                disabled={busy}
                onClick={() => {
                  void save(replacing.validate);
                  setReplacing(null);
                }}
              >
                确认替换并保存
              </button>
            </div>
          </div>
        </Modal>
      )}
    </section>
  );
}
