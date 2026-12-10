---
name: cloud-infra-test
description: 云与容器基础设施面验证。目标跑在云上（元数据、STS/IAM、S3 桶）或暴露 k8s/容器 API、需要判定凭据获取与横向路径时使用。
license: AGPL-3.0
---

# 云与容器基础设施面

判据核心：**从黑盒入口拿到云/容器凭据或未授权 API 能力，并证明其权限边界**。SiC 面验证只做"能到什么"，不做破坏性提权链全程。

## 入口清单（按可达性）

1. **SSRF 打元数据**（先跑 `ssrf-test` 确认可达）：AWS `169.254.169.254/latest/meta-data/iam/security-credentials/`（IMDSv2 需先 PUT token）、GCP `metadata.google.internal/computeMetadata/v1/`（`Metadata-Flavor: Google`）、Azure `169.254.169.254/metadata/identity/oauth2/token`（`Metadata: true`）；
2. **暴露的 k8s API**：`6443`/`8080` 端口、`/api/v1/namespaces` 匿名读、`/version`、`/metrics`；
3. **桶/对象存储**：域名 CNAME 到 S3/OSS/COS 的静态站点，试 listing 与已知键直读；
4. **容器/编排面板**：kubelet 10250、Argo/Jenkins（见 `cicd-test`）、Docker API 2375；
5. **配置泄漏**：`.env`、`docker-compose.yml`、`/config.js`、镜像仓库公开 manifest。

## 判定

- 元数据：拿到 `AccessKeyId/SecretAccessKey/Token` 三件套 → 用 STS `GetCallerIdentity` 证明有效，再按只读清单探权限（`s3 ls`、`ec2 describe-*`、`iam list-*`，只读即可）；
- k8s 匿名：能列 namespace/pod 即成立；10250 拿到 `/pods` 与 `/exec` 可达性单列；
- 桶：listing 返回对象键列表或已知键 200 取回内容；区分"桶存在"与"匿名可读"；
- Docker API 2375：`/version` + `/containers/json` 即成立。

## 假阳性甄别

- 桶 403 是"存在但私有"，不算开放；用一次不存在的键对照 404 形态；
- 元数据被 SSRF 代理层缓存：看响应头 `X-aws-ec2-metadata-token` 与 `Age`；
- k8s 的 `/healthz` 公开很常见，不算面；必须业务 API；
- 云厂商拦截页（如 `www.aws.com` 回显）混入。

## 证据

凭据：请求元数据路径 + 响应片段（key 只贴前缀与长度，保密处理）；后续每条能力证明单独成对流量（调用请求 + 200 响应）。k8s/桶按"请求 + 列表响应"绑定。

## 影响写法

写明凭据对应的角色/范围（若 IAM 可读）、可列举的资源、是否存在写权限的证据（只到描述级，除非已实测）。

## 边界

不创建资源、不改桶策略；k8s 只读接口优先，`exec` 到 pod 内就跑一条 `id`。

## 收尾

写清：入口、凭据形态、权限边界、横向可能；转 `exploit-evidence-standard` 后 `report_finding`。
