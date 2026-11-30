import type { FindingsQuery } from "./brain";
import { digest } from "../workflow/summary";
import type { Report, ScanRecord, Waiver } from "../shared/types";

/**
 * Read-side logic shared by the production backend (SQLite) and the eval
 * backend (fixtures), so evals exercise the same query semantics.
 */

export function findScan(scans: ScanRecord[], q: { scanId?: string; repo?: string }): ScanRecord | undefined {
  if (q.scanId) return scans.find((s) => s.id === q.scanId);
  const pool = q.repo ? scans.filter((s) => s.repo.toLowerCase() === q.repo!.toLowerCase()) : scans;
  return [...pool].sort((a, b) => b.startedAt - a.startedAt)[0];
}

export function scanView(scan: ScanRecord | undefined, report: Report | undefined, q: { scanId?: string; repo?: string }) {
  if (!scan) {
    return {
      error: q.scanId
        ? `No scan with id ${q.scanId}.`
        : q.repo
          ? `No scan on record for ${q.repo}. Offer to run scanRepository.`
          : "No scans on record yet. Offer to run scanRepository."
    };
  }
  const base = { scanId: scan.id, repo: scan.repo, ref: scan.ref, sha: scan.sha, status: scan.status };
  if (scan.status === "queued" || scan.status === "running") {
    return { ...base, step: scan.step ?? "queued", note: "Scan still running; results will be posted when done." };
  }
  if (scan.status === "failed") return { ...base, error: scan.error };
  return { ...base, finishedAt: scan.finishedAt ? new Date(scan.finishedAt).toISOString() : undefined, report: report ? digest(report, 10) : undefined };
}

const PAGE = 20;

export function findingsPage(scan: ScanRecord | undefined, report: Report | undefined, q: FindingsQuery) {
  if (!scan) return { error: "No matching scan. Run scanRepository first." };
  if (!report) return { error: `Scan ${scan.id} is ${scan.status}; findings are available once it completes.` };
  let fs = report.findings;
  if (q.ruleId) fs = fs.filter((f) => f.ruleId === q.ruleId);
  if (q.severity) fs = fs.filter((f) => f.severity === q.severity);
  if (q.path) fs = fs.filter((f) => (f.path ?? "").startsWith(q.path!));
  const page = Math.max(1, q.page ?? 1);
  const pages = Math.max(1, Math.ceil(fs.length / PAGE));
  return {
    scanId: scan.id,
    repo: scan.repo,
    total: fs.length,
    page,
    pages,
    findings: fs.slice((page - 1) * PAGE, page * PAGE).map((f) => ({
      ruleId: f.ruleId,
      severity: f.severity,
      location: f.path ? (f.line ? `${f.path}:${f.line}` : f.path) : "(repo)",
      message: f.message,
      snippet: f.snippet,
      waived: f.waived || undefined
    }))
  };
}

export function activeWaivers(ws: Waiver[], now: number, repo?: string): Waiver[] {
  return ws.filter(
    (w) => (!w.expiresAt || Date.parse(w.expiresAt) > now) && (!repo || (w.repo ?? "").toLowerCase() === repo.toLowerCase())
  );
}

export function memoryDigest(scans: ScanRecord[], waivers: Waiver[], now: number): string {
  if (scans.length === 0 && waivers.length === 0) return "- Nothing yet: this workspace has no scans or waivers.";
  const latest = new Map<string, ScanRecord>();
  for (const s of [...scans].sort((a, b) => b.startedAt - a.startedAt)) {
    if (!latest.has(s.repo)) latest.set(s.repo, s);
  }
  const lines = [...latest.values()].slice(0, 10).map((s) => {
    const ago = humanAgo(now - (s.finishedAt ?? s.startedAt));
    if (s.status !== "complete") return `- ${s.repo}@${s.ref}: last scan ${s.status} (${ago} ago, scanId ${s.id})`;
    return `- ${s.repo}@${s.ref}: last scan ${s.pass ? "PASS" : "FAIL"}, ${s.errors ?? 0} errors, ${s.warnings ?? 0} warnings (${ago} ago, scanId ${s.id})`;
  });
  const active = activeWaivers(waivers, now);
  const soon = active.filter((w) => w.expiresAt && Date.parse(w.expiresAt) - now < 7 * 864e5).length;
  lines.push(`- Active waivers: ${active.length} (${soon} expiring within 7 days)`);
  return lines.join("\n");
}

function humanAgo(ms: number): string {
  const m = Math.max(0, Math.round(ms / 60000));
  if (m < 60) return `${m}m`;
  const h = Math.round(m / 60);
  return h < 48 ? `${h}h` : `${Math.round(h / 24)}d`;
}
