import { useEffect, useMemo, useState } from "react";
import type { Finding, RuleMeta, ScanDetail, Severity } from "../../shared/types";
import { relTime, SEVERITY_LABEL } from "../lib/format";
import { Icon } from "./Icon";

type Filter = Severity | "waived" | "all";

export function ReportDrawer({
  workspace,
  scanId,
  onClose,
  onAsk
}: {
  workspace: string;
  scanId: string;
  onClose: () => void;
  onAsk: (prompt: string) => void;
}) {
  const [detail, setDetail] = useState<ScanDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [filter, setFilter] = useState<Filter>("all");
  const [q, setQ] = useState("");

  useEffect(() => {
    let alive = true;
    setDetail(null);
    setError(null);
    fetch(`/agents/warden-agent/${encodeURIComponent(workspace)}/scans/${encodeURIComponent(scanId)}`)
      .then(async (r) => {
        if (!r.ok) {
          throw new Error(
            r.status === 404
              ? "This scan isn't in this workspace."
              : r.status === 429
                ? "Too many requests. Please wait a minute and try again."
                : `Couldn't load the report (HTTP ${r.status}).`
          );
        }
        return (await r.json()) as ScanDetail;
      })
      .then((d) => alive && setDetail(d))
      .catch((e: unknown) => alive && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      alive = false;
    };
  }, [workspace, scanId]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const rules = useMemo(() => new Map((detail?.rules ?? []).map((r) => [r.id, r] as [string, RuleMeta])), [detail]);
  const findings = detail?.report?.findings ?? [];
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const rank = (f: Finding) => (f.waived ? 3 : f.severity === "error" ? 0 : f.severity === "warning" ? 1 : 2);
    return [...findings]
      .sort((a, b) => rank(a) - rank(b) || (a.path ?? "").localeCompare(b.path ?? "") || (a.line ?? 0) - (b.line ?? 0))
      .filter((f) => {
      if (filter === "waived" ? !f.waived : filter !== "all" && (f.waived || f.severity !== filter)) return false;
      if (!needle) return true;
      return [f.ruleId, f.path ?? "", f.message, rules.get(f.ruleId)?.title ?? ""].some((s) => s.toLowerCase().includes(needle));
    });
  }, [findings, filter, q, rules]);

  const scan = detail?.scan;
  const report = detail?.report;
  const s = report?.summary;

  return (
    <div className="drawer-wrap" role="dialog" aria-modal="true" aria-label="Scan report">
      <div className="drawer-scrim" onClick={onClose} />
      <section className="drawer">
        <header className="drawer-head">
          <div>
            <div className="drawer-title">
              {scan?.repo ?? "Scan report"}
              {report && <span className={`badge ${report.pass ? "pass" : "fail"}`}>{report.pass ? "pass" : "fail"}</span>}
            </div>
            {scan && (
              <div className="muted small">
                <code>{(scan.sha ?? scan.ref).slice(0, 12)}</code> · {scan.ref} · policy {report?.policy}@v{report?.policyVersion} ·{" "}
                {report?.filesScanned} files · {relTime(scan.finishedAt)}
              </div>
            )}
          </div>
          <button className="icon-btn" onClick={onClose} aria-label="Close report">
            <Icon name="close" />
          </button>
        </header>

        {error && <div className="banner error">{error}</div>}
        {!detail && !error && <div className="drawer-loading">Loading report…</div>}

        {s && (
          <>
            <div className="tiles" role="tablist" aria-label="Filter findings">
              <Tile label="All" value={findings.length} active={filter === "all"} onClick={() => setFilter("all")} />
              <Tile label="Errors" value={s.errors} tone="err" active={filter === "error"} onClick={() => setFilter("error")} />
              <Tile label="Warnings" value={s.warnings} tone="warn" active={filter === "warning"} onClick={() => setFilter("warning")} />
              <Tile label="Info" value={s.infos} tone="info" active={filter === "info"} onClick={() => setFilter("info")} />
              <Tile label="Waived" value={s.waived} tone="waived" active={filter === "waived"} onClick={() => setFilter("waived")} />
            </div>
            <label className="search">
              <Icon name="search" size={14} />
              <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter by rule, path or message" />
            </label>
            {report?.truncated && Object.keys(report.truncated).length > 0 && (
              <div className="banner warn small">Some rules hit the 50-findings cap; counts above are exact, the list is truncated.</div>
            )}
            <ul className="findings">
              {shown.length === 0 && <li className="empty-note">No findings match.</li>}
              {shown.map((f, i) => (
                <FindingRow key={`${f.ruleId}-${f.path}-${f.line}-${i}`} f={f} rule={rules.get(f.ruleId)} onAsk={onAsk} />
              ))}
            </ul>
          </>
        )}
      </section>
    </div>
  );
}

function Tile({ label, value, tone, active, onClick }: { label: string; value: number; tone?: string; active: boolean; onClick: () => void }) {
  return (
    <button role="tab" aria-selected={active} className={`tile ${tone ?? ""} ${active ? "active" : ""}`} onClick={onClick}>
      <span className="tile-value">{value}</span>
      <span className="tile-label">{label}</span>
    </button>
  );
}

function FindingRow({ f, rule, onAsk }: { f: Finding; rule?: RuleMeta; onAsk: (p: string) => void }) {
  const loc = f.path ? (f.line ? `${f.path}:${f.line}` : f.path) : "repository";
  return (
    <li className={`finding ${f.waived ? "waived" : f.severity}`}>
      <div className="finding-top">
        <span className={`sev ${f.waived ? "waived" : f.severity}`}>{f.waived ? "Waived" : SEVERITY_LABEL[f.severity]}</span>
        <code className="rule">{f.ruleId}</code>
        <span className="loc">
          <Icon name="file" size={12} /> {loc}
        </span>
      </div>
      {rule && <div className="rule-title">{rule.title}</div>}
      <div className="finding-msg">{f.message}</div>
      {f.snippet && <pre className="snippet">{f.snippet}</pre>}
      {f.waived && f.waiverReason && <div className="small muted">Waiver: {f.waiverReason}</div>}
      <button
        className="btn link"
        onClick={() => onAsk(`Explain ${f.ruleId} at ${loc} and show me how to fix it.`)}
        title="Ask Warden about this finding"
      >
        <Icon name="spark" size={13} /> Ask Warden how to fix
      </button>
    </li>
  );
}
