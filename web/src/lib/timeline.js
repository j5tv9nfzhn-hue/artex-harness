const EMPTY = Object.freeze([]);
const CHANGES = Symbol("activity changes");
const PREVIEW = Symbol("preview anchor");
const TERMINAL = new Set(["completed", "failed", "cancelled", "denied"]);
const TERMINAL_NOTICE = /^(用户暂停了对话|运行已中断|调用失败|已达运行上限)/;
const own = (value, key) => Object.prototype.hasOwnProperty.call(value, key);
const same = (a, b) => a === b || (!!a && !!b && Object.keys(a).length === Object.keys(b).length && Object.keys(a).every(key => a[key] === b[key]));
const text = value => typeof value === "string" ? value : value == null ? "" : JSON.stringify(value, null, 2);
const seqOf = a => a.seq ?? a.id;
const revisionOf = value => value != null && Number(value) > 0 ? Number(value) : null;
const seqToken = seq => String(seq);
const before = (a, b) => Number(a) - Number(b);

/** Metadata and structured details have appeared as both objects and JSON strings. */
export function parseActivityObject(value) {
  if (value && typeof value === "object" && !Array.isArray(value)) return value;
  if (typeof value !== "string") return {};
  try {
    const parsed = JSON.parse(value);
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : {};
  } catch { return {}; /* Plain text remains available on the normalized row. */ }
}

export function isDelegationNotification(value) {
  return /<task-notification\b/i.test(String(value || ""));
}

function event(a) {
  const metadata = parseActivityObject(a.metadata);
  const body = a.detail != null && text(a.detail).trim() ? text(a.detail) : text(a.summary);
  const data = parseActivityObject(a.detail);
  const insert = data.insert || metadata.insert || "";
  const origin = metadata.origin || (a.kind === "user"
    ? isDelegationNotification(data.text ?? body) ? "delegation" : insert ? "steer" : "human"
    : "system");
  const status = metadata.status === "canceled" ? "cancelled" : metadata.status;
  return { ...a, seq: seqOf(a), revision: revisionOf(a.revision ?? metadata.revision), metadata, body, data, insert, origin, status };
}

function legacyBoundary(e) {
  return e.kind === "turn_started" || (e.kind === "steer_ack" && (e.data.boundary || e.metadata.boundary) === "new-turn") ||
    (e.kind === "user" && e.origin === "human" && !e.insert);
}

function scopeOf(e, boundaries) {
  if (e[PREVIEW]) return e[PREVIEW].scope;
  if (e.revision != null) return `r:${e.revision}`;
  let low = 0, high = boundaries.length;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (Number(boundaries[mid]) <= Number(e.seq)) low = mid + 1;
    else high = mid;
  }
  return low ? `legacy:${boundaries[low - 1]}` : "legacy:head";
}

function baseRow(e) {
  const itemId = e.metadata.item_id || e.item_id || null;
  return {
    key: itemId ? `i:${itemId}` : `a${e.seq}`, kind: e.kind, seq: e.seq, ts: e.ts,
    revision: e.revision, itemId, origin: e.origin, status: e.status || "completed",
    isError: !!e.is_error || e.status === "failed" || e.status === "denied", summary: e.summary || "", detail: e.body,
    ...(e.metadata.reason ? { reason: e.metadata.reason } : {}),
  };
}

function normalize(e) {
  const row = baseRow(e);
  switch (e.kind) {
    case "user": {
      const notification = e.origin === "delegation" || isDelegationNotification(e.data.text ?? e.body);
      if (notification) return { ...row, type: "notification", text: e.data.text ?? e.body, origin: "delegation" };
      return { ...row, type: "msg", role: "user", text: typeof e.data.text === "string" ? e.data.text : e.body,
        attachments: Array.isArray(e.data.attachments) ? e.data.attachments : EMPTY,
        insert: e.insert, insertState: e.data.insert_state || e.metadata.insert_state || (e.insert ? "queued" : "") };
    }
    case "text": case "thinking": case "result": {
      const terminal = e.kind === "result";
      const notice = terminal && (TERMINAL_NOTICE.test(e.summary || "") || e.status === "cancelled" ||
        (e.status === "failed" && !!e.metadata.reason));
      const status = e.status || (e.is_error ? "failed" : "completed");
      return { ...row, type: "msg", role: notice ? "notice" : e.kind === "thinking" ? "thinking" : "assistant",
        text: notice ? (e.summary || e.body).split("\n")[0] : e.body, status, terminal };
    }
    case "tool_use": case "tool_result": {
      const done = e.kind === "tool_result" || TERMINAL.has(e.status);
      return { ...row, type: "tool", callId: e.tool_use_id || e.metadata.call_id || row.itemId || row.key,
        name: e.tool || e.metadata.tool || (done ? "工具结果" : "工具"), args: done && e.kind !== "tool_use" ? "" : e.body,
        status: e.status || (done ? e.is_error ? "failed" : "completed" : "running"), done,
        ...(done ? { result: e.kind === "tool_result" ? e.body : "", resultKey: `a${e.seq}`, resultSeq: e.seq, endTs: e.ts } : {}) };
    }
    case "intercept_request": {
      const data = { ...e.metadata, ...e.data };
      return { ...row, type: "approval", status: e.status || "pending", pendingId: data.pending_id ?? data.pendingId,
        tool: data.tool || e.tool || "", input: text(data.input ?? e.body), decided: false };
    }
    case "steer_ack": {
      const boundary = e.data.boundary || e.metadata.boundary || "";
      const fallback = boundary === "new-turn" ? "插队指令已作为新一轮执行" : "插队指令已送达（工具边界）";
      return { ...row, type: "msg", role: "notice", text: e.summary || fallback,
        ids: e.data.ids || e.metadata.ids || EMPTY, boundary };
    }
    case "compaction": return { ...row, type: "msg", role: "notice", text: e.summary || e.body || "上下文已压缩" };
    case "turn_started": return { ...row, type: "event", text: e.body, structural: true,
      sourceActivityIds: e.metadata.source_activity_ids || e.data.source_activity_ids || EMPTY };
    default: return { ...row, type: "event", text: e.body };
  }
}

// Arrays carry an immutable, one-generation delta, not a link to the previous
// array: a long stream must not retain every old snapshot through a linked list.
function snapshot(rows, state, changes, version) {
  Object.defineProperty(rows, CHANGES, { value: { lineage: state.lineage, version, previousVersion: state.version, changes } });
  return rows;
}

/** Optional delta for incremental consumers; arbitrary arrays work without it. */
export function getActivityChanges(rows) { return rows?.[CHANGES] || null; }

/** Pure reducer state. Maps are copied at most once per durable batch, never per event. */
export function createTimelineState() {
  const rows = [];
  return {
    lineage: {}, version: 0, rows, projectedRows: rows, draft: null,
    events: new Map(), records: new Map(), items: new Map(), calls: new Map(), users: new Map(), acknowledgements: new Map(),
    usage: new Map(), permissionDecisions: new Map(), closed: new Set(), boundaries: EMPTY,
    previews: new Map(), versions: new Map(), maxSeq: 0, latestRevision: null,
  };
}

function mergeRecord(record, incoming, e) {
  if (!record) return { row: incoming, contentSeq: e.seq, useSeq: e.kind === "tool_use" ? e.seq : null,
    terminalSeq: incoming.done || incoming.terminal ? e.seq : null };
  const old = record.row;
  let row = old, contentSeq = record.contentSeq, useSeq = record.useSeq, terminalSeq = record.terminalSeq;
  if (old.type === "tool" && incoming.type === "tool") {
    row = { ...old };
    if (e.kind === "tool_use" && (useSeq == null || before(e.seq, useSeq) < 0)) {
      Object.assign(row, { name: incoming.name, args: incoming.args, ts: incoming.ts });
      useSeq = e.seq;
    }
    if (incoming.done && (terminalSeq == null || (e.kind === "tool_result" && before(e.seq, terminalSeq) > 0))) {
      Object.assign(row, { done: true, result: incoming.result, resultKey: incoming.resultKey, resultSeq: incoming.resultSeq,
        isError: incoming.isError, status: incoming.status, endTs: incoming.endTs, detail: incoming.detail });
      terminalSeq = e.seq;
    }
  } else if (before(e.seq, contentSeq) > 0 && (!old.terminal || incoming.terminal) &&
    (!TERMINAL.has(old.status) || TERMINAL.has(incoming.status))) {
    row = { ...incoming, key: old.key };
    contentSeq = e.seq;
    if (incoming.terminal) terminalSeq = e.seq;
  }
  // Enrich a result-first placeholder without changing its identity or reviving it.
  if (row !== old || (!old.itemId && incoming.itemId)) {
    row = { ...row, key: old.itemId ? old.key : incoming.itemId ? `i:${incoming.itemId}` : old.key,
      seq: before(old.seq, e.seq) < 0 ? old.seq : e.seq, itemId: old.itemId || incoming.itemId,
      revision: old.revision ?? incoming.revision };
    if (same(old, row)) row = old;
  }
  return { row, contentSeq, useSeq, terminalSeq };
}

function delivered(row, ack) {
  if (!ack || row.type !== "msg" || row.role !== "user") return row;
  const next = { ...row, insertState: "delivered", deliveryBoundary: ack.boundary,
    executionRevision: ack.revision, deliverySeq: ack.seq };
  return same(row, next) ? row : next;
}

function orderedRows(records, previous) {
  const rows = [...records.values()].map(record => record.row).sort((a, b) => before(a.seq, b.seq));
  return rows.length === previous.length && rows.every((row, i) => row === previous[i]) ? previous : rows;
}

function previewRow(draft, scope, anchorSeq, afterKeys) {
  const itemId = draft.item_id || null;
  const row = {
    type: "msg", key: itemId ? `i:${itemId}` : `draft:${draft.revision ?? "legacy"}:${draft.kind}`,
    kind: draft.kind, role: draft.kind === "thinking" ? "thinking" : "assistant", text: draft.text,
    itemId, revision: revisionOf(draft.revision), origin: "system", status: "running", draft: true,
    seq: null, ts: draft.started_at, version: draft.version,
  };
  Object.defineProperty(row, PREVIEW, { value: { scope, anchorSeq, afterKeys } });
  return row;
}

function project(rows, previews, boundaries) {
  if (!previews.size) return rows;
  const insertions = new Map();
  const positions = new Map(rows.map((row, index) => [row.key, index + 1]));
  for (const row of previews.values()) {
    const anchor = row[PREVIEW], startedAt = Date.parse(row.ts);
    let position = rows.length, last = -1;
    for (let i = 0; i < rows.length; i++) {
      const durable = rows[i];
      if (scopeOf(durable, boundaries) !== anchor.scope) continue;
      last = i;
      if (durable.kind === "turn_started") continue;
      const ts = Date.parse(durable.ts);
      const follows = Number.isFinite(startedAt) && Number.isFinite(ts)
        ? ts > startedAt : Number(durable.seq) > anchor.anchorSeq;
      if (follows) { position = i; break; }
    }
    if (position === rows.length && last >= 0) position = last + 1;
    // A newly committed earlier preview can have seq > our original durable
    // cursor. Keep the later segment after those known earlier segment IDs.
    for (const key of anchor.afterKeys || EMPTY) position = Math.max(position, positions.get(key) || 0);
    const list = insertions.get(position) || [];
    list.push(row); insertions.set(position, list);
  }
  const out = [];
  for (let i = 0; i <= rows.length; i++) {
    const list = insertions.get(i);
    if (list) out.push(...list.sort((a, b) => (a.version ?? 0) - (b.version ?? 0)));
    if (i < rows.length) out.push(rows[i]);
  }
  return out;
}

/**
 * Reduce one poll transaction. Durable items always win over its earlier preview
 * snapshot. Missing `draft` preserves it for callers reducing just activities;
 * an explicit null/empty draft, idle, or terminal result clears ephemeral text.
 * Previous states and published rows are never mutated.
 */
export function reduceTimeline(previous, { items = EMPTY, draft, running } = {}) {
  const suppliedDraft = arguments[1] && own(arguments[1], "draft");
  const additions = new Map();
  for (const a of items) {
    const seq = seqOf(a);
    if (seq == null || previous.events.has(seqToken(seq)) || additions.has(seqToken(seq))) continue;
    additions.set(seqToken(seq), event(a));
  }
  let state = previous;
  let changed = new Map();
  if (additions.size) {
    const events = new Map(previous.events);
    for (const [seq, e] of additions) events.set(seq, e);
    const boundaries = [...previous.boundaries];
    let replay = false;
    for (const e of additions.values()) if (legacyBoundary(e)) {
      boundaries.push(e.seq);
      // Only a late legacy boundary needs replay. Ordinary late tool results
      // use indexed identities and never scan/rebuild the existing history.
      if (Number(e.seq) < previous.maxSeq) replay = true;
    }
    boundaries.sort(before);
    const seed = replay ? createTimelineState() : previous;
    state = { ...previous, events, boundaries, records: new Map(seed.records), items: new Map(seed.items), calls: new Map(seed.calls),
      users: new Map(seed.users), acknowledgements: new Map(seed.acknowledgements), usage: new Map(seed.usage),
      permissionDecisions: new Map(seed.permissionDecisions), closed: new Set(seed.closed) };
    const batch = [...(replay ? events : additions).values()].sort((a, b) => before(a.seq, b.seq));
    for (const e of batch) {
      const scope = scopeOf(e, boundaries);
      state.maxSeq = Math.max(state.maxSeq, Number(e.seq) || 0);
      // A queued human can already name a future revision while the previous
      // execution is draining; only execution activity advances preview scope.
      if (e.revision != null && e.kind !== "user") state.latestRevision = Math.max(state.latestRevision || 0, e.revision);
      if (e.kind === "usage") { state.usage.set(scope, e); continue; }
      if (e.kind === "permission_decision") {
        state.permissionDecisions.set(e.metadata.pending_id ?? e.data.pending_id ?? e.seq, e);
        // A replay policy observation is not an operator's approval. Do not set
        // an approval card's `decided` from this event.
        continue;
      }
      const incoming = normalize(e);
      const callKey = incoming.type === "tool" ? `${scope}\0${incoming.callId}` : null;
      const itemKey = incoming.itemId ? `${scope}\0${incoming.itemId}` : null;
      let id = (itemKey && state.items.get(itemKey)) || (callKey && state.calls.get(callKey)) || `a${e.seq}`;
      // A capture's tool_use and tool_result may carry different item IDs. The
      // call index is execution-scoped; a provider reusing call IDs cannot join runs.
      const oldRecord = state.records.get(id);
      let record = mergeRecord(oldRecord, incoming, e);
      if (incoming.type === "msg" && incoming.role === "user") {
        state.users.set(seqToken(e.seq), id);
        record = { ...record, row: delivered(record.row, state.acknowledgements.get(seqToken(e.seq))) };
      }
      if (incoming.kind === "steer_ack") {
        for (const seq of incoming.ids) {
          const token = seqToken(seq), oldAck = state.acknowledgements.get(token);
          if (oldAck && before(oldAck.seq, e.seq) >= 0) continue;
          state.acknowledgements.set(token, incoming);
          const userId = state.users.get(token), userRecord = state.records.get(userId);
          if (userRecord) {
            const row = delivered(userRecord.row, incoming);
            state.records.set(userId, { ...userRecord, row });
            changed.set(userRecord.row.key, { before: userRecord.row, after: row });
          }
        }
      }
      state.records.set(id, record);
      if (itemKey) state.items.set(itemKey, id);
      if (callKey) state.calls.set(callKey, id);
      if (record.row !== oldRecord?.row) changed.set(record.row.key, { before: oldRecord?.row, after: record.row });
      if (e.kind === "result") state.closed.add(scope);
    }
    if (replay) {
      // Reuse unmodified row objects even when a late boundary forced reindexing.
      const oldByKey = new Map(previous.rows.map(row => [row.key, row]));
      for (const [id, record] of state.records) {
        const old = oldByKey.get(record.row.key);
        if (same(old, record.row)) state.records.set(id, { ...record, row: old });
      }
    }
    state.rows = orderedRows(state.records, previous.rows);
  }

  let previews = previous.previews, versions = previous.versions, nextDraft = previous.draft;
  const removePreview = key => {
    if (previews === previous.previews) previews = new Map(previews);
    previews.delete(key);
  };
  for (const [key, row] of previews) {
    const scope = scopeOf(row, state.boundaries);
    if ((row.itemId && state.items.has(`${scope}\0${row.itemId}`)) || state.closed.has(scope) || running === false ||
      (row.revision != null && state.latestRevision != null && row.revision < state.latestRevision)) removePreview(key);
  }
  if (suppliedDraft || running === false) {
    const candidate = running === false || !draft?.text ? null : draft;
    if (!candidate) {
      if (previews.size) previews = new Map();
      nextDraft = null;
    } else {
      const revision = revisionOf(candidate.revision);
      const scope = scopeOf({ revision, seq: state.maxSeq }, state.boundaries);
      const version = Number(candidate.version);
      const watermark = versions.get(scope);
      const stale = (Number.isFinite(version) && watermark != null && version <= watermark) ||
        (revision != null && state.latestRevision != null && revision < state.latestRevision);
      const committed = candidate.item_id && state.items.has(`${scope}\0${candidate.item_id}`);
      if (!stale) {
        if (Number.isFinite(version) && version !== watermark) {
          versions = new Map(versions); versions.set(scope, version);
        }
        if (committed || state.closed.has(scope)) nextDraft = null;
        else {
          nextDraft = same(previous.draft, candidate) ? previous.draft : { ...candidate };
          if (revision != null && (state.latestRevision == null || revision > state.latestRevision)) state = { ...state, latestRevision: revision };
          const key = candidate.item_id ? `i:${candidate.item_id}` : `draft:${candidate.revision ?? "legacy"}:${candidate.kind}`;
          const old = previews.get(key);
          const earlier = old?.[PREVIEW]?.afterKeys || [...previous.previews.values()]
            .filter(value => value.key !== key && scopeOf(value, state.boundaries) === scope).map(value => value.key);
          const row = previewRow(candidate, scope, old?.[PREVIEW]?.anchorSeq ?? state.maxSeq, earlier);
          if (revision != null) for (const [key, value] of previews) if (value.revision != null && value.revision < revision) removePreview(key);
          if (!same(old, row)) {
            if (previews === previous.previews) previews = new Map(previews);
            // Legacy servers have no segment identity; only one such preview can
            // exist. Never manufacture a durable segment from these snapshots.
            if (!row.itemId) for (const [key, value] of previews) if (!value.itemId) previews.delete(key);
            previews.set(row.key, row);
          }
        }
      }
    }
  }
  // A terminal also clears a legacy draft with no item ID when reducing only
  // activities. Composer must not keep timing a preview whose run already ended.
  if (nextDraft) {
    const revision = revisionOf(nextDraft.revision);
    const scope = scopeOf({ revision, seq: state.maxSeq }, state.boundaries);
    if ((nextDraft.item_id && state.items.has(`${scope}\0${nextDraft.item_id}`)) || state.closed.has(scope) ||
      (revision != null && state.latestRevision != null && revision < state.latestRevision)) nextDraft = null;
  }
  const rowsChanged = state.rows !== previous.rows, previewsChanged = previews !== previous.previews;
  let projectedRows = previous.projectedRows, version = previous.version;
  if (rowsChanged || previewsChanged) {
    const next = project(state.rows, previews, state.boundaries);
    if (next.length !== projectedRows.length || next.some((row, i) => row !== projectedRows[i])) {
      version += 1;
      // Deltas expose only row changes, not reducer indexes or raw event payloads.
      const old = new Map(projectedRows.map((row, index) => [row.key, { row, index }]));
      changed = new Map();
      next.forEach((row, index) => {
        const prior = old.get(row.key);
        if (prior?.row !== row || prior.index !== index) changed.set(row.key, { before: prior?.row, after: row, index });
        old.delete(row.key);
      });
      for (const { row } of old.values()) changed.set(row.key, { before: row, after: null });
      projectedRows = next;
      // `rows` may have been published before (e.g. clearing a preview). Never
      // attach a second delta to an old array; use a fresh projected snapshot.
      if (projectedRows === previous.rows || own(projectedRows, CHANGES) || Object.isFrozen(projectedRows)) projectedRows = [...projectedRows];
      snapshot(projectedRows, previous, [...changed.values()], version);
    }
  }
  if (state === previous && !previewsChanged && versions === previous.versions && nextDraft === previous.draft && projectedRows === previous.projectedRows) return previous;
  return { ...state, previews, versions, draft: nextDraft, projectedRows, version };
}

// Compatibility for callers reducing one activity at a time. This is only an
// identity-keyed memo of immutable reducer states, not a shared conversation store.
const compatibleStates = new WeakMap();
export function applyActivity(rows, activity) {
  let state = compatibleStates.get(rows);
  if (!state) {
    state = { ...createTimelineState(), rows, projectedRows: rows };
    // Accept previously normalized arrays too; normal reductions take the indexed
    // fast path and never search rows for a seq, item ID or call ID.
    if (rows.length) {
      const records = new Map(), items = new Map(), calls = new Map(), events = new Map(), users = new Map();
      for (const row of rows) {
        const id = row.key, seq = row.seq ?? Number(String(row.key).replace(/^a/, ""));
        records.set(id, { row, contentSeq: seq, useSeq: row.type === "tool" ? seq : null, terminalSeq: row.done || row.terminal ? row.resultSeq ?? seq : null });
        events.set(seqToken(seq), { seq });
        if (row.resultSeq != null) events.set(seqToken(row.resultSeq), { seq: row.resultSeq });
        const scope = scopeOf({ ...row, seq }, EMPTY);
        if (row.itemId) items.set(`${scope}\0${row.itemId}`, id);
        if (row.callId) calls.set(`${scope}\0${row.callId}`, id);
        if (row.role === "user") users.set(seqToken(seq), id);
      }
      state = { ...state, rows, projectedRows: rows, records, items, calls, events, users };
    }
  }
  const next = reduceTimeline(state, { items: [activity] });
  compatibleStates.set(next.rows, next);
  return next.rows;
}
