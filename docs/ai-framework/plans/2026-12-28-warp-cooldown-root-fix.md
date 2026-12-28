# 阶段：WARP 冷却账本治本修复（可重验 + 短冷却 + 状态可见）

> **状态：** 已完成（候选二进制已构建并隔离验收，生产未部署；独立代码审查子代理不可用已登记跳过）  
> **For agentic workers:** 按 Task 顺序执行；每 Task 测完再进下一 Task。  
> **交接提示词**见文末「给接手 AI 的完整提示词」。  
> **元规范:** `docs/ai-framework/phased-plan-driven.md`

**Goal:** 修复 OpenCode 免费层引擎把 `/64` 固定冷却 24h、冷却条目命中即丢弃不重验、以及 WARP 初始化失败被管理器显示成「运行中」的根因，使冷却条目可自动重验恢复、429 不再无脑烧 24h、状态如实可见。

**Architecture:** 引擎侧新增本地补丁 `09-warp-cooldown-revalidation.patch`（在 `third_party/opencode2api-win/patches/` 体系内，不改上游）：冷却中的 `/64` 在遇到新注册候选时做带节流的 precheck 重验，通过即清除冷却；配额冷却从固定 24h 改为可配置短冷却（默认 5m）+ 每 5 分钟后台扫描重验冷却条目（无冷却跳过，有则串行注册+precheck）；`FreeUsageLimitError` 首次 429 仅标记可疑不立刻烧出口，二次仍 429 才短冷却；WARP 启用但池初始化失败时 `/healthz` 返回 degraded + `warp_init_failed`。管理器侧解析 503 body、把 WARP 不可用/冷却账本暴露到状态与前端，不再只剩「运行中」。

**Tech Stack:** Go（主仓库 Go 1.22；引擎 Go 1.24 源码快照 + 补丁）、React/TypeScript/Vite、现有引擎补丁与 CI 构建链。

**实施档位：** 全能（默认）  
**子代理：** 启用（只作用于「独立角色」——代码审查 + 验收；如执行环境不可用则按档位登记跳过项，不冒充全绿）

---

## 前置阅读（必须）

| 优先级 | 文件 |
|--------|------|
| P0 | `docs/ai-framework/phased-plan-driven.md` |
| P0 | 本文件 |
| P0 | `docs/issue-log/2026-12-28.md`（#1 诊断与 08:44–08:47 隔离实测） |
| P0 | `docs/FREE-TIER-ENGINE.md`（引擎补丁/构建/GPL 约束） |
| P1 | `AGENTS.md`、`CODE_REVIEW.md` |
| P1 | `third_party/opencode2api-win/patches/08-pool-lifecycle.patch`（补丁写法参考） |

**仓库路径：** `D:\AI_Projects\opencode2api_guide\opencode2api_enhance`  
**基线分支：** 从 `main` 拉 `feat/phase-warp-cooldown-root-fix`

---

## Global Constraints（冲突时以本节为准）

1. **生产不动**：本阶段禁止修改 `C:\Users\ASUS\AppData\Roaming\opencode2api-manager\` 下的配置、冷却账本、运行目录，禁止启停/重启生产 `opencode2api-win.exe`、生产 40000/40080/40081 端口服务。所有真机验证在独立临时目录 + 独立端口（如 40082）完成，测完杀进程并清理临时目录。部署生产需人类另行明确授权（列为下阶段）。
2. 密钥/凭证不进 git；不提交临时日志、临时配置、`worktree/`（已被 `.gitignore` 忽略）。
3. **GPL/补丁边界**：引擎源码改动只落在 `third_party/opencode2api-win/patches/09-warp-cooldown-revalidation.patch`；`worktree/` 仅作本地暂存，不提交；同步更新 CI 补丁清单、`scripts/fetch-free-tier-engine.ps1`、`SOURCE.txt`、`docs/FREE-TIER-ENGINE.md`，缺一不可。
4. **明确不做（本阶段）**
   - ❌ 不自动清空生产冷却账本；不新增「重置冷却」自动按钮/自动重启逻辑（只读展示账本）。
   - ❌ 不改上游 `opencode.ai` 协议、不改节点池/farm/mihomo 逻辑、不改注册代理选择。
   - ❌ 不新增第三方依赖；不重构无关网关代码。
   - ❌ 不删除既有 `manual`（人工封禁）冷却条目。
5. **Git：** 小步 commit；**默认不 push**，除非人类明确要求。
6. **YAGNI：** 本阶段只解决冷却/重验/状态可见；不改 UI 布局与其它页面。

---

## 阶段开头：上阶段遗留（必填小节——上一阶段验证不通过项）

> 无（本阶段是 `docs/issue-log/2026-12-28.md` #1 诊断的治本阶段，非上阶段交付遗留）。

| 上阶段遗留项 | 来源（测试/验证/审查） | 未通过原因 | 状态 |
|-------------|----------------------|-----------|------|
| 无 | — | — | — |

---

## 跳过项（因档位未做，**非缺陷**，待补做）

| 跳过项 | 原因 | 待补做 |
|--------|------|--------|
| 生产部署与新引擎现网长期观察 | 用户要求「先不动」生产；部署需人类授权 | ⬜ 下阶段人类确认后执行 |
| 真实 GUI 浏览器点验（OpenCode 页面 WARP 区块） | 需运行管理器前端；本阶段只做 `npm run build` + 隔离引擎真机请求验证 | ⬜ 下阶段部署前补做 |
| 独立代码审查（阶段级） | review 子代理调用返回「账号池为空」，无法执行 | ⬜ 待子代理可用后补做；本阶段已做实现方自查 |

---

## 与前后阶段

| 阶段 | 状态 | 交付 |
|------|------|------|
| 上阶段（2026-12-28 诊断） | ✅ | `docs/issue-log/2026-12-28.md` #1：根因定位 + 隔离实测证明冷却账本过期 |
| **本阶段** | ⬜ | 引擎 patch 09 + 管理器/前端状态修复 + 隔离真机验收；候选二进制（不部署生产） |
| 下阶段 | ⬜ | 人类授权后：部署新引擎到生产、清/不清账本的决策、现网观察 24h、发布打包 |

---

## File Structure（预期变更）

| 文件 | 动作 | 职责 |
|------|------|------|
| `third_party/opencode2api-win/worktree/internal/config/config.go` | 修改（仅暂存，最终进 patch 09） | `WarpConfig` 新增 `QuotaCooldownSeconds` / `RecheckSeconds` + 校验默认 |
| `third_party/opencode2api-win/worktree/internal/warp/pool.go` | 修改（进 patch 09） | 冷却重验、短冷却、首次 FreeUsageLimit 不烧出口、`Options.Verifier` |
| `third_party/opencode2api-win/worktree/internal/warp/exit.go` | 修改（进 patch 09） | 出口侧 quota 可疑标记（首次 FreeUsageLimit 不惩罚） |
| `third_party/opencode2api-win/worktree/internal/warp/*_test.go` | 修改/新建（进 patch 09） | 重验/节流/短冷却/首次 429/人工冷却不重验 单测 |
| `third_party/opencode2api-win/worktree/internal/gateway/runtime.go` | 修改（进 patch 09） | 先建 gateway 再建 pool 注入 verifier；WARP 初始化失败保留配置意图并记录错误 |
| `third_party/opencode2api-win/worktree/internal/gateway/gateway.go` | 修改（进 patch 09） | 保存 `warpInitErr`（或等价字段）供 health 使用 |
| `third_party/opencode2api-win/worktree/internal/gateway/health.go` | 修改（进 patch 09） | WARP 启用但池失败 → 503 degraded + `warp_init_failed` + `warp.status=unavailable` + `last_error` |
| `third_party/opencode2api-win/worktree/internal/gateway/warp.go` | 修改（进 patch 09） | 注释/日志对齐「首次 FreeUsageLimit 不立即退出口」 |
| `third_party/opencode2api-win/patches/09-warp-cooldown-revalidation.patch` | 新建 | 上述引擎改动的统一补丁（含引擎测试文件） |
| `third_party/opencode2api-win/SOURCE.txt` | 修改 | 登记补丁 9；01..08 → 01..09 |
| `scripts/fetch-free-tier-engine.ps1` | 修改 | `$PatchNames` 加 09；`Test-FinalPatched` 改为校验 09 完成态/标记 |
| `.github/workflows/build-release.yml` | 修改 | 两处 `expected_patches` 加 09；源码断言与二进制 marker 增加新标记 |
| `docs/FREE-TIER-ENGINE.md` | 修改 | 补丁范围 01..08 → 01..09；记录新配置项与 healthz 契约 |
| `core/manager/freetier_engine.go` | 修改 | 503 body 解析；WARP 未上报/初始化失败映射 `warp_state=unavailable` + Error；`state=degraded` |
| `core/manager/freetier_cooldown.go` | 修改 | `Cooling` 只计未到期；新增 `Expired` / `EarliestUntil` |
| `core/manager/freetier_cooldown_test.go` | 修改 | 覆盖到期过滤/最早到期/损坏文件兼容 |
| `core/manager/freetier_engine_status_test.go`（或现有测试文件） | 新建/修改 | 503 body 解析、缺失 warp 字段映射、旧引擎兼容 |
| `src/lib/api.ts` | 修改 | `WarpCooldownState` 新字段；`degraded` 状态类型兼容 |
| `src/pages/OpenCodePage.tsx` | 修改 | WARP 区块按配置/有效池大小渲染；`degraded` 徽章；账本只读展示；降级提示不过滤 |
| `docs/issue-log/2026-12-28.md`、`docs/issue-log/OPEN.md` | 修改 | 回填实施与验收证据，状态更新 |

---

## 配置或 API 契约

### 引擎 config（`warp` 段，新增可选字段；`DisallowUnknownFields` 由引擎自身解析）

```json
"warp": {
  "quota_cooldown_seconds": 300,
  "recheck_seconds": 300
}
```

- `quota_cooldown_seconds`：配额 429 的默认冷却时长（秒）；缺省/0 = 300（5m）；负数报错；上限 86400（24h）；`Retry-After` 可延长但不超上限。
- `recheck_seconds`：后台重验扫描周期/同一冷却 `/64` 两次重验最小间隔（秒）；缺省/0 = 300（5m）；负数报错；上限 86400。每周期无冷却条目跳过；有则最多串行尝试 `min(冷却数, 8)` 次注册+严格 precheck（前缀随机，无法强制指定 `/64`）。
- 管理器本阶段**不写**这两个字段（引擎按默认值生效）；旧引擎不认识它们也不会被写坏。

### 引擎 `/healthz` 新增/变化

WARP 配置启用但池初始化失败（`g.warp == nil`，后台 `retryWARP` 进行中）：

- HTTP **503**；`status:"degraded"`；`ready:false`；`issues` 包含 `"warp_init_failed"`；
- `warp` 字段存在：`{"status":"unavailable","state":"unavailable","active":0,"size":<pool_size>,"last_error":"<最近初始化错误>"}`；
- `warp.last_error` 为新增可选字段（`json:"last_error,omitempty"`）。

池正常时保持既有字段不变；初始化成功并重试恢复后回到 200/`warp.status=ready`。

### 管理器 `WarpCooldownState`（`GET /api/admin/free-tier/warp-cooldown`）

```json
{
  "path": "...",
  "cooling": 36,
  "expired": 13,
  "earliest_until": "2026-12-28T09:34:00+08:00",
  "exists": true,
  "corrupt": false
}
```

- `cooling`：仅统计 `until > now` 的条目（修正现状把已过期条目也算入的问题）；
- `expired`：已过期条目数；
- `earliest_until`：未到期条目中最早到期时间（RFC3339，无则为空）。

---

## Task 1：引擎 patch 09（冷却可重验 + 短冷却 + 首次 429 不烧出口 + healthz 失败态）

**Files:**
- `third_party/opencode2api-win/worktree/internal/config/config.go`
- `third_party/opencode2api-win/worktree/internal/warp/pool.go`、`exit.go`、`*_test.go`
- `third_party/opencode2api-win/worktree/internal/gateway/runtime.go`、`gateway.go`、`health.go`、`warp.go`
- `third_party/opencode2api-win/patches/09-warp-cooldown-revalidation.patch`（导出）
- `third_party/opencode2api-win/SOURCE.txt`、`scripts/fetch-free-tier-engine.ps1`、`.github/workflows/build-release.yml`、`docs/FREE-TIER-ENGINE.md`

**行为：**

1. **配置字段**：`WarpConfig` 增加 `QuotaCooldownSeconds int json:"quota_cooldown_seconds,omitempty"`、`RecheckSeconds int json:"recheck_seconds,omitempty"`；`Normalize()` 校验非负、0→默认、上限 86400。`Options` 增加 `QuotaCooldown time.Duration`、`RecheckInterval time.Duration`、`Verifier Verifier`；`newPool` 把 verifier 写入 `p.verify`，并保存 `quotaCooldown`/`recheckInterval` 默认 5m/5m。
2. **构建顺序/verifier 注入**：`RuntimeController.build` 改为先用 `warpPool=nil` 构造 `Gateway`，再调用 `selectWARP(cfg, deadline, gateway.verifyWARPEgress)` 创建/复用池，成功后把池挂到 `gateway.warp`；`selectWARP` 把 verifier 传进 `warp.Options`；复用已有池时仍调用 `SetVerifier`。保证**首次注册的 `createExit` 就有 verifier 可做重验**。
3. **冷却条目重验**：`createExit` 中，候选 `key` 命中 `p.cooling` 且未过期时：
   - 若 `p.manual[key]` 为真 → 仍按原逻辑丢弃（人工封禁不自动解）；
   - 若 `p.verify != nil` 且该 key 距离上次重验超过 `recheckInterval`（进程内 `lastRecheck map[string]time.Time`，首次为可重验）：
     - 直接调用严格预检（区分三种结果：`2xx` / `ErrEgressSpent` / 其他不确定）；
     - `2xx`：删除 `p.cooling[key]`（`manual` 不动）、`saveCooling()`、标记 `p.reserved[key]=true`，记录日志 `revalidated ... restored` 并接纳该候选；
     - `ErrEgressSpent`：更新 `p.cooling[key] = max(旧值, now + quotaCooldown)`、更新 `lastRecheck`、`saveCooling()`，丢弃候选；
     - 其他错误：保持冷却、更新 `lastRecheck`，丢弃候选；
   - 若 key 在 `p.reserved`（已有活跃出口）→ 仍直接丢弃，不重验；
   - 注意：普通新出口仍走原 `checkQuota`（`nil` 视为准入，不确定错误仍准入 unproven）；只有**冷却重验**要求严格 `2xx` 才清除冷却。
4. **短冷却**：`quotaCooldownFor` 改为使用池配置的 `quotaCooldown`（默认 5m），`Retry-After` 可延长、封顶 24h；更新 `TestQuotaCooldownFixed24h` 为符合新语义的测试（默认 5m、Retry-After 延长、24h 封顶）。
5. **首次 FreeUsageLimitError 不烧出口**：`Pool.Report` 在 `status==429` 且 body 命中 free usage limit 标记（`freeusagelimiterror` / `free usage limit` / `usage limit reached`）且该 exit 尚无 quota strike 时：
   - 仅给 exit 打上「quota suspect」标记并返回，不 `penalize`、不退出 active 环；
   - 同一 exit 在未出现 2xx 前再次收到同类 429 → 按原路径 `penalize(..., penaltyQuota)`（短冷却）；
   - 任意 2xx 成功（`noteSuccess` / `Report` 2xx）清除该 exit 的 suspect 标记；
   - 更新 `doWarpAnonymousUpstream` 日志/注释：`exit_retired` 不再恒为 true（首击仅标记可疑）。
6. **healthz 失败态**：`RuntimeManager` 的 WARP 启动失败回退路径不再把 `cfg.Warp.Enabled` 改成 false 后丢失意图；改为让 `Gateway` 保持 `Warp.Enabled=true` 并记录 `warpInitErr`（`build` 增加跳过 WARP 的参数/字段）；`handleHealth` 在 `g.cfg.Warp.Enabled && g.warp == nil` 时按「API 契约」输出 503 degraded + `warp_init_failed` + `warp.status=unavailable` + `last_error`。后台 `retryWARP` 成功后新 runtime 的 `warp` 正常，`warpInitErr` 清空。
7. **单测（写入 worktree，随 patch 09 一起被 CI 执行）**：
   - `TestCooledExitRevalidatedOnSuccess`（冷却表有未到期 key；verifier 返回 nil；`createExit` 返回该 exit 且冷却表删除该 key）
   - `TestCooledExitKeptOnSpent`（verifier 返回 `ErrEgressSpent`；候选丢弃、冷却保留且到期时间被刷新）
   - `TestCooledExitInconclusiveKeepsCooling`（其他 error 不清冷却）
   - `TestManualCoolingNotRevalidated`（manual 为 true 时不调用 verifier）
   - `TestCoolingRecheckThrottled`（同 key 间隔内不重复调用 verifier）
   - `TestQuotaCooldownUsesConfiguredDuration`（默认 5m、Retry-After 延长、24h 封顶）
   - `TestFirstFreeUsageLimitKeepsExitActive` / `TestSecondFreeUsageLimitPenalizes` / `TestSuccessClearsQuotaStrike`
   - `TestHealthWarpInitFailed`（或 gateway 现有测试风格的 handler 测试：503 + issue + warp 字段）
8. **补丁与构建链同步**：
   - 导出 `09-warp-cooldown-revalidation.patch`（相对 snapshot+01..08 的干净 diff；新测试文件包含在 patch 内）；验证在仓库根对全新解包树按 01→09 顺序 `git apply -p1 --directory=<clean-dir> --check/apply/--reverse --check` 全部通过。
   - `scripts/fetch-free-tier-engine.ps1`：`$PatchNames` 加 09；`Test-FinalPatched` 增加新标记断言（如 `QuotaCooldownSeconds`、`warp_init_failed`、`quotaStrike`/等价标记），并把完成态反向校验改为针对 09。
   - `.github/workflows/build-release.yml`：两处 `expected_patches` 加 `"09-warp-cooldown-revalidation.patch"`；源码 grep 断言与二进制 marker 列表增加新标记（如 `quota_cooldown_seconds`、`warp_init_failed`）。
   - `third_party/opencode2api-win/SOURCE.txt` 增加「文件 9」说明并更新 `01..08` 表述；`docs/FREE-TIER-ENGINE.md` 同步 01..09 与契约。
9. 跑：
   ```bash
   (cd third_party/opencode2api-win/worktree && GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -count=1 ./...)
   ```
   期望：exit 0，所有既有 + 新增测试通过。
10. 生成候选二进制到临时路径（**不覆盖生产 bin、不部署**）：
    ```powershell
    powershell -ExecutionPolicy Bypass -File scripts\fetch-free-tier-engine.ps1 -OutBin "$env:TEMP\opencode2api-win-candidate.exe"
    ```
    期望：exit 0；记录 SHA256、补丁清单、buildinfo；保存路径供 Task 4 使用。
11. Commit：`🐛 fix(engine): WARP 冷却可重验与短冷却并暴露初始化失败状态`

---

## Task 2：管理器状态与冷却账本接口修复

**Files:**
- `core/manager/freetier_engine.go`
- `core/manager/freetier_cooldown.go`
- `core/manager/freetier_cooldown_test.go`、新增/修改引擎状态单测
- `src/lib/api.ts` 中类型（可与 Task 3 一起提交，也可单独）

**行为：**

1. `FreeTierEngineStatus()`：
   - `/healthz` 返回 200 或 503 时都解析 body（不再非 200 直接 return）；仅当 HTTP 错误/body 为空/JSON 不可解析时按旧逻辑置 `Running=probePort`、`State=failed`；
   - 解析成功时 `Running=true`；`Healthy = status==200 && hz.Ready`（或 `status==200 && hz.Status=="ok"` 且 ready）；若 503：`State="degraded"`，`Error` 优先 `hz.Warp.LastError`，否则 `hz.Issues` 拼接；
   - 填 `ModelTotal/ModelShown` 与 `Warp*`（与 200 相同）；若 `hz.Warp == nil` 且 `engine_warp_enabled(cfg)` 为真 → 强制 `WarpState="unavailable"`、`WarpStatus="unavailable"`、`Error="引擎未上报 WARP 状态（可能未初始化）"`（旧引擎兼容，不把缺失当异常但也不静默）；
   - `hz.Warp` 结构新增 `LastError string json:"last_error"` 解析；
   - 旧引擎（无新字段）行为不得回归：200 无 warp 且 `engine_warp_enabled=false` 时保持原样。
2. `WarpCooldown()`：
   - 解析 `cooling` 时按当前时间过滤：`Cooling` 只计未到期；新增 `Expired` 计数；`EarliestUntil` 取未到期最早 `until`（RFC3339；解析失败条目忽略）；
   - 损坏文件仍 `Corrupt=true`、`Cooling=0`；不存在文件 `Exists=false`；
   - 注意：`ResetWarpCooldown` 的返回值语义保持「删除前状态」；测试相应更新。
3. 新增/更新单测（表驱动）：
   - 503 body（degraded + warp unavailable + last_error + models total/exposed）→ `Running=true, Healthy=false, State="degraded", WarpState="unavailable", ModelShown>0, Error=last_error`；
   - 200 body 含 warp ready → 原行为不变；
   - 200 无 warp 且配置 `engine_warp_enabled=true` → `WarpState="unavailable"` 且有 Error；
   - 200 无 warp 且 `engine_warp_enabled=false` → 旧行为（不报异常）；
   - `WarpCooldown`：未到期/过期混合统计、`EarliestUntil`、损坏文件、不存在文件。
4. 跑：
   ```bash
   go build ./...
   go vet ./...
   go test ./core/manager/ -run 'TestWarpCooldown|TestFreeTierEngineStatus' -count=1
   ```
   期望：exit 0。若执行 `go test ./core/manager/` 出现仓库已知历史时间炸弹失败，须在验收表如实记录并附失败项，不得写成全绿。
5. Commit：`🐛 fix(manager): 解析引擎 503 状态并修正冷却账本统计`

---

## Task 3：前端 OpenCode 页 WARP 状态可见

**Files:**
- `src/lib/api.ts`
- `src/pages/OpenCodePage.tsx`

**行为：**

1. 类型：`WarpCooldownState` 增加 `expired: number`、`earliest_until?: string`；`FreeTierEngineStatus` 已含 `warp_state`/`error`，无需重复。
2. 状态徽章：`stateBadge` 支持 `degraded`（如 `bg-amber-50 text-amber-700`，文案「降级」）；`engineRestarting`/`starting` 优先级保持。
3. WARP 区块渲染条件：
   - `const warpTarget = status?.warp_size || status?.warp_pool_effective || 0`；
   - 出口池计数行在 `warpTarget > 0 || Boolean(status?.warp_state) || Boolean(status?.warp_status)` 时渲染（不再因 `warp_size=0` 整块消失）；
   - 池相位：优先 `warpPoolPhase(status)`；若 `warp_state` 缺失但 WARP 已配置且 `warp_active===0`，回退显示「无可用出口」而非整块隐藏；
   - 当 `warp_state==='unavailable'` 或（`engine_warp_enabled` 已配置且无 `warp_status`）时，在状态总览显示明确提示条：`WARP 未初始化：<status.error || '后台重试中'>`。
4. 冷却账本展示：`reload()` 并行调用 `api.freeTierWarpCooldown()`（用 `Promise.allSettled`，失败不阻塞其它数据）；在 WARP 区块显示只读文案：`冷却账本 N 个`（`cooling`）+ `最早 <相对时间> 到期`（用已有 `fmtRel` 渲染 `earliest_until`）+ `已过期 M 个`（若 `expired>0`）；不新增自动清空按钮/自动重启。
5. 降级提示：移除 `!reason?.includes('未做降级')` 的静默过滤；`warp_fallback.applied` 时根据文案显示：reason 含「未做降级」用 amber 提示「WARP 持续为空（保持 WARP 模式）」，否则按原 orange「已自动降级」。
6. 跑：
   ```bash
   npm run build
   ```
   期望：exit 0（`tsc -b && vite build` 无报错）。
7. Commit：`🐛 fix(ui): OpenCode 页展示 WARP 不可用与冷却账本`

---

## Task 4：隔离真机验收（不动生产）+ 文档回填

**Files:**
- `docs/issue-log/2026-12-28.md`、`docs/issue-log/OPEN.md`
- 验收记录写入本计划文末/验收表

**行为：**

1. 用 Task 1 产出的候选二进制在**临时目录**启动隔离引擎（参考 `docs/issue-log/2026-12-28.md` 的实测方法）：
   - 复制生产 `config.json` + `models.catalog`/`models.dev`，**复制一份旧格式冷却账本**（`config.json.warp-state.json`，含未到期的 24h 冷却条目，例如当前生产账本里的 `2a09:bac1:7680:28::/64`、`2a09:bac1:76c0:28::/64`、`2a09:bac5:6212:28::/64`）；
   - `listen=127.0.0.1:40082`，`warp.pool_size=1`；
   - 期望：新引擎启动时对冷却候选做重验，不再因全部命中冷却账本而失败；应出现 `ready at` 日志且 `GET /healthz` 200 且 `warp.active>=1`，旧账本中可用的 key 被清除（或至少该出口 ready）；
   - 发真实 `/v1/chat/completions`（`deepseek-v4.1-flash-free`，`max_tokens=8`，`Authorization: Bearer <config.server_keys[0]>`），期望 HTTP 200。
2. 失败态验收：用同一候选二进制构造 WARP 初始化失败场景（例如临时把 `warp.socks_udp` 指向不可用端口/不可达注册代理，确保 90s 内不产生成功出口），期望：
   - `GET /healthz` 返回 503 且 body 含 `"status":"degraded"`、`issues` 含 `"warp_init_failed"`、`warp.status=="unavailable"`、`warp.last_error` 非空；
   - 用管理器 `FreeTierEngineStatus` 相关单测/临时实例验证映射为 `state=degraded, healthy=false, warp_state=unavailable`（若启管理器临时实例成本高，则以 Task 2 单测为准并在验收表写明）。
3. 清理：终止隔离进程，删除临时目录；确认生产 `opencode2api-win.exe` PID 未变、生产账本/配置未被修改（记录校验和或 mtime 前后一致）。
4. 文档：把命令输出摘要、候选二进制 SHA256/buildinfo、隔离测试前缀与 HTTP 状态写入 `docs/issue-log/2026-12-28.md` #1 和 `OPEN.md`；状态从「待处理」改为「已修复待验证（未部署）」。
5. Commit：`📝 docs(issue-log): 记录 WARP 冷却治本修复与隔离验收证据`

---

## 代码审查（阶段级环节，验收前；按档位执行）

**审查方：** 独立角色（非本阶段实现者；子代理启用时用 review 子代理，不可用则登记跳过）

**审查面：** 代码风格 / 测试完整性 / 依赖合理性 / 架构红线 / 安全（密钥、注入、越权）/ API 契约一致性 / GPL 补丁链完整性

| 审查项 | 结论（✅/⚠️/❌） | 问题清单 |
|--------|------------------|----------|
| 风格 | ⬜ 跳过 | 独立 review 子代理不可用（账号池为空）；实现方已自查 |
| 测试完整性 | ⬜ 跳过 | 同上；新增引擎/管理器单测已跑通 |
| 依赖与架构红线 | ⬜ 跳过 | 同上；未新增依赖 |
| 安全 | ⬜ 跳过 | 同上；无密钥入库/无生产文件改动 |
| API 契约 | ⬜ 跳过 | 同上；契约已写入 FREE-TIER-ENGINE.md 与计划 |
| GPL/补丁链（01..09 + CI/脚本/SOURCE） | ⬜ 跳过 | 同上；01→09 补丁应用与构建脚本已实测通过 |

**结论：** ⬜ 跳过（review 子代理返回「账号池为空」，按档位登记跳过项，不冒充通过；待子代理可用后补做）

---

## 验收标准总表

| # | 标准 | 通过条件 | 验证责任人 |
|---|------|----------|-----------|
| 1 | 引擎单测 | `(cd third_party/opencode2api-win/worktree && GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -count=1 ./...)` exit 0，含新增重验/短冷却/首次 429/healthz 测试 | 自动化（执行方） ✅ 2026-12-28：gateway ok 0.69s / protocol ok / warp ok 12.32s |
| 2 | 补丁链可复现 | 全新解包快照后按 01→09 `git apply --check/apply/--reverse --check` 全部通过；`fetch-free-tier-engine.ps1` + CI expected_patches + SOURCE.txt + FREE-TIER-ENGINE.md 全部含 09 且 marker 断言通过；候选二进制 `go version -m` 核对 | 自动化（执行方） ✅ 2026-12-28：01→09 全过；脚本构建候选 sha256 `1C57DFBEDAF159DBDB092B9790149F6F1857908382EDE6E317F113C2771A7E0A` |
| 3 | 管理器单测/构建 | `go build ./...`、`go vet ./...` exit 0；`go test ./core/manager/ -run 'TestWarpCooldown\|TestFreeTierEngineStatus' -count=1` exit 0；新增 503/缺 warp/账本统计测试覆盖 | 自动化（执行方） ✅ `go build ./...`、`go vet ./core/manager/...`、定向测试（0.6s）通过；⚠️ 全量 `go vet ./...` 因既有 `web/asksuggest_test.go` 引用不存在 `App` 失败（与本次无关） |
| 4 | 前端构建 | `npm run build` exit 0 | 自动化（执行方） ✅ 2026-12-28：tsc + vite build 通过（12.3s） |
| 5 | 隔离真机：冷却账本重验 | 候选引擎带旧 24h 冷却账本在临时目录启动后能重验并 ready；真实 chat 请求 HTTP 200；日志有 `revalidated`/`ready at` 证据 | 自动化 + 隔离实测（执行方） ✅ 2026-12-28：旧账本 65 条/继承 52；`revalidated and restored at 2a09:bac1:76a0:28::4d0:6e`，7.0s ready，chat HTTP 200（2.0s），cooling 52→51 |
| 6 | 隔离真机：失败态可见 | 构造 WARP 初始化失败时 `/healthz` 503 + `warp_init_failed` + `warp.status=unavailable` + `last_error`；管理器映射单测 `degraded`/`warp_state=unavailable` | 自动化（执行方） ✅ 2026-12-28：`socks_udp=127.0.0.1:1` → healthz 503 `degraded/ready=false/issues含warp_init_failed/warp.unavailable+last_error`；管理器单测覆盖 |
| 7 | 生产未动 | 隔离测试前后生产引擎 PID/账本/配置未变；临时进程/目录已清理 | 自动化（执行方） ✅ 2026-12-28：生产 PID 106616、config mtime 09:02、备份账本不变；临时目录清理；生产 `ready, active=4` |
| 8 | 红线/密钥 | 无生产文件改动、无密钥入库、未 `git push`；`git status` 仅预期文件 | 自动化（执行方） ✅ 未 push；仅提交 4 个代码/补丁 commit；`docs/issue-log/*` 按仓库 .gitignore 本地维护 |
| 9 | 代码审查 | 审查结论 ✅ 或 ⚠️（问题已登记）；❌ 不通过则下放下阶段 | 独立角色（非实现者） ⬜ 跳过：review 子代理返回「账号池为空」，已登记跳过项 |
| 10 | 文档回填 | issue-log 2026-12-28 #1 与 OPEN.md 状态/证据更新 | 执行方 ✅ 已更新 2026-12-28.md / OPEN.md / 本计划验收表 |

---

## 风险与降级

| 风险 | 缓解 |
|------|------|
| 冷却重验 precheck 增加上游最小请求消耗 | 仅对冷却中的非 manual 条目；每 key `recheck_seconds`（默认 5m）节流；单次启动串行且由 `createExit` 次数（4/8）封顶；配置可调 |
| 重验遇不确定错误（网络抖动）误清冷却 | 严格模式：仅 `2xx` 才清除冷却；不确定错误保持冷却并只更新时间戳 |
| 启动构建顺序调整（先 gateway 后 pool）引入 nil 解引用 | 保持 `gateway.warp` 字段；`New` 对 nil pool 已支持（`usesWARP` 检查 nil）；全量引擎单测 + 隔离启动验证；若失败回退为 `selectWARP` 后注入但保留旧行为并登记缺陷 |
| 首次 FreeUsageLimit 不烧出口导致坏 `/64` 多被使用一次 | 同一出口第二次同类 429 立即短冷却退出；2xx 清标记；池内多出口时重试走下一个出口；单测覆盖三态 |
| 旧账本含大量 24h 条目，重验逐个跑超时 | 单次 `createExit` 尝试次数有限，且重验只发生在新注册命中该 `/64` 时；最坏仍退回原有启动失败/后台重试，不会比现状更差；可通过配置缩短/延长 |
| 上游真实冷却时长不确定（1h 还是 UTC 重置） | 重验机制不依赖猜测；默认 5m 冷却 + 5m 定时扫描重验保证快速发现恢复；后续可按实测调 `quota_cooldown_seconds`/`recheck_seconds` |
| 补丁/CI/SOURCE 不同步导致发版失败 | Task 1 验收第 2 条强制全链路校验；CI 源码断言 + 二进制 marker 双重检查 |
| 生产仍处于无 WARP 状态直到部署 | 本阶段明确不部署；候选二进制与验收证据就绪后，由人类授权下阶段部署 |

---

## 给接手 AI 的完整提示词

将下面整段粘贴给执行 AI 即可开工：

---

你是负责 **opencode2api_enhance** 的实现代理。请**完整执行本阶段**，不要只写方案。

### 基线
- 目录：`D:\AI_Projects\opencode2api_guide\opencode2api_enhance`
- 从 `main` 创建并切换：`feat/phase-warp-cooldown-root-fix`
- 背景已完成（不要重做）：`docs/issue-log/2026-12-28.md` #1 已定位根因并隔离实测证明冷却账本过期；生产未动。
- 唯一实施计划：`docs/ai-framework/plans/2026-12-28-warp-cooldown-root-fix.md`
- 必读：`docs/ai-framework/phased-plan-driven.md`、`AGENTS.md`、`docs/FREE-TIER-ENGINE.md`、`CODE_REVIEW.md`

### 做
1. 按 Task 1 修改引擎（worktree 暂存 + 导出 `patches/09-warp-cooldown-revalidation.patch` 含测试），同步 `SOURCE.txt`、`scripts/fetch-free-tier-engine.ps1`、`.github/workflows/build-release.yml`、`docs/FREE-TIER-ENGINE.md`；跑引擎全量测试并构建候选二进制到 `%TEMP%`。
2. 按 Task 2 修改管理器状态解析与冷却账本统计，补单测，跑 `go build ./...` / `go vet ./...` / 定向测试。
3. 按 Task 3 修改前端 `src/lib/api.ts`、`src/pages/OpenCodePage.tsx`，跑 `npm run build`。
4. 按 Task 4 用候选二进制在临时目录 + 40082 端口做隔离真机验收（含旧冷却账本重验 HTTP 200、失败态 healthz 503），清理临时进程/目录，回填 issue-log 与 OPEN.md。
5. 每 Task 测完再 commit；提交规范 `<gitmoji><type>(scope): 中文描述>`；默认不 push。

### 不做
- 不修改 `C:\Users\ASUS\AppData\Roaming\opencode2api-manager\` 下任何生产文件；不启停/重启生产引擎/服务；不覆盖生产 `bin/opencode2api-win.exe`。
- 不自动清空生产冷却账本；不新增自动重置按钮；不改节点池/farm/上游协议；不提交密钥；未授权不 `git push`。
- 不把 `third_party/opencode2api-win/worktree/` 提交入库（只提交 patch 09）。

### 工作方式
1. 先跑基线测试/构建确认干净（注意保留现有未提交改动，不要 `git add -A` 误带无关文件）。
2. **严格按计划 Task 1→4 顺序**；每 Task 测试后 commit。
3. 证据优先：完成前必须重跑计划中的验证命令并记录输出；失败如实记录，不写全绿。
4. 按本阶段**全能档位**执行，代码审查交给独立角色（不可用则登记跳过项）。
5. 用简体中文回复进度；代码标识符保持原样。

### 交卷
全部完成后给出：分支名、提交列表、验收表自评、测试/构建输出摘要、候选二进制 SHA256/buildinfo、隔离真机证据、生产未动核对、残留风险。

现在开始：读完本阶段计划，从 Task 1 执行到最后。

---

## 残留手工验收清单

（自动化之外的 GUI / 真机项；本阶段不执行，留待下阶段）

1. 人类授权后：将候选 `opencode2api-win.exe` 备份旧版并部署到生产 `bin/`，重启引擎。
2. 浏览器打开 `http://127.0.0.1:40000/` OpenCode 页，确认：WARP 区块恢复显示、冷却账本计数/最早到期正确、失败态显示降级而非仅「运行中」。
3. 观察生产 24h：日志出现 `revalidated ... restored` / `ready at`，真实请求 200；确认无异常 24h 大量写冷却。
4. 若需回滚：恢复上一版引擎二进制（记录 SHA256/buildinfo）与旧 `config.json.warp-state.json` 备份，重启引擎。

---

## 追加修订（2026-12-28 09:44，用户要求）

- 增加后台定时重验扫描 `recheckLoop`：每 `warp.recheck_seconds`（默认 300s）唤醒一次；无冷却条目直接跳过；有冷却则最多串行 `min(冷却数, 8)` 次新注册并对抽到的冷却 `/64` 做严格 precheck（2xx 清除冷却并尝试放回池子，429 保持/刷新短冷却）。引擎只持久化前缀、不保存设备凭据，无法强制 Cloudflare 返回指定 `/64`，只能对抽到的冷却前缀验证。
- 配额冷却默认由 15m 简化为 5m（`quota_cooldown_seconds=300`）；保留 `recheck_seconds` 默认 300s。
- 新增单测：`TestRevalidateCoolingSweepRestoresAndAdmits`、`TestRevalidateCoolingSweepKeepsSpentCooling`、`TestRecheckLoopSkipsWhenNoCooling`、`TestRecheckLoopRevalidatesCooling`。
- 引擎全量测试：`go test -count=1 ./...` 通过（gateway ok 0.152s / protocol ok 0.054s / warp ok 12.44s）。
- 候选二进制重建：`C:\Users\ASUS\AppData\Local\Temp\opencode2api-win-candidate.exe`，sha256 `CD90FAEC379D313B0F3272CB32DA55F2A29C2D9DB84164EEB1CEC97C5C5D1B8B`。
- 隔离真机定时器验证（`recheck_seconds=2`、`quota_cooldown_seconds=5`、旧账本 52 条）：日志出现 `revalidated and restored at 2a09:bac5:6212:1250::1d3:12` 与 `still cooling after revalidation: WARP egress free-tier quota is spent`（`2a09:bac5:6211:1250::/64`），证明真实二进制按周期执行扫描。
- 生产未动：PID 106616、状态 `ready, warp_active=4` 不变；临时目录/进程已清理。

## 发布前独立审查与修复（2026-12-28）

- 独立审查（`cat-jam` 只读）：确认 01..09 补丁链/构建/测试、并发无死锁无泄露、无冷却跳过等通过；提出并已修复：
  - P0 契约清单：`freetier_contract_test.go` 补 `quota_cooldown_seconds` / `recheck_seconds` 与 localPatchTags（本地测试通过；`*_test.go` 按仓库 ignore 不入 git）。
  - P1 Retry-After 被缩短：新增 `coolingState.Extended` + `Pool.extended` 持久化标记；`refreshQuotaCooldownLocked` 对 Retry-After 延长条目采用 max 语义，仅旧版无标记 24h 条目重验 429 时缩短为 5m。
  - P1 过期条目浪费：`revalidateCooling` 先清理过期条目并只对未过期冷却项扫描/重验。
  - P1 容量口径：sweep 准入改用 `p.desiredLocked()` 并修正 `p.next` 游标。
  - P1 能力探测：`enginecaps.go` 新增 `quota_cooldown_seconds` marker 与 `engineSupportsWarpCooldownConfig()`。
  - P2 文档/注释：修正 15m→5m 注释、管理器账本解析口径说明；前端 `warpUnavailable` 不再显示「无可用出口」相位。
  - 新增引擎单测：legacy 冷却缩短、Retry-After 保持、过期条目跳过注册、sweep 与 createExit 并发不卡死。
- 审查后复验：引擎全量测试通过（gateway 0.176s / protocol 0.076s / warp 12.471s）；管理器 `go build`/`go vet ./core/manager/...`/契约+状态测试通过；`npm run build` 通过；候选重建 sha256 `1E66EF2CE2D7258F76844AD6E28698E08FDB872A409C1FCF24AAC02EC6BDAE73`。
- 发布准备：版本号 6 处同步 2.2.2（package.json/package-lock.json/src-tauri/tauri.conf.json/Cargo.toml/Cargo.lock）+ CHANGELOG `## v2.2.2（2026-12-28）`；CI 提取正文自测 1363 字符。
