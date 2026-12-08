// 本文件用 Effect Schema 与 ApiClient 封装用户端 Skills 的列表、详情、个人新建/编辑/删除与内置启停接口。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';

// SkillSourceSchema 标识 Skill 来源：内置只读或用户个人可编辑。
export const SkillSourceSchema = Schema.Literals(['builtin', 'personal']);
export type SkillSource = typeof SkillSourceSchema.Type;

// SkillSummarySchema 描述单条 Skill 的轻量摘要，用于列表与筛选展示。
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

// SkillsListPayloadSchema 承载当前账号可见的全部内置与个人 Skill 列表。
export const SkillsListPayloadSchema = Schema.Struct({
  skills: Schema.Array(SkillSummarySchema),
});

// SkillDetailSchema 在摘要基础上附加完整 Markdown 正文。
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

// CreateSkillInput 描述新建个人 Skill 的请求负载。
export interface CreateSkillInput {
  readonly slug: string;
  readonly name: string;
  readonly description: string;
  readonly content: string;
  readonly enabled?: boolean;
}

// UpdateSkillInput 描述编辑个人 Skill 或切换内置 Skill 启停状态的增量负载。
export interface UpdateSkillInput {
  readonly name?: string;
  readonly description?: string;
  readonly content?: string;
  readonly enabled?: boolean;
}

// fetchSkillsEffect 获取当前账号全部内置与个人 Skill 摘要列表。
export function fetchSkillsEffect(
  token: string,
): Effect.Effect<readonly SkillSummary[], ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const payload = yield* api.requestJson('/api/skills', token, SkillsListPayloadSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '暂时无法读取 Skills 列表，请稍后重试',
    });
    return payload.skills;
  });
}

// fetchSkillDetailEffect 按 slug 读取单个内置或个人 Skill 的完整正文。
export function fetchSkillDetailEffect(
  token: string,
  slug: string,
): Effect.Effect<SkillDetail, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/skills/${encodeURIComponent(slug)}`,
      token,
      SkillDetailSchema,
      {
        headers: { Accept: 'application/json' },
        fallbackError: '暂时无法读取该 Skill 内容，请稍后重试',
      },
    );
  });
}

// createSkillEffect 为当前账号新建一条个人 Skill。
export function createSkillEffect(
  token: string,
  input: CreateSkillInput,
): Effect.Effect<SkillDetail, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/skills', token, SkillDetailSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe(input),
      fallbackError: '新建 Skill 失败，请检查填写内容后重试',
    });
  });
}

// updateSkillEffect 更新个人 Skill 字段，或切换内置/个人 Skill 启停状态。
export function updateSkillEffect(
  token: string,
  slug: string,
  input: UpdateSkillInput,
): Effect.Effect<SkillDetail, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/skills/${encodeURIComponent(slug)}`,
      token,
      SkillDetailSchema,
      {
        method: 'PATCH',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe(input),
        fallbackError: '更新 Skill 失败，请稍后重试',
      },
    );
  });
}

// deleteSkillEffect 删除当前账号指定的个人 Skill。
export function deleteSkillEffect(
  token: string,
  slug: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/skills/${encodeURIComponent(slug)}`, token, {
      method: 'DELETE',
      fallbackError: '删除 Skill 失败，请稍后重试',
    });
  });
}
