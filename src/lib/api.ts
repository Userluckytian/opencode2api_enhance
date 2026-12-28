// API 对接层：桌面(壳)与 Web 共用，统一调用 core 的 /api/admin/* HTTP 接口。
// 开机自启由 Go core 承载（写 Windows 注册表），经 HTTP 调用，与其它接口一致。
// 注意：窗口内容由 core 的 HTTP 服务提供（127.0.0.1:<port>），非 Tauri webview 环境，invoke 不可用。

// ─── 类型定义（与 Rust 端 serde 结构一一对应） ───────────────────────

export type InstanceStatus =
  | 'Stopped'
  | 'Starting'
  | 'Running'
  | 'Stopping'
  | { Error: string }

export type Instance = {
  name: string
  port: number
  node: string
  password: string
  ip: string
  singbox_port: number
  pid: number | null
  singbox_pid: number | null
  /** 是否加入统一网关池（默认 false = 独享实例） */
  join_gateway: boolean
  status: InstanceStatus
}

export type NodeView = {
  name: string
  node_type: string
  server: string
  port: number
  has_cred: boolean
  group: string
  /** 阶段 X：sing-box 内核能否转发（SSR 等为 false，仍可见可导出） */
  usable?: boolean
  /** usable=false 时的人话原因（进 tooltip） */
  kernel_reason?: string
  /** 节点身份指纹（B1；旧缓存可能为空） */
  fingerprint?: string
}

/** 阶段 X：导入摘要（uniproxy 借鉴——usable/unsupported 明示、issues 上报） */
export type UnsupportedBucket = { type: string; count: number; reason: string }
export type ParseIssue = { where: string; reason: string }
export type SubscriptionImportResult = {
  status: string
  imported: number
  target: string
  usable?: number
  unsupported?: UnsupportedBucket[]
  issues?: ParseIssue[]
  issues_total?: number
  issues_truncated?: boolean
  /** 删除保护闸拦截（旧节点已保留）：UI 据此弹「强制刷新」 */
  rejected?: boolean
  error?: string
}

export type TestResult = {
  name: string
  port: number
  ok: boolean
  /** 与节点扫描统一的分类：ok / rate_limit / upstream / timeout / other */
  category?: string
  status_code: number | null
  model_count: number | null
  message: string
  latency_ms: number
}

export type BatchAddItem = {
  node: string
  name?: string | null
  port?: number | null
}

export type BatchAddResult = {
  added: { name: string; port: number; node: string }[]
  errors: { node: string; error: string }[]
  added_count: number
  error_count: number
}

export type BatchOpResult = {
  success: string[]
  errors: Record<string, string>
  success_count: number
  error_count: number
  /** S2: 批量启动跳过的已运行实例 */
  skipped?: string[]
  skipped_count?: number
}

export type PortCheckResult = {
  available: boolean
  reason: string
}

// 自定义模型源（第七页「自定义模型」）
export type CustomProtocol = 'openai' | 'anthropic' | 'gemini' | 'responses'

export type CustomKeyStrategy = 'round_robin' | 'failover' | 'health'

export type CustomProviderView = {
  id: string
  name: string
  protocol: CustomProtocol
  base_url: string
  /** 全部 key 明文（面板已鉴权；key 本就明文存于本机配置）：编辑表单回填用 */
  api_keys: string[]
  /** 首 key（旧版兼容） */
  api_key: string
  /** 是否已配置 key */
  api_key_set: boolean
  /** key 调度策略：round_robin 轮询 | failover 错误转移 | health 健康优先（仅作用于本源） */
  key_strategy: CustomKeyStrategy
  /** 401/403 失效冷却时长（秒）：0=永久禁用；>0 到期自动回池重试 */
  key_403_cooldown: number
  /** 本源显式配置的代理地址（编辑时原样带回，避免整表保存洗掉） */
  proxy: string
  /** 实际生效的代理（勾选「使用代理」时为全局代理解析结果；空 = 直连） */
  proxy_effective: string
  /** 是否使用设置页维护的全局出口代理 */
  use_proxy: boolean
  enabled: boolean
  /** 聚合目录中该源模型数（实时，经白名单过滤） */
  models: number
  /** 全量模型清单（上游 ID，编辑勾选用） */
  models_all: string[]
  /** 暴露白名单（空 = 全部暴露） */
  allowed_models: string[]
  /** 最近一次成功（探测/请求，RFC3339） */
  last_success?: string
  /** key 健康计数（运行时快照；无活实例时全 0） */
  keys_total: number
  keys_available: number
  keys_cooling: number
  /** 401/403 冷却中（到期自动恢复） */
  keys_auth_cooling: number
  /** 连续失败熔断中（阈值后自动重试） */
  keys_circuit_open: number
  keys_disabled: number
  last_error?: string
  /** 数据去向提示（如「提示词可能被上游用于训练」）；空 = 无提示，面板徽标用 */
  data_policy_note?: string
}

export type CustomProviderInput = {
  id: string
  name?: string
  protocol: CustomProtocol
  base_url: string
  /** 多 key（一行一个）；编辑时整体留空 = 保留原 keys */
  api_keys?: string[]
  /** 暴露白名单（空 = 全部暴露） */
  allowed_models?: string[]
  /** 单 key 兼容输入 */
  api_key?: string
  key_strategy?: CustomKeyStrategy
  /** 401/403 失效冷却时长（秒）：0=永久禁用；>0 到期自动回池重试 */
  key_403_cooldown?: number
  /** 本源显式代理地址（优先于 use_proxy；仅 API/配置写入时使用） */
  proxy?: string
  /** 勾选「使用代理」：出站走设置页维护的全局出口代理（地址由后端解析） */
  use_proxy?: boolean
  /** 数据去向提示；提交缺键 = 保留旧值，空串 = 清除（与 allowed_models 同款三态） */
  data_policy_note?: string
  enabled?: boolean
}

export type CustomKeyTestResult = {
  key_tail: string
  ok: boolean
  count?: number
  latency_ms: number
  error?: string
}

export type CustomProviderTestResult = {
  ok: boolean
  /** 逐 key 结果（多 key 一键全验） */
  results?: CustomKeyTestResult[]
  /** 首个成功 key 的模型清单（勾选界面刷新全量用） */
  models?: string[]
  count?: number
  latency_ms?: number
  error?: string
  /** 配置内 key 总数（抽样测试时与 keys_tested 不同） */
  keys_total?: number
  /** 本次实际测试的 key 数（拿到目录即停） */
  keys_tested?: number
  /** 是否抽样（keys_total > keys_tested） */
  truncated?: boolean
  /** 后端整体耗时 */
  elapsed_ms?: number
}

export type CustomProbeResult = {
  id: string
  ok: boolean
  latency_ms: number
  error?: string
  last_success?: string
}

/** 单个 key 的运行态（面板展示用；只回末 4 位，不含明文） */
export type CustomKeyState = {
  key_tail: string
  state: 'available' | 'cooling' | 'auth_cooling' | 'circuit_open' | 'disabled'
  /** 最近一次被标记的原因（人话） */
  last_error?: string
}

// 插件式供应商（R1 后端 core/manager/pluginprovider.View，设计文档 docs/PLUGIN-PROVIDERS.md 七）
export type PluginStatus = 'running' | 'need_config' | 'disabled' | 'starting' | 'error'

export type PluginModelDetail = {
  id: string
  /** 上下文窗口大小（token），0/缺省 = 插件未提供 */
  context_window?: number
  /** 单次最大输出 token，0/缺省 = 插件未提供 */
  max_output_tokens?: number
}

export type PluginProviderView = {
  id: string
  name: string
  version: string
  status: PluginStatus
  /** 就绪后拉取的模型数（失败=0） */
  models: number
  /** 全量模型 ID 清单（暴露勾选弹层用；running 且拉取成功才有值） */
  models_all?: string[]
  /** 全量模型详情（上下文窗口/最大输出等元数据，面板展示用；插件未提供的模型不出现） */
  models_detail?: PluginModelDetail[]
  /** 全部暴露（true 时 exposed_models 无意义） */
  expose_all: boolean
  /** 暴露白名单（expose_all=false 时生效） */
  exposed_models?: string[]
  /** providers/<id> 绝对路径（展示用） */
  path: string
  /** provider.json 全文（编辑回填） */
  provider_json: string
  pid?: number
  url?: string
  last_error?: string
  /** 最近就绪时间（RFC3339） */
  started_at?: string
  restart_count: number
}

export type PluginListResponse = {
  plugins: PluginProviderView[]
}

export type PluginSaveResponse = {
  status: string
  plugin: PluginProviderView
}

export type PluginToggleResponse = {
  status: string
  plugin: PluginProviderView
}

export type PluginDeleteResponse = {
  status: string
  deleted: string
}

export type ScanStatus = 'idle' | 'running' | 'stopping' | 'done' | 'error'

export type ProbeResult = {
  node: string
  node_type: string
  server: string
  port: number
  ok: boolean
  category: string
  status_code: number | null
  model_count: number | null
  message: string
  /** 链式代理：本次扫描使用的前置节点（空 = 直连） */
  front_node?: string
  latency_ms: number
}

export type ScanProgress = {
  status: ScanStatus
  total: number
  current: number
  current_node: string | null
  results: ProbeResult[]
  error: string | null
  api_port: number
  socks_port: number
  started_ms: number | null
  finished_ms: number | null
  /** V1: 停止扫描统计（stop-scan 悬浮窗进度）：停止时活跃探针数 / 已中断探针对数 */
  stopping_count?: number
  stopped_count?: number
}

export type ConfigView = {
  base_url: string
  default_password: string
  has_password: boolean
  /** 调用日志读取上限（0 = 全部历史） */
  call_log_max: number
  /** U3: 界面轮询间隔（秒，0 = 关闭轮询，默认 5） */
  ui_poll_interval_sec: number
  has_gateway_key: boolean
  gateway_key: string

  /** 服务端口（0 = 未设置） */
  gateway_port: number
  provider_port: number
  /** 生效值（含环境槽位/默认值） */
  gateway_port_effective: number
  provider_port_effective: number

  // ── 免费层引擎（40080，opencode2api-win） ──
  engine_enabled: boolean
  engine_warp_enabled: boolean
  /** WARP 出口数上限（0 = 引擎默认 2） */
  engine_warp_pool_size: number
  /** 外层源 IPv6 前缀（通常一个路由到本机的 /64） */
  engine_warp_source_ipv6: string
  /** 手填 UDP 中继（socks5://host:port）；节点池开启时以农场为准 */
  engine_warp_socks_udp_manual?: string
  /** 节点池是否在管理注册/中继 */
  node_pool_enabled?: boolean
  /** 出口代理列表（http/https/socks5/socks5h 或 direct） */
  engine_proxies: string[]
  /** 可选付费密钥池（空 = 纯匿名免费层） */
  // v2.0.9 起移除：免费层只走匿名通道（WARP/代理出口），不再有 key。
  engine_retry_max_attempts: number
  engine_models_refresh_sec: number
  /** 只暴露/路由免费模型（写引擎 models.free_only；默认 true） */
  engine_free_only: boolean
  /**
   * 生效的通道顺序：`warp_first`（默认，先走 WARP 出口再回落 key）
   * 或 `key_first`（只用 key，v2.1 之前的行为）。
   *
   * 可选：旧版后端没有这个字段时为 undefined，此时面板按「密钥优先」显示
   * 并禁用开关 —— 宁可显示旧行为，也不显示一个后端并未执行的新语义。
   */
  engine_channel_order?: ChannelOrder
  /**
   * 匿名通道熔断阈值。0 = 关闭（2.0.14 起的默认）。
   *
   * 由后端下发，前端文案直接引用 —— 不在前端另写一份常量，
   * 否则后端改了策略后面板就会开始说谎。
   */
  engine_anonymous_backoff_threshold?: number
  /** WARP 池空时自动降级为直连（默认 true） */
  engine_warp_auto_fallback?: boolean
  /** 匿名 lane 并发上限（0 = 不限，缺省 2） */
  engine_anonymous_concurrency?: number
  /** 所有代理失败后是否直连兜底（默认 true） */
  engine_fallback_direct?: boolean
}

// ── 隐私脱敏（统一模块：供应商服务与 40080 免费层共用） ─────────────────────

export type RedactionRule = { kind: string; prefix?: string; regex?: string }
export type RedactionAction = '' | 'mask' | 'warn' | 'block'

export type RedactionConfig = {
  enabled: boolean
  secrets: boolean
  personal: boolean
  kinds?: Record<string, boolean>
  words?: string[]
  words_any_case?: boolean
  words_whole?: boolean
  rules?: RedactionRule[]
  actions?: Record<string, string>
  action_secrets?: RedactionAction
  action_personal?: RedactionAction
  action_words?: RedactionAction
  allow?: string[]
  shape?: boolean
}

export type RedactionCategory = {
  id: string
  name: string
  summary: string
  on: boolean
}

export type RedactionActionKind = {
  id: string
  name: string
  group: 'secret' | 'personal' | 'word'
}

export type RedactionView = {
  config: RedactionConfig
  categories: RedactionCategory[]
  action_kinds?: RedactionActionKind[]
  active: boolean
  engine: string
  scope: string
}

export type RedactionHit = {
  placeholder: string
  kind: string
  by: string
  action?: string
  head?: string
  len: number
  count: number
}

export type RedactionPreview = {
  masked: string
  hits: RedactionHit[]
  n: number
}

export type RedactionRecordHit = {
  placeholder?: string
  kind: string
  by: string
  action?: string
  head?: string
  len?: number
  count?: number
}

export type RedactionRecord = {
  id: string
  time: string
  service?: string
  endpoint?: string
  model?: string
  n: number
  masked: number
  warned?: number
  blocked?: boolean
  hits?: RedactionRecordHit[]
}

export type RedactionRecordKindCount = {
  kind: string
  count: number
  requests: number
}

export type RedactionRecordSummary = {
  requests: number
  masked: number
  warned: number
  blocked: number
  by_kind: RedactionRecordKindCount[] | null
  by_service?: Record<string, number>
}

export type RedactionRecordPage = {
  items: RedactionRecord[]
  total: number
  summary: RedactionRecordSummary
  keep_days: number
  keep_bytes: number
}
/** 免费通道顺序档位 */
export type ChannelOrder = 'warp_first' | 'key_first'

/** 免费层单个模型的可用性视图（v2.1） */
export type FreeTierModel = {
  id: string
  /** 引擎口径下是否免费（ID 含 free，或元数据声明 input/output 成本均为 0 且未废弃） */
  free: boolean
  /** 元数据标记为已废弃/下线 */
  deprecated?: boolean
  /**
   * 当前是否对外暴露（在引擎 /v1/models 里）。
   *
   * 注意：引擎对没被禁用的模型一律照常列出，**即使它探测 429**。
   * 所以「在列表里」不等于「真能用」——判断能用请看 probe_ok。
   */
  available: boolean
  /** 最近一次真实探测是否成功（唯一能说明「现在能用」的依据） */
  probe_ok: boolean
  /** 最近一次探测的 HTTP 状态码（0 = 从未探测） */
  probe_status?: number
  /** 探测通道：anonymous / zen / go */
  channel?: string
  /** 最近一次探测结果：probe_succeeded / http_429 / http_403 … */
  reason?: string
  /** 上游 429 给的 Retry-After（秒）；0 = 未知 */
  retry_after_seconds?: number
  /** 换算后的额度重置时刻（RFC3339） */
  retry_after_at?: string
  checked_at?: string
  next_check?: string
  context_window?: number
  max_output?: number
  reasoning?: boolean
  tool_call?: boolean
}

export type FreeTierModelsView = {
  models: FreeTierModel[]
  total: number
  shown: number
  /** 面板当前是否开启「只使用免费模型」（引擎 models.free_only） */
  free_only: boolean
  /** 判定为免费的模型数 */
  free_total: number
  /** 免费且对外暴露的数量 */
  free_shown: number
  /** 探测通过（probe_ok）的数量 —— 真正能用的个数 */
  usable_shown: number
  /** catalog / availability 文件路径（排障用） */
  catalog_source?: string
  availability_source?: string
  error?: string
}

/** 自检项 */
export type DiagCheck = {
  name: string
  target: string
  ok: boolean
  detail?: string
  duration_ms: number
}

export type DiagReport = {
  checks: DiagCheck[]
  generated_at: string
}

/** 单模型探测结果 */
export type ModelProbeResult = {
  model: string
  ok: boolean
  status: number
  latency_ms: number
  error?: string
  preview?: string
  /** 上游 429 带的 Retry-After（秒）；0 = 没有该头 */
  retry_after_seconds?: number
  /** 换算出的额度重置时刻（RFC3339） */
  retry_after_at?: string
}

export type ModelProbeResponse = {
  results: ModelProbeResult[]
  note?: string
}

/** 失败聚合桶（厂商 × 错误码） */
export type FailBucket = {
  vendor: string
  reason: string
  count: number
  last_at?: string
}

export type FailAggregate = {
  buckets: FailBucket[]
  total_fails: number
  scanned: number
}

/** 调用指标：总体概览（v2.0.0 增补） */
export type MetricSummary = {
  days: number
  requests: number
  ok: number
  fail: number
  canceled: number
  /** 成功率 0~1 */
  ok_rate: number
  avg_ms: number
  p50_ms: number
  p95_ms: number
  prompt_tokens: number
  completion_tokens: number
  /** 触发 session 轮换的请求数 */
  rotated: number
  models: number
  keys: number
  sources?: Record<string, number>
  error_classes?: Record<string, number>
  first_ts?: string
  last_ts?: string
}

/** 调用指标：矩阵中的一格（模型 × 通道 × 密钥） */
export type MetricMatrixCell = {
  model: string
  channel: string
  key_id: string
  requests: number
  ok: number
  fail: number
  canceled: number
  ok_rate: number
  avg_ms: number
  p95_ms: number
  top_reason?: string
  rotated: number
  last_ts?: string
}

export type MetricMatrix = {
  days: number
  cells: MetricMatrixCell[]
  models: string[]
  channels: string[]
  keys: string[]
}

/** 调用指标：单密钥健康度 */
export type MetricKeyStat = {
  key_id: string
  channel?: string
  requests: number
  ok_rate: number
  avg_ms: number
  fail_reasons?: Record<string, number>
  rotated: number
  models: number
  first_ts?: string
  last_ts?: string
}

export type MetricKeyStats = {
  days: number
  keys: MetricKeyStat[]
}

/** 调用指标：一条优化建议 */
export type MetricSuggestion = {
  /** info | warn | action */
  level: string
  text: string
  detail?: string
}

export type MetricSuggestions = {
  days: number
  suggestions: MetricSuggestion[]
}


/** 出口池历史采样（巡检每轮一个点） */
export type WarpSample = {
  at: string
  size: number
  active: number
  cooling: number
}

/** 一个注册代理（节点池槽位）的累计注册结果 */
export type WarpRegistrar = {
  index: number
  proxy: string
  attempts: number
  successes: number
  failures: number
  last_error?: string
  last_at?: string
}

/** 今日稳定性计数（引擎 stdout 增量扫描）。 */
export type EngineStability = {
  date: string
  requests: number
  quota_429: number
  fallbacks: number
  warp_unavailable: number
  stream_failed: number
  request_failed: number
  rotations: number
  /** 匿名并发排队次数与累计/平均等待 */
  queue_waits: number
  queue_wait_ms: number
  queue_avg_ms: number
  updated_at?: string
  /** 以下比率为事件数 / 请求数（0~1） */
  quota_rate: number
  fallback_rate: number
  stream_fail_rate: number
}

/**
 * 出口池生命周期相位（08 引擎起在 /healthz.warp 暴露细分状态）。
 * 把 warp_state / refilling / pending_replacements / refill_paused 归一成一个
 * UI 相位，供顶栏徽章与出口池卡片共用，避免两处各写一套判定口径。
 *
 * 字段缺失（旧引擎）时返回 ''，调用方据此退回原有的粗粒度显示。
 */
export type WarpPhase =
  | 'ready' // 全部就绪
  | 'refilling' // 正在补池（单飞，正常自愈中）
  | 'paused' // 退避暂停（重复出口/注册限流，保护而非故障）
  | 'degraded' // 有出口可用但未满目标
  | 'recovering' // 恢复中（有排队替换或整体未就绪）
  | 'empty' // 池空：无可用出口
  | '' // 未知（旧引擎无该字段）

export function warpPoolPhase(s?: Pick<
  FreeTierEngineStatus,
  'warp_state' | 'warp_refilling' | 'warp_pending_replacements' | 'warp_refill_paused' | 'warp_active' | 'warp_size' | 'warp_cooling'
> | null): WarpPhase {
  if (!s || !s.warp_state) return ''
  const active = s.warp_active ?? 0
  const target = s.warp_size ?? 0
  const paused = Boolean(s.warp_refill_paused)
  const refilling = Boolean(s.warp_refilling)
  const pending = (s.warp_pending_replacements ?? 0) > 0
  // 先给「为什么是这个数」定性：退避/补池是自愈动作，优先级高于「空/未满」的计数结论。
  // 否则池暂时为空、但正在退避时会被误报成「无可用出口」这种需要用户处理的状态。
  if (paused) return 'paused'
  if (pending) return 'recovering'
  if (active <= 0) return refilling ? 'refilling' : 'empty'
  if (target > 0 && active < target) return refilling ? 'refilling' : 'degraded'
  return 'ready'
}

/** 免费层引擎（40080）状态 */
export type FreeTierEngineStatus = {
  /** stopped | starting | ready | failed */
  state: string
  /** 引擎 API 基址（如 http://127.0.0.1:40080/v1） */
  address: string
  port: number
  running: boolean
  healthy: boolean
  pid: number
  api_key: string
  version?: string
  model_total: number
  model_shown: number
  warp_status?: string
  warp_stack?: string
  /** 目标出口数（引擎 warp.pool_size） */
  warp_size: number
  /** 管理器按可用注册源计算出的实际池大小（节点池开启时可能与 warp_size 相同） */
  warp_pool_effective?: number
  /** 正在预注册的出口数 */
  warp_preload: number
  /** 预热/待命出口数 */
  warp_standby: number
  warp_active: number
  warp_cooling: number
  /** 出口池生命周期细分状态（08 引擎起有值）：ready | recovering | cooling | unavailable */
  warp_state?: string
  /** 后台补池正在进行（单飞） */
  warp_refilling?: boolean
  /** 上游匿名额度全局 429 的 Retry-After 截止时间（RFC3339） */
  warp_quota_paused_until?: string
  /** 距离全局额度恢复剩余秒数 */
  warp_quota_paused_seconds?: number
  /** 被惩罚、排队等待替换的出口数 */
  warp_pending_replacements?: number
  /** 补池处于退避/暂停窗口（重复出口、注册限流等），属正常保护而非故障 */
  warp_refill_paused?: boolean
  /** 出口模式（三态阶梯）：warp=已 Clash 接管 | direct=直连起步（新后端才有） */
  egress_mode?: 'warp' | 'direct'
  /** 直连模式下的本机公网出口 IP（探测器缓存；旧后端/探测失败为空） */
  direct_egress_ip?: string
  /** 管理器正在重启引擎（stop→start→等健康）：驱动「重启中」并禁用重启按钮 */
  restarting: boolean
  /** 实际下发的 UDP 中继（空 = 直连） */
  warp_socks_udp?: string
  /** 出口池历史采样（最多 60 点） */
  warp_history?: WarpSample[]
  /** 每个注册代理（= 节点池槽位）的累计注册成败；2.0.16 引擎补丁提供 */
  warp_registrars?: WarpRegistrar[]
  restart_started_at?: string
  /** WARP 池空时的自动降级状态 */
  warp_fallback: WarpFallbackStatus
  bin_path: string
  bin_exists: boolean
  error?: string
}

/**
 * WARP 自动降级状态。
 *
 * 背景：引擎判定「要不要走 WARP」只看 WARP 池对象是否存在，不看池里有没有可用
 * 出口。所以池空时连 key 请求也会被判为必须走 WARP 并直接 503 —— key 全废。
 * 管理器观察到池连续多次 0 出口时会自动关掉 WARP 让 key 直连，这里把该状态
 * 暴露给面板。
 */
export type WarpFallbackStatus = {
  /** 用户是否开着 WARP（配置值） */
  enabled: boolean
  /** 是否启用自动降级（配置值） */
  auto_fallback: boolean
  /** 是否已因池空而降级 */
  applied: boolean
  /** 降级发生时刻（RFC3339；未降级为空） */
  at?: string
  /** 降级原因（未降级为空） */
  reason?: string
  /** 当前连续「池空」观测次数 */
  strikes: number
  /** 触发降级所需的连续观测次数 */
  threshold: number
}

/** WARP 出口冷却账本状态（引擎运行目录内的 config.json.warp-state.json） */
export type WarpCooldownState = {
  /** 冷却账本文件路径 */
  path: string
  /** 仍在冷却期内的出口前缀数（只计未到期） */
  cooling: number
  /** 已过期但尚未被引擎清理的条目数 */
  expired: number
  /** 未到期条目中最早到期时间（RFC3339；无为空） */
  earliest_until?: string
  /** 账本文件是否存在 */
  exists: boolean
  /** 账本存在但解析失败（引擎会当空状态处理） */
  corrupt: boolean
}

export type BinariesInfo = {
  bin_dir: string
  oc_exists: boolean
  /** v2.0.0: 免费层引擎（opencode2api-win）二进制是否存在 */
  engine_exists: boolean
}

// ─── 全流程调用日志 ─────────────────────────────────────────────

export type CallLogEvent = {
  type: string
  node?: string
  detail?: string
  at?: string
  status?: number
  error_class?: string
  error_code?: string
  retry_after_ms?: number
}

/**
 * 路由结论枚举——由后端 recordCall 判定并写入，前端只做「枚举 → 标签/颜色」映射，
 * 勿在前端用 nodes[0] 等字符串比对重算（旧实现的脆弱点）。
 * 空 / 缺失 = 旧记录或无法判定，必须降级展现，不得当作告警。
 */
export type RouteVerdict =
  | "proxied"
  | "direct_by_design"
  | "direct_config_missing"
  | "direct_unexpected"
  | "no_healthy_node"

/** 阶段 O：OpenCode 引擎通道统计 */
export type ChannelStats = {
  total: number
  /** 引擎记录条数 = warp+fallback+key */
  engine_total: number
  /** 实际从 WARP 出口发出的请求（legs 末跳 @warp:） */
  warp: { requests: number; ok: number; fail: number }
  /** 匿名通道退到代理/直连兜底（legs 末跳 @direct 或代理，未走 WARP） */
  fallback: { requests: number; ok: number; fail: number }
  key: { requests: number; ok: number; fail: number }
  other: { requests: number; ok: number; fail: number }
  inferred: number
  generated_at: string
}

export type CallLogRecord = {
  req_id: string
  ts: string
  path?: string
  model?: string
  stream?: boolean
  route_mode?: string
  nodes?: string[]
  events?: CallLogEvent[]
  status: string
  prompt_tokens?: number
  completion_tokens?: number
  duration_ms?: number
  err_msg?: string
  /** 来源标注：空 = 统一网关；否则为独享实例名（S4 聚合读取） */
  source?: string
  tier?: "free" | "paid"
  /** 本次请求命中的厂商 ID（opencode / 自定义插件）；历史记录可能为 kilo */
  vendor?: string
  /** 阶段 O：OpenCode 引擎通道 warp / key；旧记录为空 */
  channel?: 'warp' | 'key'
  /** 上游实际返回的模型（上游可能静默换模型）；旧记录为空 */
  actual_model?: string
  route_verdict?: RouteVerdict
  serving_port?: string
  /** 实际使用的 key 末 4 位；写入侧尚未接线，当前恒为空 */
  key_tail?: string
  /** call_log 结构化字段版本（2 = 含错误分类/池快照）；旧记录无此字段 */
  schema_version?: number
  /** 最后一次上游 HTTP 状态码（网络错误/未拿到响应为 0） */
  upstream_status?: number
  /** 错误大类：pool / rate_limit / quota / auth / upstream / transport / protocol / other */
  error_class?: string
  /** 上游 error.type / error.code（如 rate_limit_exceeded） */
  error_code?: string
  /** 上游错误消息（截断） */
  error_message?: string
  /** 上游 Retry-After 头毫秒值（0 = 未提供） */
  retry_after_ms?: number
  /** 失败时的池快照 */
  pool?: {
    total: number
    available: number
    cooling: number
    bad_quota: number
    bad_auth: number
    bad_link: number
    breaker_open: number
    selected?: string
    selected_state?: string
  }
  /** 本次失败节点的健康状态 */
  node_state?: {
    addr: string
    class?: string
    reason?: string
    bad_count?: number
    cooldown_until?: string
  }
  /** 选路决策快照（reason: healthy/cooldown_fallback/race_win/direct/none…） */
  decision?: {
    node: string
    reason: string
    candidate_count?: number
    available_count?: number
    cooling?: number
    bad_quota?: number
    bad_auth?: number
    breaker_open?: number
  }
  /** 本次请求的结构化尝试链 */
  attempts?: Array<{
    node: string
    status: number
    error_class?: string
    error_code?: string
    duration_ms: number
    retry_after_ms?: number
    reason?: string
  }>
  /** 选路/冷却策略版本戳 */
  policy_ver?: string
}

// ─── 统一网关（实例池） ─────────────────────────────────────────────

export type GatewayStatus = {
  running: boolean
  address: string
  port: number
  api_key: string
  running_instances: number
  total_instances: number
  message: string
  route_mode: 'smart' | 'failover' | 'round_robin'
  free_models: string[]
  free_models_updated_at: number | null
  free_models_error: string | null
}

/** 供应商服务（自定义源 + 插件供应商独立入口，默认 50080） */
export type ProviderServiceStatus = {
  running: boolean
  address: string
  port: number
  api_key: string
  message: string
  /** 当前暴露的模型（自定义源 + 插件） */
  models: string[]
  models_updated_at?: number
  models_error?: string
}

export type RestartPoolResult = {
  stopped: number
  started: number
  freed_ports: number[]
  gateway_running: boolean
  error: string | null
}

// ─── auto 虚拟模型（实例池设置弹层） ─────────────────────────────────────────────

/** auto 模型配置：enabled 开启后 /v1/models 顶部出现虚拟模型（名称默认 auto 可自定义）；勾选（models 白名单）的模型才参与 */
export type AutoModelConfig = {
  enabled: boolean
  /** 虚拟模型对外名称（默认 "auto"，可自定义避免与其它模型名冲突） */
  name?: string
  /** 选择策略：balanced（默认，平滑加权轮询）/ speed（权重≥5 中选最快）/ quality（按权重锁定） */
  strategy?: string
  /** 已勾选参与 auto 的模型展示名白名单（空 = 无候选，调用返回「请先配置」错误） */
  models?: string[]
  weights?: Record<string, number>
  /** 模型展示名 → 上下文上限 token（留空 = 保守默认 200k） */
  context_windows?: Record<string, number>
}

// ─── 实例池链路质量（性能模式 P1/P2） ─────────────────────────────────────────────

/** unknown = 空窗口无探活样本（冷启动，乐观计 100 但不参与竞速） */
export type PoolQualityLevel = 'healthy' | 'degraded' | 'flaky' | 'down' | 'unknown'

export type PoolQualitySample = {
  ok: boolean
  latency_ms: number
  ts: number
  last_error?: string
}

export type PoolQualityRecord = {
  name: string
  port: number
  singbox_port: number
  /** 质量分 0~100（未探测 = 100） */
  score: number
  level: PoolQualityLevel
  success_rate: number
  avg_latency_ms: number
  consecutive_failures: number
  last_probe_ts: number
  /** 最新一次失败原因（探测透传，悬停显示） */
  last_error?: string
  /** 滑动窗口内样本（2026-08-24 问题2：徽标悬浮展示样本数） */
  samples?: PoolQualitySample[]
}

export type PoolQualitySummary = {
  total: number
  probed: number
  healthy: number
  degraded: number
  flaky: number
  down: number
  last_scan_ts: number
  records: PoolQualityRecord[]
}

// ─── 残留进程探测与清除（孤儿实例 / 探针残留） ─────────────────────────────────────────────

export type OrphanProcess = {
  pid: number
  name: string
  /** probe = 探针扫描残留；orphan = 已停止实例残留 */
  category: 'probe' | 'orphan'
  instance?: string
  port?: number
  detail: string
}

export type OrphanScan = {
  total: number
  probe: number
  orphan: number
  items: OrphanProcess[]
}

export type OrphanKillResult = {
  killed: number[]
  errors: Record<string, string>
}

// ─── Token 统计（按实例） ─────────────────────────────────────────────

export type ModelStat = {
  model: string
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

export type GatewayNodeStat = {
  name: string
  addr: string
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

export type SourceStat = {
  name: string
  /** 统计文件存在（false = 历史残留） */
  exists: boolean
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  models: ModelStat[]
}

export type StatsSummary = {
  total_requests: number
  total_prompt_tokens: number
  total_completion_tokens: number
  total_tokens: number
  /** v2.1：按来源统计（当前只有「供应商服务」；实例池已移除） */
  sources: SourceStat[]
  /** 最近一次“重置统计”的时间点（RFC3339）；空 = 从未重置 */
  reset_at?: string
}

export type ResetStatsResult = {
  /** 成功重置的项数（含实例与统一网关） */
  reset_count: number
  /** 清除的「已删除实例」历史统计目录数 */
  deleted_count: number
  /** 失败明细 */
  failed: string[]
  /** 本次重置时间点（RFC3339）；按天视图从该时刻起算 */
  reset_at?: string
}

/** 单日统计（统计页按天查看：按统一网关调用日志聚合） */
export type DayStats = {
  day: string
  total_requests: number
  ok_requests: number
  fail_requests: number
  total_prompt_tokens: number
  total_completion_tokens: number
  total_tokens: number
  by_model: ModelStat[]
  /** 阶段 L E5：后端 stats_day.go 实际不返回该字段（历史契约不一致），保留可选以免运行时崩 */
  by_node?: GatewayNodeStat[]
}

/** 失败原因计数器（阶段7）：节点 → 原因 → 次数 */
export type FailCounts = Record<string, Record<string, number>>

// ─── 订阅（main 功能迁移 M1） ─────────────────────────────────────────────

export type SubscribeNode = {
  name: string
  server: string
  port: number
  node_type: string
  password?: string
  uuid?: string
  cipher?: string
  sni?: string
  network?: string
  ws_path?: string
  flow?: string
  tls: boolean
  raw: string
}

export type SubscribeResult = {
  nodes: SubscribeNode[]
  count: number
}

// T3: 订阅源（多条列表：URL / 自动拉取间隔 / 导入目标）
export type SubscriptionSource = {
  url: string
  interval_min: number
  target: 'solo' | 'pool' | 'pool-only'
  group?: string // 订阅分组名（导入时解析写入；手动指定后固定）
  name_pinned?: boolean // true = 用户手动指定分组名（自动拉取不覆盖）
}

export type SubscriptionTargetLabel = 'solo' | 'pool' | 'pool-only'

// 批量粘贴代理链接导入的结果（vless/vmess/trojan/ss/hy2/http/socks5 等）
export type ImportLinksResult = {
  status: string
  imported: number
  group: string
  /** 被跳过的坏行数（逐行解析时统计） */
  skipped: number
  /** 逐行错误说明（如「第 3 行：不支持的协议 ftp://」） */
  errors?: string[]
}

// 本地代理文件源（用户本机已有的 Clash 配置文件 / 目录）
export type LocalProfileSource = {
  path: string
  group: string
  kind: 'file' | 'dir'
  node_count: number
  last_import?: string
  last_error?: string
}

export type LocalProfileAddResult = {
  status: string
  path: string
  group: string
  imported: number
  files: number
}

export type LocalProfileReloadResult = {
  status: string
  reloaded: number
  total?: number
  imported: number
  files?: number
  group?: string
  results?: { path: string; group: string; imported: number; files: number; error?: string }[]
}

// ─── 健康巡检（main 功能迁移 M2） ─────────────────────────────────────────────

export type HealthRecord = {
  name: string
  healthy: boolean
  last_check_ts: number
  consecutive_failures: number
  last_error?: string
}

export type HealthSummary = {
  total: number
  healthy: number
  unhealthy: number
  records: HealthRecord[]
  last_scan_ts: number
}

// ─── 日志过滤与聚合（main 功能迁移 M4） ─────────────────────────────────────────────

export type CallLogFilter = {
  node?: string
  keyword?: string
  status?: 'ok' | 'error'
  /** 供应商维度 kilo / opencode / custom；空 = 不过滤（kilo 仅历史记录） */
  vendor?: string
  limit?: number
  offset?: number
  from_ts?: string
  to_ts?: string
}

export type CallLogAggregate = {
  instance: string
  total: number
  errors: number
  last_ts: string
}

// ─── HTTP 对接层（core /api/admin/*） ─────────────────────────────

/** 后端基础地址：Web 同源为空；桌面壳可经构建注入 VITE_API_BASE。 */
const API_BASE: string = (import.meta.env?.VITE_API_BASE as string | undefined) ?? ''

async function req<T>(method: string, path: string, body?: unknown, qs?: Record<string, unknown>, opts?: { signal?: AbortSignal }): Promise<T> {
  let url = API_BASE + '/api/admin' + path
  if (qs) {
    const p = new URLSearchParams()
    for (const [k, v] of Object.entries(qs)) {
      if (v !== undefined && v !== null) p.set(k, String(v))
    }
    const s = p.toString()
    if (s) url += '?' + s
  }
  const init: RequestInit = { method, headers: {} }
  if (opts?.signal) init.signal = opts.signal
  if (body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' }
    init.body = JSON.stringify(body)
  }
  const res = await fetch(url, init)
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const j = await res.json()
      if (j && j.error) msg = j.error
    } catch { /* ignore */ }
    throw new Error(msg)
  }
  const ct = res.headers.get('content-type') ?? ''
  if (ct.includes('json')) return (await res.json()) as T
  if (ct.includes('text/html') || res.redirected) {
    // 后端返回登录页/重定向（开启鉴权但前端无登录页）或错误页：不把 HTML 当数据。
    throw new Error('需要登录或会话已过期，请刷新页面重试')
  }
  return (await res.text()) as unknown as T
}

export const api = {
  // 节点
  listNodes: () => req<NodeView[]>('GET', '/nodes'),
  /** 删除订阅缓存节点（外部 Clash 节点只读跳过；main 功能 M5） */
  deleteNode: (name: string) => req<{ removed: number }>('POST', '/nodes/delete', { name }),
  deleteNodes: (names: string[]) => req<{ removed: number }>('POST', '/nodes/delete-batch', { names }),

  // 实例
  listInstances: () => req<Instance[]>('GET', '/instances'),
  /** 手动刷新指定实例的状态（返回这些实例的最新状态） */
  refreshStates: (names: string[]) => req<Instance[]>('POST', '/instances/refresh', { names }),
  addInstance: (name: string, port: number, node: string, password: string) =>
    req<Instance>('POST', '/instances/add', { name, port, node, password }),
  removeInstance: (name: string) => req<void>('POST', '/instances/remove', { name }),
  startInstance: (name: string) => req<void>('POST', '/instances/start', { name }),
  stopInstance: (name: string) => req<void>('POST', '/instances/stop', { name }),
  testInstance: (name: string) => req<TestResult>('POST', '/instances/test', { name }),
  batchAdd: (nodes: BatchAddItem[], basePort?: number, useNodeName?: boolean, namePrefix?: string) =>
    req<BatchAddResult>('POST', '/instances/batch/add', {
      nodes,
      basePort: basePort ?? undefined,
      useNodeName: useNodeName ?? undefined,
      namePrefix: namePrefix ?? undefined,
    }),
  batchStart: (names: string[]) => req<BatchOpResult>('POST', '/instances/batch/start', { names }),
  batchStop: (names: string[]) => req<BatchOpResult>('POST', '/instances/batch/stop', { names }),
  batchDelete: (names: string[]) => req<BatchOpResult>('POST', '/instances/batch/delete', { names }),

  // 端口
  portSuggest: () => req<number>('GET', '/port/suggest'),
  portCheck: (port: number) => req<PortCheckResult>('GET', '/port/check', undefined, { port }),

  // 扫描
  scanStart: (opts?: {
    nodes?: string[]
    apiPort?: number
    socksPort?: number
    timeout?: number
    /** 并发 worker 数（可选，默认后端 8） */
    concurrency?: number
    /** 链式策略：config（默认）/ off（强制直连）/ auto（直连失败后自动经前置） */
    chain?: 'config' | 'off' | 'auto'
  }) =>
    req<ScanProgress>('POST', '/scan/start', {
      nodes: opts?.nodes ?? undefined,
      apiPort: opts?.apiPort ?? undefined,
      socksPort: opts?.socksPort ?? undefined,
      timeout: opts?.timeout ?? undefined,
      concurrency: opts?.concurrency ?? undefined,
      chain: opts?.chain ?? undefined,
    }),
  scanStatus: () => req<ScanProgress>('GET', '/scan/status'),
  scanStop: () => req<ScanProgress>('POST', '/scan/stop'),

  // 配置
  configGet: () => req<ConfigView>('GET', '/config'),
  configSet: (key: string, value: string) => req<void>('POST', '/config/set', { key, value }),
  // 隐私脱敏（供应商服务（默认 30080，可配置为 50080 等）与 40080 免费层共用；当前仅规则引擎）
  redactionGet: () => req<RedactionView>('GET', '/redaction'),
  redactionSave: (cfg: RedactionConfig) => req<RedactionView>('POST', '/redaction', cfg),
  redactionPreview: (text: string, cfg: RedactionConfig) =>
    req<RedactionPreview>('POST', '/redaction/preview', { text, config: cfg }),
  redactionRecords: (params?: {
    days?: number
    limit?: number
    offset?: number
    service?: string
    kind?: string
    q?: string
    blocked?: boolean
  }) => req<RedactionRecordPage>('GET', '/redaction/records', undefined, params),
  redactionRecordsClear: () => req<{ ok: boolean }>('DELETE', '/redaction/records'),
  // 免费层 Bun sidecar：状态 / 环境检查 / 重启
  // 免费层引擎（40080，opencode2api-win）
  freeTierEngineStatus: () => req<FreeTierEngineStatus>('GET', '/free-tier/status'),
  freeTierEngineStart: () => req<FreeTierEngineStatus>('POST', '/free-tier/start'),
  freeTierEngineStop: () => req<FreeTierEngineStatus>('POST', '/free-tier/stop'),
  freeTierEngineRestart: () => req<FreeTierEngineStatus>('POST', '/free-tier/restart'),
  // 异步重启：写完配置立刻返回，引擎在后台重启（WARP 首次注册最长 95s，
  // 同步等会让切换「只使用免费模型」的按钮转圈一分半）。前端靠状态轮询收尾。
  freeTierEngineRestartAsync: () =>
    req<FreeTierEngineStatus>('POST', '/free-tier/restart', undefined, { async: 1 }),
  freeTierEngineWriteConfig: () =>
    req<{ status: string; path: string }>('POST', '/free-tier/config'),
  /**
   * 读 WARP 出口冷却账本。
   *
   * 为什么单独要这个接口：引擎没在 WARP 模式运行时 /healthz 里没有 warp 字段，
   * 于是「冷却中」恒显示 0，而账本里其实压着几十个已烧掉的出口前缀 ——
   * 用户看不到真正的原因（引擎起不来 WARP 池）。
   */
  freeTierWarpCooldown: () => req<WarpCooldownState>('GET', '/free-tier/warp-cooldown'),
  /**
   * 清空 WARP 出口冷却账本。
   *
   * 只清本地出口账本，**不影响上游账号额度**（额度在服务端）。
   * 清完需重启引擎才会重新注册出口（引擎只在启动时读该文件）。
   */
  freeTierResetWarpCooldown: () =>
    req<{ status: string; cleared: number }>('POST', '/free-tier/reset-warp-cooldown'),
  /**
   * 重试 WARP：清除自动降级判定 + 重新打开 WARP 并异步重启引擎。
   *
   * 用于「池空被自动降级为直连」之后想再试一次的场景（比如接上了可用 IPv6）。
   * 不清冷却账本 —— 那些 /64 确实被上游拒过。
   */
  freeTierRetryWarp: () =>
    req<{ status: string; hint: string }>('POST', '/free-tier/retry-warp'),
  freeTierModels: () => req<FreeTierModelsView>('GET', '/free-tier/models'),
  /** 今日稳定性计数：429 / fallback / 流失败（来自引擎 stdout，增量扫描） */
  freeTierStability: () => req<EngineStability>('GET', '/free-tier/stability'),

  freeTierProbe: (model?: string) =>
    req<ModelProbeResponse>('POST', '/free-tier/probe', { model: model ?? '' }),
  diag: () => req<DiagReport>('GET', '/diag'),
  failAggregate: (limit?: number) =>
    req<FailAggregate>('GET', '/fail-aggregate', undefined, { limit: limit ?? undefined }),
  // 调用指标分析（v2.0.0 增补）：只读，数据来自本机 runtime/call-metrics
  metricSummary: (days = 7) =>
    req<MetricSummary>('GET', '/call-metrics/summary', undefined, { days }),
  metricMatrix: (days = 7) =>
    req<MetricMatrix>('GET', '/call-metrics/matrix', undefined, { days }),
  metricKeys: (days = 7) =>
    req<MetricKeyStats>('GET', '/call-metrics/keys', undefined, { days }),
  metricSuggestions: (days = 7) =>
    req<MetricSuggestions>('GET', '/call-metrics/suggestions', undefined, { days }),
  autoModelGet: () => req<AutoModelConfig>('GET', '/auto-model'),
  autoModelSave: (cfg: AutoModelConfig) => req<{ status: string; config: AutoModelConfig }>('POST', '/auto-model', cfg),

  // 自定义模型源（第七页「自定义模型」）：用户自带 key 接入第三方供应商
  customProvidersList: () =>
    req<{ providers: CustomProviderView[]; global_proxy: string }>('GET', '/custom-providers'),
  /** 整表保存（增/改/删一次到位）；编辑时 api_key 留空 = 保留原 key */
  customProvidersSave: (providers: CustomProviderInput[]) =>
    req<{ status: string; providers: CustomProviderView[]; global_proxy: string }>('POST', '/custom-providers/save', { providers }),
  /** 连通测试（不落盘）：拉取模型目录，返回模型列表与延迟。只采样前 3 个 key，拿到目录即停 */
  customProvidersTest: (input: CustomProviderInput, signal?: AbortSignal) =>
    req<CustomProviderTestResult>('POST', '/custom-providers/test', input, undefined, { signal }),
  /** 活性探测：真实拉一次上游目录，刷新健康并返回结果 */
  customProvidersProbe: (id: string) =>
    req<CustomProbeResult>('POST', '/custom-providers/probe', { id }),
  /** 逐 key 运行态（只回末 4 位与状态，不含明文） */
  customProvidersKeys: (id: string) =>
    req<{ id: string; keys: CustomKeyState[]; status: { total: number; available: number } }>(
      'POST', '/custom-providers/keys', { id },
    ),
  /** 手动恢复该源全部 Key（清除禁用/冷却/熔断运行态，立即回到全可用） */
  customProvidersResetKeys: (id: string) =>
    req<{ id: string; status: string; keys_total: number; keys_available: number; keys_cooling: number; keys_auth_cooling: number; keys_circuit_open: number; keys_disabled: number }>('POST', '/custom-providers/reset-keys', { id }),
  /** 清空全部自定义源（含目录磁盘缓存）；内建源与其它数据不受影响 */
  customProvidersClear: () =>
    req<{ status: string; cleared: boolean; providers: CustomProviderView[] }>('POST', '/custom-providers/clear'),

  // 插件式供应商（第七页「自定义模型」插件 tab）：providers/ 目录发现 / 重扫 / 配置保存 / 启停 / 删除
  pluginsList: () => req<PluginListResponse>('GET', '/plugins'),
  pluginsRescan: () => req<PluginListResponse>('POST', '/plugins/rescan'),
  /** 由 core 代开系统浏览器（Tauri WebView 拦截 window.open 的唯一可靠通路） */
  openUrl: (url: string) => req<{ ok: boolean; opened?: string; error?: string }>('POST', '/open-url', { url }),
  pluginSaveConfig: (id: string, providerJSON: string) =>
    req<PluginSaveResponse>('POST', `/plugins/${encodeURIComponent(id)}/config`, { provider_json: providerJSON }),
  pluginToggle: (id: string, enabled: boolean) =>
    req<PluginToggleResponse>('POST', `/plugins/${encodeURIComponent(id)}/toggle`, { enabled }),
  pluginSaveExposedModels: (id: string, exposeAll: boolean, exposedModels: string[]) =>
    req<PluginSaveResponse>('POST', `/plugins/${encodeURIComponent(id)}/exposed-models`, {
      expose_all: exposeAll,
      exposed_models: exposedModels,
    }),
  pluginDelete: (id: string) => req<PluginDeleteResponse>('DELETE', `/plugins/${encodeURIComponent(id)}`),
  pluginRefreshModels: (id: string) =>
    req<PluginSaveResponse>('POST', `/plugins/${encodeURIComponent(id)}/refresh-models`),

  // 订阅（main 功能 M1）：preview 拉取解析、import 建实例、import-pool 仅入缓存
  subscribePreview: (url: string) => req<SubscribeResult>('POST', '/subscribe/preview', { url }),
  subscribeImport: (url: string, joinGateway?: boolean) =>
    req<{ status: string; imported: number }>('POST', '/subscribe/import', { url, join_gateway: joinGateway ?? undefined }),
  subscribeImportPool: (url: string) =>
    req<{ status: string; imported: number }>('POST', '/subscribe/import-pool', { url }),

  // T3: 订阅源列表管理（多条订阅：新增/删除/立即拉取 + 列表）
  subscriptionsList: () => req<{ subscriptions: SubscriptionSource[] }>('GET', '/subscriptions'),
  subscriptionsCount: (url: string) =>
    req<{ group: string; running: number; stopped: number }>('GET', `/subscriptions/count?url=${encodeURIComponent(url)}`),
  // T3/P3: 新增订阅 = 保存源 + 立即导入节点池；返回 imported/target（拉取失败时 error 非空、
  // 源已保存）。target 可选，默认 'pool-only'（2026-08-16 决策：订阅导入一律只进节点池）。
  // name 可选：手动指定分组名（固定，自动拉取不覆盖）。
  subscriptionsAdd: (url: string, intervalMin: number, target?: SubscriptionTargetLabel, name?: string) =>
    req<SubscriptionImportResult>('POST', '/subscriptions/add', {
      url,
      interval_min: intervalMin,
      target: target ?? 'pool-only',
      name: name ?? undefined,
    }),
  subscriptionsDelete: (url: string) =>
    req<{ status: string; removed: boolean; group: string; running: number; stopped: number; released?: number; removed_nodes?: number; instances?: string[] }>(
      'POST',
      '/subscriptions/delete',
      { url },
    ),
  // name 可选：非空则先固定该源分组名再立即拉取（仅导入节点池）。
  // force=true 越过删除保护闸（用户在「节点骤减」确认弹窗点「仍要刷新」时）。
  subscriptionsImport: (url: string, name?: string, force?: boolean) =>
    req<SubscriptionImportResult>('POST', '/subscriptions/import', {
      url,
      name: name ?? undefined,
      force: force ?? undefined,
    }),

  // 批量粘贴代理链接导入（vless/vmess/trojan/ss/hy2/http/socks5 等；group 留空自动「手动导入N」）
  subscriptionsImportLinks: (text: string, group?: string) =>
    req<ImportLinksResult>('POST', '/subscriptions/import-links', {
      text,
      group: group ?? undefined,
    }),

  // 本地代理文件导入（Clash YAML 单文件 / 目录；导入后节点进订阅缓存，与订阅节点同源）
  localProfilesList: () => req<{ sources: LocalProfileSource[] }>('GET', '/local-profiles'),
  localProfilesAdd: (path: string, group?: string) =>
    req<LocalProfileAddResult>('POST', '/local-profiles/add', { path, group: group ?? undefined }),
  localProfilesRemove: (path: string) =>
    req<{ status: string; removed: boolean; removed_nodes: number }>('POST', '/local-profiles/remove', { path }),
  /** path 留空 = 重载全部源 */
  localProfilesReload: (path?: string) =>
    req<LocalProfileReloadResult>('POST', '/local-profiles/reload', { path: path ?? undefined }),

  // 开机自启：由 Go core 承载（写 Windows 注册表），经 HTTP 调用
  autostartGet: async (): Promise<boolean> => {
    const r = await req<{ enabled: boolean }>('GET', '/autostart')
    return r.enabled
  },
  autostartSet: (enabled: boolean) => req<void>('POST', '/autostart/set', { enabled }),

  // 二进制信息
  getBinariesInfo: () => req<BinariesInfo>('GET', '/binaries'),

  // Token 统计（按实例）
  getStats: () => req<StatsSummary>('GET', '/stats'),
  /** 失败原因计数（阶段7：节点 × 原因，内存态·重启清零） */
  failStats: () => req<{ fail_counts: FailCounts }>('GET', '/fail-stats'),
  /** 按天统计（date=YYYY-MM-DD，空=全量；按统一网关 + 独享实例调用日志聚合） */
  statsByDay: (date?: string) => req<DayStats>('GET', '/stats/by-day', undefined, { date: date ?? undefined }),
  /** 重置全部 Token 统计（clearDeleted=同时清除已删除节点历史统计） */
  resetStats: (clearDeleted?: boolean) =>
    req<ResetStatsResult>('POST', '/stats/reset', undefined, { clearDeleted: clearDeleted ?? undefined }),

  // 全流程调用日志（limit 省略或 0 = 全部历史）
  getCallLog: (limit?: number) =>
    req<CallLogRecord[]>('GET', '/call-log', undefined, { limit: limit ?? undefined }),
  /** 清空全部调用日志 */
  clearCallLog: () => req<void>('POST', '/call-log/clear'),
  /** 过滤查询日志（main 功能 M4） */
  callLogFiltered: (filter: CallLogFilter) => req<CallLogRecord[]>('POST', '/call-log/filtered', filter),
  /** 按节点组合聚合日志（main 功能 M4） */
  callLogAggregate: () => req<CallLogAggregate[]>('GET', '/call-log/aggregate'),
  /** 阶段 O：OpenCode 引擎通道分布（WARP 匿名 / key），只读现算 */
  channelStats: () => req<ChannelStats>('GET', '/channel-stats'),

  // 健康巡检（main 功能 M2）
  healthCheck: () => req<HealthSummary>('POST', '/health/check'),
  healthSummary: () => req<HealthSummary>('GET', '/health/summary'),

  // 统一网关（实例池）
  gatewayStatus: () => req<GatewayStatus>('GET', '/gateway/status'),
  /** 强制同步刷新网关免费模型目录（绕过 10s/60s 节流，结果随响应返回；2026-08-24 问题1） */
  gatewayModelsRefresh: () => req<GatewayStatus>('POST', '/gateway/models/refresh'),
  gatewaySetRouteMode: (mode: 'smart' | 'failover' | 'round_robin') =>
    req<void>('POST', '/gateway/route-mode', { mode }),
  gatewayStop: () => req<void>('POST', '/gateway/stop'),
  setJoinGateway: (name: string, join: boolean) =>
    req<void>('POST', '/instances/join-gateway', { name, join }),

  // 供应商服务（自定义源 + 插件供应商独立入口，默认 50080）
  providerServiceStatus: () => req<ProviderServiceStatus>('GET', '/provider-service'),
  providerServiceStart: () => req<ProviderServiceStatus>('POST', '/provider-service/start'),
  providerServiceStop: () => req<ProviderServiceStatus>('POST', '/provider-service/stop'),
  providerServiceModelsRefresh: () => req<ProviderServiceStatus>('POST', '/provider-service/models/refresh'),

  // 一键重启实例池（全停→强制清端口→全启→网关同步）
  restartPool: () => req<RestartPoolResult>('POST', '/pool/restart'),

  // 实例池链路质量（性能模式 P1）：汇总视图 + 手动触发一轮探活
  poolQuality: () => req<PoolQualitySummary>('GET', '/pool/quality'),
  poolQualityProbe: () => req<PoolQualitySummary>('POST', '/pool/quality/probe'),

  // 残留进程：探测占着进程但未使用的节点/实例/探针 + 按 PID 一键清除
  orphanScan: () => req<OrphanScan>('GET', '/processes/orphans'),
  orphanKill: (pids: number[]) => req<OrphanKillResult>('POST', '/processes/orphans/kill', { pids }),

  // 清除数据（1=运行数据, 2=+实例记录, 3=全部重置）
  dataClean: (level: 1 | 2 | 3) => req<void>('POST', '/data/clean', { level }),

  // Clash 外部控制接管 WARP 注册源
  clashRegPreview: (url: string, secret: string) =>
    req<ClashRegPreview>('POST', '/clash-reg/preview', { url, secret }),
  clashRegApply: (body: ClashRegApplyReq) =>
    req<ClashRegApplyResult>('POST', '/clash-reg/apply', body),
  clashRegStop: () => req<{ status: string }>('POST', '/clash-reg/stop', {}),
  clashRegStatus: () => req<ClashRegStatus>('GET', '/clash-reg/status'),
  /** 直连起步自检：本机不经代理能否访问上游 + 出口 IP（引导卡用）。 */
  freeTierDirectProbe: () => req<DirectProbeResult>('GET', '/free-tier/direct-probe'),
}

export type DirectProbeResult = {
  reachable: boolean
  egress_ip?: string
  latency_ms: number
  error?: string
}

// ─── Clash 外部控制接管 WARP 注册源（/api/admin/clash-reg/*） ─────────

export type ClashRegNode = {
  name: string
  type: string
  server: string
  port: number
  udp: boolean
  ip: string
  cf: boolean
  delay: number
  alive: boolean
  /** 与订阅节点同规则指纹；为空表示未补全 server，勾选不可用 */
  fingerprint?: string
}

export type ClashRegPreviewSummary = {
  total: number
  unique_ip: number
  valid: number
  cf: number
}

export type ClashRegPreview = {
  nodes: ClashRegNode[]
  summary: ClashRegPreviewSummary
  error?: string
}

export type ClashRegApplyReq = {
  url: string
  secret: string
  count?: number
  exclude_cf?: boolean
  udp_only?: boolean
  restart?: boolean
  subscription_content?: string
  /** 勾选的节点指纹（顺序即优先级）；空 = 自动选源 */
  selected?: string[]
}

export type ClashRegApplyResult = {
  status: string
  imported: number
  slots: { port: number; ip: string; alive: boolean }[]
  engine_restarted: boolean
  note: string
}

export type ClashRegSlot = {
  port: number
  ip: string
  delay: number
  alive: boolean
  fail: number
}

export type ClashRegStatus = {
  enabled: boolean
  url_set: boolean
  last_sync: string
  node_count: number
  slots: ClashRegSlot[]
  warning?: string
}

// ─── 更新链加速（v2.2.1）：清单预热 + 下载失败换源回报 ──────────────────
// 与 40099 的壳专用清单服务分离：这里走面板同源 40000（会话鉴权），避免 WebView 跨源。
export type UpdateMirrorFailReport = { ok: boolean; blocked: string; blocked_applied: boolean }

export const updateApi = {
  /** 后台预热本机平台的更新清单（立即返回，去重由后端单飞保证）。 */
  refreshManifest: () => req<{ ok: boolean; queued: boolean }>('POST', '/update/manifest/refresh'),
  /** 安装包下载失败回报：后端拉黑上次下发的镜像主机，下次清单改写自然换源。 */
  reportMirrorFail: () => req<UpdateMirrorFailReport>('POST', '/update/mirror-fail'),
}
