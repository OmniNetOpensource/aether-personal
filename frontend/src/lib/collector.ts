// 本文件用 Effect Schema 与 ApiClient 封装外部消息采集令牌的查询、签发与撤销接口。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';

// CollectorTokenSummarySchema 描述当前账号名下的一枚已签发采集令牌，不含明文。
export const CollectorTokenSummarySchema = Schema.Struct({
  id: Schema.String,
  name: Schema.String,
  created_at: Schema.String,
  last_used_at: Schema.NullOr(Schema.String),
});
export type CollectorTokenSummary = typeof CollectorTokenSummarySchema.Type;

// CollectorTokensPayloadSchema 返回当前部署的事件上报地址与该用户的全部采集令牌。
export const CollectorTokensPayloadSchema = Schema.Struct({
  ingest_url: Schema.String,
  tokens: Schema.Array(CollectorTokenSummarySchema),
});
export type CollectorTokensPayload = typeof CollectorTokensPayloadSchema.Type;

// CreatedCollectorTokenSchema 返回新签发的一次性令牌明文、上报地址及对应记录。
export const CreatedCollectorTokenSchema = Schema.Struct({
  token: Schema.String,
  ingest_url: Schema.String,
  item: CollectorTokenSummarySchema,
});
export type CreatedCollectorToken = typeof CreatedCollectorTokenSchema.Type;

// fetchCollectorTokensEffect 获取当前用户的事件上报地址与已创建采集令牌清单。
export function fetchCollectorTokensEffect(
  token: string,
): Effect.Effect<CollectorTokensPayload, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/collector/tokens', token, CollectorTokensPayloadSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '暂时无法读取消息采集令牌，请稍后重试',
    });
  });
}

// createCollectorTokenEffect 签发一枚新的采集令牌，明文仅在本次响应中返回一次。
export function createCollectorTokenEffect(
  token: string,
  name: string,
): Effect.Effect<CreatedCollectorToken, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/collector/tokens', token, CreatedCollectorTokenSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe({ name }),
      fallbackError: '生成采集令牌失败，请稍后重试',
    });
  });
}

// deleteCollectorTokenEffect 撤销指定采集令牌，撤销后对应采集器立即失去上报权限。
export function deleteCollectorTokenEffect(
  token: string,
  tokenID: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/collector/tokens/${encodeURIComponent(tokenID)}`, token, {
      method: 'DELETE',
      fallbackError: '撤销采集令牌失败，请稍后重试',
    });
  });
}
