const lastIndex = (rows, predicate) => rows.findLastIndex(predicate);
const replace = (rows, index, value) => rows.map((row, i) => i === index ? value : row);
function approval(body, key) {
  let data = {};
  try { data = JSON.parse(body || "{}"); } catch { /* Preserve raw content below. */ }
  return { type: "approval", key, pendingId: data?.pending_id, tool: data?.tool || "",
    input: typeof data?.input === "string" ? data.input : JSON.stringify(data?.input ?? body ?? {}, null, 2), decided: false };
}

/** AG-UI projection shared by the subscriber and regression tests. */
export function applyEvent(rows, ev) {
  const key = (suffix) => ev.seq ? `${ev.seq}-${suffix}` : `${rows.length}-${suffix}`;
  const upsert = (index, value) => index < 0 ? [...rows, value] : replace(rows, index, value);
  switch (ev.type) {
    case "STEP_STARTED": {
      if (rows.at(-1)?.type === "turn") return rows;
      return [...rows, { type: "turn", key: key("t"), label: ev.stepName || "本轮" }];
    }
    case "TEXT_MESSAGE_START": {
      const i = lastIndex(rows, r => r.type === "msg" && r.msgId === ev.messageId);
      return upsert(i, { type: "msg", key: key("m"), role: ev.role || "assistant", text: "", msgId: ev.messageId, isError: ev.status === "error" });
    }
    case "TEXT_MESSAGE_CONTENT": {
      const i = lastIndex(rows, r => r.type === "msg" && r.msgId === ev.messageId);
      const row = i < 0 ? { type: "msg", key: key("m"), role: "assistant", text: "", msgId: ev.messageId } : rows[i];
      return upsert(i, { ...row, text: row.text + (ev.delta || "") });
    }
    case "TOOL_CALL_START": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === ev.toolCallId);
      return upsert(i, { type: "tool", key: key("x"), callId: ev.toolCallId, name: ev.toolCallName || "工具", args: "", done: false });
    }
    case "TOOL_CALL_ARGS": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === ev.toolCallId);
      return i < 0 ? rows : replace(rows, i, { ...rows[i], args: rows[i].args + (ev.delta || "") });
    }
    case "TOOL_CALL_END": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === ev.toolCallId);
      return i < 0 ? rows : replace(rows, i, { ...rows[i], done: true });
    }
    case "TOOL_CALL_RESULT": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === ev.toolCallId);
      const row = i < 0 ? { type: "tool", key: key("x"), callId: ev.toolCallId, name: "工具结果", args: "" } : rows[i];
      return upsert(i, { ...row, done: true, result: ev.content ?? "", isError: ev.status === "error" });
    }
    case "INTERCEPT_REQUEST": {
      const row = approval(ev.content, key("ap"));
      const i = lastIndex(rows, r => r.type === "approval" && row.pendingId != null && r.pendingId === row.pendingId);
      return i < 0 ? [...rows, row] : rows;
    }
    default: return rows;
  }
}

/** Conversation activities are already complete rows; duplicate polls are safe. */
export function applyActivity(rows, a) {
  const seq = a.seq ?? a.id;
  const key = `a${seq}`;
  if (seq != null && rows.some(r => r.key === key || r.resultKey === key)) return rows;
  const callId = a.tool_use_id || key;
  const body = a.detail && String(a.detail).trim() ? a.detail : (a.summary || "");
  switch (a.kind) {
    case "text": case "result": case "user": case "thinking": {
      // 终态通知（用户暂停/运行中断/调用失败/达上限）渲染为居中分界行：
      // 只取摘要首行（含动态错误内容），完整诊断留在 detail 里可展开看。
      if (a.kind === "result" && /^(用户暂停了对话|运行已中断|调用失败|已达运行上限)/.test(a.summary || "")) {
        return [...rows, { type: "msg", key, role: "notice", text: (a.summary || "").split("\n")[0], isError: !!a.is_error }];
      }
      return [...rows, { type: "msg", key, role: a.kind === "user" ? "user" : a.kind === "thinking" ? "thinking" : "assistant", text: body, isError: !!a.is_error }];
    }
    case "tool_use": return [...rows, { type: "tool", key, callId, name: a.tool || "工具", args: body, done: false }];
    case "tool_result": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === callId);
      const row = i < 0 ? { type: "tool", key, callId, name: "工具结果", args: "" } : rows[i];
      const result = { ...row, resultKey: key, done: true, result: body, isError: !!a.is_error };
      return i < 0 ? [...rows, result] : replace(rows, i, result);
    }
    case "intercept_request": return [...rows, approval(body, key)];
    default: return rows;
  }
}
