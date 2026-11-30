import { AgentWorkflow, type AgentWorkflowEvent, type AgentWorkflowStep } from "agents/workflows";
import { NonRetryableError } from "cloudflare:workflows";
import { createWorkersAI } from "workers-ai-provider";
import { generateText } from "ai";
import type { WardenAgent } from "../agent/warden-agent";
import { toAnalyzerWaiver, type Report, type ScanParams, type ScanResult } from "../shared/types";
import { AnalyzerError, analyzerJSON, getRuleCatalog } from "./analyzer";
import { SUMMARY_SYSTEM, checkGrounding, digest, templateSummary } from "./summary";

/**
 * Durable scan pipeline. Each step's result is persisted by Workflows, so a
 * retry or a redeploy resumes at the failed step instead of starting over.
 *
 * Step names are part of the durable contract: never rename or reorder steps
 * of a released version — ship a new class instead (see Release plan).
 */
export class ScanWorkflow extends AgentWorkflow<WardenAgent, ScanParams> {
  override async run(event: AgentWorkflowEvent<ScanParams>, step: AgentWorkflowStep) {
    const { scanId, repo, ref, waivers } = event.payload;
    const timings: Record<string, number> = {};
    const timed = async <T>(name: string, fn: () => Promise<T>): Promise<T> => {
      const t0 = Date.now();
      try {
        return await fn();
      } finally {
        timings[name] = Date.now() - t0;
      }
    };
    const log = (fields: Record<string, unknown>) => console.log(JSON.stringify({ scanId, repo, ref, ...fields }));

    // 1. Pin the ref to a commit SHA so the scan is reproducible and cacheable.
    await this.reportProgress({ step: "resolve-ref", status: "running", message: "Resolving ref to a commit" });
    const sha = await timed("resolve-ref", () =>
      step.do("resolve-ref", { retries: { limit: 3, delay: "2 seconds", backoff: "exponential" }, timeout: "30 seconds" }, () =>
        resolveSha(this.env, repo, ref)
      )
    );

    // 2. Learn the analyzer's policy version (also warms a cold container in a small, retriable step).
    await this.reportProgress({ step: "warm-analyzer", status: "running", message: "Starting the analyzer" });
    const policyVersion = await timed("warm-analyzer", () =>
      step.do("policy-version", { retries: { limit: 5, delay: "3 seconds", backoff: "exponential" }, timeout: "90 seconds" }, async () => {
        const cat = await getRuleCatalog(this.env);
        return cat.policyVersion;
      })
    );

    // 3. Idempotency: same (repo, sha, policy, waivers) within 24h returns the cached result.
    const cacheKey = `${repo}@${sha}#p${policyVersion}#w${await hashWaivers(waivers)}`;
    // RPC payloads cross as JSON strings: plain data, no stub/Disposable wrappers.
    const cachedJson = await step.do("cache-lookup", async () => (await this.agent.cachedScanJson(cacheKey)) ?? "");
    const cached = cachedJson ? (JSON.parse(cachedJson) as ScanResult) : null;
    if (cached) {
      log({ event: "scan_cache_hit", cacheKey });
      await step.reportComplete<ScanResult>({ ...cached, scanId, ref });
      return;
    }

    // 4. Analyze in the Go container.
    await this.reportProgress({ step: "analyze", status: "running", message: "Analyzing repository" });
    const report = await timed("analyze", () =>
      step.do("analyze", { retries: { limit: 3, delay: "5 seconds", backoff: "exponential" }, timeout: "3 minutes" }, async () => {
        try {
          return await analyzerJSON<Report>(
            this.env,
            "/v1/scans",
            { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ repo, ref: sha, waivers: waivers.map(toAnalyzerWaiver) }) },
            scanId
          );
        } catch (err) {
          if (err instanceof AnalyzerError && !err.retryable) throw new NonRetryableError(`${err.code}: ${err.message}`);
          throw err;
        }
      })
    );

    // 5. Grounded LLM summary with a deterministic fallback; never fails the scan.
    await this.reportProgress({ step: "summarize", status: "running", message: "Summarizing findings" });
    const { summary, summarySource } = await timed("summarize", () =>
      step.do("summarize", { retries: { limit: 1, delay: "2 seconds" }, timeout: "60 seconds" }, () => this.summarize(report, scanId))
    );

    const result: ScanResult = { scanId, repo, ref, sha, report: { ...report, ref: sha }, summary, summarySource, timings };
    log({
      event: "scan_complete",
      sha,
      pass: report.pass,
      errors: report.summary.errors,
      warnings: report.summary.warnings,
      waived: report.summary.waived,
      files: report.filesScanned,
      summarySource,
      timings
    });
    await step.do("store-cache", async () => {
      await this.agent.storeCachedScan(cacheKey, JSON.stringify(result));
      return true;
    });
    await step.reportComplete(result);
  }

  private async summarize(report: Report, scanId: string): Promise<{ summary: string; summarySource: "llm" | "template" }> {
    const fallback = { summary: templateSummary(report), summarySource: "template" as const };
    if (this.env.LLM_SUMMARY_ENABLED !== "true") return fallback;
    try {
      const workersai = createWorkersAI({ binding: this.env.AI });
      const { text } = await generateText({
        model: workersai(this.env.MODEL_ID),
        instructions: SUMMARY_SYSTEM,
        prompt: "Scan report (JSON):\n" + JSON.stringify(digest(report, 20)),
        temperature: 0.1,
        maxOutputTokens: 400
      });
      const g = checkGrounding(text, report, report.rulesRun);
      console.log(JSON.stringify({ event: "summary_grounding", scanId, grounded: g.grounded, unknownRules: g.unknownRules, unknownPaths: g.unknownPaths }));
      if (!g.grounded || text.trim().length === 0) return fallback;
      const verdict = report.pass ? "PASS" : "FAIL";
      return { summary: `**${report.repo}@${report.ref.slice(0, 12)}: ${verdict}**\n\n${text.trim()}`, summarySource: "llm" };
    } catch (err) {
      console.error(JSON.stringify({ event: "summary_llm_error", scanId, error: String(err) }));
      return fallback;
    }
  }
}

async function resolveSha(env: Env, repo: string, ref: string): Promise<string> {
  if (/^[0-9a-f]{40}$/i.test(ref)) return ref.toLowerCase();
  const res = await fetch(`https://api.github.com/repos/${repo}/commits/${encodeURIComponent(ref)}`, {
    headers: {
      accept: "application/vnd.github.sha",
      "user-agent": "warden-agent",
      "x-github-api-version": "2022-11-28",
      ...(env.GITHUB_TOKEN ? { authorization: `Bearer ${env.GITHUB_TOKEN}` } : {})
    },
    signal: AbortSignal.timeout(15_000)
  });
  if (res.status === 404 || res.status === 422) {
    throw new NonRetryableError(`Repository ${repo} or ref "${ref}" not found (private repos need a GITHUB_TOKEN with read access).`);
  }
  if (!res.ok) throw new Error(`GitHub returned ${res.status} resolving ${repo}@${ref}`);
  const sha = (await res.text()).trim();
  if (!/^[0-9a-f]{40}$/i.test(sha)) throw new Error(`Unexpected SHA response for ${repo}@${ref}`);
  return sha;
}

async function hashWaivers(ws: ScanParams["waivers"]): Promise<string> {
  const canonical = JSON.stringify(
    [...ws].map((w) => [w.ruleId, w.path, w.expiresAt ?? ""]).sort((a, b) => a.join().localeCompare(b.join()))
  );
  const buf = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(canonical));
  return [...new Uint8Array(buf)].slice(0, 6).map((b) => b.toString(16).padStart(2, "0")).join("");
}
