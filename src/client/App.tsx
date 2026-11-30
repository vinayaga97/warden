import { useAgentChat } from "@cloudflare/ai-chat/react";
import { useAgent } from "agents/react";
import type { UIMessage } from "ai";
import { useCallback, useEffect, useRef, useState } from "react";
import { initialWardenState, type WardenState } from "../shared/types";
import { Composer, type ComposerHandle } from "./components/Composer";
import { Icon, type IconName } from "./components/Icon";
import { OpenScanContext } from "./components/Markdown";
import { Message } from "./components/Message";
import { ReportDrawer } from "./components/ReportDrawer";
import { Sidebar } from "./components/Sidebar";

const SUGGESTIONS: { icon: IconName; title: string; prompt: string }[] = [
  { icon: "scan", title: "Scan a repository", prompt: "Scan golang/example on master" },
  { icon: "alert", title: "Triage the last scan", prompt: "What are the most important problems in my last scan?" },
  { icon: "book", title: "Understand a rule", prompt: "Why do we require HTTP client timeouts, and how do I fix a violation?" },
  { icon: "shield", title: "Review exceptions", prompt: "Which waivers are active, and do any expire soon?" }
];

function workspaceFromUrl(): string {
  const w = new URLSearchParams(location.search).get("workspace") ?? "default";
  return sanitize(w) || "default";
}
const sanitize = (w: string) => w.replace(/[^a-zA-Z0-9_-]/g, "").slice(0, 64);

export function App() {
  const workspace = workspaceFromUrl();
  const [state, setState] = useState<WardenState>(initialWardenState);
  const [connected, setConnected] = useState(false);
  const [openScan, setOpenScan] = useState<string | null>(null);
  const composer = useRef<ComposerHandle>(null);
  const endRef = useRef<HTMLDivElement>(null);

  const agent = useAgent<WardenState>({
    agent: "warden-agent",
    name: workspace,
    onStateUpdate: (s) => setState(s),
    onOpen: () => setConnected(true),
    onClose: () => setConnected(false)
  });
  const { messages, sendMessage, addToolApprovalResponse, isStreaming, clearHistory, error, stop, regenerate } = useAgentChat({
    agent
  });

  // An effect may only return a cleanup function (or nothing): keep the braces.
  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [messages, isStreaming]);

  const send = useCallback(
    (text: string) => void sendMessage({ role: "user", parts: [{ type: "text", text }] }),
    [sendMessage]
  );
  const ask = useCallback((prompt: string) => {
    setOpenScan(null);
    composer.current?.fill(prompt);
  }, []);

  return (
    <OpenScanContext.Provider value={setOpenScan}>
      <div className="app">
        <Header workspace={workspace} connected={connected} onClear={clearHistory} />
        <div className="body">
          <main className="chat" aria-live="polite">
            <div className="thread">
              {messages.length === 0 ? (
                <EmptyState onPick={send} />
              ) : (
                (messages as UIMessage[]).map((m) => (
                  <Message key={m.id} message={m} onApproval={(id, approved) => addToolApprovalResponse({ id, approved })} />
                ))
              )}
              {isStreaming && (
                <div className="row assistant">
                  <div className="avatar" aria-hidden="true">
                    <Icon name="shield" size={15} />
                  </div>
                  <div className="typing" aria-label="Warden is thinking">
                    <span />
                    <span />
                    <span />
                  </div>
                </div>
              )}
              {error && !isStreaming && (
                <div className="banner error" role="alert">
                  <Icon name="alert" />
                  <span>{friendlyError(error)}</span>
                  <button className="btn ghost small" onClick={() => void regenerate()}>
                    Retry
                  </button>
                </div>
              )}
              <div ref={endRef} />
            </div>
            <Composer ref={composer} busy={isStreaming} onSend={send} onStop={() => void stop()} />
          </main>
          <Sidebar state={state} onOpenScan={setOpenScan} />
        </div>
        {openScan && <ReportDrawer workspace={workspace} scanId={openScan} onClose={() => setOpenScan(null)} onAsk={ask} />}
      </div>
    </OpenScanContext.Provider>
  );
}

function Header({ workspace, connected, onClear }: { workspace: string; connected: boolean; onClear: () => void }) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(workspace);
  const [confirmClear, setConfirmClear] = useState(false);

  useEffect(() => {
    if (!confirmClear) return;
    const t = setTimeout(() => setConfirmClear(false), 3000);
    return () => clearTimeout(t);
  }, [confirmClear]);

  const switchTo = () => {
    const w = sanitize(draft);
    setEditing(false);
    if (w && w !== workspace) location.search = `?workspace=${encodeURIComponent(w)}`;
  };

  return (
    <header className="top">
      <div className="brand">
        <span className="logo" aria-hidden="true">
          <Icon name="shield" size={16} />
        </span>
        <span className="brand-name">Warden</span>
        <span className="brand-tag">Engineering standards agent</span>
      </div>
      <div className="top-right">
        {editing ? (
          <form
            className="ws-edit"
            onSubmit={(e) => {
              e.preventDefault();
              switchTo();
            }}
          >
            <input value={draft} onChange={(e) => setDraft(e.target.value)} onBlur={switchTo} autoFocus aria-label="Workspace name" />
          </form>
        ) : (
          <button className="ws" onClick={() => setEditing(true)} title="Switch workspace: each has its own chat, scans and waivers">
            <span className="muted">workspace</span> <strong>{workspace}</strong>
          </button>
        )}
        <span className={`conn ${connected ? "on" : "off"}`} title={connected ? "Connected" : "Reconnecting…"}>
          <span className="conn-dot" /> {connected ? "Live" : "Reconnecting"}
        </span>
        <button
          className={`btn ghost small ${confirmClear ? "warn" : ""}`}
          onClick={() => {
            if (confirmClear) {
              onClear();
              setConfirmClear(false);
            } else setConfirmClear(true);
          }}
          title="Clears chat history only; scans and waivers are kept"
        >
          {confirmClear ? "Click again to clear" : "Clear chat"}
        </button>
      </div>
    </header>
  );
}

function EmptyState({ onPick }: { onPick: (prompt: string) => void }) {
  return (
    <div className="empty">
      <div className="empty-mark" aria-hidden="true">
        <Icon name="shield" size={26} />
      </div>
      <h1>Check any repository against your engineering standards</h1>
      <p className="lead">
        Warden scans a GitHub repo with a policy-as-code engine, explains every finding and how to fix it, and manages time-limited
        exceptions that a human approves.
      </p>
      <div className="suggestions">
        {SUGGESTIONS.map((s) => (
          <button key={s.title} className="suggestion" onClick={() => onPick(s.prompt)}>
            <span className="s-icon">
              <Icon name={s.icon} />
            </span>
            <span className="s-text">
              <strong>{s.title}</strong>
              <span>{s.prompt}</span>
            </span>
          </button>
        ))}
      </div>
      <ol className="how">
        <li>
          <strong>Scan</strong> — a durable workflow pins the commit and runs the Go policy engine.
        </li>
        <li>
          <strong>Understand</strong> — every finding links to why the rule exists and how to fix it.
        </li>
        <li>
          <strong>Govern</strong> — exceptions need a reason, expire within 90 days, and are audited.
        </li>
      </ol>
    </div>
  );
}

function friendlyError(err: Error): string {
  const m = err.message || String(err);
  if (/4006|neurons|daily free allocation/i.test(m)) {
    return "Workers AI's daily allowance for this account is used up. It resets daily, or upgrade to Workers Paid.";
  }
  return m.length > 300 ? m.slice(0, 300) + "…" : m;
}
