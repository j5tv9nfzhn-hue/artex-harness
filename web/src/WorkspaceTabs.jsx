import { useMemo } from "react";
import { Plus, X } from "lucide-react";

/* Opening a workspace tab selects its view; it never interrupts a running turn.
 * Selection and close are sibling native buttons, both keyboard accessible. */
const statusColor = (s) =>
  s === "running" ? "var(--c-status-awaiting)"
    : s === "done" || s === "achieved" ? "var(--c-status-ok)"
    : s === "failed" || s === "timeout" ? "var(--c-status-bad)"
    : "var(--c-ink-4)";
const statusLabel = (s) => s === "running" ? "运行中"
  : s === "done" || s === "achieved" ? "已完成"
    : s === "failed" || s === "timeout" ? "失败" : "";

export default function WorkspaceTabs({ open, active, onPick, onClose, onNew, pendingByTask = {} }) {
  const list = useMemo(() => open || [], [open]);
  if (!list.length) return null;

  function navigate(event, index) {
    let next;
    if (event.key === "ArrowRight") next = (index + 1) % list.length;
    else if (event.key === "ArrowLeft") next = (index - 1 + list.length) % list.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = list.length - 1;
    else return;
    event.preventDefault();
    const buttons = event.currentTarget.closest(".wtabs__scroll").querySelectorAll(".wtab-select");
    buttons[next]?.focus();
    onPick(list[next]);
  }

  return (
    <nav className="wtabs" aria-label="已打开的会话">
      <div className="wtabs__scroll">
        {list.map((tab, index) => {
          const id = String(tab.id);
          const isActive = String(active?.id) === id && active?.type === tab.type;
          const n = pendingByTask[id] || 0;
          const title = tab.title || (tab.type === "conv" ? "对话 " : "运行 #") + id;
          const state = n > 0 ? `${n} 个待审批` : statusLabel(tab.status);
          return (
            <div key={tab.type + ":" + id} className={"wtab" + (isActive ? " active" : "")}>
              <button type="button" className="wtab-select"
                      aria-current={isActive ? "page" : undefined}
                      aria-label={title + (state ? `，${state}` : "")}
                      onClick={() => onPick(tab)} onKeyDown={(event) => navigate(event, index)}
                      title={`${title} · ${tab.type === "conv" ? "对话" : "HARNESS 运行"}${state ? ` · ${state}` : ""}`}>
                <span aria-hidden="true" className="wtab-dot" style={{ background: n > 0 ? "var(--c-status-awaiting)" : statusColor(tab.status) }} />
                <span className="wtab-title">{title}</span>
              </button>
              <button type="button" className="wtab-x" aria-label={`关闭标签：${title}`}
                      title="关闭标签" onClick={() => onClose(tab)}><X size={12} /></button>
            </div>
          );
        })}
        <button type="button" className="wtab wtab--new" onClick={onNew} aria-label="新建标签" title="新建对话">
          <Plus size={15} />
        </button>
      </div>
    </nav>
  );
}
