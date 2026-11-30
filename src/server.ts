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
    if (url.pathname === "/api/health") return Response.json({ ok: true, model: env.MODEL_ID, promptVersion: env.PROMPT_VERSION });
    // /agents/warden-agent/<workspace> → WebSocket chat + state sync with that workspace's Durable Object.
    return (await routeAgentRequest(request, env)) ?? new Response("Not found", { status: 404 });
  }
} satisfies ExportedHandler<Env>;
