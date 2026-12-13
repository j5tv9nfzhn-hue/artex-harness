import { useEffect, useRef } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { ChevronRight } from "lucide-react";
import { useDisclosure } from "./hooks/useDisclosure.js";
import { useInnerFollow } from "./hooks/useInnerFollow.js";

/* Single-line thinking process. Codex-Nex contributes the borderless visual
 * idiom only; its live-thinking is a status label, not a reasoning renderer.
 * Actual reasoning, disclosure persistence and inner follow are host-owned:
 *
 *  - while the model is thinking, ONE muted line shows the latest streamed
 *    thought (tail of the draft) with a breathing dot — the full reasoning never
 *    floods the transcript and the row height never jumps as tokens arrive;
 *  - the same line opens on click into plain indented text (live or finished),
 *    so the operator can inspect the full reasoning without switching modes.
 *    There is no card and no box border: the row is separated by the same
 *    hairline as the tool rows beside it, matching Codex-Nex's process log.
 *
 * 默认收起；「设置 → 外观」可让历史思考默认展开。 */
export default function ThinkingLine({ rowKey, text, live = false, defaultOpen = false }) {
  const [open, setOpen, userInteracted] = useDisclosure(rowKey, defaultOpen);
  const wasLive = useRef(live);
  const follow = useInnerFollow(open, text, `${rowKey}:thinking`);
  // A finished thought collapses once (running -> done), unless the operator
  // already chose otherwise. This is the per-step boundary the whole-turn fold
  // cannot express; the store keeps the choice across virtual unmounts.
  useEffect(() => {
    if (wasLive.current && !live && !userInteracted()) setOpen(false, { user: false });
    wasLive.current = live;
  }, [live, setOpen, userInteracted]);

  const body = String(text || "");
  const lines = body
    .split(/\r?\n/)
    .map((s) => s.replace(/\s+/g, " ").trim())
    .filter(Boolean);
  // Live = the thought being written right now (tail); finished = the opening
  // line, so a collapsed row reads like one log entry.
  const snippet = live
    ? (lines.length ? lines[lines.length - 1] : "思考中…")
    : (lines.length ? lines[0] : "无内容");
  // Live rows expand too: the single-line default stays, but a click shows the
  // full current reasoning (it keeps growing in place; the transcript's sticky
  // bottom decides whether to follow).
  const canOpen = body.trim() !== "";

  return (
    <div className={"think-line" + (live ? " is-live" : "")} data-item-key={rowKey}>
      <button
        type="button"
        className="think-line__head"
        aria-expanded={canOpen ? open : undefined}
        aria-label={canOpen ? (open ? "收起思考正文" : "展开思考正文") : undefined}
        disabled={!canOpen}
        title={!open && body.trim() ? body.trim().slice(0, 240) : undefined}
        onClick={() => { if (canOpen) setOpen((v) => !v, { user: true }); }}
      >
        {live ? <span className="think-line__dot" aria-hidden="true" /> : null}
        <span className="think-line__label">思考</span>
        <span className="think-line__snippet">{snippet}</span>
        {canOpen ? (
          <ChevronRight size={11} className={"think-line__chev" + (open ? " is-open" : "")} aria-hidden="true" />
        ) : null}
      </button>
      {canOpen && open ? (
        <div className="think-line__body md thinking" ref={follow.ref} onScroll={follow.onScroll} onWheel={follow.onWheel} onTouchStart={follow.onTouchStart} onTouchMove={follow.onTouchMove} onPointerDown={follow.onPointerDown} onKeyDown={follow.onKeyDown} tabIndex={0}>
          <Markdown remarkPlugins={[remarkGfm]}>{body}</Markdown>
        </div>
      ) : null}
    </div>
  );
}
