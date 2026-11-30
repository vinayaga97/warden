import { getToolName, isToolUIPart, type UIMessage } from "ai";
import { daysUntil, shortDate, toolInput, toolLabel } from "../lib/format";
import { Icon } from "./Icon";
import { Markdown } from "./Markdown";

type Part = UIMessage["parts"][number];
type ToolPart = Extract<Part, { toolCallId: string }>;

export function Message({
  message,
  onApproval
}: {
  message: UIMessage;
  onApproval: (id: string, approved: boolean) => void;
}) {
  const parts = message.parts.filter((p) => (p.type === "text" && p.text.trim() !== "") || isToolUIPart(p));
  if (parts.length === 0) return null; // e.g. a turn that errored before producing output

  if (message.role === "user") {
    const text = parts.map((p) => (p.type === "text" ? p.text : "")).join("\n");
    return (
      <div className="row user">
        <div className="bubble">{text}</div>
      </div>
    );
  }

  const tools = parts.filter(isToolUIPart) as ToolPart[];
  const texts = parts.filter((p) => p.type === "text");
  const approvals = tools.filter((t) => t.state === "approval-requested");
  // Calls absorbed by the one-scan-per-turn guard are noise, not activity.
  const absorbed = (t: ToolPart) => {
    const out = (t as { output?: unknown }).output as { alreadyStarted?: unknown; note?: string } | undefined;
    return !!out && (out.alreadyStarted !== undefined || /Do not poll/.test(out.note ?? ""));
  };
  const activity = tools.filter((t) => t.state !== "approval-requested" && !absorbed(t));

  return (
    <div className="row assistant">
      <div className="avatar" aria-hidden="true">
        <Icon name="shield" size={15} />
      </div>
      <div className="assistant-body">
        {activity.length > 0 && (
          <ul className="activity">
            {activity.map((t) => (
              <ToolActivity key={t.toolCallId} part={t} />
            ))}
          </ul>
        )}
        {texts.map((p, i) => (p.type === "text" ? <Markdown key={i} text={p.text} /> : null))}
        {approvals.map((t) => (
          <ApprovalCard key={t.toolCallId} part={t} onApproval={onApproval} />
        ))}
      </div>
    </div>
  );
}

function ToolActivity({ part }: { part: ToolPart }) {
  const name = getToolName(part);
  const input = toolInput((part as { input?: unknown }).input);
  const state = part.state;
  const done = state === "output-available";
  const failed = state === "output-error";
  const denied = state === "output-denied";
  const pending = !done && !failed && !denied;
  const errorText = (part as { errorText?: string }).errorText ?? "";
  const blocked = failed && /policy guard|Blocked/i.test(errorText);

  const label = denied
    ? name === "requestWaiver"
      ? "Waiver denied: nothing was created"
      : "Denied"
    : blocked
      ? "Waiver request stopped by the policy guard"
      : failed
        ? `Couldn't complete: ${toolLabel(name, input, true).toLowerCase()}`
        : toolLabel(name, input, done);

  return (
    <li className={`act ${done ? "ok" : failed ? (blocked ? "blocked" : "fail") : denied ? "denied" : "pending"}`}>
      <details>
        <summary>
          <span className="act-icon">
            {pending ? (
              <span className="spinner" />
            ) : done ? (
              <Icon name="check" size={13} />
            ) : blocked ? (
              <Icon name="shield" size={13} />
            ) : (
              <Icon name={denied ? "ban" : "x"} size={13} />
            )}
          </span>
          <span className="act-label">{label}</span>
        </summary>
        <pre className="act-detail">
          {name}({JSON.stringify(input, null, 2)}){errorText ? `\n\n${errorText}` : ""}
        </pre>
      </details>
    </li>
  );
}

function ApprovalCard({ part, onApproval }: { part: ToolPart; onApproval: (id: string, approved: boolean) => void }) {
  const name = getToolName(part);
  const input = toolInput((part as { input?: unknown }).input);
  const approval = (part as { approval?: { id: string } }).approval;
  if (!approval) return null;
  const days = Number(input.days);
  const expires = Number.isFinite(days) ? new Date(Date.now() + days * 864e5).toISOString() : undefined;

  if (name === "revokeWaiver") {
    return (
      <div className="approval" role="group" aria-label="Approval needed">
        <div className="approval-head">
          <Icon name="alert" />
          <strong>Revoke waiver {String(input.waiverId)}?</strong>
        </div>
        <p className="muted">Findings it covers will count again from the next scan. Reason: {String(input.reason ?? "")}</p>
        <div className="approval-actions">
          <button className="btn danger" onClick={() => onApproval(approval.id, true)}>
            Revoke waiver
          </button>
          <button className="btn ghost" onClick={() => onApproval(approval.id, false)}>
            Keep it
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="approval" role="group" aria-label="Approval needed">
      <div className="approval-head">
        <Icon name="shield" />
        <strong>Approve this waiver?</strong>
        <span className="pill">needs a human</span>
      </div>
      <dl className="kv">
        <dt>Repository</dt>
        <dd>{String(input.repo ?? "")}</dd>
        <dt>Rule</dt>
        <dd>
          <code>{String(input.ruleId ?? "")}</code>
        </dd>
        <dt>Applies to</dt>
        <dd>
          <code>{String(input.path ?? "**")}</code>
        </dd>
        <dt>Expires</dt>
        <dd>
          {shortDate(expires)} <span className="muted">(in {daysUntil(expires)} days)</span>
        </dd>
        <dt>Reason</dt>
        <dd>{String(input.reason ?? "")}</dd>
      </dl>
      <p className="muted small">
        Matching findings will show as <em>waived</em> from the next scan instead of failing the gate. The decision is recorded in
        the audit log.
      </p>
      <div className="approval-actions">
        <button className="btn primary" onClick={() => onApproval(approval.id, true)}>
          <Icon name="check" size={14} /> Approve waiver
        </button>
        <button className="btn ghost" onClick={() => onApproval(approval.id, false)}>
          Deny
        </button>
      </div>
    </div>
  );
}
