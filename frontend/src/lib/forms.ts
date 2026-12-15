// 本文件封装 OpenUI 交互与独立抽屉的提交和取消接口，界面只接收后端生成的脱敏消息。

import { Effect } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { CreateMessageResponseSchema } from './chatApi.js';
import type { CreateMessageResponse } from './chatApi.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';
import type { AttachmentKind, AttachmentPart } from './messageAttachments.js';

// 文件只在当前草稿内保留。上传成功后丢弃本地 File，只提交服务器签发的附件。
export type FormAttachment =
  | { readonly status: 'uploading'; readonly file: File; readonly kind: AttachmentKind }
  | { readonly status: 'failed'; readonly file: File; readonly error: string }
  | { readonly status: 'ready'; readonly part: AttachmentPart };

export type FormFieldValue = string | boolean | readonly string[] | FormAttachment;

// 多选数组与附件都属于对象，只有附件带有上传状态。
export function isFormAttachment(value: FormFieldValue): value is FormAttachment {
  return typeof value === 'object' && 'status' in value;
}

// submitFormRequestEffect 提交通用表单抽屉的填写内容并立即拿回脱敏后的用户可见消息行。
export function submitFormRequestEffect(
  token: string,
  requestID: string,
  values: Readonly<Record<string, FormFieldValue>>,
): Effect.Effect<CreateMessageResponse, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const answers: Record<string, FormFieldValue> = Object.create(null);
    const attachments: Record<string, AttachmentPart> = Object.create(null);
    for (const [name, value] of Object.entries(values)) {
      if (isFormAttachment(value)) {
        if (value.status === 'ready') attachments[name] = value.part;
      } else if (value !== '') answers[name] = value;
    }
    return yield* api.requestJson(
      `/api/form-requests/${encodeURIComponent(requestID)}/submit`,
      token,
      CreateMessageResponseSchema,
      {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe({
          values: answers,
          attachments,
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
