/** Locate a durable activity in the *projected* tree, never by revision alone. */
export function activityLocation(rows, activityId, scope) {
  const id = String(activityId);
  const visit = (row, disclosures = []) => {
    if (!row) return null;
    if (row.type === "turnlog") {
      const header = visit(row.header, disclosures);
      if (header) return header;
      if (row.work) {
        const keys = [...disclosures, `${scope}:turnwork:${row.work.key}`];
        for (const block of row.work.blocks) { const found = visit(block, keys); if (found) return found; }
      }
      for (const block of [...(row.blocks || []), ...(row.tail || [])]) { const found = visit(block, disclosures); if (found) return found; }
      return null;
    }
    if (row.type === "process" || row.type === "toolgroup") {
      const keys = [...disclosures, `${scope}:${row.type}:${row.key}`];
      for (const item of row.items || []) { const found = visit(item, keys); if (found) return found; }
      return null;
    }
    if (row.structural || row.type === "boundary" || row.draft) return null;
    if (String(row.seq) !== id && String(row.resultSeq) !== id) return null;
    const suffix = row.type === "tool" ? `tool:${row.key}` : row.type === "approval" ? `approval:${row.key}`
      : row.type === "notification" ? `task:${row.key}` : row.role === "thinking" ? row.key
      : row.role === "notice" || row.type === "event" ? `notice:${row.key}` : null;
    return { key: row.role === "thinking" ? `${scope}:${row.key}` : row.key,
      disclosures: suffix ? [...disclosures, `${scope}:${suffix}`] : disclosures };
  };
  for (let index = 0; index < rows.length; index++) {
    const found = visit(rows[index]);
    if (found) return { ...found, index };
  }
  return null;
}
