// 本文件定义消息多模态结构，并提供基于 Effect Semaphore 与 FiberMap 的单文件校验、预签名直传与并发上传队列。

import { Effect, FiberMap, Schema, Scope, Semaphore, SubscriptionRef } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { formatUserError } from './errors.js';

const maxImageBytes = 20 * 1024 * 1024;
const maxFileBytes = 50 * 1024 * 1024;
const uploadConcurrency = 4;
const supportedImageTypes = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);

// MessageQuoteSchema 记录选区引用指向的原消息 ID、字符区间、快照文本与可选用户批注。
export const MessageQuoteSchema = Schema.Struct({
  text: Schema.String,
  comment: Schema.optional(Schema.String),
  message_id: Schema.String,
  start: Schema.Number,
  end: Schema.Number,
});
export type MessageQuote = typeof MessageQuoteSchema.Type;

// MessageImageSchema 描述上传至私有 OSS 的视觉图片及其站内预览地址。
export const MessageImageSchema = Schema.Struct({
  name: Schema.String,
  url: Schema.String,
  storage_url: Schema.String,
  size: Schema.Number,
  mime_type: Schema.String,
});
export type MessageImage = typeof MessageImageSchema.Type;

// MessageFileSchema 描述随消息发送的工作区文件卡片及站内下载地址。
export const MessageFileSchema = Schema.Struct({
  name: Schema.String,
  url: Schema.String,
  storage_url: Schema.String,
  size: Schema.Number,
  mime_type: Schema.String,
});
export type MessageFile = typeof MessageFileSchema.Type;

// PresignedUploadSchema 描述后端签发的 OSS 直传 PUT 地址、签名请求头与附件展示元数据。
const PresignedUploadSchema = Schema.Struct({
  upload_url: Schema.String,
  upload_headers: Schema.Record(Schema.String, Schema.String),
  attachment: MessageFileSchema,
});

// 已上传的图片和文件在聊天消息与表单暂存中使用同一份结构。
export const AttachmentPartSchema = Schema.Union([
  Schema.Struct({ type: Schema.Literal('image'), image: MessageImageSchema }),
  Schema.Struct({ type: Schema.Literal('file'), file: MessageFileSchema }),
]);
export type AttachmentPart = typeof AttachmentPartSchema.Type;
export type AttachmentKind = AttachmentPart['type'];

// MessagePartSchema 保留文字、引用、图片与工作区文件在消息中的顺序，发送和历史展示共用同一结构。
export const MessagePartSchema = Schema.Union([
  Schema.Struct({ type: Schema.Literal('text'), text: Schema.String }),
  Schema.Struct({ type: Schema.Literal('quote'), quote: MessageQuoteSchema }),
  AttachmentPartSchema,
]);
export type MessagePart = typeof MessagePartSchema.Type;

// 图片和普通文件使用相同的名称、大小与存储引用，展示与配额统计均按附件实际类型取值。
export function attachmentInfo(part: AttachmentPart) {
  return part.type === 'image' ? part.image : part.file;
}

let traySequence = 0;

// nextTrayOrder 生成单调递增序号，让顶部混合托盘里的图片、文件与引用严格按添加顺序排列。
export function nextTrayOrder(): number {
  traySequence += 1;
  return traySequence;
}

// ComposerAttachment 描述输入框上方托盘中单个附件的实时状态，与最终发送的 MessagePart 解耦。
export type ComposerAttachment =
  | {
      readonly id: string;
      readonly order: number;
      readonly kind: AttachmentKind;
      readonly file: File;
      readonly name: string;
      readonly size: number;
      readonly previewUrl?: string;
      readonly status: 'uploading';
    }
  | {
      readonly id: string;
      readonly order: number;
      readonly kind: AttachmentKind;
      readonly file: File;
      readonly name: string;
      readonly size: number;
      readonly previewUrl?: string;
      readonly status: 'failed';
      readonly error: string;
    }
  | {
      readonly id: string;
      readonly order: number;
      readonly kind: 'image';
      readonly name: string;
      readonly size: number;
      readonly previewUrl?: string;
      readonly status: 'ready';
      readonly part: Extract<MessagePart, { readonly type: 'image' }>;
    }
  | {
      readonly id: string;
      readonly order: number;
      readonly kind: 'file';
      readonly name: string;
      readonly size: number;
      readonly status: 'ready';
      readonly part: Extract<MessagePart, { readonly type: 'file' }>;
    };

// AttachmentQuota 统计当前托盘中有效附件（uploading + ready）的数量与总体积，failed 项不占配额。
interface AttachmentQuota {
  imageCount: number;
  fileCount: number;
  totalBytes: number;
}

type ValidationResult =
  | { readonly ok: true; readonly kind: AttachmentKind }
  | { readonly ok: false; readonly error: string };

// AttachmentUploadQueue 管理输入框上方托盘的并发上传队列，支持先占位后校验、随时追加、单任务取消与重试。
export interface AttachmentUploadQueue {
  readonly stateRef: SubscriptionRef.SubscriptionRef<readonly ComposerAttachment[]>;
  readonly addFiles: (
    token: string,
    files: readonly File[],
    workspaceEnabled: boolean,
  ) => Effect.Effect<void>;
  readonly retry: (id: string, token: string, workspaceEnabled: boolean) => Effect.Effect<void>;
  readonly remove: (id: string) => Effect.Effect<void>;
  readonly clear: Effect.Effect<void>;
}

// formatFileSize 把字节数转为易读的 B / KB / MB 文本，供文件卡片与列表展示使用。
export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// revokePreviewUrl 释放本地 blob 预览地址，避免草稿增删或卸载产生内存泄漏。
function revokePreviewUrl(url: string | undefined) {
  if (url) URL.revokeObjectURL(url);
}

// measureActiveQuota 只汇总仍处于 uploading 或 ready 的附件，避免失败占位符挤占正常文件额度。
function measureActiveQuota(
  items: readonly ComposerAttachment[],
  excludeID?: string,
): AttachmentQuota {
  const quota: AttachmentQuota = { imageCount: 0, fileCount: 0, totalBytes: 0 };
  for (const item of items) {
    if (item.id === excludeID || item.status === 'failed') continue;
    if (item.kind === 'image') quota.imageCount++;
    else quota.fileCount++;
    quota.totalBytes += item.size;
  }
  return quota;
}

// 新文件按类型与配额选择上传通道。复用聊天附件时保持原通道，不改写已经签发的引用。
export function validateAttachmentFile(
  input: File | AttachmentPart,
  quota: AttachmentQuota,
  workspaceEnabled: boolean,
): ValidationResult {
  const stored = 'image' in input || 'file' in input;
  const file = stored ? attachmentInfo(input) : input;
  if (file.size === 0) {
    return { ok: false, error: '空文件，无法上传' };
  }

  const image = stored ? input.type === 'image' : supportedImageTypes.has(input.type);
  const canBeInlineImage = image && file.size <= maxImageBytes && quota.imageCount < 8;

  if (canBeInlineImage) {
    if (quota.totalBytes + file.size > maxFileBytes) {
      return {
        ok: false,
        error: workspaceEnabled ? '附件合计不能超过 50 MB' : '图片合计不能超过 50 MB',
      };
    }
    return { ok: true, kind: 'image' };
  }

  if (!workspaceEnabled || (stored && image)) {
    if (!image) {
      return { ok: false, error: '仅支持 PNG、JPEG、GIF 或 WebP 图片' };
    }
    if (file.size > maxImageBytes) {
      return { ok: false, error: '单张图片不能超过 20 MB' };
    }
    return { ok: false, error: '每条消息最多添加 8 张图片' };
  }

  if (file.size > maxFileBytes) {
    return { ok: false, error: '单个文件不能超过 50 MB' };
  }
  if (quota.fileCount >= 10) {
    return { ok: false, error: '每条消息最多添加 10 个文件' };
  }
  if (quota.totalBytes + file.size > maxFileBytes) {
    return { ok: false, error: '附件合计不能超过 50 MB' };
  }
  return { ok: true, kind: 'file' };
}

// uploadSingleAttachmentEffect 为单个文件向后端申请预签名 PUT 链接并直传至私有对象存储。
export function uploadSingleAttachmentEffect(
  api: ApiClient['Service'],
  token: string,
  file: File,
  kind: AttachmentKind,
): Effect.Effect<AttachmentPart, ApiError> {
  const fallbackError = kind === 'image' ? '图片上传失败' : '文件上传失败';
  return Effect.gen(function* () {
    const presigned = yield* api.requestJson('/api/uploads/presign', token, PresignedUploadSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe({
        kind,
        name: file.name,
        size: file.size,
        mime_type: file.type || 'application/octet-stream',
      }),
      fallbackError,
    });
    const contentType =
      presigned.upload_headers['Content-Type'] ??
      presigned.upload_headers['content-type'] ??
      presigned.attachment.mime_type;
    // 直传目标为私有对象存储预签名地址，使用无站内 Bearer 头的公开请求，原样携带后端签名的请求头。
    yield* api.requestPublicVoid(presigned.upload_url, {
      method: 'PUT',
      headers: presigned.upload_headers,
      body: HttpBody.raw(file, { contentType }),
      timeout: '300 seconds',
      fallbackError,
    });
    return kind === 'image'
      ? ({ type: 'image', image: presigned.attachment } as const)
      : ({ type: 'file', file: presigned.attachment } as const);
  });
}

// makeAttachmentUploadQueue 在当前 Scope 内建立并发上传队列；Scope 关闭时自动中断在途上传并释放全部本地预览 URL。
export const makeAttachmentUploadQueue: Effect.Effect<
  AttachmentUploadQueue,
  never,
  Scope.Scope | ApiClient
> = Effect.gen(function* () {
  const api = yield* ApiClient;
  const stateRef = yield* SubscriptionRef.make<readonly ComposerAttachment[]>([]);
  const semaphore = yield* Semaphore.make(uploadConcurrency);
  const fibers = yield* FiberMap.make<string, void, never>();

  yield* Effect.addFinalizer(() =>
    SubscriptionRef.getAndSet(stateRef, []).pipe(
      Effect.tap((items) =>
        Effect.sync(() => {
          for (const item of items) {
            if ('previewUrl' in item) revokePreviewUrl(item.previewUrl);
          }
        }),
      ),
      Effect.asVoid,
    ),
  );

  // enqueueUpload 把单个文件的直传任务交给受控并发队列，完成或失败只更新对应 ID 的卡片。
  const enqueueUpload = (id: string, token: string, file: File, kind: AttachmentKind) => {
    const fallbackError = kind === 'image' ? '图片上传失败' : '文件上传失败';
    const task = semaphore
      .withPermits(1)(uploadSingleAttachmentEffect(api, token, file, kind))
      .pipe(
        Effect.matchEffect({
          onFailure: (err) =>
            SubscriptionRef.update(stateRef, (items) =>
              items.map((item) =>
                item.id === id && item.status === 'uploading'
                  ? {
                      id: item.id,
                      order: item.order,
                      kind: item.kind,
                      file: item.file,
                      name: item.name,
                      size: item.size,
                      previewUrl: item.previewUrl,
                      status: 'failed' as const,
                      error: formatUserError(err, fallbackError),
                    }
                  : item,
              ),
            ),
          onSuccess: (part) =>
            SubscriptionRef.update(stateRef, (items) =>
              items.map((item) => {
                if (item.id !== id || item.status !== 'uploading') return item;
                if (part.type === 'image') {
                  return {
                    id: item.id,
                    order: item.order,
                    kind: 'image' as const,
                    name: part.image.name,
                    size: part.image.size,
                    previewUrl: item.previewUrl,
                    status: 'ready' as const,
                    part,
                  };
                }
                return {
                  id: item.id,
                  order: item.order,
                  kind: 'file' as const,
                  name: part.file.name,
                  size: part.file.size,
                  status: 'ready' as const,
                  part,
                };
              }),
            ),
        }),
      );
    return FiberMap.run(fibers, id, task).pipe(Effect.asVoid);
  };

  return {
    stateRef,

    // addFiles 先把所有选入文件直接作为占位卡片插入托盘，再逐个校验：通过者入并发队列，不通过者原地落入 failed 图层。
    addFiles: (token, files, workspaceEnabled) =>
      Effect.gen(function* () {
        if (files.length === 0) return;

        // 第一步：无条件创建占位符并直接插入托盘末尾。
        const placeholders: Extract<ComposerAttachment, { readonly status: 'uploading' }>[] =
          files.map((file) => {
            const isImage = supportedImageTypes.has(file.type) && file.size > 0;
            return {
              id: crypto.randomUUID(),
              order: nextTrayOrder(),
              kind: isImage ? 'image' : 'file',
              file,
              name: file.name,
              size: file.size,
              previewUrl: isImage ? URL.createObjectURL(file) : undefined,
              status: 'uploading' as const,
            };
          });
        const placeholderIDs = new Set(placeholders.map((item) => item.id));

        yield* SubscriptionRef.update(stateRef, (current) => [...current, ...placeholders]);

        // 第二步：按托盘顺序逐个校验新插入的占位符，不通过的原地标记 failed，通过的提交上传队列。
        const tasksToRun = yield* SubscriptionRef.modify(stateRef, (current) => {
          const quota = measureActiveQuota(current.filter((item) => !placeholderIDs.has(item.id)));
          const toRun: {
            readonly id: string;
            readonly file: File;
            readonly kind: AttachmentKind;
          }[] = [];

          const next = current.map((item): ComposerAttachment => {
            if (!placeholderIDs.has(item.id) || item.status !== 'uploading') return item;
            const verdict = validateAttachmentFile(item.file, quota, workspaceEnabled);
            if (!verdict.ok) {
              return {
                id: item.id,
                order: item.order,
                kind: item.kind,
                file: item.file,
                name: item.name,
                size: item.size,
                previewUrl: item.previewUrl,
                status: 'failed',
                error: verdict.error,
              };
            }
            if (verdict.kind === 'image') quota.imageCount++;
            else quota.fileCount++;
            quota.totalBytes += item.size;

            // 图片超出 8 张后在工作区模式下降级为普通文件，同时释放不再需要的图片预览 URL。
            if (verdict.kind === 'file' && item.previewUrl) {
              revokePreviewUrl(item.previewUrl);
            }
            toRun.push({ id: item.id, file: item.file, kind: verdict.kind });
            return {
              id: item.id,
              order: item.order,
              kind: verdict.kind,
              file: item.file,
              name: item.name,
              size: item.size,
              previewUrl: verdict.kind === 'image' ? item.previewUrl : undefined,
              status: 'uploading',
            };
          });
          return [toRun, next] as const;
        });

        for (const task of tasksToRun) {
          yield* enqueueUpload(task.id, token, task.file, task.kind);
        }
      }),

    // retry 对失败卡片重新执行校验：通过则切回 uploading 并重新入队，仍不通过则保留 failed 图层并更新原因。
    retry: (id, token, workspaceEnabled) =>
      Effect.gen(function* () {
        const task = yield* SubscriptionRef.modify(stateRef, (current) => {
          const target = current.find((item) => item.id === id);
          if (!target || target.status !== 'failed') return [null, current] as const;

          const quota = measureActiveQuota(current, id);
          const verdict = validateAttachmentFile(target.file, quota, workspaceEnabled);
          if (!verdict.ok) {
            const next = current.map((item) =>
              item.id === id && item.status === 'failed' ? { ...item, error: verdict.error } : item,
            );
            return [null, next] as const;
          }

          if (verdict.kind === 'file' && target.previewUrl) {
            revokePreviewUrl(target.previewUrl);
          }
          const previewUrl =
            verdict.kind === 'image'
              ? (target.previewUrl ?? URL.createObjectURL(target.file))
              : undefined;
          const next = current.map((item): ComposerAttachment =>
            item.id === id
              ? {
                  id: target.id,
                  order: target.order,
                  kind: verdict.kind,
                  file: target.file,
                  name: target.name,
                  size: target.size,
                  previewUrl,
                  status: 'uploading',
                }
              : item,
          );
          return [{ id: target.id, file: target.file, kind: verdict.kind }, next] as const;
        });

        if (task) {
          yield* enqueueUpload(task.id, token, task.file, task.kind);
        }
      }),

    // remove 立即中断该附件的在途上传、释放本地预览地址并从托盘移除。
    remove: (id) =>
      Effect.gen(function* () {
        yield* FiberMap.remove(fibers, id);
        const removed = yield* SubscriptionRef.modify(stateRef, (current) => {
          const target = current.find((item) => item.id === id);
          if (!target) return [undefined, current] as const;
          return [target, current.filter((item) => item.id !== id)] as const;
        });
        if (removed && 'previewUrl' in removed) {
          revokePreviewUrl(removed.previewUrl);
        }
      }),

    // clear 中断所有在途上传并清空托盘，用于消息发送成功或切换会话。
    clear: Effect.gen(function* () {
      yield* FiberMap.clear(fibers);
      const previous = yield* SubscriptionRef.getAndSet(stateRef, []);
      for (const item of previous) {
        if ('previewUrl' in item) revokePreviewUrl(item.previewUrl);
      }
    }),
  };
});
