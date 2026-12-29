# 免费层引擎（opencode2api）接入说明

v2.0.0 起，OpenCode 免费层不再由本仓库自研网关实现，改由**外部独立进程**承担。
本文说明三进程拓扑、引擎的来源与许可证边界、安装/更新方式、运行目录与端口。

## 一、三进程拓扑

```
┌──────────────────────────┐        ┌─────────────────────────────┐
│ 管理面板 40000            │        │ 供应商服务 30080             │
│ opencode2api（Go 核心，   │◀──────▶│ 自定义源 + 插件供应商         │
│ 控制面：配置/密钥/统计）    │  HTTP  │ （core/manager 内置子服务）    │
└───────────┬──────────────┘        └─────────────────────────────┘
            │ 生成 config.json / 启停 / 健康检查（仅进程管理）
            ▼
┌──────────────────────────┐
│ 免费层引擎 40080           │  opencode2api（外部 GPL-3.0 程序）
│ OpenCode 免费池 + WARP 出口 │  对外提供 OpenAI 兼容 /v1
└──────────────────────────┘
```

- **40000** 管理面板：只做控制面（读写配置、启停引擎、看状态与用量），不代理任何模型请求。
- **40080** 免费层引擎：真正的 OpenCode 免费层网关（WARP 出口、轮换、限流冷却）。
- **30080** 供应商服务：自定义源与插件供应商的统一入口，与免费层互不影响。

## 二、为什么引擎是独立进程（GPL 隔离）

**固定来源**：引擎构建自仓库内快照
`third_party/opencode2api-win/src/opencode2api-win-1a208ac.tar.gz`
（SHA256 `e675f4b68667dbc274984d7d70baf873b4cb44f42eb389c2ef933eb343fa362c`，
对应提交 `1a208acbda4346e9492a6ad5266a46b70b21642f`，标签 `v1.5.1-win.1`），
再按显式顺序应用 `third_party/opencode2api-win/patches/` 下的 `01`–`10` 补丁。
上游血缘为 `jasonxu114514/opencode2api`（GPL-3.0）；历史分叉
`wbi35772/opencode2api-win` 自 2026-11-25 起再次 404，仓库名与产物名
`opencode2api-win` 保留，避免破坏脚本与打包路径。

血脉祖先 `6Kmfi6HP/opencode2api`（v0.11 前后）**不是**本项目的运行时上游：
其许可证为 All rights reserved（明确未授予复制/修改/分发/使用），且配置与
`/healthz` 契约与本项目托管层不兼容。详见仓库根 README「引擎血统与上游」。

本项目**不链接、不内联**引擎源码；构建时只对独立解包副本应用仓库登记的
补丁并编译为独立进程。管理器对引擎做三件事——按配置写出 `config.json`、以子进程
方式 `exec`（参数 `-config <路径>`）、通过 127.0.0.1 的 HTTP 做健康检查与统计
（2026-12-24 起另有第四件：在公开端口挂统一脱敏透明反代 `redaction.NewProxy`，
引擎改监听内部端口 = 公开+1，见 [issue-log/2026-12-24.md](issue-log/2026-12-24.md) #3；
这仍是进程间 HTTP，不改变 GPL 聚合关系）。
这属于 GPL-3.0 下的**聚合分发（mere aggregation）/ 使用独立程序**，管理面板
自身许可证不受传染；作为对价，发行包必须随附 `third_party/opencode2api-win/`
（`LICENSE` + `SOURCE.txt` + `README.md` + 与二进制同源的源码包）。
详见该目录内声明。

## 三、运行目录

引擎工作目录 = 数据目录下 `runtime/free-tier/`：

| 平台 | 路径 |
|------|------|
| Windows | `%APPDATA%\opencode2api-manager\runtime\free-tier\` |
| Linux | `~/.config/opencode2api-manager/runtime/free-tier/` |
| 便携测试包 | `%APPDATA%\opencode2api-manager-test\runtime\free-tier\` |

该目录内容：`config.json`（由面板生成，引擎以 `DisallowUnknownFields` 严格解析）、
引擎自写的状态文件（模型目录、轮换、可用性），以及 `stdout.log` / `stderr.log`。
可执行文件由 Rust 壳释放到 **exe 同级 `bin/opencode2api-win[.exe]`**，找不到时
免费层不可用（面板会提示，不影响其他功能）。

## 四、安装 / 更新 / 验证 / 回滚

本地构建（Windows；需要 Git for Windows、Go ≥ 1.24、GNU tar）：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\fetch-free-tier-engine.ps1
# 也可显式指定绝对输出路径（脚本会按绝对路径处理，不再拼到仓库根下）：
powershell -ExecutionPolicy Bypass -File scripts\fetch-free-tier-engine.ps1 -OutBin C:\tmp\opencode2api-win.exe
```

脚本校验快照 SHA256、严格按 `01`–`10` 顺序检查/应用/反向检查补丁、校验源码
标记，再以 `CGO_ENABLED=0`、`GOWORK=off`、`GOTOOLCHAIN=local`、`GOFLAGS=""`
构建并安装到 `bin\opencode2api-win.exe`；构建后用 `go version -m` 核对
`CGO_ENABLED=0` 与目标 `GOOS/GOARCH`，并打印源码基线（commit + snapshot
SHA256）、补丁清单、工具链版本与 buildinfo。任何补丁缺失、未登记或断言失败
都会直接失败，不会产出未打补丁/少补丁的二进制；`-SkipClone` 复用已解包工作树
时也要求完成态标记通过。

随后 `cargo build`（`build.rs` 检测到文件才注册 cfg `embed_free_tier_engine`，
缺失时只给 warning，不会编译失败）。便携打包 `scripts\prepare-portable.ps1`
会在缺失时自动调用上面的脚本。`embed.rs` 释放二进制时按**完整内容**比较，
同长度的不同构建也会覆盖旧文件，不依赖抽样哈希。

CI（`.github/workflows/build-release.yml`）对四个目标交叉构建：
`windows/amd64`、`linux/amd64`、`darwin/arm64`、`darwin/amd64`。流程与本地一致：
校验快照 SHA256 → 显式 `01`..`10` 严格应用与反向检查 → 源码断言 → 在宿主平台
运行引擎 `go test -count=1 ./...` → 交叉编译并核对 buildinfo → 从同一棵
`engine-src` 导出 `opencode2api-win-source.tar.gz`，`COMMIT.txt` 记录快照/源码包/
补丁/二进制 SHA256、工具链、目标与 buildinfo，随 Release 一起分发。

本地验证命令（仓库根）：

```bash
go build ./...
go vet ./...
go test ./...
# 引擎测试（对已解包并打完补丁的源码树）
(cd third_party/opencode2api-win/worktree && GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -count=1 ./...)
```

以上是仓库与引擎构建/测试命令；**不要**用测试或脚本启动/重启生产服务，也不要
执行真实外部模型推理。前端交互改动另跑 `npm run build`，Tauri/嵌入改动由主代理
重新 `cargo build` 并做真机验收。

**版本可追溯**：以脚本/CI 输出和 `COMMIT.txt` 为准，至少记录 `go version`、
`go version -m <binary>`、`CGO_ENABLED=0`、目标 `GOOS/GOARCH`、源码基线
`1a208ac…`、快照 SHA256、全部补丁名与各自 SHA256、产物 SHA256。换基线/补丁时
同步改 `SOURCE.txt`、脚本 `-Commit`/`$PinnedCommit`、快照文件与 `$PatchNames`、
workflow 的显式补丁列表和文档，缺一不可。

**现网版本记录（2026-12-23 主代理核验）**：某机 40080 实际安装引擎的
`go version -m` 为 `go1.24.13`、模块
`opencode2api v0.0.0-20261203080121-0082939cbd39+dirty`、
`vcs.revision=0082939cbd399d38ca1c7fbfca371d0a9c62bd9d`（`modified=true`）、
`CGO_ENABLED=0`；二进制 SHA256 为
`99A59CB257E4E4AA4F3EBFE81EE4E75FDF34A803873EC394FFB0CFA45D7A1965`。
它**不是**本仓库 `1a208ac` + `01`..`10` 的候选构建，不能宣称与候选等价；
候选上线前必须完成配置/协议兼容验收（尤其 `DisallowUnknownFields` 字段集、
`/healthz` 与代理/注册行为）并准备好回滚，不得直接覆盖。

**回滚**：上线前先记录当前 `bin/opencode2api-win[.exe]` 的 SHA256、`go version -m`
与对应发行版本/源码包，并保留上一版二进制与 `COMMIT.txt`/源码包；如需回滚，
停止管理器与引擎服务后恢复上一版二进制（连同其对应内嵌构建），重新打包并核对
SHA256/buildinfo，再启动验证 `/healthz` 与配置可被旧引擎接受。不要混用旧二进制
与新补丁配置，也不要用未验收候选覆盖现网版本。

## 五、WARP 与出口代理

不手改 `config.json`（面板会覆盖）。全部在 WebUI **「OpenCode 免费层」页**配置：
- **WARP 出口池**：开关、池大小（默认 2）、指定出口 IPv6；每个出口一个独立公网 IPv6，
  被限流后自动冷却替换。
- **出口代理**：多行，每行一个（默认 `direct`）；关闭 WARP 时免费通道回落到该列表。
保存后面板重写配置并重启引擎生效。

### 三态出口阶梯与 Clash 接管（2026-12-23）

> 改造参考了哪个项目、吸收/拒绝了哪些行为、版权与许可边界：
> 见 [CLASH-REG-TAKEOVER.md](CLASH-REG-TAKEOVER.md)。

免费层出口按三档阶梯走，全部在「OpenCode」页配置，无需手改 `config.json`：

| 档位 | 触发条件 | 引擎配置 | 行为 |
|------|---------|---------|------|
| **直连起步** | 未 Clash 接管（默认） | `warp.enabled=false`、`proxies=["direct"]` | 匿名流量直接用本机公网 IP；无 90s 首注册等待，开箱即用。家宽额度按本机 IP 记账，耗尽需等上游恢复 |
| **WARP 优先** | 已 Clash 接管 | `warp.enabled=true` + 注册源=接管节点 | 每出口一个独立 /64，额度轮换、烧穿自动补新 |
| **直连兜底** | WARP 池全冷却（既有） | 引擎匿名游标 + `auto_fallback` | 自动回落本机 IP，不断服，出口恢复后再上 WARP |

判定单一来源：`warpModeOn = clash_reg_enabled && engine_warp_enabled`。`buildEngineConfigBytes`
未接管时强制写出直连配置，**忽略**用户配的 `engine_proxies`（防止误把家宽之外的代理当免费出口）。

**Clash 接管**（管理面 `/api/admin/clash-reg/*`，见 [API.md](API.md)）：用 Clash 外部控制 API
把订阅节点接管为 WARP 注册源，全程只读、不切换用户业务分组。

- 节点服务器地址来源：mihomo `/proxies` 出于安全**不返回 server/IP**，故接管需订阅原文补全；
  实现按「粘贴内容 → Clash Verge 本机 profile 自动发现 → 订阅缓存」回退
  （`clashreg.go:grabClashSubscription` / `findVergeProfileContent`，读
  `%APPDATA%\io.github.clash-verge-rev.clash-verge-rev\profiles\<current>.yaml`）。
- 选源过滤：默认剔除 Cloudflare 段（CF 出口对 WARP 注册无效）、要求 UDP、按实测延迟排序去重。
- 巡查：每 ~5 分钟评估各槽位节点延迟/存活，劣化者换下一名真水源，**只热重载 mihomo、不重启引擎**。
- 停用接管（`clash_reg_enabled=false`）后引擎异步重启回直连；未接管时 `retry-warp` 返回 409 并引导。
- 安全：外部控制地址仅允许本机/局域网（防 SSRF）；`clash_auth_token` 只写不读，任何接口回 `******`。

---

### 通道：v2.0.9 起只有匿名（WARP / 代理出口）

> **v2.0.9 变更**：免费层移除了 `engine_zen_keys` / `engine_go_keys`，不再有 key 兜底。
> 匿名通道是唯一通道，引擎配置里 `anonymous` 恒为 `true`。
> 代价：匿名连续失败 6 次触发熔断（1h 起，逐次翻倍至 24h）期间，请求会**直接失败**。
> 依据：额度按 (session, egress /64, project) 记账，换 key 并不能再生额度
> （见 [FREE-TIER-QUOTA-MODEL.md](FREE-TIER-QUOTA-MODEL.md)）。
> 出口池配置已移到管理面板「设置 → 免费层出口池（WARP）」。

以下为 v2.0.9 之前的历史语义，保留备查。

面板「通道顺序」有两种档位（对应管理面配置 `engine_channel_order`）：

| 档位 | 引擎 `anonymous` | 实际顺序 |
|------|------------------|---------|
| **WARP 优先**（默认） | 恒为 `true` | 请求先走**匿名通道**（WARP 出口）→ 不通才按 `KeyTiers` 顺序打 key |
| 密钥优先 | 仅当无 key 时为 `true` | 只用 key（v2.1 之前的行为），保留作回退档 |

引擎侧的依据（上游快照 `1a208ac` + 本仓库补丁，见 `SOURCE.txt`）：

- 路由只有 `anonymous=true` 才建匿名路由，否则直接建密钥路由
  （`internal/models/catalog.go:282-291`）—— 所以「配了 key 又关掉 anonymous」
  会让 WARP 出口完全不参与请求。
- 匿名路由先走 `doAnonymousUpstream`（WARP 出口），失败后
  `entering preferred key tiers` 再打 key（`internal/gateway/upstream.go:232-257`）。
  **开 anonymous 不会让 key 白费**，只是把 key 排到 WARP 之后。

WARP 优先时另有一层保护：管理器在引擎 `models.anonymous_backoff` 写入熔断参数
（连续失败 6 次 → 暂停匿名通道 1 小时，逐次翻倍，上限 24 小时）。缺了它，
WARP 不可用时每条请求都要先陪跑一次失败的匿名尝试才落到 key。
上限取 24h 是为了 **≥ 引擎出口黑名单的 24h 冷却期**：熔断若比出口冷却短，
熔断解除时出口还没解冻，引擎会再次陪跑匿名尝试并把整池出口烧掉。

> 注意：熔断是引擎的**进程内**状态，重启即归零；刚重启完、失败次数没累计到
> 阈值时，前几条请求仍会先陪跑一次失败的匿名尝试。

> 注意：**WARP 池可用时，免费模型的 key 请求本身也走 WARP 出口**
> （`internal/gateway/warp.go:38`）。所以 WARP 优先真正省下的是 **key 的额度** ——
> key 只在 WARP 通道全挂时才被消耗。

### 出口冷却账本（为什么 WARP 起不来）

引擎把被上游拒绝的公网出口写进冷却账本，落盘在
`<runtime>/free-tier/config.json.warp-state.json`（引擎路径规则 = `configPath + ".warp-state.json"`）。

补丁 09 起的行为（旧版为固定 24h 且命中即丢弃）：

- 冷却条目命中时先做带节流的 precheck 重验：`2xx` 立即清除冷却并接纳；429 保持/刷新短冷却；不确定错误保持冷却。人工封禁（`manual`）不自动重验。
- 配额冷却默认 **5m**，由 `warp.quota_cooldown_seconds` 覆盖；`Retry-After` 仅延长**当前 `/64` 的冷却**，且封顶 **10m**（`maxQuotaRetryAfter`），不会暂停全局注册或 5 分钟重验扫描。
- 后台定时重验扫描：每 `warp.recheck_seconds`（0/缺省=300，即 5 分钟）检查一次；**无冷却条目直接跳过**，有则最多做 `min(冷却数, 8)` 次串行注册+严格 precheck 重验冷却 `/64`（引擎只持久化前缀，不保存设备凭据，无法强制 Cloudflare 返回某个指定 `/64`，只能对抽到的冷却前缀验证）。2xx 立即清除冷却并尝试放回池子，429 保持/刷新短冷却；同时保留注册命中冷却条目时的按需重验。
- `FreeUsageLimitError` 首次 429 仅标记可疑、不立即把出口烧进冷却；同一出口二次仍 429 才按配额短冷却。
- 补丁 10 起：precheck 透传 `Retry-After` 到 `QuotaSpentError`，只影响该 `/64` 的冷却时长（上限 10m）；v2.2.3 曾把它扩大为全局暂停（写 `quota_paused_until`、冻结 5 分钟扫描与补池），但因 precheck 的 429 并不等于匿名链路整体被封，v2.2.4 已撤销该全局暂停，旧账本里的 `quota_paused_until` 字段会被忽略。
- WARP 启用但初始化失败（`g.warp == nil`，后台 `retryWARP` 重试中）时 `/healthz` 仍返回 **200 ok**，并在 `warp` 中带 `status:"unavailable", state:"unavailable", active:0, size:<pool_size>, last_error:"..."`；匿名直连/代理链路仍可对话，WARP 池状态不再让整个引擎报 degraded。

面板「WARP 出口池」卡里的**「重置出口冷却」**按钮会删掉这份账本。语义边界：

- **只清本地出口账本，不影响上游账号额度。** 免费额度是服务端按账号/session 记账的，
  重启引擎、换出口、换 key 都重置不了它。
- 清完必须**重启引擎**才会重新注册出口（引擎只在启动时读该文件）。
- 补丁 09 后正常无需手动清账本：引擎启动/补池时会对冷却条目做重验，上游恢复即可自动放行。

> **为什么"换 IP / 换出口"重置不了额度、以及哪些维度理论上是可再生的**：
> 见 [FREE-TIER-QUOTA-MODEL.md](FREE-TIER-QUOTA-MODEL.md)（额度记账维度与
> 「模拟无限」的理论边界）。核心结论：当前上游按 **(session, egress)** 二元组
> 记账，不是纯按 IP；引擎在 429 时先转 session 身份、再转出口。

## 六、端口

| 进程 | 默认端口 | 覆盖方式 |
|------|---------|---------|
| 管理面板 | 40000 | 环境变量 `OPCODE2API_MANAGER_PORT` |
| 免费层引擎 | 40080 | 环境变量 `OPCODE2API_GATEWAY_PORT`，或面板配置网关端口 |
| 供应商服务 | 30080 | 环境变量 `OPCODE2API_PROVIDER_PORT` |

便携测试包走独立槽位（面板 48200、引擎 48280），与正式环境互不干扰。
三者只监听 `127.0.0.1`，不要暴露到公网；调用密钥由面板下发，引擎侧不落 git。

## 七、排障

| 现象 | 先看 |
|------|------|
| 面板显示「引擎二进制不存在」 | `bin/opencode2api-win[.exe]` 是否随包释放；缺失则跑一次面板（或 `fetch-free-tier-engine.ps1` 后重新构建） |
| 启动后 40080 不监听 | `runtime/free-tier/stderr.log`；端口被占用时改 `OPCODE2API_GATEWAY_PORT` |
| 保存配置后不生效 | 配置只在引擎重启后加载，用面板的「重启引擎」 |
| 免费层大面积 429 / 冷却中 | 看 `warp_cooling` 与出口池大小；必要时增加 WARP 出口或切换代理列表 |
| 面板显示 WARP 优先，但出口一个都起不来 | 看 `runtime/free-tier/config.json.warp-state.json`：里面压着 24h 黑名单，新出口全被判「已在冷却」。用面板「重置出口冷却」清掉后**重启引擎** |
| `/healthz` 里没有 `warp` 字段 | 引擎跑在无 WARP 模式（`g.warp == nil`）：WARP 池没起来。查 `runtime/free-tier/stdout.log` 的 `warp_startup_fallback` / `warp_retry_failed` |
| 配了 key 仍 429 | key 不是万能：免费额度按账号/session 记账，匿名通道同样受限。key 是兜底不是保证。原理见 [FREE-TIER-QUOTA-MODEL.md](FREE-TIER-QUOTA-MODEL.md) |
| 换了很多出口/节点仍 429 | 额度按 **(session, egress)** 二元组记账：会话烧干后换新出口照样 429，引擎会先转 session 身份再淘汰出口。见 [FREE-TIER-QUOTA-MODEL.md](FREE-TIER-QUOTA-MODEL.md) |
| 构建只有 warning `bin/… not found` | 正常：`build.rs` 不注册 `embed_free_tier_engine`，`FREE_TIER_ENGINE = None`，面板其余功能不受影响 |

引擎状态字段（面板/OpenCode 免费层页读取）：`state` / `running` / `healthy` / `pid` /
`version` / `model_total` / `warp_status` / `warp_active` / `warp_cooling` / `bin_path` / `bin_exists`。

三态与 08 生命周期新增字段（旧引擎/旧后端无值时面板退回粗粒度显示，不报错）：
`egress_mode`（`warp`/`direct`）、`direct_egress_ip`（直连模式本机出口）、
`warp_state`（`ready`/`recovering`/`cooling`/`unavailable`）、`warp_refilling` /
`warp_pending_replacements` / `warp_refill_paused`（补池单飞/待替换/退避暂停）。
面板用 `warpPoolPhase` 归一成一个相位徽章（补池中/退避中/恢复中/就绪/池空）。

