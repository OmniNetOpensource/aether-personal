// 本文件封装表单的手动暂存、提交和取消。暂存只写入表单记录，正式回答才返回消息。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { CreateMessageResponseSchema } from './chatApi.js';
import type { CreateMessageResponse } from './chatApi.js';
import type { AuthError, HttpApiError, NetworkError } from './errors.js';
import type { AttachmentKind, AttachmentPart } from './messageAttachments.js';
import { ChatMessageRowSchema, MessageQuestionSchema } from './serverEvents.js';

export const AnswerQuestionResponseSchema = Schema.Struct({
  message: ChatMessageRowSchema,
  change_cursor: Schema.String,
  question: MessageQuestionSchema,
});
export type AnswerQuestionResponse = typeof AnswerQuestionResponseSchema.Type;

export const SkipQuestionResponseSchema = Schema.Struct({
  question: MessageQuestionSchema,
});
export type SkipQuestionResponse = typeof SkipQuestionResponseSchema.Type;

// 本地 File 只用于上传和重试，暂存或提交时只发送已上传的附件。
export type FormAttachment =
  | { readonly status: 'uploading'; readonly file: File; readonly kind: AttachmentKind }
  | { readonly status: 'failed'; readonly file: File; readonly error: string }
  | { readonly status: 'ready'; readonly part: AttachmentPart };

export type FormFieldValue = string | boolean | readonly string[] | FormAttachment;

// 多选数组与附件都属于对象，只有附件带有上传状态。
export function isFormAttachment(value: FormFieldValue): value is FormAttachment {
  return typeof value === 'object' && 'status' in value;
}

// 表单附件单独交给后端核验。暂存需要区分主动清空与尚未填写，正式提交沿用省略空串的约定。
function formInput(values: Readonly<Record<string, FormFieldValue>>, keepEmpty: boolean) {
  const answers: Record<string, FormFieldValue> = Object.create(null);
  const attachments: Record<string, AttachmentPart> = Object.create(null);
  for (const [name, value] of Object.entries(values)) {
    if (isFormAttachment(value)) {
      if (value.status === 'ready') attachments[name] = value.part;
    } else if (keepEmpty || value !== '') answers[name] = value;
  }
  return { values: answers, attachments };
}

// 用户点击暂存时覆盖服务端快照，同一张表单仍可继续编辑。
export function saveFormDraftEffect(
  token: string,
  requestID: string,
  values: Readonly<Record<string, FormFieldValue>>,
  group: string | null,
) {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid(`/api/form-requests/${encodeURIComponent(requestID)}/draft`, token, {
      method: 'PUT',
      body: HttpBody.jsonUnsafe({ ...formInput(values, true), current_group: group ?? '' }),
      fallbackError: '暂存失败，请重试。',
    });
  });
}

// submitFormRequestEffect 提交当前的完整回答并立即拿回脱敏后的用户可见消息行。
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
          ...formInput(values, false),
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

// answerQuestionEffect 提交独立问答卡片（单选、多选或自由文本）的回答并拿回新生成的用户消息与问题终态。
export function answerQuestionEffect(
  token: string,
  questionID: string,
  answer: string | readonly string[],
): Effect.Effect<AnswerQuestionResponse, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return yield* api.requestJson(
      `/api/questions/${encodeURIComponent(questionID)}/answer`,
      token,
      AnswerQuestionResponseSchema,
      {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body: HttpBody.jsonUnsafe({
          answer,
          ...(timezone ? { timezone } : {}),
        }),
        fallbackError: '提交回答失败，请稍后重试',
      },
    );
  });
}

// skipQuestionEffect 跳过指定 Question 卡片并通知 Main 继续后续流程。
export function skipQuestionEffect(
  token: string,
  questionID: string,
): Effect.Effect<SkipQuestionResponse, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/questions/${encodeURIComponent(questionID)}/skip`,
      token,
      SkipQuestionResponseSchema,
      {
        method: 'POST',
        headers: { Accept: 'application/json' },
        fallbackError: '跳过问题失败，请稍后重试',
      },
    );
  });
}
