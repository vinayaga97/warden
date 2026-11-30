import type { Severity } from "../../shared/types";

export function relTime(ms: number | string | undefined, now = Date.now()): string {
  if (ms === undefined) return "";
  const t = typeof ms === "string" ? Date.parse(ms) : ms;
  const d = now - t;
  const abs = Math.abs(d);
  const fmt = (n: number, u: string) => `${n}${u}`;
  let s: string;
  if (abs < 45_000) s = "just now";
  else if (abs < 3_600_000) s = fmt(Math.round(abs / 60_000), "m");
  else if (abs < 86_400_000) s = fmt(Math.round(abs / 3_600_000), "h");
  else s = fmt(Math.round(abs / 86_400_000), "d");
  if (s === "just now") return s;
  return d >= 0 ? `${s} ago` : `in ${s}`;
}

export function daysUntil(iso: string | undefined, now = Date.now()): number | undefined {
  if (!iso) return undefined;
  return Math.ceil((Date.parse(iso) - now) / 864e5);
}

export function shortDate(iso: string | undefined): string {
  if (!iso) return "never";
  return new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
}

export const SEVERITY_LABEL: Record<Severity, string> = { error: "Error", warning: "Warning", info: "Info" };

export const SCAN_STEPS: { key: string; label: string }[] = [
  { key: "queued", label: "Queued" },
  { key: "resolve-ref", label: "Resolving commit" },
  { key: "warm-analyzer", label: "Starting analyzer" },
  { key: "analyze", label: "Analyzing" },
  { key: "summarize", label: "Summarizing" }
];

export function stepIndex(step: string | undefined): number {
  const i = SCAN_STEPS.findIndex((s) => s.key === step);
  return i < 0 ? 0 : i;
}

type Input = Record<string, unknown>;
const str = (v: unknown) => (typeof v === "string" ? v : v === undefined ? "" : JSON.stringify(v));

/** Human labels for tool activity: what the agent did, not how it called it. */
export function toolLabel(name: string, input: Input, done: boolean): string {
  const repo = str(input.repo);
  switch (name) {
    case "scanRepository":
      return done ? `Started a scan of ${repo}@${str(input.ref) || "main"}` : `Starting a scan of ${repo}…`;
    case "getScanReport":
      return done ? `Read the ${repo ? repo + " " : ""}scan report` : "Reading the scan report…";
    case "listFindings": {
      const f = [input.severity && `${str(input.severity)}s`, input.ruleId && str(input.ruleId), input.path && `under ${str(input.path)}`]
        .filter(Boolean)
        .join(", ");
      return done ? `Listed findings${f ? ` (${f})` : ""}` : "Listing findings…";
    }
    case "explainRule":
      return done ? `Looked up rule ${str(input.ruleId)}` : `Looking up ${str(input.ruleId)}…`;
    case "listWaivers":
      return done ? "Checked active waivers" : "Checking waivers…";
    case "requestWaiver":
      return done ? `Waiver for ${str(input.ruleId)} created` : "Preparing a waiver…";
    case "revokeWaiver":
      return done ? `Waiver ${str(input.waiverId)} revoked` : "Preparing to revoke…";
    default:
      return name;
  }
}

/** Tool input should be an object; tolerate a JSON string (or garbage) without mangling it. */
export function toolInput(raw: unknown): Input {
  if (raw && typeof raw === "object" && !Array.isArray(raw)) return raw as Input;
  if (typeof raw === "string") {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object") return parsed as Input;
    } catch {
      /* fall through */
    }
    return { input: raw.length > 80 ? raw.slice(0, 80) + "…" : raw };
  }
  return {};
}
