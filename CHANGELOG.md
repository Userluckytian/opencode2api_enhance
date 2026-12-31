# Changelog

## v2.2.6（2026-12-31）

### 流式 300 秒硬切断治本：响应提交后解除总预算 + 空闲看门狗

- **现象**：模型持续思考/输出超过 `retry.timeout_seconds=300` 时，引擎在 300 秒整点把已建立的 SSE 流以 `context deadline exceeded` 切断，前端显示 `Model request failed.`；本次**不增大 300 秒总预算**，改为治本解耦。
- **根因**：`context.WithTimeout(retry.timeout_seconds)` 一直绑定到上游响应体读取阶段，到点取消整个上游请求并关闭 SSE 响应体。
- **引擎补丁 `12-stream-idle-timeout.patch`**：
  - 新增可解除的 `requestBudget`（包装 `context.WithCancelCause`）：`Err()` 对预算耗尽仍返回 `context.DeadlineExceeded`，保持既有 504/413 分类；`Disarm()` 后 `Deadline()` 归零且不再触发预算取消。
  - `handleInference` / `forwardSystemOne` / `handleRotation` 在收到 **2xx `text/event-stream`** 响应（流已提交）后调用 `budget.Disarm()`，并用 `streamIdleBody` 包裹响应体：每次 `Read` 读到字节重置空闲计时器，连续 `performance.stream_idle_timeout_seconds`（默认 120s，`0` 用默认，上限 86400s）无任何上游字节时才取消上游并结束流。
  - 协议层新增 `protocol.ErrStreamIdleTimeout` 哨兵：非转码路径 SSE 错误文案 `upstream stream idle timeout: no data received for too long`，轮换路径中文文案 `上游响应空闲超时（长时间无数据）；本次响应已结束，请重新发起请求。`。
  - 非流式（`application/json`）响应不解除预算、不包裹看门狗，保持既有总时长保护；响应体关闭改为闭包 `defer func(){ _ = resp.Body.Close() }()`，确保包裹后的 body 被正确关闭并停表。
- **构建链路**：`build-release.yml` 两处 `expected_patches`、`scripts/fetch-free-tier-engine.ps1`、`third_party/opencode2api-win/SOURCE.txt`、`docs/FREE-TIER-ENGINE.md` 同步登记补丁 12（补丁链 `01..12`）。
- **验证**：引擎 `go test -count=1 ./...` 全绿（新增 6 个用例：总预算 1s 下持续 1.8s 的活跃流完整收到内容与 `[DONE]`；静默流在 idle 1s 约 1.01s 被切并输出 idle 超时错误）；CI 同款流程解包快照 + 12 补丁 `git apply -p1 --directory=engine-src` 干净应用/反向检查通过并构建成功；隔离 mock 真机慢流/静默流实测符合预期；dev `44180` 真实 `crux-alpha-free`（思考 max）持续 532.2 秒越过 300 秒并正常收尾（未被 300 秒切断）。

## v2.2.5（2026-12-31）

### 修复 Zen 免费层 2026-12-30 工具指纹门禁导致的带工具请求 429

- **现象**：客户端带完整 tools（ZCode / 官方 opencode CLI）请求返回 `429 FreeUsageLimitError`，但管理器「可用模型」最小探针却显示 200/可用（不带 tools 不触发新指纹门禁）。
- **根因**：上游 Zen 免费层在 2026-12-30 对工具名做 hash-alias 指纹拒绝（`fn_<12hex>` 直接拒，`mcp_<12hex>` 带特定工具描述拒），对齐上游 `v1.5.2-mcp2` 的 wire-name 修复。
- **引擎补丁 `11-client-tool-prefix-mcp2.patch`**：`ClientToolPrefix` 由 `mcp_` 改为 `mcp__`（`internal/protocol/tools.go`），仅轮换前缀常量，不改客户端工具映射/还原逻辑。
- **构建链路同步**：`build-release.yml` 构建与 GPL 源码打包两处 `expected_patches` 列表及 `scripts/fetch-free-tier-engine.ps1` 同步登记补丁 11，避免 CI `unregistered engine patch` 失败；`SOURCE.txt` 登记补丁链为 `01..11`。
- **验证**：用 CI 原样方式（快照 `1a208ac` + 11 个补丁 `git apply -p1 --directory=engine-src`）全量 `go test -count=1 ./...` 全绿；dev 槽位 `44180`（开启 Clash 接管 WARP 模式）下官方 `opencode` CLI 多模型多轮真实工具对话全部 200 通过。

## v2.2.4（2026-12-29）

### 撤销全局额度暂停 + 健康状态解耦（修复 v2.2.3 升级回退）

- **引擎补丁 `10-precheck-retry-after.patch` 重写**：撤销 v2.2.3 把单次 precheck 429 扩大为「全局暂停注册与 5 分钟重验、写盘 `quota_paused_until`」的逻辑。precheck 透传的 `Retry-After` 现在**只延长当前 `/64` 的冷却**并封顶 10 分钟（`maxQuotaRetryAfter`），不影响其他出口与定时重验扫描；旧账本里的 `quota_paused_until` 字段被忽略，重启即可恢复。
- **健康检查与 WARP 池解耦**：WARP 池初始化失败或活跃 0 时 `/healthz` 仍返回 **200 ok**，原因只在 `warp.status` / `warp.last_error` 呈现。匿名直连/代理链路仍可对话，不再把整个引擎误报成 `503 degraded`、也不再禁用重启能力。
- **管理器与面板**：移除 `warp_quota_paused_until` / `warp_quota_paused_seconds` 字段及「上游限流中、期间重启无效」提示条；WARP 不可用时明确说明「匿名链路仍可直连/代理对话，出口恢复后自动补池」；诊断页自检如实反映引擎健康与 WARP 原因。
- **验证**：引擎 `go test -count=1 ./...` 与 `-race` 并发测试通过；管理器 `go build`/`go vet`/`go test` 与前端 `npm run build` 通过；隔离实例注入 v2.2.3 旧账本（含未来 70 分钟 `quota_paused_until`）后约 6 秒注册 WARP 出口、真实 chat 请求 200。

## v2.2.3（2026-12-28）

### 上游 Retry-After 遵循 + 诊断页显示修正

- **引擎补丁 `10-precheck-retry-after.patch`（修复 precheck 丢弃 `Retry-After` 的问题）**
  - 上游 429 `FreeUsageLimitError` 会带 `Retry-After`（实测约 67–73 分钟），2.2.2 的 precheck 只返回通用额度耗尽错误、丢弃了该头，导致按固定 5 分钟冷却并持续每 5 分钟重试/注册新设备撞 429。
  - 现在 precheck 透传 `Retry-After`：当上游要求的时间超过本地短冷却（默认 5m）时，判定为**全局匿名额度限流**，落盘 `quota_paused_until` 并在该截止时间前**暂停注册新设备与定时重验**；重启引擎也会继承该截止时间，不再空耗注册或把更多 `/64` 刷进冷却。
  - 首次启动遇到全局 Retry-After 时约 6 秒即可识别并停止无效重试（不再干等 90s 超时）；后台 `retryWARP` 按上游截止时间退避；配额恢复唤醒定时器做单飞去重。
  - `/healthz` 的 `warp` 新增 `quota_paused_until` / `quota_paused_seconds`，方便面板和诊断直接显示预计恢复时刻。

- **诊断页显示修正（三处误报）**
  - **自检 `engine` 不再只甩 `HTTP 503`**：复用引擎完整状态输出「运行中 · ready=false · 模型 9/145 · WARP 活跃 0/8 · 上游额度限流冷却至 HH:MM:SS」或明确失败原因；重启窗口反代 502 也写明「引擎正在重启/反代在线」而非误报未启动。
  - **引擎状态徽标颜色**：进程活着但 WARP 降级时显示 amber「降级（进程在线）/ 降级（WARP 未就绪）」，不再显示绿色「正常/运行中」，也不再一律打红叉误导为引擎挂了。
  - **「通道分析」张冠李戴修正**：原来按 `channel=anonymous` 把**匿名代理/直连兜底请求**全算成「WARP 匿名通道」，导致 WARP 池空时仍显示「WARP 通道 100%」。现在解析 `legs` 末跳 `@warp:` / `@direct` / 代理地址，拆分为 **WARP 出口（实际走 WARP）** / **匿名兜底（代理/直连）** / **key 通道** 三类（同时修复 IPv6 出口前缀含冒号时的 legs 解析问题）。

- **OpenCode 重启体验**
  - 重启轮询在「引擎进程已就绪、WARP 未就绪（degraded）」时正常结束「重启中」，不再转圈等满超时；WARP 未就绪时弹出真实原因提示。
  - 上游处于 `Retry-After` 限流窗口时显示倒计时提示条（「预计 HH:MM:SS 自动恢复，期间反复重启不会提前恢复」），并隐藏误导性的「换代理后重启」指引。

- **版本与构建**：引擎补丁链升级为 `01`–`10`（同步 CI、`fetch-free-tier-engine.ps1`、`SOURCE.txt` 与文档）。升级后旧 `config.json.warp-state.json` 若已有本地 5m 冷却，最多在下一个重验周期读到上游 `Retry-After` 后自动进入精确冷却；无需手动清账本。

## v2.2.2（2026-12-28）

### OpenCode 免费层 WARP 冷却治本

- **引擎补丁 `09-warp-cooldown-revalidation.patch`**：
  - 冷却中的 `/64` 命中新注册候选时先做严格 precheck 重验：仅真实 2xx 才清除冷却（`revalidated and restored`），429 保持冷却，不确定错误不放行；人工封禁（`manual`）不自动重验。
  - 配额冷却由固定 24h 改为默认 **5 分钟**（`warp.quota_cooldown_seconds`，上限 24h；`Retry-After` 可延长且重验不会缩短它）；旧账本里的 24h 条目在下次重验仍 429 时缩短为 5m。
  - 新增后台重验线程：每 `warp.recheck_seconds`（默认 300s）唤醒一次；无冷却条目直接跳过；有则最多串行 `min(冷却数, 8)` 次注册并只对抽到的冷却 `/64` 做严格 precheck（2xx 恢复并尝试放回池子，429 刷新短冷却）；过期条目会被清理，不浪费探测。
  - `FreeUsageLimitError` 首次 429 不再立刻把出口烧 24h：仅标记可疑并轮换 session/project 重试，同一出口再次 429 才短冷却；2xx 清除标记。
  - 启动前预载模型目录并把 verifier 注入首次注册；WARP 启用但池初始化失败时 `/healthz` 返回 **503** `degraded` + `issues=["warp_init_failed"]` + `warp.status=unavailable` + `last_error`，不再假报 200 `ok` 且省略 `warp`。
  - 补丁链/CI/脚本同步 01..09，新增引擎测试覆盖重验/定时扫描/无冷却跳过/Retry-After/healthz。

- **管理器**：解析引擎 503 body → `running=true, healthy=false, state=degraded`；配置为 WARP 模式但引擎未上报 `warp` 字段时标 `warp_state/warp_status=unavailable` 并给出错误；`WarpCooldown` 只计未到期并新增 `expired`、`earliest_until`；新增 `engineSupportsWarpCooldownConfig` 能力探测。

- **OpenCode 面板**：新增「降级」徽章；WARP 区块按 WARP 模式保留（不再因 `warp_size=0` 整块消失）；显示冷却账本数量、最早到期时间与已过期数；WARP 未初始化/不可用提示条；降级提示不再静默过滤。

- **升级说明**：旧用户升级后无需手动清理 `config.json.warp-state.json`——新引擎启动与每 5 分钟定时扫描会自动重验旧冷却条目（2xx 恢复、仍 429 缩短为 5m）。更新后请重启一次应用，确保新的 `bin/opencode2api-win.exe` 已释放并启动；若仍显示旧行为，检查是否残留旧引擎进程。

## v2.2.1（2026-12-25）

### 更新链修稳（升级 v2.2.0 实测复盘）

- **清单磁盘缓存 + SWR**：40099 镜像的改写结果落盘（`runtime/update-cache/manifest.json`），
  重启不再每次 13–15s 冷路径；过期不超 24h 先秒答旧清单、后台单飞刷新（stale-while-revalidate）。
  实测（github.com 被连接黑洞的机器）冷路径由 13–15s 收敛到 **4.03s**（直连首试超时 10s→4s），
  热/陈旧命中毫秒级，远低于壳 30s 的 check 预算。
- **启动预热 + 每小时保活**：管理器起来 3s 后后台刷新一遍本机平台清单，此后每小时保活；
  面板「检查更新」与打开更新弹窗时另经 40000 管理面（`POST /api/admin/update/manifest/refresh`）
  即时预热，用户触发的 Tauri check 命中热缓存。
- **下载失败自动换源**：安装包下载中断时前端回报 `POST /api/admin/update/mirror-fail`，
  后端拉黑上次下发的镜像主机（30 分钟）并失效缓存，自动重新取清单换下一个镜像重试（≤2 次），
  弹窗提示「正在换源重试…」；官方 github.com 永不拉黑。安全性不变——签名由壳内置公钥校验，
  换源只影响下载字节，无法伪造内容。
- **测试**：新增 10 个确定性回归用例（磁盘缓存往返/损坏忽略、SWR 三态、单飞去重、
  拉黑过滤、失败回报、handler 方法约束），`go test -race` 全绿。

## v2.2.0（2026-12-24）

### 隐私脱敏

- **新增统一脱敏模块**（`core/redaction`，规则引擎移植自 magpie/yetone·MIT，附 LICENSE）：请求出站前
  按类型遮蔽（API 密钥/私钥/令牌/密码 + 邮箱/手机号/身份证/银行卡/IP 等 15 类个人信息），
  响应回传时还原占位符；支持按类型 脱敏/仅提醒/拦截 三档动作、自定义脱敏词、正则规则、
  允许列表与「试一试」预览。
- **双入口全覆盖**：供应商服务（30080，三种协议含 SSE 跨 chunk 还原）与免费层（40080，管理器透明
  反代，外部引擎改监听内部端口=公开+1）；配置、占位符密钥、审计记录共享。
- **脱敏记录**：只保存请求元数据/命中类型/占位符，不保存原值；独立菜单页 + 管理 API
  （筛选/摘要/清空，30 天/100MB 滚动清理）。

### 免费层三态出口与 Clash 接管

- **三态出口阶梯**：未接管=直连起步（本机 IP，开箱即用、无 90s 注册等待）→ 接管后=WARP 优先 →
  池空=自动回落直连；每请求独立决策，出口恢复后自动切回，无需重启。判定单一来源
  `warpModeOn`（接管开 且 未手动关 WARP）。
- **Clash 一键接管注册源**（OpenCode 页新弹窗）：经 Clash/mihomo 外部控制 API 读取节点，
  自动发现本机 Clash Verge 当前订阅原文（mihomo API 不返回 server，本地 profile 补齐），
  按 延迟/UDP/剔除 Cloudflare 段 选源接管 WARP 注册槽位；预览支持勾选白名单+劣化替补
  （默认勾好，可修改）；每 5 分钟巡查槽位健康，劣化自动热重载换源，不重启引擎。
  安全边界：外部控制地址仅本机/局域网（防 SSRF）、secret 只写不读、全程只读不碰用户业务分组。
- **引擎补丁 `08-pool-lifecycle.patch`**（出口池生命周期修复）：补池/替换统一单飞；重复 /64
  计数指数退避（修复「替换注册绕过补池退避并发抢注」的重复 /64 风暴）；注册源轮换跳过冷却中
  节点并尊重 Retry-After；配额出口替换失败保持退役；`/healthz` 新增 `state/refilling/
  pending_replacements/refill_paused` 生命周期字段（历史 ready 契约不变）。
- **OpenCode 页重构**：精简为 状态总览（相位徽章：补池中/退避中/恢复中/就绪/池空 + 池计数 +
  巡检微柱）+ 接入信息 + 可用模型（紧凑网格、真实探测状态、单模型 ⚡ 探测）三块；卡片自适应宽度。
- 直连自检端点 `GET /free-tier/direct-probe`（绕开一切代理探测本机出口 IP 与上游可达性）。

### 稳定性与修复

- **parentwatch 误杀修复**：父进程查询失败不再计入死亡判定（实测系统繁忙时 WMI/tasklist 连续
  超时曾导致 provider-service 自杀、全部插件中断）；判死只认确凿信号；Windows 侧新增 Win32
  原生探活（OpenProcess/GetProcessTimes，不依赖子进程）置于 CIM/tasklist 之前。
- **壳内嵌释放改逐字节比对**：原首/中/尾 FNV 抽样会漏检同长二进制中段改动，导致手工替换的
  引擎被旧壳内容「合法地」覆盖回退。
- 脱敏记录页两处 UI 修复：零记录时 `by_kind=null` 致整页白屏（前端判空+后端契约改空数组）；
  统计说明文字被卡片负 margin 遮挡。
- 免费层前置策略调整：`retry-warp` 在直连模式下返回 409 并引导接管；用户显式停止引擎后
  看门狗/节点池同步不再自动拉起（「停止」按钮不再被架空）。

### 构建与发布

- 引擎快照构建链严格化：快照 SHA256 校验、01–08 显式有序补丁清单（缺失/未登记补丁即失败）、
  forward/reverse 双校验、CI 跑引擎 `go test` 并核对产物 buildinfo；`fetch-free-tier-engine.ps1`
  每次新建 GUID 隔离目录、`prepare-portable.ps1` 补 UTF-8 BOM（修复 PS 5.1 中文注释解析崩溃）。
- 文档：新增 `docs/CLASH-REG-TAKEOVER.md`（参考来源、吸收/拒绝清单、许可边界）、
  `docs/FREE-TIER-ENGINE.md` 三态阶梯节、`docs/API.md` 脱敏与接管端点；引擎 GPL 源码包与
  `SOURCE.txt` 含 08 补丁说明。

## v2.1.0（2026-12-03）

### 稳定性

- **匿名并发上限升级为「整次模型调用」**（引擎补丁 `07-request-limit.patch`）：并发槽位从「单次上游尝试」提升到整个模型调用，流式响应结束才释放。默认仍为 **2**，显式 `0` 关闭；排队等待不计入 300s 上游预算。
- **命令/工具执行期间不占槽位**：子代理的多轮多步是多个独立 HTTP 请求；模型返回工具调用后本次请求结束、槽位释放，客户端执行本地命令期间引擎没有请求，其他排队的子代理可以补位。
- **修复重复取槽**：2.0.19 的内层信号量与新的外层信号量是同一个 channel，一个请求会吃掉两个 permit，导致配置 2 实际只跑 1 个。现已移除内层重复取槽，配置 2 就是 2 个并发模型调用。
- **排队可观测**：面板「今日稳定性」新增「排队 N（均 X s）」；引擎在排队超过 500ms 时输出 `anonymous_concurrency_acquired` 事件，管理器增量统计。
- 诊断/探测请求旁路并发队列，不会被长用户流堵住。

### 体验

- 出口池卡片文案改为「匿名模型调用上限（含流式，0 = 不限）」，并注明「命令/工具执行期间不占名额；排队请求会等待空位」。

## v2.0.19（2026-12-03）

### 稳定性

- **匿名并发上限**（引擎补丁 `05-anonymous-concurrency.patch`）：新增 `performance.max_anonymous_concurrency`，用信号量限制同时在跑的匿名上游尝试数；默认 **2**，显式 `0` 关闭。排队等待而不是拒绝，受请求自身 300s deadline 约束。面板「免费层出口池」可直接调整，建议 3–4。旧引擎通过能力探测自动省略该字段，不会启动失败。
- **出口池不再只降不升**：删除把 clamp 结果写回 `engine_warp_pool_size` 的逻辑；改为 `effectiveWarpPoolSize()` 只算不写。用户目标值保留，节点变多后下一次应用/重启自动恢复。节点池与出口池卡片显示「目标 / 实际」。
- **fallback 质量**：引擎补丁 `04-direct-routes.patch` 支持 `direct4` / `direct6`（regular + Bun 传输）；管理器新增 `engine_fallback_direct`（默认开启），代理列表全失败时在链尾追加 `direct`；补丁 `06-fallback-last.patch` 保证直连只在所有非直连代理都不可用时才被选中，避免追加的 direct 被 affinity 哈希首先选中。设置页可关闭兜底；旧引擎按能力探测降级 direct4/6→direct，且不会追加 direct。
- **今日稳定性观测**：管理器从引擎 stdout 增量统计并落盘 `runtime/free-tier/stability.json`：请求、429、fallback、池空 fallback、流失败、请求失败、session/project 轮换及比率；新增 `GET /api/admin/free-tier/stability`，OpenCode 页显示「今日稳定性」区块（引擎日志重置时计数归零）。

### 修复

- **custom 源「所有 key 均不可用」带出真实上游错误**（454df52）：不再只返回一句泛化错误。
- **gateway 非 2xx 响应不再只回一句 upstream error**（83dbd01）：保留上游状态码/错误体。
- **custom 冷启动 429（cache_only_cold）重试而非冷却 key**（0ef2235）。

## v2.0.18（2026-11-26）

### 修复

- **自动选源只能看到槽位内的 8 个节点**：`buildFarmConfig` 的 `proxies:` 段误用了「槽位」而不是「全部候选」，于是选中超过 8 个节点时，其余节点不在 mihomo 配置里，`/proxies/{name}/delay` 逐个返回 not-found，被误判为「全部不可达」并拒绝应用。现在 `proxies:` 写入全部候选、`listeners:` 只写槽位；新增回归测试 `TestBuildFarmConfigIncludesAllCandidates`。
- **「节点都不支持 UDP」误报**：手动 UDP 中继已配置时，WARP 握手走手动中继，不再提示「握手中继不可用」。
- **启动时校验槽位可达**：上次「可达」的节点可能已经挂了。`AutoStartNodePool` 现在启动农场后直接跑一次自动选源，再写注册配置；否则引擎会拿一组死槽位注册、卡在 starting，而定时巡检要等引擎 ready 才运行，形成死锁。实测：把上次的 2 个节点之一改成死端口重启，槽位自动收敛为 1 个可用节点，引擎正常 ready。
- 实测（50 节点订阅）：修复前 46 个真实节点 4 秒内全判不可达；独立 mihomo 逐节点探测确认 46 个服务器 TCP 都可达，但代理握手全部失败（hysteria2 超时 / vless 报错），说明该订阅本身在当前网络下不可用，与本次 bug 无关。

## v2.0.17（2026-11-25）

### 修复

- **节点池会把死节点当可用节点写进引擎**：应用前先用 8 个槽位各做一次 HTTPS 探测（与注册同一条路，目标 `cloudflare.com/cdn-cgi/trace`）。**全部不可达就拒绝应用**并报出节点名（实测 5.3s 返回「选中节点全部不可达（8/8）：Dead-1…」）；部分不可达写进面板告警。此前会出现「应用成功 → 引擎握手 90s 后无出口启动」。
- **UDP 中继健康检查与自动切换**：新增 SOCKS5 UDP ASSOCIATE 探测（握手 → 向 1.1.1.1:53 发 DNS → 等回包），应用时体检当前中继并告警；定时巡检连续两轮无出口时，若当前中继转发不了 UDP、备用中继可用，就切换并重启一次引擎。实测：Clash 7890 探测通过（0.53s），死地址失败。
- **探测成功后状态列仍显示旧的「受限 / 额度重置 N 分钟」**：模型状态来自引擎 availability 与旧的 Retry-After 记录，手动探测拿到 200 后不会刷新——面板看起来「全部 429」，实际请求已经可用。现在手动探测结果会覆盖状态列（`probe_ok/probe_status/reason`），成功时清掉该模型的 429 倒计时。实测：探测 big-pickle 200 后视图为 `probe_ok=true, status=200, reason=probe_succeeded, retry_after=空`。
- **手动 UDP 中继永远优先于节点池**：实测遇到「节点 TCP 能注册、UDP 转发不通」的订阅——8 个槽位注册 3/3 全成功，但握手全部超时，active 归零。注册源和握手中继本是两件事：现在手动值填了就用手动值，节点池只负责注册源；留空才用农场槽位 0。
- **403 network anomaly 不再按 24h 冷却**（引擎补丁 `03-penalty-tuning.patch`）：Cloudflare 的 403「network anomaly」是分钟级临时封禁，此前被当成额度耗尽、把 /64 停用一天。现在走短冷却（1–5 分钟）。同一补丁把连续重复注册的最长退避从 1 分钟拉到 5 分钟，避免持续撞注册限流。
- **出口池目标自适应**：应用时若目标出口数大于「实际参与轮换的不同节点数」，自动下调并提示（8 个源要 32 个出口只会反复注册同一批 /64）。
- **多路 UDP 中继候选**：UDP 中继输入框支持多行（每行一个 socks5）。应用/巡检按顺序探测，把第一个能真正转发 UDP 的提到第一行；全部不可用才告警。
- **可观测**：出口池卡片新增近 60 次巡检的迷你曲线（绿=就绪、橙=冷却），节点池卡片显示注册成功率（成功/尝试）。
- **定时巡检（默认 120s）**：`node_pool_health_sec`（0=关闭）。每轮只在「出口不足（active<target）**且**槽位里有死节点」时重新选源并热重载 mihomo（不重启引擎）；出口够用、或槽位都健康时不做任何处理（补池交给引擎自己的 refill）。节点池卡片显示「巡检 HH:MM（不可达 N）」。
- **自动选源：不再固定用列表前 8 个节点**。应用时用 mihomo 的 `/proxies/{name}/delay` 对**所有选中节点**（上限 120，16 并发，4s 超时）做一次真实请求，按延迟挑可达的 8 个填槽位；全不可达才报错。实测（3 死 + 2 活）：`slots_nodes=[l1,l2,l1,l2…]`、告警「3/5 个候选节点不可达，已自动跳过」，应用耗时 4.3s。选源结果写入 `node_pool_slot_map`，订阅刷新/农场重启沿用，不会冲回列表前 8 个。
- **节点池勾选会被 4s 轮询重置**：2.0.14 给卡片加了自动刷新，但每次刷新都用服务端已选覆盖本地勾选——点「全选 / 只勾选 UDP 可用」后最多 4 秒就被弹回。现在轮询只更新状态，不动本地选择；导入/应用/移除/停用后才同步。已选数量也改为显示本地勾选（带「未应用」标记）。
- **停用节点池会丢掉手动中继**：手动值改存 `engine_warp_socks_udp_manual`，与农场写入的 `engine_warp_socks_udp` 分离；停用农场不再清掉手动值。生效优先级：节点池开启 → 农场槽位 0；关闭 → 手动值 > 农场残留。

### 变更

- 出口池卡片新增 **「UDP 中继」** 输入框（`socks5://host:port`，留空 = 直连），并显示「当前生效」值。本机没有公网 IPv6 时，填本地代理的 socks5 端口即可让 WireGuard 握手经 SOCKS5 UDP 转发（实测 `socks5://127.0.0.1:7890` 可用：引擎立刻拿到新 /64）。
- 节点池开启时该输入框锁定并标注「由节点池管理」；状态接口新增 `warp_socks_udp`（当前生效值）。
- 面板告警会带上最近一次预检结果（哪些节点不可达）。

### 说明

- WARP 出口的 `/64` 由 Cloudflare 在匿名注册时分配，**用户不能指定出口 IP**；能选择的是「用哪些节点做注册源、要多少个出口、握手走哪个 UDP 中继」。这三项现在都在面板上可见可改。

## v2.0.16（2026-11-25）

### 变更

- **节点池每行新增「注册状态」列**：注册中 / 成功 N / 失败 N（悬停显示最近一次错误）。数据来自新增的引擎补丁 `patches/registrar-stats.patch`：每个注册代理记 attempts/successes/failures/last_error/last_at，并通过 `/healthz` 的 `warp.registrars` 暴露；管理器按「槽位 → 节点」聚合回每个节点。实测（3 个节点、8 槽位、真 Cloudflare）：`成功 1 / 成功 1 / 失败 1（create WARP device: Cloudflare registration paused for 1m0s: error code: 1015）`。
- 应用按钮文案改为「应用节点（注册 WARP 出口）」；选中的节点超过 8 个时，面板提示「实际只用到前 8 个（其余为备用）」——槽位数就是引擎一次能并行使用的注册源数量。
- CI / 本地脚本改为按文件名顺序应用 `patches/*.patch`（当前 2 个），并在编译前断言两个补丁都落到源码上（`RegistrationProxies`、`RegistrarStat`），产物里同时自检 `registration_proxies` 与 `registrars`。

### 说明

- 应用只改「槽位 → 节点」映射；新映射在**下一次出口注册**时生效（引擎不会为换源强制重注册）。想立刻换一批出口，可把「出口池大小」+1 再改回，或重启一次引擎。
- 2.0.15 的热加保持不变：增删节点不重启引擎。

## v2.0.15（2026-11-25）

### 变更

- **节点池热加：增删/替换节点不再重启引擎**。农场改为固定 8 个注册槽位（25001–25008）+ mihomo external-controller（26001）。应用时只重写 `farm.yaml` 并 `PUT /configs?force=true` 热重载，引擎完全不重启；`warp.socks_udp` 固定指向 0 号槽（UDP 节点优先），所以换节点也不会改引擎配置，下一次出口注册自动走新映射。
- 只有三种情况会重启引擎一次：首次启用（注册表空→有）、停用、UDP 握手中继从无到有/从有到无。节点池状态新增 `slots`；应用响应的 `hot` 字段驱动面板提示（「已热重载，引擎未重启」/「首次启用，引擎重启中」）。
- **端口漂移告警**：农场崩溃重启后若端口被别的进程占走而换了一组，面板会提示「农场端口与引擎注册表不一致」——引擎只在启动时读注册表，不提示就会静默走死端口。
- **农场启动失败不再假装成功**：订阅节点缺 `uuid`/`password` 等字段时 mihomo 启动即退出；此前应用接口照样返回成功、写一组死端口并重启引擎，现在直接返回错误（`mihomo 端口未就绪`）。
- 节点池「应用」在前端改成按 `hot` 提示；卡片显示固定槽位数。

### 说明

- 固定槽位意味着引擎的注册器数量恒为 8；节点数少于 8 时每个节点被多个槽位复用，轮换仍覆盖全部节点。
- 从 2.0.14 升级后第一次「应用」仍可能重启一次（把旧的按节点数分配端口的农场重建成固定槽位），之后增删节点都不再断服务。

## v2.0.14（2026-11-25）

### 修复

- **匿名通道熔断让免费层「整小时停机」**：免费层自 v2.0.9 起没有 key，匿名是唯一通道，而引擎的熔断只看到期时间、不看出口是否恢复——连续 6 次失败后暂停 1h→24h，期间所有请求立即 503（2026-11-25 13:10 实测 40 分钟全 503，`/healthz` 仍报 warp ready）。现在不再下发 `models.anonymous_backoff`（引擎缺省 = 熔断关闭）：失败立刻返回真实原因（出口被封 / 无可用出口），出口一恢复就能继续用。
- **探测全部 503 且无解释**：手动探测先打一发，识别到 `free_tier_lane_paused` / `free_tier_ip_blocked` / 无可用出口就停止批量并给出中文原因与冷却数量，不再让用户看 20 行一样的 503。
- **`engine_enabled=false` 不生效**：看门狗有判断，启动路径漏了——手动停掉引擎、重启面板后它又自己起来。现在启动前读同一开关。
- **构建链路两处静默失败（导致 2.0.14 前三轮 CI 全红）**：① 在 git 工作树内 `cd engine-src` 再 `git apply`，git 会把补丁路径解释为仓库根相对，目标落在当前目录之外时**静默跳过并返回 0**，编出未打补丁的引擎；改为仓库根 `git apply -p1 --directory=engine-src`，并在编译前断言源码含 `RegistrationProxies`。② Windows runner 的 `tar` 把 `$GITHUB_WORKSPACE` 的 `D:/...` 当远程主机（`Cannot connect to D:`，exit 2）；改为全程相对路径。

### 变更

- **状态单一来源**：引擎状态新增 `restarting` / `restart_started_at` / `warp_size` / `warp_preload` / `warp_standby`。节点池「应用」、看门狗、工具栏触发的重启都会让顶部按钮显示「重启中」并禁用，状态徽章、免费模型开关、两张卡片同步——不会再出现「下面在重启、上面还能再点一次」。
- **出口注册可见**：出口池卡片显示目标/就绪/预注册/冷却与进度条；保存后提示「配置 X · 当前引擎 Y」。无可用出口时页面顶部给出原因与处理路径（等冷却/换注册源/开节点池）。
- **节点池可移除**：每行可删除、可清空列表；被移除的节点记入屏蔽名单，订阅刷新不会复活；选中项同步剔除。卡片改为 4s 轮询，不再依赖手点刷新。
- **引擎补丁随构建发布**：CI 解包固定快照 `1a208ac` 后应用 `third_party/opencode2api-win/patches/registration-proxies.patch`（3 文件 +73 行），补回 `warp.registration_proxies`。节点池因此恢复「注册轮换」：同一轮注册从不同源代理出去，Cloudflare 会下发不同的 `/64`。
- 补丁先提交进 `engine-src` 再打包，源码包与二进制一致（GPL-3.0）；构建增加 `grep registration_proxies` 自检，补丁失效会让构建直接失败。
- 本地 `scripts/fetch-free-tier-engine.ps1` 同样应用补丁并做源码断言；`SOURCE.txt` 更正：`registration_proxies` **不在**上游 tag 里，来自本地补丁。

### 说明

- v2.0.13 的引擎能力探测保留：引擎缺字段时只降级到 `socks_udp`，不会再把配置写坏。
- 升级后节点池需要重新「应用」一次才能让引擎拿到注册轮换；引擎重启仍会发生（热加在 2.0.15）。
- `.gitattributes` 强制 `*.patch` LF、`*.tar.gz` binary：CRLF 补丁在 Windows 检出后打不上。

## v2.0.13（2026-11-25）

### 修复

- **正式版引擎不认 `warp.registration_proxies`，会让 OpenCode 起不来**：该字段只存在于打了本地补丁的引擎构建里，正式包里的引擎（1a208ac 原样构建）没有它。节点池一旦把它写进 config，引擎按「未知字段」直接退出（`configuration could not be loaded`），管理端只会显示「启动中」而 40080 永不监听。现在启动时会探测引擎二进制是否真的支持该字段（Go 会把 struct tag 编进二进制，直接搜 `registration_proxies`），不支持就不写、并把旧值清空，只启用 `warp.socks_udp` 中继。
- **更新检查可能拿到过期清单**：上一版让镜像也参与拉取 `latest.json`，实测发布 2.0.12 后镜像仍返回 2.0.11。现在清单优先直连 GitHub（只有几 KB），直连失败才退回镜像；镜像仍然只用来改写**安装包**地址。

### 说明

- 引擎不支持注册轮换时，节点池卡片会提示「只启用 SOCKS-UDP 中继」，可用出口数受限于单个注册出口；想恢复多出口需要发布带该字段的引擎构建。
- 已经写了 `engine_warp_registration_proxies` 的实例：升级到本版后，下一次启动/应用节点池会自动清空，无需手工改配置。

## v2.0.12（2026-11-25）

### 变更

- **更新下载镜像加速**：桌面壳的 Tauri updater 改为先取本机 `127.0.0.1:40099/api/admin/update/manifest`。管理端拉取 GitHub 的 `latest.json` 后，把目标平台的安装包 URL 改写成 22 个公益加速源里**实测最快**的一个（并发探测首字节，2.5s 超时，结果缓存 5 分钟）；探测失败、端口被占或任何异常都回退到原来的 GitHub 直连 endpoint。
- 安全边界不变：清单与 `signature` 原样取自 GitHub，安装包仍由 Tauri 用内置公钥验签；镜像只能影响下载字节，不能伪造内容。中转接口只监听回环地址，非本机请求返回 403。
- `tauri.conf.json` 打开 `dangerousInsecureTransportProtocol`（仅用于上面这个本机 http endpoint），并保留 GitHub 作为第二个 endpoint。

### 说明

- 每个平台只改写自己的 `{os}-{arch}` 条目，其它平台保持原地址。
- 旧版本客户端不受影响：2.0.11 及以前的内置 endpoint 就是 GitHub 直连。

### 节点池修复与补强

- **兼容 Clash Verge 的 flow 风格订阅**：`- { name: …, type: …, server: …, port: … }` 单行写法此前会被整条丢弃（导入结果 0 个节点）；现在两种风格都能解析，引号内的逗号不会切断字段。
- **WARP 握手中继**：本机没有可用公网 IPv6 时，WireGuard 握手包发不出去（`wsasendto: address not valid in its context`）。现在应用节点池时会把第一个 **UDP 节点**的本地端口写成 `engine_warp_socks_udp`（`socks5://127.0.0.1:<port>`），让引擎把外层 UDP 交给该节点的 SOCKS5 UDP ASSOCIATE；停用节点池时自动清空。配置了 `engine_warp_source_ipv6` 时跳过中继（引擎要求两者互斥）。
- **节点农场 listeners 开启 `udp: true`**：否则 SOCKS5 UDP ASSOCIATE 不可用，中继形同虚设。
- **hysteria2 / hysteria / tuic 视为 UDP 可用**：订阅通常不写 `udp: true`，此前「只勾选 UDP 可用」会把它们全部漏掉。
- **默认端口基址 24001 → 25001**：24001–24016 已被 siftq 等插件的 egress 池占用，农场每次都要漂移到后面。
- **启动顺序**：引擎改为等节点池就绪（最多 15s）后再启动，避免读到上一轮已失效的注册端口；Ctrl+C / SIGTERM 退出时先停农场，避免 mihomo 变孤儿占端口。
- 面板新增「WARP 握手中继」与节点池告警（无 UDP 节点 / 与源 IPv6 冲突 / 未写入中继）。

## v2.0.11（2026-11-25）

### 变更

- **免费层 WARP 不再自动降级**：池空只观测并上报，不再把 `engine_warp_enabled` 写成 `false`、不再自动重启引擎。免费层只剩匿名通道，关掉 WARP 等于关闭唯一出口（见 issue-log 2026-11-24 #1）。
- **新增 `engine_warp_stack`**：`ipv6`（默认）/ `ipv4` / `dual`，引擎配置不再硬编码 ipv6（当前生产保持 ipv6）。
- **WARP 注册代理轮换**：引擎新增 `warp.registration_proxies`，每次注册按列表轮换代理，减少重复 `/64`；管理端新增 `engine_warp_registration_proxies` 与 `engine_warp_socks_udp` 并透传。实测轮换后“重复 `/64` 率”由 2.16 降到 1.06 次/块。
- **WARP 注册节点池（新）**：可导入 Clash 订阅（URL / 本地文件 / 粘贴），把选中节点用内置 mihomo 托管成本地 mixed 端口（默认 25001 起），再写入 `engine_warp_registration_proxies` 供引擎注册轮换。节点只用于注册，业务出口仍由「设置 → 出口代理」决定。入口在 OpenCode 页「WARP 注册节点池」卡片。
- **免费层出口池卡片回到 OpenCode 页**：池大小、源 IPv6 前缀、重置出口冷却从设置页迁回 OpenCode 页（设置页只保留出口代理）。
- **调用日志「清空」改为偏移隐藏**：引擎 stdout 是追加写、不能截断，改为记录已读字节偏移；日志页读取上限从 5000 提到 20 万条（超出时按摊还方式丢弃最旧记录）。
- **开发模式改为直连 core**：`npm run tauri:dev` 的 `devUrl` 指向 core 自己的端口（44100），不再依赖 Vite dev server；壳在开窗前等待该端口就绪，避免首屏白屏。
- **节点池内核 mihomo 随安装包内置**：固定 v1.19.33，CI/本地脚本按平台下载并校验 SHA256，壳内嵌后在首次启动释放到 `bin/`；补齐 `third_party/mihomo/` 的 LICENSE 与 SOURCE.txt，并加进 `bundle.resources`（GPL-3.0 分发义务）。新增 `scripts/fetch-mihomo.ps1`，便携打包脚本会自动调用。
- **新增 Intel Mac 产物**：CI 矩阵补 `darwin/amd64`（`--target x86_64-apple-darwin`），macOS 的 updater 清单与滚动 release 按架构（aarch64 / x64）分别生成。
- `scripts/fetch-free-tier-engine.ps1` 对齐现役引擎（`wbi35772/opencode2api-win@1a208ac`）；此前仍指向 v1.4.7，本地便携构建会得到与发布版不一致的引擎。
- `config.example.json` 的 `provider_port` 示例值从 50080 改为 30080（仅示例，不影响已有配置）。

### 已知问题

- 壳 `src-tauri/src/embed.rs` 用 `include_bytes!` 内嵌子程序，启动时 `ensure_binaries()` 会覆盖手工替换的 `bin/*.exe`（含 mihomo）；本地构建必须重新打包壳或直接运行管理端（见 issue-log 2026-11-24 #4）。
- 节点池依赖构建期存在 `bin/mihomo[.exe]`：缺失时壳不内嵌，安装版点节点池会提示「未找到 mihomo」（其余功能不受影响）。
- **v2.0.11 的构建已验证**：发布前用 main 预演（四平台矩阵全绿），随后 tag 发布同样全绿；Intel Mac dmg 与 `aarch64`/`x64` 两份 updater 包均已产出。
- `core/manager` 仍有 4 条 `TestEngineMetric*` 失败：测试数据硬编码 `2026-11-05`，已滑出 `now±48h` 读取窗口（2026-11-10 已登记，非本轮引入）。

## v2.0.10（2026-11-23）

### 修复

- **ZCode / Claude Code 等客户端「带 tools 的请求必然 429」**：免费层引擎此前用 `clint_` 工具前缀、并原样转发工具描述，上游据此识别为非官方客户端，返回伪装的 `Free usage limit reached`（极简请求却能通过，所以现象像「额度忽有忽无」）。引擎源切换后带入了三项上游修复：工具前缀改名 `clint_` → `mcp_`（#182）、工具描述 NBSP 替换（#188）、客户端环境隔离（#190）。实测：带 Claude Code system prompt + tools 的请求由 **429 变为 200**（连续 3 次成功）。
- **出口 429 死循环**：引擎池空时会复活刚被 429 的 `/64`，形成循环。新引擎区分惩罚类型，只有传输失败的出口允许复活；普通限速冷却 1~5 分钟，额度冷却按 `30m→2h→8h→24h` 递增且跨重启持久，`Retry-After` 优先。

### 变更

- 免费层引擎源改为 `wbi35772/opencode2api-win`（GPL-3.0，与上游同源），固定提交 `1a208ac`（tag `v1.5.1-win.1`，已合并上游 v1.5.1 全量）。
- 该 fork 另提供 `warp.registration_proxies`：WARP **注册**走多代理以换取不同 egress `/64`，是「更多出口」的正规旋钮。
- `third_party/opencode2api-win/SOURCE.txt` 同步来源、提交与新增修复说明。

### 说明

- 引擎首次启动会重新注册 WARP 出口（每个 10~90 秒），期间请求可能短暂 429。
- 没有 key 兜底（v2.0.9 起）：匿名连续失败 6 次会熔断（1h 起逐次翻倍至 24h），期间请求直接失败，可重启引擎清零。

## v2.0.9（2026-11-23）

### 修复

- **升级后仍显示旧版本 / 旧页面**：`index.html` 此前不发 `Cache-Control`，WebView2 会按启发式规则（Last-Modified 之后经过时长的 10%）长期缓存它，于是更新到新版本后外壳仍加载旧 bundle——设置页版本号停在旧值、已删除的页面（如 Kilo）还在。现在 `/assets/*`（文件名带内容 hash）用 `immutable` 强缓存，`index.html` 与顶层静态用 `no-cache, must-revalidate`。
- **通道标签误导**：WARP 不可用时标签写死「回落到 key」，与同一卡片里「先试匿名通道」的说明自相矛盾。现在只描述顺序（「匿名通道（失败后回落 key）」），并点明「key 的 429 是额度限流，不等于 key 失效」。

### 变更

- **免费层移除 key 通道**：删除 `engine_zen_keys` / `engine_go_keys`（配置项、引擎注入、API 字段），引擎 `anonymous` 恒为 `true`，出口池未配置时默认 4。依据：免费额度按 `(session, egress /64, project)` 记账，换 key 并不能再生额度（见 `docs/FREE-TIER-QUOTA-MODEL.md`）。
- **OpenCode 页收敛**：只保留「接入信息」与「可用模型」；「通道顺序 / WARP 出口池 / 密钥通道 / 免费模型」四张卡片移除（页面 1440 → 816 行）。
- **WARP 出口池配置移到「设置」**：池大小、源 IPv6 前缀、重置出口冷却。

### 说明

- 没有 key 之后，匿名通道连续失败 6 次会熔断（1h 起，逐次翻倍，上限 24h），熔断期间请求**直接失败**——这是显式取舍，面板通道提示里已写明。
- 本版修的是「今后升级不再吃到旧缓存」。从 v2.0.8 升级到本版时，若仍看到旧页面，需手动清一次 `%LOCALAPPDATA%\com.opencode2api.manager\EBWebView\Default\Cache`（仅此一次）。

## v2.0.8（2026-11-20）

### 修复

- **「测试并获取模型」不再永久转圈**：原实现对配置里的**全部 key** 串行拉目录，309 个 key 的源要跑约 8 分钟，面板表现为无限转圈。现在只逐个尝试、拿到目录立即停止（最多 3 个 key），外层 15s 预算；前端加 20s 硬超时 + 取消按钮 + 已等待秒数，结果区改为抽样汇总（「已测 1/309（抽样）」）。
- **多 key 源的额度不再只用到少数 key**：原实现拉目录时采 8 个 key 并记录「模型亲和」，请求侧优先只在这 8 个 key 里轮询——309 个 key 的源实际只用 8 个。现在目录只采 1 个 key（仅用于展示），路由改为全池调度，309 个 key 全部参与轮询。
- **404 不再误熔断健康 key**：模型不在某个 key 上（404）原来计入连续失败，3 次即熔断 30s。现在只写负缓存（30 分钟）后换 key，与 key 健康无关。
- **403 不再一次就冷却/永久禁用**：403 多为模型级无权限/地区限制，现在改为软失败——先换 key，同一 key 连续 3 次才按失效处理；429 只冷却、不计入熔断。
- **health 策略改为加权轮询**：原实现按「成功率→样本数」排序取第一名，第一个有样本的 key 恒胜，整池退化成单 key。现在按成功率加权轮询，仍覆盖全池，样本不足的 key 有探索加成。
- **健康探测不再打满全池**：原实现每 5 分钟对每个可用 key 发一次真实对话请求（119 key ≈ 119 次/轮）。现在只补测「失败过且未恢复」的 key，单轮最多 8 个。

### 变更

- 下线「测试走本机系统代理」（`use_local_proxy`）：测试固定走保存时会用的那条路径（本源代理 → 全局出口代理 → 直连），表单直接显示实际出站地址，避免「测试通了 ≠ 生产能通」。
- 编辑弹层新增「已保存的 Key 状态」折叠区（只显示末 4 位 + 状态 + 最近被标记原因），卡片徽标补「可用 x/N」。
- 新增只读接口 `POST /api/admin/custom-providers/keys`（只回末 4 位，不含明文）。

### 说明

- 生产部署需同时替换 exe 与 `dist/`；仅换前端会出现「Key 状态」读取失败（旧后端无该接口）。

## v2.0.7（2026-11-12）

### 修复

- **Kilo 页「试跑」按钮移除**：浏览器从 40000 页跨端口直连 30080 会被同源策略拦下（30080 不带 CORS 头），按钮实际不可用。改用 curl 或真实客户端直连 30080 验证。
- **Kilo 页 UI 对齐其他菜单**：补页头（`p-6` + Cloud 图标 + 标题 + 状态徽章 + 按钮组）、卡片统一 `p-5 shadow-sm` + 语义标题、按钮/表格/开关样式对齐、端点信息补副行与 Stat 卡、模型表钉列宽与长 ID 截断、日志引导上移首屏。训练警示仍常驻、不可关闭，严格一句「数据可能被上游训练」。
- **调用日志逐条显示通道**：OpenCode 引擎记录新增 `channel`（WARP 匿名 / key）徽标，旧日志按厂商推断并标注；诊断页新增「通道分析」卡片，统计两类通道的请求数、成功率与占比（以引擎记录为分母，非引擎调用单独列出）。
- 阶段 O / P 的独立审查缺陷全部收口（通道占比分母、`isEngine` 判定、完整时间戳 `title`、P2 收口等）。

### 说明

- 本版本把 v2.0.6 发布时未包含的阶段 O / P 改动打进安装包；v2.0.5 / v2.0.6 旧 Release 保留作历史。
- 引擎构建源仍为真上游 `jasonxu114514/opencode2api` v1.4.7（v2.0.5 起修复 CI 发版链路）。
- 生产部署（替换运行中的 exe / dist）仍需用户自行执行；本 Release 只提供安装包。

## v2.0.6（2026-11-12）

### 修复

- **安装包版本标识对齐**：v2.0.5 的 Release 名称/tag 为 2.0.5，但 `package.json` / `tauri.conf.json` / `Cargo.toml` 仍是 2.0.4，导致 NSIS/deb/AppImage/dmg 产物名带 `2.0.4`，且应用内版本与 `latest.json`（按 tag 派生）不一致。本版本把三处版本号统一 bump 到 **2.0.6**，产物名、`latest.json` version 与应用内版本三者一致。
- 代码内容与 v2.0.5 相同（仅版本号），含 Kilo 独立网关、供应商维度统一、命名虚拟模型，以及 CI 引擎源修复（真上游 v1.4.7）。

### 已知限制

- 生产部署仍需停机窗口单独执行；本 Release 只提供安装包，不自动替换本机运行中的 exe/dist。
- v2.0.5 的旧 Release 保留作历史；如需清理可另行处理（不自动删除已发布 Release）。

## v2.0.5（2026-11-12）

### 新增

- **Kilo 独立网关（30080）**：独立菜单 + 独立端口，链路直通 `https://api.kilo.ai`，不经过 50080/40080、不与其它供应商共享运行路径；页面默认只显示免费档，并常驻「数据可能被上游训练」警示。响应原样透传上游真实 `model`（上游会静默换模型）、每个响应带 `X-Kilo-Data-Policy` 头。含独立网关契约单测 K1-K8、真上游端到端与独立性证明（停 supplier-service 后 30080 仍 200）。
- **Kilo 命名虚拟模型**：可创建多个虚拟模型（如 `fast-code`），每个绑定一组候选模型并选策略 —— `fallback`（按序试、失败自动换，默认）/ `round_robin`（轮换起点）/ `race`（并发竞速、首个成功者胜出）。候选含付费档（需关「只显示免费模型」）；`race` 会复制提示词 N 份并产生 N 倍计费，界面显式提示。配置存独立 JSON，重启不丢。
- **供应商维度统一**：Kilo 调用持久化并入统一调用日志（重启不丢，点「清空日志」一并清除）；日志页与统计页新增「Kilo / OpenCode / 自定义」筛选；诊断页新增 Kilo 30080 自检与四服务端口总览；设置页展示四个服务端口（配置值/生效值）及运行参数。
- **日志页筛选联动修复**：三个分析视图（时段/节点/错误）改随日期/关键词/供应商筛选联动；日志行显示供应商分类标签与 Kilo 上游实际模型。

### 修复

- **CI 发版链路断**：免费层引擎源码源 `wbi35772/opencode2api-win` 仓库于 2026-11-11 起 404/删除，导致三平台构建的 `git clone` 必挂、`release` job 被跳过。改用真上游 `jasonxu114514/opencode2api` 的 **v1.4.7**（固定 commit `b296a61`）交叉构建；11-11 调研已实测 stock v1.4.7 兼容现有配置（SHA256 校验、healthz 12/44、推理 3/3 200）。GPL-3.0 声明（`SOURCE.txt` / `README.md`）与实际源同步，LICENSE 未改。
- 阶段 K/L/M 的独立审查缺陷全部收口（`/healthz` 不泄密钥、启动错误不被覆盖、`free_only` 调用边界、并发 Start、清空日志覆盖 Kilo、付费候选不被误拦、竞速不等慢候选等）。

### 已知限制

- 本版本为代码发布；**生产部署**（替换 `bin/opencode2api.exe` + `bin/dist/`）仍需停机窗口单独执行。
- **免费层引擎血统变更（重要）**：CI 构建源自 v2.0.5 起由 `wbi35772/opencode2api-win` 分叉切换为真上游 `jasonxu114514/opencode2api` stock v1.4.7。stock 版不含分叉自加的 `sessionGuard`（仅在 WARP lane 生效）与 24h 出口冷却（stock 恒 30min）。**全新安装默认 WARP 开启**，`sessionGuard` 缺失在 WARP 通道下可达；启用/保持 WARP 前请评估影响。当前生产运行态因 11-11 看门狗自动降级而关闭 WARP，且生产 40080 引擎已先行换为 v1.4.7，故生产与本次 CI 产物在引擎侧是对齐的。
- 虚拟模型暂不支持 SSE 流式（竞速需收完整响应仲裁）。
- 累计统计来源表暂无供应商维度（统计文件口径），筛选只作用于调用日志派生数据。
- Release 安装包文件名仍沿用 `2.0.4`（`package.json` / `tauri.conf.json` 版本未 bump），内容即 v2.0.5；已登记待后续统一。

## v2.0.4（2026-11-07）

### 修复

- **WARP 池起不来时，配了 key 也全部 503（引擎未运行 / 模型 0/0）**：引擎判定「这条请求要不要走 WARP」只看 WARP 池对象是否存在，**不看池里有没有可用出口**。于是 WARP 开着但池空时，连 zen key 的请求也被判成必须走 WARP，拿不到出口就直接放弃整个 key tier —— **10 个 key 一个都用不上**，客户端全收到 `503 WARP pool has no ready egress`，面板则显示「引擎未运行、模型 0/0」。
  - **触发场景**：本机没有可用 IPv6（或没配 `warp.source_ipv6`）时，每次注册出口都从同一个本机地址出去，Cloudflare 反复发回同一个 `/64`，被判 `duplicate egress`；连续重复后引擎暂停预加载（`preload paused for 5m after N duplicate egresses`），池子永远是 0 出口。
  - **修复方式**：管理器看门狗（30s 一轮）持续观察引擎 `/healthz` 的 `warp.active`；连续 3 轮（约 90s，跨过引擎首次注册窗口）发现 `active==0` 时，自动把 `warp.enabled` 关掉并重启引擎 —— 引擎随即进直连模式，key 恢复正常可用。**不修改引擎**（GPL 独立程序），只改配置驱动它。
  - **不误杀正常池**：池一旦恢复 `active>0` 立刻清零计数；引擎不在 WARP 模式（`/healthz` 无 `warp` 字段）不计入；用户手动关掉 WARP 或关掉自动降级时不动作。
  - **不会反复重试烧出口**：降级只做一次、不自动切回（池空往往是环境性的，反复重试只会把冷却账本撑得更大）。
- **面板显示降级原因 + 「重试 WARP」按钮**：降级后 OpenCode 页 WARP 卡片显示醒目提示（原因、发生时刻、如何恢复），并提供「重试 WARP」一键重新启用 WARP 并重启引擎（接上 IPv6 或换了网络环境后使用）。引擎状态接口新增 `warp_fallback` 字段（`enabled` / `auto_fallback` / `applied` / `at` / `reason` / `strikes` / `threshold`）。
- 新增配置项 `engine_warp_auto_fallback`（默认开启）。不需要自动降级的用户可关掉。

### 实测

隔离环境（引擎 + 单 key + 无 IPv6）验证完整链路：

| 阶段 | 结果 |
|------|------|
| WARP 正常（`active` 2→4） | 看门狗**不降级**（`applied=false, strikes=0`）—— 不误杀 |
| 关掉 WARP 后重启引擎 | 引擎配置 `warp.enabled=false`，`/healthz` 无 `warp` 字段 = 直连模式 |
| 直连模式下发真实请求 | **200 / 1.7s / 正常返回内容**（修复前是 `503 WARP pool has no ready egress`） |

## v2.0.3（2026-11-06）

### 修复

- **模型目录「运行期变更要等 10 分钟」**：稳态定时刷新是 10 分钟，而运行期变更（新增自定义源、插件换源、上游上新模型）没有任何事件通知路径；`/v1/models` 此前只在「目录为空」时才补救刷新，目录一旦非空就永远短路 —— 结果是最多要干等 10 分钟才能看到新模型。现在两条路径一起收紧：
  - **启动期「前密后疏」**：启动后 3 分钟内每 10s 刷一轮（覆盖插件陆续就绪、上游目录陆续返回），之后回到 10 分钟稳态。日志新增 `warm` 字段便于判断当前处于哪一档。
  - **目录陈旧即后台刷新**：`/v1/models` 在目录非空但已超过 30s 未更新时，顺手在后台推一轮刷新（本次响应仍用现有缓存、不阻塞）。配合客户端本来就会拉列表的行为，把可见延迟压到约 30s 量级。
  - **配置热重载后立刻刷新**：`applyConfig` 重建厂商后补一次异步刷新，新增/修改自定义源后无需等定时器。
  - **不放大上游请求**：三处触发最终都汇入 `refreshModelCatalogIfDue`（10s 最小间隔）+ `catalogRefreshMu`（整轮串行）双重收敛，与请求量无关。
  - 实测（隔离环境 + 假上游）：运行期新增模型 **8.8s** 反映到 `/v1/models`（改动前需等稳态定时器，最长 10 分钟）。

## v2.0.2（2026-11-06）

### 修复

- **插件供应商模型「应用起来好一会儿才显示」**：插件子进程就绪后会自动拉取模型清单，但「清单到位」这个事件此前既不触发 `OnChange`、也不触发 `OnModelRefresh`，聚合目录只能靠 10 分钟定时器（或 `/v1/models` 冷启动路径的 10s 节流补救）刷新 —— 表现为启动后要等一段时间 `/v1/models` 里才出现插件模型，且初始目录非空时最长要等 10 分钟。现在自动拉到模型清单后会触发一次 `OnModelRefresh`，装配方立即刷新聚合目录。
  - **启动期风暴防护**：多个插件几乎同时就绪时，首个通知立即触发，其余经 300ms 合并窗口收敛为窗口末一次补刷（`aggregator.Refresh` 并行拉取全部厂商、整轮由 `catalogRefreshMu` 串行化）。
  - **厂商装配竞态**：刷目录前先 `syncPlugins()` 确认 remote vendor 已进聚合器（签名未变时直接返回，不重建、不形成循环），避免「窗口末刷新早于最后一个插件装配」导致又要等定时器。
  - **关闭期竞态**：`Close()` 置 closed 后通过 `modelRefreshWG` 等待在途回调结束（`Timer.Stop()` 不等待已触发回调），退出时不会再刷一个正在关闭的聚合目录。
  - **不改暴露逻辑**：白名单 / `expose_all` 语义完全不动，对外模型数量与之前一致（本次只修「显示得慢」，不修「显示得少」）。
  - 实测（隔离环境 + 自包含假插件）：新版插件模型 **1.1s** 出现，回退本改动后需 **10.1s**（且真实场景初始目录非空时要等 10 分钟定时器）。
- **独立代码审查**：两轮独立审查（含 race 全包）发现并修复 3 项应修（关闭期 TOCTOU、厂商装配竞态、测试断言强度）与 3 项建议（窗口末日志 id、注释口径、并发测试缺口）；修复后 `go test -race` 全包通过。

## v2.0.1（2026-11-06）

本次更新聚焦 OpenCode 免费层：**通道顺序改为「WARP 优先 → 密钥兜底」**，并补齐额度耗尽时的可视化与出口冷却排查能力。同时修复了若干 v2.0.0 遗留的开关与显示问题。

### 新增

- **OpenCode 免费通道默认改为「WARP 优先 → 密钥兜底」**：此前配了 key 就只用 key（引擎 `anonymous=false`），WARP 出口完全不参与请求；现在默认 `anonymous=true`，请求先走 WARP 匿名通道，不通才按 key 顺序兜底 —— key 的额度只在 WARP 通道全挂时才消耗。引擎原生就支持这个顺序（上游 9964407 `internal/gateway/upstream.go:232-257`：匿名路由失败后 `entering preferred key tiers`），**没有改引擎**，只是修正了管理器写出的配置语义。想保持旧行为可在 OpenCode 页「通道顺序」选「密钥优先」（管理面配置 `engine_channel_order=key_first`）。
- **「通道顺序」开关**：OpenCode 页二选一（WARP 优先 / 密钥优先）。切换后自动重写引擎 config 并异步重启引擎（引擎只在启动时读一次配置，不重启就是静默失败）。
- **匿名通道熔断**：引擎 config 下发 `models.anonymous_backoff`（连续失败 6 次 → 暂停匿名通道 1 小时，逐次翻倍，上限 24 小时）。缺了它，WARP 不可用时每条请求都要先陪跑一次失败的匿名尝试才落到 key。上限取 24h 是为了 ≥ 引擎出口黑名单的 24h 冷却期 —— 熔断不会先于出口解冻失效（否则会反复把出口池烧掉）。注意熔断是引擎的**进程内**状态，重启即归零：刚重启完、失败次数没累计到阈值时，前几条请求仍会先陪跑一次失败的匿名尝试。
- **「重置出口冷却」按钮 + 出口冷却账本展示**：引擎把被上游拒绝的公网出口写进 24h 黑名单（`config.json.warp-state.json`），新注册的出口落在已冷却的 `/64` 上会被判「已在冷却」，于是 **WARP 池永远起不来**（实测本机 52 个 `/64` 全冷却 → 引擎退回无 WARP 模式，`/healthz` 连 `warp` 字段都没有）。面板现在直接显示账本条数并提供一键清除。
  - **只清本地出口账本，不影响上游账号额度**（额度在服务端按账号/session 记账，重启/换出口/换 key 都重置不了）。清完需重启引擎才会重新注册出口。
  - 新增端点：`GET /api/admin/free-tier/warp-cooldown`、`POST /api/admin/free-tier/reset-warp-cooldown`。
  - 账本损坏（读不出 JSON）时会显式标为「已损坏」并放开重置按钮 —— 坏文件在引擎侧按空状态处理，但用户恰恰在最需要重置时不能被禁用。
- **通道状态条按真实顺序判定**：此前写死「配了 key 就显示密钥通道」，与实际路由不符。新版按「通道顺序配置 + WARP 出口池状态 + 引擎健康」判定，并明确显示「WARP 不通时回落到 key」。
- **密钥通道默认遮罩 + 编辑锁**：OpenCode 页「密钥通道」不再明文常显。默认按 `oc_sk_****3f2a` 形式遮罩，点眼睛图标才显示完整值；点铅笔图标才进入可编辑状态，保存/取消后自动退出编辑 —— 防止误触改坏 key。
- **出口代理统一到「设置」页**：新增「设置 → 出口代理」作为全局唯一维护入口（`engine_proxies`），免费层引擎直接使用该列表；OpenCode 页原「出口代理」卡片移除，WARP 关闭后的回退说明同步改指向设置页。
- **自定义供应商「使用代理」勾选**：编辑弹窗改为「使用代理」，勾选后出站走设置页列表的第一个可用项。配置里只存 `use_proxy` 布尔值，改全局代理无需逐个重存；列表为空时界面提示未配置、连通测试直接报错，不再静默直连。自定义源列表接口同时返回 `global_proxy`，弹窗实时显示将使用的地址。
- **429 额度重置可视化**：免费额度耗尽时上游会带 `Retry-After`（实测约 20 小时），但引擎的 `availability.json` 只记 `reason=http_429`、不落这个头。现在手动探测会把该响应头接住存进管理面内存，模型列表新增「额度重置」列（显示「20 小时后」），探测 toast 也直接说明「免费额度已用尽，约 X 后重置」。凭这个能判断该等还是该换账号，不用反复点探测、反复重启。
- **模型列表「真可用」计数**：新增 `usable_shown`（探测通过数），与 `shown`（引擎暴露数）并列显示。额度耗尽时典型值是「引擎暴露 10 / 真可用 4」，一眼看出问题在自己额度而非引擎坏了。
- **文档**：新增 `docs/FREE-TIER-QUOTA-MODEL.md`，说明免费额度按 **(session, egress)** 二元组记账的原理与「模拟无限」的理论边界；`docs/FREE-TIER-ENGINE.md` 补通道顺序语义、出口冷却账本与排障条目。

### 修复

- **自定义供应商「走节点池代理」是死开关**：v2.0.0 把 `via_proxy` 布尔换成 `proxy` 字符串后，前端仍在发送 `via_proxy`，而后端已不再读取该字段 —— 开关点了不生效、行内「走节点池」标签也永不出现。已改为 `use_proxy` 并打通前后端；旧配置里的 `via_proxy: true` 仍按「使用代理」识别。
- **「测试并获取模型」忽略代理**：该接口自行构造 `custom.Config` 时只传了 `Proxy` 字段，而 `custom.New` 并不自建 client（代理由 `mergeVendorParams` 注入 Transport），于是勾了「使用代理」后测试仍走直连、结果不可信。已改为测试链路同样注入 `StaticProxyTransport`；未配置全局代理时直接 400，不再静默直连。
- **「http_429（已恢复）」是假恢复**：v2.0 的合并逻辑只要模型还在引擎 `/v1/models` 里就给 `reason` 追加「（已恢复）」，但引擎对未禁用的模型**一律照常列出**（哪怕探测 429），于是面板同时显示「可用 + 已恢复」，用户点探测却仍是 429。已删除该拼接，改为 `ProbeOK`（探测真通过）与 `Available`（引擎暴露）两个独立字段：状态列三态「可用 / 受限 / 不可用」，最近探测列原样显示 `HTTP 429`。排序也改为探测通过优先，真能用的排在最前。
- **WARP 卡片「池大小上限」显示错误**：manager 里 `engine_warp_pool_size=0` 表示「按 key 数自动推导（无 key 2 / 有 key 4）」，前端却用 `|| 2` 兜底，于是 10 个 key 实际跑 4 个出口时面板显示 2。已改为显示推导值并标注「自动」。
- **引擎 config 字段类型对齐**：`models.protocols` 由 `map[string]any` 改为引擎实际使用的 `map[string]string`；新增字段名契约测试（双向镜像 + `DisallowUnknownFields` 解码），防止写错字段导致引擎启动失败。
- **旧版后端兼容**：面板连到不支持 `engine_channel_order` 的旧管理器时，按旧行为（密钥优先）显示并禁用通道顺序开关，不会显示一个后端并未执行的新语义。

### 升级提示

- 默认通道顺序已改变。若希望保持 v2.0.0 行为，升级后在 OpenCode 页「通道顺序」选「密钥优先」。
- 若 WARP 出口起不来（`/healthz` 无 `warp` 字段），先在 OpenCode 页点「重置出口冷却」清掉 24h 黑名单，再重启引擎。
- 管理器与引擎需一并更新；引擎配置只在启动时读取，改完配置记得重启引擎。

## v2.0.0（2026-11-05，正式版）

### 架构重构：从「免费层聚合器」到三进程控制面

v1.9.0 之前，免费层（OpenCode）由本项目自研：SOCKS5 节点池 + sing-box 出口 + 实例池 + Bun 指纹桥 + 自建统一网关。这套实现能工作，但维护成本高，且客户端的 TLS/HTTP 指纹始终无法与官方 OpenCode CLI 对齐，免费模型稳定撞 429。

v2.0.0 彻底否定该路径，改为**托管外部引擎**：

| 端口 | 角色 | 说明 |
|------|------|------|
| **40000** | 管理面板（本进程） | 仅控制面：配置、启停、日志、统计。**不再代理任何推理请求** |
| **40080** | OpenCode 免费层引擎 | 外部程序 `opencode2api-win`（GPL-3.0），随包内嵌、独立进程运行 |
| **50080** | 供应商服务 | 自定义源（OpenAI/Anthropic/Gemini/Responses）+ 插件式供应商 |

### 删除

- SOCKS5 节点池、节点健康/坏池/竞速、链式代理（`socks*.go`、`pool_health.go`）
- 实例池与统一网关装配（`core/manager` 27 个文件）、实例页面
- Bun sidecar 与 sing-box（`core/freesidecar`、`scripts/build-free-sidecar.*`、`scripts/fetch-singbox.*`）
- `vendors/opencode`（指纹伪装、429 阶梯、双目录）
- 订阅拉取、节点扫描、Clash 解析、本地配置、批量操作
- 前端「独享 / 实例池 / 节点池」三页

### 新增

- **OpenCode 独立页**：接入信息（地址 + 密钥）、WARP 出口池、出口代理、密钥通道（zen/go）、免费模型概览
- `core/manager/freetier_engine.go`：引擎配置生成、启停、30s 看门狗、`/healthz` 解析
- `contract.StaticProxyTransport`：单代理 Transport，取代 `via_proxy` 布尔
- 三平台引擎交叉编译（linux/amd64、darwin/arm64、windows/amd64）
- GPL-3.0 合规分发：`third_party/opencode2api-win/`（LICENSE + SOURCE.txt + README），CI 每次发行附源码包
- **「可用模型」列表**：合并引擎三份数据源（`*.models.catalog.json` 全集、`*availability.json` 探测结果、`GET /v1/models` 当前暴露），每行显示免费标记、可用状态、通道、最近探测结果、上下文窗口、下次探测时间
- **逐模型手动探测**：每行一个「探测」按钮，直接发一次真实 chat 请求拿当下状态码；**多行可同时探测**，各行忙态与结果互相独立
- **「只使用免费模型」开关**（默认开启）：写引擎 `models.free_only`。免费判定与引擎同口径 —— 模型 ID 含 `free`，或元数据显示 input/output 成本均为 0 且未废弃（因此 `big-pickle` 这类零成本模型也计入免费）
- **诊断页**：三端口自检（manager / engine / provider / config / engine_binary）、引擎实时（模型数、WARP 出口活跃与冷却）、手动模型探测、失败分布
- **失败分布按磁盘日志聚合**（`/api/admin/fail-aggregate`）：同时扫供应商服务 `call_log.jsonl` 与引擎 stdout 事件，跨重启保留
- **引擎 stdout 调用事件解析**（`core/manager/calllog_engine.go`）：把引擎的 `request_routed` 事件映射为统一调用记录，含逐跳 `legs` 明细
- 验证脚本启动子进程加 `-WindowStyle Hidden`，不再弹出控制台窗口
- **调用分析（数据埋点 + 统计分析）**：诊断页新增「调用分析」区块，按 **模型 × 通道 × 密钥** 三个维度聚合本地调用记录 —— 请求数、成功率、P50/P95 耗时、Session 轮换次数、失败主因，并按密钥给出健康度。数据落 `<数据目录>/runtime/call-metrics/YYYY-MM-DD.jsonl`，按天滚动、保留 30 天；引擎的 `request_routed` 事件增量解析（带 `.offset.json` 断点，含文件截断与轮转识别），并与 `session_identity_rotated` 按 `req_id` 关联出出口网段类别。配套 4 个只读端点：`/api/admin/call-metrics/{summary,matrix,keys,suggestions}`
- **优化建议（规则化，只给建议不自动改配置）**：基于上述统计输出可执行结论，阈值 —— 样本 ≥10 才判定；密钥成功率 <60% 或模型成功率 <50% 记为待处理；密钥间成功率差 ≥30pp、Session 轮换率 >30%、P95 >60s 记为告警；全绿时给一条健康结论
- **调用分析全程本地**：数据只写本机数据目录，不含请求/响应正文，不上传、不外发；诊断页底部有明确说明

### 修复

- **模型路由不再乱兜底**：未匹配的模型不再发给「所有厂商」，改为返回可操作错误（提示需要「供应商/模型」前缀并列出可用供应商）。此前插件模型会被兜底到无关厂商，产生 `no healthy proxy node` + `opencode.ai` 地址这类误导性错误。
- **免费层 429 根因**：匿名（不配密钥）模式下，`big-pickle` 等模型稳定 429；配置一个 zen key 后同一模型立即 200。引擎配置的 `anonymous` 改为「仅在无 zen/go key 时开启」。
- **配置不再被覆写**：保存自定义源改为合并写，`gateway_key` / `engine_*` / 端口等字段不再丢失。
- **插件供应商恢复注册**：补回 `bindPluginMgr` 调用，否则插件模型不会出现在 50080。
- **打破重建自激循环**：`rebuildVendors` 与 `refreshModelCatalog` 互相触发，曾每 1.8s 重建一轮并反复用用户 key 打上游。
- **引擎启动不再阻塞面板**：WARP 首次注册最长 90s，改为后台启动。
- **统计页失败分布长期空白**：卡片原本读进程内存计数（`/api/admin/fail-stats`），而 v2.0 管理面不再代理推理，计数器永远收不到免费层失败。改为读磁盘日志现算，跨重启保留。同时修掉 `/api/admin/fail-stats` 路由 404、以及前端把 `sources` 写成 `instances` 导致「有 6 条统计仍显示暂无数据」。
- **调用日志看不到免费模型调用**：两个独立原因 —— ① `main.go` 只在 `-gateway` / `-provider-service` 时开启记录，而管理面已不再代理推理，所以管理进程从不写日志；② 引擎**不写 `call_log.jsonl`**，只把事件打进 stdout。已改为管理面记录 + 解析引擎 `stdout.log`，两者并列为日志来源。
- **日志里失败原因显示为「异常」**：引擎在 `outcome=client_canceled` 时顶层 `status` 恒为 499，真实原因藏在线程 `legs` 字段（如 `Pwrg3:403:1129ms viYd3:403:1052ms`）。此前直接取顶层状态码，把「上游两次 403」误报成超时，且 `err_msg` 为空、时间线空白。已改为**以上游最后一跳为准**，并把 `legs` 展开成逐跳事件。
- **探测结果误报「上游 400」**：探测请求写死 `max_tokens: 8`，而部分模型（如 `crouton-alpha-free`）要求 `max_output_tokens` ≥ 16，被上游判 `invalid_request_error` 直接 400 —— 那是**探测参数**问题而非模型不可用，却会在日志里留下假的失败记录。已改为 32。
- **「只使用免费模型」切换卡顿**：引擎 `models.free_only` 只在启动时读一次，没有热更新接口，必须重启进程（WARP 首次出口注册最长 90s）。此前同步等待重启完成，点一个勾选框要转圈一分半。已改为异步重启 + 状态轮询，并统一驱动顶部「重启」按钮、卡片「重启中」徽标、模型列表占位三处提示。
- **切换开关静默失败**：此前用 `status.running` 判断是否需要重启，而它来自 `/healthz` 探活 —— 引擎处于 `starting` 时为 false，于是「引擎正在启动」期间切换开关只写配置不重启，用户看到勾选框变了但引擎永不应用新值。已改为按「是否明确停止」判断。
- **重启期间界面报 `dial tcp ... connection refused`**：引擎端口在重启窗口内是关的，模型接口返回 transport 错误并被原样显示成错误横幅。已改为重启窗口内显示「引擎重启中」占位，不再暴露技术错误。
- **供应商开关不能并行启停**：前端用全局单态 `togglingId` / `pluginBusy` 做互斥，一个供应商还在启停时其它行的开关点了没反应；而后端 `applyCustomProvidersSave` 末尾还**同步**拉取全部厂商模型目录（超时 60s），把「忙态」窗口拉得极长。已改为按行独立忙态（插件可真正并行）+ 保存路径异步刷目录（落盘仍串行，防整表覆盖）。
- **探测按钮把整个列表锁死**：单模型探测用单个 `probingModel` 槽位，`probingModel !== null` 让所有行一起禁用，且结果互相覆盖。已改为按模型 ID 分槽，可多行同时探测。
- **模型探测列对齐**：此前是「按钮 + 固定宽度空徽标槽」两个元素一起居中，空槽把按钮挤左约 25px，未探测的行看起来像左对齐。已改为单个固定宽度胶囊，状态码放在胶囊内，所有行视觉一致。
- **`migrate-plugin-data.ps1` 误判插件仍在运行**：此前按进程名判断，会误伤本机其它副本（例如开发目录里的实例），导致明明停了却报「仍在运行」。已改为按可执行文件路径匹配目标 `providers` 目录。

### 升级提示

- 端口变化：39999（Bun 桥接）、40100+（实例）、42100+（sing-box）全部移除。
- 客户端请连 **50080**（自定义/插件）或 **40080**（OpenCode 免费层），不要连 40000。
- 免费层建议在 OpenCode 页「密钥通道」至少填一个 `oc_sk_...` 密钥。
- 「只使用免费模型」默认开启。想用付费模型请到 OpenCode 页取消勾选 —— 该开关会让引擎重启一次（约 60~90s，取决于 WARP 出口注册速度），期间面板会显示「引擎重启中」。
- 免费层配额**主要绑 session id 而不是出口 IP**：同一对话耗尽额度后换任何出口仍会 429，盲目加大 WARP 出口池反而会把整池烧掉 24h，因此出口池默认 2（无 key）/ 4（有 key），不够时可在诊断页手动调大（需重启引擎生效）。
- 统计页「失败原因分布」现在读磁盘日志（跨重启保留）；「失败分布」与「调用日志」同源，若清空日志则该卡片也会归零。

## v1.9.0（2026-10-27，正式版）

### 供应商服务独立端口 50080

- **拆分**：自定义模型源 + 插件式供应商从 OpenCode 免费池剥离，独立到 `127.0.0.1:50080`；40080 只保留 OpenCode 免费模型，两者互不影响。
- **进程收敛**：新增 `-provider-service` 模式，只装配 custom + remote 厂商，不启动 sidecar / sing-box / 实例池；插件子进程全局只托管一份，实例/网关不再重复拉起。
- **管理面板**：`/api/admin/plugins*` 反代到 50080；「自定义模型」页新增「供应商服务」卡片，展示地址、密钥、运行状态、可用模型，支持启停与刷新模型。
- **配置**：新增 `provider_port`（默认 50080，`OPCODE2API_PROVIDER_PORT` 优先）；实例/网关配置自动剔除 custom，启动时清理 runtime 残留。
- **统计/日志**：50080 调用写入 `runtime/_provider-service/call_log.jsonl`，日志页/统计页按「供应商服务」来源聚合；清空日志、重置统计、数据清理均覆盖该进程。
- **稳定性**：修复 Windows `pidAlive` 在中文系统上误判死进程存活；供应商服务看护支持崩溃重启、手动停止不误拉起、端口/密钥变更自动重启。

### 文档

- 更新自定义模型、插件供应商、部署配置说明。

## v1.8.1（2026-10-26，正式版）

### 免费层 429 修复

- **自定义 system 提示**：sidecar 的 `ensureEnv` 改为无条件保证官方 `<env>` 环境块存在；客户端（dsh/Codex 等 agent）自带 system 提示时前置拼接，不再因缺少环境块被上游判为非官方客户端而回 429 `FreeUsageLimitError`。
- **不重复注入**：已含 `<env>` + `Working directory:` 的请求保持原样，避免多轮累积。
- **测试**：新增 4 条 sidecar 单测（自定义 system / content parts / responses instructions / 去重），`bun test sidecar/` 9 pass。
- 文档补充免费层 system 门禁说明与排障条目。

## v1.8.0（2026-10-26，正式版）

### OpenCode 免费层恢复

- **Bun sidecar**：新增免费层 Bun sidecar，用与官方 CLI 一致的 TLS 指纹发送免费请求，修复 Go/curl/Node 被上游 429 `FreeUsageLimitError` 的问题。
- **节点路由修复**：修复 `NO_PROXY=*` 导致 Bun fetch 忽略 `X-Oc2a-Proxy`、sidecar 直连上游、节点池失效的问题；改为仅回环 bypass，并补回归单测。
- **实例/网关接入**：Go TierFree 请求转发 sidecar；sing-box 同时提供 SOCKS 与 HTTP inbound；管理器负责 sidecar 生命周期、健康检查和配置回写。
- **设置页**：Sidecar 状态并入「关于」卡片，只保留 `opencode2api.exe` / `sing-box.exe` / `free-sidecar.exe` 三个状态行。

### 链式代理（前置节点）

- **自动前置**：目标节点直连失败时，自动从全部节点中选择可达前置，经 `sing-box detour` 中转；出口仍是目标节点。
- **一键探测/规划**：节点池设置新增一键探测，先直连、失败后自动经前置重试；汇总直连可用 / 链式可用 / 额度 429 / 不可用。
- **分组多选**：一键探测支持选择一个或多个分组；不选 = 全部节点。
- **按节点应用计划**：直连可用节点写入前置候选，链式可用节点写入 `chain_nodes`，直连可用目标保持直连。
- **手动指定**：支持手动指定前置节点；自动检测结果缓存 10 分钟。

### 统一错误文案

- 节点扫描与实例测试共用 `classifyProbeOutcome` 分类/文案（ok / rate_limit / upstream / timeout / other）。
- `TestResult` 增加 `category`；实例池/独享测试使用共享徽章，一处修改两处生效。

### 诊断与文档

- 记录 edgetunnel 分组 Cloudflare WebSocket 403 诊断（443/2053/8443 全中，mihomo 同样失败）。
- 补充 `docs/FREE-SIDECAR.md` 与链式代理阶段计划/验收记录。

## v1.7.10-beta.2（2026-10-23，Beta）

### 更新弹窗修复

- **Release Notes 正确渲染**：弹窗内不再直接显示 `###`、`>`、`**` 等原始 Markdown；新增轻量渲染，支持标题、引用、列表、粗体、行内代码和链接。
- **「打开发布页」可用**：core 的 `/api/admin/open-url` 白名单增加本仓库 GitHub Release 页。此前只允许回环地址，GitHub 链接被拒绝后 `window.open` 又被 Tauri WebView 拦截，点击没有任何反应。
- **发布页 URL 兜底**：native updater 只返回版本号时，按 `v<version>` 拼出 Release 页；即使 GitHub 检查失败，按钮也不会变成死按钮。
- **打开失败可见**：桌面壳打开浏览器失败时弹出 toast（含 URL），不再静默失败。

## v1.7.10-beta.1（2026-10-23，Beta）

### 与 v1.7.9-beta.1 代码一致，仅提升版本号以覆盖 1.7.9 用户

> `v1.7.9-beta.1` 低于已发布的正式版 `1.7.9`，按语义化版本规则不会提示 1.7.9 用户更新。
> 本版本号 `1.7.10-beta.1 > 1.7.9`，所有用户（含 1.7.9）都能收到应用内更新；
> 前端 banner 与 native updater 也会一致指向本版本。

包含的修复（同 v1.7.9-beta.1）：

- **传输失败不再丢节点**：`client.Do` 失败时保留真实 `proxyAddr`，调用日志不再把 SOCKS 连接失败写成「直连 / 异常直连」；流式终态保留 attempts/decision。
- **池空快速失败**：免费层已无可用节点、只剩冷却/坏池兜底时，单次尝试后直接返回 503 `no_healthy_node`，错误体带真实原因（如 `socks5: connect failed, status 0x01`），不再 4 轮空转约 4 秒。
- **流式错误面**：非取消场景的传输全败合成 502 `upstream_transport_error`，不再返回状态 0 + `all models failed`；客户端取消不再继续重试。
- **链路坏池**：连续 3 次传输层失败升级为可恢复的 `link` 坏池（300s 后放行探测），避免坏链路节点长期占据兜底位。
- **路由判定口径**：非 opencode 厂商（custom 默认 `via_proxy=false`、插件厂商直连）空节点标 `direct_by_design`，消除「异常直连」误报；调用日志读取侧补 `vendor` 字段。
- **参数兼容**：上游 400 明确报 `thinking` / `reasoning_effort` 不支持时，剥离该字段重试一次。
- **日志降噪**：SSE `:` 心跳不再误报「非 SSE」；429/400 上游错误降为 WARN；`unexpected EOF` / `context canceled` 的 stream read error 降为 WARN；`pool_quality.json` 在 Windows 上改名失败增加短重试。
- **其他**：流式失败补 `DurationMS`；`upstreamErrMsg` 不再输出 `: <nil>`。
- **Release 资产**：版本 Release 只发布安装包（exe/dmg/AppImage/deb）；签名、macOS updater 包 `app.tar.gz` 与 `latest.json` 统一放在内部滚动 release `updater-latest`，不再污染版本页。

## v1.7.9-beta.1（2026-10-23，Beta）

### 池空错误面 + 链路坏池 + 日志降噪

- **传输失败不再丢节点**：`client.Do` 失败时保留真实 `proxyAddr`，调用日志不再把 SOCKS 连接失败写成「直连 / 异常直连」；流式终态保留 attempts/decision。
- **池空快速失败**：免费层已无可用节点、只剩冷却/坏池兜底时，单次尝试后直接返回 503 `no_healthy_node`，错误体带真实原因（如 `socks5: connect failed, status 0x01`），不再 4 轮空转约 4 秒。
- **流式错误面**：非取消场景的传输全败合成 502 `upstream_transport_error`，不再返回状态 0 + `all models failed`；客户端取消不再继续重试。
- **链路坏池**：连续 3 次传输层失败升级为可恢复的 `link` 坏池（300s 后放行探测），避免坏链路节点长期占据兜底位（线上单节点累计 2374 次失败）。
- **路由判定口径**：非 opencode 厂商（custom 默认 `via_proxy=false`、插件厂商直连）空节点标 `direct_by_design`，消除「异常直连」误报；调用日志读取侧补 `vendor` 字段。
- **参数兼容**：上游 400 明确报 `thinking` / `reasoning_effort` 不支持时，剥离该字段重试一次（修复 beam-free 16 次 400）。
- **日志降噪**：SSE `:` 心跳不再误报「非 SSE」；429/400 上游错误降为 WARN；`unexpected EOF` / `context canceled` 的 stream read error 降为 WARN；`pool_quality.json` 在 Windows 上改名失败增加短重试。
- **其他**：流式失败补 `DurationMS`；`upstreamErrMsg` 不再输出 `: <nil>`。
- 测试：新增 transport 错误快速失败/节点保留/502 错误面、链路坏池、thinking 剥离重试等回归；`go build ./...`、`go test ./vendors/opencode/ ./core/...` 通过。
- 注意：本版本号低于已发布的正式版 1.7.9，应用内更新只会对低于 1.7.9-beta.1 的版本提示。

## v1.7.9（2026-10-22）

### 节点池可用性 + 路由语义 + 错误分析口径

- **全池坏池不再 503**：所有节点进坏池且无探针/冷却兜底时，按「首次进入坏池时间」取最早 **60%**（ceil）作为减压候选继续真实请求；认证类（401）不参与。请求报错回到真实上游（429/5xx），不再由网关提前合成 `no_healthy_node`。
- **恢复探针不再泄漏**：新增 `contract.ProbeReleaser`；单发/竞速落选被客户端取消时归还坏池/熔断探针配额；竞速不再用恢复探针填充候选；探针增加 **10 分钟租约** 自动回收。
- **坏池续期硬上限**：单次冷却仍封顶 600s；进入坏池后最多续期 **10 次**，达到上限后 `badUntil` 冻结；`bad_count` 封顶 15（历史日志曾出现 56）。池健康接口新增 `extensions`。
- **路由模式修复**：性能模式下 `round_robin` 真正按游标轮转（此前会被质量分覆盖成「永远选最高分」）；`failover` 粘住当前节点；非 `smart` 模式禁用竞速，避免绕过游标/粘滞语义；`smart` 在同分时增加 in-flight 负载惩罚，降低单一高分节点吃掉流量的概率。
- **错误分析页重做口径**：429 拆成「最终失败 / 中途已恢复 / 含 429 请求」；恢复时间改为「同节点 429 → 600s 内下一次 2xx」，超窗记删失；新增切换效果（跨节点 vs 同节点）、节点尝试份额/成功率、失败池快照分布，移除会掩盖「全池 0 可用」的均值口径。
- **错误归类**：`no_healthy_node`/`no_healthy_account` 从 `upstream` 独立为 `pool`；call_log 新增 `vendor` 字段，错误分析默认只统计 opencode 免费层，避免自定义厂商直连污染池指标；空节点占位区分为「直连」与「无可用节点」。
- **应用内检查 + 安装更新（Tauri updater）**：启动时及每 6 小时读取 GitHub Releases，按语义化版本在全部非 draft release 中选最高版本（不是只看 GitHub latest，避免 1.0.1/1.0.2 场景提示错版本）；顶部横幅 + 设置页「立即更新」，进度条下载、下载完成后再确认「立即安装」，支持「稍后」（本次运行内保留已下载的安装包）。安装前自动停止运行中的实例与统一网关，Windows 显示被动安装进度窗口（管理员安装需 UAC）并自动重启；headless / 浏览器版降级为跳转发布页。更新包使用 minisign 签名校验，CI 生成 `latest.json` 并通过滚动 release `updater-latest` 提供固定端点。旧版本（≤ v1.7.8-beta.7）没有 updater，需要手动安装一次 1.7.9，之后即可应用内升级。
- **按天统计与总量对齐**：修复 `/v1/messages`（Claude）与 `/v1/responses` 流式路径未把 usage 回写调用日志的问题（此前按天 Token 恒为 0）；统计页「全部日期」改用调用日志合计，与各日期之和严格一致；累计实例表明确标注为统计文件口径（仅成功且有 usage 的记录，无时间维度）。
- **策略版本戳** 更新为 `b7-relief60-cap10`，便于按版本对比 429 率与恢复时间。
- 测试：新增取消归还/租约/续期上限/减压选路/不直连/路由模式/错误分析回归；`go build ./...`、`go test ./vendors/opencode/ ./core/...`、根包聚焦测试、`npm run build`、版本比较脚本全部通过。

## v1.7.8-beta.7（2026-10-20，Beta）

### opencode 出站协议可选（阶段 W）+ 订阅协议模块化（阶段 X）

- **opencode 厂商 `prefer_responses` 开关**：可选 `"responses"` 让全部模型走上游原生 Responses 协议（厂商内翻回 chat 契约），默认 `"chat"` 行为零变化；带图输入自动回落 chat；reasoning 摘要流（`reasoning_summary_text.delta`）翻译为 `reasoning_content`。结论来自对 interfrec 新 API 的四象限实测（非文档推断）。
- **订阅解析模块化**：新增 `core/manager/caps.go` 能力矩阵唯一数据源（canonical 协议别名表 + sing-box 可转发标记 + UDP 三态 + authless/强制TLS），收敛原先散落在 4 处互不同步的协议名单。
- **ssr:// 完整解析**：fancy-ssr 六段 base64url + 二次编码中文 param + udp-port；sing-box JSON 往返补全（reality/grpc service-name/multiplex/hysteria/anytls），未知类型从静默丢弃改为计数上报。
- **节点指纹身份**：SHA256(协议/服务器/凭据/传输)（排除显示名），改名不再被误判为删增；旧组无指纹自动走 legacy 键迁移模式，导入成功后升指纹轨。
- **刷新两道闸**：同组删除 >50% 或清空 → 拒绝并保留原节点（防机场返回半截订阅吃掉节点池），手动确认可 force；解析错误收集 `ParseReport`（≤128 详情），坏行不杀好节点。
- **导入摘要与 UI**：`/subscriptions/import` 与节点视图带 `usable/unsupported[]/issues/force`；不可转发节点（SSR/snell 等）置灰禁选 + 「内核不支持」徽标 tooltip；骤减时强刷二次确认。
- **下载加固**：重定向 ≤4 跳、HTML 门户页拒收；YAML 解析器支持 flow 多行折叠/裸 dash/JSON 风格节点（修复部分订阅导入 0 节点）。
- **日志标签修复**：「额度用尽」改结构化字段优先判定，新增紫色「上下文超限」标签；「全部节点失败」附最后错误根因，无真实切换事件时显示「单节点反复中断」。
- 测试：T0 黄金回归 + caps 对拍×4 + SSR URI×3 + 指纹×3 + 错误收集×3 + 两道闸×2 等新增；dev 端到端 V1-V5 迁移场景实测通过。

## v1.7.8-beta.6（2026-10-18，Beta）

### 第二轮埋点：选路决策 + 尝试链 + Retry-After 驱动冷却

- call_log 结构升到 **schema_version=3**：新增 `decision`（选路决策快照：healthy/direct/none/race + 池计数）与 `attempts`（逐次尝试链：节点/状态/耗时/错误类码/Retry-After/来源）以及 `policy_ver` 策略版本戳（当前 `b6-rate15x5`；改调参数字时更新，日志可按版本对照效果）。旧记录照常读取。
- **429 冷却尊重上游 `Retry-After`**：单次 429 的 15s 临时冷却改为 max(15s, Retry-After)，封顶 600s，避免盲重试踩雷，也不会被异常大的头锁死。
- 竞速路径同样产出结构化数据：每个落选候选记一条 attempt（race_loser），决策带候选数与健康池计数。
- 错误分析视图：新增「429 选路决策分布」「策略版本 chips」；最近 429 明细表加决策与尝试链列；CSV 导出补 `decision_reason/attempts/policy_ver`。
- 分层不变式：埋点类型/分类器/回退助手统一沉到 `core/contract`（厂商与网关共用）；厂商经 ctx 回流数据，`callOpenCodeAPI*` 与各 handler 签名零改动；未实现新可选接口的 transport 自动回退旧 Client/Mark 行为。
- 测试：新增 contract 与 main 侧 10 组用例；修复 beta.5 调参后遗留的 4 个陈旧断言（429 阈值 3→5、冷却 45s→15s、账号类场景改用 401）。全量 `go test ./...`、`tsc`、`vite build` 通过。

## v1.7.8-beta.5（2026-10-18，Beta）

### 429 节点策略与可观测性（数据分析驱动）

- 429 处理细化：单次 429 仅 **15 秒**临时冷却；连续 **5 次**才进额度坏池；坏池首次冷却 **60 秒**（60→120→240→480→600 封顶，+0~15s 抖动）。依据 2026-10-18 生产日志：429 恢复中位数约 14s、86% 在 60s 内、多为短突发。
- 新增 `quota_bad_pool_reset_sec` 语义调整为默认 60（10~600），并补 `rateLimitNodeCooldownSec`（内部默认 15）。
- call_log 新增结构化错误字段（`schema_version=2`）：`upstream_status / error_class / error_code / error_message / retry_after_ms / pool / node_state`；事件也带 `status/error_class/error_code/retry_after_ms`。旧记录不受影响。
- 日志页新增 **「错误分析」** 视图：429 频率与恢复分布、错误码/类分布、失败时池快照、最近 429 明细，并支持 **CSV 导出**，便于策略调参与离线挖掘。
- 新增回归测试：429 冷却/阈值/退避、错误分类、错误分析视图相关。

## v1.7.8-beta.4（2026-10-18，Beta）

### 节点池与切换日志

- 启动/停止实例、批量启停/批量删除后自动同步网关池配置，修复“实例都在运行但 `socks5_proxies` 仍是旧节点”。
- 池成员全部停止时写回空池配置，避免网关下次启动加载陈旧节点。
- 流式续写只有节点真实变化才记 `switch`/“已切换节点”；同节点重试记 `retry_same_node`（UI 显示“同节点重试”），节点链去重。
- 新增回归测试：空池清配置、同节点重试事件。

## v1.7.8-beta.3（2026-10-18，Beta）

### 本地代理文件导入

- 修复 Clash 配置常见的同缩进列表写法（`proxies:` 下一行直接 `- name: ...`）被解析器误判为“列表项父级是 map”的问题；这类配置现在可以正常导入。
- 实测一个 68 个 proxy 的 Clash YAML 可解析出 67 个可导入节点；补充回归测试 `TestParseClashSameIndentList`。

## v1.7.8-beta.2（2026-10-18，Beta）

### 订阅导入弹窗

- 导入方式改为「订阅 URL / 批量链接 / 本地文件」三 Tab，减少纵向堆叠与说明噪音。
- 桌面版（Windows / macOS / Linux Tauri）本地导入接入原生文件/目录选择器；Web 版隐藏原生选择器，保留服务器路径输入并明确提示。
- 选中路径以 chip 展示，自动带出分组名；未选路径时“导入”按钮置灰；桌面端保留“手动输入路径”高级入口。
- 本地源列表增加「重载全部」与最近导入时间，单源重载/删除保留。
- 新增 `@tauri-apps/plugin-dialog` 依赖与 `dialog:allow-open` 权限。

## v1.7.8-beta.1（2026-10-18，Beta）

> Beta 说明：P1 的 429 恢复路径尚未在真实“免费额度耗尽”场景复验；日志页/统计页默认全量加载，历史仍受 64MB 轮转约束。

### 调用日志与统计一致性

- 日志页/过滤/聚合不再固定只读最近 5000 条：`/api/admin/call-log` 默认 `limit=0` 读取全部历史，显式 `limit>0` 仍按尾窗口读取。
- `call_log_max` 语义收敛为“内存环形日志/回放上限”，不再限制日志页展示；日志页与统计页默认拉取全部历史（历史硬上限仍受 64MB 轮转约束）。
- 重置统计时记录 `stats_reset_at` 时间点；按天视图、日期列表与趋势只统计该时间点之后的调用日志，不再出现“累计 Token 已清零、按天仍有旧数据”。

### P1 节点池自愈

- 429/402 不再永久禁用：改为额度类长冷却（600s 起、指数退避≤1800s、0~60s 抖动），到期放行 1 个恢复探测。
- 免费层已配置代理但无可用节点时返回 HTTP 503 `no_healthy_node`，不再构造空代理地址。
- 新增 `GET /api/admin/pool/health` 与 `POST /api/admin/pool/reset-health`。
- 新增配置 `quota_bad_pool_reset_sec`（管理器透传到网关）。
- call log 新增 `route_verdict=no_healthy_node`。

## v1.7.7（2026-10-17，正式发布）

### 🔧 构建工具

- **`scripts/prepare-portable.ps1` 修 4 个缺陷**（此前无法在干净环境一条命令跑通）：
  1. **MSVC 环境不初始化**：只调 `VsDevCmd.bat`，而部分 VS 安装（如 VS 18 BuildTools 仅装工具集、缺
     `vcvars64.bat`/`vcvarsall.bat`）下它打印 banner、exit 0 却不设任何变量，于是 `cargo build` 直接
     `linker \`link.exe\` not found`。现改为「先试 VsDevCmd → 失败则从磁盘探测 `VC\Tools\MSVC\<ver>`
     （要求同时有 `link.exe` 与 `cl.exe`，避免误认 Go 自带的 `link.exe`）与 Windows SDK，自行拼
     `PATH/INCLUDE/LIB`」，并在开头给出可操作报错而非深层报错。
  2. **`WebView2Loader.dll` 复制顺序反了**：`tauri.conf.json` 把它列为 bundle resource，cargo build
     时就要存在，但脚本第 3 步才复制 → `resource path ... doesn't exist`。现移到 cargo build 之前，
     并保留 `-SkipRustBuild` 时回退到仓库内 `src-tauri/WebView2Loader.dll`。
  3. **版本号与 commit 静默失真**：`-Version` 默认值硬编码 `"v1.3.0"`，与 `package.json` 的
     `1.7.6-beta` 早已漂移（打出来的包标 1.3.0）；`try { git ... } catch` 又把错误吞成 `commit=unknown`。
     现改为「`-Version` 留空即读 `package.json`」，git 取不到时 `Write-Warning` 显式提示，并补上
     `main.branch` 注入。
  4. **旧产物残留**：运行过打包产物后壳会在 `portable-out/bin/` 释放 core 与 sing-box，`Remove-Item`
     失败只警告不中断，旧文件会混进新包。现清理失败即抛出，并提示占用进程 PID。
- **新增 `scripts/fetch-singbox.ps1`**：`fetch-singbox.sh` 对所有平台都拼 `.tar.gz`，但 SagerNet 只为
  Windows 发布 `.zip`（实测 `.tar.gz` 返回 404），在 Windows 上必失败。新脚本按 `.zip` 下载、带镜像兜底，
  默认版本自动读取 CI 矩阵保持一致；`fetch-singbox.sh` 同步修正为按 target 选压缩格式。


> 节点池补上「本地 Clash 配置文件」这条来源，并让订阅导入支持批量粘贴代理链接 + 自定义分组名。

### ✨ 新增

- **本地代理文件导入（节点池 → 订阅导入 → 本地代理文件）**：可直接指定本机已有的 Clash 配置文件路径
  （`.yaml` / `.yml` / `.txt`）或配置文件所在目录（取其下 1 层配置文件），解析其中的 `proxies` 后进节点池。
  此前只有两条本地来源——Clash 外部控制 API 与 Clash Verge 的固定 profiles 目录——因此把配置放在
  Clash for Windows / mihomo party / 便携版 / 自建目录的用户，节点池里根本看不到自己的节点。
  现在任意路径都能读：**只读不写**（不动用户原始配置），支持「重载」单源或全部源，移除源时清理该分组节点
  （分组被其它源共用时只删源记录）。非 Clash 内容的文件（明文链接列表 / base64）自动回退到订阅文本解析。
- **批量粘贴代理链接导入 + 自定义分组名**：订阅弹窗新增「批量链接导入」，一行一条粘贴即可入池，可自定分组名
  （留空自动「手动导入1/2/…」）。整段粘贴 Clash YAML、base64 订阅文本、sing-box JSON 同样可用。
  解析失败的行走「先整体、失败再逐行」兜底：好行照常导入，坏行以「第 N 行：原因」返回给前端展示。
- **代理协议补齐 `http` / `https` / `socks5` / `socks5h` / `socks4`**：链接解析与 sing-box 出站生成两端都补齐。
  此前只认 `socks://`，且 `http` 代理完全无法解析——用户手上的机房 / 家宽 / 内网 HTTP、SOCKS5 代理无处安放。
  无认证写法（`socks5://host:port`、`http://host:port`）也支持；`https` 表示到代理本身走 TLS。
  顺带把用户名从 `cipher` 槽位拆到独立的 `username` 字段（Clash YAML 的 `username` 键现在能正确读到）。

### 📝 说明

- 本地文件源登记在 `dataDir/local_profiles.json`，导入的节点写入订阅缓存（与订阅节点同源），
  因此可直接扫描、入池、按分组删除；`ListNodesWithGroup` 的来源优先级（外部 API > 本地 profiles > 订阅缓存）保持不变。
- 批量链接导入的分组会登记为一条占位订阅源（`manual://<分组名>`），让「订阅管理」列表里能看见并删除它。
- 接口说明见 `docs/API.md` 的「节点导入（管理）」一节。


## v1.7.6-beta（2026-10-15，测试预发布）

> 修复「工具 schema 里名为 `title` 的属性被宿主当注解删掉」导致严格校验的上游 400：
> 表现为同网关下 `qw2api/qwork-advanced` 恒 502、而 `qwork-auto` 正常。

### 🐛 修复

- **工具 schema 的属性名被误当注解删除（`qw2api/qwork-advanced` 恒 502 的真因）**：
  `core/protocol/claude_convert.go` 的 `CleanJSONSchema`（Anthropic 入口转换工具声明时
  剔掉 `$schema`/`title`/`examples` 等注解键）原按「**键名**等于这三个之一就丢弃」递归过滤，
  无法区分「schema 关键字 `title`」与「调用方恰好把属性命名为 `title`」——于是
  `properties.title` 被整段删掉，而兄弟节点 `required` 里的 `"title"` 原样保留，
  一个自洽的 schema 被改造成「`required` 引用了不存在属性」的**非法 schema**。
  严格校验的上游（实测 QwenWork `qwork-advanced` 后端）对此直接 400 拒掉整条请求，
  宽松后端（同厂商 `qwork-auto`）容忍 —— 故表面现象是「换个模型就好」，极易误判为上游限流。
  现改为区分「schema 关键字位置」与「**名字容器**位置」（`properties` / `patternProperties` /
  `$defs` / `definitions` / `dependentSchemas` / `dependencies`）：名字容器内的键一律保留、
  只清洗其值（值才是 schema），仅在关键字位置剔除注解键。注解 `title` 仍照旧剔除、
  `additionalProperties`/`format` 等约束键仍保留、仍返回副本不改入参。
  该函数同时服务 `vendors/custom/{proto_anthropic,proto_gemini,proto_responses}.go` 的出站声明，
  三处一并受益。

### 📝 说明

- 触发条件很窄但很致命：客户端工具集里只要有**任意一个**工具把 `title` 声明为
  `required` 属性（实测 ZCode 官方 browser-use 插件的 `mcp__node_repl__js`），
  该模型下所有带工具的请求全部失败；24 个工具里只有它命中，故看起来像随机故障。
- 同一网关的 `/v1/chat/completions` 路径**不做**这道清理（工具已是 OpenAI 形态、原样透传），
  所以只有 `/v1/messages`（Anthropic 入口）会中招 —— 与线上日志「121 条 `/v1/messages` 全挂、
  3 条 `/v1/chat/completions` 全好」逐条吻合。
- 验证：新增回归用例（把源码退回旧实现即失败）；真机 A/B 同一请求旧版 502 → 新版 200；
  完整真实载荷（24 工具 + 1397 字 system + 11504 字 user）新版 200 且正常返回 `tool_use`；
  流式（`stream=true`）SSE 事件序列完整、无 error 帧。
- 完整取证与遗留项见 `docs/issue-log/2026-10-15.md` 第 6、7 条；插件侧（另一仓库 qw2api-public）
  `server/failover.go` 会用 `errNoOutput` 覆盖真实上游错误并继续换号重试，建议同步改进。

## v1.7.6（2026-10-15，正式发布）

> 修复 opencode 免费档对话全部失败（403 FreeTierError）：按上游 2026-10-14 的新契约迁移到
> `/inference/v1`，并复刻 v2 客户端的身份头与工具指纹。

### 🐛 修复

- **opencode 免费档恢复可用（403 FreeTierError）**：上游 2026-10-14 把 keyless 免费推理从
  `/zen/v1/*` 迁到 `/inference/v1/*`——旧路径对免费档**任何**形态的请求一律回 403——同时收紧
  身份与请求体契约。本版按新契约对齐四处：① 端点迁到 `/inference/v1/chat/completions` 与
  `/inference/v1/responses`；② UA 改为官方 v2 形态 `opencode/<channel>/<version>/<client>`
  （发布线 channel 取 `prod`，低于 2.0.0 的探测值一律回落 2.0.29 兜底）；③ 身份头补齐四个同值
  会话头（`x-opencode-session` / `x-opencode-session-id` / `x-session-affinity` / `x-session-id`），
  并停止发送已被上游拒绝的 `x-opencode-request`；④ 免费档 body 门禁工具改为 `shell/glob/grep/read`
  并补上**真实参数 schema**（空 schema 的占位定义会被判为非官方客户端）与 `prompt_cache_key`。
  带 key 的 zen / go 通道请求形态保持不变。

### 📝 说明

- 本地实测三条路径全部 200：chat 非流式、chat 流式、responses（`muse-spark-1.3-contributor-free`）。
- 免费档 `tool_choice:"none"` 已被上游拒绝，纯聊天场景改为「不下发客户端工具、只留门禁工具」，
  占位说明只并入**已有** system / instructions，不新增消息（避免改变请求结构）。
- 残留：响应侧对注入工具调用的改名/过滤仍未做；完整取证见 `docs/issue-log/2026-10-15.md`。

## v1.7.5-beta.9（2026-10-14，测试预发布）

> 修复打包版插件卡片球形图标（面板入口）点击恒定失败（宿主代开浏览器依赖 PATH 解析 `cmd`）。

### 🐛 修复

- **插件面板入口恒定失败 + 提示语误导（打包版）**：`open_url.go` 用 `exec.Command("cmd",
  "/c", "start", …)` 调系统浏览器，有两个问题：① 按名字 exec 只查 PATH，宿主进程的 PATH
  不保证含 `%SystemRoot%\system32`，本机实测直接 `exec: "cmd": executable file not found in
  %PATH%` —— 插件卡片 🌐 点开必然失败；② URL 里的 `&` 被 cmd 当命令分隔符，
  `gateway/plugin/key/models` 参数会被整段截断。现改为 `shell32!ShellExecuteW`（API 调用，
  不做命令行拼接，也不依赖 PATH）；非 Windows 平台改为先 `LookPath` 再启动。
  前端 `openPluginPanel` 同时不再吞掉 core 返回的 `error`——此前只弹一个 URL，用户无从
  排查。回归测试 `core/manager/open_url_test.go` 覆盖：完整 URL 原样透传（含 `&`）、
  底层错误可透出、非 http/非回环/换行/query 裸引号被拒、特殊字符编码、方法校验。

## v1.7.5-beta.8（2026-10-13，测试预发布）

> 两项改动：① opencode 免费通道身份串前缀改为与官方客户端一致的时间戳编码；
> ② 完整移除 windsurf 厂商（含其账号池契约）。另修一处版本号漂移。

### 🐛 修复

- **opencode 身份串前缀补上时间语义**：上游自 opencode 1.19.0 起会把
  `x-opencode-session` / `x-opencode-request` 的 12 位十六进制前缀**解码**为标识符时间戳
  （会话 `~(ms*0x1000+counter)` 降序、请求 `ms*0x1000+counter` 升序，均取低 48 位）。
  本项目原实现用 `crypto/rand` 随机 hex 充当前缀 —— 只满足正则、不含时间语义，属与官方
  格式的确凿偏差。现改为真时间戳编码，并复刻官方「同毫秒自增计数器」（会话/请求各持一个）。
  已用官方 OpenCode CLI 1.18.14 的真实请求头交叉验证：官方同款前缀同样以 `ffe`/`001`
  结尾，编码逐位同构。
- **移除 windsurf 厂商**：整目录（含 `connect/` 子包）、自注册 blank import、内建厂商物化
  列表、`contract.PoolVendor` 契约、自定义源 id 冲突守卫一并删除，测试/配置/示例/文档同步
  清理，源码无功能性残留。老配置里若仍写 `windsurf`：告警日志 + 静默跳过 + 请求回落
  opencode，不 panic、不启动失败。
- **修 `src-tauri/tauri.conf.json` 版本号漂移**：此前停留在 `1.7.5-beta.6`，与本版对齐。

### ⚠️ 已知问题（不在本版修复范围）

- **opencode 免费通道 `403 FreeTierError` 未在本版根治**。2026-10-13 起上游对该通道加强了
  判定（报错文案同时换新）。本版已把请求身份串对齐官方格式，但当日实测该 403 依旧；同期
  **官方 OpenCode CLI 从同一网络也拿不到 200** → 判断为**上游侧**新增门禁/配额，非本仓库
  可解。排查与取证全过程见 `docs/issue-log/2026-10-13.md`。若你遇到 403，请先确认是否属
  同一上游问题，再回报。
- 未包含：客户端原生会话透传、`/responses` 工具名与孤儿 tool-call 加固。

## v1.7.5-beta.7（2026-10-07，测试预发布）

> 适配上游免费通道版本下限上调至 1.18.0，并将客户端版本改为可配置。

### 🐛 修复

- **免费模型全量 426 Upgrade Required**：上游把免费通道的最低客户端版本从 1.17.0 抬到
  1.18.0，报文「OpenCode 1.18.0 or newer is required to use the free tier」。
  根因不在本地校验而在兜底值——`versionDef` 原先直接等于 `minFreeTierVersion`，而版本探测
  走代理池出口访问 npm，失败即回落该值（日志里 session 初始化版本在 1.18.32 探测成功与
  1.17.0 回落兜底之间反复跳）。兜底值贴着下限，上游每抬一次下限就会在探测失败的窗口里集体
  426。上游只做「版本 ≥ 下限」的单向比较，实测 1.18.0 / 1.18.35 / 1.99.0 均 200、1.17.0 才
  426，故 `versionDef` 与下限解耦、独立取 1.99.0：探测成功时报真实版本，失败时报 1.99.0，
  两条路都在门禁之上，使探测失败不再是可用性单点
- **客户端版本支持配置**：新增 `providers[opencode].params.client_version`，配套
  `ConfigGet`/`ConfigSet` 接口与设置页「免费通道客户端版本」输入框。上游再抬下限改配置即可
  跟进，无需重编译；留空回到自动探测。格式校验限定 x.y.z 三段数字

## v1.7.5-beta.6（2026-09-21，测试预发布）

> 两项修复：流式 tool_calls 增量丢工具名（grok CLI 工具调用全失效）+ 插件启停状态跨进程竞态。

### 🐛 修复

- **流式 tool_calls 增量丢工具名（逐帧取值客户端工具调用全失效）**：OpenAI 流式约定同一
  工具调用只有首帧带 `id` / `type` / `function.name`，后续帧只有 `arguments` 增量，客户端
  应自行累加。但部分客户端（实测 grok CLI 1.0.34）逐帧取值、被空字符串覆盖，最终工具名
  为空报 `Tool not found`。现网关流式转发按请求持有状态、按 `index` 记住首帧头字段并在
  后续帧补齐（`normalizeToolCallDeltas`）；对正确累加的客户端无副作用。responses / claude
  两条流路径本就跨帧聚合，不受影响
- **插件启停状态被陈旧快照写回旧值（跨进程竞态）**：经管理 API 启用某插件后，状态文件可能在
  十几秒内被其它实例写回 `false`、插件被停（2026-09-21 现场：vibex；同一轮连续 toggle 6 次复现 1 次）。
  根因是跟随路径（`applyStateChanges`）用函数开头的快照值落盘，而 `Toggle` 落盘前会先 `killCurrent`
  （`taskkill` 可能耗时数秒），窗口内用户经另一进程改的新值被旧快照覆盖。现改为：跟随路径
  **预检 + 写时 CAS**（`updateStateFileCAS`），磁盘值 ≠ 期望值则放弃落盘；用户 toggle 路径不变
  （无条件生效）。写盘/跳过补 `id/enabled/pid` 日志。详见 `docs/PLUGIN-PROVIDERS.md` §4.4

## v1.7.5-beta.5（2026-09-19，测试预发布）

> 修复打包版（Tauri 壳）内插件面板入口点击无反应的问题；随版附插件功能建议清单（§11）
> 与通用契约冒烟测试脚本。

### 🐛 修复

- **打包版插件面板入口点击无反应（Tauri WebView 拦截 window.open）**：管理 UI 跑在
  Tauri WebView 内时，`window.open` 打开的跨源新窗口被静默拦截（dev 下前端经浏览器
  访问故仅打包版暴露）。现由 core 新增 `POST /api/admin/open-url`（登录鉴权域内）代为
  调用系统默认浏览器；仅允许 http/https 的 127.0.0.1/localhost/[::1] 回环地址，拒绝
  引号/尖括号/换行（防 cmd 参数逃逸）。前端打开插件面板统一走该端点，失败时兜底
  `window.open`（浏览器直访模式）

### 📝 文档与工具

- **docs/PLUGIN-PROVIDERS.md §11 插件功能建议清单**：提炼自 mmxproxy / skywork 两个
  参考实现——P1 强烈建议（内嵌面板三卡 / 面板入口声明 / provider.json 自管理 / 账号池 /
  网络管理 / stderr 纪律 / 契约冒烟测试）、P2 按需（对话调试 / 凭证自动恢复 / 号池守护 /
  用量统计 / 网络设置分离持久化 / 专属分组建议 / 上下文信息透出）、源码组织两条已验证
  路线（fork+同步器 vs 同仓库独立模块；单源码双模式已回退）
- **scripts/plugin-smoke-test.sh 通用契约冒烟测试**：模拟宿主拉起插件，验证就绪行
  （port/auth 回显/id 一致）、鉴权 401、端点可达、面板可达；已对 skywork 插件实测
  通过 7/0/0

## v1.7.5-beta.4（2026-09-19，测试预发布）

> 插件生态两件套：管理面板入口 + 模型元数据；外加一次误路由事故的根修与
> 插件功能建议清单（docs/PLUGIN-PROVIDERS.md §11）。

### ✨ 新增

- **插件卡片管理面板入口（球形图标）**：插件可用 `panel:"sidecar"`（面板挂插件子进程
  动态端口）或 `panel_port:N`（固定端口，0=禁用）声明自带控制面板；卡片渲染 🌐 图标，
  点击新窗口打开并把网关地址 / 实例密钥（打码）/ 暴露模型清单经查询参数带给面板；
  sidecar 模式点击时实时解析最新端点，规避子进程重启换端口导致的死链
- **插件模型上下文信息**：插件 `/v1/models` 可携带 `context_window` / `max_output_tokens`，
  经聚合目录透传——管理页插件卡片显示最大上下文、暴露弹层逐模型显示、对外 `/v1/models`
  输出 OpenRouter 风格 `context_length` 扩展字段（OpenAI 兼容客户端自动忽略未知字段）
- **插件功能建议清单（§11）与通用契约冒烟测试**：docs/PLUGIN-PROVIDERS.md 新增 §11
  （提炼自 mmxproxy / skywork 两个参考实现的 P1/P2 功能点与源码组织建议）；
  `scripts/plugin-smoke-test.sh` 模拟宿主拉起验证插件契约（就绪行 / 鉴权 / 端点 / 面板可达）

### 🐛 修复

- **带厂商前缀的模型不再误兜底默认厂商（误路由事故根修）**：插件停用/缺席期间，
  `skywork/*` 类请求此前会兜底落到 opencode 上游——产生误导性 401（Model not supported）
  并把 opencode 账号池误打入坏池。现改为：前缀命中已注册厂商 → 直连该厂商（目录本轮
  拉取失败 ≠ 厂商不可用）；前缀厂商未注册 → 返回明确 503；无前缀模型保持原兜底行为
- **插件模型清单拉取失败不再永久为空**：管理器就绪后拉取插件模型目录改为退避重试
  （0/5s/15s/30s + WARN 日志）——此前单次超时会导致面板「暴露模型」按钮永久禁用

### 📝 文档

- README 构建章节补充 core 重嵌入警告：重编 core 后需 touch Rust 源文件或 cargo clean，
  否则壳内仍是旧 core
## v1.7.5-beta.3（2026-09-18，测试预发布）

> 上游 opencode 免费通道再次加码：新增请求体级门禁（强制流式 + 工具名指纹），本版适配后免费模型恢复可用。

### 🐛 修复

- **opencode 免费模型再次 403 FreeTierError（请求体级门禁）**：上游自 2026-09-18 起在身份头之外新增两项
  请求体校验——① 上游请求体必须 `stream:true`（非流式即使其余全对也一律 403）；② `tools` 必须包含
  `bash` / `glob` / `grep` / `read` 四个名字（大小写敏感，schema 与描述不限）。本版对匿名免费通道
  自动补齐这四个占位工具（客户端已有同名工具保留不覆盖）、强制上游流式，并在网关内把上游 SSE 聚合回
  非流式 JSON（`chat.completion`，保留 content / reasoning / 工具调用 / usage）；客户端未提供工具的
  纯聊天额外下发 `tool_choice:"none"`，避免模型调用占位工具。chat 与 responses 两条上游路径同步生效，
  付费通道（zen/go 带 key）请求形态不变。真机复验：非流式下游与流式下游均 HTTP 200

## v1.7.5-beta.2（2026-09-17，测试预发布）

> 上游 opencode 免费通道新增服务端身份门禁，导致全部免费模型 403；本版适配后恢复可用。

### 🐛 修复

- **opencode 免费模型恢复可用（403 FreeTierError）**：上游自 2026-09-16/17 起对匿名免费通道
  （`Authorization: Bearer public`）增加两项服务端校验——① `x-opencode-session` 必须为官方身份格式
  `ses_` + 12 位十六进制 + 14 位 base62（共 30 字符）；② `User-Agent` 必须为 `opencode/<版本>` 且
  版本 ≥ 1.17.0（低于该版本返回 426 UpgradeRequired，无版本号或第三方 UA 返回 403 FreeTierError）。
  本版按官方规范生成会话与请求 ID（`x-opencode-request` 同为 `msg_` + 26 位身份串），并把版本探测
  兜底值提升到门禁下限之上（探测到偏低版本时按 1.17.0 上报）；chat 与 responses 两条上游路径同步生效。
  真机复验：`mimo-v2.5-free` 恢复 HTTP 200（修复前同场景 curl 实测 403）

## v1.7.5-beta.1（2026-09-15，beta）

> 插件式供应商体验增强：模型清单手动刷新。

### 🚀 新功能

- **插件式供应商「刷新模型」按钮**：「暴露模型」弹层头部新增刷新入口，点击后经插件子进程
  的标准 `/v1/models` 接口实时重拉上游（官网）最新模型清单，同步更新弹层列表、卡片模型数与
  聚合目录（网关 `/v1/models` 即时生效）；刷新失败保留旧清单仅提示错误，已勾选白名单自动与
  新清单取交集。新后端 API：`POST /api/admin/plugins/{id}/refresh-models`（鉴权同管理面）。
  插件侧零改动、零特化——对所有 OpenAI 兼容插件通用。

## v1.7.4（2026-09-09，正式发布）

> 由 v1.7.4-beta.1/2/3 验证后合入 main 的正式版：可观测性机制 + opencode 免费模型（muse-spark）完整可用。

### 🚀 新功能

- **opencode muse-spark 系列免费模型可用**：上游仅通过 OpenAI Responses 端点（`/zen/v1/responses`）提供
  该模型，此前网关固定走 chat/completions 恒 500。现按模型自动路由 responses 端点（付费 go 面走
  `/zen/go/v1/responses`），并在厂商内完成 chat ↔ responses 双向翻译（非流式 JSON + 流式 SSE），
  三种下游协议（OpenAI chat / Anthropic / Responses）统一可用
- **工具调用 / agent loop 闭环**：客户端 tools/tool_choice 透传到上游，历史 assistant tool_calls 与
  tool 结果映射为 Responses items；返回侧还原 `message.tool_calls`（非流）与流式 `function_call` 事件，
  模型从"只口头应答"变为真正可调用工具并基于结果续答
- **usage 明细透出**：muse 的推理 token 数以 `completion_tokens_details.reasoning_tokens` 透传，
  客户端可见"思考了多少"
- **可观测性机制**（beta 系列并入）：调用记录归因字段/路由结论/统一日志/分布式 Trace/诊断/失败现场打包/
  配置溯源/失败计数/复现重放/预内容静默超时

### 🐛 修复

- **muse-spark-1.3-contributor-free 恒 500**：chat/completions 端点上游不支持该模型（任何出口均 500/
  403），改走 responses 端点后正常
- **assistant 历史消息 400**：Responses 协议按角色限制 content part 类型，assistant 历史必须用
  `output_text`（误用 `input_text` 上游 400）
- **tool_choice 400**：muse 上游仅支持 `tool_choice:"auto"`，`none/required/指定函数` 归一化处理
  （none → 本轮不下发工具；required/指定函数 → 回退 auto 决策）
- **首字慢归因**：muse 为长思考模型（默认 effort=high，单次数百 reasoning token 后吐正文），
  思考段上游仅下发加密内容，属上游特性；外部 `reasoning_effort=low/medium/high` 已确认透传生效

### 🔧 内部/规范

- `vendors/opencode` 新增 responses 端点支持层（模型判定/端点选择/请求构造/JSON 与 SSE 翻译）
- Go 测试全绿；真机 e2e 验证：非流/流式/Anthropic 三协议 + 带工具 agent loop 闭环

## v1.7.4-beta.3（2026-09-05，测试预发布）

> 合入 `feat/debug-observability` 调试与可观测性机制（阶段1-8）。验证通过后再合入 main 打正式 `v1.7.4`。

### 🚀 新功能

- **调用记录可观测字段**：`CallRecord`/`CallLogRecord` 补 `tier`/`serving_port`/`route_verdict`；版本打印注入 branch/commit/built
- **路由结论判定**：`route_verdict` 字符串枚举（proxied / direct_by_design / direct_config_missing / direct_unexpected），在空节点兜底成「直连」前判定，日志可区分「设计直连」vs「配置丢失直连」；前端四类标签 + 按层分组统计
- **统一归因日志（阶段2）**：动态日志级别热切换（`-debug-subsystem` + `POST /api/admin/debug`）+ role/node/tier/provider/port/trace_id 归因字段
- **分布式 Trace（阶段3）**：`X-Trace-ID` 跨进程传播，网关/实例/探针子进程透传 `OPENCODE2API_TRACE`
- **诊断端点 + doctor（阶段4）**：`/api/diag` + `opencode2api doctor` 体检报告
- **失败现场打包（阶段5）**：关键失败自动落脱敏 postmortem bundle（trace_id/路由决策/配置快照），异步不阻塞主请求
- **配置溯源（阶段6）**：配置写入带 writer/时间戳/脱敏快照；`/api/config/history` + `/api/config/effective`（一致性 + 键级 diff）
- **失败原因计数器（阶段7）**：节点 × 原因（429/401/503/connect/timeout）二维计数 + `/api/admin/fail-stats` + 统计页卡片
- **复现重放（阶段8）**：`debug_replay` 子命令——从现场包生成脱敏 fixture 并重放（带同一 X-Trace-ID 便于日志对照）
- **预内容静默超时**：子代理/工具调用长思考场景（已连接未吐正文）默认 30s，避免误杀成 0 token 空回复

### 🔧 内部/规范

- `architecture.md` / `coding-standards.md` / `.opencode/agents` 修正错误技术栈污染（Go 1.22 纯标准库 + React 19 + Tauri 2 + Tailwind 4）
- `npm run build` / `go test` 通过；真机端到端（真实上游 503 / Rust 壳写者接线 / 端到端重放）待验证

## v1.7.4-beta.2（2026-09-02，测试预发布）

> 测试分支 `test/key-health-resume-fix`。验证通过后再合入 main 打正式 `v1.7.4`。

### 🚀 新功能

- **自定义源 401/403 失效恢复机制**：`key_403_cooldown`（秒）可配置——>0 时失效 key 冷却到期自动回池重试（默认 600s），不再「一次 403 永久禁用」；=0 保持旧行为。多 key 时仅失效 key 被标记，其余正常服务
- **手动「恢复全部 Key」**：列表卡片新增按钮，一键清除该源全部 key 运行态（禁用/限流冷却/403 冷却/熔断），无需等待冷却或编辑保存

### 🐛 修复

- **自定义源 403 后全 502**：单 key 源首次 403 被永久禁用 → 后续请求 `withKeys` 无可用 key 返回 `(nil,nil)` → 网关合成裸 502。改为冷却恢复后，冷却中请求透传明确错误「所有 key 均不可用（401/403 冷却或禁用中）」，不再裸 502 无原因
- **key 健康计数分类**：`KeyPoolStatus` 拆分 `auth_cooling`（401/403 冷却）与 `circuit_open`（连续失败熔断），不再与 429 限流冷却混计；UI 列表区分显示「限流冷却 / 403冷却 / 熔断 / 禁用」
- **health 探测 403 误伤**：后台探测把 403 与 404 同等对待（该 key 不提供探测模型/无权限），不再把订阅差异 key 误判为坏 key

## v1.7.4-beta.1（2026-09-02，测试预发布）

> 测试分支 `test/key-health-resume-fix`。验证通过后再合入 main 打正式 `v1.7.4`。

### 🚀 新功能

- **自定义源 key 健康优先策略**：`key_strategy: health`，后台探测 + 流失败计入健康；保存后热生效
- **key 连续失败熔断**：连续 3 次失败冷却 30s，`round_robin` / `failover` / `health` 各策略通用

### 🐛 修复

- **流续写双回复**：会话级 key 粘性，续写强制复用原 key，不再换 key 导致重复输出
- **health 策略校验与回显**：保存放行 `round_robin|failover|health`；面板不再把 health 强转成其他策略
- **usage 内 null 字段**：清洗后兼容严格客户端（Grok serde `u32` 解析）

## v1.7.3（2026-08-31）

### 🚀 新功能

- **测试拉取模型支持走本机系统代理**：自定义供应商「测试并获取模型」新增「走本机系统代理」开关（`use_local_proxy`，走 `http.ProxyFromEnvironment`），与「走节点池 via_proxy」区分；仅测试动作生效、不写入配置

### 🐛 修复

- **重启后 OpenCode 模型全部丢失（只剩 windsurf/自定义/插件模型）**：OpenCode 目录磁盘缓存（stale-while-revalidate）——重启后聚合器首次刷新即带上上一代 OpenCode 模型；`fetchOCVersion` 版本探测独立 5s 短超时 + 非 2xx 回退默认版本，不再被慢上游拖住；启动期目录刷新异步化（先监听后刷新），上游不可达不阻塞进程监听
- **多 key 自定义供应商「串」对话（key1 答一半、key2 不接续、输出重复）**：会话级 key 粘性 + 流式断点续写强制复用原 key（`PreferredKeyIdx` 经 Extra 透传），同一请求续写不再轮询换 key；调用日志增加 key 末位标识便于定位
- **多实例节点扎堆（10 实例只用 2-3 个）**：smart 路由每请求推进游标轮询健康节点（保留健康/坏池/熔断/超时切换，单节点退化恒命中该节点）；质量加权同档加随机抖动分散，显著分差仍优先高分

### 📌 说明

- 从 `feat/fix-startup-catalog-block` 分支摘取启动修复核心 4 类改动（磁盘缓存/版本超时/异步化/回写收窄），不整支合并
- 全程经独立测试（big-pickle test-engineer）/代码审查（big-pickle code-stylespector）验收通过，`go test -count=1 ./...` 13 包全绿、`-race` 干净、前端 `npm run build` 通过
- 记录于 `docs/issue-log/2026-08-31.md`

## v1.7.2（2026-08-29）

### 🐛 修复

- **实例池「15s 内未能监听」100% 启动失败（根因修复）**：自定义供应商上游直连不可达时，实例子进程冷启动会同步拉取模型目录（最长 60s）迟迟不监听端口，manager 15s 就绪等待必然超时。启动期目录刷新异步化（先监听后刷新），`/v1/models` 由既有冷启动防惊群路径 + 磁盘缓存兜底；停止/删除实例后重建不再全挂
- **插件状态文件多进程并发丢开关**：`.plugin-state.json` 写入改「写前重读合并 + 唯一临时文件 + rename 原子替换 + 有界重试」，读合并写段持锁串行化——主管理器与实例/网关子进程的开关不再互相覆写（撕裂文件曾致已停用插件被批量误拉起）
- **runtime 配置统一原子写**：实例/网关/自定义源补丁/auto 补丁四处裸写改原子写；子进程启动回写收窄为「文件健康时跳过」，杜绝启动竞态丢自定义源
- **插件孤儿周期回收**：实例被强杀后遗留的插件副本由扫描循环周期回收，不再无限期存活
- **自定义源「测试并获取模型」死循环**：取消「全部暴露」后可直接点测试拉清单（原前端校验误拦测试路径，保存路径拦截保持）
- **编辑已有白名单的源切「全部暴露」不生效**：保存时显式清空旧白名单（原「键缺失=保留」语义致选择被静默忽略）

### 📌 说明

- 修复分支 `feat/fix-startup-catalog-block`，全程经独立测试/审查/验收流水线，记录见 `docs/issue-log/2026-08-28.md`、`docs/issue-log/2026-08-29.md`

## v1.7.1（2026-08-28）

### 🚀 新功能

- **auto 模型白名单化**：自定义虚拟模型名、勾选参与、无候选明确报错
- **自定义供应商模型列表搜索框**：400+ 模型场景即时过滤，大小写不敏感

### 🐛 修复

- **多 key 模型目录取并集 + 按模型亲和路由 + 404 换 key 兜底**
- **聚合器按厂商保留 lastGood 目录**：消除新增自定义供应商后网关旧模型 502
- **自定义供应商保存/传播/重建/目录刷新补诊断日志**（502 排障）


## v1.6.0（2026-08-20）

### 🚀 新功能

- **插件式供应商（R 系列）**：把"供应商"做成即插即用插件——`providers/<id>/` 放一个侧车可执行文件 + `provider.json`，主进程自动发现、拉起、注册进聚合器（模型目录 / failover / 统计 / 日志全链路复用）
  - 侧车契约：`--provider-serve --port 0` 启动、stdout 就绪行（ready/need_config/fatal）、HTTP `GET /v1/models` + `POST /v1/chat/completions`（SSE 流）；支持任意语言实现
  - 「自定义模型」页双标签 UI：插件式供应商 tab（状态徽标/筛选/JSON 编辑/启停/删除二次确认）+ 原自定义供应商 tab
  - 插件模型可从主管理器、实例子进程、统一网关任一入口使用；启停开关跨进程全局一致生效（≤3s 跟随），关闭后所有入口即时不可用
  - 生命周期完善：反复启停杀净子进程（无端口残留）、启动自动回收强杀遗留孤儿、插件停用状态持久化（重启保持）

### 🔧 修复

- **链路质量探测黑盒 0 分（问题 1）**：探测改经实例 API 端口（带实例 key，标准 net/http），把「实例进程+鉴权+出口+上游」整条链纳入；失败原因透传到质量徽章悬停展示，不再是无从排查的 0 分
- **实例测试误报「无免费模型可测试」（问题 5）**：`httpRequest` 支持 `Transfer-Encoding: chunked` 响应解码（Go 服务端大响应走 chunked，裸 TCP 读入 chunk 元数据导致解析失败）
- **实例池「网关可用免费模型」/ auto 列表缺失自定义与插件模型（问题 6）**：去掉 `fetchGatewayModels` 对上游已过滤免费目录的二次 `isFreeModelID` 误杀
- **流式对话中途节点故障不切节点（问题 7）**：识别上游流中途 SSE `error` 事件（额度用尽/限流/5xx）→ 视为中断走续写 + 切节点；请求级错误（400 类）保持原样透传
- **自定义模型源「测试并获取模型」放开源 ID 校验（问题 3）**：测试仅需 base_url + key（后端 `_test` 占位），保存时仍强制 ID 合规
- **日志页统计口径互斥化（问题 2）**：失败/异常切换/成功三类不再重复计数

### 📌 说明

- 正式版安装包与便携包均不含任何第三方供应商插件（插件由用户自行放入 `providers/` 目录）

## v1.5.4（2026-08-19）

### 🚀 新功能

- **统一网关端口自定义**：实例池页「统一网关」卡片新增「自定义端口」入口，保存即热生效（`ApplyPort` 热重启，镜像密钥行为）；端口配置走 `env > config > 默认` 三源优先级，重启后不再被 env 固化旧值
- **deb 包自动注册 systemd 服务**：`.deb` 安装后自动注册并启用 `opencode2api` 服务（`systemctl status opencode2api` 查看），默认端口 60000、密钥 `sk-unified-local`，支持 `OPCODE2API_GATEWAY_KEY` env 注入；修改 `/etc/opencode2api/manager.env` 后需 `systemctl daemon-reload && systemctl restart` 才生效
- **Linux/Headless 增强**：`--headless` 无头模式支持（释放内嵌组件 → 拉起 core → 打印管理地址 → 退出自动清理）；Linux 平台二进制解析与可写目录回退（deb/NSIS 安装场景自动复制前端 dist）
- **管理鉴权默认关闭**：裸 core 不再要求 `-password`（默认空 = 不启用登录验证），需要时显式 `-password <密码>`
- **deb 安装完成输出醒目提示**：`postinst` 打印经理.env 路径、重启命令、状态/日志查询命令与管理 WebUI 地址

### 🔧 修复

- **实例池测试误报「无免费模型可测试」**：免费模型名单扩充 `hy3`、`nemotron-3.5-lightning`（上游新增）；`pickFreeModel` 加兜底——本系统 `/v1/models` 已只返回免费模型，data 非空时跳过 auto 虚拟模型取首个可测模型，硬编码名单再过期也不误报
- **网关自定义密码重启失效**：双 config 结构（`AppConfig` / `core/manager.Config`）共用 `config.json` 相互覆盖，改读-合并-写（`MergeConfigJSON`）保留对方字段
- **上游失败响应体透传入调用日志**：日志错误信息完整显示 `upstream status <码>: <原因> body=<上游响应体>`，不再只有 `upstream status 400: <nil>`
- **deb 维护脚本 CRLF 修复**：`.gitattributes` 强制 sh/service/env 文件 LF，修复 dpkg 无法执行 `preinst`（shebang 带 `\r`）的问题

### 🎨 UI/UX

- **七页标题/图标/布局统一**：统一 h1 字号与 teal 图标、去除页面宽度限制（全宽一致）
- **七页按钮尺寸统一至独享页基准**：工具条 `px-3 py-1.5 text-[13px]` / 行内 `px-2.5 py-1 text-[12px]` / 弹窗 `px-4 py-2 text-[13px]`
- **弹窗遮罩防误关**：含表单弹窗点击遮罩不再关闭（含统一网关端口弹窗），防填写中误触丢失输入
- **设置页精简**：移除代理出口区块与退出程序按钮，新增版本标识

### 📦 打包与文档

- CI 增加 `workflow_dispatch` 手动触发；`gitignore` 忽略 linux-out 构建产物与测试图片
- README 同步：deb systemd 服务说明、`apt install ./xxx.deb`、`manager.env` 修改后重启提示、config.json 统一网关端口/密钥说明

### 🙏 致谢

- 感谢 **FYHC1** 贡献 Linux/Headless 支持、deb systemd 部署、统一网关端口/密钥持久化与本版全部 PR（#12–#15），已完成代码审查并合入
- 感谢 **Sujinxin123** / **6Kmfi6HP** 的开源基础与历史贡献（统一网关、免费额度实测健康检查、Go 代理核心）
- 感谢所有反馈与测试的使用者

### 🚀 新功能

- **订阅分组命名增强**：分组名优先取订阅内容里的配置名（`# Profile:` 注释 / 顶层 `profile.name`），其次才按文件名 / URL 末段推导；新增订阅对话框支持手动指定分组名（固定后自动拉取不覆盖）

### 🔧 修复

- **节点扫描 sing-box 启动即崩**：hysteria2 带宽字段（up/down）改为数值 Mbps——字符串会被 sing-box 直接拒绝；vless reality 的 `utls` 移入 `tls` 子对象——原先放 outbound 顶层导致 unknown field 报错
- **探测提示文档化**：FAQ 新增「models 接口连通（无免费模型可测试）」的含义说明与改进方向
- **Linux `--headless -port` 未生效修复**：壳的健康检查/地址打印/窗口导航未对齐透传的 `-port`（core 实际监听指定端口，壳仍探测默认 40000）——现由 `override_port` 解析透传端口并贯穿三处调用点，Debian/Ubuntu 等 Linux 无头模式按实际端口就绪、打印与导航

### 🙏 致谢

- 感谢 **FYHC1** 贡献订阅分组命名与扫描 probe 修复（PR #10 / #11），已完成代码审查并合入

## v1.5.2（2026-08-18）

### 🔧 修复

- **调用日志「清空日志」修复**：运行中的实例/统一网关进程不再直写其日志文件，一律走 HTTP 清空——修复 Windows 下「文件被占用」导致清空失败

### 🧹 仓库整理

- 研发过程文档（MASTER-PLAN / REQ-\* / REVIEW-\* 等）移出仓库：本地保留、gitignore 忽略；仓库内文档聚焦产品契约（API / CONFIGURATION / ROUTING / CUSTOM-MODELS / DEPLOYMENT / FAQ 等）

## v1.5.1（2026-08-17）

### 🔧 重要修复

- **节点扫描（探测）修复**：探测子进程配置不再注入厂商 providers——修复此前所有节点扫描判定失败（可用 0 个）；节点可用性判定改为 `/v1/models` 返回 2xx 即可用（能连通上游就算可用，免费模型 chat 测试仅作额外验证）
- **统计页「重置统计」修复**：运行中实例/统一网关一律走 HTTP 复位，不再直写其统计文件——修复 Windows 下「文件被占用」导致无法重置；统一网关端口按环境槽位生效（env > config > 默认），dev/便携/web-dev 不再打错端口回退直写；实例/网关侧统计落盘增加占用重试与写盘串行化（旧快照不再复活已清零统计）；重置端点鉴权改为与其余管理端点一致的会话鉴权

## v1.5.0（2026-08-17）

### 🚀 新功能：auto 虚拟模型（智能选路，实例池设置弹层配置，默认关闭）

- 客户端只填 `model: "auto"`：网关按「用户权重 × 实测成功率」自动选模型，失败沿候选链无感降级（有界，最多切 3 个）
- 三种策略：均衡（平滑加权轮询，按权重分流额度）/ 速度优先（权重≥5 中选实测最快）/ 能力优先（按权重锁定，失败才降）
- 权重按模型粒度（0~10，0=永不参与，缺省 5，同模型跨实例同权重）；实例（节点）选择仍由 smart/failover 路由负责
- **上下文护栏三道防线**：请求侧保守 token 估算（中/英文自适应，图像不计入）；模型侧有效上限 = min(用户配置, 失败学习值, 保守默认 128k)；整条候选链按 est≤上限×0.9 过滤，全超限按最大上下文兜底
- 失败学习：上游报上下文类错误自动收紧该模型上限（填错真实值会被自动修正）
- 实测反馈滑窗（模型×实例，10 分钟）：auto 与非 auto 流量共同喂养，坏模型自动降权、恢复自动回升，冷启动不惩罚
- 每模型一行同处配置「权重 + 上下文上限」；保存即热生效（子进程 3s 热重载，无需重启）
- 调用日志新增 `auto_pick` 事件：记录选了谁、为什么、降级链是什么
- 三入口全支持：OpenAI Chat / Claude Messages / OpenAI Responses（含流式）

## v1.4.0（2026-08-16）

### 🚀 新功能：自定义模型源（新页「自定义模型」）

- 自带 API key 接入第三方模型供应商，四大协议全支持：OpenAI Chat Completions / Anthropic Messages / OpenAI Responses / Google Gemini
- 多 key 池：轮询 + 错误转移调度，429 自动冷却、401 自动禁用换 key
- 向实例/网关子进程热传播：/v1/models 不重启即生效
- 模型目录磁盘缓存：重启后首个请求即含自定义模型
- 编辑回填已存 key、白名单暴露、源活性探测
- 数据清理与自定义模型解耦，清空缓存不再误伤自定义源

### ⚡ 性能与路由

- 竞速整体预算 + 冷启动不竞速；自适应竞速（按压力动态调整副本数）
- 429 感知：降级单发 + 指数退避 + 可见报错
- 质量自愈分类型恢复：链路类自动自愈 / 账号类（401/402/429）永久禁用
- 上游代理出口配置：绕过本机出口 IP 风控
- 调用日志补齐 + 探活目标可配

### 🛡️ 稳定性（并发审计 27 项 + Code Review 33 项全数修复）

- 请求取消穿透下游、http.Client 复用、统计/日志写盘单写者
- 网关启动互斥、账号借出互斥、订阅每源独立调度
- 熔断半开计时、配置热重载原子化等边界修复

### 🎨 UI/UX

- 全局任务悬浮窗：右下角多任务栈，跨页常驻
- 实例池状态筛选、轮询间隔可配（0=关闭）、日志页分页、统计页迷你条形图
- 停止扫描交互重做（三态+进度）+ 扫描/停止并发配置面板
- 节点池轮询自杀 bug、订阅导入伪节点过滤（与 Clash 对齐）、删除订阅原子化清理

### 🔧 重要修复

- **安装器**：NSIS 保持 perMachine 全用户安装（安装路径与历史版本一致），并在安装后自动授予安装目录写权限——修复此前安装后「127.0.0.1 拒绝连接」的问题，无需先卸载旧版
- 面板请求空 body（清空/保存配置失效）、日志页空日志报错

### 📦 安装包

Windows（NSIS）/ Linux（deb、AppImage）/ macOS（dmg）

## v1.3.3（2026-08-13）

- 保留 Clash/订阅节点 ws Host 头，修复 CDN 节点 403（#8，致谢 383827453-max）
- README 更新（多端部署/订阅管理/性能模式/批量操作/构建流程）与效果图跟踪恢复

## v1.3.2（2026-08-13）

- T1 一键重启仅重启运行中的池成员；T2 实例池批量按钮纯勾选驱动；T3 订阅源列表管理（多条增删拉取+按分组释放进度）；T4 网关密钥设置后立即生效
- V1 订阅解析统一过滤公告/信息伪节点；V2 删除订阅前确认使用中实例数；V3 独享页批量释放；V4+V5 独享页链路质量列/探测开关；直连请求显示「直连」
- sing-box 下载增加重试与镜像兜底

## v1.3.1（2026-08-13）

- Go core 底座迁移收官：订阅/健康巡检/导出/日志过滤/节点删除/网关密钥/headless/前端全部迁移至 /api/admin HTTP
- 端口槽位表（40000/44100/48200/52300）+ 实例/sing-box 端口避让；统一网关端口 18080→40080
- Linux/macOS/Windows 三平台打包矩阵（deb/appimage/dmg/nsis）+ WebView2Loader.dll 纳入仓库
- 性能模式（链路探活/质量加权/熔断半开）、请求级竞速（P2b）、残留进程探测与一键清除
- UI：设置页卡片归位/折叠面板、路由模式分三行、退出二次确认、并发设置可配

## v1.3.0（2026-08-09）

### 🎉 特别致谢

- **感谢 [FYHC1](https://github.com/FYHC1)**：v1.3.0 的核心贡献者——完整实现了 **Linux / Headless 支持**（`serve` 子命令、systemd 服务、跨 WSL/Windows 构建）、**浏览器 WebUI**（桌面与 headless 共用 axum HTTP 层）、**前端嵌入 exe**（单文件自包含，无需 dist 伴行）、**订阅拉取与批量导入**、**健康巡检自动重启**、**报表导出**、**配置化**（网关端口/密钥、HTTP 端口）等一系列能力，是本版本 Linux/WebUI 架构的基石。
- **感谢 [Sujinxin123](https://github.com/Sujinxin123)**：v1.0.0「统一网关、免费额度实测健康检查、代理池健康检查、配置热更新、模型必填、同模型重试、批量并行启停」等核心能力均移植自该项目。
- **感谢 [6Kmfi6HP](https://github.com/6Kmfi6HP)**：Go 代理核心（OpenAI/Anthropic/Responses 协议转换）的开源贡献。
- 感谢所有贡献者与使用者的反馈与支持。

### 🚀 新功能（Linux / Headless）

- **Linux 桌面**：支持 .deb / AppImage 安装包
- **Headless 模式**：`opencode2api serve --port 19090` 纯浏览器管理，systemd 一键部署
- **WebUI**：桌面与 headless 共用本地 HTTP 服务（`127.0.0.1:19090`），浏览器可完整管理
- **前端嵌入 exe**：单文件自包含，无需磁盘 `dist/` 伴行
- **订阅拉取与批量导入**（Clash YAML / base64 / v2ray），支持后台自动拉取
- **健康巡检**：周期 TCP 探测 + 失败自动重启 + `health.json` 持久化

### 🚀 新功能（通用）

- **节点池重设计**：扫描结果弹窗一键「入实例池 / 设为独享」，自动去重
- **并行扫描提速**（默认 8 并发，可调）
- **日志分析**：时段分析、节点分析视图（纯 CSS 条形图）、按天筛选、一键清空
- **重置 Token 统计**（二次确认，可清除已删除节点历史）
- **报表导出**：日志 CSV / 实例 JSON / 统计 JSON
- **配置化**：`config.json` 支持网关端口/密钥（热生效）、HTTP 端口、订阅、巡检、日志过滤
- **自定义统一网关密钥**（校验 + 热生效 + 前端更换交互）

### 优化

- 架构重构：`AppCore` 纯逻辑核心，桌面 command 与 headless HTTP 完全同源
- 修复 release 版误加载 devUrl 导致 localhost 拒绝连接的问题
- 非 Windows 平台 autostart 修复

## v1.2.0（2026-08-08）

### 新增

- 节点池「扫描 → 入实例池/设为独享」弹窗一键操作，自动去重
- 并行扫描提速（默认 8 并发）
- 日志页分析视图：时段分析、节点分析（纯 CSS，轻量）
- 重置 Token 统计（二次确认，可清除已删除节点）
- 日志按天筛选、一键清空
- 独享/实例池测试结果行内徽章，批量测试并行执行

### 优化

- 节点池：组全选跳过已实例化、入池后自动清勾选、徽章区分实例池/独享、选中行高亮
- 凭据仅无凭据时显示；重置弹窗文案简化

### 修复

- 修复节点池入池后勾选态残留无法取消
- FAQ 补充 400 报错日志菜单显示；README 增补轻量化原则

## v1.1.0（2026-08-06）

### ✨ 智能路由（默认开启）

- **smart 默认路由模式**：在故障转移基础上叠加健康计数——节点故障自动计数，连续 3 次自动停用该节点并切换，正常轮次自动清零，全程无需手动干预
- **坏状态码自动切换**：遇到 401/402/429/503 自动切换下一个健康节点
- **流内超时自动续写**：首字等待超时（10s）或回复静默（5s）自动切换节点并断点续写，对话不中断；长任务不受全局超时限制

### 🆕 新增功能

- **全流程调用日志**：成功/失败/中断均完整记录，日志页可按天查看
- **清除数据**：设置页一键清理（运行数据 / 实例记录 / 全部重置，全量重置自动备份配置），解决环境残留异常
- **一键重启实例池**：全停 → 强制释放被占端口 → 全部重启 → 网关同步，端口占用一键解决
- **配置即时生效**：修改路由/超时等配置自动生效，无需手动重启

### 🐛 修复与优化

- **SSE 流式兼容性**：事件按标准空行分隔，修复 IDE 等严格客户端解析失败
- **token 统计修正**：流式响应只记录最终用量，不再逐 chunk 累加
- **退出彻底清理**：退出时自动停止统一网关与全部实例（含残留进程），端口不再后台常驻
- **日志页修复**：修复日志页无数据问题

## v1.0.2（2026-08-05）

### 🐛 Bug 修复

- **sing-box 生成配置修复**：生成配置不再包含非法 `transport {type:tcp}`，修复扫描时 sing-box 启动即退出的问题（FIX_LOG 3.1）（贡献：FYHC1）
- **统一网关 token 统计修复**：网关进程未设置工作目录导致 token 统计错位落盘应用 exe 目录，统计界面读不到网关流量；现已对齐到 `runtime/_unified-gateway/`（贡献：FYHC1）
- **统一网关按节点拆分 token 统计**：界面新增「调用节点明细」，按 SOCKS5 出口节点聚合显示各节点请求数与 token 用量；直连实例不再产生无效的 `node_stats.json`（贡献：FYHC1）

### 🙏 致谢

感谢 [FYHC1](https://github.com/FYHC1) 对本版本的两项 Bug 修复贡献（#2 sing-box 配置、#3 统一网关 token 统计）。



## v1.0.1（2026-08-04）

### 🐛 Bug 修复

- **实例池全部启动/停止卡顿**：改为复用 Rust 并行命令（batch_start 4 worker / batch_stop 8 worker），不再前端逐个串行等待
- **节点池重复添加**：批量添加按 node 去重，同一节点只允许例化一次（后端拒绝 + 前端过滤已添加节点）
- **实例池统计口径**：「池内 x / 共 y」中的「共 y」只统计池成员，不再混入独享实例



## v1.0.0（2026-08-04）

### 亮点

首个正式版：在 A 多实例管理的基础上，融合 B 的 7 项核心能力，形成「独享实例 + 统一实例池」双容器管理模型。

### 🆕 新增功能

- **统一网关**：实例池聚合入口 `127.0.0.1:40080`，failover / round_robin 两种路由模式，一键启停
- **免费额度实测健康检查**：启动即探测免费模型可用性（名称含 `-free` 或为 `big-pickle`）
- **配置热更新**：修改运行配置不重启进程、不打断进行中的 SSE 流
- **模型必填校验**：chat / claude / responses 缺 model 一律返回 400
- **同模型失败重试**：同一模型路由失败自动重试；代理池健康检查 + 坏代理自动冷却
- **批量并行启停**：多 worker 并行，批量操作大幅提速；节点扫描并行探测

### 🎨 界面与体验

- 三页边界清晰：**独享**（仅独享实例启停/测试/释放）/ **实例池**（池成员启停、一键测试、释放、网关管理）/ **节点池**（扫描 + 独享或进池批量添加）
- 搜索、状态筛选、一键测试、密钥一键复制（API 地址 + 密钥合并复制）
- 移除即释放：自动关闭实例并释放节点，无中间态

### 🛠 其他

- GitHub Actions 自动构建 Windows NSIS 安装包并发布 Release
- 完整合并交付文档（见 docs/ 与 .tokeny/plans/）

### 🙏 致谢

感谢 [Sujinxin123](https://github.com/Sujinxin123)——本版本「统一网关、免费额度实测健康检查、代理池健康检查、配置热更新、模型必填、同模型重试、批量并行启停」等核心能力均移植自该项目，是本次合并的基石。
