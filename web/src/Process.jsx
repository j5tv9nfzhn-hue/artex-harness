import { useEffect, useState } from "react";
import { ChevronRight } from "lucide-react";
import { useDisclosure } from "./hooks/useDisclosure.js";
import { useInnerFollow } from "./hooks/useInnerFollow.js";
import { formatDuration, formatProcessStats } from "./lib/process.js";

/* The console deliberately keeps the process-log idiom: no cards, no borders,
 * one 28px line per step. These two containers only decide what is folded. */

function useNow(active) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [active]);
  return now;
}

function Chevron({ open }) {
  return (
    <ChevronRight
      size={11}
      aria-hidden="true"
      className={"process-chev" + (open ? " is-open" : "")}
    />
  );
}

/** Consecutive thinking + tool rows, folded into one statistics line. */
export function ProcessGroup({ row, scope = "", renderRow }) {
  const [open, setOpen] = useDisclosure(`${scope}:process:${row.key}`, false);
  const follow = useInnerFollow(open, row.items);
  const completed = !row.running;
  const stats = formatProcessStats(row.stats, completed);
  const summary = open || !row.running || !row.preview ? stats : row.preview;
  return (
    <div className={"process-group" + (row.running ? " is-running" : "")} data-process-group>
      <button
        type="button"
        className="process-group__head"
        aria-expanded={open}
        title={stats}
        onClick={() => setOpen((value) => !value, { user: true })}
      >
        {row.running ? <span className="process-dot" aria-hidden="true" /> : null}
        <span className="process-group__label">过程</span>
        <span className="process-group__stats">{summary}</span>
        <Chevron open={open} />
      </button>
      {open ? (
        <div className="process-group__scroll" ref={follow.ref} onScroll={follow.onScroll}>
          <div className="process-group__body">
            {row.items.map((item) => renderRow(item))}
          </div>
        </div>
      ) : null}
    </div>
  );
}

function TurnWork({ work, scope = "", renderRow }) {
  const [open, setOpen] = useDisclosure(`${scope}:turnwork:${work.key}`, work.running);
  const now = useNow(work.running);
  const elapsed = work.running
    ? (work.startedAt ? now - work.startedAt : null)
    : (work.startedAt && work.endedAt ? work.endedAt - work.startedAt : null);
  const duration = formatDuration(elapsed ?? NaN);
  const stats = formatProcessStats(work.stats, !work.running);
  const steps = `${work.stats.steps || 0} 步`;
  const label = duration
    ? `${work.running ? "正在工作" : "已工作"} ${duration}`
    : (work.running ? "正在工作" : "本轮过程");
  // A worklog with no rows still shows its summary; such a header has nothing
  // to expand, so it stays a plain status line.
  const canOpen = (work.blocks?.length || 0) > 0;
  const expanded = canOpen && (work.running || open);
  return (
    <div className={"turn-work" + (work.running ? " is-running" : "")} data-turn-work>
      <button
        type="button"
        className="turn-work__head"
        aria-expanded={expanded}
        disabled={work.running || !canOpen}
        title={stats}
        onClick={() => {
          if (!work.running && canOpen) setOpen((value) => !value, { user: true });
        }}
      >
        {work.running ? <span className="process-dot" aria-hidden="true" /> : null}
        <span className="turn-work__label">{label}</span>
        <span className="turn-work__meta">{steps}</span>
        {canOpen ? <Chevron open={expanded} /> : null}
      </button>
      {expanded ? (
        <div className="turn-work__body">
          {work.blocks.map((block) => (
            block.type === "process"
              ? <ProcessGroup key={block.key} row={block} scope={scope} renderRow={renderRow} />
              : renderRow(block)
          ))}
        </div>
      ) : null}
    </div>
  );
}

/**
 * One human turn. The user bubble stays at the top; after the run finishes the
 * worklog folds, but the last assistant text (and anything after it) remains
 * visible below the fold.
 */
export function TurnWorklog({ row, scope = "", renderRow }) {
  return (
    <div className="turn-log" data-turn-id={row.key}>
      {row.header ? renderRow(row.header) : null}
      {row.work ? <TurnWork work={row.work} scope={scope} renderRow={renderRow} /> : null}
      {row.work
        ? row.tail.map((item) => renderRow(item))
        : row.blocks.map((block) => (
            block.type === "process"
              ? <ProcessGroup key={block.key} row={block} scope={scope} renderRow={renderRow} />
              : renderRow(block)
          ))}
    </div>
  );
}
