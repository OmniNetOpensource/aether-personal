// 本文件是管理看板的纯 Effect 数据层：用 Schema 定义后端观测接口结构、用 TaggedError 分流认证与请求错误，并提供共用格式化工具。

import { Cause, Context, Data, Effect, Layer, Option, Schema } from 'effect';
import { FetchHttpClient, HttpClient, HttpClientRequest } from 'effect/http';

// ---- 类型化错误 ----

export class AdminAuthError extends Data.TaggedError('AdminAuthError')<{
  readonly message: string;
}> {}

export class AdminHttpError extends Data.TaggedError('AdminHttpError')<{
  readonly status: number;
  readonly message: string;
}> {}

export class AdminNetworkError extends Data.TaggedError('AdminNetworkError')<{
  readonly message: string;
  readonly cause?: unknown;
}> {}

export class AdminDecodeError extends Data.TaggedError('AdminDecodeError')<{
  readonly message: string;
  readonly cause?: unknown;
}> {}

export type AdminError = AdminAuthError | AdminHttpError | AdminNetworkError | AdminDecodeError;

// formatAdminCause 将 Effect Cause 转换为适合管理看板直接展示的中文提示。
export function formatAdminCause(
  cause: Cause.Cause<unknown>,
  fallback = '加载失败，请稍后重试。',
): string {
  const failure = Cause.findErrorOption(cause);
  const value = Option.isSome(failure) ? failure.value : Cause.squash(cause);
  if (typeof value === 'object' && value !== null && 'message' in value) {
    const message = (value as { readonly message?: unknown }).message;
    if (typeof message === 'string' && message.trim()) return message;
  }
  return fallback;
}

// ---- 后端返回的数据 Schema（与 backend/internal/httpapi 的管理接口一一对应） ----

export const SnapshotUserSchema = Schema.Struct({
  id: Schema.String,
  username: Schema.String,
  created_at: Schema.String,
});
export type SnapshotUser = typeof SnapshotUserSchema.Type;

export const SnapshotAgentSchema = Schema.Struct({
  user_id: Schema.String,
  username: Schema.String,
  status: Schema.String,
});
export type SnapshotAgent = typeof SnapshotAgentSchema.Type;

// SnapshotUsageSchema 是当前筛选窗口内的步骤用量与费用汇总。
export const SnapshotUsageSchema = Schema.Struct({
  steps_count: Schema.Number,
  compact_steps: Schema.Number,
  failed_steps: Schema.Number,
  input_tokens: Schema.Number,
  cached_input_tokens: Schema.Number,
  cached_measured_input_tokens: Schema.Number,
  cached_steps: Schema.Number,
  output_tokens: Schema.Number,
  cost: Schema.NullOr(Schema.String),
  cost_steps: Schema.Number,
});
export type SnapshotUsage = typeof SnapshotUsageSchema.Type;

export const SnapshotSchema = Schema.Struct({
  generated_at: Schema.String,
  users: Schema.Struct({ items: Schema.Array(SnapshotUserSchema) }),
  agents: Schema.Struct({ items: Schema.Array(SnapshotAgentSchema) }),
  usage: Schema.optional(SnapshotUsageSchema),
});
export type Snapshot = typeof SnapshotSchema.Type;

// TimelineUsageSchema 是时间线上模型回复或压缩摘要节点关联的单步消耗。
export const TimelineUsageSchema = Schema.Struct({
  model: Schema.String,
  purpose: Schema.String,
  input_tokens: Schema.NullOr(Schema.Number),
  cached_input_tokens: Schema.NullOr(Schema.Number),
  output_tokens: Schema.NullOr(Schema.Number),
  cost: Schema.NullOr(Schema.String),
});
export type TimelineUsage = typeof TimelineUsageSchema.Type;

export const TimelineToolCallSchema = Schema.Struct({
  id: Schema.String,
  name: Schema.String,
  arguments: Schema.String,
});
export type TimelineToolCall = typeof TimelineToolCallSchema.Type;

// TimelineFileSchema 描述时间线消息中随 parts 保存的文件或图片附件及其临时 R2 签名链接。
export const TimelineFileSchema = Schema.Struct({
  kind: Schema.String,
  name: Schema.String,
  size: Schema.Number,
  mime_type: Schema.String,
  url: Schema.optional(Schema.String),
  download_url: Schema.optional(Schema.String),
});
export type TimelineFile = typeof TimelineFileSchema.Type;

// TimelineItemSchema 是运行过程的一个消息节点。
export const TimelineItemSchema = Schema.Struct({
  type: Schema.String,
  at: Schema.String,
  id: Schema.optional(Schema.String),
  step_id: Schema.optional(Schema.String),
  sequence: Schema.optional(Schema.Number),
  role: Schema.optional(Schema.String),
  sender: Schema.optional(Schema.NullOr(Schema.String)),
  is_summary: Schema.optional(Schema.Boolean),
  name: Schema.optional(Schema.String),
  text: Schema.optional(Schema.String),
  image_count: Schema.optional(Schema.Number),
  images: Schema.optional(Schema.Array(Schema.String)),
  files: Schema.optional(Schema.Array(TimelineFileSchema)),
  reasoning: Schema.optional(
    Schema.Struct({
      state: Schema.String,
      text: Schema.optional(Schema.String),
    }),
  ),
  tool_calls: Schema.optional(Schema.Array(TimelineToolCallSchema)),
  tool_call_id: Schema.optional(Schema.String),
  truncated: Schema.optional(Schema.Boolean),
  usage: Schema.optional(TimelineUsageSchema),
});
export type TimelineItem = typeof TimelineItemSchema.Type;

// TimelineDeploymentSchema 描述同时间窗口内验收通过的一次生产发布记录，供运行过程展示重新发布标记。
export const TimelineDeploymentSchema = Schema.Struct({
  id: Schema.String,
  revision: Schema.String,
  summary: Schema.optional(Schema.String),
  deployed_at: Schema.String,
});
export type TimelineDeployment = typeof TimelineDeploymentSchema.Type;

export const TimelineSchema = Schema.Struct({
  items: Schema.Array(TimelineItemSchema),
  deployments: Schema.optional(Schema.Array(TimelineDeploymentSchema)),
  next_cursor: Schema.NullOr(Schema.String),
});
export type Timeline = typeof TimelineSchema.Type;

// AnalyticsSummarySchema 汇总使用统计筛选窗口内的核心活跃指标。
export const AnalyticsSummarySchema = Schema.Struct({
  total_events: Schema.Number,
  active_users: Schema.Number,
  total_users: Schema.Number,
  active_sessions: Schema.Number,
  pwa_events: Schema.Number,
  mobile_events: Schema.Number,
});
export type AnalyticsSummary = typeof AnalyticsSummarySchema.Type;

export const AnalyticsFeatureSchema = Schema.Struct({
  event_name: Schema.String,
  events_count: Schema.Number,
  users_count: Schema.Number,
  last_occurred_at: Schema.String,
});
export type AnalyticsFeature = typeof AnalyticsFeatureSchema.Type;

export const AnalyticsHourSchema = Schema.Struct({
  hour: Schema.Number,
  events_count: Schema.Number,
  users_count: Schema.Number,
});
export type AnalyticsHour = typeof AnalyticsHourSchema.Type;

export const AnalyticsDaySchema = Schema.Struct({
  day: Schema.String,
  events_count: Schema.Number,
  users_count: Schema.Number,
});
export type AnalyticsDay = typeof AnalyticsDaySchema.Type;

export const AnalyticsUsageModelSchema = Schema.Struct({
  model: Schema.String,
  steps_count: Schema.Number,
  failed_steps: Schema.Number,
  input_tokens: Schema.Number,
  cached_input_tokens: Schema.Number,
  cached_measured_input_tokens: Schema.Number,
  cached_steps: Schema.Number,
  output_tokens: Schema.Number,
  cost: Schema.NullOr(Schema.String),
  cost_steps: Schema.Number,
});
export type AnalyticsUsageModel = typeof AnalyticsUsageModelSchema.Type;

export const AnalyticsUsageDaySchema = Schema.Struct({
  day: Schema.String,
  steps_count: Schema.Number,
  input_tokens: Schema.Number,
  cached_input_tokens: Schema.Number,
  output_tokens: Schema.Number,
  cost: Schema.NullOr(Schema.String),
  cost_steps: Schema.Number,
});
export type AnalyticsUsageDay = typeof AnalyticsUsageDaySchema.Type;

export const AnalyticsUserSchema = Schema.Struct({
  user_id: Schema.String,
  username: Schema.String,
  events_count: Schema.Number,
  active_days: Schema.Number,
  top_event_name: Schema.String,
  last_occurred_at: Schema.String,
  steps_count: Schema.Number,
  input_tokens: Schema.Number,
  cached_input_tokens: Schema.Number,
  output_tokens: Schema.Number,
  cost: Schema.NullOr(Schema.String),
  cost_steps: Schema.Number,
});
export type AnalyticsUser = typeof AnalyticsUserSchema.Type;

// AnalyticsSchema 是管理看板「使用统计」接口的完整聚合响应。
export const AnalyticsSchema = Schema.Struct({
  generated_at: Schema.String,
  from: Schema.String,
  to: Schema.String,
  tz: Schema.String,
  summary: AnalyticsSummarySchema,
  usage: SnapshotUsageSchema,
  usage_models: Schema.Array(AnalyticsUsageModelSchema),
  usage_daily: Schema.Array(AnalyticsUsageDaySchema),
  features: Schema.Array(AnalyticsFeatureSchema),
  hourly: Schema.Array(AnalyticsHourSchema),
  daily: Schema.Array(AnalyticsDaySchema),
  users: Schema.Array(AnalyticsUserSchema),
});
export type AnalyticsReport = typeof AnalyticsSchema.Type;

// MemoryFileSummarySchema 描述用户记忆目录树中的单文件元信息。
export const MemoryFileSummarySchema = Schema.Struct({
  path: Schema.String,
  chars: Schema.Number,
  bytes: Schema.Number,
  updated_at: Schema.String,
});
export type MemoryFileSummary = typeof MemoryFileSummarySchema.Type;

// MemoryListSchema 对应 GET /admin/memories 返回的文件清单与单文件字符上限策略。
export const MemoryListSchema = Schema.Struct({
  user_id: Schema.String,
  max_file_chars: Schema.Number,
  warn_file_chars: Schema.Number,
  files: Schema.Array(MemoryFileSummarySchema),
});
export type MemoryList = typeof MemoryListSchema.Type;

// MemoryFileSchema 对应 GET /admin/memories/file 返回的单文件完整正文与元信息。
export const MemoryFileSchema = Schema.Struct({
  user_id: Schema.String,
  path: Schema.String,
  content: Schema.String,
  chars: Schema.Number,
  bytes: Schema.Number,
  updated_at: Schema.String,
});
export type MemoryFile = typeof MemoryFileSchema.Type;

// SkillSourceSchema 标识 Skill 来源（内置只读或用户个人创建）。
export const SkillSourceSchema = Schema.Literals(['builtin', 'personal']);
export type SkillSource = typeof SkillSourceSchema.Type;

// SkillSummarySchema 描述管理看板列表中单个 Skill 的摘要元数据。
export const SkillSummarySchema = Schema.Struct({
  slug: Schema.String,
  name: Schema.String,
  description: Schema.String,
  source: SkillSourceSchema,
  enabled: Schema.Boolean,
  created_at: Schema.NullOr(Schema.String),
  updated_at: Schema.NullOr(Schema.String),
});
export type SkillSummary = typeof SkillSummarySchema.Type;

// AdminSkillListSchema 对应 GET /admin/skills 返回的指定账号全部内置与个人 Skills 清单。
export const AdminSkillListSchema = Schema.Struct({
  user_id: Schema.String,
  skills: Schema.Array(SkillSummarySchema),
});
export type AdminSkillList = typeof AdminSkillListSchema.Type;

// SkillDetailSchema 对应 GET /admin/skills/detail 返回的单个 Skill 完整详情与正文。
export const SkillDetailSchema = Schema.Struct({
  slug: Schema.String,
  name: Schema.String,
  description: Schema.String,
  source: SkillSourceSchema,
  enabled: Schema.Boolean,
  created_at: Schema.NullOr(Schema.String),
  updated_at: Schema.NullOr(Schema.String),
  content: Schema.String,
});
export type SkillDetail = typeof SkillDetailSchema.Type;

// AdminPromptSectionSchema 描述系统提示词单个模块分区或运行时辅助提示词的正文与体量指标。
export const AdminPromptSectionSchema = Schema.Struct({
  key: Schema.String,
  group: Schema.Literals(['main', 'aux']),
  title: Schema.String,
  description: Schema.String,
  meta: Schema.String,
  active: Schema.Boolean,
  text: Schema.String,
  chars: Schema.Number,
  bytes: Schema.Number,
  lines: Schema.Number,
});
export type AdminPromptSection = typeof AdminPromptSectionSchema.Type;

// AdminSystemPromptSchema 对应 GET /admin/system-prompt 返回的系统提示词完整观测快照。
export const AdminSystemPromptSchema = Schema.Struct({
  user_id: Schema.NullOr(Schema.String),
  username: Schema.String,
  has_collector: Schema.Boolean,
  has_archived_history: Schema.Boolean,
  builtin_skills_count: Schema.Number,
  personal_skills_count: Schema.Number,
  full_text: Schema.String,
  full_chars: Schema.Number,
  full_bytes: Schema.Number,
  full_lines: Schema.Number,
  sections: Schema.Array(AdminPromptSectionSchema),
  auxiliary: Schema.Array(AdminPromptSectionSchema),
});
export type AdminSystemPrompt = typeof AdminSystemPromptSchema.Type;

// CollectorPolicySchema 描述当前后端生效的采集决策模型与累积唤醒阈值。
export const CollectorPolicySchema = Schema.Struct({
  decision_model: Schema.String,
  triage_threshold: Schema.Number,
  max_wait_seconds: Schema.Number,
  max_pending_runes: Schema.Number,
  max_pending_count: Schema.Number,
});
export type CollectorPolicy = typeof CollectorPolicySchema.Type;

// CollectorSummarySchema 汇总当前待处理队列与近 24 小时分流投递统计。
export const CollectorSummarySchema = Schema.Struct({
  pending_count: Schema.Number,
  untriaged_count: Schema.Number,
  deferred_count: Schema.Number,
  retrying_count: Schema.Number,
  pending_runes: Schema.Number,
  oldest_pending_at: Schema.NullOr(Schema.String),
  events_24h: Schema.Number,
  delivered_24h: Schema.Number,
  urgent_24h: Schema.Number,
  fallback_24h: Schema.Number,
});
export type CollectorSummary = typeof CollectorSummarySchema.Type;

// CollectorSourceSchema 描述近 30 天内单个采集来源的总量与待处理数。
export const CollectorSourceSchema = Schema.Struct({
  source: Schema.String,
  total_count: Schema.Number,
  pending_count: Schema.Number,
  last_occurred_at: Schema.String,
});
export type CollectorSource = typeof CollectorSourceSchema.Type;

// CollectorTokenSchema 只读描述一枚采集令牌的归属账号与最近上报时间。
export const CollectorTokenSchema = Schema.Struct({
  id: Schema.String,
  user_id: Schema.String,
  username: Schema.String,
  name: Schema.String,
  last_used_at: Schema.NullOr(Schema.String),
  created_at: Schema.String,
});
export type CollectorToken = typeof CollectorTokenSchema.Type;

// CollectorEventSchema 对应管理看板中单条外部采集事件及其决策与投递审计字段。
export const CollectorEventSchema = Schema.Struct({
  id: Schema.String,
  user_id: Schema.String,
  username: Schema.String,
  source: Schema.String,
  app: Schema.String,
  channel: Schema.String,
  sender: Schema.String,
  body: Schema.String,
  metadata: Schema.Record(Schema.String, Schema.Unknown),
  external_id: Schema.String,
  occurred_at: Schema.String,
  received_at: Schema.String,
  status: Schema.String,
  triaged_at: Schema.NullOr(Schema.String),
  triage_attempts: Schema.Number,
  triage_retry_at: Schema.NullOr(Schema.String),
  triage_model: Schema.NullOr(Schema.String),
  triage_decision: Schema.NullOr(Schema.String),
  triage_category: Schema.NullOr(Schema.String),
  triage_score: Schema.NullOr(Schema.Number),
  triage_confidence: Schema.NullOr(Schema.Number),
  delivered_at: Schema.NullOr(Schema.String),
  trigger_sequence: Schema.NullOr(Schema.Number),
  delivery_reason: Schema.NullOr(Schema.String),
});
export type CollectorEvent = typeof CollectorEventSchema.Type;

// AdminCollectorSchema 对应 GET /admin/collector 返回的完整只读观测响应。
export const AdminCollectorSchema = Schema.Struct({
  generated_at: Schema.String,
  policy: CollectorPolicySchema,
  summary: CollectorSummarySchema,
  sources: Schema.Array(CollectorSourceSchema),
  tokens: Schema.Array(CollectorTokenSchema),
  items: Schema.Array(CollectorEventSchema),
  next_cursor: Schema.NullOr(Schema.String),
});
export type AdminCollectorReport = typeof AdminCollectorSchema.Type;

// ---- 同源 /api 请求服务（由 Cloudflare Access 统一鉴权，浏览器自动携带会话 Cookie） ----

export type AdminJsonDecoder<A = unknown> = Schema.Decoder<A, never>;

// AdminApi 封装全部经 /api 代理的管理接口只读请求，统一做状态码映射与 Schema 解码。
export class AdminApi extends Context.Service<
  AdminApi,
  {
    readonly getJson: <S extends AdminJsonDecoder>(
      path: string,
      schema: S,
    ) => Effect.Effect<S['Type'], AdminError>;
  }
>()('@aether-admin/AdminApi') {}

// statusError 将非 2xx HTTP 状态码映射为结构化的领域错误与中文文案。
function statusError(status: number): AdminAuthError | AdminHttpError {
  if (status === 401 || status === 403) {
    return new AdminAuthError({
      message: 'Cloudflare Access 会话已失效或无权限，请刷新页面重新认证。',
    });
  }
  const message =
    status === 429
      ? '请求过于频繁，请稍后重试。'
      : status === 502 || status === 503
        ? '暂时无法连接后端，请检查服务状态。'
        : status === 400
          ? '请求未通过校验，请检查筛选条件。'
          : '加载失败，请稍后重试。';
  return new AdminHttpError({ status, message });
}

const BrowserHttpClientLive = FetchHttpClient.layer.pipe(
  Layer.provide(Layer.succeed(HttpClient.TracerPropagationEnabled, false)),
);

// AdminApiLive 组合浏览器 FetchHttpClient，提供管理接口只读请求能力。
export const AdminApiLive = Layer.effect(
  AdminApi,
  Effect.gen(function* () {
    const httpClient = yield* HttpClient.HttpClient;

    const getJson = <S extends AdminJsonDecoder>(
      path: string,
      schema: S,
    ): Effect.Effect<S['Type'], AdminError> =>
      Effect.gen(function* () {
        const request = HttpClientRequest.make('GET')(`/api${path}`);
        const response = yield* httpClient.execute(request).pipe(
          Effect.timeoutOrElse({
            duration: '20 seconds',
            orElse: () =>
              Effect.fail(new AdminNetworkError({ message: '请求超时，请检查服务状态。' })),
          }),
          Effect.catchTag('HttpClientError', (cause) =>
            Effect.fail(
              new AdminNetworkError({ message: '暂时无法连接后端，请检查服务状态。', cause }),
            ),
          ),
        );

        if (response.status < 200 || response.status >= 300) {
          return yield* Effect.fail(statusError(response.status));
        }
        const payload = yield* response.json.pipe(
          Effect.mapError(
            (cause) => new AdminDecodeError({ message: '响应数据格式无效。', cause }),
          ),
        );
        return yield* Schema.decodeUnknownEffect(schema)(payload).pipe(
          Effect.mapError(
            (cause) => new AdminDecodeError({ message: '响应数据格式无效。', cause }),
          ),
        );
      });

    return AdminApi.of({ getJson });
  }),
).pipe(Layer.provide(BrowserHttpClientLive));

// ---- 全看板共用的显示格式化 ----

export const formatNumber = (value: number | null | undefined) =>
  new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 0 }).format(value ?? 0);
export const formatCompact = (value: number | null | undefined) =>
  new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(value ?? 0);
export const formatTime = (value: string | null | undefined) =>
  value
    ? new Date(value).toLocaleString('zh-CN', {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
      })
    : '—';
export const formatMoney = (value: string | number | null | undefined, compact = false) => {
  if (value == null) return '未知';
  const amount = Number(value);
  const digits = compact && Math.abs(amount) >= 1 ? [2, 4] : [4, 6];
  return `$${amount.toLocaleString('en-US', {
    minimumFractionDigits: digits[0],
    maximumFractionDigits: digits[1],
  })}`;
};
export const shortModel = (value: string | null | undefined) => {
  if (!value) return '未知';
  const withoutProvider = value.replace(/^(?:provider:[0-9a-f-]+:|chatgpt:|gemini:)/i, '');
  return withoutProvider.split('/').slice(1).join('/') || withoutProvider;
};

// formatCacheRate 计算单步缓存命中率百分比文本；未统计缓存时返回 null。
export function formatCacheRate(usage: TimelineUsage): string | null {
  if (usage.input_tokens == null || usage.cached_input_tokens == null || usage.input_tokens <= 0) {
    return null;
  }
  return `${Math.round((usage.cached_input_tokens / usage.input_tokens) * 100)}%`;
}

// formatFileSize 将字节数格式化为紧凑的 B / KB / MB 文本，供时间线附件卡片展示。
export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// formatRelativeTime 将时间戳格式化为易扫视的中文相对时间（如「3 分钟前」「昨天」），超过 7 天展示月日。
export function formatRelativeTime(value: string | null | undefined): string {
  if (!value) return '—';
  const target = new Date(value);
  const diffMs = Date.now() - target.getTime();
  if (Number.isNaN(diffMs)) return '—';
  const diffMin = Math.floor(diffMs / 60_000);
  if (diffMin < 1) return '刚刚';
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return `${diffHour} 小时前`;
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay === 1) return '昨天';
  if (diffDay < 7) return `${diffDay} 天前`;
  return target.toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' });
}
