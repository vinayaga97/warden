import { Container, getRandom } from "@cloudflare/containers";
import type { RuleMeta } from "../shared/types";

/**
 * The Go analyzer, running in Cloudflare Containers. It is stateless, so we
 * spread load across a small pool with getRandom; each instance also applies
 * its own admission control (503 + Retry-After when at capacity).
 */
export class Analyzer extends Container<Env> {
  override defaultPort = 8080;
  override sleepAfter = "10m"; // keep warm between bursts of scans; sleeps when idle

  // Field initializers run after super(), so this.env is available here.
  override envVars = {
    GITHUB_TOKEN: this.env.GITHUB_TOKEN ?? "",
    MAX_CONCURRENT_SCANS: "4"
  };

  override onError(error: unknown) {
    console.error(JSON.stringify({ event: "analyzer_container_error", error: String(error) }));
    throw error;
  }
}

/** Error carrying the analyzer's HTTP status so the Workflow can decide on retries. */
export class AnalyzerError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string
  ) {
    super(message);
    this.name = "AnalyzerError";
  }
  /** 4xx (except 408/429) are the caller's problem: retrying cannot help. */
  get retryable(): boolean {
    return this.status >= 500 || this.status === 408 || this.status === 429;
  }
}

export async function analyzerFetch(env: Env, path: string, init: RequestInit = {}, scanId?: string): Promise<Response> {
  const pool = Number(env.ANALYZER_POOL_SIZE) || 3;
  // wrangler types cannot see the class behind the binding; state it explicitly.
  const ns = env.ANALYZER as unknown as DurableObjectNamespace<Analyzer>;
  const stub = await getRandom(ns, pool);
  const headers = new Headers(init.headers);
  if (scanId) headers.set("X-Warden-Scan-Id", scanId);
  return stub.fetch(new Request(`http://analyzer${path}`, { ...init, headers }));
}

export async function analyzerJSON<T>(env: Env, path: string, init: RequestInit = {}, scanId?: string): Promise<T> {
  const res = await analyzerFetch(env, path, init, scanId);
  const text = await res.text();
  if (!res.ok) {
    let code = "http_" + res.status;
    let message = text.slice(0, 500);
    try {
      const body = JSON.parse(text) as { error?: string; message?: string };
      code = body.error ?? code;
      message = body.message ?? message;
    } catch {
      /* non-JSON error body */
    }
    throw new AnalyzerError(res.status, code, message);
  }
  return JSON.parse(text) as T;
}

export interface RuleCatalog {
  policy: string;
  policyVersion: number;
  rules: (RuleMeta & { enabled: boolean; severity: string })[];
}

export const getRuleCatalog = (env: Env) => analyzerJSON<RuleCatalog>(env, "/v1/rules");
