// 本文件用 Effect Schema 与 ApiClient 封装认证、聊天消息、来源预览与附件等同源 HTTP 接口。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { AuthError, DecodeError, HttpApiError, NetworkError } from './errors.js';
import { MessageFileSchema, type MessagePart } from './messageAttachments.js';
import {
  ChatMessageRowSchema,
  ChatPageSchema,
  ChatSearchHitSchema,
  PendingCredentialRequestSchema,
  PendingFormRequestSchema,
} from './serverEvents.js';

// AuthConfigSchema 描述未登录页所需的开发登录开关、手机验证码开关与生产 Turnstile 站点密钥。
export const AuthConfigSchema = Schema.Struct({
  dev_login: Schema.Boolean,
  sms_login: Schema.optional(Schema.Boolean),
  turnstile_site_key: Schema.optional(Schema.String),
});
export type AuthConfig = typeof AuthConfigSchema.Type;

// AuthTokenSchema 描述注册、登录或开发登录成功后的新会话凭证。
export const AuthTokenSchema = Schema.Struct({
  token: Schema.String,
  username: Schema.String,
});
export type AuthToken = typeof AuthTokenSchema.Type;

// AuthSessionSchema 描述当前会话对应的用户名、脱敏手机号、密码状态、短信能力与沙箱工作区可用状态。
export const AuthSessionSchema = Schema.Struct({
  username: Schema.String,
  phone: Schema.optional(Schema.String),
  has_password: Schema.optional(Schema.Boolean),
  sms_login: Schema.optional(Schema.Boolean),
  sandbox_available: Schema.Boolean,
});
export type AuthSession = typeof AuthSessionSchema.Type;

// AuthAccountSchema 描述自助修改用户名、密码或绑定手机号成功后返回的最新账号状态。
export const AuthAccountSchema = Schema.Struct({
  username: Schema.String,
  phone: Schema.optional(Schema.String),
  has_password: Schema.optional(Schema.Boolean),
});
export type AuthAccount = typeof AuthAccountSchema.Type;

// UpdateAccountInput 描述修改用户名和/或修改密码的可选参数集合。
export interface UpdateAccountInput {
  readonly username?: string;
  readonly currentPassword?: string;
  readonly newPassword?: string;
}

// normalizeChinaPhone 清洗空白与短横线并去除可选 +86 前缀，返回合法的 11 位中国大陆手机号，无效返回空串。
export function normalizeChinaPhone(input: string): string {
  const cleaned = input.replace(/[\s-]+/g, '').replace(/^\+?86(?=\d{11}$)/, '');
  return /^1[3-9]\d{9}$/.test(cleaned) ? cleaned : '';
}

// InitialMessagesSchema 描述首屏拉取的最新一页历史、实时推送游标、Main 运行态与当前状态文案、待填凭据与待填表单请求。
export const InitialMessagesSchema = Schema.Struct({
  messages: Schema.NullOr(Schema.Array(ChatMessageRowSchema)),
  change_cursor: Schema.String,
  main_thinking: Schema.Boolean,
  current_status: Schema.optional(Schema.String),
  main_failed: Schema.Boolean,
  pending_credential_request: Schema.optional(Schema.NullOr(PendingCredentialRequestSchema)),
  pending_form_request: Schema.optional(Schema.NullOr(PendingFormRequestSchema)),
});
export type InitialMessages = typeof InitialMessagesSchema.Type;

// CreateMessageResponseSchema 描述 POST /messages 成功落库后立即返还的消息行与变更游标。
export const CreateMessageResponseSchema = Schema.Struct({
  message: ChatMessageRowSchema,
  change_cursor: Schema.String,
});
export type CreateMessageResponse = typeof CreateMessageResponseSchema.Type;

// ChatSearchResultsSchema 描述一页历史搜索命中结果及下一页游标。
export const ChatSearchResultsSchema = Schema.Struct({
  results: Schema.Array(ChatSearchHitSchema),
  next_before: Schema.optional(Schema.String),
});
export type ChatSearchResults = typeof ChatSearchResultsSchema.Type;

// ChatBookmarkSchema 描述收藏架列表中的单条已收藏助手回答摘要。
export const ChatBookmarkSchema = Schema.Struct({
  id: Schema.String,
  message_id: Schema.String,
  bookmarked_at: Schema.String,
  message_created_at: Schema.String,
  excerpt: Schema.String,
});
export type ChatBookmark = typeof ChatBookmarkSchema.Type;

// ChatBookmarksSchema 描述一页收藏列表及下一页游标。
export const ChatBookmarksSchema = Schema.Struct({
  bookmarks: Schema.Array(ChatBookmarkSchema),
  next_before: Schema.optional(Schema.String),
});
export type ChatBookmarksResult = typeof ChatBookmarksSchema.Type;

// BookmarkMutationSchema 描述收藏或取消收藏后的最新服务端状态。
export const BookmarkMutationSchema = Schema.Struct({
  id: Schema.optional(Schema.String),
  message_id: Schema.String,
  bookmarked: Schema.Boolean,
  bookmarked_at: Schema.optional(Schema.String),
});
export type BookmarkMutationResult = typeof BookmarkMutationSchema.Type;

// ChatSharedFileKind 枚举对话附件列表支持的类型筛选值。
export type ChatSharedFileKind = 'all' | 'file' | 'image';

// ChatSharedFileSchema 描述对话中双方收发的单个文件或图片附件及其站内预览/下载链接，供收发文件浮层与表单选择最近对话附件使用。
export const ChatSharedFileSchema = Schema.Struct({
  message_id: Schema.String,
  part_index: Schema.Number,
  kind: Schema.Literals(['file', 'image']),
  sender: Schema.Literals(['user', 'main']),
  storage_url: Schema.String,
  name: Schema.String,
  size: Schema.Number,
  mime_type: Schema.String,
  url: Schema.String,
  download_url: Schema.String,
  created_at: Schema.String,
});
export type ChatSharedFile = typeof ChatSharedFileSchema.Type;

// ChatSharedFilesSchema 描述一页共享附件列表与下一页复合游标。
export const ChatSharedFilesSchema = Schema.Struct({
  files: Schema.Array(ChatSharedFileSchema),
  next_before: Schema.optional(Schema.String),
});
export type ChatSharedFilesResult = typeof ChatSharedFilesSchema.Type;

// MessageContextSchema 描述锚点消息前后的独立历史上下文窗口。
export const MessageContextSchema = Schema.Struct({
  messages: Schema.NullOr(Schema.Array(ChatMessageRowSchema)),
  has_more_before: Schema.Boolean,
  has_more_after: Schema.Boolean,
});
export type MessageContextResult = typeof MessageContextSchema.Type;

// MessageSpeechSchema 描述后端返回的私有 R2 朗读音频播放地址与是否命中缓存。
export const MessageSpeechSchema = Schema.Struct({
  url: Schema.String,
  cached: Schema.Boolean,
});
export type MessageSpeechResult = typeof MessageSpeechSchema.Type;

// TranscribeAudioSchema 描述后端语音转写接口返回的单段识别纯文本。
export const TranscribeAudioSchema = Schema.Struct({
  text: Schema.String,
});
export type TranscribeAudioResult = typeof TranscribeAudioSchema.Type;

type PublicJsonError = HttpApiError | NetworkError | DecodeError;

// getAuthConfigEffect 获取当前环境的登录方式配置，无需登录态。
export function getAuthConfigEffect(): Effect.Effect<AuthConfig, PublicJsonError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const result = yield* api.requestPublicJson('/api/auth/config', AuthConfigSchema, {
      fallbackError: '无法读取登录配置，请刷新重试',
    });
    if (!result.ok) {
      return yield* Effect.fail(
        new HttpApiError({ status: result.status, message: '无法读取登录配置，请刷新重试' }),
      );
    }
    return result.data;
  });
}

// registerAccountEffect 提交用户名、密码与安全令牌创建账号并换取新会话令牌。
export function registerAccountEffect(
  username: string,
  password: string,
  turnstileToken: string,
): Effect.Effect<AuthToken, PublicJsonError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const result = yield* api.requestPublicJson('/api/auth/register', AuthTokenSchema, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({
        username,
        password,
        turnstile_token: turnstileToken,
      }),
      fallbackError: '注册失败，请稍后重试',
    });
    if (!result.ok) {
      return yield* Effect.fail(
        new HttpApiError({ status: result.status, message: '注册失败，请稍后重试' }),
      );
    }
    return result.data;
  });
}

// loginAccountEffect 提交用户名、密码与安全令牌换取新会话令牌。
export function loginAccountEffect(
  username: string,
  password: string,
  turnstileToken: string,
): Effect.Effect<AuthToken, PublicJsonError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const result = yield* api.requestPublicJson('/api/auth/login', AuthTokenSchema, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({
        username,
        password,
        turnstile_token: turnstileToken,
      }),
      fallbackError: '登录失败，请稍后重试',
    });
    if (!result.ok) {
      return yield* Effect.fail(
        new HttpApiError({ status: result.status, message: '用户名或密码错误' }),
      );
    }
    return result.data;
  });
}

// sendLoginSmsCodeEffect 校验安全验证后向中国大陆手机号发送登录/注册验证码。
export function sendLoginSmsCodeEffect(
  phone: string,
  turnstileToken: string,
): Effect.Effect<void, HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestPublicVoid('/api/auth/sms/send', {
      method: 'POST',
      body: HttpBody.jsonUnsafe({
        phone,
        turnstile_token: turnstileToken,
      }),
      fallbackError: '发送验证码失败，请稍后重试',
    });
  });
}

// verifyLoginSmsCodeEffect 提交手机号与 6 位验证码完成登录或自动建号。
export function verifyLoginSmsCodeEffect(
  phone: string,
  code: string,
): Effect.Effect<AuthToken, PublicJsonError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const result = yield* api.requestPublicJson('/api/auth/sms/verify', AuthTokenSchema, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({ phone, code }),
      fallbackError: '验证失败，请稍后重试',
    });
    if (!result.ok) {
      return yield* Effect.fail(
        new HttpApiError({ status: result.status, message: '验证码错误或已过期' }),
      );
    }
    return result.data;
  });
}

// sendBindPhoneSmsCodeEffect 为当前登录账号发送绑定或换绑手机号验证码。
export function sendBindPhoneSmsCodeEffect(
  token: string,
  phone: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid('/api/auth/account/phone/send', token, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({ phone }),
      fallbackError: '发送验证码失败，请稍后重试',
    });
  });
}

// bindAccountPhoneEffect 提交手机号与验证码将其绑定到当前登录账号。
export function bindAccountPhoneEffect(
  token: string,
  phone: string,
  code: string,
): Effect.Effect<AuthAccount, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/auth/account/phone/bind', token, AuthAccountSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe({ phone, code }),
      fallbackError: '绑定手机号失败，请稍后重试',
    });
  });
}

// updateAccountEffect 为当前登录会话修改用户名和/或更新密码。
export function updateAccountEffect(
  token: string,
  input: UpdateAccountInput,
): Effect.Effect<AuthAccount, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const payload: Record<string, string> = {};
    if (input.username !== undefined) payload.username = input.username;
    if (input.currentPassword !== undefined) payload.current_password = input.currentPassword;
    if (input.newPassword !== undefined) payload.new_password = input.newPassword;
    return yield* api.requestJson('/api/auth/account', token, AuthAccountSchema, {
      method: 'PATCH',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe(payload),
      fallbackError: '保存账号设置失败，请稍后重试',
    });
  });
}

// devLoginEffect 请求 dev 环境固定测试账号会话。
export function devLoginEffect(): Effect.Effect<AuthToken, PublicJsonError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const result = yield* api.requestPublicJson('/api/auth/dev-login', AuthTokenSchema, {
      method: 'POST',
      fallbackError: '开发测试登录失败，请重试',
    });
    if (!result.ok) {
      return yield* Effect.fail(
        new HttpApiError({ status: result.status, message: '当前环境不开放开发测试登录' }),
      );
    }
    return result.data;
  });
}

// getAuthSessionEffect 验证当前令牌并返回用户名与工作区桌面入口状态。
export function getAuthSessionEffect(
  token: string,
): Effect.Effect<AuthSession, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/auth/session', token, AuthSessionSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '会话检查失败，请稍后重试',
    });
  });
}

// logoutAuthSessionEffect 撤销当前设备的登录会话。
export function logoutAuthSessionEffect(
  token: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid('/api/auth/logout', token, {
      method: 'POST',
      fallbackError: '退出登录失败，请稍后重试',
    });
  });
}

// fetchInitialMessagesEffect 拉取首屏历史、当前实时同步游标与 Main 状态。
export function fetchInitialMessagesEffect(
  token: string,
): Effect.Effect<InitialMessages, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/messages', token, InitialMessagesSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '历史消息加载失败，点击重试',
    });
  });
}

// fetchOlderMessagesEffect 按消息位置游标向前翻一页更早的可见历史。
export function fetchOlderMessagesEffect(
  token: string,
  before: string,
): Effect.Effect<typeof ChatPageSchema.Type, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const query = new URLSearchParams({ before });
    return yield* api.requestJson(`/api/messages?${query.toString()}`, token, ChatPageSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '历史消息加载失败，点击重试',
    });
  });
}

// sendMessageEffect 通过 HTTP POST 提交新消息并直接拿到落库后的展示行，发送不依赖 WS 在线。
export function sendMessageEffect(
  token: string,
  clientMessageID: string,
  parts: readonly MessagePart[],
): Effect.Effect<CreateMessageResponse, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return yield* api.requestJson('/api/messages', token, CreateMessageResponseSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.jsonUnsafe({
        client_message_id: clientMessageID,
        parts,
        ...(timezone ? { timezone } : {}),
      }),
      fallbackError: '发送失败，请稍后重试',
    });
  });
}

// searchMessagesEffect 按关键词与可选分页游标搜索当前用户的可见历史聊天。
export function searchMessagesEffect(
  token: string,
  keyword: string,
  before?: string,
): Effect.Effect<ChatSearchResults, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const query = new URLSearchParams({ q: keyword });
    if (before) query.set('before', before);
    return yield* api.requestJson(
      `/api/messages/search?${query.toString()}`,
      token,
      ChatSearchResultsSchema,
      {
        headers: { Accept: 'application/json' },
        fallbackError: '搜索失败，请重试',
      },
    );
  });
}

// fetchMessageContextEffect 读取指定锚点消息两侧或单向翻页的历史上下文窗口。
export function fetchMessageContextEffect(
  token: string,
  messageID: string,
  direction: 'around' | 'older' | 'newer',
): Effect.Effect<MessageContextResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const query = new URLSearchParams({ direction });
    return yield* api.requestJson(
      `/api/messages/${encodeURIComponent(messageID)}/context?${query.toString()}`,
      token,
      MessageContextSchema,
      {
        headers: { Accept: 'application/json' },
        fallbackError: '历史消息加载失败，请重试',
      },
    );
  });
}

// listChatFilesEffect 按类型、文件名关键词与复合游标读取当前用户对话中的文件与图片列表。
export function listChatFilesEffect(
  token: string,
  options: {
    readonly kind: ChatSharedFileKind;
    readonly keyword?: string;
    readonly before?: string;
  },
): Effect.Effect<ChatSharedFilesResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const query = new URLSearchParams({ kind: options.kind });
    if (options.keyword) query.set('q', options.keyword);
    if (options.before) query.set('before', options.before);
    return yield* api.requestJson(
      `/api/messages/files?${query.toString()}`,
      token,
      ChatSharedFilesSchema,
      {
        headers: { Accept: 'application/json' },
        fallbackError: '对话附件加载失败，请重试',
      },
    );
  });
}

// listBookmarksEffect 按收藏时间倒序读取当前用户的收藏架列表，支持可选关键词筛选与游标分页。
export function listBookmarksEffect(
  token: string,
  options?: {
    readonly keyword?: string;
    readonly before?: string;
  },
): Effect.Effect<ChatBookmarksResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    const query = new URLSearchParams();
    if (options?.keyword) query.set('q', options.keyword);
    if (options?.before) query.set('before', options.before);
    const suffix = query.size > 0 ? `?${query.toString()}` : '';
    return yield* api.requestJson(`/api/bookmarks${suffix}`, token, ChatBookmarksSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '收藏架加载失败，请重试',
    });
  });
}

// setMessageBookmarkEffect 幂等收藏（PUT）或取消收藏（DELETE）指定的助手回答。
export function setMessageBookmarkEffect(
  token: string,
  messageID: string,
  bookmarked: boolean,
): Effect.Effect<BookmarkMutationResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/messages/${encodeURIComponent(messageID)}/bookmark`,
      token,
      BookmarkMutationSchema,
      {
        method: bookmarked ? 'PUT' : 'DELETE',
        headers: { Accept: 'application/json' },
        fallbackError: bookmarked ? '收藏失败，请重试' : '取消收藏失败，请重试',
      },
    );
  });
}

// fetchMessageSpeechEffect 请求单条助手消息的朗读 WAV 预签名链接；首次生成耗时较长，放宽超时覆盖后端 90 秒合成窗口。
export function fetchMessageSpeechEffect(
  token: string,
  messageID: string,
): Effect.Effect<MessageSpeechResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson(
      `/api/messages/${encodeURIComponent(messageID)}/speech`,
      token,
      MessageSpeechSchema,
      {
        method: 'POST',
        headers: { Accept: 'application/json' },
        timeout: '100 seconds',
        fallbackError: '朗读语音生成失败，请稍后重试',
      },
    );
  });
}

// transcribeAudioEffect 将前端录制的整段 16kHz 单声道 WAV 音频发往后端识别为纯文本。
export function transcribeAudioEffect(
  token: string,
  wav: Uint8Array,
): Effect.Effect<TranscribeAudioResult, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/audio/transcribe', token, TranscribeAudioSchema, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body: HttpBody.uint8Array(wav, 'audio/wav'),
      timeout: '65 seconds',
      fallbackError: '语音识别失败，请稍后重试',
    });
  });
}

// 网页可能只提供部分元数据，配图由服务端读取并内嵌，浏览器无需请求外站。
const LinkPreviewSchema = Schema.Struct({
  title: Schema.optional(Schema.String),
  description: Schema.optional(Schema.String),
  image: Schema.optional(Schema.String),
});
export type LinkPreview = typeof LinkPreviewSchema.Type;

// 来源预览只在悬浮卡展开后请求，网址放入请求体，避免写入访问日志的路径。
export function fetchLinkPreviewEffect(token: string, url: string) {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/links/preview', token, LinkPreviewSchema, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({ url }),
      timeout: '5 seconds',
      fallbackError: '无法读取网页信息',
    });
  });
}

// resolveFilesEffect 一次请求整组文件的可信元数据，浏览器下载时再核验会话。
export function resolveFilesEffect(token: string, sources: readonly string[]) {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/files/resolve', token, Schema.Array(MessageFileSchema), {
      method: 'POST',
      body: HttpBody.jsonUnsafe({ sources }),
      fallbackError: '无法读取文件',
    });
  });
}
