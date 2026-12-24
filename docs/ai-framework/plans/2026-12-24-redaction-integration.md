# 阶段 R：opencode2api 供应商服务集成 magpie 脱敏能力

> **状态：** 已完成（R2：按 magpie 结构拆为独立菜单页面）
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
6. 前端新增独立菜单页「隐私脱敏」（`RedactionPage`，R1 在设置页卡片，R2 改为左侧独立菜单）与 API 类型。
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

## R2：对齐 magpie 设置结构并独立成菜单（2026-12-24）

- 左侧导航新增「隐私脱敏」独立菜单（`RedactionPage.tsx`），设置页不再内嵌卡片。
- 页面按 magpie 结构分为「怎么找 / 要遮什么 / 发现敏感值时 / 试一试」；支持分段开关、列表式自定义词 / 自定义规则 / 白名单、`显示全部类型` 展开个人信息动作行。
- 后端 `action_kinds` 随 GET 视图返回；前端按具体类型写 `config.actions`（`""` 表示显式脱敏，可覆盖组动作），实现按类型 Mask/Warn/Block。
- 改为改一项自动保存（与 magpie 一致），不再需要整页保存按钮。
- 保留首期边界：规则引擎 only；本地 AI 模型与图片 OCR 在页面「怎么找」标注「后续」；完整脱敏记录页后续提供。
- HTML 预览更新为独立菜单版。


## R3：统一可插拔模块 + 40080 接入 + 脱敏记录（2026-12-24）

- `core/redaction` 成为独立可插拔模块：新增 `NewProxy` 透明反代适配器（`proxy.go`）、元数据记录存储/查询（`records.go`）、`SafeErrorMessage`；文档见 `core/redaction/README.md`。
- 30080：`maskUpstreamBodyFor(endpoint, model, body)` 改用 `redaction.MaskJSONRequest`，三个协议 handler 自动写 `provider` 来源记录。
- 40080：外部 GPL 引擎改听内部回环端口（公开端口 + 1）；管理器在公开 40080 启动 `redaction.NewProxy` 反代，复用同一配置、HMAC key、还原 writer 与记录；启停/看门狗/状态/模型拉取全部改为内部端口探测，保留旧引擎升级兼容（按 `/healthz` 身份停掉占公开端口的旧引擎）。
- 脱敏记录：
  - 共享目录 `config.json` 同目录 `redaction-records/`；manager（free-tier）与 provider-service（provider）各写独立日文件，管理器读取合并。
  - 只记录元数据 + 占位符 + 首字符/前缀提示 + 长度 + 次数 + 动作/是否拦截；绝不写原值或完整请求文本；保留 30 天 / 100MB。
  - API：`GET/DELETE /api/admin/redaction/records`（筛选 days/service/kind/q/blocked/limit/offset）。
  - UI：「隐私脱敏」页新增「脱敏配置 / 脱敏记录」子页，含摘要、按类型筛选、来源筛选、搜索、清空、10 秒轮询。
- 文档与预览更新：README、docs/API.md、core/redaction/README.md、HTML 预览（新增脱敏记录页签与 40080 覆盖说明）。
