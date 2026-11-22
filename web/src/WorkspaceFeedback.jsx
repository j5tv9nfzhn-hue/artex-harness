import { AlertCircle, ArrowRight, RefreshCw, Settings2 } from "lucide-react";
import { Button } from "./ui.jsx";

export function ConnectionNotice({ title, message, onRetry, busy = false }) {
  return (
    <section className="connection-notice" role="status" aria-live="polite">
      <AlertCircle size={17} aria-hidden="true" />
      <div className="connection-notice__body">
        <div className="connection-notice__title">{title}</div>
        <p className="connection-notice__message">{message}</p>
      </div>
      <Button size="1" variant="soft" onClick={onRetry} disabled={busy}>
        <RefreshCw size={13} aria-hidden="true" />{busy ? "正在重试" : "重试"}
      </Button>
    </section>
  );
}

export function WorkspaceEmptyState({ selected, conversation, loading, live, onNew, onSettings }) {
  const connecting = loading || live === "connecting";
  const title = connecting ? "正在连接会话" : conversation ? "从一个问题开始" : selected ? "执行过程将在这里展开" : "准备好，开始下一次探索";
  const description = connecting ? "正在读取会话与运行记录，请稍候。"
    : conversation ? "在下方输入你的问题。思考、工具调用和回复会按顺序记录在这里。"
    : selected ? "任务开始后，这里会显示每一轮思考、工具调用与执行结果。"
    : "新建一段对话，或从侧栏选择已有运行。目标、过程与结果，都留在当前会话。";
  return (
    <section className="empty-state" aria-busy={connecting}>
      <span className="empty-state__eyebrow">HARNESS / 会话</span>
      <h1 className="empty-state__title">{title}</h1>
      <p className="empty-state__description">{description}</p>
      {!selected && !connecting ? <div className="empty-state__actions">
        <Button variant="solid" onClick={onNew}>新建对话 <ArrowRight size={14} aria-hidden="true" /></Button>
        <Button variant="ghost" onClick={onSettings}><Settings2 size={14} aria-hidden="true" />配置模型</Button>
      </div> : null}
    </section>
  );
}
