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
      const line = String(row.text || "")
        .split(/\r?\n/)
        .map((s) => s.trim())
        .find(Boolean);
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
  if (!row) return stats;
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

export function isUserBoundary(row) {
  return row?.type === "msg" && row.role === "user";
}

export function isAssistantText(row) {
  return row?.type === "msg" && row.role === "assistant";
}

/**
 * Consecutive calls to the same tool become one line ("Bash × 6").
 * Kept as a separate pass so process grouping sees the same compact rows the
 * transcript used before.
 */
export function groupToolRuns(rows) {
  const out = [];
  for (const row of rows) {
    if (row.type !== "tool") {
      out.push(row);
      continue;
    }
    const last = out[out.length - 1];
    if (last && last.type === "toolgroup" && last.name === row.name) {
      out[out.length - 1] = { ...last, items: [...last.items, row], endTs: row.endTs || row.ts };
      continue;
    }
    if (last && last.type === "tool" && last.name === row.name) {
      out[out.length - 1] = {
        type: "toolgroup",
        key: `g:${last.key}`,
        name: row.name,
        items: [last, row],
        ts: last.ts,
        endTs: row.endTs || row.ts,
      };
      continue;
    }
    out.push(row);
  }
  return out;
}

function makeProcessGroup(items) {
  return {
    type: "process",
    key: `process:${items[0].key}`,
    items,
    stats: summarizeRows(items),
    preview: processPreview(items),
    running: false,
  };
}

/**
 * Fold consecutive process rows, leaving every non-process row in place.
 * A single process row is not worth a group: it keeps its own renderer.
 */
export function buildProcessBlocks(rows, { running = false } = {}) {
  const blocks = [];
  let items = null;
  const flush = () => {
    if (!items) return;
    if (items.length === 1) blocks.push(items[0]);
    else blocks.push(makeProcessGroup(items));
    items = null;
  };
  for (const row of rows) {
    if (isProcessRow(row)) {
      if (!items) items = [];
      items.push(row);
      continue;
    }
    flush();
    blocks.push(row);
  }
  flush();
  if (running && blocks.length) {
    const last = blocks[blocks.length - 1];
    if (last.type === "process") last.running = true;
  }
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
  for (let i = rows.length - 1; i >= 0; i -= 1) {
    const n = parseTimestamp(rows[i]?.endTs ?? rows[i]?.ts);
    if (n !== null) return n;
  }
  return null;
}

function buildTurn(turn, index, total, running) {
  const turnRunning = index === total - 1 && running;
  const body = turn.body;
  // The last assistant text is only the final answer when no process row follows
  // it. A body text followed by more thinking/tools is mid-turn narration: fold
  // it and the later process rows into the worklog. Treating it as the tail made
  // every subsequent tool/thinking row render individually, reverting to the
  // pre-grouping interaction.
  let lastProcess = -1;
  let lastAssistant = -1;
  for (let i = 0; i < body.length; i += 1) {
    if (isProcessRow(body[i])) lastProcess = i;
    if (isAssistantText(body[i])) lastAssistant = i;
  }
  if (lastAssistant < lastProcess) lastAssistant = -1;
  const workRows = lastAssistant >= 0 ? body.slice(0, lastAssistant) : body;
  const tail = lastAssistant >= 0 ? body.slice(lastAssistant) : [];
  // Approval cards are blocking UI: never hide one behind a worklog fold.
  const foldable =
    workRows.some(isProcessRow) && !workRows.some((row) => row.type === "approval");
  const startedAt = turn.startedAt ?? firstTimestamp([turn.header, ...body]);
  const endedAt = turnRunning ? null : lastTimestamp(body) ?? startedAt;

  if (!foldable) {
    return {
      type: "turnlog",
      key: turn.key,
      header: turn.header,
      work: null,
      blocks: buildProcessBlocks(body, { running: turnRunning }),
      tail: [],
      running: turnRunning,
      startedAt,
      endedAt,
    };
  }

  const work = {
    type: "turnwork",
    key: `turnwork:${turn.key}`,
    blocks: buildProcessBlocks(workRows, { running: turnRunning }),
    stats: summarizeRows(workRows),
    running: turnRunning,
    startedAt,
    endedAt,
  };
  return {
    type: "turnlog",
    key: turn.key,
    header: turn.header,
    work,
    blocks: [],
    tail,
    running: turnRunning,
    startedAt,
    endedAt,
  };
}

/**
 * Raw activity rows -> virtual-list rows. `running` is the conversation state,
 * not a per-row flag: only the last turn can still be growing.
 */
export function buildTranscript(rows, { running = false } = {}) {
  const grouped = groupToolRuns(rows);
  const turns = [];
  let current = null;
  for (const row of grouped) {
    if (isUserBoundary(row)) {
      current = {
        key: `turn:${row.key}`,
        header: row,
        body: [],
        startedAt: parseTimestamp(row.ts),
      };
      turns.push(current);
      continue;
    }
    if (!current) {
      current = {
        key: "turn:head",
        header: null,
        body: [],
        startedAt: parseTimestamp(row.ts),
      };
      turns.push(current);
    }
    current.body.push(row);
  }
  return turns.map((turn, index) => buildTurn(turn, index, turns.length, running));
}
