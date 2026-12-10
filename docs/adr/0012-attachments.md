# ADR-0012 · 对话附件：真实文件上传（不含视觉/多模态）

- 日期：2026-12-09
- 状态：已接受（业主指令；同日裁定移除视觉草案）
- 关联：会话工作区（`<data>/sessions/conv-<id>/`） · 会话文件端点
  `GET /api/conversations/{id}/file?path=`

## 背景

输入框「+」此前只是追加 `@` 字符，且后端从未有会话上传端点——附件链路只有半成品
类型与拼接函数。图片多模态曾列入本 ADR 的最初草案（`llm_profiles.vision` 能力位、
image 内容块、Anthropic/OpenAI 图像序列化）；同日业主裁定**整体移除**，本文记录
最终接受的方案。草案中的视觉代码在发布前删除，未进入任何版本。

## 决定

1. **+ 改为真实上传**（多文件、`POST /api/conversations/{id}/upload`）：
   落 `<会话目录>/uploads/`，随机前缀防碰撞、原文件名仅作显示；10 个/次、
   20MB/个上限；文件名清洗保留 Unicode 字母数字。附件以 chips 挂在输入区，
   可逐个移除，发送时随消息体（`attachments`）提交，成功后清空。
2. **@ 保持输入触发**：输入 `@` 弹出会话文件补全（原逻辑不动）；+ 不再是插入字符。
3. **图片只作普通附件**：上传不设扩展名白名单（脚本/压缩包/图片同权），仅大小与
   数量限制；界面按嗅探到的 MIME 给图片缩略图，**后端不把图片内联为模型输入**——
   没有 image 内容块、没有模型视觉能力位、没有多模态序列化（两条 OpenAI 线与
   Anthropic 均不发送图片）。
4. **Agent 取文件走路径清单**：`composeAgentMessage` 在用户消息后追加附件的
   绝对路径清单，模型用 Read/Bash 读取；附件不占图像上下文。
5. **历史与渲染**：user 活动 detail 的 `{text, attachments}` JSON 由 timeline
   解包；气泡内渲染图片缩略（点击新窗）与文件卡，URL 走已有会话文件端点，
   cookie 鉴权（登录时已写 `artex_token` cookie）。

## 边界

- **不做视觉/多模态**（业主 2026-12-09 裁定）：不设 `llm_profiles.vision`，
  不加 image 块，不做 OpenAI `image_url` / Responses `input_image` 转换。
  模型若需要看文件内容，用 Read/Bash 读，与脚本、压缩包完全同路。
- 上传不设扩展名白名单；文件名随机化落盘，原文件名只用于显示。
- 图片缩略图是纯 UI 预览（`Image` 标记来自 MIME 嗅探），不构成任何模型输入。

## 验证

- `sanitizeUploadName`（路径穿越、Windows 路径、Unicode、空名）。
- 上传端点集成（多文件、图片标记、落盘、非图片也收）；数据库集成用例随 CI
  隔离库门执行。
- 前端 52 项测试与 Vite 构建通过（构建产物同步到 `server/console-app/`）。
