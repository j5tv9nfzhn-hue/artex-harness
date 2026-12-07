# 历史界面截图（待重拍）

**这些图片不是当前首发界面的操作依据，也不是本次端到端验收通过的证据。** `harness/` 保留历史控制台的真实渲染截图；内容主要来自演示种子数据，未连接真实模型。

已知过期元素包括侧栏「工作区」分组、composer 目录芯片、工作台「项目」页签、旧版任务/对话控制和模型设置布局，以及早期「新建任务」入口。当前界面为**对话即任务**：无目录选择/改绑、无任务入口，顶栏有轨迹/检查点，设置含运行环境（执行器/全局出口代理）与存储管理。这些图尚未按当前界面重拍。请按根目录 [README](../../README.md) 操作，首发六条路径和执行状态见 [RELEASE-ACCEPTANCE.md](../RELEASE-ACCEPTANCE.md)。

参考产品截图不随本仓库分发，仅用于设计对照，见本文末尾。

## 历史文件清单

全部 1440×900（`harness-17` 为 900×900，专门展示窄窗口布局），浅色为主，含一张深色。

| 文件 | 画面内容 |
|---|---|
| `harness-01-login.png` | 登录门：`artex-harness` 卡片、用户名固定 `ARTEX`、密码框、条款一行 |
| `harness-02-home-light.png` | 会话视图：左栏（对话 + 置顶运行 + 旧管线分组）、中栏事件流顶部（轮次块 + 本轮计划）、composer |
| `harness-03-conversation-light.png` | 事件流底部：思考块、连续 `Bash × N` 合并卡、Write 调用、**就地审批卡片**（拒绝 / 允许）、输入区 |
| `harness-04-usage-light.png` | 用量页：日历热力格（369.7k tokens / 近 26 周）、六张统计卡（含「压缩 1 次（推断）」）、每轮输入 token 曲线与压缩回落竖虚线 |
| `harness-05-workbench-files.png` | 右栏工作台 → 文件：文件树与 A/M/D 变更标记、大小 |
| `harness-06-workbench-diff.png` | 工作台 → DIFF：相对基线的变更清单（`A` 新增 / `M` 修改） |
| `harness-07-workbench-diff-file.png` | DIFF 正文：unified diff（`@@` 块、`+`/`-` 着色） |
| `harness-08-workbench-terminal.png` | 工作台 → 终端：人在任务目录执行命令、退出码与耗时，并在事件流里记为 `human.sh` |
| `harness-09-subagents.png` | 子代理面板：两条后台委派（侦察 已完成 4分10秒 / 验证 失败 1分0秒）、计数徽标 |
| `harness-10-browser-session.png` | 浏览器面板 → 会话：Playwright 与 DevTools 均 `live`、标签 2 条、最近使用时间 |
| `harness-11-browser-f12.png` | 浏览器 → F12：console 错误分级列表、最近 `mcp__*` 动作，并写明 network 表不在此版本 |
| `harness-12-system-ready.png` | 系统 → 就绪：PostgreSQL / 模型端点 / 技能目录 / 浏览器 MCP 四项，各自带原因与下一步 |
| `harness-13-system-capabilities.png` | 系统 → 能力：54 项能力的 surface / 可执行 / 并行安全 / 延迟解锁 / 启用状态 |
| `harness-14-palette.png` | 命令面板（⌘K）：分组、「新建对话 / 新建运行」、任务跳转、关键词命中 |
| `harness-15-conversation-dark.png` | 深色：同一事件流（近黑画布、边框作高光） |
| `harness-16-chat-light.png` | 对话这条产品线：侧栏「对话」分组、用户消息 + Markdown 三段结论 |
| `harness-17-narrow-900.png` | 窄窗口 900px：侧栏隐藏、右栏转为底部横条（工作台页签仍在） |

## 重拍要求与旧脚本边界

`seed-demo.sh` 与 `capture.mjs` 是生成这批历史图片的辅助脚本，DOM 选择器与演示状态尚未随当前界面重新验收，**不能保证直接复跑成功**。旧脚本曾通过 CDP 打开面板并截图；它们不运行真实模型，也不能替代首发验收。

重拍时使用独立 PostgreSQL 数据库与数据目录，先核对种子脚本会删除哪些数据，严禁指向在用的 `artex_harness` 数据库。构建当前 `server/console-app/` 并启动当前二进制，保留正常登录门；临时 token、截图、浏览器配置与验收日志只放会话 scratch。不要沿用旧流程的项目目录绑定调用。

图片至少覆盖：首次登录、新建任务目标、首次模型默认标记、HARNESS 连续两轮、暂停/恢复、普通对话停止与草稿、审批允许/拒绝、亮暗主题与窄屏。每张记录源码版本、主题、分辨率、真实/种子数据来源，以及是否使用真实模型。重拍并核对后再更新清单；本次没有改写或重新生成图片。

### 诚实边界

- **内容是构造的**：命令、输出、结论都是演示数据，不是对任何真实目标的扫描结果。
- **渲染属于当时版本**：图片来自当时二进制与接口的真实页面，抓图脚本曾断言相应元素；当前 DOM 与样式已变化，旧图不能证明当前渲染或按钮行为。
- 构建这套图的机器**没有 LLM 端点**（`llm_profiles = 0`，引擎 idle），因此跑不出一轮真实
  agent 对话——这是为什么要用种子数据。真实长跑的截图需要在配好端点的环境里重抓。
- 子代理明细（点进去看每一步）需要磁盘 sidechain，种子数据没有，所以那两行显示
  「没有落盘记录」——**这是界面在如实说"没有"**，没有被伪造。

## 参考图（不在本仓库）

对照用的参考截图来自第三方项目 `dsh-claude-style`（MIT）的 `docs/screenshots/`，
共 8 张：`claude-{home,conversation}-{light,dark}.png` 与 4 张 DeepSeek 配色变体。
它们属于参考产品的品牌物料，**不进本仓库**；逐项对照记录在
[`../17-REFERENCE-UI-MAPPING.md`](../17-REFERENCE-UI-MAPPING.md)，令牌采样值在
[`../../web/src/tokens.css`](../../web/src/tokens.css) 头部注释里。
