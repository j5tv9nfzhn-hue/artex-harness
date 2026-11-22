/** Read JSON SSE frames without assuming network chunks line up with frames. */
export async function* readSSE(body, { signal, maxFrameSize = 4 * 1024 * 1024 } = {}) {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let line = "", data = [], frameSize = 0, afterCR = false;
  const abort = () => { void reader.cancel().catch(() => {}); };
  signal?.addEventListener("abort", abort, { once: true });
  if (signal?.aborted) abort();

  const finishLine = () => {
    if (line === "") {
      if (!data.length) return undefined;
      const raw = data.join("\n");
      data = []; frameSize = 0;
      try { return JSON.parse(raw); }
      catch { throw new Error("事件流数据格式无效，请重试连接"); }
    }
    if (line.startsWith("data:")) {
      const value = line.slice(5).replace(/^ /, "");
      data.push(value);
      frameSize += value.length;
    }
    line = "";
    return undefined;
  };

  try {
    while (!signal?.aborted) {
      const { value, done } = await reader.read();
      if (signal?.aborted) return;
      const text = done ? decoder.decode() : decoder.decode(value, { stream: true });
      for (const ch of text) {
        if (afterCR) { afterCR = false; if (ch === "\n") continue; }
        if (ch === "\r" || ch === "\n") {
          afterCR = ch === "\r";
          const event = finishLine();
          if (event !== undefined) yield event;
        } else {
          line += ch;
        }
        if (line.length + frameSize > maxFrameSize) throw new Error("单条事件超出显示上限，请重新连接");
      }
      // SSE only dispatches a frame terminated by an empty line. An unfinished
      // EOF is replayed using the last committed activity cursor on reconnect.
      if (done) return;
    }
  } finally {
    signal?.removeEventListener("abort", abort);
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
