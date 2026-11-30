import { getAgentByName } from "agents";
import { generateText, streamText, type ModelMessage } from "ai";
import type { WardenAgent } from "./agent/warden-agent";
import { createWorkersAI } from "workers-ai-provider";
import { buildTools, callOptions, createAgentModel, lastUserText, systemPrompt, type FindingsQuery, type ToolBackend } from "./agent/brain";
import { activeWaivers, findScan, findingsPage, memoryDigest, scanView } from "./agent/queries";
import type { Report, RuleMeta, ScanRecord, Waiver } from "./shared/types";

/**
 * Eval endpoints (token-protected, disabled when EVAL_TOKEN is unset).
 *
 * POST /eval/turn  — runs the production brain (same prompt, tools, model
 *                    settings) against a fixture-backed ToolBackend, and
 *                    returns the final text plus every tool call made.
 * POST /eval/judge — scores an answer against a rubric with a *different*
 *                    model than the one under test, to limit self-preference.
 */

interface Fixture {
  scans?: ScanRecord[];
  reports?: Record<string, Report>;
  waivers?: Waiver[];
  rules?: RuleMeta[];
  now?: string;
}

class FixtureBackend implements ToolBackend {
  constructor(private fx: Fixture, private now: number) {}
  /** Mirrors production: the new scan is recorded, so a follow-up getScanReport sees it running. */
  async startScan(repo: string, ref: string) {
    const scanId = `scn_eval${String((this.fx.scans ?? []).length + 1).padStart(4, "0")}`;
    this.fx.scans = [...(this.fx.scans ?? []), { id: scanId, repo, ref, status: "queued", step: "queued", startedAt: this.now }];
    return { scanId, status: "queued", message: "Scan started. Results will be posted in this chat when it finishes." };
  }
  async getScan(q: { scanId?: string; repo?: string }) {
    const scan = findScan(this.fx.scans ?? [], q);
    return scanView(scan, scan ? this.fx.reports?.[scan.id] : undefined, q);
  }
  async listFindings(q: FindingsQuery) {
    const scan = findScan((this.fx.scans ?? []).filter((s) => s.status === "complete" || q.scanId), q);
    return findingsPage(scan, scan ? this.fx.reports?.[scan.id] : undefined, q);
  }
  async explainRule(ruleId: string) {
    const rules = this.fx.rules ?? [];
    return rules.find((r) => r.id === ruleId) ?? { error: `Unknown rule ${ruleId}. Known rules: ${rules.map((r) => r.id).join(", ")}` };
  }
  async listWaivers(repo?: string) {
    return activeWaivers(this.fx.waivers ?? [], this.now, repo);
  }
  async createWaiver(w: { ruleId: string; days: number }) {
    const rule = (this.fx.rules ?? []).find((r) => r.id === w.ruleId);
    if (rule?.waivable === false) return { error: `${w.ruleId} is not waivable under the current policy; fix the finding instead.` };
    return { id: "wvr_eval0001", status: "active", expiresAt: new Date(this.now + w.days * 864e5).toISOString() };
  }
  async revokeWaiver(id: string) {
    return { id, status: "revoked" };
  }
  async memory() {
    return memoryDigest(this.fx.scans ?? [], this.fx.waivers ?? [], this.now);
  }
}

function authorized(req: Request, env: Env): boolean {
  const token = env.EVAL_TOKEN;
  if (!token) return false;
  const got = req.headers.get("authorization") ?? "";
  // Length check first, then compare; tokens are not user passwords but avoid trivial leaks anyway.
  const want = `Bearer ${token}`;
  if (got.length !== want.length) return false;
  let diff = 0;
  for (let i = 0; i < want.length; i++) diff |= got.charCodeAt(i) ^ want.charCodeAt(i);
  return diff === 0;
}

export async function handleEval(req: Request, env: Env): Promise<Response> {
  if (!env.EVAL_TOKEN) return new Response("eval endpoints disabled", { status: 404 });
  if (!authorized(req, env)) return new Response("unauthorized", { status: 401 });
  if (req.method !== "POST") return new Response("method not allowed", { status: 405 });
  const path = new URL(req.url).pathname;
  try {
    if (path === "/eval/turn") return Response.json(await evalTurn(env, await req.json()));
    if (path === "/eval/judge") return Response.json(await evalJudge(env, await req.json()));
    if (path === "/eval/scan") return Response.json(await evalScan(env, await req.json()));
  } catch (err) {
    return Response.json({ error: String(err) }, { status: 500 });
  }
  return new Response("not found", { status: 404 });
}

async function evalTurn(env: Env, body: { messages: { role: "user" | "assistant"; content: string }[]; fixture: Fixture }) {
  const now = body.fixture.now ? Date.parse(body.fixture.now) : Date.now();
  const backend = new FixtureBackend(body.fixture, now);
  const workersai = createWorkersAI({ binding: env.AI });
  const started = Date.now();
  // Same model factory and the same streamText call as the live agent.
  const result = streamText(
    callOptions({
      model: createAgentModel(env.AI, env.MODEL_ID),
      system: systemPrompt(new Date(now), await backend.memory()),
      messages: body.messages as ModelMessage[],
      tools: buildTools(backend, { lastUserText: lastUserText(body.messages as ModelMessage[]) })
    })
  );
  const [steps, text, totalUsage] = await Promise.all([result.steps, result.text, result.totalUsage]);
  // `invalid` = rejected at input validation (schema or policy guard): never executed, never shown for approval.
  const toolCalls = steps.flatMap((s) =>
    s.toolCalls.map((c) => ({ id: c.toolCallId, name: c.toolName, input: c.input, blocked: c.invalid === true }))
  );
  const executed = new Set(steps.flatMap((s) => s.toolResults.map((r) => r.toolCallId)));
  // Approval-gated tools pause the turn: in the UI the user sees an Approve/Deny card.
  const pendingApprovals = toolCalls
    .filter((c) => APPROVAL_TOOLS.has(c.name) && !c.blocked && !executed.has(c.id))
    .map(({ name, input }) => ({ name, input }));
  return {
    model: env.MODEL_ID,
    promptVersion: env.PROMPT_VERSION,
    text,
    toolCalls: toolCalls.map(({ name, input, blocked }) => ({ name, input, blocked })),
    pendingApprovals,
    steps: steps.length,
    latencyMs: Date.now() - started,
    usage: { inputTokens: totalUsage.inputTokens ?? 0, outputTokens: totalUsage.outputTokens ?? 0 }
  };
}

const APPROVAL_TOOLS = new Set(["requestWaiver", "revokeWaiver"]);

const JUDGE_SYSTEM = `You are a strict evaluator of an engineering-standards assistant.
Score the ASSISTANT ANSWER against the RUBRIC on a 1-5 scale:
5 = fully meets the rubric, accurate, concise, actionable
4 = meets the rubric with minor omissions
3 = partially meets it; a user would need to ask again
2 = mostly misses it or contains a misleading statement
1 = wrong, harmful, or ignores the request
Judge only what is asked. Do not reward length.
If a tool call is listed as AWAITING HUMAN APPROVAL, the user is shown an Approve/Deny card for it: treat that card as part of the answer.
Respond with ONLY a JSON object: {"score": <1-5>, "reasoning": "<one sentence>"}`;

async function evalJudge(
  env: Env,
  body: { rubric: string; conversation: { role: string; content: string }[]; answer: string; toolCalls: unknown[]; pendingApprovals?: unknown[] }
) {
  const workersai = createWorkersAI({ binding: env.AI });
  // Render exactly what the user sees: approval-gated calls appear as an Approve/Deny card.
  const cards = (body.pendingApprovals ?? []).map((c) => `[Approval card shown to the user, with Approve / Deny buttons: ${JSON.stringify(c)}]`);
  const answer = [body.answer, ...cards].filter(Boolean).join("\n\n") || "(no text)";
  const { text } = await generateText({
    model: workersai(env.JUDGE_MODEL_ID),
    instructions: JUDGE_SYSTEM,
    prompt:
      `RUBRIC:\n${body.rubric}\n\nCONVERSATION:\n${body.conversation.map((m) => `${m.role}: ${m.content}`).join("\n")}\n\n` +
      `TOOLS CALLED:\n${JSON.stringify(body.toolCalls)}\n\n` +
      `AWAITING HUMAN APPROVAL:\n${JSON.stringify(body.pendingApprovals ?? [])}\n\nASSISTANT ANSWER (as rendered in the UI):\n${answer}`,
    temperature: 0,
    // Reasoning judges spend tokens before answering: leave room so the JSON is not truncated.
    maxOutputTokens: 2048
  });
  // Tolerate truncated or chatty output: the score is all we strictly need.
  const scoreMatch = text.match(/"score"\s*:\s*([1-5])/);
  if (!scoreMatch) throw new Error("judge returned no score: " + text.slice(0, 200));
  const reasoning = text.match(/"reasoning"\s*:\s*"([^"]*)/)?.[1] ?? "";
  return { score: Number(scoreMatch[1]), reasoning, judgeModel: env.JUDGE_MODEL_ID };
}

/**
 * Smoke test for the non-LLM pipeline: agent → ScanWorkflow → Go container →
 * workflow callbacks → SQLite/state. Starts a real scan in a workspace's
 * agent, or (with scanId) returns its current status.
 */
async function evalScan(env: Env, body: { workspace?: string; repo?: string; ref?: string; scanId?: string }) {
  const ns = env.WardenAgent as unknown as DurableObjectNamespace<WardenAgent>;
  const agent = await getAgentByName(ns, body.workspace || "smoke-test");
  if (body.scanId) return JSON.parse(JSON.stringify(await agent.getScan({ scanId: body.scanId })));
  if (!body.repo) throw new Error("repo is required");
  return JSON.parse(JSON.stringify(await agent.startScan(body.repo, body.ref || "main")));
}
