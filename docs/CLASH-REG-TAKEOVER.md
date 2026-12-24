# Clash 接管 WARP 注册源 — 来源、取舍与边界

> 2026-12-23 实施（提交 `e263217`…`afe010b`，已并入 main）。
> 行为规格见 [FREE-TIER-ENGINE.md](FREE-TIER-ENGINE.md) §五「三态出口阶梯与 Clash 接管」；
> 接口见 [API.md](API.md)「Clash 接管 WARP 注册源」。本文回答的是另一类问题：
> **这套东西参考了谁、吸收了哪些、为什么故意不全抄、版权边界在哪。**

## 一、参考项目

| 项 | 值 |
|---|---|
| 仓库 | `github.com/2061969365/warp-pool-docker`（Docker 镜像 `ghcr.io/2061969365/warp-pool-docker`） |
| 角色 | 同期运行在本机的对照服务（WSL 容器，监听 18080），用于观察「更清晰的池管理心智」 |
| 架构 | Node 控制器 + wgcf（注册）+ wireproxy（用户态 WireGuard 代理×N）+ opencode2api 引擎（v1.5.2-o2a.1，`warp.enabled=false`，只配 N 个 loopback HTTP 代理） |
| 许可证 | **无 LICENSE 文件**（GitHub license API 返回 404；README 未声明）→ 默认「保留所有权利」 |

**关键约束：因参考仓库无许可证，本实现没有复制其任何代码。**
吸收的是其**行为规格**（思想/状态模型/面板信息密度）——接口字段语义、状态命名、
故障处理思路——全部以 Go 在本仓库独立实现（08 补丁 + `clashreg.go`）。
行为规格不受版权保护；代码移植在未获授权前不允许，也不必要（下述缺陷反而不该移植）。

## 二、吸收了什么（对照参考仓库的强项）

| 参考仓库的行为 | 我们的落地 |
|---|---|
| 池成员状态集中呈现：`warp_pool active/ready/burned` 一行读懂 | 08 在 `/healthz.warp` 暴露 `state / refilling / pending_replacements / refill_paused`；面板归一为相位徽章（`warpPoolPhase`） |
| 补池单飞：同一时刻只有一个注册流程（startPoolReplenisher 由标志守卫） | `Pool.refill` 的 `refilling` 单飞 + 统一 `refillPaused` 窗口（修复了原 Go 版「替换注册绕过补池退避、多替换并发抢注册」的缺陷，这正是 12-22 重复 /64 风暴的病根） |
| 重复 /64 有界退避：连续重复后暂停一段时间（其 dupPaused） | `errDuplicateEgress` 计数退避（5s 起、×2ⁿ、上限 5min），并硬拒绝重收 24h 账本内的块 |
| 注册身份限速应对：注册失败按服务端窗口等待 | 尊重 Retry-After / 1015 pause；`pickRegistrar` 跳过冷却中的注册源，全忙取最早释放 |
| 池状态落盘、重启可恢复 | 复用既有 `warp-state.json` 冷却账本 + 08 保证退役/关闭不泄漏（pending 出口在 Close 时全部 retire） |
| 面板只有一个状态页 | OpenCode 页精简为「状态总览 + 接入信息 + 可用模型」三块，其余区块按用户拍板移除 |

## 三、故意没抄什么（审计出的参考仓库缺陷）

1. **429 处理误伤 + 全引擎重启**：其 `noteObserved429` 把所有在线隧道的 /64
   一并记录，而 `rotate()` 只换 0 号隧道，随后重启整个 engine——每次轮换中断
   全部在途请求（含流式）。我们：按**实际失败出口**逐个惩罚替换，其余出口不动，
   引擎不重启。
2. **去重是软的**：激活最多试 2 次后仍可能接受重复前缀 / 缺 IPv6 的 slot，
   且不查 ready 队列；重复 /64 记忆 TTL 仅 30 分钟（内存 Map，重启清零）。
   这造成它 `burned=32`（47h 烧穿 32 身份）的快进快出。我们：24h 持久账本 + 硬拒绝。
3. **状态不持久**：ready 队列与主要计数仅在内存，无启动恢复。我们：复用既有
   账本机制，重启延续。
4. **文档与实现不符**：README 宣称的 `ROTATE_429_THRESHOLD` /
   `ROTATE_INTERVAL_SEC` 在可见代码中未被读取，实际生效的是另一组变量。
5. **`/v1` 入口无鉴权**：管理面有 token，但数据面匿名裸奔（公开部署即裸奔服务）。
   我们保留 server_keys 鉴权（实测无密钥 401）。
6. **注册不设源多样性**：固定出口注册，靠丢弃重复兜底。我们把「注册源轮换」
   （registration_proxies，01 补丁）升级为 Clash 接管供给真水源。

> 重要澄清（额度模型）：两边打的是**同一个上游、同一套按 /64 记账的免费额度**。
> 「无限注册」≠「无限额度」：受 Cloudflare 1015 注册限速、同源注册 /64 重复、
> 上游按段记账三重约束。开第二套池不产生新额度，只会加倍消耗注册窗口。
> 详见 [FREE-TIER-QUOTA-MODEL.md](FREE-TIER-QUOTA-MODEL.md)。

## 四、三态阶梯为何不是照抄参考仓库

参考仓库是**二元**的（总是 WARP 池）。本实现按用户决定做成三态：
未接管=直连起步（本机 IP，开箱即用，对应「不注册账号也能用」的直觉）→
接管后=WARP 优先 → 池空时=引擎内 direct 游标兜底。直连起步与自动兜底
均为本仓库既有能力（06 fallback-last、warp_fallback 观测）的组合复用，
非参考仓库行为。

## 五、GPL 边界（为何改引擎源码仍然合规）

被改造的引擎是 `opencode2api-win`（GPL-3.0，上游 `jasonxu114514/opencode2api`）。
08-pool-lifecycle.patch 是 GPL 衍生的引擎修改，义务在**分发时**：随发行包附
完整对应源码。CI 已从「快照 + 01–08 应用后的同一棵树」导出源码包并写
COMMIT.txt（见 [third_party/opencode2api-win/SOURCE.txt](../third_party/opencode2api-win/SOURCE.txt)）；
管理器/面板与引擎仍是独立进程 + HTTP（mere aggregation），面板自身许可不受传染。
自用无义务；**不要绕过 `fetch-free-tier-engine.ps1` / CI 手工造引擎二进制**，
否则源码包与二进制不一致即违约。

## 六、与隐私脱敏改造的关系（2026-12-24 并存说明）

12-24 另一线改造把 40080 公开端口改为管理器透明反代（`core/redaction/proxy.go`
+ `core/manager/freetier_proxy.go`），外部引擎挪到内部端口（公开+1）。
两者正交：脱敏决定「请求内容出去前遮什么」，Clash 接管决定「请求从哪个出口 IP 走」。
脱敏反代在公开端口 → 对直连/ WARP 两种模式同等生效，无需协调。
