import { createContext, useContext, type ReactNode } from "react";

/** Lets inline text open the report drawer when it mentions a scan id. */
export const OpenScanContext = createContext<(scanId: string) => void>(() => {});

/**
 * Small, safe Markdown subset: headings, paragraphs, bullet/numbered lists,
 * fenced code, **bold**, _italic_, `code`, links, and scan ids. Never uses
 * innerHTML, so model output cannot inject markup.
 */
export function Markdown({ text }: { text: string }) {
  const blocks: ReactNode[] = [];
  let list: { ordered: boolean; items: string[] } | null = null;
  let fence: string[] | null = null;

  const flush = () => {
    if (!list) return;
    const items = list.items.map((l, i) => <li key={i}>{inline(l)}</li>);
    blocks.push(list.ordered ? <ol key={blocks.length}>{items}</ol> : <ul key={blocks.length}>{items}</ul>);
    list = null;
  };

  for (const line of text.split("\n")) {
    if (/^\s*```/.test(line)) {
      if (fence === null) {
        flush();
        fence = [];
      } else {
        blocks.push(
          <pre key={blocks.length} className="code">
            {fence.join("\n")}
          </pre>
        );
        fence = null;
      }
      continue;
    }
    if (fence !== null) {
      fence.push(line);
      continue;
    }
    const h = line.match(/^(#{1,3})\s+(.*)$/);
    if (h) {
      flush();
      blocks.push(
        <p key={blocks.length} className="md-h">
          {inline(h[2] ?? "")}
        </p>
      );
      continue;
    }
    const li = line.match(/^\s*([-*]|\d+\.)\s+(.*)$/);
    if (li) {
      const ordered = /\d/.test(li[1] ?? "");
      if (!list || list.ordered !== ordered) {
        flush();
        list = { ordered, items: [] };
      }
      list.items.push(li[2] ?? "");
      continue;
    }
    flush();
    if (line.trim()) blocks.push(<p key={blocks.length}>{inline(line)}</p>);
  }
  flush();
  if (fence !== null) {
    blocks.push(
      <pre key={blocks.length} className="code">
        {(fence as string[]).join("\n")}
      </pre>
    );
  }
  return <div className="md">{blocks}</div>;
}

const TOKEN = /(`[^`]+`|\*\*[^*]+\*\*|(?<!\w)_.+?_(?!\w)|\[[^\]]+\]\(https?:\/\/[^)\s]+\)|\bscn_[A-Za-z0-9]{6,}\b)/g;

function inline(s: string): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of s.matchAll(TOKEN)) {
    const tok = m[0];
    const at = m.index ?? 0;
    if (at > last) out.push(s.slice(last, at));
    if (tok.startsWith("`")) out.push(<code key={at}>{tok.slice(1, -1)}</code>);
    else if (tok.startsWith("**")) out.push(<strong key={at}>{tok.slice(2, -2)}</strong>);
    else if (tok.startsWith("[")) {
      const link = tok.match(/^\[([^\]]+)\]\((.+)\)$/);
      out.push(
        <a key={at} href={link?.[2]} target="_blank" rel="noreferrer noopener">
          {link?.[1]}
        </a>
      );
    } else if (tok.startsWith("scn_")) out.push(<ScanLink key={at} id={tok} />);
    else out.push(<em key={at}>{inline(tok.slice(1, -1))}</em>);
    last = at + tok.length;
  }
  if (last < s.length) out.push(s.slice(last));
  return out;
}

function ScanLink({ id }: { id: string }) {
  const open = useContext(OpenScanContext);
  return (
    <button type="button" className="scan-link" onClick={() => open(id)} title="Open the full report">
      {id}
    </button>
  );
}
