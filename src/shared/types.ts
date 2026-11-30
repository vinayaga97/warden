// Mirrors the Go analyzer's JSON contract (analyzer/internal/engine, server).
// The HTTP boundary is the only coupling between the two runtimes, so keep
// these in lockstep with the Go structs.

export type Severity = "error" | "warning" | "info";

export interface Finding {
  ruleId: string;
  severity: Severity;
  path?: string;
  line?: number;
  message: string;
  snippet?: string;
  waived?: boolean;
  waiverReason?: string;
}

export interface Report {
  repo: string;
  ref: string;
  policy: string;
  policyVersion: number;
  rulesRun: string[];
  filesScanned: number;
  filesSkipped: number;
  bytesScanned: number;
  durationMs: number;
  pass: boolean;
  summary: {
    errors: number;
    warnings: number;
    infos: number;
    waived: number;
    byRule: Record<string, number>;
  };
  findings: Finding[];
  truncated?: Record<string, number>;
  ruleErrors?: { ruleId: string; error: string }[];
  expiredWaivers?: Waiver[];
}

export interface RuleMeta {
  id: string;
  title: string;
  category: string;
  defaultSeverity: Severity;
  rationale: string;
  remediation: string;
  /** false = exceptions are never accepted (policy-as-code `waivable: false`). */
  waivable?: boolean;
}

export interface Waiver {
  id: string;
  repo?: string;
  ruleId: string;
  path: string;
  reason: string;
  approvedBy?: string;
  expiresAt?: string; // ISO
  createdAt?: string;
}

/** Exactly the Go analyzer's policy.Waiver JSON (strictly decoded: unknown fields are rejected). */
export interface AnalyzerWaiver {
  id: string;
  ruleId: string;
  path: string;
  reason: string;
  approvedBy?: string;
  expiresAt?: string;
}

export const toAnalyzerWaiver = (w: Waiver): AnalyzerWaiver => ({
  id: w.id,
  ruleId: w.ruleId,
  path: w.path,
  reason: w.reason,
  approvedBy: w.approvedBy,
  expiresAt: w.expiresAt
});

export type ScanStatus = "queued" | "running" | "complete" | "failed";

export interface ScanRecord {
  id: string;
  repo: string;
  ref: string;
  sha?: string;
  status: ScanStatus;
  step?: string;
  startedAt: number;
  finishedAt?: number;
  errors?: number;
  warnings?: number;
  infos?: number;
  waived?: number;
  pass?: boolean;
  summary?: string;
  summarySource?: "llm" | "template";
  error?: string;
}

/** State synced live to every connected browser via the Agents SDK. */
export interface WardenState {
  activeScans: ScanRecord[];
  recentScans: ScanRecord[];
  waivers: { active: number; expiringIn7d: number; list?: Waiver[] };
}

export const initialWardenState: WardenState = {
  activeScans: [],
  recentScans: [],
  waivers: { active: 0, expiringIn7d: 0 }
};

/** Workflow input (plus the internal fields AgentWorkflow injects). */
export interface ScanParams {
  scanId: string;
  repo: string;
  ref: string;
  waivers: Waiver[];
}

/** What the workflow reports back to the agent on completion. */
/** GET /agents/warden-agent/<workspace>/scans/<scanId> (read-only, for the report drawer). */
export interface ScanDetail {
  scan: ScanRecord;
  report?: Report;
  rules: RuleMeta[];
}

export interface ScanResult {
  scanId: string;
  repo: string;
  ref: string;
  sha: string;
  report: Report;
  summary: string;
  summarySource: "llm" | "template";
  timings: Record<string, number>;
}

export const MAX_WAIVER_DAYS = 90;
