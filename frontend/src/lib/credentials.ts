// 本文件用 Effect Schema 与 ApiClient 封装用户已保存站点账号的管理与输入框上方凭据抽屉的提交/取消接口。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';

// SavedCredentialSummarySchema 描述单条已保存站点账号的元数据，后端永不返回密码明文。
export const SavedCredentialSummarySchema = Schema.Struct({
  id: Schema.String,
  site: Schema.String,
  site_name: Schema.String,
  username: Schema.String,
  created_at: Schema.String,
  updated_at: Schema.String,
});
export type SavedCredentialSummary = typeof SavedCredentialSummarySchema.Type;

// SavedCredentialsPayloadSchema 承载当前账号名下的全部已保存站点账号清单。
export const SavedCredentialsPayloadSchema = Schema.Struct({
  credentials: Schema.Array(SavedCredentialSummarySchema),
});
export type SavedCredentialsPayload = typeof SavedCredentialsPayloadSchema.Type;

// SubmitCredentialInput 区分「输入新账号密码」与「一键选用同站已有账号」两种提交负载。
export type SubmitCredentialInput =
  | { readonly credentialID: string }
  | { readonly username: string; readonly password: string };

// fetchCredentialsEffect 获取当前用户的全部已保存站点账号列表。
export function fetchCredentialsEffect(
  token: string,
): Effect.Effect<SavedCredentialsPayload, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/credentials', token, SavedCredentialsPayloadSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '暂时无法读取已保存账号列表，请稍后重试',
    });
  });
}

// updateCredentialPasswordEffect 覆盖更新指定已保存账号的加密密码。
export function updateCredentialPasswordEffect(
  token: string,
  credentialID: string,
  password: string,
): Effect.Effect<SavedCredentialSummary, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/credentials/${encodeURIComponent(credentialID)}`,
      token,
      SavedCredentialSummarySchema,
      {
        method: 'PATCH',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe({ password }),
        fallbackError: '更新密码失败，请稍后重试',
      },
    );
  });
}

// deleteCredentialEffect 删除当前用户的指定已保存账号。
export function deleteCredentialEffect(
  token: string,
  credentialID: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/credentials/${encodeURIComponent(credentialID)}`, token, {
      method: 'DELETE',
      fallbackError: '删除已保存账号失败，请稍后重试',
    });
  });
}

// submitCredentialRequestEffect 提交输入框上方凭据抽屉的账号密码或已选已有账号，后端加密保存并唤醒 Main。
export function submitCredentialRequestEffect(
  token: string,
  requestID: string,
  input: SubmitCredentialInput,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const body =
      'credentialID' in input
        ? { credential_id: input.credentialID }
        : { username: input.username, password: input.password };
    yield* api.requestVoid(
      `/api/credential-requests/${encodeURIComponent(requestID)}/submit`,
      token,
      {
        method: 'POST',
        body: HttpBody.jsonUnsafe(body),
        fallbackError: '提交账号密码失败，请稍后重试',
      },
    );
  });
}

// cancelCredentialRequestEffect 取消当前待填凭据抽屉并通知 Main 停止等待。
export function cancelCredentialRequestEffect(
  token: string,
  requestID: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(
      `/api/credential-requests/${encodeURIComponent(requestID)}/cancel`,
      token,
      {
        method: 'POST',
        fallbackError: '取消登录请求失败，请稍后重试',
      },
    );
  });
}
