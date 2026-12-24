# 阶段 R：opencode2api 供应商服务集成 magpie 脱敏能力

> **状态：** 已完成
> **目标：** 在 30080 供应商服务出站链路集成 magpie MIT `redact` 规则核心，并在设置页提供隐私脱敏配置与预览；首期不含本地 AI 模型与图片 OCR。

## 范围

- 仅覆盖 30080 供应商服务（custom + plugin 供应商）；40080 免费层引擎不在本阶段。
- 仅规则引擎：机密（Secrets）+ 个人信息（Personal + 细分类型）+ 自定义词 + 自定义规则 + 动作（mask/warn/block）+ 白名单 + 形变假 Key + 预览。
- 请求侧：三个入站协议统一在 `buildUpstreamBody` / `prepareAuto` 之后脱敏，再进入 failover / 流式续写。
- 响应侧：最终 `http.ResponseWriter` 包一层 `redact.Writer` 还原（JSON + SSE，覆盖跨 chunk 占位符）。
- 日志：移除请求体原文 debug 日志；脱敏状态只记录类型/数量，不记录原值。

## 任务

1. 引入 `core/redact`（MIT，含 `lazyre`/`steady` 与词表），适配 Go 1.22 兼容（SplitSeq / slices.Sorted 替换），添加 x/net/publicsuffix。
2. 新增 `core/redaction`：配置结构、规范化校验、分类表、Mask/Preview/WrapWriter/KeyPath。
3. 配置接线：`AppConfig` / manager `Config` / `ConfigView` 增加 `redaction`；`applyConfig` 更新运行时配置；启动时设置 key 文件路径。
4. Manager API：GET/POST `/api/admin/redaction`、POST `/api/admin/redaction/preview`。
5. 三协议 handler 接入：请求脱敏、阻断/失败返回、响应 writer 还原、日志脱敏。
6. 前端 Settings 页新增「隐私脱敏」设置卡片（`RedactionSettingsCard`）与 API 类型。
7. 产出独立 HTML 设计预览稿。
8. 测试与验收：Go 单测（Mask/Restore/JSON/SSE/三协议 handler 风格）、go build、tsc/vite build、日志无原文。

## 验收

| # | 标准 | 验证 |
|---|------|------|
| 1 | 规则引擎可脱敏并还原 API Key / 邮箱 / 自定义词 / 自定义规则 | go test ./core/redaction |
| 2 | SSE 流跨 chunk 占位符可还原，非流式 JSON 可还原 | go test ./core/redaction |
| 3 | 三入站 handler 在启用脱敏时出站 body 为占位符、响应为原值 | go test . -run Redaction |
| 4 | block 动作拦截请求、返回 400/503 且不调用上游 | go test . -run RedactionBlock |
| 5 | 设置 API 读写 config.json 并实时生效 | go test ./core/manager |
| 6 | Go 构建 + 前端构建通过；无原始请求体日志 | go build ./... / npm run build |