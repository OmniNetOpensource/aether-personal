// 本文件用 Effect Schema 与 ApiClient 封装用户定时安排（schedule）看板的查询、新建、更新与删除接口。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';

// ScheduleItemSchema 描述单条定时安排；一次性安排的 cron 与 timezone 为空，paused 标识是否已暂停。
export const ScheduleItemSchema = Schema.Struct({
  id: Schema.String,
  title: Schema.String,
  context: Schema.String,
  cron: Schema.NullOr(Schema.String),
  timezone: Schema.NullOr(Schema.String),
  next_run_at: Schema.String,
  paused: Schema.Boolean,
  created_at: Schema.String,
  updated_at: Schema.String,
});
export type ScheduleItem = typeof ScheduleItemSchema.Type;

// SchedulesPayloadSchema 承载服务端当前时间与当前账号名下的全部定时安排列表。
export const SchedulesPayloadSchema = Schema.Struct({
  current_time: Schema.String,
  schedules: Schema.Array(ScheduleItemSchema),
});
export type SchedulesPayload = typeof SchedulesPayloadSchema.Type;

// CreateScheduleInput 区分一次性触发（at）与周期触发（cron + timezone）两种新建负载。
export type CreateScheduleInput =
  | { readonly title: string; readonly context: string; readonly at: string }
  | {
      readonly title: string;
      readonly context: string;
      readonly cron: string;
      readonly timezone: string;
    };

// UpdateScheduleInput 支持仅修改标题/上下文/暂停状态，或同时更新一次性/周期触发规则。
export type UpdateScheduleInput =
  | { readonly title?: string; readonly context?: string; readonly paused?: boolean }
  | {
      readonly title?: string;
      readonly context?: string;
      readonly at: string;
      readonly paused?: boolean;
    }
  | {
      readonly title?: string;
      readonly context?: string;
      readonly cron: string;
      readonly timezone: string;
      readonly paused?: boolean;
    };

// fetchSchedulesEffect 获取当前账号的全部生效定时安排。
export function fetchSchedulesEffect(
  token: string,
): Effect.Effect<SchedulesPayload, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/schedules', token, SchedulesPayloadSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '暂时无法读取定时安排列表，请稍后重试',
    });
  });
}

// createScheduleEffect 为当前账号新建一条一次性或周期定时安排。
export function createScheduleEffect(
  token: string,
  input: CreateScheduleInput,
): Effect.Effect<ScheduleItem, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/schedules', token, ScheduleItemSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe(input),
      fallbackError: '新建定时安排失败，请检查填写内容后重试',
    });
  });
}

// updateScheduleEffect 更新当前账号指定的定时安排。
export function updateScheduleEffect(
  token: string,
  scheduleID: string,
  input: UpdateScheduleInput,
): Effect.Effect<ScheduleItem, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/schedules/${encodeURIComponent(scheduleID)}`,
      token,
      ScheduleItemSchema,
      {
        method: 'PATCH',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe(input),
        fallbackError: '更新定时安排失败，请检查填写内容后重试',
      },
    );
  });
}

// deleteScheduleEffect 删除当前账号指定的定时安排。
export function deleteScheduleEffect(
  token: string,
  scheduleID: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/schedules/${encodeURIComponent(scheduleID)}`, token, {
      method: 'DELETE',
      fallbackError: '删除定时安排失败，请稍后重试',
    });
  });
}
