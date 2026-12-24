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

启用脱敏时，`NewProxy` 自动：读取 JSON 请求体并脱敏后转发上游；写元数据记录（不保存原值）；block 命中直接返回 400 且不请求上游；用 `WrapWriter` 还原 JSON / SSE（含跨 chunk 占位符）；脱敏关闭时直接透传。

### 2. 自有协议 handler：`MaskJSONRequest` + `WrapWriter`（30080 供应商服务使用）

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
- 管理器进程（40080 代理）与 provider-service 进程（30080 handlers）共享目录，各写 `<YYYY-MM-DD>-<service>.jsonl`，互不抢锁；管理器 GET 接口读取全部文件。
- 只写元数据：时间、来源、端点、模型、类型、发现者、动作、次数、占位符、首字符/前缀提示与长度、是否拦截；**绝不写原值**，也不写完整请求文本。
- 最多保留 30 天 / 100 MiB，自动清理；清空会删除目录内所有 `*.jsonl`。

## 配置热更新

管理器和 provider-service 共用 `config.json`；配置变更由 `applyConfig` 调用 `redaction.SetConfig`，另一进程最迟 3 秒内生效；占位符 HMAC key 固定在 `redaction.key`。
