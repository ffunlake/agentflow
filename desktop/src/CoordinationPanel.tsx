import { useCallback, useEffect, useRef, useState } from "react";
import type {
  CoordinationStatus,
  CoordinationTask,
  Role,
  WorkspaceId,
} from "./protocol";

const taskLabels: Record<CoordinationTask["state"], string> = {
  pending: "已记录，等待提交",
  submitted: "已提交至工作角色",
  completed: "工作角色已报告完成",
  failed: "任务失败",
  unknown: "提交或结果未知",
  interrupted: "任务已中断",
};
const notificationLabels: Record<
  CoordinationTask["notificationState"],
  string
> = {
  pending: "等待主 Agent 空闲后通知",
  sent: "已通知主 Agent",
  failed: "通知失败，报告已保留",
  unknown: "通知接收结果未知，报告已保留，不自动重发",
  none: "尚无结果通知",
};
export function CoordinationPanel({
  workspaceId,
  roles,
  visible,
  failed,
  revision,
  runtimeKey,
  onStatus,
  onRecover,
}: {
  workspaceId: WorkspaceId;
  roles: Role[];
  visible: boolean;
  failed: boolean;
  revision: number;
  runtimeKey: string;
  onStatus: (status: CoordinationStatus) => void;
  onRecover: (role: Role) => void;
}) {
  const [status, setStatus] = useState<CoordinationStatus | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const sequence = useRef(0);
  const query = useRef(0);
  const refresh = useCallback(async () => {
    const start = sequence.current;
    const request = ++query.current;
    setLoading(true);
    try {
      const next = await window.agentflow.coordinationStatus(workspaceId);
      if (request === query.current && sequence.current === start) {
        setStatus(next);
        onStatus(next);
        setError("");
      }
    } catch (reason) {
      if (request === query.current && sequence.current === start)
        setError(String(reason));
    } finally {
      if (request === query.current) setLoading(false);
    }
  }, [workspaceId, onStatus]);
  useEffect(
    () =>
      window.agentflow.onCoordinationState((event) => {
        if (event.workspaceId === workspaceId) {
          sequence.current++;
          setStatus(event.status);
          onStatus(event.status);
          setError("");
        }
      }),
    [workspaceId, onStatus],
  );
  useEffect(() => {
    if (visible && !failed) void refresh();
  }, [visible, failed, revision, runtimeKey, refresh]);
  return (
    <section className="coordination-panel" aria-label="任务协调状态">
      <div className="coordination-heading">
        <div>
          <h2>任务协调</h2>
          <span
            className={
              status?.supported && !failed && !error
                ? "capability-ready"
                : "capability-wait"
            }
          >
            {failed
              ? "连接中断，状态未知"
              : error
                ? "状态核对失败"
                : status
                  ? status.supported
                    ? "协调能力已开启"
                    : "当前未就绪"
                  : "正在核对协调能力"}
          </span>
        </div>
        <button disabled={loading || failed} onClick={() => void refresh()}>
          刷新任务状态
        </button>
      </div>
      <p>{status?.detail ?? "正在读取运行服务中的真实派发能力与任务记录。"}</p>
      <small>
        支持范围：主 Agent 协调模板，已确认原生会话的 OpenCode 主 Agent 与
        OpenCode 工作角色。其他工具或模板仍可配置预览。主 Agent
        通过工具查询角色、派发和接收报告；这里不会模拟键盘派发。
      </small>
      {error && (
        <div role="alert" className="inline-error">
          {error}。可刷新重新对账；不会自动重发任务。
        </div>
      )}
      {roles.some(
        (role) => role.kind === "worker" && role.tool === "opencode",
      ) && (
        <details className="coordination-recovery">
          <summary>输入草稿未确认，无法派发？</summary>
          <p>
            若主 Agent
            报告工作角色有未提交的人工输入，服务会保留草稿并拒绝派发。当前无法可靠确认
            TUI
            草稿是否清空；可在确认后为该角色另开对话。旧原生历史保留，本次任务不会自动重派。
          </p>
          {roles
            .filter(
              (role) => role.kind === "worker" && role.tool === "opencode",
            )
            .map((role) => (
              <button
                key={role.id}
                disabled={
                  failed ||
                  status?.tasks.some(
                    (task) =>
                      task.roleId === role.id &&
                      ["pending", "submitted", "unknown"].includes(task.state),
                  )
                }
                aria-label={`为 ${role.name} 确认另开对话`}
                onClick={() => onRecover(role)}
              >
                {role.name}：另开对话…
              </button>
            ))}
        </details>
      )}
      {!status?.tasks.length && (
        <p className="coordination-empty">
          尚无已记录任务。就绪后在主 Agent 终端提出需求，由主 Agent
          选择合适工作角色。
        </p>
      )}
      <ol className="coordination-tasks">
        {status?.tasks.map((task) => (
          <li
            key={task.dispatchId}
            data-testid="coordination-task"
            data-dispatch-id={task.dispatchId}
            data-task-state={task.state}
          >
            <div className="task-heading">
              <strong>
                {roles.find((role) => role.id === task.roleId)?.name ??
                  `已移除角色 ${task.roleId}`}
              </strong>
              <span>{failed ? "状态待对账" : taskLabels[task.state]}</span>
              <time dateTime={task.updatedAt}>
                {new Date(task.updatedAt).toLocaleString()}
              </time>
            </div>
            <p className="task-body">{task.task}</p>
            <div className="task-report">
              <strong>工作角色报告</strong>
              <p>{task.summary || "尚未收到报告"}</p>
              {task.evidence.length > 0 && (
                <ul>
                  {task.evidence.map((item, index) => (
                    <li key={index}>{item}</li>
                  ))}
                </ul>
              )}
            </div>
            <div className="task-notification">
              {notificationLabels[task.notificationState]}
            </div>
            <details>
              <summary>任务关联记录</summary>
              <dl>
                <dt>任务</dt>
                <dd>{task.id}</dd>
                <dt>派发</dt>
                <dd>{task.dispatchId}</dd>
                <dt>请求</dt>
                <dd>{task.requestId}</dd>
              </dl>
            </details>
          </li>
        ))}
      </ol>
    </section>
  );
}
