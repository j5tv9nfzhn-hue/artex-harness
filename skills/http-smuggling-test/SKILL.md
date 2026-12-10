---
name: http-smuggling-test
description: HTTP 请求走私验证（CL/TE 等解析差异）。目标前面有代理+源站链（CDN、LB、nginx→gunicorn 等）、需要判定前后端对边界解析不一致时使用。
license: AGPL-3.0
---

# HTTP 请求走私验证

判据核心：**同一个字节流，前端代理与后端对"第二个请求从哪开始"理解不同**。只有在代理和源站都受我们控制节奏的注入点才成立，静态单机直连没有意义。

## 前置侦察

1. 确认链路：响应头（`Via`/`Server`/`X-Cache`/CDN 特征）、`TRACE`/OPTIONS 行为、多次请求的连接复用迹象（`Connection: keep-alive` 下响应错位）；
2. 末端服务判别：不同前端（nginx/haproxy/cloudfront）对 `Transfer-Encoding`、重复头、`Content-Length` 歧义容忍度不同，先看错误页与 header 归一化；
3. 直连源站的对照（能拿到源 IP 时）——走私只在代理上生效，直连正常是判据的一部分。

## 探测（按顺序，一次只测一种）

1. **CL.TE**：`Content-Length` 与 `Transfer-Encoding: chunked` 同发，body 里塞带 CL 前缀的毒块，观察第二次请求的响应被"提前消费"。
2. **TE.CL**：反序，chunked 头 + 一个 CL 声明，毒块构造 chunk 大小撒谎。
3. **TE 变体**：`Transfer-Encoding: xchunked`、大小写/空格变形、双 TE 头（一处 chunked 一处 identity）、`Content-Length: 6, 6`。
4. **判定信号**：下一次请求返回上一请求的应答 / 超时（毒块残留堵塞连接）/ 403·400 出现的位置与直连不一致。三种都属阳性形态，分别记录。

## 证明（不靠单次错位）

- **复现两连发**：同一 TCP 连接连续两条（curl `--http1.1` 两请求同连接，或脚本 socket），第二条的响应属于第一条 = 最小证明；
- 记录成对流量：基线（正常两连发）+ 走私（毒块两连发），把 socket 级别交互写进 evidence；
- 影响升级：把毒块改为"前缀劫持下一位用户请求"（前缀 + 无害路径），说明可缓存污染或凭据串味。

## 假阳性甄别

- 连接池随机错位 vs 走私：正常两连发必须稳定不乱，走私形态要**稳定重现 ≥2 次**；
- 429/502 被误读为走私：看响应体归属，不是状态码；
- 末端直接支持 chunked 时 TE.CL 常见假阴性：换 TE 变体；
- HTTP/2 链路不走本技能（h2 的走私面需降级探测，先记录协议再决定）。

## 边界

只发 GET/HEAD 类毒块优先；带 body 的 POST 会有状态变化，先确认目标可容忍。慢请求窗口内保持连接。

## 收尾

写清：链路、变体、稳定复现命令、影响（下一位用户响应被读/缓存投毒）；转 `exploit-evidence-standard` 后 `report_finding`。
