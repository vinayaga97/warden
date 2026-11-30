import { AIChatAgent, type OnChatMessageOptions } from "@cloudflare/ai-chat";
import { convertToModelMessages, createUIMessageStream, createUIMessageStreamResponse, pruneMessages, streamText, type UIMessage } from "ai";
import {
  MAX_WAIVER_DAYS,
  initialWardenState,
  type Report,
  type RuleMeta,
  type ScanDetail,
  type ScanParams,
  type ScanRecord,
  type ScanResult,
  type Waiver,
  type WardenState
} from "../shared/types";
import { getRuleCatalog } from "../workflow/analyzer";
import { userFacingError } from "../shared/errors";
import { buildTools, callOptions, createAgentModel, lastUserText, systemPrompt, type FindingsQuery, type ToolBackend } from "./brain";
import { activeWaivers, findScan, findingsPage, memoryDigest, scanView } from "./queries";

const SCHEMA_VERSION = 1;
const MAX_REPORT_BYTES = 256 * 1024;
const CACHE_TTL_MS = 24 * 3600 * 1000;

type Row = Record<string, string | number | boolean | null>;

/**
 * One Durable Object per workspace (team). It owns all durable state:
 * chat history (persisted by AIChatAgent), scans, the waiver ledger and an
 * audit log, in its embedded SQLite database.
 */
export class WardenAgent extends AIChatAgent<Env, WardenState> implements ToolBackend {
  override initialState = initialWardenState;
  override maxPersistedMessages = 200;

  private rules?: RuleMeta[];

  override async onStart() {
    this.migrate();
    this.refreshState();
  }

  // ---------------------------------------------------------------- chat

  override async onChatMessage(_onFinish: unknown, options?: OnChatMessageOptions) {
    const started = Date.now();
    // Cost guard for the public deployment: every chat turn is an LLM call.
    const [ws, global] = await Promise.all([
      this.env.CHAT_WORKSPACE_LIMITER.limit({ key: `ws:${this.name}` }),
      this.env.CHAT_GLOBAL_LIMITER.limit({ key: "global" })
    ]);
    if (!ws.success || !global.success) {
      metric("chat_rate_limited", { workspace: this.name, scope: !ws.success ? "workspace" : "global" });
      return textResponse(
        !ws.success
          ? "You're sending messages faster than this demo allows (8 per minute per workspace). Please wait a minute and try again."
          : "Warden is busy right now (the public demo has a global limit to cap model costs). Please try again in a minute."
      );
    }
    const messages = pruneMessages({
      messages: await convertToModelMessages(this.messages as UIMessage[]),
      toolCalls: "before-last-2-messages",
      reasoning: "before-last-message"
    });
    const result = streamText({
      ...callOptions({
        model: createAgentModel(this.env.AI, this.env.MODEL_ID),
        system: systemPrompt(new Date(), await this.memory()),
        messages,
        tools: buildTools(this, { lastUserText: lastUserText(messages) })
      }),
      abortSignal: options?.abortSignal,
      onEnd: ({ totalUsage, steps }) => {
        metric("chat_turn", {
          workspace: this.name,
          model: this.env.MODEL_ID,
          promptVersion: this.env.PROMPT_VERSION,
          steps: steps.length,
          toolCalls: steps.flatMap((s) => s.toolCalls.map((c) => c.toolName)),
          inputTokens: totalUsage.inputTokens,
          outputTokens: totalUsage.outputTokens,
          ms: Date.now() - started
        });
      }
    });
    return result.toUIMessageStreamResponse({
      onError: (err) => {
        metric("chat_error", { workspace: this.name, model: this.env.MODEL_ID, error: String(err).slice(0, 500) });
        return userFacingError(err);
      }
    });
  }

  // ------------------------------------------------------- tool backend

  async startScan(repo: string, ref: string) {
    const inflight = this.sql<Row>`SELECT id, status FROM scans WHERE repo = ${repo} AND ref = ${ref} AND status IN ('queued','running') LIMIT 1`;
    if (inflight[0]) {
      return { scanId: inflight[0].id, status: inflight[0].status, note: "A scan of this repo and ref is already in progress." };
    }
    const scanId = "scn_" + crypto.randomUUID().replaceAll("-", "").slice(0, 10);
    this.sql`INSERT INTO scans (id, repo, ref, status, step, started_at) VALUES (${scanId}, ${repo}, ${ref}, 'queued', 'queued', ${Date.now()})`;
    const params: ScanParams = { scanId, repo, ref, waivers: activeWaivers(this.loadWaivers(), Date.now(), repo) };
    try {
      await this.runWorkflow("SCAN_WORKFLOW", params, { id: scanId, metadata: { repo, ref } });
    } catch (err) {
      this.sql`UPDATE scans SET status = 'failed', error = ${String(err)}, finished_at = ${Date.now()} WHERE id = ${scanId}`;
      this.refreshState();
      return { scanId, status: "failed", error: "Could not start the scan workflow. Try again shortly." };
    }
    this.audit("system", "scan_started", { scanId, repo, ref });
    metric("scan_started", { workspace: this.name, scanId, repo, ref });
    this.refreshState();
    return { scanId, status: "queued", message: "Scan started. Results will be posted in this chat when it finishes." };
  }

  async getScan(q: { scanId?: string; repo?: string }) {
    const scan = findScan(this.loadScans(), q);
    return scanView(scan, scan ? this.loadReport(scan.id) : undefined, q);
  }

  async listFindings(q: FindingsQuery) {
    const scan = findScan(this.loadScans().filter((s) => s.status === "complete" || q.scanId), q);
    return findingsPage(scan, scan ? this.loadReport(scan.id) : undefined, q);
  }

  async explainRule(ruleId: string) {
    const rules = await this.ruleCatalog();
    return rules.find((r) => r.id === ruleId) ?? { error: `Unknown rule ${ruleId}. Known rules: ${rules.map((r) => r.id).join(", ")}` };
  }

  async listWaivers(repo?: string) {
    return activeWaivers(this.loadWaivers(), Date.now(), repo);
  }

  /** Only reached after a human approved the tool call in the UI (needsApproval). */
  async createWaiver(w: { repo: string; ruleId: string; path: string; reason: string; days: number }) {
    if (this.env.WAIVERS_ENABLED !== "true") return { error: "Waivers are temporarily disabled by the platform team." };
    if (w.days < 1 || w.days > MAX_WAIVER_DAYS) return { error: `Waivers must expire within ${MAX_WAIVER_DAYS} days.` };
    const rules = await this.ruleCatalog().catch(() => [] as RuleMeta[]);
    const rule = rules.find((r) => r.id === w.ruleId);
    if (rules.length && !rule) return { error: `Unknown rule ${w.ruleId}.` };
    if (rule?.waivable === false) return { error: `${w.ruleId} is not waivable under the current policy; fix the finding instead.` };
    const id = "wvr_" + crypto.randomUUID().replaceAll("-", "").slice(0, 8);
    const now = Date.now();
    const expires = now + w.days * 864e5;
    // Identity: take approvedBy from the Cloudflare Access JWT once Access fronts the app (design doc, open questions).
    const approvedBy = "workspace-member (UI approval)";
    this.sql`INSERT INTO waivers (id, repo, rule_id, path, reason, approved_by, created_at, expires_at)
             VALUES (${id}, ${w.repo}, ${w.ruleId}, ${w.path || "**"}, ${w.reason}, ${approvedBy}, ${now}, ${expires})`;
    this.audit(approvedBy, "waiver_created", { id, ...w });
    metric("waiver_created", { workspace: this.name, repo: w.repo, ruleId: w.ruleId, days: w.days });
    this.refreshState();
    return { id, status: "active", expiresAt: new Date(expires).toISOString(), note: "Applies from the next scan." };
  }

  async revokeWaiver(id: string, reason: string) {
    const row = this.sql<Row>`SELECT id FROM waivers WHERE id = ${id} AND revoked_at IS NULL`;
    if (!row[0]) return { error: `No active waiver ${id}.` };
    this.sql`UPDATE waivers SET revoked_at = ${Date.now()} WHERE id = ${id}`;
    this.audit("workspace-member (UI approval)", "waiver_revoked", { id, reason });
    this.refreshState();
    return { id, status: "revoked" };
  }

  async memory() {
    return memoryDigest(this.loadScans(), this.loadWaivers(), Date.now());
  }

  // ------------------------------------------------------- HTTP (read-only)

  /** GET .../scans/<scanId>: full report for the UI's report drawer. No LLM involved. */
  override async onRequest(request: Request): Promise<Response> {
    const m = new URL(request.url).pathname.match(/\/scans\/(scn_[A-Za-z0-9]+)$/);
    if (request.method === "GET" && m?.[1]) {
      const scan = this.loadScans().find((s) => s.id === m[1]);
      if (!scan) return Response.json({ error: "scan not found" }, { status: 404 });
      const rules = await this.ruleCatalog().catch(() => [] as RuleMeta[]);
      const detail: ScanDetail = { scan, report: this.loadReport(scan.id), rules };
      return Response.json(detail, { headers: { "cache-control": "no-store" } });
    }
    return super.onRequest(request);
  }

  // ------------------------------------------- workflow callbacks + RPC

  /** RPC from ScanWorkflow: idempotency cache keyed by (repo, sha, policy, waivers). */
  async cachedScanJson(cacheKey: string): Promise<string | null> {
    const row = this.sql<Row>`SELECT result_json, created_at FROM scan_cache WHERE cache_key = ${cacheKey}`;
    if (!row[0] || Date.now() - Number(row[0].created_at) > CACHE_TTL_MS) return null;
    return String(row[0].result_json);
  }

  async storeCachedScan(cacheKey: string, json: string) {
    if (json.length > MAX_REPORT_BYTES) return;
    this.sql`INSERT OR REPLACE INTO scan_cache (cache_key, result_json, created_at) VALUES (${cacheKey}, ${json}, ${Date.now()})`;
    this.sql`DELETE FROM scan_cache WHERE created_at < ${Date.now() - CACHE_TTL_MS}`;
  }

  override async onWorkflowProgress(_workflow: string, workflowId: string, progress: unknown) {
    const p = progress as { step?: string };
    this.sql`UPDATE scans SET status = 'running', step = ${p.step ?? "running"} WHERE id = ${workflowId} AND status IN ('queued','running')`;
    this.refreshState();
  }

  override async onWorkflowComplete(_workflow: string, workflowId: string, result?: unknown) {
    const r = result as ScanResult;
    const s = r.report.summary;
    let reportJson = JSON.stringify(r.report);
    if (reportJson.length > MAX_REPORT_BYTES) {
      // Keep the most important findings; the summary counts stay exact.
      const trimmed: Report = { ...r.report, findings: r.report.findings.slice(0, 200) };
      reportJson = JSON.stringify(trimmed);
    }
    const finished = Date.now();
    this.sql`UPDATE scans SET status = 'complete', step = 'done', sha = ${r.sha}, finished_at = ${finished},
             errors = ${s.errors}, warnings = ${s.warnings}, infos = ${s.infos}, waived = ${s.waived},
             pass = ${r.report.pass ? 1 : 0}, summary = ${r.summary}, summary_source = ${r.summarySource},
             report_json = ${reportJson} WHERE id = ${workflowId}`;
    const startedRow = this.sql<Row>`SELECT started_at FROM scans WHERE id = ${workflowId}`;
    metric("scan_complete", {
      workspace: this.name,
      scanId: workflowId,
      repo: r.repo,
      pass: r.report.pass,
      errors: s.errors,
      warnings: s.warnings,
      waived: s.waived,
      summarySource: r.summarySource,
      e2eMs: finished - Number(startedRow[0]?.started_at ?? finished),
      timings: r.timings
    });
    await this.postAssistantMessage(
      `${r.summary}\n\n_Scan ${workflowId} · ${r.report.filesScanned} files · policy ${r.report.policy}@v${r.report.policyVersion}. Ask me to list findings, explain a rule, or propose a fix._`
    );
    this.refreshState();
  }

  override async onWorkflowError(_workflow: string, workflowId: string, error: string) {
    this.sql`UPDATE scans SET status = 'failed', step = 'failed', error = ${error}, finished_at = ${Date.now()} WHERE id = ${workflowId}`;
    const row = this.sql<Row>`SELECT repo, ref FROM scans WHERE id = ${workflowId}`;
    metric("scan_failed", { workspace: this.name, scanId: workflowId, error });
    await this.postAssistantMessage(`Scan ${workflowId} of ${row[0]?.repo ?? "the repository"}@${row[0]?.ref ?? ""} failed: ${error}`);
    this.refreshState();
  }

  // ------------------------------------------------------------ internals

  /** Append to chat history and broadcast, without triggering another LLM turn. */
  private async postAssistantMessage(text: string) {
    const msg: UIMessage = { id: "msg_" + crypto.randomUUID(), role: "assistant", parts: [{ type: "text", text }] };
    await this.persistMessages([...(this.messages as UIMessage[]), msg]);
  }

  private async ruleCatalog(): Promise<RuleMeta[]> {
    if (this.rules) return this.rules;
    const cached = this.sql<Row>`SELECT value FROM kv WHERE key = 'rules'`;
    if (cached[0]) return (this.rules = JSON.parse(String(cached[0].value)) as RuleMeta[]);
    const cat = await getRuleCatalog(this.env);
    this.rules = cat.rules.map(({ id, title, category, defaultSeverity, rationale, remediation, waivable }) => ({
      id, title, category, defaultSeverity, rationale, remediation, waivable
    }));
    this.sql`INSERT OR REPLACE INTO kv (key, value) VALUES ('rules', ${JSON.stringify(this.rules)})`;
    return this.rules;
  }

  private loadScans(): ScanRecord[] {
    return this.sql<Row>`SELECT id, repo, ref, sha, status, step, started_at, finished_at, errors, warnings, infos, waived, pass, summary, summary_source, error
                         FROM scans ORDER BY started_at DESC LIMIT 200`.map(toScan);
  }

  private loadReport(scanId: string): Report | undefined {
    const row = this.sql<Row>`SELECT report_json FROM scans WHERE id = ${scanId}`;
    return row[0]?.report_json ? (JSON.parse(String(row[0].report_json)) as Report) : undefined;
  }

  private loadWaivers(): Waiver[] {
    return this.sql<Row>`SELECT id, repo, rule_id, path, reason, approved_by, created_at, expires_at FROM waivers WHERE revoked_at IS NULL`.map(
      (r) => ({
        id: String(r.id),
        repo: String(r.repo),
        ruleId: String(r.rule_id),
        path: String(r.path),
        reason: String(r.reason),
        approvedBy: String(r.approved_by),
        createdAt: new Date(Number(r.created_at)).toISOString(),
        expiresAt: r.expires_at ? new Date(Number(r.expires_at)).toISOString() : undefined
      })
    );
  }

  private refreshState() {
    const scans = this.loadScans();
    const now = Date.now();
    const active = activeWaivers(this.loadWaivers(), now);
    this.setState({
      activeScans: scans.filter((s) => s.status === "queued" || s.status === "running"),
      recentScans: scans.filter((s) => s.status === "complete" || s.status === "failed").slice(0, 8),
      waivers: {
        active: active.length,
        expiringIn7d: active.filter((w) => w.expiresAt && Date.parse(w.expiresAt) - now < 7 * 864e5).length,
        list: [...active].sort((a, b) => Date.parse(a.expiresAt ?? "") - Date.parse(b.expiresAt ?? "")).slice(0, 20)
      }
    });
  }

  private audit(actor: string, action: string, detail: unknown) {
    this.sql`INSERT INTO audit (ts, actor, action, detail) VALUES (${Date.now()}, ${actor}, ${action}, ${JSON.stringify(detail)})`;
  }

  /** Forward-only, additive migrations (see Release plan: schema changes). */
  private migrate() {
    this.sql`CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT)`;
    const v = Number(this.sql<Row>`SELECT value FROM kv WHERE key = 'schema_version'`[0]?.value ?? 0);
    if (v < 1) {
      this.sql`CREATE TABLE IF NOT EXISTS scans (
        id TEXT PRIMARY KEY, repo TEXT NOT NULL, ref TEXT NOT NULL, sha TEXT, status TEXT NOT NULL, step TEXT,
        started_at INTEGER NOT NULL, finished_at INTEGER, errors INTEGER, warnings INTEGER, infos INTEGER, waived INTEGER,
        pass INTEGER, summary TEXT, summary_source TEXT, report_json TEXT, error TEXT)`;
      this.sql`CREATE INDEX IF NOT EXISTS scans_repo ON scans (repo, started_at)`;
      this.sql`CREATE TABLE IF NOT EXISTS waivers (
        id TEXT PRIMARY KEY, repo TEXT NOT NULL, rule_id TEXT NOT NULL, path TEXT NOT NULL, reason TEXT NOT NULL,
        approved_by TEXT, created_at INTEGER NOT NULL, expires_at INTEGER, revoked_at INTEGER)`;
      this.sql`CREATE TABLE IF NOT EXISTS audit (ts INTEGER NOT NULL, actor TEXT, action TEXT NOT NULL, detail TEXT)`;
      this.sql`CREATE TABLE IF NOT EXISTS scan_cache (cache_key TEXT PRIMARY KEY, result_json TEXT NOT NULL, created_at INTEGER NOT NULL)`;
    }
    if (v < SCHEMA_VERSION) {
      this.sql`INSERT OR REPLACE INTO kv (key, value) VALUES ('schema_version', ${String(SCHEMA_VERSION)})`;
    }
  }
}

function toScan(r: Row): ScanRecord {
  const num = (v: unknown) => (v === null || v === undefined ? undefined : Number(v));
  return {
    id: String(r.id),
    repo: String(r.repo),
    ref: String(r.ref),
    sha: r.sha ? String(r.sha) : undefined,
    status: String(r.status) as ScanRecord["status"],
    step: r.step ? String(r.step) : undefined,
    startedAt: Number(r.started_at),
    finishedAt: num(r.finished_at),
    errors: num(r.errors),
    warnings: num(r.warnings),
    infos: num(r.infos),
    waived: num(r.waived),
    pass: r.pass === null || r.pass === undefined ? undefined : Number(r.pass) === 1,
    summary: r.summary ? String(r.summary) : undefined,
    summarySource: r.summary_source ? (String(r.summary_source) as "llm" | "template") : undefined,
    error: r.error ? String(r.error) : undefined
  };
}

/** A plain assistant message, streamed in the normal chat format (no LLM call). */
function textResponse(text: string): Response {
  const stream = createUIMessageStream({
    execute: ({ writer }) => {
      const id = crypto.randomUUID();
      writer.write({ type: "text-start", id });
      writer.write({ type: "text-delta", id, delta: text });
      writer.write({ type: "text-end", id });
    }
  });
  return createUIMessageStreamResponse({ stream });
}

/** One structured event per line: queryable in Workers Logs, shippable to Analytics Engine. */
export function metric(event: string, fields: Record<string, unknown>) {
  console.log(JSON.stringify({ event, ts: new Date().toISOString(), ...fields }));
}
