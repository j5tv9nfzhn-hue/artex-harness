# 15 · 功能清单

> 每一项都写清楚**入口在哪、点了发生什么、落到哪个端点**。凡"后端有但界面没有"的，
> 明确标出来，不写成好像已经能点。
>
> 约定：入口路径以控制台为准（`http://<host>:8797/app/`）。`⌘` 在 Windows/Linux 上按 `Ctrl`。
> 所有 API 都需要 `Authorization: Bearer <token>`（登录后自动带上）。
>
> **配套**：模块划分 / 依赖 / 数据流 → [`16-ARCHITECTURE-DETAIL.md`](16-ARCHITECTURE-DETAIL.md)；
> 参考界面截图逐项对照 → [`17-REFERENCE-UI-MAPPING.md`](17-REFERENCE-UI-MAPPING.md)；
> **每一节的真实截图** → [`screenshots/harness/`](screenshots/harness/)（索引见
> [`screenshots/README.md`](screenshots/README.md)，可按脚本复算）。

---

## 一、登录与初始化

| 功能 | 入口 | 行为 |
|---|---|---|
| 首次设置管理密码 | 打开 `/app/` 且服务端无密码 | 显示「首次设置」表单；密码 ≥8 位并二次确认；`POST /api/auth/init` 成功后直接进入控制台。用户名固定 `ARTEX`，不可改。 |
| 登录 | `/app/` 登录门 | `POST /api/auth/login` → 拿 JWT 存 `localStorage`。错误密码显示服务端原话（"用户名或密码错误"），不是原始 JSON。 |
| 数据库不可用时的表现 | 同上 | 服务端回 503 而不是 `initialized:false`——界面显示"无法读取登录状态 + 原因"，**不会**谎称"还没设密码"而让人去覆盖已有密码。 |
| 令牌失效自动回登录 | 任意请求返回 401 | 全局事件 `artex:unauthorized` → 卸载控制台、回到登录门。不在每个面板各报一遍。 |
| 改密码 | 控制台没有改密码入口 | 在服务器上运行 `./reset-password.sh`（改 `settings` 表的 `auth.password_hash`；`POST /api/auth/change-password` 已在 S6-TRIM 删除）。 |

## 二、产品面：对话即任务

**当前控制台只有「对话」这一种会话。** 新建对话、发消息即开跑；模型与推理深度属于该对话本身（`conversations.llm_profile_id / thinking_type / reasoning_effort`），不再需要先建任务。

| 维度 | 现状 |
|---|---|
| 入口 | 侧栏「新对话」/ `⌘N` / 命令面板；欢迎页自动开一条新对话 |
| 必需字段 | 无（首条消息自动作为标题来源） |
| 数据表 | `conversations` / `conversation_activities` / `conversation_revisions` |
| 事件通道 | 轮询 `GET /api/conversations/{id}/messages?since=N` |
| 上下文与预算 | 每次模型轮次后记录 usage；窗口按所选模型配置解析，80% 自动压缩并无感续聊 |
| 子代理 / 工作台 / 浏览器 / 系统面板 | 全部可用（均按对话 id 解析） |
| 轨迹 / 检查点 / 回放 | 均可用：每轮 `openConversationTurn` 分配 revision 并做文件快照，`GET /api/conversations/{id}/trajectory|replay|checkpoints` |

历史「任务」表与 planner/worker 管线保留在后端，仅为旧数据服务，控制台默认不展示。

## 三、左栏（会话与运行）

| 功能 | 入口 | 行为 |
|---|---|---|
| 新建对话 | 侧栏顶部「新对话」 | 创建空对话并选中；不发消息就不跑。`POST /api/conversations`。 |
| 对话列表 | 侧栏「对话」分组 | 列出全部已存在的对话（`GET /api/conversations`），点击打开、`Enter` 同效；行尾显示相对时间。**这一条是修出来的**：此前 `convs` 只用于算高亮、从不进列表，标签页又是内存态，刷新后已有对话在界面上再也打不开——接口一直有返回，是界面漏了。 |
| 运行列表 | 侧栏「HARNESS 运行」分组（按今天/昨天/本周/更早 + 置顶分组） | 每行 = 一个运行；旧管线任务单独成组，不混在 HARNESS 列表里。**不再按目录分区**：界面没有目录选择概念，每个运行都用任务自有目录。 |
| 会话列表 | 侧栏「会话」分组 | 列出对话：状态点、标题、相对时间（`date-fns` zhCN）。虚拟化渲染，上百条只画可见十几行。列表常驻轮询，删除/切换/后台运行状态原地更新，不需刷新。 |
| 状态分组 | 侧栏分组标题 | 按运行状态分组；折叠侧栏时分组标题与行内文字隐藏，只留图标。 |
| 筛选 | 侧栏「筛选」按钮 | 过滤列表。 |
| 重命名 / 置顶 / 归档 / 分支 / 删除 | 行内菜单或右键 | `PATCH/DELETE /api/conversations/{id}`、`POST /api/conversations/{id}/fork`。 |
| 待审批提示 | 侧栏行尾 + 顶栏盾牌徽标 | 轮询 `GET /api/intercept/pending`；有等待项时显示计数，点开可就地允许/拒绝。 |
| 折叠 / 展开侧栏 | 侧栏顶部折叠按钮 | 折叠到 56px（只留图标）。**宽度 ≤900px 时侧栏整个隐藏**，见 §九。 |
| 侧栏宽度 | 左右栏之间可拖动的分隔条 | 左侧栏与右侧面板宽度可拖动调整，宽度持久化（`artex.railW` / `artex.panelW`）。 |

## 四、顶栏（一次运行的头部）

| 元件 | 行为 |
|---|---|
| 标题 | 当前对话标题。 |
| 连接状态 | `就绪 / 连接中 / 生成中 / 重连中 / 会话已删除`，带颜色与文字（颜色不是唯一信号）。 |
| 视图页签：**对话 / 用量 / 发现 / 轨迹 / 检查点** | 切换中栏内容。对话=事件流；用量=上下文预算 + 近 26 周 token 热力图；轨迹=按轮次的行模型表；检查点=每轮快照与预览回滚；发现=全局漏洞列表。 |
| 搜索 | 在对话正文里检索（`GET /api/conversations/{id}/search`）。 |
| 子代理 | 右栏切到子代理面板（见 §六）。 |
| 工作台 | 右栏切到工作台（见 §七）。 |
| 浏览器 | 右栏切到浏览器面板（见 §八）。 |
| 系统 | 右栏切到系统面板（见 §八）。 |
| 停止生成 | `POST /api/conversations/{id}/stop`，只停止当前回复，草稿保留。 |
| 审批徽标 | 等待中的审批数量，点开就地处理。 |
| 四个右栏按钮互斥 | 任一时刻最多一个面板；再点同一个关闭。由单一状态保证，不靠每个按钮记得关别人。 |

## 五、中栏与输入区

| 功能 | 行为 |
|---|---|
| 轮次时间线 | 每轮一张块：`rev` / 类型 / 摘要 / 步数 · 错误 · 令牌。长列表虚拟化，几千条事件不卡。 |
| 思考块 | 折叠块，标题为大脑图标 + 「思考过程」；默认展开状态可在「设置 → 外观」切换，收起时不显示正文以避免换行标签。 |
| 工具调用 ↔ 结果 | 按 `tool_use_id` 配对成**一张折叠卡**（名字/单行参数/状态），点击展开完整输入/输出；不是两行互不相干，也不是截断。 |
| 连续同类工具合并 | 显示「Bash × 6」，展开逐条。 |
| 子代理完成通知 | 后台子代理完成后以紧凑「子代理完成通知」卡片回到对话，原始内容可展开。 |
| 正文取自 `detail` | `activity.summary` 只是首行索引（200/400 字截断），展示必须取 `detail`——否则用户看到的是被砍掉第一行之后的内容。这是 `ARCHITECTURE.md` 里写明的不变量。 |
| 断线续传 | SSE `?since=<seq>` 断点续传 + 15s 心跳；重连不重放、不丢事件。 |
| Markdown | `react-markdown` + `remark-gfm`；代码块带复制按钮。 |
| 就地审批卡片 | AG-UI `INTERCEPT_REQUEST` → 事件流内卡片，允许/拒绝直接调 `POST /api/intercept/pending/{id}/decide`。前端词汇 `allow/deny` 映射到后端 `allowed/denied`（写错就是永远 400）。 |
| 输入框 | 占位随状态变：「今天要我做什么？」/「先新建一个对话，或在左侧选择会话」。`Enter` 发送。 |
| 模型选择 | 对话级覆盖，不改全局配置。`PATCH /api/conversations/{id}/profile`。未配置时下拉禁用并写「未配置模型」。 |
| 思考深度 | 只作用于本对话，`跟随模型` 为默认。`PATCH /api/conversations/{id}` 的 `reasoning_effort`。 |
| 权限模式 | **只读事实**：后端没有会话级权限开关，控件禁用并写「由平台管控规则与审批门决定」——不做假开关。 |
| 插入文件 | `@` 引用会话目录文件。 |
| 上下文占用 | 输入框右侧实时百分比 + `实测 N tok/s` 或流式估算 `≈N tok/s`；≥70% 琥珀、≥90% 红。取最近一次与前一条不同的 usage 采样（跳过结束行重复），跨轮不混算。 |
| 生成速度 | 流式中按字符数估算（约 3.5 字符/token、带平滑），回合结束后切换为实测值。 |
| 发送 / 停止 | `POST /api/conversations/{id}/messages`；停止走 `POST /api/conversations/{id}/stop`。 |
| 跳到最新 | 向上翻阅时不打扰；出现「↓ 跳到最新」按钮。 |

### 五之二、用量页（「对话 / 用量 / 发现 / 轨迹 / 检查点」里的用量页）

| 数值 | 来源 | 口径 |
|---|---|---|
| 上下文占用 % | `GET /api/conversations/{id}/budget` → `pct` | 最近一次与前一条不同的 usage 采样（跳过结束行重复），跨轮不混算 |
| 最近输入 / 输出 | 同上 | 该次模型轮次的真实 token |
| 输出速度 | 同上 → `tps` | 相邻两次不同采样之差 ÷ 时间差；流式中另由前端按字符数估算 `≈N tok/s` |
| **日历热力格（实时）** | `GET /api/tokens/daily?days=182` | 按 **UTC 日历日**聚合**全部任务与对话**的 `kind='result'` token（输入+输出+缓存读）；五档色阶，悬停显示当天数值 |
| 压缩与窗口 | budget 接口 | 窗口按所选模型配置解析（pin/绑定 → 全局激活 → 默认 200K）；HARNESS 侧 80% 自动压缩无感续聊 |

说明：用量页只展示实测数值，不显示原始窗口数字；旧口径里的"按任务分"已改为"任务+对话合并"。截图属历史版本，见 [截图索引](screenshots/README.md)。

## 六、右栏 ①：子代理

| 功能 | 行为 |
|---|---|
| 委派列表 | `GET /api/harness/workers/{id}`（去重后的委派）；状态 `运行中/已完成/失败`，带耗时与「后台」徽标。 |
| 点进去看明细 | `GET /api/harness/subagent/{agent}?task=N[&delegation=]`，消费方与任务或**对话** id 皆可；运行中合并 registry 的实时预览（当前工具 + 流式文本），每 1.5s 静默刷新，无需刷新页面。工具调用折叠、回复按 Markdown 渲染。 |
| 子代理类型 | 对话侧：`general` 通用 / `explore` 只读侦察 / `verify` 验证；由模型自行决定是否派发。 |
| 停止后台委派 | `POST /api/harness/delegations/{id}/{did}/stop`。只对**运行中**的委派有效；重启后的历史委派不能再停（返回 400 并说明）。 |
| 委派结果正文 | `GET /api/harness/delegations/{id}/{did}`，内容寻址的结果文件。 |
| 为什么子代理不会被父轮次杀掉 | 子代理用 `context.WithoutCancel(parent)`；**默认不限时**（模型自主观察进度），可用 `HARNESS_SUBAGENT_TIMEOUT` 设上限（如 `30m`，`off`/`0` 不限）——旧的 10 分钟静默截止会无结果地杀掉长任务，已移除。父轮次结束只拒绝**新开**子代理。 |
| 并发上限 | 「设置 → 运行开关 → 子代理最大并发数量」`subagent_max_parallel`（0=不限），达上限时模型收到"等待已有子代理完成"。 |
| 独立上下文 | 子代理有自己的 transcript 与上下文窗口，不占父对话的上下文；其 LLM 用量单独计（`worker="subagent"`）。 |
| 为什么不能递归 | 子代理定义的工具白名单不含 `Agent` 工具。 |

## 七、右栏 ②：工作台（文件 / 终端）

对话侧工作台操作该对话自己的会话目录 `<data>/sessions/conv-<id>/`。

| 页签 | 功能 | 端点 |
|---|---|---|
| **文件** | 文件树 + 大小；点击预览 | `GET /api/conversations/{id}/files`、`GET /api/conversations/{id}/file?path=` |
| **DIFF** | 对话没有基线，明确提示"不提供 DIFF"（历史任务仍保留） | — |
| **终端** | 在会话目录执行 shell，60s 超时（可调 ≤300s），输出截断；可勾选「交给 agent」把输出注入会话 | `POST /api/conversations/{id}/exec` |

要点：

- **项目目录互斥**（后端能力，控制台不再提供改绑入口）：一个目录同一时刻只归一个活任务，冲突返回 409 并点名占用者。
- **基线位置**：运行默认使用任务自有目录；若通过 API 绑定项目目录，基线不写进该目录，改放 `<data>/baselines/<taskID>`。
- **路径校验**：必须绝对路径、必须存在且是目录、不能含 `..`。
- **没有基线时**：DIFF 明确显示 `baseline=false` 并说明原因，不假装"没有变更"。
- **文件预览**：1 MiB 上限、二进制拒绝、`safeJoin` 防路径穿越。超大/二进制不内联，直接说明。
- **人执行的命令**以 `worker=human`、`tool=human.sh` 写两条活动，事件流与回放里能区分"人做的"。
- **检查点目录** `.harness-checkpoints` 在 sidecar 名单里，不出现在文件树/DIFF/基线。

## 八、右栏 ③④：浏览器 与 系统

### 浏览器

| 页签 | 功能 | 端点 |
|---|---|---|
| 会话 | 两个 MCP 服务器状态（Playwright / DevTools）、重建会话（返回耗时）、标签开/关 | `GET /api/harness/browser/sessions`、`POST …/restart`、`GET|POST …/tabs` |
| F12 | DevTools 的 console 错误（按 error/warn 分级）+ 最近 `mcp__browser__*` / `mcp__chrome-devtools__*` 动作 | `GET /api/harness/browser?task=N` |
| 截图 | 最近一张浏览器截图，点击看原图 | `GET /api/harness/shot/{hash}` |

- **一任务一会话**：Playwright 与 chrome-devtools 共用同一会话条目，所以 F12 连的是同一个浏览器上下文。
- **崩溃恢复**：某服务器失败 → `MarkBroken` → 下次 `Ensure` 只重建那一个，互不牵连。
- **回收**：会话空闲 30 分钟回收；截图 TTL 24h + 上限 2000 张。
- **诚实的边界**：**network 面板没有**。后端只把 chrome-devtools 输出按 console 级别解析，没有请求/响应表。界面直接写明"不在此版本"，**不画空表格**。
- 截图契约只有一条：工具结果摘要里的 `[thumb] <sha256>`。没有截图就说"还没有截图"，不显示破图。

### 系统

| 页签 | 功能 | 端点 |
|---|---|---|
| 就绪 | 数据库 / 模型 / 技能 / 浏览器 MCP **四项分别**给 ok + detail + hint | `GET /api/harness/ready` |
| 能力 | 全部供给面：`surface`、`exec`（可执行）、`concurrency_safe`（并行安全）、`deferred`（延迟解锁）、启用状态 | `GET /api/harness/capabilities` |
| 回放 | 指纹、轮次/条目/拒绝事件计数、工具分布、Markdown 原文展开 | `GET /api/harness/replay?task=N` |
| 取证 | 有绑定 / 无绑定的发现逐条列出（**只报告，不阻止**提交或导出） | `GET /api/harness/evidence-integrity?task=N` |

- 四项独立失败：缺模型="引擎 idle"，缺技能只是少一层领域知识，缺浏览器只影响浏览器工具。**不把四种原因合并成"卡住了"**。
- 能力里的 `exec` / `concurrency_safe` 是**事实描述，不是风险评分**。判据留在操作者手里（ADR-0005）。

## 九、布局与响应式（含刚修的两个缺陷）

| 宽度 | 行为 |
|---|---|
| 桌面 | 左侧栏（默认 252，可拖动 200–420，折叠 56）+ 主区 + 右栏（默认 340，可拖动 260–620）；宽度持久化 |
| 901–1200px | 右栏收窄，主区保住可读宽度 |
| ≤900px | 侧栏整个隐藏；打开右栏时它变成**底部横带**（`max-height:46vh`），顺序是「主区 → 右栏 → 状态栏」 |

内容列宽 720px；顶栏、标签栏、消息区、输入区、状态栏均为紧凑尺寸。

**≤900px 曾有两条真实缺陷，已修（见 `docs/12-SPRINT4-WORKBENCH.md` §四之二）**：

1. 隐藏侧栏的媒体查询写在 `.rail` 定义之前 → 同优先级下被 `display:flex` 压掉，侧栏在窄窗口仍占满一整行，把 `.app` 撑成四条横带。
2. 窄窗口的一列声明压不住 `:has(.rail.collapsed)` → 网格留着 56px 空槽。

用户描述为"透视/倾斜"的观感就是这个：面板被压在 56px 列里，文字逐字竖排换行。
`>900px` 全部组合修复前后数值完全一致。

## 十、设置（十一个子页）

入口：顶栏右侧「设置」。是整页导航，不是弹窗、不是堆叠卡片。

| 子页 | 能做什么 |
|---|---|
| 供应商与模型 | 增删改 LLM 端点（格式/密钥/模型/上下文窗口）；发现模型清单；激活某个配置作为默认；测试连通性。**仓库不带任何预设供应商**。 |
| 插件 · MCP | 增删改 MCP 服务器（名称、传输方式、启用状态）；刷新工具列表。 |
| 技能 | 列出 `skills/` 下的技能；上传、文件树、单个文件读写、未命中统计。 |
| 权限与审批 | 审批规则（`allow`/`ask`/`deny`）分组为内置/自定义，规则默认单行省略、点开看完整正则；增删改、开关、LLM judge 配置。**审批门是唯一否决点**，前端只是它的入口。 |
| 会话日志 | 读 `/api/llm/usage`（**始终记录**的用量账本）：每次 LLM 调用的模型、输入/输出 token、耗时与状态，最近 60 条。正文录制是可选的 `llm_record` 开关。 |
| 运行环境 | 只读展示服务、版本、监听地址、运行期预算；**工具执行器**（Windows 默认优先 Git Bash，可自动检测 / 原生资源管理器选择 / 站内浏览并保存）；**全局出口代理**（目标流量、LLM、搜索在未单独配代理时统一走它，保存即生效）。 |
| 运行开关 | 流量捕获、Agent 自动绑定流量、LLM 轮询（故障转移）、LLM 正文录制、**子代理最大并发数量**（0=不限）。 |
| 存储管理 | 数据目录占用分布（按分类）与时间线；批量永久删除 / 移入垃圾桶 / 复制 / 移动到指定目录；垃圾桶可恢复、可清空。 |
| 更新 | 检查并应用服务端更新（应用后守护脚本重启）。 |
| 账户安全 | 改管理密码用服务器上的 `./reset-password.sh`。 |
| 外观 | 亮/暗/跟随系统（首帧前应用）；**思考过程默认展开**开关。 |

## 十一、命令面板与快捷键

| 快捷键 | 行为 |
|---|---|
| `⌘K` / `Ctrl+K` | 打开命令面板（新建对话 / 发现列表）。↑↓ 选择、`Enter` 打开、`Esc` 关闭。 |
| `⌘N` / `Ctrl+N` | 新建对话。 |
| `Enter`（输入框） | 发送（`Shift+Enter` 换行；输入法组字中不触发发送）。 |
| `Enter`（终端/标签地址） | 执行或提交。 |
| `Esc` | 关闭命令面板 / 对话框 / 下拉菜单 / 提示条。 |
| `↑` `↓`（命令面板） | 在可选行之间移动高亮。 |

> 侧栏折叠、打开终端等**目前只有按钮入口，没有键盘快捷键**——不要以为有。
> 新增快捷键前先在这个表里登记。

命令面板的分组：**操作**（新建对话 / 新建运行）、**任务**（每个运行，显示 `#id · status`）。过滤是大小写不敏感子串，**不做模糊打分**——错误排序会在用户按方向键时把行换掉。关键词可命中标签之外的词（如 `new chat` 命中「新建对话」）。

## 十二、浏览器的存储与运行期

| 项 | 位置 |
|---|---|
| 任务目录（默认） | `<data>/tasks/<id>` |
| 项目目录（仅 API 绑定后） | 用户指定目录；基线改放 `<data>/baselines/<taskID>`，控制台不提供入口 |
| transcript | `<data>/transcripts/<session>.jsonl`，子代理在 `<data>/transcripts/<session>/subagents` |
| 浏览器截图 | `<data>/browser/<sha256>.png`（内容寻址，同图只存一份） |
| 委派结果 / 隔离目录 / journal | `<data>/delegations/<taskID>/<did>/`、`delegations.jsonl` |
| 检查点 | `<data>/checkpoints/<taskID>` |
| 流量证据 blob | `<data>/evidence/blobs/<hash前2位>/<hash>.bin` |
| 流量记录（mitmproxy） | `<data>/traffic`（`-proxy` 端口，默认 `127.0.0.1:8798`，`-proxy ""` 关闭） |

**进程内状态**（重启即失，已知边界）：

- 委派注册表：记录落 journal，**重启后仍可审计**（历史委派变 `failed` 并写明原因，不能再 stop）。
- 浏览器会话：纯内存，重启即失；下次工具调用重建。
- 事件流游标：客户端持有 `since`，服务端不存。

## 十三、明确没有的功能（不写"即将支持"）

| 没有 | 原因 |
|---|---|
| F12 的 network 结构化面板 | 后端未建模请求/响应表 |
| DIFF 的行级评论、逐 hunk stage | 需要 VCS 语义；本项目 DIFF 是与基线对比，不引入 git 依赖 |
| 终端多标签 / 分屏 | 一任务一终端足够；多标签增加会话生命周期管理面 |
| 语法高亮文件预览 | 只做纯文本预读，避免新增前端依赖 |
| 任务级权限开关 | 后端没有这个能力；界面禁用并写明 |
| 跨进程停止委派 | 需要另一个 ADR；ADR-0005 不做跨会话编排 |
| Agent Teams / leader-member 邮箱 | 与 ADR-0005「单 agent 决策权」冲突 |

## 十四、后端已有、控制台尚未接线的端点

诚实列出（不是遗漏，是排期）：

| 端点 | 为什么还没接 |
|---|---|
| `GET/PUT/POST /api/harness/permission*` | 权限替换/授权属危险操作，需要单独设计确认流程 |
| `POST /api/harness/consistency` | 双跑对比，CLI 门禁已在用；控制台需要"选两个任务"的交互 |
| `GET /api/harness/scenarios` | 场景集只读元信息，单独一页价值不大 |
| `GET /api/harness/interventions` | S2 干预原语的只读索引，轨迹页已能覆盖日常使用 |
| `/api/exploration/*` 大部分 | 旧 planner/worker 管线的视图；控制台默认不展示那条产品线 |

调用示例（都需要 Bearer token）：

```bash
# 就绪自检
curl -s -H "Authorization: Bearer $TOK" localhost:8797/api/harness/ready | jq .
# 能力清单
curl -s -H "Authorization: Bearer $TOK" localhost:8797/api/harness/capabilities | jq '.summary'
# 回放指纹
curl -s -H "Authorization: Bearer $TOK" "localhost:8797/api/harness/replay?task=1" | jq '{hash,fingerprint}'
# 绑定项目目录（后端能力；控制台已移除该入口，不再调用）
curl -s -X PUT localhost:8797/api/tasks/1/project -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' -d '{"project_dir":"/home/user/project"}'
```