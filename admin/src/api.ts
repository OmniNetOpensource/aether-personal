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

// TimelineSubagentSchema 是 Main 的 subagent 工具调用关联的子代理状态与用量摘要。
export const TimelineSubagentSchema = Schema.Struct({
  id: Schema.String,
  title: Schema.String,
  status: Schema.String,
  error: Schema.optional(Schema.String),
  started_at: Schema.String,
  finished_at: Schema.optional(Schema.String),
  steps_count: Schema.Number,
  input_tokens: Schema.Number,
  output_tokens: Schema.Number,
  cost: Schema.NullOr(Schema.String),
  cost_steps: Schema.Number,
});
export type TimelineSubagent = typeof TimelineSubagentSchema.Type;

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
  subagent: Schema.optional(TimelineSubagentSchema),
});
export type TimelineToolCall = typeof TimelineToolCallSchema.Type;

// TimelineItemSchema 是运行过程的一个消息节点。
export const TimelineItemSchema = Schema.Struct({
  type: Schema.String,
  at: Schema.String,
  id: Schema.optional(Schema.String),
  sequence: Schema.optional(Schema.Number),
  role: Schema.optional(Schema.String),
  sender: Schema.optional(Schema.NullOr(Schema.String)),
  is_summary: Schema.optional(Schema.Boolean),
  name: Schema.optional(Schema.String),
  text: Schema.optional(Schema.String),
  image_count: Schema.optional(Schema.Number),
  images: Schema.optional(Schema.Array(Schema.String)),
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

export const TimelineSchema = Schema.Struct({
  items: Schema.Array(TimelineItemSchema),
  next_cursor: Schema.NullOr(Schema.String),
  system_prompt: Schema.NullOr(Schema.Struct({ text: Schema.String })),
  subagent: Schema.optional(TimelineSubagentSchema),
});
export type Timeline = typeof TimelineSchema.Type;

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

export const outcomeLabels: Record<string, string> = {
  processing: '处理中',
  running: '运行中',
  completed: '已完成',
  cancelled: '已取消',
  idle: '空闲',
  failed: '失败',
};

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
