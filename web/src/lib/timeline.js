const lastIndex = (rows, predicate) => rows.findLastIndex(predicate);
const replace = (rows, index, value) => rows.map((row, i) => i === index ? value : row);
function approval(body, key, ts) {
  let data = {};
  try { data = JSON.parse(body || "{}"); } catch { /* Preserve raw content below. */ }
  return { type: "approval", key, pendingId: data?.pending_id, tool: data?.tool || "",
    input: typeof data?.input === "string" ? data.input : JSON.stringify(data?.input ?? body ?? {}, null, 2), decided: false, ts };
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
        return [...rows, { type: "msg", key, role: "notice", text: (a.summary || "").split("\n")[0], isError: !!a.is_error, ts: a.ts }];
      }
      if (a.kind === "user") {
        // 附件消息的 detail 是 {text, attachments} JSON；图片缩略由行渲染器拼 URL。
        // 插队消息额外带 insert/insert_state，气泡上会标注「插队」。
        let text = body, attachments = [], insert = "";
        if (body.startsWith("{")) {
          try {
            const j = JSON.parse(body);
            if (typeof j.text === "string") { text = j.text; attachments = Array.isArray(j.attachments) ? j.attachments : []; }
            if (typeof j.insert === "string") insert = j.insert;
          } catch { /* 纯文本以 { 开头时按原文 */ }
        }
        return [...rows, { type: "msg", key, seq, role: "user", text, attachments, insert, isError: !!a.is_error, ts: a.ts }];
      }
      return [...rows, { type: "msg", key, seq, role: a.kind === "thinking" ? "thinking" : "assistant", text: body, isError: !!a.is_error, ts: a.ts }];
    }
    case "tool_use": return [...rows, { type: "tool", key, callId, name: a.tool || "工具", args: body, done: false, ts: a.ts }];
    case "tool_result": {
      const i = lastIndex(rows, r => r.type === "tool" && r.callId === callId);
      const row = i < 0 ? { type: "tool", key, callId, name: "工具结果", args: "", ts: a.ts } : rows[i];
      const result = { ...row, resultKey: key, done: true, result: body, isError: !!a.is_error, endTs: a.ts };
      return i < 0 ? [...rows, result] : replace(rows, i, result);
    }
    case "intercept_request": return [...rows, approval(body, key, a.ts)];
    // 插队送达回执：以居中分界行显示精确的送达点（工具边界 / 新一轮）。
    case "steer_ack": {
      let boundary = "";
      try { boundary = JSON.parse(body || "{}")?.boundary || ""; } catch { /* 以摘要为准 */ }
      const fallback = boundary === "new-turn" ? "插队指令已作为新一轮执行" : "插队指令已送达（工具边界）";
      return [...rows, { type: "msg", key, role: "notice", text: a.summary || fallback, ts: a.ts }];
    }
    // 上下文压缩：SDK 只在历史真的变化后回调，渲染成一条居中过程行，
    // 让“模型忘了”有据可查（微压缩清工具结果 / 自动摘要）。
    case "compaction": return [...rows, { type: "msg", key, role: "notice", text: a.summary || "上下文已压缩", ts: a.ts }];
    default: return rows;
  }
}
