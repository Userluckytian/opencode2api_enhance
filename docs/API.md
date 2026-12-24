# API 兼容说明

服务默认监听 `http://127.0.0.1:8000`，客户端不需要传入真实 OpenAI 或 Anthropic API key，但可以通过 `Authorization` 指定 OpenCode 上游模式。

## 鉴权与上游选择

- 无 `Authorization`，或 `Bearer public`
  - 走 public Zen 免费模型。
  - `/v1/models` 只返回 `-free` 模型和免费别名。
- `Bearer <opencode-api-key>`
  - 默认走 Zen。
  - 如果请求的是仅存在于 Go 目录中的模型，代理会自动切到 Go。
- `Bearer zen:<opencode-api-key>`
  - 强制走 Zen。
- `Bearer go:<opencode-api-key>`
  - 优先走 Go 订阅目录。
  - 对同时存在于 Zen 和 Go 的模型，也会按 Go 路径请求。

## 路由

| 路由 | 方法 | 说明 |
| --- | --- | --- |
| `/v1/models` | `GET` | 返回权限范围内的模型；已配置别名会替换对应上游模型 ID |
| `/v1/chat/completions` | `POST` | OpenAI Chat Completions 兼容入口 |
| `/v1/responses` | `POST` | OpenAI Responses 兼容入口 |
| `/v1/messages` | `POST` | Anthropic Messages 兼容入口 |
| `/health` | `GET` | 健康检查 |
| `/api/admin/*` | `GET`/`POST` | 管理面板后台接口（会话鉴权：配置/统计/实例/节点/网关/调用日志/自定义模型源等，路由注册见 `main.go`，handler 见 `core/manager/admin_http.go`） |
| `/api/reset-stats` | `DELETE` | 实例统计复位（管理器 ↔ 实例/网关子进程的内部契约，非前端使用） |

> 旧版 `/api/config`、`/api/stats`、`/api/reload` 等内嵌管理路由已于 2026-08-12 移除，
> 现行管理面统一为 `/api/admin/*`（前端由 dist/ 七页 UI 提供）。


## 隐私脱敏（统一模块：供应商服务 + 40080 免费层）

独立菜单「隐私脱敏」页面对应接口（`requireAuth` 管理鉴权；实现见 `core/manager/redaction.go`，
引擎见 `core/redaction` + `core/redact`，首期为规则引擎，不含本地 AI 模型与图片 OCR；
40080 使用 `core/redaction.NewProxy` 透明反代，供应商服务（默认 30080，可配置为 50080 等）使用 `MaskJSONRequest` + `WrapWriter`，两者共用配置、占位符 HMAC 与记录目录）：

| 路由 | 方法 | 请求 | 说明 |
| --- | --- | --- | --- |
| `/api/admin/redaction` | `GET` | — | 返回 `{config, categories, action_kinds, active, engine, scope}`；`categories` 含各细分类型当前生效开关，`action_kinds` 含可按类型设置 Mask/Warn/Block 的类型清单 |
| `/api/admin/redaction` | `POST` | `redaction.Config` | 校验并写入 `config.json` 的 `redaction` 键；返回最新视图。供应商服务监听同文件，约 3 秒内热生效 |
| `/api/admin/redaction/preview` | `POST` | `{text, config?}` | 用给定草稿配置（缺省用已保存配置）预览脱敏结果：`{masked, hits, n}`；不记住任何值 |
| `/api/admin/redaction/records` | `GET` | query: `days`(默认 7，最大 30)、`service`(`provider` = 供应商服务 / `free-tier` = 40080 免费层)、`kind`、`q`、`blocked=1`、`limit`、`offset` | 返回 `{items, total, summary, keep_days, keep_bytes}`（`summary` 为当前筛选范围内分页前的汇总）；记录含时间、来源、端点、模型、命中类型/发现者/动作/次数/占位符/首字符提示，**不含原值**；`masked` 只计实际替换处数（不含 `warn` 与 `blocked` 请求） |
| `/api/admin/redaction/records` | `DELETE` | — | 清空脱敏记录（仅删除 `redaction-records/` 下匹配 `<YYYY-MM-DD>-<service>.jsonl` 的普通记录文件，保留其它 `.jsonl`、目录与符号链接） |

请求侧在 `/v1/chat/completions`、`/v1/messages`、`/v1/responses` 构造完统一 OpenAI Chat 请求体后脱敏；
响应侧在最终 `http.ResponseWriter` 上还原（JSON 与 SSE，含跨 chunk 拆分的占位符）。
命中动作 `block` 返回 400 且不发送上游；脱敏处理失败返回 503（fail closed）。两者错误消息都只含敏感类型与长度，不含命中内容前缀。
40080 `NewProxy` 在脱敏开启时额外 fail-closed：请求体上限 **10 MiB**（超出返回 **413**）；压缩请求体（非空且非 `identity` 的 `Content-Encoding`）和非 JSON 请求体返回 **415**（均不请求上游）。每次请求使用同一脱敏配置快照并关闭上游压缩，非空 JSON 请求即使 `n==0` 也包装响应以还原历史占位符；`/v1/messages` 判断不会误伤 `/v1/messages/count_tokens` 等子路径。
`redaction` 配置字段：`enabled`、`secrets`、`personal`、`kinds`、`words`、`words_any_case`、
`words_whole`、`rules`（`{kind, prefix|regex}`）、`action_secrets`、`action_personal`、`action_words`、
`actions`（按类型的动作覆盖，`""` 表示显式脱敏，可覆盖组动作）、`allow`、`shape`。

40080 的免费层外部引擎监听内部回环端口（公开端口 + 1），公开端口由管理器内的 `redaction.NewProxy` 接管；
供应商服务的三个 handler 在请求构造后调用 `redaction.MaskJSONRequest`，响应 writer 用 `redaction.WrapWriter` 还原。
两个进程各写 `<YYYY-MM-DD>-<service>.jsonl` 到 `config.json` 同目录的 `redaction-records/`，记录保留 30 天 / 100MB
（按文件名日期而非修改时间清理，每 10 分钟或累计写入 8 MiB 触发一次）。`model`（≤120 rune）与 `endpoint`（≤160 rune）
落盘前先经 `Scrub` 脱敏；只含元数据、占位符与首字符/前缀提示，不保存原值或完整请求文本；原值只存在于处理进程内存中。

**来源与许可**：设置结构参考 [magpie（yetone/magpie）](https://github.com/yetone/magpie) 的 Privacy & Security；规则引擎复用其 MIT 许可的 `internal/redact`（已复制到 `core/redact`，保留 `LICENSE` 与 provenance，详见 `core/redact/README.md`）；统一模块说明见 `core/redaction/README.md`。

## 节点导入（管理）

> **2026-12-23 校订**：本节原引用的 `clash_parse.go:ListNodesWithGroup`、
> `/subscriptions/import-links`、`/local-profiles` 已随旧自研后端一起
> 在 `ded4d0e` 移除。现行节点导入 = `/api/admin/node-pool/import`
> （`{url}` 或 `{content}`，解析见 `nodepool.go:ImportNodePool` / `parseClashProxies`）。
> Clash 外部控制与 Verge profile 的读取现由「Clash 接管」实现，见下节。

节点池的节点来源共四类：① Clash 外部控制 API（`clash_external_url`）② Clash Verge 默认 profiles 目录
③ 本管理器的订阅缓存 ④ 用户粘贴的订阅/YAML/链接文本（走 `node-pool/import` 的 `content`）。

### Clash 接管 WARP 注册源（管理）

「OpenCode」页的 Clash 接管弹窗使用（`requireAuth` 鉴权；实现见 `core/manager/clashreg.go`，
行为文档见 [FREE-TIER-ENGINE.md](FREE-TIER-ENGINE.md) 三态阶梯一节）：

| 路由 | 方法 | 请求 | 说明 |
| --- | --- | --- | --- |
| `/api/admin/clash-reg/preview` | `POST` | `{url, secret}` | 只读预览：`{nodes:[{name,type,server,port,udp,ip,cf,delay,alive}], summary:{total,unique_ip,valid,cf}}`。尽量从本机订阅原文补 server/IP/CF |
| `/api/admin/clash-reg/apply` | `POST` | `{url, secret, count?, exclude_cf?, udp_only?, restart?, subscription_content?}` | 一键接管：取订阅（粘贴 > Verge profile 自动发现 > 缓存）→ 过滤选源 → `node-pool/import`+`apply` → 解锁 WARP 模式。缺订阅返回 `{status:"need_subscription", note}`（200，非错误）；成功返回 `{status:"ok", imported, slots:[{port,ip,alive}], engine_restarted, note}` |
| `/api/admin/clash-reg/stop` | `POST` | `{}` | 停用接管 → 引擎异步重启回直连起步，warning 提示 |
| `/api/admin/clash-reg/status` | `GET` | — | `{enabled, url_set, last_sync, node_count, slots:[{port,ip,delay,alive,fail}], warning}`；不含 secret |
| `/api/admin/free-tier/direct-probe` | `GET` | — | 直连自检（绕开一切代理）：`{reachable, egress_ip, latency_ms, error?}` |

- 安全边界：`url` 仅接受本机/局域网（防 SSRF）；只读 Clash API（不调用任何切换分组的写接口）；
  `clash_auth_token` 只写不读，`config` 接口回显固定 `******`。
- 巡查：接管启用后每 ~5 分钟自动评估槽位节点延迟/存活，劣化换源仅热重载 mihomo，不重启引擎。

### 批量粘贴代理链接

> ⚠️ 路由 `POST /api/admin/subscriptions/import-links` 已随旧自研后端移除（`ded4d0e`）。
> 现行等价：把链接/YAML/base64 文本作为 `content` 传给 `/api/admin/node-pool/import`。
> 下方描述保留备查。

`POST /api/admin/subscriptions/import-links`

```json
{
  "text": "vless://uuid@host:443?security=tls&type=ws&path=%2Fws#香港\nhttp://user:pass@1.2.3.4:8080#新加坡\nsocks5://1.2.3.4:1080#日本",
  "group": "我的手动节点"
}
```

响应：

```json
{ "status": "ok", "imported": 3, "group": "我的手动节点", "skipped": 0, "errors": ["第 4 行：不支持的协议 ftp://"] }
```

- `text` 支持多行明文链接、整段 Clash YAML、base64 订阅文本、sing-box JSON（自动识别）。
- 支持的协议：`http` / `https` / `socks` / `socks5` / `socks5h` / `socks4` / `vless` / `vmess` / `trojan` /
  `ss` / `hysteria2`(`hy2`) / `hysteria`(`hy1`) / `tuic` / `anytls` / `wireguard`(`wg`)。
- `group` 留空 → 自动 `手动导入N`（避开已有分组重名）。
- 解析采用「先整体、失败再逐行」：整体解析失败时逐行兜底，坏行以 `第 N 行：原因` 记入 `errors`，
  好行照常导入；若一条都没成功则返回 400。
- 导入的分组会同时登记为一条订阅源（占位 URL `manual://<分组名>`），因此在「订阅管理」列表里可见、可删除
  （删除会同步清理该分组节点与使用中的实例）。

### 本地代理文件 / 目录

> ⚠️ 以下 `/api/admin/local-profiles*` 路由已随旧自研后端移除（`ded4d0e`），保留描述备查；
> 本机文件的读取现由 Clash 接管的 Verge profile 自动发现承担（见上节）。

| 路由 | 方法 | 说明 |
| --- | --- | --- |
| `/api/admin/local-profiles` | `GET` | 已登记的本地源列表 `{sources:[{path,group,kind,node_count,last_import,last_error}]}` |
| `/api/admin/local-profiles/add` | `POST` | `{path, group?}` 导入（首次登记）→ `{status,path,group,imported,files}` |
| `/api/admin/local-profiles/reload` | `POST` | `{path?}` 重载单个源；`path` 留空 = 重载全部 |
| `/api/admin/local-profiles/remove` | `POST` | `{path}` 移除源并清理该分组节点 → `{status,removed,removed_nodes}` |

- `path` 可为单文件（`.yaml` / `.yml` / `.txt`）或目录（取其下 **1 层**配置文件，不递归）。
- 解析优先按 Clash YAML 的 `proxies`；无节点时回退到订阅文本解析（明文链接 / base64），
  因此把链接列表存成 `.txt` 也能导入。
- **只读不写**：不会修改用户磁盘上的配置文件；改文件后点「重载」即可刷新节点。
- 节点写入订阅缓存（与订阅节点同源），因此可直接扫描、入池、按分组删除。
- 移除源时若该分组仍被其它源/订阅共用，只删源记录、不清节点。
- 单文件读取上限 32MB；目录内单文件失败不阻断其他文件（错误合并返回）。

`GET /v1/models` 的返回会随鉴权模式变化：

- `public` 只显示免费 Zen 模型。
- 默认或 `zen:` 模式显示 Zen 目录。
- `go:` 模式显示 Go 目录，并附带 public 可用的免费模型。
- 管理面板「自定义模型」页接入的自定义源模型**恒展示**，ID 带 `{源ID}/` 前缀（如 `myglm/glm-4.7`），
  各入站协议均可直接调用（网关剥前缀转发对应上游，协议自动转换；出站支持 openai / anthropic / responses / gemini 四种上游协议）。

## 自定义模型源（管理）

管理面板「自定义模型」页使用的后台接口（`requireAuth` 鉴权）：

| 路由 | 方法 | 说明 |
| --- | --- | --- |
| `/api/admin/custom-providers` | `GET` | 自定义源列表（**api_keys 明文回显**——编辑表单回填用，单用户/内网定位所致；含模型数与最近错误） |
| `/api/admin/custom-providers/save` | `POST` | 整表保存（增/改/删一次到位），保存即热生效 |
| `/api/admin/custom-providers/test` | `POST` | 连通测试（不落盘）：逐 key 拉取上游模型目录返回结果与延迟 |
| `/api/admin/custom-providers/probe` | `POST` | 活性探测：真实拉一次目录刷新健康，返回 ok/延迟/上次成功 |
| `/api/admin/custom-providers/clear` | `POST` | 清空全部自定义源（热生效，不触碰其它配置） |

## Chat Completions

### 准确支持

- `model`
- `messages`
- `stream`
- `temperature`
- `max_tokens`
- `top_p`
- `thinking`
- `reasoning_effort`
- `extra_body`
- `tools`
- `tool_choice`

流式响应会原样保留合法的 usage-only 尾块（`choices: []`）以及完整 usage details。

### Best-effort

- 上游 Anthropic 响应会转换 stop reason、usage、reasoning、refusal 和工具调用。
- 不同上游模型对 `thinking` / `reasoning_effort` 的支持可能不同。

### 不支持

- 本项目未声明支持的 Chat Completions beta 字段不会被合成或伪造。

`model` 会先经过 `model_alias` 解析。`reasoning_effort` 会按 `reasoning_effort_map` 转换。

## Responses API

### 准确支持

- 字符串 `input`；含 `input_text` / `input_image` 的 message item；函数及内置工具的 call/output item
- `instructions`、`messages`、`previous_response_id`
- 显式零值的 `temperature`、`top_p`、`frequency_penalty`、`presence_penalty`
- `max_output_tokens`、`stop`、`user`、`parallel_tool_calls`、`stream_options`、`store`
- 函数工具、项目已有的内置工具、`tool_choice`、`reasoning`、`metadata`
- 正常终态 `response.completed`；长度截断终态 `response.incomplete`，reason 为 `max_output_tokens`

### Best-effort

- Responses 会通过 Chat Completions 上游实现；内置工具被编码为函数工具后再还原。
- 仅在上游实际返回 reasoning 时生成 reasoning output item。

### 不支持

- `input_file` 等未在准确支持列表中的 input item 类型。
- `include` 及未在上面列出的可选 Responses 字段；这些字段不会用占位值伪装成已支持。

示例：

```bash
curl http://127.0.0.1:8000/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-4o-mini",
    "input": "Write one short sentence.",
    "stream": false
  }'
```

## Anthropic Messages

### 准确支持

- `system`、`stop_sequences`、`temperature` / `top_p` / `top_k`（包括显式零值）和 `metadata.user_id`
- 文本、base64/URL image、`tool_use`、`tool_result`（包括 `is_error`）；合法的 tool result 在普通用户内容之前的顺序会被保留
- `tool_choice` 的 `auto`、`any`、`tool`、`none`
- JSON Schema 约束字段（包括 `additionalProperties`、`format`）
- stop reason、usage 以及流式 content block 配对

### Best-effort

- thinking 会在没有 signature 时继续输出，以提高客户端兼容性。代理不会伪造 signature 或发送假的 `signature_delta`。
- `redacted_thinking.data` 是不可解释的加密数据，无法无损转成 reasoning；代理忽略该内容且不记录其数据。

### 不支持

- Anthropic beta、server tools、fallback 等本项目未承诺的扩展。

示例：

```bash
curl http://127.0.0.1:8000/v1/messages \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-4o-mini",
    "max_tokens": 256,
    "messages": [{"role": "user", "content": "hello"}]
  }'
```

## 流式响应

`stream: true` 时服务会使用 SSE 返回，并在内部清理空 delta、空 finish reason 和不需要的 reasoning 字段。Responses 和 Anthropic 流式接口会把上游 Chat Completions chunk 转换成对应事件。
