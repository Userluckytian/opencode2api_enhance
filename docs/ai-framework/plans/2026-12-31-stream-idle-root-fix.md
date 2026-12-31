# 阶段：流式 300s 硬切断治本修复（空闲看门狗 + 响应提交后解除总预算）

> **状态：** 已完成（Task 1–4 验证通过；本次提交发布 v2.2.6）
> **元规范:** `docs/ai-framework/phased-plan-driven.md`

**Goal:** 修复免费层引擎在模型持续思考/输出超过 `retry.timeout_seconds=300` 时被硬切断（`context deadline exceeded` → SSE 流失败）的问题；**不增大 300 秒总预算**，而是把「到达响应前的总预算」与「已建立流的健康判定」解耦：2xx 流提交后解除总预算，由可配置的空闲看门狗（默认 120s 无任何上游字节才取消）兜底。

**Architecture:** 引擎侧新增补丁 `12-stream-idle-timeout.patch`：新增可解除的 requestBudget 上下文（包装 `context.WithCancelCause`，预算耗尽时 `Err()==context.DeadlineExceeded` 保持既有错误分类；`Disarm()` 后 `Deadline()` 归零且不再触发），在 `handleInference` / `forwardSystemOne` / `handleRotation` 的 2xx 流式分支提交时 `Disarm()`；用 `streamIdleBody` 包装响应体，每次读到字节重置空闲计时器，超时通过取消请求上下文中断上游并把错误标成 `errStreamIdleTimeout`；`performance.stream_idle_timeout_seconds` 可配（0=默认 120s）。

**Tech Stack:** Go（引擎 1.24 快照 + 本地补丁链）、CI 补丁登记、Go 单测/集成测试。

**实施档位：** 全能（默认）
**子代理：** 不启用（本阶段为引擎小范围补丁 + 本地实测；代码审查由实现方自查并登记）

## Global Constraints

1. 不修改 `retry.timeout_seconds=300` 的数值（用户明确拒绝「提大 300」这种治标方案）。
2. 引擎源码改动全部进 `third_party/opencode2api-win/patches/12-stream-idle-timeout.patch`；同步登记 `scripts/fetch-free-tier-engine.ps1`、`.github/workflows/build-release.yml` 两处 `expected_patches`、`third_party/opencode2api-win/SOURCE.txt`、`docs/FREE-TIER-ENGINE.md`（若补丁数/说明受影响）。
3. 不发布新版本、不 push（需用户另行授权）；不改生产运行目录配置。
4. 密钥/凭证不进 git；临时测试产物清理。

## File Structure（预期变更）

| 文件 | 动作 | 职责 |
|------|------|------|
| `third_party/opencode2api-win/worktree/internal/config/config.go` | 修改 | 新增 `performance.stream_idle_timeout_seconds` + 校验 + 注释更新 |
| `third_party/opencode2api-win/worktree/internal/gateway/request_budget.go` | 新建 | 可解除 requestBudget 上下文、streamIdleBody 看门狗、错误哨兵 |
| `third_party/opencode2api-win/worktree/internal/gateway/gateway.go` | 修改 | `handleInference` / `forwardSystemOne` 使用 budget 并在流提交后 disarm+包裹 idle body |
| `third_party/opencode2api-win/worktree/internal/gateway/rotation.go` | 修改 | `handleRotation` / `rotationAttempt` 同上 |
| `third_party/opencode2api-win/worktree/internal/gateway/*_test.go` | 新建 | 预算上下文单测、活跃流超预算不断、空闲流超时被切 |
| `third_party/opencode2api-win/patches/12-stream-idle-timeout.patch` | 新建 | 补丁（由基线 diff 生成） |
| 补丁登记文件 | 修改 | fetch 脚本、CI 两处列表、SOURCE.txt、FREE-TIER-ENGINE.md |

## Task 1：引擎 requestBudget + streamIdleBody

**行为:** 总预算到点仍按原语义（`DeadlineExceeded`、504/413 分类不变）；流式 2xx 提交后 `Disarm()`，此后只要上游有字节就持续重置 idle 定时器；无字节达到 `stream_idle_timeout_seconds`（0→120s）则取消上游并返回可识别错误。

**Steps:**
1. 改 `internal/config/config.go`；新增 `internal/gateway/request_budget.go`。
2. 改 `gateway.go`（两处 handler）与 `rotation.go`，响应 body 关闭改为闭包（避免 defer 捕获旧 body 导致看门狗定时器未关闭）。
3. 跑：`cd third_party/opencode2api-win/worktree && GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -count=1 ./...`
   期望：全部 PASS。

## Task 2：单测 / 集成测试

**Files:** `internal/gateway/request_budget_test.go`、`internal/gateway/stream_idle_test.go`（或合并）

**行为:**
- 预算上下文：armed 时 `Deadline()` 非零、超时后 `Err()==context.DeadlineExceeded`；`Disarm()` 后不再超时且 `Deadline()` 零值。
- 活跃流：`Retry.TimeoutSeconds=1`、上游每 200ms 发一个 SSE 事件持续 ~2s 后正常结束 → 请求应完整成功（证明不再被 1s 总预算切断）。
- 空闲流：`Retry.TimeoutSeconds=30`、`StreamIdleTimeoutSeconds=1`、上游发一个事件后静默 → 请求应在 ~1–2s 内结束并带错误事件（证明看门狗兜底有效）。

**Steps:**
1. 写测试；
2. 跑：`go test -count=1 ./internal/gateway/... ./internal/config/...`
   期望：PASS；再跑全量 `go test -count=1 ./...` PASS。

## Task 3：补丁 12 生成 + 登记 + 干净应用验证

**Steps:**
1. 用固定快照解包 + 应用 01..11 作为基线，diff 生成 `patches/12-stream-idle-timeout.patch`（含 `diff --git` 头，新增文件带 `new file mode 100644`）。
2. 登记到 `scripts/fetch-free-tier-engine.ps1` `$PatchNames`、`.github/workflows/build-release.yml` 两处 `expected_patches`、`SOURCE.txt`、`docs/FREE-TIER-ENGINE.md`。
3. 模拟 CI：解包快照 → 仓库根 `git apply -p1 --directory=engine-src` 依次应用 12 个补丁（含 reverse check）→ `go test ./...` 全绿、`go build` 成功。
4. 构建候选 `opencode2api-win.exe`，记录 SHA256。

## Task 4：本地 dev（44180）真实验证

**行为:** 用候选引擎在 dev 环境（不覆盖生产）验证：普通流式对话正常；长于 300s 的持续流不再被切（可用长思考提示或本地慢速 SSE 桩验证引擎层）；空闲真实断流会被空闲看门狗切断。

**Steps:**
1. 备份 dev 引擎二进制并替换为候选；启动 `tauri:dev`（或直接隔离端口运行引擎 + 走公开代理）；用 WSL opencode CLI / curl 做流式请求验证并记录耗时与内容。
2. 还原 dev 引擎/关闭 dev 进程，不动生产 40000/40080；更新 `docs/issue-log/2026-12-31.md` 与 `OPEN.md`。

## 验收标准总表

| # | 标准 | 通过条件 | 验证责任人 |
|---|------|----------|-----------|
| 1 | 单测/集成测试 | `go test -count=1 ./...` exit 0；活跃流 > 总预算成功、空闲流被切 | 自动化（执行方） |
| 2 | 补丁链 | 01..12 干净 apply/reverse-check；CI 两处列表 + fetch 脚本 + SOURCE 同步 | 自动化（执行方） |
| 3 | 真实验证 | dev 环境流式对话/长流验证通过，生产未被改动 | 执行方实测 |
| 4 | 红线 | 未改 300；密钥未入库 | 执行方检查 |

## 风险与降级

| 风险 | 缓解 |
|------|------|
| 空闲默认 120s 误杀长停顿模型 | 字段可配，最大 86400s；默认与既有 WARP idle 2m 一致 |
| context 包装改变预算错误分类 | `Err()` 对预算耗尽返回 `context.DeadlineExceeded`；单测覆盖 504/413 相关 `errors.Is` |
| defer 捕获旧 body 泄漏定时器 | 关闭改为闭包读取当前 `resp.Body`，并由 idle body `Close()` 停止 timer |

## 给接手 AI 的完整提示词

你是本仓库实现代理。按 `docs/ai-framework/plans/2026-12-31-stream-idle-root-fix.md` 的 Task 1–4 顺序执行；不增大 `retry.timeout_seconds=300`；不发布、不 push；每步跑测试并以证据记录；完成后更新 `docs/issue-log/2026-12-31.md` 与 `OPEN.md`。
