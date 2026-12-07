import { useEffect, useState } from "react";
import { motion } from "motion/react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Box, Text } from "./ui.jsx";
import { Brain, ChevronRight } from "lucide-react";

/* Thinking block: foldable, default comes from Settings → 外观. The preview line
 * keeps the gist visible while collapsed; the full markdown stays one click away.
 * Shared by the main conversation transcript and the subagent detail pane so
 * both stay visually and interactively identical (same icon, same fold model,
 * same appearance setting). */
export default function ThinkingBlock({ text, defaultOpen = true }) {
  const [open, setOpen] = useState(defaultOpen);
  useEffect(() => { setOpen(defaultOpen); }, [defaultOpen]);
  // The folded header is icon-only (brain) so a collapsed block never shows the
  // model's leading newline/blank-line markup as a stray line of text. The
  // preview lives in the tooltip instead.
  const preview = String(text || "").replace(/\s+/g, " ").trim();
  return (
    <motion.div initial={{ opacity: 0, y: 2 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.12 }}
                className="thinking-block">
      <button type="button" className="thinking-head" aria-expanded={open}
              aria-label={open ? "收起思考过程" : "展开思考过程"}
              title={!open && preview ? preview.slice(0, 240) : undefined}
              onClick={() => setOpen((v) => !v)}>
        <ChevronRight size={11} className="tool-call__chev" style={{ transform: open ? "rotate(90deg)" : "none" }} />
        <Brain size={12} color="var(--c-ink-3)" aria-hidden="true" />
        <Text size="1" color="gray" weight="medium">思考过程</Text>
      </button>
      {open ? (
        <Box className="md thinking" style={{ padding: "0 10px 8px" }}>
          <Markdown remarkPlugins={[remarkGfm]}>{text || ""}</Markdown>
        </Box>
      ) : null}
    </motion.div>
  );
}
