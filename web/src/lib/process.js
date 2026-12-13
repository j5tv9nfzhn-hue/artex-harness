/**
 * Pure transcript shaping for the console.
 *
 * Three layers, innermost first:
 *   1. consecutive calls to the same tool collapse into one `toolgroup`;
 *   2. consecutive process rows (thinking + tools) collapse into one `process`
 *      group with a statistics line;
 *   3. each human turn gets a `turnlog` whose worklog can fold after the run
 *      finishes, while the last assistant text stays outside the fold.
 *
 * This module never mutates the feed rows and never drops one: grouping only
 * adds containers. Timestamps come from ActivityDTO.ts; a row without `ts`
 * simply has no duration.
 */

import { getActivityChanges, isDelegationNotification } from "./timeline.js";

const CHANGE_TOOLS = /^(write|edit|multiedit|applypatch|notebookedit)\b/;
const EXPLORE_TOOLS = /^(read|glob|grep|list|ls|webfetch|websearch|notebookread|skill|search)\b/;
const RUN_TOOLS = /^(bash|shell|exec|execute|terminal|bashoutput|killshell|run)\b/;
const BROWSER_TOOLS = /^mcp__browser/;

/** Tool family used by the statistics line. Unknown tools stay "tool". */
export function toolCategory(name) {
  const n = String(name || "").trim().toLowerCase();
  if (!n) return "tool";
  if (CHANGE_TOOLS.test(n)) return "change";
  if (EXPLORE_TOOLS.test(n)) return "explore";
  if (RUN_TOOLS.test(n) || BROWSER_TOOLS.test(n)) return "run";
  return "tool";
}

export function parseTimestamp(ts) {
  if (!ts) return null;
  const n = Date.parse(ts);
  return Number.isFinite(n) ? n : null;
}

export function formatDuration(ms) {
  if (!Number.isFinite(ms) || ms < 0) return "";
  const s = Math.max(1, Math.round(ms / 1000));
  if (s < 60) return `${s} 秒`;
  const m = Math.floor(s / 60);
  const rest = s % 60;
  if (m < 60) return rest ? `${m} 分 ${rest} 秒` : `${m} 分`;
  const h = Math.floor(m / 60);
  return `${h} 小时 ${m % 60} 分`;
}

const collapse = (s) => String(s || "").replace(/\s+/g, " ").trim();

/** One line that identifies what the group is doing right now. */
export function processPreview(items) {
  for (let i = items.length - 1; i >= 0; i -= 1) {
    const row = items[i];
    if (row?.role === "thinking") {
      const line = String(row.text || "").trim().split(/\r?\n/).filter(s => s.trim()).at(-1)?.trim();
      if (line) return `思考 · ${line.slice(0, 90)}`;
      continue;
    }
    if (row?.type === "toolgroup") {
      const last = row.items?.[row.items.length - 1];
      if (last) return toolPreview(last);
      return `${row.name || "工具"} × ${row.items?.length || 0}`;
    }
    if (row?.type === "tool") return toolPreview(row);
  }
  return "";
}

function toolPreview(row) {
  const name = row?.name || "工具";
  const arg = collapse(row?.args).slice(0, 90);
  return arg ? `${name} ${arg}` : name;
}

export function emptyStats() {
  return { steps: 0, thinking: 0, explore: 0, run: 0, change: 0, tool: 0, failed: 0 };
}

export function addRowStats(stats, row) {
  if (!row || row.structural || row.type === "boundary" || row.kind === "turn_started") return stats;
  if (row.role === "thinking") {
    stats.steps += 1;
    stats.thinking += 1;
    return stats;
  }
  if (row.type === "toolgroup") {
    for (const item of row.items || []) addToolStats(stats, item);
    return stats;
  }
  if (row.type === "tool") addToolStats(stats, row);
  return stats;
}

function addToolStats(stats, row) {
  stats.steps += 1;
  stats[toolCategory(row?.name)] += 1;
  if (row?.isError) stats.failed += 1;
}

export function summarizeRows(rows) {
  const stats = emptyStats();
  for (const row of rows) addRowStats(stats, row);
  return stats;
}

/** "思考 2 · 查阅 3 · 执行 5" / "已思考 2 · 已查阅 3 · 已执行 5". */
export function formatProcessStats(stats, completed = false) {
  const parts = [];
  if (stats.thinking) parts.push(completed ? `已思考 ${stats.thinking}` : `思考 ${stats.thinking}`);
  if (stats.explore) parts.push(completed ? `已查阅 ${stats.explore}` : `查阅 ${stats.explore}`);
  if (stats.run) parts.push(completed ? `已执行 ${stats.run}` : `执行 ${stats.run}`);
  if (stats.change) parts.push(completed ? `已修改 ${stats.change}` : `修改 ${stats.change}`);
  if (stats.tool) parts.push(completed ? `已调用 ${stats.tool}` : `工具 ${stats.tool}`);
  if (stats.failed) parts.push(`失败 ${stats.failed}`);
  return parts.length ? parts.join(" · ") : `${stats.steps || 0} 步`;
}

export function isProcessRow(row) {
  return row?.role === "thinking" || row?.type === "tool" || row?.type === "toolgroup";
}

/** Only ordinary human messages are legacy boundaries; delivery chooses a steer's turn. */
export function isUserBoundary(row) {
  return row?.type === "msg" && row.role === "user" && !row.insert &&
    (!row.origin || row.origin === "human") && !isDelegationNotification(row.text);
}

export function isAssistantText(row) {
  return row?.type === "msg" && row.role === "assistant";
}

const successfulTool = row => row?.type === "tool" && row.done && !row.isError &&
  (!row.status || row.status === "completed");
const structural = row => row?.structural || row?.type === "boundary" || row?.kind === "turn_started";
const sameRevision = (a, b) => (a.revision ?? null) === (b.revision ?? null);
const attention = row => row.type === "approval" || row.isError ||
  ["failed", "denied", "cancelled", "pending"].includes(row.status) || (row.terminal && row.role === "notice") ||
  (row.type === "tool" && !successfulTool(row)) || (row.type === "toolgroup" && row.items.some(item => !successfulTool(item)));
const foldableProcess = row => row.role === "thinking" || successfulTool(row) ||
  (row.type === "toolgroup" && row.items.every(successfulTool));

/** Only consecutive, completed successes in the same execution can aggregate. */
export function groupToolRuns(rows) {
  const out = [], successfulGroups = new Set();
  for (const row of rows) {
    const last = out.at(-1);
    if (successfulTool(row) && last?.name === row.name && sameRevision(last, row)) {
      if (last.type === "toolgroup" && successfulGroups.has(last)) {
        last.items.push(row);
        last.endTs = row.endTs || row.ts;
        continue;
      }
      if (successfulTool(last)) {
        const group = { type: "toolgroup", key: `g:${last.key}`, name: row.name, revision: row.revision,
          items: [last, row], ts: last.ts, endTs: row.endTs || row.ts, status: "completed" };
        out[out.length - 1] = group;
        successfulGroups.add(group);
        continue;
      }
    }
    // Copy an input group before extending it; shaping never mutates feed rows.
    const value = row.type === "toolgroup" ? { ...row, items: [...row.items] } : row;
    if (value.type === "toolgroup" && value.items.every(successfulTool)) successfulGroups.add(value);
    out.push(value);
  }
  return out;
}

function makeProcessGroup(items) {
  return { type: "process", key: `process:${items[0].key}`, items, stats: summarizeRows(items),
    preview: processPreview(items), running: false };
}

/** Active/failed tools and approvals break folds and stay visible at this layer. */
export function buildProcessBlocks(rows, { running = false } = {}) {
  const blocks = [];
  let items = [];
  const flush = () => {
    if (items.length === 1) blocks.push(items[0]);
    else if (items.length > 1) blocks.push(makeProcessGroup(items));
    items = [];
  };
  for (const row of rows) {
    if (structural(row)) continue;
    if (foldableProcess(row)) items.push(row);
    else { flush(); blocks.push(row); }
  }
  flush();
  const last = blocks.at(-1);
  if (running && last?.type === "process") last.running = true;
  return blocks;
}

function firstTimestamp(rows) {
  for (const row of rows) {
    const n = parseTimestamp(row?.ts);
    if (n !== null) return n;
  }
  return null;
}

function lastTimestamp(rows) {
  let last = null;
  for (const row of rows) {
    const n = parseTimestamp(row?.endTs ?? row?.ts);
    if (n !== null) last = Math.max(last ?? n, n);
  }
  return last;
}

function buildTurn(turn, turnRunning) {
  const body = groupToolRuns(turn.body);
  let lastAssistant = -1;
  // A durable `text` is not necessarily the answer: while still running it may
  // be narration before the next tool. Only a terminal/finished turn gets a tail.
  if (!turnRunning) for (let i = body.length - 1; i >= 0; i--) {
    if (isAssistantText(body[i]) && !body[i].draft && String(body[i].text || "").trim()) { lastAssistant = i; break; }
  }
  const workRows = lastAssistant >= 0 ? body.slice(0, lastAssistant) : body;
  const tail = lastAssistant >= 0 ? body.slice(lastAssistant) : [];
  // Keep attention rows outside *both* folding ancestors. The existing turnwork
  // contract has one fold; splitting it around a pending approval would reorder
  // content, so such a turn deliberately stays unfolded.
  const foldable = workRows.some(isProcessRow) && !body.some(attention);
  const startedAt = firstTimestamp([turn.header, ...turn.boundaries, ...body]);
  const endedAt = turnRunning ? null : lastTimestamp(body) ?? startedAt;
  const common = { type: "turnlog", key: turn.key, revision: turn.revision, origin: turn.origin,
    header: turn.header, boundaries: turn.boundaries, sourceActivityIds: turn.sourceActivityIds,
    running: turnRunning, startedAt, endedAt };
  if (!foldable) return { ...common, work: null, blocks: buildProcessBlocks(body, { running: turnRunning }), tail: [] };
  return { ...common, work: { type: "turnwork", key: `turnwork:${turn.key}`,
    blocks: buildProcessBlocks(workRows, { running: turnRunning }), stats: summarizeRows(workRows),
    running: turnRunning, startedAt, endedAt }, blocks: [], tail };
}

const revisionKey = row => row?.revision != null ? `turn:r:${row.revision}` : null;
const seqKey = row => row.seq != null ? String(row.seq) : String(row.key || "").replace(/^a/, "");
const isNewTurnAck = row => row?.kind === "steer_ack" && row.boundary === "new-turn";
const affectsRouting = row => row && (structural(row) || row.role === "user" || isNewTurnAck(row));
const sameRows = (a, b) => a === b || (a.length === b.length && a.every((row, i) => row === b[i]));

/** Resolve provenance before rendering, so late start/ack events can claim earlier inputs. */
function partition(rows) {
  const turns = new Map(), sources = new Map(), headerSources = new Set(), revisionTurns = new Map(), assignments = new Map();
  const positions = new Map();
  const ensure = (key, row = {}) => {
    if (!turns.has(key)) turns.set(key, { key, revision: row.revision ?? null, origin: row.origin,
      header: null, body: [], boundaries: [], sourceActivityIds: [], order: Infinity });
    return turns.get(key);
  };
  rows.forEach((row, i) => {
    positions.set(row.key, i);
    if (row.kind === "turn_started") {
      const key = revisionKey(row) || `turn:${row.key}`;
      const turn = ensure(key, row);
      if (row.revision != null) revisionTurns.set(String(row.revision), key);
      turn.boundaries.push(row);
      turn.sourceActivityIds = row.sourceActivityIds || [];
      turn.executionOrder = Math.min(turn.executionOrder ?? i, i);
      turn.order = Math.min(turn.order, i);
      for (const id of turn.sourceActivityIds) { sources.set(String(id), key); headerSources.add(String(id)); }
    }
  });
  for (const row of rows) if (row.kind === "steer_ack" && (isNewTurnAck(row) || row.revision != null)) {
    const key = revisionKey(row) || `turn:ack:${row.key}`;
    const turn = ensure(key, row);
    if (row.revision != null) revisionTurns.set(String(row.revision), key);
    const order = positions.get(row.key);
    turn.order = Math.min(turn.order, order);
    if (isNewTurnAck(row)) turn.executionOrder = Math.min(turn.executionOrder ?? order, order);
    for (const id of row.ids || []) {
      if (!sources.has(String(id))) sources.set(String(id), key);
      if (isNewTurnAck(row)) headerSources.add(String(id));
    }
  }
  let current = null;
  for (const row of rows) {
    const i = positions.get(row.key);
    if (structural(row)) {
      current = ensure(revisionKey(row) || `turn:${row.key}`, row);
      current.order = Math.min(current.order, i);
      assignments.set(row.key, current.key);
      continue;
    }
    const source = sources.get(seqKey(row));
    let target = source ? turns.get(source) : null;
    if (!target && row.deliveryBoundary === "new-turn") {
      const key = row.executionRevision != null ? `turn:r:${row.executionRevision}` : `turn:ack:a${row.deliverySeq}`;
      target = ensure(key, { ...row, revision: row.executionRevision });
    }
    if (!target && isNewTurnAck(row)) target = ensure(revisionKey(row) || `turn:ack:${row.key}`, row);
    if (!target && isUserBoundary(row)) {
      const known = row.revision != null ? turns.get(revisionTurns.get(String(row.revision))) : null;
      target = known && !known.header ? known : known
        ? ensure(`turn:${row.key}`, { ...row, revision: null })
        : ensure(revisionKey(row) || `turn:${row.key}`, row);
      // An ordinary queued user can still carry the previous execution's
      // revision. Keep its provisional turn separate until the next start.
      if (row.revision != null && !known) revisionTurns.set(String(row.revision), target.key);
    }
    if (!target && row.revision != null) {
      const known = revisionTurns.get(String(row.revision));
      target = !known && current && current.revision == null ? current : ensure(known || revisionKey(row), row);
      if (target.revision == null) target.revision = row.revision;
      revisionTurns.set(String(row.revision), target.key);
    }
    if (!target) target = current || ensure("turn:head", row);
    target.order = Math.min(target.order, i);
    const sourceHuman = source && headerSources.has(seqKey(row)) && row.type === "msg" && row.role === "user" &&
      (!row.origin || row.origin === "human" || row.origin === "steer") && !isDelegationNotification(row.text);
    if (!target.header && (isUserBoundary(row) || sourceHuman || row.deliveryBoundary === "new-turn")) target.header = row;
    else target.body.push(row);
    assignments.set(row.key, target.key);
    // Source bubbles may precede the actual start (interrupt while the previous
    // run is still draining). Route the bubble now, move the execution cursor
    // only when that start/ack boundary is reached.
    const beforeStart = source && target.executionOrder != null && i < target.executionOrder;
    if (!beforeStart && (isUserBoundary(row) || isNewTurnAck(row) ||
      (row.role === "user" && row.deliveryBoundary === "new-turn"))) current = target;
    else if (!current || (row.revision != null && row.type !== "notification" && row.role !== "user")) current = target;
  }
  const ordered = [...turns.values()].sort((a, b) => a.order - b.order);
  return { turns, ordered, assignments, revisionTurns, positions };
}

function activeTurn(model, running) {
  if (!running || !model.ordered.length) return null;
  let latest = null, latestOrder = -1;
  for (const turn of model.ordered) {
    if ((turn.executionOrder ?? -1) > latestOrder) { latest = turn; latestOrder = turn.executionOrder; }
  }
  if (!latest) latest = model.ordered.at(-1);
  // The server can still be running while a result has already landed; never
  // revive a completed revision to make an old preview look live.
  return latest.body.some(row => row.terminal || row.kind === "result") ? null : latest.key;
}

/**
 * Per-consumer projector, not a singleton. Indexed feed deltas update only the
 * affected turn, so a preview does not regroup thousands of historical tools.
 * Arbitrary/raw row arrays fall back to pure partitioning and retain turn caches.
 */
export function createTranscriptProjector() {
  let previousRows, previousDelta, previousRunning, output = [], model = null;
  let cache = new Map();
  function project(rows, { running = false } = {}) {
    if (rows === previousRows && running === previousRunning) return output;
    const delta = getActivityChanges(rows);
    const incremental = model && delta && previousDelta && delta.lineage === previousDelta.lineage &&
      delta.previousVersion === previousDelta.version && delta.changes.every(({ before, after }) =>
        !affectsRouting(before) && !affectsRouting(after) && (!after?.revision || model.revisionTurns.has(String(after.revision))) &&
        (!before || !after || sameRevision(before, after)));
    if (rows !== previousRows) {
      if (!incremental) model = partition(rows);
      else {
        const updates = new Map();
        for (const { before, after, index } of delta.changes) {
          const key = before?.key || after.key;
          const turnKey = model.assignments.get(key) || (after?.revision != null && model.revisionTurns.get(String(after.revision))) || model.ordered.at(-1)?.key;
          const turn = model.turns.get(turnKey);
          if (!turn) { model = partition(rows); updates.clear(); break; }
          if (!updates.has(turnKey)) updates.set(turnKey, new Map(turn.body.map(row => [row.key, row])));
          const body = updates.get(turnKey);
          if (after) { body.set(after.key, after); model.assignments.set(after.key, turnKey); model.positions.set(after.key, index ?? rows.length); }
          else { body.delete(key); model.assignments.delete(key); model.positions.delete(key); }
        }
        for (const [key, body] of updates) {
          const turn = model.turns.get(key);
          turn.body = [...body.values()].sort((a, b) =>
            (model.positions.get(a.key) ?? 0) - (model.positions.get(b.key) ?? 0));
        }
      }
    }
    const active = activeTurn(model, running);
    const nextCache = new Map();
    const next = model.ordered.map(turn => {
      const prior = cache.get(turn.key), turnRunning = turn.key === active;
      const equal = prior && prior.running === turnRunning && prior.header === turn.header &&
        sameRows(prior.body, turn.body) && sameRows(prior.boundaries, turn.boundaries);
      const value = equal ? prior.value : buildTurn(turn, turnRunning);
      nextCache.set(turn.key, { header: turn.header, body: turn.body, boundaries: turn.boundaries, running: turnRunning, value });
      return value;
    });
    cache = nextCache;
    if (!sameRows(next, output)) output = next;
    previousRows = rows; previousDelta = delta; previousRunning = running;
    return output;
  }
  project.reset = () => { previousRows = previousDelta = previousRunning = undefined; output = []; model = null; cache = new Map(); };
  return project;
}

/** Pure convenience entry point; keep a projector instance for streaming UIs. */
export function buildTranscript(rows, options) {
  return createTranscriptProjector()(rows, options);
}
