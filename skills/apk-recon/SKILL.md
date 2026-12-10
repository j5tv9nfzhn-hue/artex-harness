---
name: apk-recon
description: Android APK 黑盒面提取。拿到应用安装包、需要从客户端挖出 API 端点、密钥、证书固定与签名校验等后续攻击面时使用（轻量，不做二进制逆向）。
license: AGPL-3.0
---

# APK 黑盒面提取

目标不是反编译全量代码，而是**产出可打的服务端面**：接口、密钥、域名、签名校验与证书固定开关。静态先做，动态只补静态拿不到的。

## 解包与基础

1. `apktool d -f app.apk -o work`（资源+清单）与 `unzip` 提取 `classes*.dex`；记录包名、`versionName`、`minSdk`、导出的组件；
2. `AndroidManifest.xml`：`android:exported="true"` 的 Activity/Service/Receiver/Provider、`android:networkSecurityConfig`、deep link（`<data>` scheme/host）——deep link 是服务端信任入口，单独列表；
3. `network_security_config` 看 `cleartextTrafficPermitted` 与固定证书配置。

## 端点与密钥提取

1. 字符串面：`grep -E 'https?://[^"<> ]+'` 扫 `res/values/strings.xml`、`assets/*`、`res/raw/*`、dex `strings`；过滤掉 CDN/文档域名，保留 API 域与路径前缀；
2. 端点形态重建：dex 里拼 URL 的常量对（`/api/` 前缀 + 资源名）、gRPC 服务名（`*.proto` 或 descriptor 字符串）；
3. 密钥候选：`assets/` 与 `strings` 里的 Firebase/Google API key、地图/统计 key、硬编码 Basic/Bearer、`AKIA…` 形态；只记录形式与位置，能否用由服务端验证；
4. 签名校验与加固迹象：`META-INF` 里签名 schemes、是否 v1-only、`lib/*/libflutter.so`/加固段名（判"是否易改包"，不动二进制）。

## 动态补充（有设备/模拟器时）

1. 系统代理 + 用户 CA 挂 `mitmproxy` 类流量记录（我们自带 :8798 代理），重放流量即 Jersey 面入口；
2. 固定证书：先代理看是否报 TLS 错误即判定有 pinning；有则记"需 frida/重打包"，不在本技能范围；
3. 改包验证签名校验：解包改一条字符串重打包安装，装上即跑 = 无校验。

## 判定与假阳性

- 端点必须能匿名/带测试号直接请求成功才算面；客户端里出现的内部域名先 DNS 确认可达；
- API key 是"公开客户端 key"很常见，只作候选并注明；Firebase 库 key 打 `identitytoolkit` 注册接口验证一次；
- deep link 成立要有接收组件且参数落进敏感动作。

## 证据

请求/响应绑定走流量工具（动态）；static 面把 grep 片段与文件路径写进 evidence。每条端点带一次真实响应。

## 边界

只装/只改测试包；不刷机、不破除加固；重打包后记录原始与测试包哈希。

## 收尾

产出：端点清单（方法/鉴权/参数）、deep link 清单、密钥候选、pinning/签名结论；把 HTTP 面转 `web-blackbox-recon` 继续。
