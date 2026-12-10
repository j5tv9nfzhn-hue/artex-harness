---
name: cicd-test
description: CI/CD 与构建面验证。目标暴露 Jenkins/GitLab/Argo/Tekton、Spring Actuator、构建产物或 webhook 端点时使用。
license: AGPL-3.0
---

# CI/CD 面验证

判据核心：**构建系统对匿名或低权用户开放了"能执行/能读密钥"的能力**。CI 是凭据仓库，命中即通常通向全环境。

## 面板与入口识别

1. 子域/端口线索：`jenkins` `gitlab` `argo` `tekton` `drone` `buildkite`、`8080` `8443` `9000`；
2. 未授权读面板：Jenkins `/api/json`、`/script` 是否匿名可进；GitLab `/api/v4/projects` 匿名、公开项目列表；Argo `/api/v1/applications`；
3. Spring Actuator：`/actuator` → `/actuator/env`（环境变量含密钥）、`/actuator/heapdump`、`/actuator/health` 暴露细节；
4. 构建产物面：`/artifacts/`、`.gitlab-ci.yml`、`Jenkinsfile` 从仓库或误发布目录直取；
5. webhook 面：`/hook`、`/webhook/github` 带签名头缺失（可伪造触发构建）。

## 判定项

- Jenkins：`/script` 匿名 → 执行 `println "id".execute().text` 一次（证明 RCE 级）；`/api/json` 匿名只算信息面；
- GitLab：匿名项目列表 + 任一仓库 raw 文件（`README` 级）→ 成立"公开仓库面"；Pipelines 匿名可见 + 变量名（`CI_*` 为掩码值，非掩码即泄漏）；
- Actuator：`/env` 响应出现 `AWS_SECRET` 类键值 → 成立；`heapdump` 下载成功并 `strings` 出凭据；
- webhook：无签名校验时投一个无害事件触发一次构建（证明链）。

## 假阳性甄别

- Jenkins 登录页 200 但 `/api/json` 需鉴权——以 API 响应为准，不看页面；
- `actuator/health` 公开是设计；`/env` 只返回键名不返回值时不算泄漏；
- GitLab 公共实例（gitlab.com 上的）≠ 自建面，判别 `version` 与登录域；
- 掩码值显示 `[MASKED]` 是正常，`****` 也可能是掩码。

## 证据

每条成立项绑定请求/响应。RCE 级附命令输出；密钥泄漏给键名 + 值前缀/长度；webhook 附触发请求与随后出现的构建/运行记录（流量）。

## 影响写法

按"从面板能到哪"分层：匿名读（信息）→ 掩码前的变量/制品（凭据）→ 执行（构建机 RCE）→ 打到一次构建链路。止步处写明。

## 边界

构建触发选最常见 pipeline，不排队堆任务；`/script` 只跑只读命令；heapdump 大文件先看大小再下。

## 收尾

写清：面板、开放级别、可读凭据、执行证明、横向可能（部署凭证/制品库）；转 `exploit-evidence-standard` 后 `report_finding`。
