import { useAgent } from "agents/react";
import { useAgentChat } from "@cloudflare/ai-chat/react";
import { getToolName, isToolUIPart, type UIMessage } from "ai";
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { initialWardenState, type ScanRecord, type WardenState } from "../shared/types";

const SUGGESTIONS = [
  "Scan cloudflare/workers-sdk on main",
  "What are the worst problems in my last scan?",
  "Why do we require HTTP client timeouts?",
  "Which waivers are active?"
];

function workspaceFromUrl(): string {
  const w = new URLSearchParams(location.search).get("workspace") ?? "default";
  return w.replace(/[^a-zA-Z0-9_-]/g, "").slice(0, 64) || "default";
}

export function App() {
  const workspace = workspaceFromUrl();
  const [state, setState] = useState<WardenState>(initialWardenState);
  const agent = useAgent<WardenState>({
    agent: "warden-agent",
    name: workspace,
    onStateUpdate: (s) => setState(s)
  });
  const { messages, sendMessage, addToolApprovalResponse, isStreaming, clearHistory, error } = useAgentChat({ agent });
  const [input, setInput] = useState("");
  const endRef = useRef<HTMLDivElement>(null);

  // Braces matter: an effect may only return a cleanup function. Newer Chrome
  // returns a value from scrollIntoView, which React then tries to call.
  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: "smooth" });
  }, [messages]);

  const submit = (text: string) => {
    const t = text.trim();
    if (!t || isStreaming) return;
    void sendMessage({ role: "user", parts: [{ type: "text", text: t }] });
    setInput("");
  };
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    submit(input);
  };

  return (
    <div className="layout">
      <main className="chat">
        <header className="bar">
          <div>
            <strong>Warden</strong>
            <span className="muted"> · engineering standards agent · workspace </span>
            <code>{workspace}</code>
          </div>
          <button className="ghost" onClick={clearHistory} title="Clear chat history (scans and waivers are kept)">
            Clear chat
          </button>
        </header>

        <div className="messages">
          {messages.length === 0 && (
            <div className="empty">
              <p>
                Point me at a GitHub repo and I'll check it against your engineering standards, explain every finding,
                and help you fix it or request a time-limited waiver.
              </p>
              <div className="suggestions">
                {SUGGESTIONS.map((s) => (
                  <button key={s} onClick={() => submit(s)}>
                    {s}
                  </button>
                ))}
              </div>
            </div>
          )}
          {messages.map((m: UIMessage) => (
            <Message key={m.id} message={m} onApproval={(id, approved) => addToolApprovalResponse({ id, approved })} />
          ))}
          {isStreaming && <div className="typing muted">Warden is thinking…</div>}
          {error && !isStreaming && (
            <div className="error" role="alert">
              Something went wrong: {friendlyError(error)}
            </div>
          )}
          <div ref={endRef} />
        </div>

        <form className="composer" onSubmit={onSubmit}>
          <input
            value={input}
            onChange={(e) => setInput(e.target.value)}
            placeholder="Scan owner/repo, ask about a finding, or request a waiver…"
            aria-label="Message"
            autoFocus
          />
          <button type="submit" disabled={isStreaming || !input.trim()}>
            Send
          </button>
        </form>
      </main>

      <aside className="side">
        <section>
          <h3>Running</h3>
          {state.activeScans.length === 0 && <p className="muted">No scans running.</p>}
          {state.activeScans.map((s) => (
            <ScanRow key={s.id} scan={s} />
          ))}
        </section>
        <section>
          <h3>Recent scans</h3>
          {state.recentScans.length === 0 && <p className="muted">Nothing yet.</p>}
          {state.recentScans.map((s) => (
            <ScanRow key={s.id} scan={s} />
          ))}
        </section>
        <section>
          <h3>Waivers</h3>
          <p>
            <strong>{state.waivers.active}</strong> active
            {state.waivers.expiringIn7d > 0 && <span className="warn"> · {state.waivers.expiringIn7d} expiring within 7 days</span>}
          </p>
        </section>
      </aside>
    </div>
  );
}

function friendlyError(err: Error): string {
  const m = err.message || String(err);
  if (/4006|neurons|daily free allocation/i.test(m)) {
    return "the Workers AI daily free allowance is used up. It resets daily, or upgrade to Workers Paid.";
  }
  return m.length > 300 ? m.slice(0, 300) + "…" : m;
}

const STEPS = ["queued", "resolve-ref", "warm-analyzer", "analyze", "summarize"];

function ScanRow({ scan }: { scan: ScanRecord }) {
  const running = scan.status === "queued" || scan.status === "running";
  const badge = running ? (
    <span className="badge run">{scan.step ?? scan.status}</span>
  ) : scan.status === "failed" ? (
    <span className="badge fail">failed</span>
  ) : scan.pass ? (
    <span className="badge pass">pass</span>
  ) : (
    <span className="badge fail">fail</span>
  );
  const progress = running ? Math.max(0, STEPS.indexOf(scan.step ?? "queued")) / STEPS.length : 1;
  return (
    <div className="scan">
      <div className="scan-top">
        <span className="repo" title={scan.sha ?? scan.ref}>
          {scan.repo}
          <span className="muted">@{(scan.sha ?? scan.ref).slice(0, 10)}</span>
        </span>
        {badge}
      </div>
      {running ? (
        <div className="progress">
          <div style={{ width: `${Math.round(progress * 100)}%` }} />
        </div>
      ) : scan.status === "complete" ? (
        <div className="muted small">
          {scan.errors} errors · {scan.warnings} warnings · {scan.waived} waived
        </div>
      ) : (
        <div className="muted small">{scan.error}</div>
      )}
    </div>
  );
}

function Message({ message, onApproval }: { message: UIMessage; onApproval: (id: string, approved: boolean) => void }) {
  const visible = message.parts.some((p) => (p.type === "text" && p.text.trim() !== "") || isToolUIPart(p));
  if (!visible) return null; // e.g. a turn that errored before producing output
  return (
    <div className={`msg ${message.role}`}>
      {message.parts.map((part, i) => {
        if (part.type === "text") return <Markdown key={i} text={part.text} />;
        if (isToolUIPart(part)) return <ToolPart key={i} part={part} onApproval={onApproval} />;
        return null;
      })}
    </div>
  );
}

type ToolPartT = Extract<UIMessage["parts"][number], { toolCallId: string }>;

function ToolPart({ part, onApproval }: { part: ToolPartT; onApproval: (id: string, approved: boolean) => void }) {
  const name = getToolName(part);
  const input = toolInput((part as { input?: unknown }).input);
  const args = Object.entries(input)
    .filter(([, v]) => v !== undefined && v !== "")
    .map(([k, v]) => `${k}=${typeof v === "string" ? v : JSON.stringify(v)}`)
    .join(", ");
  const approval = (part as { approval?: { id: string; approved?: boolean } }).approval;

  if (part.state === "approval-requested" && approval) {
    return (
      <div className="approval">
        <div>
          <strong>Approval needed:</strong> {name === "requestWaiver" ? "create waiver" : name}
        </div>
        <pre>{JSON.stringify(input, null, 2)}</pre>
        <div className="row">
          <button onClick={() => onApproval(approval.id, true)}>Approve</button>
          <button className="ghost" onClick={() => onApproval(approval.id, false)}>
            Deny
          </button>
        </div>
      </div>
    );
  }
  const status =
    part.state === "output-available" ? "done" : part.state === "output-error" ? "error" : part.state === "output-denied" ? "denied" : "…";
  return (
    <div className="tool">
      <code>
        {name}({args})
      </code>{" "}
      <span className="muted">{status}</span>
    </div>
  );
}

/** Tool input should be an object; tolerate a JSON string (or garbage) without mangling it. */
function toolInput(raw: unknown): Record<string, unknown> {
  if (raw && typeof raw === "object" && !Array.isArray(raw)) return raw as Record<string, unknown>;
  if (typeof raw === "string") {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object") return parsed as Record<string, unknown>;
    } catch {
      /* fall through */
    }
    return { input: raw.length > 80 ? raw.slice(0, 80) + "…" : raw };
  }
  return {};
}

/** Minimal, safe Markdown: paragraphs, bullets, **bold**, _italic_, `code`. No HTML injection. */
function Markdown({ text }: { text: string }) {
  const blocks: ReactNode[] = [];
  let list: string[] = [];
  const flush = () => {
    if (list.length) {
      blocks.push(
        <ul key={blocks.length}>
          {list.map((l, i) => (
            <li key={i}>{inline(l)}</li>
          ))}
        </ul>
      );
      list = [];
    }
  };
  let fence: string[] | null = null;
  for (const line of text.split("\n")) {
    if (/^\s*```/.test(line)) {
      if (fence === null) {
        flush();
        fence = [];
      } else {
        blocks.push(<pre key={blocks.length}>{fence.join("\n")}</pre>);
        fence = null;
      }
      continue;
    }
    if (fence !== null) {
      fence.push(line);
      continue;
    }
    const m = line.match(/^\s*(?:[-*]|\d+\.)\s+(.*)$/);
    if (m) {
      list.push(m[1] ?? "");
      continue;
    }
    flush();
    if (line.trim()) blocks.push(<p key={blocks.length}>{inline(line)}</p>);
  }
  flush();
  if (fence !== null) blocks.push(<pre key={blocks.length}>{fence.join("\n")}</pre>); // unterminated fence while streaming
  return <div className="md">{blocks}</div>;
}

function inline(s: string): ReactNode[] {
  const out: ReactNode[] = [];
  // Italic `_x_` only at word boundaries, so ids like scn_1a2b and GITHUB_TOKEN stay intact.
  const re = /(`[^`]+`|\*\*[^*]+\*\*|(?<!\w)_.+?_(?!\w))/g;
  let last = 0;
  for (const m of s.matchAll(re)) {
    const tok = m[0];
    if (m.index > last) out.push(s.slice(last, m.index));
    if (tok.startsWith("`")) out.push(<code key={m.index}>{tok.slice(1, -1)}</code>);
    else if (tok.startsWith("**")) out.push(<strong key={m.index}>{tok.slice(2, -2)}</strong>);
    else out.push(<em key={m.index}>{tok.slice(1, -1)}</em>);
    last = m.index + tok.length;
  }
  if (last < s.length) out.push(s.slice(last));
  return out;
}
