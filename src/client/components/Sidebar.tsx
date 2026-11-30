import type { ScanRecord, WardenState } from "../../shared/types";
import { daysUntil, relTime, SCAN_STEPS, stepIndex } from "../lib/format";
import { Icon } from "./Icon";

export function Sidebar({ state, onOpenScan }: { state: WardenState; onOpenScan: (id: string) => void }) {
  const waivers = state.waivers.list ?? [];
  return (
    <aside className="side" aria-label="Workspace activity">
      <section>
        <h3>Running</h3>
        {state.activeScans.length === 0 ? (
          <p className="empty-note">No scans running. Ask Warden to scan a repo.</p>
        ) : (
          state.activeScans.map((s) => <RunningScan key={s.id} scan={s} />)
        )}
      </section>

      <section>
        <h3>Recent scans</h3>
        {state.recentScans.length === 0 ? (
          <p className="empty-note">Completed scans appear here.</p>
        ) : (
          <ul className="scan-list">
            {state.recentScans.map((s) => (
              <li key={s.id}>
                <ScanCard scan={s} onOpen={() => onOpenScan(s.id)} />
              </li>
            ))}
          </ul>
        )}
      </section>

      <section>
        <h3>
          Waivers <span className="count">{state.waivers.active}</span>
        </h3>
        {waivers.length === 0 ? (
          <p className="empty-note">No active waivers. Exceptions need a reason, expire within 90 days, and a human approves each one.</p>
        ) : (
          <ul className="waiver-list">
            {waivers.map((w) => {
              const d = daysUntil(w.expiresAt);
              return (
                <li key={w.id} className={d !== undefined && d <= 7 ? "soon" : ""}>
                  <div className="waiver-top">
                    <code>{w.ruleId}</code>
                    <span className="waiver-exp">
                      <Icon name="clock" size={12} /> {d === undefined ? "no expiry" : d <= 0 ? "expires today" : `${d}d left`}
                    </span>
                  </div>
                  <div className="waiver-meta">
                    {w.repo} · <code>{w.path}</code>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </aside>
  );
}

function RunningScan({ scan }: { scan: ScanRecord }) {
  const at = stepIndex(scan.step);
  return (
    <div className="running">
      <div className="running-top">
        <span className="repo">{scan.repo}</span>
        <span className="muted small">@{scan.ref}</span>
      </div>
      <ol className="steps" aria-label="Scan progress">
        {SCAN_STEPS.map((s, i) => (
          <li key={s.key} className={i < at ? "done" : i === at ? "current" : ""} title={s.label}>
            <span className="dot" />
          </li>
        ))}
      </ol>
      <div className="muted small">{SCAN_STEPS[at]?.label ?? "Working"}…</div>
    </div>
  );
}

function ScanCard({ scan, onOpen }: { scan: ScanRecord; onOpen: () => void }) {
  const failed = scan.status === "failed";
  const verdict = failed ? "error" : scan.pass ? "pass" : "fail";
  return (
    <button className="scan-card" onClick={onOpen} disabled={failed} title={failed ? scan.error : "Open the full report"}>
      <div className="scan-card-top">
        <span className="repo">{scan.repo}</span>
        <span className={`badge ${verdict}`}>{failed ? "failed" : scan.pass ? "pass" : "fail"}</span>
      </div>
      {failed ? (
        <div className="small err-text">{(scan.error ?? "").replace(/^NonRetryableError:\s*/, "")}</div>
      ) : (
        <div className="counts">
          <span className="c-err">{scan.errors ?? 0} errors</span>
          <span className="c-warn">{scan.warnings ?? 0} warnings</span>
          {(scan.waived ?? 0) > 0 && <span className="c-waived">{scan.waived} waived</span>}
        </div>
      )}
      <div className="muted small">
        {(scan.sha ?? scan.ref).slice(0, 7)} · {relTime(scan.finishedAt ?? scan.startedAt)}
        {!failed && <Icon name="chevron" size={12} className="chev" />}
      </div>
    </button>
  );
}
