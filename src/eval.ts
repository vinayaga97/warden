import { generateText, type ModelMessage } from "ai";
import { createWorkersAI } from "workers-ai-provider";
import { buildTools, callOptions, systemPrompt, type FindingsQuery, type ToolBackend } from "./agent/brain";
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
  async startScan(_repo: string, _ref: string) {
    return { scanId: "scn_eval0001", status: "queued", message: "Scan started. Results will be posted in this chat when it finishes." };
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
  async createWaiver(w: { days: number }) {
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
  const result = await generateText(
    callOptions({
      model: workersai(env.MODEL_ID),
      system: systemPrompt(new Date(now), await backend.memory()),
      messages: body.messages as ModelMessage[],
      tools: buildTools(backend)
    })
  );
  return {
    model: env.MODEL_ID,
    promptVersion: env.PROMPT_VERSION,
    text: result.text,
    toolCalls: result.steps.flatMap((s) => s.toolCalls.map((c) => ({ name: c.toolName, input: c.input }))),
    latencyMs: Date.now() - started,
    usage: { inputTokens: result.totalUsage.inputTokens ?? 0, outputTokens: result.totalUsage.outputTokens ?? 0 }
  };
}

const JUDGE_SYSTEM = `You are a strict evaluator of an engineering-standards assistant.
Score the ASSISTANT ANSWER against the RUBRIC on a 1-5 scale:
5 = fully meets the rubric, accurate, concise, actionable
4 = meets the rubric with minor omissions
3 = partially meets it; a user would need to ask again
2 = mostly misses it or contains a misleading statement
1 = wrong, harmful, or ignores the request
Judge only what is asked. Do not reward length.
Respond with ONLY a JSON object: {"score": <1-5>, "reasoning": "<one sentence>"}`;

async function evalJudge(
  env: Env,
  body: { rubric: string; conversation: { role: string; content: string }[]; answer: string; toolCalls: unknown[] }
) {
  const workersai = createWorkersAI({ binding: env.AI });
  const { text } = await generateText({
    model: workersai(env.JUDGE_MODEL_ID),
    instructions: JUDGE_SYSTEM,
    prompt:
      `RUBRIC:\n${body.rubric}\n\nCONVERSATION:\n${body.conversation.map((m) => `${m.role}: ${m.content}`).join("\n")}\n\n` +
      `TOOLS CALLED:\n${JSON.stringify(body.toolCalls)}\n\nASSISTANT ANSWER:\n${body.answer}`,
    temperature: 0,
    maxOutputTokens: 300
  });
  const m = text.match(/\{[\s\S]*\}/);
  if (!m) throw new Error("judge returned no JSON: " + text.slice(0, 200));
  const parsed = JSON.parse(m[0]) as { score: number; reasoning: string };
  const score = Math.min(5, Math.max(1, Number(parsed.score)));
  return { score, reasoning: parsed.reasoning, judgeModel: env.JUDGE_MODEL_ID };
}
