import { useEffect, useState } from "react";
import { CheckCircle2, ChevronRight, Circle, ListChecks, LoaderCircle } from "lucide-react";
import { requestJSON } from "./lib/request.js";
import { summarizeTodos } from "./lib/todos.js";

/* 待办进度条：贴在输入框上方，实时反映模型 TodoWrite 维护的计划。
 * 无待办时整条隐藏（不占视觉空间）；有待办时默认展开，可折叠（记忆在本地）。
 * 状态图标与主对话流一致：未开始=空心圆、进行中=转圈、完成=绿勾+删除线。 */
export default function TodoStrip({ convId, taskId, generating = false }) {
  const [items, setItems] = useState([]);
  const [open, setOpen] = useState(() => {
    try { return localStorage.getItem("artex.todoOpen") !== "collapsed"; } catch { return true; }
  });
  const toggle = () => {
    setOpen((v) => {
      try { localStorage.setItem("artex.todoOpen", v ? "collapsed" : "open"); } catch { /* ignore */ }
      return !v;
    });
  };

  const endpoint = convId
    ? `/api/conversations/${encodeURIComponent(convId)}/todos`
    : taskId ? `/api/tasks/${encodeURIComponent(taskId)}/todos` : "";

  useEffect(() => { setItems([]); }, [endpoint]);
  useEffect(() => {
    if (!endpoint) return;
    let dead = false;
    let seq = 0;
    const load = async () => {
      const mine = ++seq;
      try {
        const d = await requestJSON(endpoint);
        if (!dead && mine === seq) setItems(Array.isArray(d?.todos) ? d.todos : []);
      } catch { /* 进度条是补充信息，失败不打扰主对话 */ }
    };
    load();
    const id = setInterval(load, generating ? 2000 : 4000);
    return () => { dead = true; clearInterval(id); };
  }, [endpoint, generating]);

  const { total, done, current } = summarizeTodos(items);
  if (!total) return null;
  const pct = Math.round((done / total) * 100);

  return (
    <div className="todo-seat">
      <div className="todo-strip">
        <button type="button" className="todo-head" aria-expanded={open} onClick={toggle}>
          <ListChecks size={13} aria-hidden="true" />
          <span className="todo-head__title">进度 {done}/{total}</span>
          <span className="todo-bar" aria-hidden="true"><i style={{ width: pct + "%" }} /></span>
          {current ? <span className="todo-head__current">{current.content}</span> : null}
          <ChevronRight size={12} className="todo-head__chev" style={{ transform: open ? "rotate(90deg)" : "none" }} aria-hidden="true" />
        </button>
        {open ? (
          <ul className="todo-list">
            {items.map((t, i) => (
              <li key={i} className={`todo-item todo-item--${t.status || "pending"}`}>
                {t.status === "completed"
                  ? <CheckCircle2 size={13} className="todo-item__icon todo-item__icon--done" aria-hidden="true" />
                  : t.status === "in_progress"
                    ? <LoaderCircle size={13} className="spin todo-item__icon todo-item__icon--active" aria-hidden="true" />
                    : <Circle size={13} className="todo-item__icon" aria-hidden="true" />}
                <span className="todo-item__text">{t.content}</span>
              </li>
            ))}
          </ul>
        ) : null}
      </div>
    </div>
  );
}
