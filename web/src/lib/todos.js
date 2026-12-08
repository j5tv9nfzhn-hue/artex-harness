/** Summarize a TodoWrite list for the progress strip. Pure (unit-tested). */
export function summarizeTodos(todos) {
  const list = Array.isArray(todos) ? todos : [];
  let done = 0;
  let current = null;
  for (const t of list) {
    if (!t || typeof t.content !== "string") continue;
    if (t.status === "completed") done += 1;
    else if (t.status === "in_progress" && !current) current = t;
  }
  return { total: list.length, done, current };
}
