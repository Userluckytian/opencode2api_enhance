# core/redaction — 统一、可插拔的隐私脱敏模块

本包是 opencode2api 的独立隐私脱敏模块，封装 [magpie（yetone/magpie）](https://github.com/yetone/magpie) MIT `internal/redact` 规则引擎（`core/redact`），并叠加配置、命中还原、脱敏记录与透明反代适配。设置结构参考 magpie 的 Privacy & Security。当前阶段只启用规则引擎；本地 AI 模型与图片 OCR 列入后续。

## 两种接入方式

### 1. 透明反代网关：`NewProxy`（40080 免费层使用）

```go
u, _ := url.Parse("http://127.0.0.1:40081")
handler := redaction.NewProxy(redaction.ProxyOptions{
    Upstream: u,
    Service:  redaction.ServiceFreeTier,
})
http.ListenAndServe("127.0.0.1:40080", handler)
```

启用脱敏时，`NewProxy` 自动：读取 JSON 请求体并脱敏后转发上游；写元数据记录（不保存原值）；block 命中直接返回 400 且不请求上游（错误消息只含敏感类型与长度，不含命中前缀）；用 `WrapWriter` 还原 JSON / SSE（含跨 chunk 占位符；只要请求体为非空 JSON 且脱敏开启，即使本次 `n==0` 无新命中也会包装响应以还原历史占位符）；脱敏关闭时直接透传。

fail-closed 限制（脱敏开启时生效，失败均不请求上游）：
- 请求体上限 **10 MiB**，超出返回 **413**。
- 拒绝压缩请求体（`Content-Encoding` 非空且非 `identity`）返回 **415**，防止压缩内容绕过脱敏。
- 非 JSON 请求体返回 **415**；transport 强制 `DisableCompression = true` 并移除客户端 `Accept-Encoding` / 伪造的 `X-Forwarded-*`，每次请求固定使用同一份脱敏配置快照。

### 2. 自有协议 handler：`MaskJSONRequest` + `WrapWriter`（供应商服务使用，默认 30080、可配置为 50080 等）

```go
out, n, hits, err := redaction.MaskJSONRequest(body, redaction.RequestMeta{
    Service:  redaction.ServiceProvider,
    Endpoint: "/v1/chat/completions",
    Model:    model,
})
if err != nil {
    // block → 400；其它失败 → 503 fail closed
}
rw, finish := redaction.WrapWriter(w)
defer finish()
```

`MaskJSONRequest` 在命中或拦截时自动写记录；没有命中时不写。

### 3. 手动记录 / 自定义模块

```go
redaction.RecordOutbound(meta, hits, blocked)
page := redaction.ListRecords(redaction.RecordFilter{Days: 7, Service: "my-module"})
```

## 记录存储

- 启动时 `redaction.ConfigureRecords(dir, service)` 配置目录；生产为 `config.json` 同目录的 `redaction-records/`。
- 管理器进程（40080 代理）与 provider-service 进程（供应商服务）共享目录，各写 `<YYYY-MM-DD>-<service>.jsonl`，互不抢锁；管理器 GET 接口读取所有匹配该命名的普通记录文件。
- 只写元数据：时间、来源、端点、模型、类型、发现者、动作、次数、占位符、首字符/前缀提示与长度、是否拦截；**绝不写原值**，也不写完整请求文本。`endpoint` / `model` 落盘前先经 `Scrub` 清除密钥特征再截断长度（分别 160 / 120 rune），防止客户端把密钥塞进 `model` 字段写入磁盘。
- 计数口径：`masked` 只计**实际替换**的处数（不含 `warn`，也不含被 `block` 拦截的请求）；`warn` 计入 `warned`；被拦截请求 `blocked=true` 且 `masked=0`。
- 最多保留 30 天 / 100 MiB，每 10 分钟或累计写入 8 MiB 触发一次清理：过期与超容量均**按文件名中的 `<YYYY-MM-DD>` 日期**判断（不看 `ModTime`），超容量时按日期与文件名升序删最旧文件。
- `Clear`（清空）只删除匹配 `<YYYY-MM-DD>-<service>.jsonl` 的普通文件，绝不动其它 `*.jsonl`、子目录或符号链接；遇到单个删除失败会继续删完其余文件并汇总返回错误。读取时跳过损坏 JSON 行与单行超 4 MiB 的行，不会因此中断整个文件的读取。

## 配置热更新

管理器和 provider-service 共用 `config.json`；配置变更由 `applyConfig` 调用 `redaction.SetConfig`，另一进程最迟 3 秒内生效；占位符 HMAC key 固定在 `redaction.key`。
