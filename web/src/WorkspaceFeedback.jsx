import { AlertCircle, ArrowRight, RefreshCw, Settings2 } from "lucide-react";
import { Button } from "./ui.jsx";

export function ConnectionNotice({ title, message, onRetry, busy = false }) {
  return (
    <section className="connection-notice" role="status" aria-live="polite" aria-busy={busy}>
      <AlertCircle size={17} aria-hidden="true" />
      <div className="connection-notice__body">
        <div className="connection-notice__title">{title}</div>
        <p className="connection-notice__message">{message || "请检查连接后重试。"}</p>
      </div>
      <Button size="1" variant="soft" onClick={onRetry} disabled={busy}>
        <RefreshCw size={13} aria-hidden="true" />{busy ? "正在重试" : "重试"}
      </Button>
    </section>
  );
}

export function WorkspaceEmptyState({ conversation, loading, live, onNew, onSettings }) {
  const connecting = loading || live === "connecting";
  const title = connecting ? "正在连接对话" : "从一个问题开始";
  const description = connecting ? "正在加载，请稍候。"
    : "在下方输入消息即可开始。对话本身就是执行记录：模型、推理深度和文件都随这条对话保存。";
  return (
    <section className="empty-state" aria-busy={connecting}>
      <span className="empty-state__eyebrow">HARNESS / 对话</span>
      <h1 className="empty-state__title">{title}</h1>
      <p className="empty-state__description">{description}</p>
      {!connecting ? <div className="empty-state__actions">
        {!conversation ? <Button variant="solid" onClick={onNew}>新建对话 <ArrowRight size={14} aria-hidden="true" /></Button> : null}
        <Button variant="ghost" onClick={onSettings}><Settings2 size={14} aria-hidden="true" />配置模型</Button>
      </div> : null}
    </section>
  );
}
