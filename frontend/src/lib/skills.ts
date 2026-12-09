// 本文件用 Effect Schema 与 ApiClient 封装用户端 Skills 的只读列表与详情查询接口。

import { Effect, Schema } from 'effect';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';

// SkillSourceSchema 标识 Skill 来源：内置或用户个人。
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
