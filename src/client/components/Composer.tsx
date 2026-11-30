import { forwardRef, useImperativeHandle, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { Icon } from "./Icon";

export interface ComposerHandle {
  fill: (text: string) => void;
}

export const Composer = forwardRef<ComposerHandle, { busy: boolean; onSend: (t: string) => void; onStop: () => void }>(
  function Composer({ busy, onSend, onStop }, ref) {
    const [text, setText] = useState("");
    const ta = useRef<HTMLTextAreaElement>(null);

    useImperativeHandle(ref, () => ({
      fill: (t: string) => {
        setText(t);
        requestAnimationFrame(() => ta.current?.focus());
      }
    }));

    // Auto-grow up to ~6 lines.
    useLayoutEffect(() => {
      const el = ta.current;
      if (!el) return;
      el.style.height = "auto";
      el.style.height = `${Math.min(el.scrollHeight, 160)}px`;
    }, [text]);

    const send = () => {
      const t = text.trim();
      if (!t || busy) return;
      onSend(t);
      setText("");
    };
    const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
      if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
        e.preventDefault();
        send();
      }
    };

    return (
      <form
        className="composer"
        onSubmit={(e) => {
          e.preventDefault();
          send();
        }}
      >
        <div className="composer-box">
          <textarea
            ref={ta}
            rows={1}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={onKey}
            placeholder="Scan owner/repo, ask about a finding, or request a waiver…"
            aria-label="Message Warden"
            autoFocus
          />
          {busy ? (
            <button type="button" className="send stop" onClick={onStop} aria-label="Stop generating" title="Stop">
              <Icon name="stop" size={14} />
            </button>
          ) : (
            <button type="submit" className="send" disabled={!text.trim()} aria-label="Send message" title="Send">
              <Icon name="send" size={15} />
            </button>
          )}
        </div>
        <div className="composer-hint">
          <kbd>Enter</kbd> to send · <kbd>Shift</kbd>+<kbd>Enter</kbd> for a new line · Waivers always need your approval
        </div>
      </form>
    );
  }
);
