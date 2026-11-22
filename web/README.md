# web/ · 控制台

React 19 + Vite 7。构建产物写入 `server/console-app/`，由 `go:embed` 打进二进制、经 `/app/` 托管——部署仍是单文件，**运行时不需 Node**。

```bash
npm ci               # 首次（按 lockfile）
npm test             # Node 内置测试：鉴权、请求、超时、SSE、游标与轮次恢复
npm run dev          # 开发服务器（/api 代理到 127.0.0.1:8797，与服务端默认端口一致）
npm run build        # 产物写入 ../server/console-app/
```

> 改了 `web/` 却没重新 `npm run build`，二进制里的界面就还是旧的。CI 会先跑 `npm test`，
> 再构建并用 `git status --porcelain -- server/console-app` 拦住产物漂移，所以**产物要和源码一起提交**。

> 开发态旁路：`npm run dev` 默认跳过登录门直接进入 HARNESS，无需设置密码或令牌。
> 若后端仍启用 JWT 校验，请同时在后端设置 `ARTEX_DEV_NO_AUTH=1`；只想调试登录门时用
> `VITE_DEV_NO_AUTH=0 npm run dev` 恢复。生产构建永远保留校验，该变量不会影响已发布产物。

## 数据来源

| 用途 | 端点 |
|---|---|
| 会话 / 运行列表 | `GET /api/tasks`（按 `harness_mode` 区分 HARNESS 运行与旧控制台任务） |
| 对话消息 | `GET /api/conversations/{id}/messages?since=N`（增量轮询，失败按指数退避） |
| 运行事件 | `GET /api/agui/agent?task=N&since=<seq>&follow=1`（AG-UI，断点续传 + 心跳；`RUN_RESUMED` 表示连接轮转，不是任务结束） |
| 预算 / 子代理 / 文件 | `/api/harness/{budget,workers,files}` |

## 结构

| 文件 | 职责 |
|---|---|
| `src/App.jsx` | 会话选择与标签编排；检查器和设置按需加载；数据错误与连接错误分别重试 |
| `src/Sidebar.jsx` | 会话列表（虚拟滚动）、对话与运行分区、右键菜单、折叠态；破坏性操作统一走 `assertOk` |
| `src/ConversationHistoryRow.jsx` | 对话历史的右键／行尾菜单，共用置顶、重命名、归档／恢复、分支和删除操作 |
| `src/Composer.jsx` | 输入区：模型选择、思考深度（任务级覆盖）、上下文占用、草稿、@ 文件引用 |
| `src/SettingsView.jsx` | 设置弹窗，按分区加载与重试；窄屏使用顶部导航 |
| `src/ModelProviderPanels.jsx` | 供应商／模型专用表单：明确宽度、分区布局、独立滚动、固定操作区与保存状态 |
| `src/ThemeSelect.jsx` | 全站唯一的展开选择器：触发器与浮层共用主题令牌，支持键盘、首字母、禁用项、滚动与翻转；禁止新增原生 `<select>` |
| `src/Subagents.jsx` | 子代理列表与明细（点进去看该子代理的每一步） |
| `src/lib/auth.js` | 统一鉴权、错误信封解析、`assertOk`、退避、SSE 事件分类、HTTPS cookie 标志，以及 401 事件 |
| `src/lib/{activity-feed,sse,timeline}.js` | 独立的数据流订阅、解析、投影与游标恢复 |
| `src/lib/request.js` | 有限 JSON 请求超时与取消、SSE 握手超时 |
| `src/hooks/` | React 订阅生命周期与弹窗焦点栈 |
| `tests/*.test.mjs` | 鉴权、请求、SSE、游标、轮次恢复、原生选择器与工作区概念移除的 Node 原生回归测试 |

## 约定

- **控件只连真实端点**；后端没有的能力禁用并写明原因，不做假开关。
- 长列表一律虚拟化；非 2xx 必须显示后端返回的原因 + 重试入口。
- 视觉全部来自 `src/tokens.css` 与 `src/ui.jsx` 的手写原语；图标用 lucide，Markdown 用 react-markdown，不引入自带设计系统的组件库。
- 令牌只写 Bearer 头或 cookie；HTTPS 下 cookie 自动带 `Secure`，不要在 URL 里放 `?token=`。
- 不提供“工作区”分组，也不提供项目目录选择／改绑入口；每个运行使用任务自有目录，避免目录归属与数据库绑定带来的状态问题。

本轮视觉与稳定性升级的范围、模块边界和验证方式见 [FRONTEND-UPGRADE.md](../docs/design/FRONTEND-UPGRADE.md)。

对话历史支持鼠标右键、行尾“…”和 Shift+F10。归档对话可在“查看已归档”中恢复；删除会移除消息并需确认。分支从已停止的对话完整历史创建独立上下文，不会自动运行模型，后续发言互不影响。已归档对话可查看，恢复后才能继续发送消息。

供应商与模型设置窗口在桌面最大 1120px；新增面板最大 960px，编辑端点／模型参数面板最大 720px。表单控件填满列宽，窄屏切换为单列，模型表格在自身容器内横向滚动。供应商名称用于区分同端点下的多个账号或环境，新建时必须填写，卡片上可直接命名或编辑；留空时回退显示端点域名。布局与交互验证使用临时模拟响应，不覆盖现有供应商配置。

界面不展示“工作区”概念：侧栏只列会话与运行，composer 不再有目录芯片，工作台只保留文件树、DIFF 与终端，不调用 `PUT /api/tasks/{id}/project`。后端仍保留任务目录能力供文件、DIFF、终端使用。
