# ADR-0016 · Norma 改为我方独立维护的 Harness 核心

- 日期：2026-12-12
- 状态：已接受（业主指令）
- 关联：[0002 执行底座来源](0002-copy-artex-as-execution-base.md) · [0006 SDK seam](0006-stop-dual-track-restart-resume-sdk-seam.md)

## 背景

Harness 的 `third_party/norma/` 已包含运行循环、上下文压缩、转录、子代理和
Windows 工具执行等本地补丁，但根依赖、内部 imports 和文档仍沿用原作者模块身份。
继续使用原身份会把我方核心与原作者的发布版本混淆，也使后续维护来源不清晰。

业主要求使用本机 GH CLI 创建公开、独立的核心仓库，后续不再与原版同步。

## 决定

1. 唯一维护仓库为 **https://github.com/j5tv9nfzhn-hue/norma**，独立建库，
   不建立 GitHub fork 关系，不设置指向原作者的 Git remote 或同步工作流。
2. 从当前 Harness 本地补丁快照开始，不用原版仓库代码覆盖现有行为。
   新模块身份为 `github.com/j5tv9nfzhn-hue/norma`，独立版本从 `v0.1.0` 开始；
   所有可执行源码、测试、require、replace 均使用新身份。
3. Harness 的模块身份 `github.com/Autumn-27/artex` 不变，本决策只迁移 Norma。
4. `third_party/norma/` 继续作为固定源码快照参与构建，根 `go.mod` 保留本地 replace；
   `third_party/norma.lock.json` 同时记录维护仓库、模块、版本、commit 和快照 SHA-256。
   它不是 git submodule，目录中不得包含嵌套 `.git`。
5. 核心修改先在独立仓库完成测试和版本发布，再显式更新 Harness 的
   require、源码快照和锁定记录；已经发布的 tag 不得移动。原作者仓库只保留历史溯源意义，
   不再作为代码、依赖更新或发布来源。
6. 许可证和版权归属必须保留。原 Norma 的 Apache-2.0 原文及版权放在
   `LICENSES/Apache-2.0.txt`，修改和来源见 `NOTICE`。本地快照含已有 Harness 改动，
   因此派生分发沿用 AGPL-3.0；不宣称改写原作者许可，也不把已有改动宽松化。

## 验证与维护

- 宿主执行 `go vet ./...` 与完整非数据库测试；涉及契约时按项目规则补隔离 PostgreSQL 测试。
- 根模块 `./...` 不包含嵌套模块，核心必须另跑：

  ```bash
  go -C third_party/norma vet ./...
  go -C third_party/norma test ./... -count=1 -timeout=10m
  ```

- Harness 的 snapshot 契约测试校验 require/replace、嵌套 module 和完整快照哈希；
  CI backend 单独测试嵌套核心。独立仓库有 Linux/Windows 检查，不需要真实模型密钥。
- 保留旧文档、历史出处中的原作者路径，不把来源台账重写成我方原创。

## 本次迁移边界

仅机械替换 Go 模块路径、增加来源/许可说明及版本锁定/测试，不改模型协议、
工具权限、提示词、压缩和委派语义。源码原始字节在临时备份中保留；
`third_party/norma/BASELINE.sha256` 记录迁移前 210 个输入文件的哈希。
当前目录来自无 `.git` 的源码包，因此未初始化、提交或推送整个 Harness 仓库；
独立 Norma 使用单独工作目录。

迁移验证：Harness 编译、vet、非数据库全量测试通过，核心 vet 通过；核心 NOA 两包
存在 7 项测试失败，已从迁移前原始字节快照复现，未在本次迁移中改动行为或屏蔽检查。
明细随核心版本记录在 `third_party/norma/KNOWN-ISSUES.md`。隔离数据库集成未执行，
不可将基础测试中数据库用例的跳过视为通过。

首个 tag 的 [远端 CI](https://github.com/j5tv9nfzhn-hue/norma/actions/runs/48967994998)
已完成：Linux/Windows vet 均通过，测试均在 NOA 两包失败。Windows 复现上述 7 项；
Linux 另出现 `TestMostlyCompetentModelStaysBounded/seed2024` 越窗失败，
而 Windows 只读目录前提失败在 Linux 不出现。本迁移不将该基线称为全量绿灯。
