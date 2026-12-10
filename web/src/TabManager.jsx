import { useCallback, useEffect, useRef, useState } from "react";
import { Box, Flex, IconButton, Separator, Text, Tooltip } from "./ui.jsx";
import { X, Users, Wrench, Globe, Settings, FileText, GitBranch } from "lucide-react";
import { nextActiveAfterClose } from "./lib/tabs.js";

// 面板类型定义
export const PANEL_TYPES = {
  SUBAGENTS: "subagents",
  SUBAGENT_DETAIL: "subagent_detail",
  WORKBENCH: "workbench",
  BROWSER: "browser",
  SYSTEM: "system",
  SETTINGS: "settings",
  FINDINGS: "findings",
  TRAJECTORY: "trajectory"
};

// 面板图标映射
const PANEL_ICONS = {
  [PANEL_TYPES.SUBAGENTS]: Users,
  [PANEL_TYPES.SUBAGENT_DETAIL]: Users,
  [PANEL_TYPES.WORKBENCH]: Wrench,
  [PANEL_TYPES.BROWSER]: Globe,
  [PANEL_TYPES.SYSTEM]: Settings,
  [PANEL_TYPES.SETTINGS]: Settings,
  [PANEL_TYPES.FINDINGS]: FileText,
  [PANEL_TYPES.TRAJECTORY]: GitBranch
};

// 面板标题映射
const PANEL_TITLES = {
  [PANEL_TYPES.SUBAGENTS]: "子智能体",
  [PANEL_TYPES.SUBAGENT_DETAIL]: (data) => data?.name || "子代理详情",
  [PANEL_TYPES.WORKBENCH]: "工作台",
  [PANEL_TYPES.BROWSER]: "浏览器",
  [PANEL_TYPES.SYSTEM]: "系统",
  [PANEL_TYPES.SETTINGS]: "设置",
  [PANEL_TYPES.FINDINGS]: "发现",
  [PANEL_TYPES.TRAJECTORY]: "轨迹"
};

// 标签页定义
export class Tab {
  constructor(type, data = {}) {
    this.id = `tab_${Date.now()}_${Math.random().toString(36).slice(2)}`;
    this.type = type;
    this.data = data; // 面板特定数据，如子代理ID、对话ID等
    this.createdAt = Date.now();
    this.title = this._computeTitle();
    this.icon = PANEL_ICONS[type] || Users;
  }

  _computeTitle() {
    if (typeof PANEL_TITLES[this.type] === 'function') {
      return PANEL_TITLES[this.type](this.data);
    }
    return PANEL_TITLES[this.type] || this.type;
  }

  // 更新标题（当数据变化时）
  updateTitle() {
    this.title = this._computeTitle();
  }

  // 判断是否相等
  equals(other) {
    if (!other) return false;
    if (this.type !== other.type) return false;

    // 对于子代理详情标签，检查子代理ID是否相同
    if (this.type === PANEL_TYPES.SUBAGENT_DETAIL) {
      return this.data?.agentId === other.data?.agentId &&
             this.data?.delegationId === other.data?.delegationId;
    }

    // 对于其他面板，检查对话ID是否相同
    return this.data?.convId === other.data?.convId;
  }
}

// 标签页管理器组件
export function TabBar({ tabs = [], activeTabId, onSelectTab, onCloseTab, onCloseAll }) {
  const barRef = useRef(null);
  const activeRef = useRef(null);
  // Keep the top strip's viewport on the active tab. Without this, closing a
  // tab while the strip is scrolled leaves the old scroll offset behind (the
  // newly active tab can sit outside the visible area, so the top looks like it
  // "stayed" where the closed tab was).
  useEffect(() => {
    const bar = barRef.current;
    const el = activeRef.current;
    if (!bar || !el) return;
    const b = bar.getBoundingClientRect();
    const r = el.getBoundingClientRect();
    if (r.left < b.left) bar.scrollLeft = Math.max(0, bar.scrollLeft - (b.left - r.left) - 6);
    else if (r.right > b.right) bar.scrollLeft += (r.right - b.right) + 6;
  }, [activeTabId, tabs.length]);

  if (tabs.length === 0) return null;

  return (
    <Flex ref={barRef} className="tab-bar" align="center" gap="1" px="2" py="1" style={{
      borderBottom: "1px solid var(--c-border-1)",
      background: "var(--c-canvas)",
      overflowX: "auto",
      overflowY: "hidden",
      flexShrink: 0
    }}>
      {tabs.map((tab) => {
        const isActive = tab.id === activeTabId;
        const Icon = tab.icon;
        return (
          <Flex key={tab.id} ref={isActive ? activeRef : null} align="center" gap="1" style={{ flexShrink: 0 }}>
            {/* 外层必须是 div：关闭按钮是 <button>，HTML 不允许 button 嵌套 button。 */}
            <div
              role="tab"
              aria-selected={isActive}
              tabIndex={0}
              className={`ui-btn ${isActive ? "ui-btn--soft" : "ui-btn--ghost"} ui-btn--1`}
              style={{
                padding: "0 8px 0 6px",
                borderRadius: 6,
                fontSize: "var(--fs-ui-1)",
                fontWeight: isActive ? 500 : 400,
                cursor: "pointer"
              }}
              onClick={() => onSelectTab(tab.id)}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") { e.preventDefault(); onSelectTab(tab.id); }
              }}
            >
              <Icon size={11} style={{ marginRight: 4, opacity: 0.8 }} />
              <Text size="1" truncate style={{ maxWidth: 120 }}>
                {tab.title}
              </Text>
              <IconButton
                size="1"
                variant="ghost"
                aria-label="关闭标签"
                style={{ marginLeft: 4, padding: 0, width: 16, height: 16 }}
                onClick={(e) => {
                  e.stopPropagation();
                  onCloseTab(tab.id);
                }}
              >
                <X size={10} />
              </IconButton>
            </div>
            <Separator orientation="vertical" size="1" />
          </Flex>
        );
      })}
      {tabs.length > 1 && (
        <Tooltip content="关闭所有标签">
          <IconButton
            size="1"
            variant="ghost"
            onClick={onCloseAll}
            style={{ marginLeft: "auto" }}
          >
            <X size={12} />
          </IconButton>
        </Tooltip>
      )}
    </Flex>
  );
}

// 标签页内容渲染器
export function TabContent({ tab, convId, live, thinkingOpen, onTabClose, onTabChange }) {
  if (!tab) return null;

  // 只缓存「组件类型」，props 在渲染期传入。此前把拼好的 element 存进 state，
  // effect 又依赖 live 与内联回调（App 每次滚动/流式变化都换引用）——依赖一变
  // 就重新 import 并 setLoading(true)，把面板替成 loading、整棵子树卸载重挂，
  // 表现为主对话一流式或一滚动，子代理面板就“刷新”（明细与滚动位置全丢）。
  const [loaded, setLoaded] = useState(null); // {type, Comp}
  const [loadError, setLoadError] = useState("");

  useEffect(() => {
    let dead = false;
    if (loaded?.type === tab.type) return;
    (async () => {
      try {
        let Comp = null;
        switch (tab.type) {
          case PANEL_TYPES.SUBAGENTS:
          case PANEL_TYPES.SUBAGENT_DETAIL:
            // 两个类型共用 Subagents 的完整实现（思考过程行、工具折叠、
            // 贴底语义），详情只是携带 initialAgentId 自动打开。
            ({ default: Comp } = await import("./Subagents.jsx"));
            break;
          case PANEL_TYPES.WORKBENCH:
            ({ default: Comp } = await import("./Workbench.jsx"));
            break;
          case PANEL_TYPES.BROWSER:
            ({ default: Comp } = await import("./Browser.jsx"));
            break;
          case PANEL_TYPES.SYSTEM:
            ({ default: Comp } = await import("./System.jsx"));
            break;
          default:
            Comp = null;
        }
        if (!dead) { setLoadError(""); setLoaded({ type: tab.type, Comp }); }
      } catch (e) {
        console.error("加载组件失败:", e);
        if (!dead) setLoadError(e.message || "加载失败");
      }
    })();
    return () => { dead = true; };
  }, [tab.type, loaded]);

  if (loadError) {
    return (
      <div className="tab-content" key={tab.id} style={{ flex: 1, minHeight: 0 }}>
        <Box p="3"><Text size="1" color="red">加载失败: {loadError}</Text></Box>
      </div>
    );
  }

  const Comp = loaded?.type === tab.type ? loaded.Comp : null;
  if (!Comp) {
    if (loaded?.type === tab.type) {
      // 已加载但映射为空 = 未知面板类型。
      return (
        <div className="tab-content" key={tab.id} style={{ flex: 1, minHeight: 0 }}>
          <Box p="3"><Text size="1" color="gray">未知面板类型: {tab.type}</Text></Box>
        </div>
      );
    }
    // 首次 import 中；模块通常已被缓存，一闪而过。
    return (
      <div className="tab-content" key={tab.id} style={{ flex: 1, minHeight: 0 }}>
        <Box p="3"><Text size="1" color="gray">正在加载面板...</Text></Box>
      </div>
    );
  }

  const openSubagentDetail = (subagentData) => {
    onTabChange?.(new Tab(PANEL_TYPES.SUBAGENT_DETAIL, { ...subagentData, convId }));
  };
  // key=tab.id：同一标签内 props 更新保留状态，切换标签才重新挂载。
  return (
    // key=tab.id：切换/关闭标签时连外层滚动容器一起重建，新内容从顶部开始
    // （外层滚动位置不会继承上一个标签；子面板内部的滚动仍由各自组件管理）。
    <div className="tab-content" key={tab.id} style={{ flex: 1, minHeight: 0 }}>
      {tab.type === PANEL_TYPES.SUBAGENTS ? (
        <Comp key={tab.id} convId={convId} live={live} thinkingOpen={thinkingOpen}
              onClose={() => onTabClose?.(tab.id)}
              onOpenSubagentDetail={openSubagentDetail} />
      ) : tab.type === PANEL_TYPES.SUBAGENT_DETAIL ? (
        <Comp key={tab.id} convId={convId} live={live} thinkingOpen={thinkingOpen}
              initialAgentId={tab.data.agentId}
              initialDelegationId={tab.data.delegationId}
              onClose={() => onTabClose?.(tab.id)}
              onOpenSubagentDetail={openSubagentDetail} />
      ) : (
        <Comp key={tab.id} convId={convId} onClose={() => onTabClose?.(tab.id)} />
      )}
    </div>
  );
}


// 标签页管理器钩子
export function useTabManager(initialTabs = []) {
  const [tabs, setTabs] = useState(initialTabs);
  const [activeTabId, setActiveTabId] = useState(initialTabs[0]?.id || null);

  const activeTab = tabs.find(tab => tab.id === activeTabId) || tabs[0];

  // 打开新标签页
  const openTab = useCallback((type, data = {}) => {
    const newTab = new Tab(type, data);

    // 检查是否已存在相同的标签页
    const existingTab = tabs.find(tab => tab.equals(newTab));
    if (existingTab) {
      setActiveTabId(existingTab.id);
      return existingTab;
    }

    setTabs(prev => [...prev, newTab]);
    setActiveTabId(newTab.id);
    return newTab;
  }, [tabs]);

  // 选择标签页
  const selectTab = useCallback((tabId) => {
    setActiveTabId(tabId);
  }, []);

  // 关闭标签页
  const closeTab = useCallback((tabId) => {
    if (!tabs.some(tab => tab.id === tabId)) return;
    const next = nextActiveAfterClose(tabs, activeTabId, tabId);
    setTabs(prev => prev.filter(tab => tab.id !== tabId));
    if (next !== activeTabId) setActiveTabId(next);
  }, [tabs, activeTabId]);

  // 关闭所有标签页
  const closeAllTabs = useCallback(() => {
    setTabs([]);
    setActiveTabId(null);
  }, []);

  // 更新标签页数据
  const updateTabData = useCallback((tabId, newData) => {
    setTabs(prev => prev.map(tab => {
      if (tab.id === tabId) {
        const updatedTab = { ...tab, data: { ...tab.data, ...newData } };
        updatedTab.updateTitle();
        return updatedTab;
      }
      return tab;
    }));
  }, []);

  return {
    tabs,
    activeTabId,
    activeTab,
    openTab,
    selectTab,
    closeTab,
    closeAllTabs,
    updateTabData
  };
}