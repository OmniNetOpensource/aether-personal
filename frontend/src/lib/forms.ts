// 本文件用 Effect Schema 与 ApiClient 封装输入框上方通用表单抽屉的提交与取消接口。

import { Effect } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { CreateMessageResponseSchema } from './chatApi.js';
import type { CreateMessageResponse } from './chatApi.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';

// FormFieldValue 表示通用表单中单个字段提交给后端的合法值形态。
export type FormFieldValue = string | boolean | readonly string[];

// submitFormRequestEffect 提交通用表单抽屉的填写内容并立即拿回脱敏后的用户可见消息行。
export function submitFormRequestEffect(
  token: string,
  requestID: string,
  values: Readonly<Record<string, FormFieldValue>>,
): Effect.Effect<CreateMessageResponse, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return yield* api.requestJson(
      `/api/form-requests/${encodeURIComponent(requestID)}/submit`,
      token,
      CreateMessageResponseSchema,
      {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe({
          values,
          ...(timezone ? { timezone } : {}),
        }),
        fallbackError: '提交表单失败，请稍后重试',
      },
    );
  });
}

// cancelFormRequestEffect 取消当前待填通用表单并通知 Main 停止等待。
export function cancelFormRequestEffect(
  token: string,
  requestID: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/form-requests/${encodeURIComponent(requestID)}/cancel`, token, {
      method: 'POST',
      fallbackError: '取消表单请求失败，请稍后重试',
    });
  });
}
