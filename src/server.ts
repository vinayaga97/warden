import { routeAgentRequest } from "agents";
import { handleEval } from "./eval";

// Durable Object, Workflow and Container classes must be exported from the entry module.
export { WardenAgent } from "./agent/warden-agent";
export { ScanWorkflow } from "./workflow/scan-workflow";
export { Analyzer } from "./workflow/analyzer";

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);
    if (url.pathname.startsWith("/eval/")) return handleEval(request, env);
    // Per-IP limit at the edge for everything dynamic (WebSocket upgrades, report fetches, API).
    if (url.pathname.startsWith("/agents/") || url.pathname.startsWith("/api/")) {
      const ip = request.headers.get("cf-connecting-ip") ?? "unknown";
      const { success } = await env.EDGE_LIMITER.limit({ key: ip });
      if (!success) {
        return Response.json(
          { error: "rate_limited", message: "Too many requests from your network. Please wait a minute and try again." },
          { status: 429, headers: { "retry-after": "60" } }
        );
      }
    }
    if (url.pathname === "/api/health") return Response.json({ ok: true, model: env.MODEL_ID, promptVersion: env.PROMPT_VERSION });
    // /agents/warden-agent/<workspace> → WebSocket chat + state sync with that workspace's Durable Object.
    return (await routeAgentRequest(request, env)) ?? new Response("Not found", { status: 404 });
  }
} satisfies ExportedHandler<Env>;
