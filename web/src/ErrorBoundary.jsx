import { Component } from "react";
import { Button } from "./ui.jsx";

/** Keep a broken inspector from taking the entire workspace down. */
export default class ErrorBoundary extends Component {
  state = { error: null };
  static getDerivedStateFromError(error) { return { error }; }
  componentDidCatch(error, info) { console.error("[workspace] Render failed", error, info.componentStack); }
  componentDidUpdate(previous) {
    if (this.state.error && previous.resetKey !== this.props.resetKey) this.setState({ error: null });
  }
  render() {
    if (!this.state.error) return this.props.children;
    const panel = this.props.panel;
    const moduleFailure = /dynamically imported module|importing a module|loading chunk|chunkloaderror|module script/i.test(String(this.state.error?.message));
    return (
      <section className={panel ? "subpanel panel-error-boundary" : "app-error-boundary"} role="alert">
        <div className="empty-state">
          <span className="empty-state__eyebrow">HARNESS</span>
          <h2 className="empty-state__title">{panel ? "这个面板暂时无法显示" : "界面遇到了问题"}</h2>
          <p className="empty-state__description">{moduleFailure ? "此视图的资源未能加载。请检查连接后刷新页面，再次打开。" : panel ? "可以重新打开面板，其他面板仍可使用。" : "请重试显示界面。问题持续时，可刷新页面重新连接。"}</p>
          <div className="empty-state__actions">
            {moduleFailure ? <Button variant="soft" onClick={() => location.reload()}>刷新以重新加载</Button> : <Button variant="soft" onClick={() => this.setState({ error: null })}>重试显示</Button>}
            {this.props.onClose ? <Button variant="ghost" onClick={this.props.onClose}>关闭面板</Button> : !moduleFailure ? <Button variant="ghost" onClick={() => location.reload()}>刷新页面</Button> : null}
          </div>
        </div>
      </section>
    );
  }
}
