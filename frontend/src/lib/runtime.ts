// 本文件组装前端 Effect Runtime 与响应式 Atom 桥接层：把纯 Effect 服务暴露给 React 组件按需订阅与触发。

import { Effect, Layer, SubscriptionRef } from 'effect';
import { AsyncResult, Atom } from 'effect/reactivity';
import { flushAndResetAnalytics, trackEvent } from './analytics.js';
import { ApiClientLive } from './api.js';
import { resolveFilesEffect, transcribeAudioEffect } from './chatApi.js';
import { initialChatState, makeChatSession } from './ChatController.js';
import type { ChatSession, ChatState } from './ChatController.js';
import { makeAttachmentUploadQueue } from './messageAttachments.js';
import type {
  AttachmentUploadQueue,
  ComposerAttachment,
  MessagePart,
} from './messageAttachments.js';
import {
  cancelCredentialRequestEffect,
  deleteCredentialEffect,
  fetchCredentialsEffect,
  submitCredentialRequestEffect,
  updateCredentialPasswordEffect,
} from './credentials.js';
import type { SubmitCredentialInput } from './credentials.js';
import {
  answerQuestionEffect,
  cancelFormRequestEffect,
  skipQuestionEffect,
  submitFormRequestEffect,
} from './forms.js';
import type { FormFieldValue } from './forms.js';
import { SessionStorageLive } from './platform.js';
import { completeDefaultPushEffect } from './push.js';
import { initialSpeechPlayerState, makeSpeechPlayer } from './speechPlayer.js';
import type { SpeechPlayer, SpeechPlayerState } from './speechPlayer.js';

// AppLive 汇总前端运行所需的全部基础设施服务层，不依赖任何 React 概念。
export const AppLive = Layer.mergeAll(ApiClientLive, SessionStorageLive);

// appRuntime 为 React 侧 Atom 与动作函数提供统一的共享 Layer 实例。
export const appRuntime = Atom.runtime(AppLive);

// chatSessionAtom 随订阅组件挂载自动创建聊天会话，在所有订阅卸载后自动关闭 Scope 释放 WebSocket。
export const chatSessionAtom = appRuntime.atom(makeChatSession);

// sessionStateAtom 为同一份 SubscriptionRef 缓存稳定的可读 Atom 引用，支持组件细粒度选择器订阅。
const sessionStateAtom = Atom.family((ref: SubscriptionRef.SubscriptionRef<ChatState>) =>
  Atom.subscriptionRef(ref),
);

// chatStateAtom 暴露当前聊天会话的实时不可变快照，未就绪时回退到 initialChatState。
export const chatStateAtom: Atom.Atom<ChatState> = Atom.make((get) => {
  const result = get(chatSessionAtom);
  if (!AsyncResult.isSuccess(result)) return initialChatState;
  return get(sessionStateAtom(result.value.stateRef));
});

// attachmentUploadQueueAtom 在输入框挂载期间持有并发上传队列，卸载时自动关闭 Scope 中断上传并释放预览 URL。
const attachmentUploadQueueAtom = appRuntime.atom(makeAttachmentUploadQueue);

const attachmentListAtom = Atom.family(
  (ref: SubscriptionRef.SubscriptionRef<readonly ComposerAttachment[]>) =>
    Atom.subscriptionRef(ref),
);

const emptyAttachments: readonly ComposerAttachment[] = [];

// composerAttachmentsAtom 暴露输入框上方附件托盘的实时列表快照。
export const composerAttachmentsAtom: Atom.Atom<readonly ComposerAttachment[]> = Atom.make(
  (get) => {
    const result = get(attachmentUploadQueueAtom);
    if (!AsyncResult.isSuccess(result)) return emptyAttachments;
    return get(attachmentListAtom(result.value.stateRef));
  },
);

// speechPlayerAtom 托管聊天页全局单例朗读播放器，离开聊天页时自动停止音频并清理监听。
const speechPlayerAtom = appRuntime.atom(makeSpeechPlayer);

const speechStateRefAtom = Atom.family((ref: SubscriptionRef.SubscriptionRef<SpeechPlayerState>) =>
  Atom.subscriptionRef(ref),
);

// speechPlayerStateAtom 暴露当前全局朗读状态快照，供气泡内联播放器按 messageID 细粒度订阅。
export const speechPlayerStateAtom: Atom.Atom<SpeechPlayerState> = Atom.make((get) => {
  const result = get(speechPlayerAtom);
  if (!AsyncResult.isSuccess(result)) return initialSpeechPlayerState;
  return get(speechStateRefAtom(result.value.stateRef));
});

// chatBrowserLifecycleAtom 将可视视口、在线/离线、前后台切换与跨标签会话变化纳入当前页面 Scope。
export const chatBrowserLifecycleAtom = appRuntime.atom((get) =>
  Effect.gen(function* () {
    const session = yield* get.result(chatSessionAtom);
    const runSessionTask = (task: Effect.Effect<void>) => {
      Effect.runFork(task);
    };

    yield* Effect.acquireRelease(
      Effect.sync(() => {
        const resize = () => {
          const viewport = window.visualViewport;
          document.documentElement.style.setProperty(
            '--app-height',
            `${viewport?.height ?? innerHeight}px`,
          );
          document.documentElement.style.setProperty('--app-top', `${viewport?.offsetTop ?? 0}px`);
        };
        const resume = () => {
          if (navigator.onLine) runSessionTask(session.reconnect);
        };
        const suspend = () => {
          runSessionTask(session.suspend);
        };
        const updatePresence = (active: boolean) => {
          runSessionTask(session.setPageActive(active));
        };
        const visibility = () => {
          updatePresence(!document.hidden && document.hasFocus());
        };
        const focus = () => {
          updatePresence(!document.hidden);
        };
        const blur = () => {
          updatePresence(false);
        };
        const sessionChanged = (event: StorageEvent) => {
          if (event.key !== 'aether_session') return;
          const currentToken = Effect.runSync(session.getState).token;
          if (event.newValue !== currentToken) location.reload();
        };

        window.visualViewport?.addEventListener('resize', resize);
        window.visualViewport?.addEventListener('scroll', resize);
        window.addEventListener('resize', resize);
        window.addEventListener('online', resume);
        window.addEventListener('offline', suspend);
        window.addEventListener('pageshow', resume);
        window.addEventListener('pagehide', suspend);
        window.addEventListener('focus', focus);
        window.addEventListener('blur', blur);
        window.addEventListener('storage', sessionChanged);
        document.addEventListener('visibilitychange', visibility);
        resize();
        visibility();

        return () => {
          window.visualViewport?.removeEventListener('resize', resize);
          window.visualViewport?.removeEventListener('scroll', resize);
          window.removeEventListener('resize', resize);
          window.removeEventListener('online', resume);
          window.removeEventListener('offline', suspend);
          window.removeEventListener('pageshow', resume);
          window.removeEventListener('pagehide', suspend);
          window.removeEventListener('focus', focus);
          window.removeEventListener('blur', blur);
          window.removeEventListener('storage', sessionChanged);
          document.removeEventListener('visibilitychange', visibility);
        };
      }),
      (cleanup) => Effect.sync(cleanup),
    );
  }),
);

// withChatSession 在动作 Atom 中获取当前活跃的聊天会话并执行对应 Effect。
function withChatSession<A, E>(
  get: Atom.FnContext,
  run: (session: ChatSession) => Effect.Effect<A, E>,
): Effect.Effect<A, E> {
  return Effect.gen(function* () {
    const session = yield* get.result(chatSessionAtom);
    return yield* run(session);
  });
}

// ---- 聊天会话动作 Atom ----

export const registerAtom = appRuntime.fn<{
  readonly username: string;
  readonly password: string;
  readonly turnstileToken: string;
}>()((args, get) =>
  withChatSession(get, (session) =>
    session.register(args.username, args.password, args.turnstileToken),
  ),
);

export const loginAtom = appRuntime.fn<{
  readonly username: string;
  readonly password: string;
  readonly turnstileToken: string;
}>()((args, get) =>
  withChatSession(get, (session) =>
    session.login(args.username, args.password, args.turnstileToken),
  ),
);

export const sendLoginSmsCodeAtom = appRuntime.fn<{
  readonly phone: string;
  readonly turnstileToken: string;
}>()((args, get) =>
  withChatSession(get, (session) => session.sendLoginSmsCode(args.phone, args.turnstileToken)),
);

export const loginWithSmsAtom = appRuntime.fn<{
  readonly phone: string;
  readonly code: string;
}>()((args, get) =>
  withChatSession(get, (session) => session.loginWithSms(args.phone, args.code)),
);

export const sendBindPhoneSmsCodeAtom = appRuntime.fn<{
  readonly phone: string;
}>()((args, get) => withChatSession(get, (session) => session.sendBindPhoneSmsCode(args.phone)));

export const bindPhoneAtom = appRuntime.fn<{
  readonly phone: string;
  readonly code: string;
}>()((args, get) => withChatSession(get, (session) => session.bindPhone(args.phone, args.code)));

export const updateAccountAtom = appRuntime.fn<{
  readonly username?: string;
  readonly currentPassword?: string;
  readonly newPassword?: string;
}>()((args, get) => withChatSession(get, (session) => session.updateAccount(args)));

export const devSignInAtom = appRuntime.fn((_arg: void, get) =>
  withChatSession(get, (session) => session.devSignIn),
);

export const retryConnectAtom = appRuntime.fn((_arg: void, get) =>
  withChatSession(get, (session) => session.retryConnect),
);

export const signOutAtom = appRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    flushAndResetAnalytics();
    const player = yield* get.result(speechPlayerAtom);
    yield* player.stop;
    return yield* withChatSession(get, (session) => session.signOut);
  }),
);

// loadHistoryAtom 按方向拉取更早的历史页，或重新拉取首屏最新消息。
export const loadHistoryAtom = appRuntime.fn<boolean>()((older, get) =>
  withChatSession(get, (session) => session.loadHistory(older)),
);

// loadNewerHistoryAtom 在历史锚定窗口模式下向更新方向翻页，触达最新后无缝切回实时模式。
export const loadNewerHistoryAtom = appRuntime.fn((_arg: void, get) =>
  withChatSession(get, (session) => session.loadNewerHistory),
);

// returnToLatestAtom 退出历史锚定窗口模式，拉回最新一页消息并滚回最新底部。
export const returnToLatestAtom = appRuntime.fn((_arg: void, get) =>
  withChatSession(get, (session) => session.returnToLatest),
);

// trimOlderMessagesAtom 在停留在最新底部时回收头部超出窗口的旧消息。
export const trimOlderMessagesAtom = appRuntime.fn<number | undefined>()((maxCount, get) =>
  withChatSession(get, (session) => session.trimOlderMessages(maxCount)),
);

export const sendMessageAtom = appRuntime.fn<{
  readonly parts: readonly MessagePart[];
  readonly clientMessageID: string;
}>()((args, get) =>
  Effect.gen(function* () {
    const sent = yield* withChatSession(get, (session) =>
      session.send(args.parts, args.clientMessageID),
    );
    if (sent) {
      const attachmentCount = args.parts.filter(
        (part) => part.type === 'image' || part.type === 'file',
      ).length;
      const hasQuote = args.parts.some((part) => part.type === 'quote');
      trackEvent('send_message', { attachment_count: attachmentCount, has_quote: hasQuote });
    }
    return sent;
  }),
);

// withAttachmentUploadQueue 在动作 Atom 中获取当前活跃的上传队列并执行对应 Effect。
function withAttachmentUploadQueue<A, E>(
  get: Atom.FnContext,
  run: (queue: AttachmentUploadQueue) => Effect.Effect<A, E>,
): Effect.Effect<A, E> {
  return Effect.gen(function* () {
    const queue = yield* get.result(attachmentUploadQueueAtom);
    return yield* run(queue);
  });
}

export const addAttachmentsAtom = appRuntime.fn<{
  readonly token: string;
  readonly files: readonly File[];
  readonly workspaceEnabled: boolean;
}>()((args, get) => {
  trackEvent('add_attachment', { count: args.files.length });
  return withAttachmentUploadQueue(get, (queue) =>
    queue.addFiles(args.token, args.files, args.workspaceEnabled),
  );
});

export const retryAttachmentAtom = appRuntime.fn<{
  readonly id: string;
  readonly token: string;
  readonly workspaceEnabled: boolean;
}>()((args, get) =>
  withAttachmentUploadQueue(get, (queue) =>
    queue.retry(args.id, args.token, args.workspaceEnabled),
  ),
);

export const removeAttachmentAtom = appRuntime.fn<string>()((id, get) =>
  withAttachmentUploadQueue(get, (queue) => queue.remove(id)),
);

export const clearAttachmentsAtom = appRuntime.fn((_arg: void, get) =>
  withAttachmentUploadQueue(get, (queue) => queue.clear),
);

// withSpeechPlayer 在动作 Atom 中获取当前活跃的朗读播放器并执行对应 Effect。
function withSpeechPlayer<A, E>(
  get: Atom.FnContext,
  run: (player: SpeechPlayer) => Effect.Effect<A, E>,
): Effect.Effect<A, E> {
  return Effect.gen(function* () {
    const player = yield* get.result(speechPlayerAtom);
    return yield* run(player);
  });
}

export const playMessageSpeechAtom = appRuntime.fn<{
  readonly token: string;
  readonly messageID: string;
}>()((args, get) => {
  trackEvent('play_speech');
  return withSpeechPlayer(get, (player) => player.play(args.token, args.messageID));
});

export const toggleMessageSpeechAtom = appRuntime.fn((_arg: void, get) =>
  withSpeechPlayer(get, (player) => player.togglePause),
);

export const stopMessageSpeechAtom = appRuntime.fn((_arg: void, get) =>
  withSpeechPlayer(get, (player) => player.stop),
);

export const seekMessageSpeechAtom = appRuntime.fn<number>()((seconds, get) =>
  withSpeechPlayer(get, (player) => player.seek(seconds)),
);

export const cycleSpeechSpeedAtom = appRuntime.fn((_arg: void, get) =>
  withSpeechPlayer(get, (player) => player.cycleSpeed),
);

// transcribeAudioAtom 调用后端 OpenRouter ASR 转写整段 WAV 语音，供输入框语音输入使用。
export const transcribeAudioAtom = appRuntime.fn<{
  readonly token: string;
  readonly wav: Uint8Array;
}>()((args) => transcribeAudioEffect(args.token, args.wav));

// ---- 已保存站点账号与登录请求 Atom ----

export const savedCredentialsAtom = Atom.family((token: string) =>
  appRuntime.atom(fetchCredentialsEffect(token)),
);

export const updateCredentialPasswordAtom = appRuntime.fn<{
  readonly token: string;
  readonly credentialID: string;
  readonly password: string;
}>()((args) => updateCredentialPasswordEffect(args.token, args.credentialID, args.password));

export const deleteCredentialAtom = appRuntime.fn<{
  readonly token: string;
  readonly credentialID: string;
}>()((args) => deleteCredentialEffect(args.token, args.credentialID));

// 每次登录使用独立动作，旧请求清理提交参数时不会中断下一张卡片。
export const submitCredentialRequestAtom = Atom.family((requestID: string) =>
  appRuntime.fn<{
    readonly token: string;
    readonly input: SubmitCredentialInput;
  }>()((args, get) =>
    Effect.gen(function* () {
      yield* submitCredentialRequestEffect(args.token, requestID, args.input);
      trackEvent('resolve_credential_request', { action: 'submit' });
      yield* withChatSession(get, (session) =>
        session.resolveInteraction(args.token, requestID, 'submitted'),
      );
    }),
  ),
);

export const cancelCredentialRequestAtom = appRuntime.fn<{
  readonly token: string;
  readonly requestID: string;
}>()((args, get) =>
  Effect.gen(function* () {
    yield* cancelCredentialRequestEffect(args.token, args.requestID);
    trackEvent('resolve_credential_request', { action: 'cancel' });
    yield* withChatSession(get, (session) =>
      session.resolveInteraction(args.token, args.requestID, 'cancelled'),
    );
  }),
);

// ---- 消息内交互和独立抽屉共用的提交、取消与状态同步 ----

// 按请求隔离表单动作，回执后清理验证码和附件入参时不会重置后一张卡片。
export const submitFormRequestAtom = Atom.family((requestID: string) =>
  appRuntime.fn<{
    readonly token: string;
    readonly values: Readonly<Record<string, FormFieldValue>>;
  }>()((args, get) =>
    Effect.gen(function* () {
      const created = yield* submitFormRequestEffect(args.token, requestID, args.values);
      trackEvent('resolve_form_request', { action: 'submit' });
      yield* withChatSession(get, (session) =>
        session.resolveInteraction(args.token, requestID, 'submitted', created.message),
      );
    }),
  ),
);

export const cancelFormRequestAtom = appRuntime.fn<{
  readonly token: string;
  readonly requestID: string;
}>()((args, get) =>
  Effect.gen(function* () {
    yield* cancelFormRequestEffect(args.token, args.requestID);
    trackEvent('resolve_form_request', { action: 'cancel' });
    yield* withChatSession(get, (session) =>
      session.resolveInteraction(args.token, args.requestID, 'cancelled'),
    );
  }),
);

export const syncInteractionAtom = appRuntime.fn<string>()((requestID, get) =>
  withChatSession(get, (session) => session.syncInteraction(requestID)),
);

// ---- 消息内独立 Question 卡片的回答、跳过与定点同步 ----

export const answerQuestionAtom = Atom.family((questionID: string) =>
  appRuntime.fn<{
    readonly token: string;
    readonly answer: string | readonly string[];
  }>()((args, get) =>
    Effect.gen(function* () {
      const response = yield* answerQuestionEffect(args.token, questionID, args.answer);
      trackEvent('resolve_form_request', { action: 'submit' });
      yield* withChatSession(get, (session) =>
        session.resolveQuestion(args.token, response.question, response.message),
      );
    }),
  ),
);

export const skipQuestionAtom = Atom.family((questionID: string) =>
  appRuntime.fn<{ readonly token: string }>()((args, get) =>
    Effect.gen(function* () {
      const response = yield* skipQuestionEffect(args.token, questionID);
      trackEvent('resolve_form_request', { action: 'cancel' });
      yield* withChatSession(get, (session) =>
        session.resolveQuestion(args.token, response.question),
      );
    }),
  ),
);

export const syncQuestionMessageAtom = appRuntime.fn<string>()((messageID, get) =>
  withChatSession(get, (session) => session.syncQuestionMessage(messageID)),
);

// ---- Web Push 设备通知 Atom ----

export const completeDefaultPushAtom = appRuntime.fn<{
  readonly token: string;
  readonly vapidPublicKey: string;
  readonly permission: Promise<NotificationPermission>;
}>()((args) => completeDefaultPushEffect(args.token, args.vapidPublicKey, args.permission));

// 同一登录下复用相同文件列表的元数据请求，引用按出现顺序组成键。
export const fileMetadataAtom = Atom.family((token: string) =>
  Atom.family((key: string) => appRuntime.atom(resolveFilesEffect(token, key.split('\n')))),
);
