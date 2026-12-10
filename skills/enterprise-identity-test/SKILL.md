---
name: enterprise-identity-test
description: 企业身份平台验证（M365/Entra、Okta 等 IdP 的租户枚举、应用同意、条件访问探测、SSO 缺陷）。目标组织用云身份、登录页重定向到 IdP 或提到租户域名时使用。
license: AGPL-3.0
---

# 企业身份平台验证

判据核心：拿到与租户/身份流相关的**可复核事实**（租户存在性、开放同意、条件访问缺口、令牌配置缺陷），不是把公告页复述一遍。

## 租户与流侦察

1. 从登录跳转拿 IdP 与租户标识（`login.microsoftonline.com/<tenant>/…`、`*.okta.com`）；`/common` 与具体租户的行为差异记录；
2. 枚举面：Entra `gettenantdetails`（公开）、`openid-configuration`（`issuer` 暴露租户）、Okta 的 `/api/v1/org`、`/.well-known/okta-organization`；
3. 客户端凭据面：登录 URL 里的 `client_id`/`scope`/`redirect_uri`——重定向校验松（任意子域/路径拼接）即候选，配合开放重定向升级为令牌窃取。

## 判定项（按价值）

1. **redirect_uri 松校验**：改 host 到我们域名仍回跳且带 `code`/`token` → 成立；
2. **应用同意（Entra）**：`prompt=admin_consent` 路径、注册的应用请求过高 scope，普通用户可自行同意 → 目录读取路径；
3. **条件访问缺口探测**：`AADSTS` 错误码（50074 需 MFA、50076 需满足 CA、53003 被阻断）用于绘制策略，非缺口；
4. **设备代码钓鱼面**：目标租户开放 device code 流、且无 "conditional access device code" 限制 → 说明可托管钓鱼；
5. **Okta 特有**：`/api/v1/authn` 响应差异枚举、OTP 无频控、因子降级。

## 假阳性甄别

- 租户公开信息本身是设计（不算漏洞，只作下一步依据）；
- redirect_uri 前缀校验通过时若路径尾部可刚性利用才算成立；
- `prompt=consent` 弹窗在用户未授权前只是"会弹"，需完成一次同意并证明目录接口可读；
- 设备代码钓鱼在"租户未禁 device code"与"可收 token"之间缺一不可。

## 证据

每条翻转项绑定请求/响应：重定向请求 + 带 code 回跳；同意后 `graph.microsoft.com/v1.0/me` 或目录列表；`/authn` 响应差异成对。令牌只贴分段与 claims 键，值脱敏。

## 影响写法

写明：需要哪个身份前提、被绕过的是哪道策略、结果（账号接管路径/目录读/策略绕过），未打到接管就写清"止步于哪环"。

## 边界

只读优先（/me、列表接口）；不在租户里创建应用/策略；爆破认证端点 ≤ 20 次/账号。

## 收尾

写清：IdP、租户、缺口、前提与边界；转 `exploit-evidence-standard` 后 `report_finding`。
