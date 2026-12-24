// 本文件是纯 Effect 聊天会话控制器：登录与消息读写走 HTTP，已登录连接仅通过 WebSocket 接收实时推送与运行状态。

import {
  Cause,
  Deferred,
  Effect,
  Exit,
  Fiber,
  FiberHandle,
  Queue,
  Scope,
  SubscriptionRef,
} from 'effect';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import {
  bindAccountPhoneEffect,
  devLoginEffect,
  fetchInitialMessagesEffect,
  fetchMessageContextEffect,
  fetchOlderMessagesEffect,
  getAuthConfigEffect,
  getAuthSessionEffect,
  listBookmarksEffect,
  listChatFilesEffect,
  loginAccountEffect,
  logoutAuthSessionEffect,
  registerAccountEffect,
  searchMessagesEffect,
  sendBindPhoneSmsCodeEffect,
  sendLoginSmsCodeEffect,
  sendMessageEffect,
  setMessageBookmarkEffect,
  updateAccountEffect,
  verifyLoginSmsCodeEffect,
} from './chatApi.js';
import type {
  AuthAccount,
  AuthToken,
  ChatBookmarksResult,
  ChatSearchResults,
  ChatSharedFileKind,
  ChatSharedFilesResult,
  InitialMessages,
  MessageContextResult,
  UpdateAccountInput,
} from './chatApi.js';
import { AuthError, StorageError, WsConnectionError, formatUserError } from './errors.js';
import type { MessagePart } from './messageAttachments.js';
import { SessionStorage } from './platform.js';
import {
  cleanupPushSubscriptionOnLogoutEffect,
  syncExistingPushSubscriptionEffect,
} from './push.js';
import { openServerEventConnection } from './ServerEventRelay.js';
import type { ServerEventConnection } from './ServerEventRelay.js';
import type {
  ChatMessageRow,
  ChatPage,
  MessageQuestion,
  PendingCredentialRequest,
  PendingFormRequest,
  ServerEvent,
} from './serverEvents.js';

// ChatMessage 是服务器已保存的聊天消息（或流式生成中的临时草稿），发送中的用户输入留在输入框里。
export interface ChatMessage {
  readonly id: string;
  readonly text: string;
  readonly parts: readonly MessagePart[];
  readonly isUser: boolean;
  readonly createdAt: Date;
  readonly position: string;
  readonly isStreaming?: boolean;
  readonly formStatus?: ChatMessageRow['form_status'];
  readonly formSummary?: string;
  readonly questions?: readonly MessageQuestion[];
  readonly bookmarked?: boolean;
}

// StreamingDraft 记录当前正在通过 WebSocket 流式接收中的助手正文草稿；正式消息落库后按 replyId 原地替换。
export interface StreamingDraft {
  readonly replyId: string;
  readonly seq: number;
  readonly text: string;
  readonly startedAt: Date;
}

// MessageContextWindow 描述以某条历史消息为锚点拉取的连续上下文窗口快照，供预览区与主列表无缝交接。
export interface MessageContextWindow {
  readonly messages: readonly ChatMessage[];
  readonly hasMoreBefore: boolean;
  readonly hasMoreAfter: boolean;
}

// NewerHistoryError 记录底部向下翻页或回到最新聊天失败时的提示及对应重试动作。
export interface NewerHistoryError {
  readonly message: string;
  readonly action: 'newer' | 'latest';
}

// ChatState 是对外发布的不可变界面状态快照，供 SubscriptionRef 与细粒度 Atom 订阅。
export interface ChatState {
  readonly messages: readonly ChatMessage[];
  readonly recentMessages: readonly ChatMessage[];
  readonly streamingDraft: StreamingDraft | null;
  readonly initializing: boolean;
  readonly connected: boolean;
  readonly mainThinking: boolean;
  readonly currentStatus: string;
  readonly mainFailed: boolean;
  readonly pendingCredentialRequest: PendingCredentialRequest | null;
  readonly pendingFormRequest: PendingFormRequest | null;
  readonly loadingHistory: boolean;
  readonly hasMoreHistory: boolean;
  readonly historyErrorRetryOlder: boolean;
  readonly loadingNewer: boolean;
  readonly hasMoreNewer: boolean;
  readonly newerError: NewerHistoryError | null;
  readonly latestResetSeq: number;
  readonly bookmarkOverrides: Readonly<Record<string, boolean>>;
  readonly username: string;
  readonly phone: string;
  readonly hasPassword: boolean;
  readonly iconURL: string;
  readonly devLoginAvailable: boolean;
  readonly smsLoginAvailable: boolean;
  readonly sandboxAvailable: boolean;
  readonly turnstileSiteKey: string;
  readonly error: string | null;
  readonly token: string | null;
}

// initialChatState 作为首帧加载前的默认状态，保持各字段不可变引用稳定。
export const initialChatState: ChatState = {
  messages: [],
  recentMessages: [],
  streamingDraft: null,
  initializing: true,
  connected: false,
  mainThinking: false,
  currentStatus: '',
  mainFailed: false,
  pendingCredentialRequest: null,
  pendingFormRequest: null,
  loadingHistory: false,
  hasMoreHistory: true,
  historyErrorRetryOlder: false,
  loadingNewer: false,
  hasMoreNewer: false,
  newerError: null,
  latestResetSeq: 0,
  bookmarkOverrides: {},
  username: '',
  phone: '',
  hasPassword: true,
  iconURL: '/app-icon.png',
  devLoginAvailable: false,
  smsLoginAvailable: false,
  sandboxAvailable: false,
  turnstileSiteKey: '',
  error: null,
  token: null,
};

// 位于最新底部时主列表保留的最近消息条数；超出部分的旧历史会从头部回收，再次上翻时按游标向后端重新拉取。
export const latestMessageWindow = 30;
// 历史搜索默认展示的最近消息条数。
const recentPreviewCount = 6;
// 历史锚定窗口期间在内存缓冲的 WS 推送上限，超出后恢复最新时通过重连续推补齐。
const maxAnchoredBufferedEvents = 60;

// 断线自动重连退避阶梯（秒），推送连接完成 ready 握手后重置为首项。
const reconnectDelaysSeconds = [1, 2, 4, 8, 15] as const;

const offlineConnectError = '当前处于离线状态，恢复网络后将自动连接';

// readPageActive 判断当前页面是否处于前台可见且获焦状态，用于同步服务端 Web Push 免打扰判定。
function readPageActive(): boolean {
  return typeof document === 'undefined' || (!document.hidden && document.hasFocus());
}

// resolveCurrentStatus 在 Main 运行期间规范化展示文案；滚动发布遇到未携带该字段的旧后端时默认回落为「思考中」。
function resolveCurrentStatus(mainThinking: boolean, rawStatus?: string): string {
  if (!mainThinking) return '';
  const trimmed = rawStatus?.trim() ?? '';
  return trimmed || '思考中';
}

// samePendingCredentialRequest 比较两条待填凭据请求是否一致，避免心跳推送触发多余重渲染。
function samePendingCredentialRequest(
  a: PendingCredentialRequest | null,
  b: PendingCredentialRequest | null,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  if (
    a.id !== b.id ||
    a.message_id !== b.message_id ||
    a.site !== b.site ||
    a.site_name !== b.site_name ||
    a.reason !== b.reason
  ) {
    return false;
  }
  const aList = a.saved_accounts ?? [];
  const bList = b.saved_accounts ?? [];
  if (aList.length !== bList.length) return false;
  for (let i = 0; i < aList.length; i += 1) {
    if (aList[i].id !== bList[i].id || aList[i].username !== bList[i].username) return false;
  }
  return true;
}

// samePendingFormRequest 按唯一请求 ID 比较待填通用表单是否一致，避免心跳推送触发多余重渲染。
function samePendingFormRequest(
  a: PendingFormRequest | null,
  b: PendingFormRequest | null,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return a.id === b.id;
}

// chatMessageFromRow 在服务器消息进入界面时统一转换时间和多段内容，正常聊天与历史窗口共用。
export function chatMessageFromRow(row: ChatMessageRow): ChatMessage {
  return {
    id: row.id,
    text: row.text,
    parts: row.parts ?? (row.text ? [{ type: 'text', text: row.text }] : []),
    isUser: row.sender === 'user',
    createdAt: new Date(row.created_at),
    position: row.position,
    formStatus: row.form_status,
    formSummary: row.form_summary,
    questions: row.questions,
    bookmarked: row.bookmarked === true,
  };
}

export type ChatCommandError = ApiError | WsConnectionError | StorageError;

// ChatSession 对外暴露只读状态流及所有聊天命令，完全不依赖 React。
export interface ChatSession {
  readonly stateRef: SubscriptionRef.SubscriptionRef<ChatState>;
  readonly getState: Effect.Effect<ChatState>;
  readonly reconnect: Effect.Effect<void>;
  readonly retryConnect: Effect.Effect<void>;
  readonly setPageActive: (active: boolean) => Effect.Effect<void>;
  readonly suspend: Effect.Effect<void>;
  readonly register: (
    username: string,
    password: string,
    turnstileToken: string,
  ) => Effect.Effect<void, ChatCommandError>;
  readonly login: (
    username: string,
    password: string,
    turnstileToken: string,
  ) => Effect.Effect<void, ChatCommandError>;
  readonly sendLoginSmsCode: (
    phone: string,
    turnstileToken: string,
  ) => Effect.Effect<void, ChatCommandError>;
  readonly loginWithSms: (phone: string, code: string) => Effect.Effect<void, ChatCommandError>;
  readonly sendBindPhoneSmsCode: (phone: string) => Effect.Effect<void, ChatCommandError>;
  readonly bindPhone: (phone: string, code: string) => Effect.Effect<AuthAccount, ChatCommandError>;
  readonly updateAccount: (
    input: UpdateAccountInput,
  ) => Effect.Effect<AuthAccount, ChatCommandError>;
  readonly devSignIn: Effect.Effect<void, ChatCommandError>;
  readonly signOut: Effect.Effect<void, ApiError>;
  readonly resolveInteraction: (
    token: string,
    requestID: string,
    status: 'submitted' | 'cancelled',
    submittedMessage?: ChatMessageRow,
  ) => Effect.Effect<void>;
  readonly resolveQuestion: (
    token: string,
    question: MessageQuestion,
    submittedMessage?: ChatMessageRow,
  ) => Effect.Effect<void>;
  readonly syncQuestionMessage: (messageID: string) => Effect.Effect<void, ChatCommandError>;
  readonly syncInteraction: (requestID: string) => Effect.Effect<void, ApiError>;
  readonly loadHistory: (older?: boolean) => Effect.Effect<void>;
  readonly loadNewerHistory: Effect.Effect<void>;
  readonly jumpToMessage: (
    messageID: string,
    prefetched?: MessageContextWindow,
  ) => Effect.Effect<boolean, ChatCommandError>;
  readonly returnToLatest: Effect.Effect<void>;
  readonly searchMessages: (
    keyword: string,
    before?: string,
  ) => Effect.Effect<ChatSearchResults, ChatCommandError>;
  readonly listBookmarks: (options?: {
    readonly keyword?: string;
    readonly before?: string;
  }) => Effect.Effect<ChatBookmarksResult, ChatCommandError>;
  readonly listChatFiles: (options: {
    readonly kind: ChatSharedFileKind;
    readonly keyword?: string;
    readonly before?: string;
  }) => Effect.Effect<ChatSharedFilesResult, ChatCommandError>;
  readonly setMessageBookmark: (
    messageID: string,
    bookmarked: boolean,
    currentBookmarked: boolean,
  ) => Effect.Effect<boolean, ChatCommandError>;
  readonly loadMessageContext: (
    messageID: string,
    direction: 'around' | 'older' | 'newer',
  ) => Effect.Effect<MessageContextResult, ChatCommandError>;
  readonly trimOlderMessages: (maxCount?: number) => Effect.Effect<number>;
  readonly send: (
    parts: readonly MessagePart[],
    clientMessageID: string,
  ) => Effect.Effect<boolean, ChatCommandError>;
}

// mergeMessageList 按消息 ID 去重合并并按 position 升序排列；空输入时返回原数组引用。
function mergeMessageList(
  current: readonly ChatMessage[],
  incoming: readonly ChatMessage[],
): {
  readonly messages: readonly ChatMessage[];
  readonly changed: boolean;
} {
  if (incoming.length === 0) return { messages: current, changed: false };
  const next = current.slice();
  for (const message of incoming) {
    const index = next.findIndex((existing) => existing.id === message.id);
    if (index < 0) {
      next.push(message);
    } else {
      // HTTP 历史页可能晚于终态推送返回，同一消息的交互与独立问题都不能从终态退回活跃态。
      const existing = next[index];
      const previousStatus = existing.formStatus;
      if (message.formStatus === 'pending' && previousStatus && previousStatus !== 'pending')
        continue;
      const mergedQuestions = mergeMessageQuestions(existing.questions, message.questions);
      const mergedFormSummary = message.formSummary || existing.formSummary;
      next[index] =
        mergedQuestions === message.questions && mergedFormSummary === message.formSummary
          ? message
          : { ...message, questions: mergedQuestions, formSummary: mergedFormSummary };
    }
  }
  next.sort((a, b) => a.position.localeCompare(b.position));
  return { messages: next, changed: true };
}

// mergeMessageQuestions 保持每道 Question 状态单调推进，避免迟到的 HTTP 快照把已回答/已跳过问题回退为 active。
function mergeMessageQuestions(
  existing: readonly MessageQuestion[] | undefined,
  incoming: readonly MessageQuestion[] | undefined,
): readonly MessageQuestion[] | undefined {
  if (!incoming || !existing || existing.length === 0) return incoming ?? existing;
  let changed = false;
  const existingByID = new Map(existing.map((item) => [item.id, item]));
  const next = incoming.map((item) => {
    const prev = existingByID.get(item.id);
    if (prev && prev.status !== 'active' && item.status === 'active') {
      changed = true;
      return prev;
    }
    return item;
  });
  return changed ? next : incoming;
}

// mergeRows 把服务器发来的一页消息合并到已有列表并按 position 排序；无变化时返回原数组引用。
function mergeRows(
  current: readonly ChatMessage[],
  page: ChatPage,
): {
  readonly messages: readonly ChatMessage[];
  readonly changed: boolean;
} {
  const rows = page.messages ?? [];
  if (rows.length === 0) return { messages: current, changed: false };
  return mergeMessageList(current, rows.map(chatMessageFromRow));
}

// collectMainBookmarks 收集服务端消息行中的助手收藏态，供后续统一解除过期本地覆盖。
function collectMainBookmarks(
  rows: readonly ChatMessageRow[] | null | undefined,
  target = new Map<string, boolean>(),
): Map<string, boolean> {
  for (const row of rows ?? []) {
    if (row.sender === 'main') target.set(row.id, row.bookmarked === true);
  }
  return target;
}

// parseChangeCursor 将服务端 int64 变更游标字符串解析为可比较的 BigInt，非法格式返回 null。
function parseChangeCursor(raw?: string): bigint | null {
  if (!raw || !/^\d+$/.test(raw)) return null;
  return BigInt(raw);
}

// maxChangeCursor 保持客户端变更游标单调递增，避免旧 HTTP 快照回拨已有 WS 游标。
function maxChangeCursor(
  current: string | undefined,
  incoming: string | undefined,
): string | undefined {
  if (!incoming) return current;
  if (!current) return incoming;
  const currentValue = parseChangeCursor(current);
  const incomingValue = parseChangeCursor(incoming);
  if (currentValue !== null && incomingValue !== null) {
    return incomingValue > currentValue ? incoming : current;
  }
  return incoming;
}

// touchesLatestPage 判断当前历史窗口尾部是否已与最新一页有交集，避免直接拼合产生中间断层。
function touchesLatestPage(
  windowMessages: readonly ChatMessage[],
  latestMessages: readonly ChatMessage[],
): boolean {
  if (latestMessages.length === 0) return true;
  const lastWindow = windowMessages.at(-1);
  if (!lastWindow) return false;
  return lastWindow.position.localeCompare(latestMessages[0].position) >= 0;
}

// makeChatSession 在调用方 Scope 内创建独立聊天会话；Scope 关闭时自动中断后台推送连接与初始化协程。
export const makeChatSession: Effect.Effect<
  ChatSession,
  never,
  Scope.Scope | SessionStorage | ApiClient
> = Effect.gen(function* () {
  const sessionScope = yield* Effect.scope;
  const storage = yield* SessionStorage;
  const api = yield* ApiClient;
  const provideApi = <A, E>(effect: Effect.Effect<A, E, ApiClient>) =>
    Effect.provideService(effect, ApiClient, api);

  const saved = yield* storage.readSession;
  const stateRef = yield* SubscriptionRef.make<ChatState>({
    ...initialChatState,
    token: saved.token,
    username: saved.username,
    iconURL: saved.iconURL,
  });

  const baseURL = saved.baseURL;
  const bootstrapHandle = yield* FiberHandle.make<void, never>();
  const connectionHandle = yield* FiberHandle.make<void, never>();
  const readyTimeoutHandle = yield* FiberHandle.make<void, never>();
  const pushSyncHandle = yield* FiberHandle.make<void, never>();

  let activeConnection: ServerEventConnection | null = null;
  let reconnectAttempt = 0;
  let historyLoaded = false;
  let authConfigLoaded = false;
  let suspended = false;
  let pageActive = readPageActive();
  let devLoginAttempted = false;
  // 重连按变更序号续推，历史分页只按已读取的历史页推进；迟到的旧回复不应跳过中间一页。
  let lastChangeCursor: string | undefined;
  let oldestHistoryPosition: string | undefined;
  // committedWindowVersion 仅在消息窗口实际替换时递增；navigationSeq 记录最新导航意图；active*LoadSeq 追踪各方向在途分页。
  let committedWindowVersion = 0;
  let navigationSeq = 0;
  let activeOlderLoadSeq = 0;
  let activeNewerLoadSeq = 0;
  // 历史锚定窗口期间暂存并发到达的 WS 推送，切回最新模式时按变更游标补合，避免快照与推送竞态丢消息。
  type BufferedMessagesEvent = {
    readonly cursor: bigint | null;
    readonly event: Extract<ServerEvent, { type: 'messages' }>;
  };
  let anchoredBufferedEvents: BufferedMessagesEvent[] = [];
  let anchoredBufferOverflowed = false;
  // 单消息收藏串行合并状态与后台写入协程：按 messageID 独立运行在会话 Scope 内，点击不同消息互不中断，同消息连点串行补发。
  type BookmarkWaiter = {
    readonly target: boolean;
    readonly deferred: Deferred.Deferred<boolean, ChatCommandError>;
  };
  type BookmarkSyncEntry = {
    committed: boolean;
    desired: boolean;
    inFlight: boolean;
    waiters: BookmarkWaiter[];
  };
  const bookmarkSyncs = new Map<string, BookmarkSyncEntry>();
  const bookmarkWorkers = new Map<string, Fiber.Fiber<void, never>>();
  let bookmarkMutationSeq = 0;
  const lastBookmarkMutationSeq = new Map<string, number>();

  const getState = SubscriptionRef.get(stateRef);
  const updateState = (f: (state: ChatState) => ChatState) => SubscriptionRef.update(stateRef, f);

  // applyBookmarkState 同步更新会话级收藏覆盖表与实时消息列表，保证主列表与历史弹窗一致。
  const applyBookmarkState = (messageID: string, bookmarked: boolean) =>
    updateState((state) => {
      const index = state.messages.findIndex((message) => message.id === messageID);
      let messages = state.messages;
      if (index >= 0 && state.messages[index].bookmarked !== bookmarked) {
        const next = state.messages.slice();
        next[index] = { ...next[index], bookmarked };
        messages = next;
      }
      const nextOverrides =
        state.bookmarkOverrides[messageID] === bookmarked
          ? state.bookmarkOverrides
          : { ...state.bookmarkOverrides, [messageID]: bookmarked };
      if (messages === state.messages && nextOverrides === state.bookmarkOverrides) {
        return state;
      }
      return {
        ...state,
        messages,
        bookmarkOverrides: nextOverrides,
      };
    });

  // reconcileServerBookmarks 用晚于本地变更发起的权威服务端查询结果解除旧覆盖，避免多端更新被会话覆盖表永久遮蔽。
  const reconcileServerBookmarks = (
    observed: ReadonlyMap<string, boolean>,
    requestStartedSeq: number,
  ) =>
    updateState((state) => {
      if (observed.size === 0) return state;
      let nextOverrides: Record<string, boolean> | null = null;
      let nextMessages: ChatMessage[] | null = null;
      for (const [messageID, serverBookmarked] of observed) {
        if (bookmarkSyncs.has(messageID)) continue;
        if ((lastBookmarkMutationSeq.get(messageID) ?? 0) > requestStartedSeq) continue;
        if (messageID in state.bookmarkOverrides) {
          nextOverrides ??= { ...state.bookmarkOverrides };
          delete nextOverrides[messageID];
        }
        const source = nextMessages ?? state.messages;
        const index = source.findIndex((message) => message.id === messageID);
        if (index >= 0 && source[index].bookmarked !== serverBookmarked) {
          nextMessages ??= state.messages.slice();
          nextMessages[index] = { ...nextMessages[index], bookmarked: serverBookmarked };
        }
      }
      if (!nextOverrides && !nextMessages) return state;
      return {
        ...state,
        messages: nextMessages ?? state.messages,
        bookmarkOverrides: nextOverrides ?? state.bookmarkOverrides,
      };
    });
  const clearLocalSession = Effect.gen(function* () {
    historyLoaded = false;
    lastChangeCursor = undefined;
    oldestHistoryPosition = undefined;
    committedWindowVersion += 1;
    navigationSeq += 1;
    activeOlderLoadSeq += 1;
    activeNewerLoadSeq += 1;
    anchoredBufferedEvents = [];
    anchoredBufferOverflowed = false;
    for (const worker of bookmarkWorkers.values()) {
      yield* Fiber.interrupt(worker);
    }
    bookmarkWorkers.clear();
    for (const entry of bookmarkSyncs.values()) {
      for (const waiter of entry.waiters) {
        yield* Deferred.fail(waiter.deferred, new AuthError({ message: '登录已过期，请重新登录' }));
      }
    }
    bookmarkSyncs.clear();
    lastBookmarkMutationSeq.clear();
    yield* FiberHandle.clear(connectionHandle);
    yield* FiberHandle.clear(readyTimeoutHandle);
    yield* storage.clearSession;
    yield* updateState((state) => ({
      ...state,
      token: null,
      phone: '',
      hasPassword: true,
      connected: false,
      sandboxAvailable: false,
      mainThinking: false,
      currentStatus: '',
      mainFailed: false,
      pendingCredentialRequest: null,
      pendingFormRequest: null,
      streamingDraft: null,
      loadingHistory: false,
      hasMoreHistory: true,
      historyErrorRetryOlder: false,
      loadingNewer: false,
      hasMoreNewer: false,
      newerError: null,
      bookmarkOverrides: {},
      messages: [],
      recentMessages: [],
    }));
  });

  // applyHistory 记住连续翻过的最早位置；首屏超过窗口条数时只保留最新窗口并允许继续上翻。
  const applyHistory = (state: ChatState, page: ChatPage): ChatState => {
    const rows = page.messages ?? [];
    const initialLoad = !historyLoaded;
    const first = rows[0]?.position;
    if (first && (!oldestHistoryPosition || first < oldestHistoryPosition)) {
      oldestHistoryPosition = first;
    }
    const merged = mergeRows(state.messages, page);
    historyLoaded = true;
    let messages = merged.messages;
    let trimmed = false;
    if (initialLoad && messages.length > latestMessageWindow) {
      messages = messages.slice(messages.length - latestMessageWindow);
      oldestHistoryPosition = messages[0]?.position;
      trimmed = true;
    }
    return {
      ...state,
      messages,
      recentMessages: state.hasMoreNewer
        ? state.recentMessages
        : messages.slice(-recentPreviewCount),
      hasMoreHistory: trimmed || rows.length > 0,
      historyErrorRetryOlder: false,
    };
  };

  // handleServerEvent 仅消费后端实时推送的 ready 与 messages 事件，驱动连接态、思考态和增量消息合并。
  const handleServerEvent = (event: ServerEvent): Effect.Effect<void> =>
    Effect.gen(function* () {
      switch (event.type) {
        case 'ready': {
          yield* FiberHandle.clear(readyTimeoutHandle);
          reconnectAttempt = 0;
          if (!lastChangeCursor && event.change_cursor) {
            lastChangeCursor = event.change_cursor;
          }
          yield* updateState((state) =>
            state.connected && state.error === null && !state.initializing
              ? state
              : { ...state, connected: true, error: null, initializing: false },
          );
          return;
        }
        case 'messages': {
          lastChangeCursor = maxChangeCursor(lastChangeCursor, event.change_cursor);
          const nextThinking = event.main_thinking === true;
          const nextStatus = resolveCurrentStatus(nextThinking, event.current_status);
          const nextFailed = event.main_failed === true;
          const hasPendingField = event.pending_credential_request !== undefined;
          const nextPending = event.pending_credential_request ?? null;
          const hasPendingFormField = event.pending_form_request !== undefined;
          const nextPendingForm = event.pending_form_request ?? null;
          yield* updateState((state) => {
            if (state.hasMoreNewer) {
              // 历史锚定窗口下暂存并发到达的推送，并同步维护最新 6 条供历史搜索展示。
              anchoredBufferedEvents.push({
                cursor: parseChangeCursor(event.change_cursor),
                event,
              });
              if (anchoredBufferedEvents.length > maxAnchoredBufferedEvents) {
                anchoredBufferedEvents.shift();
                anchoredBufferOverflowed = true;
              }
            }
            const merged = state.hasMoreNewer
              ? { messages: state.messages, changed: false }
              : mergeRows(state.messages, event);
            const recentMerged = state.hasMoreNewer ? mergeRows(state.recentMessages, event) : null;
            const nextRecent = state.hasMoreNewer
              ? recentMerged!.changed
                ? recentMerged!.messages.slice(-recentPreviewCount)
                : state.recentMessages
              : merged.changed
                ? merged.messages.slice(-recentPreviewCount)
                : state.recentMessages;
            const resolvedPending = hasPendingField ? nextPending : state.pendingCredentialRequest;
            const resolvedPendingForm = hasPendingFormField
              ? nextPendingForm
              : state.pendingFormRequest;
            const pendingChanged =
              hasPendingField &&
              !samePendingCredentialRequest(state.pendingCredentialRequest, resolvedPending);
            const pendingFormChanged =
              hasPendingFormField &&
              !samePendingFormRequest(state.pendingFormRequest, resolvedPendingForm);
            const currentDraft = state.streamingDraft;
            const draftCommitted =
              currentDraft !== null &&
              (merged.messages.some((message) => message.id === currentDraft.replyId) ||
                Boolean(event.messages?.some((row) => row.id === currentDraft.replyId)));
            const nextDraft = draftCommitted || !nextThinking ? null : currentDraft;
            const draftChanged = nextDraft !== currentDraft;
            const statusChanged =
              !state.connected ||
              state.mainThinking !== nextThinking ||
              state.currentStatus !== nextStatus ||
              state.mainFailed !== nextFailed ||
              state.error !== null ||
              pendingChanged ||
              pendingFormChanged ||
              draftChanged ||
              nextRecent !== state.recentMessages;
            if (!statusChanged && !merged.changed) return state;
            return {
              ...state,
              connected: true,
              mainThinking: nextThinking,
              currentStatus: nextStatus,
              mainFailed: nextFailed,
              pendingCredentialRequest: resolvedPending,
              // 同一张表单的推送不含暂存数据，保留打开聊天时读到的快照。
              pendingFormRequest: pendingFormChanged
                ? resolvedPendingForm
                : state.pendingFormRequest,
              error: null,
              historyErrorRetryOlder: false,
              messages: merged.messages,
              recentMessages: nextRecent,
              streamingDraft: nextDraft,
            };
          });
          return;
        }
        case 'stream_delta': {
          yield* updateState((state) => {
            if (
              state.messages.some((message) => message.id === event.reply_id) ||
              state.recentMessages.some((message) => message.id === event.reply_id)
            ) {
              return state.streamingDraft?.replyId === event.reply_id
                ? { ...state, streamingDraft: null }
                : state;
            }
            const current = state.streamingDraft;
            if (current && current.replyId === event.reply_id) {
              if (event.seq <= current.seq) return state;
              return {
                ...state,
                streamingDraft: {
                  ...current,
                  seq: event.seq,
                  text: current.text + event.delta,
                },
              };
            }
            return {
              ...state,
              streamingDraft: {
                replyId: event.reply_id,
                seq: event.seq,
                text: event.delta,
                startedAt: new Date(),
              },
            };
          });
          return;
        }
        case 'stream_snapshot': {
          yield* updateState((state) => {
            if (
              state.messages.some((message) => message.id === event.reply_id) ||
              state.recentMessages.some((message) => message.id === event.reply_id)
            ) {
              return state.streamingDraft?.replyId === event.reply_id
                ? { ...state, streamingDraft: null }
                : state;
            }
            const current = state.streamingDraft;
            if (current && current.replyId === event.reply_id && event.seq < current.seq) {
              return state;
            }
            return {
              ...state,
              streamingDraft: {
                replyId: event.reply_id,
                seq: event.seq,
                text: event.text,
                startedAt:
                  current && current.replyId === event.reply_id ? current.startedAt : new Date(),
              },
            };
          });
          return;
        }
        case 'stream_reset': {
          yield* updateState((state) => {
            if (!state.streamingDraft) return state;
            if (event.reply_id && state.streamingDraft.replyId !== event.reply_id) return state;
            return { ...state, streamingDraft: null };
          });
          return;
        }
      }
    });

  // loadAuthConfig 拉取未登录页所需的登录配置；仅在未登录且尚未获取时使用，不建立 WebSocket。
  const loadAuthConfig = (allowAutoDevLogin: boolean): Effect.Effect<void> =>
    Effect.gen(function* () {
      const result = yield* provideApi(getAuthConfigEffect()).pipe(Effect.result);
      if (result._tag === 'Failure') {
        yield* updateState((state) => ({
          ...state,
          error: formatUserError(result.failure, '无法读取登录配置，请刷新重试'),
          initializing: false,
        }));
        return;
      }
      authConfigLoaded = true;
      const config = result.success;
      const shouldDevLogin = allowAutoDevLogin && config.dev_login && !devLoginAttempted;
      if (shouldDevLogin) devLoginAttempted = true;
      yield* updateState((state) => ({
        ...state,
        devLoginAvailable: config.dev_login,
        smsLoginAvailable: config.sms_login === true,
        turnstileSiteKey: config.turnstile_site_key ?? '',
        initializing: shouldDevLogin ? state.initializing : false,
      }));
      if (shouldDevLogin) {
        const loginResult = yield* Effect.gen(function* () {
          const auth = yield* provideApi(devLoginEffect());
          yield* beginAuthenticatedSession(auth, false);
        }).pipe(Effect.result);
        if (loginResult._tag === 'Failure') {
          yield* updateState((state) => ({
            ...state,
            error: formatUserError(loginResult.failure, '开发测试登录失败，请重试'),
            initializing: false,
          }));
        }
      }
    });

  // handleAuthExpired 统一处理 HTTP 401 或 WS unauthorized：清理本地令牌与失效设备的推送订阅并切换回登录态。
  const handleAuthExpired = (message: string | null) =>
    Effect.gen(function* () {
      yield* FiberHandle.clear(pushSyncHandle);
      yield* provideApi(cleanupPushSubscriptionOnLogoutEffect(null));
      yield* clearLocalSession;
      yield* updateState((state) => ({
        ...state,
        error: message,
        initializing: false,
      }));
      yield* loadAuthConfig(true);
    });

  // runConnectionLoop 仅在已登录且联网时维持单向推送 WebSocket，并在断线或首次握手失败后按退避阶梯自动重连。
  const runConnectionLoop: Effect.Effect<void> = Effect.gen(function* () {
    while (!suspended && navigator.onLine) {
      const current = yield* getState;
      const token = current.token;
      if (!token) return;

      let readyTimedOut = false;
      let receivedReady = false;

      const closeReason = yield* Effect.scoped(
        Effect.gen(function* () {
          const connection = yield* openServerEventConnection(
            baseURL,
            token,
            () => pageActive,
            lastChangeCursor,
          ).pipe(Effect.option);
          if (connection._tag === 'None') return '';

          activeConnection = connection.value;
          yield* FiberHandle.run(
            readyTimeoutHandle,
            Effect.sleep('10 seconds').pipe(
              Effect.andThen(
                Effect.sync(() => {
                  readyTimedOut = true;
                }),
              ),
              Effect.andThen(connection.value.close),
            ),
          );

          return yield* Effect.gen(function* () {
            while (true) {
              const signal = yield* Queue.take(connection.value.signals);
              if (signal._tag === 'Closed') return signal.reason;
              if (signal.event.type === 'ready') receivedReady = true;
              yield* handleServerEvent(signal.event);
            }
          }).pipe(
            Effect.ensuring(
              Effect.gen(function* () {
                activeConnection = null;
                yield* FiberHandle.clear(readyTimeoutHandle);
                yield* updateState((state) =>
                  state.connected ||
                  state.mainThinking ||
                  state.currentStatus !== '' ||
                  state.streamingDraft !== null
                    ? {
                        ...state,
                        connected: false,
                        mainThinking: false,
                        currentStatus: '',
                        streamingDraft: null,
                      }
                    : state,
                );
              }),
            ),
          );
        }),
      );

      if (closeReason === 'unauthorized') {
        yield* handleAuthExpired('登录已过期，请重新登录');
        return;
      }
      if (suspended || !navigator.onLine) {
        if (!navigator.onLine) {
          yield* updateState((state) =>
            state.initializing && state.token ? { ...state, error: offlineConnectError } : state,
          );
        }
        return;
      }

      const latest = yield* getState;
      if (!latest.token) return;

      if (latest.initializing && !receivedReady) {
        const failureMessage = readyTimedOut ? '连接超时，正在重试…' : '实时连接失败，正在重试…';
        yield* updateState((state) =>
          state.initializing ? { ...state, error: failureMessage } : state,
        );
      }

      const delaySeconds =
        reconnectDelaysSeconds[Math.min(reconnectAttempt++, reconnectDelaysSeconds.length - 1)] ??
        15;
      yield* Effect.sleep(`${delaySeconds} seconds`);
    }
  });

  const startConnectionLoop = (forceRestart: boolean) =>
    Effect.gen(function* () {
      const current = yield* getState;
      if (suspended || !navigator.onLine || !current.token) return;
      if (!forceRestart && activeConnection) return;
      yield* FiberHandle.run(connectionHandle, runConnectionLoop, {
        onlyIfMissing: !forceRestart,
      });
    });

  // bootstrapAuthenticated 并行拉取会话信息与首屏历史并按退避自动重试；成功后启动 WS，待 ready 握手完成再放行进入聊天页。
  const bootstrapAuthenticated = (token: string, fallbackUsername?: string): Effect.Effect<void> =>
    Effect.gen(function* () {
      let attempt = 0;
      while (!suspended) {
        if (!navigator.onLine) {
          yield* updateState((state) => ({
            ...state,
            token,
            username: fallbackUsername ?? state.username,
            error: offlineConnectError,
          }));
          return;
        }

        const result = yield* Effect.all(
          [provideApi(getAuthSessionEffect(token)), provideApi(fetchInitialMessagesEffect(token))],
          { concurrency: 'unbounded' },
        ).pipe(Effect.result);

        if (result._tag === 'Success') {
          const [session, initial] = result.success;
          lastChangeCursor = initial.change_cursor;
          yield* storage.saveSession(token, session.username).pipe(Effect.ignore);
          yield* updateState((state) =>
            applyHistory(
              {
                ...state,
                token,
                username: session.username,
                phone: session.phone ?? '',
                hasPassword: session.has_password !== false,
                smsLoginAvailable: session.sms_login === true || state.smsLoginAvailable,
                sandboxAvailable: session.sandbox_available,
                mainThinking: initial.main_thinking,
                currentStatus: resolveCurrentStatus(initial.main_thinking, initial.current_status),
                mainFailed: initial.main_failed,
                pendingCredentialRequest: initial.pending_credential_request ?? null,
                pendingFormRequest: initial.pending_form_request ?? null,
                error: null,
              },
              initial,
            ),
          );
          if (!navigator.onLine) {
            yield* updateState((state) =>
              state.initializing ? { ...state, error: offlineConnectError } : state,
            );
            return;
          }
          yield* startConnectionLoop(true);
          yield* FiberHandle.run(
            pushSyncHandle,
            provideApi(syncExistingPushSubscriptionEffect(token)),
          );
          return;
        }

        if (result.failure instanceof AuthError) {
          yield* handleAuthExpired(null);
          return;
        }

        if (!navigator.onLine) {
          yield* updateState((state) => ({
            ...state,
            token,
            username: fallbackUsername ?? state.username,
            error: offlineConnectError,
          }));
          return;
        }

        yield* updateState((state) => ({
          ...state,
          token,
          username: fallbackUsername ?? state.username,
          error: formatUserError(result.failure, '连接服务器失败，正在重试…'),
        }));
        const delaySeconds =
          reconnectDelaysSeconds[Math.min(attempt++, reconnectDelaysSeconds.length - 1)] ?? 15;
        yield* Effect.sleep(`${delaySeconds} seconds`);
      }
    });

  // beginAuthenticatedSession 持久化新令牌并保持 initializing=true，待首屏历史与 WS ready 就绪后再进入聊天页。
  const beginAuthenticatedSession = (
    auth: AuthToken,
    runInBootstrapHandle: boolean,
  ): Effect.Effect<void, StorageError> =>
    Effect.gen(function* () {
      yield* storage.saveSession(auth.token, auth.username);
      historyLoaded = false;
      lastChangeCursor = undefined;
      oldestHistoryPosition = undefined;
      committedWindowVersion += 1;
      navigationSeq += 1;
      activeOlderLoadSeq += 1;
      activeNewerLoadSeq += 1;
      anchoredBufferedEvents = [];
      anchoredBufferOverflowed = false;
      reconnectAttempt = 0;
      yield* updateState((state) => ({
        ...state,
        token: auth.token,
        username: auth.username,
        error: null,
        initializing: true,
      }));
      const task = bootstrapAuthenticated(auth.token, auth.username);
      if (runInBootstrapHandle) {
        yield* FiberHandle.run(bootstrapHandle, task);
      } else {
        yield* task;
      }
    });

  // completeLogin 统一处理注册、密码登录与开发登录：先换取令牌，再进入首屏与 WS 建连门控。
  const completeLogin = (
    loginEffect: Effect.Effect<AuthToken, ApiError, ApiClient>,
  ): Effect.Effect<void, ChatCommandError> =>
    Effect.gen(function* () {
      const auth = yield* provideApi(loginEffect);
      yield* beginAuthenticatedSession(auth, true);
    });

  const reconnect = Effect.gen(function* () {
    suspended = false;
    pageActive = readPageActive();
    if (!navigator.onLine) return;
    const current = yield* getState;
    if (current.token) {
      if (current.initializing && current.error !== null) {
        yield* updateState((state) => (state.initializing ? { ...state, error: null } : state));
      }
      if (!historyLoaded) {
        yield* FiberHandle.run(bootstrapHandle, bootstrapAuthenticated(current.token), {
          onlyIfMissing: true,
        });
      } else if (activeConnection) {
        yield* activeConnection.sendPresence(pageActive);
      } else {
        reconnectAttempt = 0;
        yield* startConnectionLoop(true);
      }
      return;
    }
    if (!authConfigLoaded) {
      yield* FiberHandle.run(bootstrapHandle, loadAuthConfig(true), { onlyIfMissing: true });
    }
  });

  // setPageActive 同步当前页面前台活跃态而不主动断开 WS；若切回前台时连接已断，则重置退避并立即重连。
  const setPageActive = (active: boolean): Effect.Effect<void> =>
    Effect.gen(function* () {
      const changed = pageActive !== active;
      pageActive = active;
      if (changed && activeConnection) {
        yield* activeConnection.sendPresence(active);
      }
      if (!active || suspended || !navigator.onLine) return;
      const current = yield* getState;
      if (current.token) {
        if (!historyLoaded) {
          yield* FiberHandle.run(bootstrapHandle, bootstrapAuthenticated(current.token), {
            onlyIfMissing: true,
          });
        } else if (!activeConnection) {
          reconnectAttempt = 0;
          yield* startConnectionLoop(true);
        }
        return;
      }
      if (!authConfigLoaded) {
        yield* FiberHandle.run(bootstrapHandle, loadAuthConfig(true), { onlyIfMissing: true });
      }
    });

  // retryConnect 供首屏连接失败提示页立即触发重连，跳过当前退避等待。
  const retryConnect = Effect.gen(function* () {
    suspended = false;
    const current = yield* getState;
    if (!current.token) return;
    if (!navigator.onLine) {
      yield* updateState((state) =>
        state.initializing ? { ...state, error: offlineConnectError } : state,
      );
      return;
    }
    reconnectAttempt = 0;
    yield* updateState((state) => (state.error !== null ? { ...state, error: null } : state));
    if (!historyLoaded) {
      yield* FiberHandle.run(bootstrapHandle, bootstrapAuthenticated(current.token));
    } else {
      yield* startConnectionLoop(true);
    }
  });

  const suspend = Effect.gen(function* () {
    suspended = true;
    yield* FiberHandle.clear(bootstrapHandle);
    yield* FiberHandle.clear(connectionHandle);
    yield* FiberHandle.clear(readyTimeoutHandle);
    if (!navigator.onLine) {
      yield* updateState((state) =>
        state.initializing && state.token ? { ...state, error: offlineConnectError } : state,
      );
    }
  });

  // 初始化：已登录时先拉首屏并完成 WS ready 握手再进入聊天页，离线则留在加载页提示等待联网；未登录只拉取 HTTP 登录配置。
  if (navigator.onLine) {
    if (saved.token) {
      yield* FiberHandle.run(bootstrapHandle, bootstrapAuthenticated(saved.token));
    } else {
      yield* FiberHandle.run(bootstrapHandle, loadAuthConfig(true));
    }
  } else if (saved.token) {
    yield* updateState((state) => ({
      ...state,
      error: offlineConnectError,
    }));
  } else {
    yield* updateState((state) => ({
      ...state,
      error: '当前处于离线状态，恢复网络后即可登录',
      initializing: false,
    }));
  }

  // Scope 释放时收尾取消初始化与推送连接。
  yield* Effect.addFinalizer(() =>
    Effect.gen(function* () {
      suspended = true;
      yield* FiberHandle.clear(bootstrapHandle);
      yield* FiberHandle.clear(connectionHandle);
      yield* FiberHandle.clear(readyTimeoutHandle);
      yield* FiberHandle.clear(pushSyncHandle);
    }),
  );

  // mergeBufferedEventsAfterCursor 将 Anchored 期间晚于 HTTP 快照游标到达的 WS 增量补合进来，防止恢复 Live 丢消息或回退状态。
  const mergeBufferedEventsAfterCursor = (
    initial: InitialMessages,
    baseMessages: readonly ChatMessage[],
  ) => {
    const initialCursor = parseChangeCursor(initial.change_cursor);
    const newerEvents = anchoredBufferedEvents.filter(
      (entry) => entry.cursor === null || (initialCursor !== null && entry.cursor > initialCursor),
    );
    const earliestBufferedCursor = anchoredBufferedEvents[0]?.cursor ?? null;
    const needWsResync =
      anchoredBufferOverflowed &&
      initialCursor !== null &&
      (earliestBufferedCursor === null || earliestBufferedCursor > initialCursor);

    let messages = baseMessages;
    let mainThinking = initial.main_thinking;
    let currentStatus = resolveCurrentStatus(initial.main_thinking, initial.current_status);
    let mainFailed = initial.main_failed;
    let pendingCredentialRequest = initial.pending_credential_request ?? null;
    let pendingFormRequest = initial.pending_form_request ?? null;
    let cursor = initial.change_cursor;

    for (const entry of newerEvents) {
      const event = entry.event;
      messages = mergeRows(messages, event).messages;
      mainThinking = event.main_thinking === true;
      currentStatus = resolveCurrentStatus(mainThinking, event.current_status);
      mainFailed = event.main_failed === true;
      if (event.pending_credential_request !== undefined) {
        pendingCredentialRequest = event.pending_credential_request ?? null;
      }
      if (event.pending_form_request !== undefined) {
        pendingFormRequest = event.pending_form_request ?? null;
      }
      cursor = maxChangeCursor(cursor, event.change_cursor) ?? cursor;
    }

    anchoredBufferedEvents = [];
    anchoredBufferOverflowed = false;
    lastChangeCursor = needWsResync
      ? initial.change_cursor
      : maxChangeCursor(lastChangeCursor, cursor);

    return {
      messages,
      mainThinking,
      currentStatus,
      mainFailed,
      pendingCredentialRequest,
      pendingFormRequest,
      needWsResync,
    };
  };

  // resetToLatestWindow 从服务端拉取最新一页历史并切回最新模式，供回到最新按钮、历史窗口发消息与首屏重试共用。
  const resetToLatestWindow = (
    token: string,
    navSeq: number,
    options?: {
      readonly extraRow?: ChatMessageRow;
      readonly failureMessage?: string;
      readonly incrementResetSeq?: boolean;
    },
  ): Effect.Effect<boolean> =>
    Effect.gen(function* () {
      const startedSeq = bookmarkMutationSeq;
      const result = yield* provideApi(fetchInitialMessagesEffect(token)).pipe(Effect.result);
      if (result._tag === 'Failure') {
        if (result.failure instanceof AuthError) {
          yield* handleAuthExpired('登录已过期，请重新登录');
          return false;
        }
        yield* updateState((state) => {
          if (state.token !== token || navSeq !== navigationSeq) return state;
          const fallback = options?.failureMessage ?? '回到最新聊天失败，请重试';
          if (state.hasMoreNewer) {
            return {
              ...state,
              newerError: {
                message: formatUserError(result.failure, fallback),
                action: 'latest',
              },
            };
          }
          return {
            ...state,
            error: formatUserError(result.failure, fallback),
            historyErrorRetryOlder: false,
          };
        });
        return false;
      }

      const initial = result.success;
      const observed = collectMainBookmarks(initial.messages);
      let applied = false;
      let needWsResync = false;
      yield* updateState((state) => {
        if (state.token !== token || navSeq !== navigationSeq) return state;
        applied = true;
        committedWindowVersion += 1;
        activeOlderLoadSeq += 1;
        activeNewerLoadSeq += 1;
        historyLoaded = true;
        const rows = initial.messages ?? [];
        const base = mergeRows([], initial).messages;
        const withExtra = options?.extraRow
          ? mergeRows(base, { messages: [options.extraRow] }).messages
          : base;
        const reconciled = mergeBufferedEventsAfterCursor(initial, withExtra);
        needWsResync = reconciled.needWsResync;
        let messages = reconciled.messages;
        let trimmed = false;
        if (messages.length > latestMessageWindow) {
          messages = messages.slice(messages.length - latestMessageWindow);
          trimmed = true;
        }
        oldestHistoryPosition = messages[0]?.position;
        return {
          ...state,
          messages,
          recentMessages: messages.slice(-recentPreviewCount),
          hasMoreHistory: trimmed || rows.length > 0,
          historyErrorRetryOlder: false,
          hasMoreNewer: false,
          loadingHistory: false,
          loadingNewer: false,
          error: null,
          newerError: null,
          latestResetSeq:
            options?.incrementResetSeq === false ? state.latestResetSeq : state.latestResetSeq + 1,
          mainThinking: reconciled.mainThinking,
          currentStatus: reconciled.currentStatus,
          mainFailed: reconciled.mainFailed,
          pendingCredentialRequest: reconciled.pendingCredentialRequest,
          pendingFormRequest: reconciled.pendingFormRequest,
        };
      });
      if (applied) {
        yield* reconcileServerBookmarks(observed, startedSeq);
        if (needWsResync) {
          yield* startConnectionLoop(true);
        }
      }
      return applied;
    });

  // applyContextWindow 将连续的历史上下文窗口写入主列表；若尾部已接近最新则先对齐最新页，避免丢失期间新消息或产生断层。
  const applyContextWindow = (
    token: string,
    navSeq: number,
    window: MessageContextWindow,
  ): Effect.Effect<boolean, ChatCommandError> =>
    Effect.gen(function* () {
      if (window.messages.length === 0) return false;
      if (window.hasMoreAfter) {
        let applied = false;
        yield* updateState((state) => {
          if (state.token !== token || navSeq !== navigationSeq) return state;
          applied = true;
          committedWindowVersion += 1;
          activeOlderLoadSeq += 1;
          activeNewerLoadSeq += 1;
          if (!state.hasMoreNewer) {
            anchoredBufferedEvents = [];
            anchoredBufferOverflowed = false;
          }
          oldestHistoryPosition = window.messages[0]?.position;
          return {
            ...state,
            messages: window.messages,
            recentMessages: state.hasMoreNewer
              ? state.recentMessages
              : state.messages.slice(-recentPreviewCount),
            hasMoreHistory: window.hasMoreBefore,
            historyErrorRetryOlder: false,
            hasMoreNewer: true,
            loadingHistory: false,
            loadingNewer: false,
            error: null,
            newerError: null,
          };
        });
        return applied;
      }

      const startedSeq = bookmarkMutationSeq;
      const initial = yield* provideApi(fetchInitialMessagesEffect(token)).pipe(
        Effect.tapError((error) =>
          error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
        ),
      );
      const latestMessages = (initial.messages ?? []).map(chatMessageFromRow);
      const observed = collectMainBookmarks(initial.messages);

      let applied = false;
      let needWsResync = false;
      yield* updateState((state) => {
        if (state.token !== token || navSeq !== navigationSeq) return state;
        applied = true;
        committedWindowVersion += 1;
        activeOlderLoadSeq += 1;
        activeNewerLoadSeq += 1;
        if (touchesLatestPage(window.messages, latestMessages)) {
          const combined = mergeMessageList(window.messages, latestMessages).messages;
          const reconciled = mergeBufferedEventsAfterCursor(initial, combined);
          needWsResync = reconciled.needWsResync;
          oldestHistoryPosition = reconciled.messages[0]?.position;
          return {
            ...state,
            messages: reconciled.messages,
            recentMessages: reconciled.messages.slice(-recentPreviewCount),
            hasMoreHistory:
              window.hasMoreBefore ||
              (latestMessages.length > 0 && reconciled.messages[0]?.id !== window.messages[0]?.id),
            historyErrorRetryOlder: false,
            hasMoreNewer: false,
            loadingHistory: false,
            loadingNewer: false,
            error: null,
            newerError: null,
            mainThinking: reconciled.mainThinking,
            currentStatus: reconciled.currentStatus,
            mainFailed: reconciled.mainFailed,
            pendingCredentialRequest: reconciled.pendingCredentialRequest,
            pendingFormRequest: reconciled.pendingFormRequest,
          };
        }
        if (!state.hasMoreNewer) {
          anchoredBufferedEvents = [];
          anchoredBufferOverflowed = false;
        }
        oldestHistoryPosition = window.messages[0]?.position;
        return {
          ...state,
          messages: window.messages,
          recentMessages: state.hasMoreNewer
            ? state.recentMessages
            : state.messages.slice(-recentPreviewCount),
          hasMoreHistory: window.hasMoreBefore,
          historyErrorRetryOlder: false,
          hasMoreNewer: true,
          loadingHistory: false,
          loadingNewer: false,
          error: null,
          newerError: null,
        };
      });
      if (applied) {
        yield* reconcileServerBookmarks(observed, startedSeq);
        if (needWsResync) {
          yield* startConnectionLoop(true);
        }
      }
      return applied;
    });

  return {
    stateRef,
    getState,
    reconnect,
    retryConnect,
    setPageActive,
    suspend,

    register: (username, password, turnstileToken) =>
      completeLogin(registerAccountEffect(username.trim(), password, turnstileToken)),

    login: (username, password, turnstileToken) =>
      completeLogin(loginAccountEffect(username.trim(), password, turnstileToken)),

    sendLoginSmsCode: (phone, turnstileToken) =>
      provideApi(sendLoginSmsCodeEffect(phone.trim(), turnstileToken)),

    loginWithSms: (phone, code) =>
      completeLogin(verifyLoginSmsCodeEffect(phone.trim(), code.trim())),

    sendBindPhoneSmsCode: (phone) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '请先登录' }));
        }
        yield* provideApi(sendBindPhoneSmsCodeEffect(current.token, phone.trim()));
      }),

    bindPhone: (phone, code) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '请先登录' }));
        }
        const updated = yield* provideApi(
          bindAccountPhoneEffect(current.token, phone.trim(), code.trim()),
        );
        yield* updateState((state) => ({
          ...state,
          username: updated.username,
          phone: updated.phone ?? state.phone,
          hasPassword: updated.has_password ?? state.hasPassword,
        }));
        return updated;
      }),

    updateAccount: (input) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '请先登录' }));
        }
        const updated = yield* provideApi(updateAccountEffect(current.token, input));
        yield* storage.saveSession(current.token, updated.username).pipe(Effect.ignore);
        yield* updateState((state) => ({
          ...state,
          username: updated.username,
          phone: updated.phone ?? state.phone,
          hasPassword: updated.has_password ?? state.hasPassword,
        }));
        return updated;
      }),

    devSignIn: completeLogin(devLoginEffect()),

    signOut: Effect.gen(function* () {
      const current = yield* getState;
      // 附件由 HttpOnly Cookie 授权。只有服务端确认撤销或会话已过期，才能向用户显示已退出。
      yield* FiberHandle.clear(pushSyncHandle);
      yield* provideApi(cleanupPushSubscriptionOnLogoutEffect(current.token));
      if (current.token) {
        const result = yield* Effect.result(provideApi(logoutAuthSessionEffect(current.token)));
        if (result._tag === 'Failure' && !(result.failure instanceof AuthError))
          return yield* Effect.fail(result.failure);
      }
      yield* FiberHandle.clear(bootstrapHandle);
      yield* FiberHandle.clear(connectionHandle);
      yield* FiberHandle.clear(readyTimeoutHandle);
      yield* clearLocalSession;
      if (!authConfigLoaded && navigator.onLine) {
        yield* loadAuthConfig(false);
      }
    }),

    // 登录只更新原卡片的回执，只有普通表单才会附带一条可见的用户消息；若正处于历史窗口模式则自动切回最新聊天。
    resolveInteraction: (token, requestID, status, submittedMessage) =>
      Effect.gen(function* () {
        let shouldReturnToLatest = false;
        yield* updateState((state) => {
          if (state.token !== token) return state;
          const form = state.pendingFormRequest?.id === requestID ? state.pendingFormRequest : null;
          const login =
            state.pendingCredentialRequest?.id === requestID
              ? state.pendingCredentialRequest
              : null;
          if (submittedMessage && state.hasMoreNewer) {
            shouldReturnToLatest = true;
          }
          const merged =
            submittedMessage && !state.hasMoreNewer
              ? mergeRows(state.messages, { messages: [submittedMessage] })
              : { messages: state.messages, changed: false };
          if (!form && !login && !merged.changed) return state;
          const messageID = form?.message_id ?? login?.message_id;
          const nextMessages = messageID
            ? merged.messages.map((message) =>
                message.id === messageID
                  ? {
                      ...message,
                      formStatus: status,
                      ...(form?.component === 'Form' &&
                      status === 'submitted' &&
                      submittedMessage?.text
                        ? { formSummary: submittedMessage.text }
                        : {}),
                    }
                  : message,
              )
            : merged.messages;
          return {
            ...state,
            pendingFormRequest: form ? null : state.pendingFormRequest,
            pendingCredentialRequest: login ? null : state.pendingCredentialRequest,
            messages: nextMessages,
            recentMessages: state.hasMoreNewer
              ? submittedMessage
                ? mergeRows(state.recentMessages, { messages: [submittedMessage] }).messages.slice(
                    -recentPreviewCount,
                  )
                : state.recentMessages
              : nextMessages.slice(-recentPreviewCount),
          };
        });
        if (shouldReturnToLatest && submittedMessage) {
          const navSeq = ++navigationSeq;
          const loadSeq = ++activeNewerLoadSeq;
          yield* updateState((state) => ({ ...state, loadingNewer: true, newerError: null }));
          yield* resetToLatestWindow(token, navSeq, {
            extraRow: submittedMessage,
            failureMessage: '已提交表单，但刷新最新聊天失败，请重试',
          }).pipe(
            Effect.ensuring(
              updateState((state) =>
                state.token === token && loadSeq === activeNewerLoadSeq
                  ? { ...state, loadingNewer: false }
                  : state,
              ),
            ),
          );
        }
      }),

    // 独立 Question 回答或跳过后立即更新对应消息的问题终态，并合并新生成的用户回答气泡。
    resolveQuestion: (token, question, submittedMessage) =>
      Effect.gen(function* () {
        let shouldReturnToLatest = false;
        const targetMessageID = question.message_id;
        yield* updateState((state) => {
          if (state.token !== token) return state;
          if (submittedMessage && state.hasMoreNewer) {
            shouldReturnToLatest = true;
          }
          const merged =
            submittedMessage && !state.hasMoreNewer
              ? mergeRows(state.messages, { messages: [submittedMessage] })
              : { messages: state.messages, changed: false };
          const updateList = (list: readonly ChatMessage[]) =>
            list.map((message) => {
              if (targetMessageID && message.id !== targetMessageID) return message;
              if (!message.questions?.some((item) => item.id === question.id)) return message;
              return {
                ...message,
                questions: message.questions.map((item) =>
                  item.id === question.id
                    ? {
                        id: question.id,
                        position: question.position,
                        component: question.component ?? item.component,
                        title: question.title,
                        status: question.status,
                        answer: question.answer,
                      }
                    : item,
                ),
              };
            });
          const nextMessages = updateList(merged.messages);
          const nextRecent = state.hasMoreNewer
            ? submittedMessage
              ? updateList(
                  mergeRows(state.recentMessages, { messages: [submittedMessage] }).messages,
                ).slice(-recentPreviewCount)
              : updateList(state.recentMessages)
            : nextMessages.slice(-recentPreviewCount);
          return {
            ...state,
            messages: nextMessages,
            recentMessages: nextRecent,
          };
        });
        if (shouldReturnToLatest && submittedMessage) {
          const navSeq = ++navigationSeq;
          const loadSeq = ++activeNewerLoadSeq;
          yield* updateState((state) => ({ ...state, loadingNewer: true, newerError: null }));
          yield* resetToLatestWindow(token, navSeq, {
            extraRow: submittedMessage,
            failureMessage: '已提交回答，但刷新最新聊天失败，请重试',
          }).pipe(
            Effect.ensuring(
              updateState((state) =>
                state.token === token && loadSeq === activeNewerLoadSeq
                  ? { ...state, loadingNewer: false }
                  : state,
              ),
            ),
          );
        }
      }),

    // 当 Question 返回 409（已在其他端处理）时按消息 ID 定点刷新，即使该消息位于较早历史也能同步到最新终态。
    syncQuestionMessage: (messageID) =>
      Effect.gen(function* () {
        const { token } = yield* getState;
        if (!token) return;
        const context = yield* provideApi(fetchMessageContextEffect(token, messageID, 'around'));
        const updatedRow = (context.messages ?? []).find((row) => row.id === messageID);
        if (!updatedRow) return;
        const updatedMessage = chatMessageFromRow(updatedRow);
        yield* updateState((state) => {
          if (state.token !== token) return state;
          const replaceIn = (list: readonly ChatMessage[]) =>
            list.map((message) =>
              message.id === messageID
                ? {
                    ...message,
                    questions: mergeMessageQuestions(message.questions, updatedMessage.questions),
                  }
                : message,
            );
          return {
            ...state,
            messages: replaceIn(state.messages),
            recentMessages: replaceIn(state.recentMessages),
          };
        });
      }),

    // 登录和普通交互可能互相取代，必须从同一快照恢复两类请求。推送已换题时舍弃迟到的快照。
    syncInteraction: (requestID) =>
      Effect.gen(function* () {
        const { token, pendingFormRequest, pendingCredentialRequest } = yield* getState;
        if (
          !token ||
          (pendingFormRequest?.id !== requestID && pendingCredentialRequest?.id !== requestID)
        )
          return;
        const initial = yield* provideApi(fetchInitialMessagesEffect(token));
        yield* updateState((state) => {
          if (
            state.token !== token ||
            !samePendingFormRequest(state.pendingFormRequest, pendingFormRequest) ||
            !samePendingCredentialRequest(state.pendingCredentialRequest, pendingCredentialRequest)
          )
            return state;
          const merged = state.hasMoreNewer
            ? { messages: state.messages }
            : mergeRows(state.messages, initial);
          return {
            ...state,
            pendingCredentialRequest: initial.pending_credential_request ?? null,
            pendingFormRequest: initial.pending_form_request ?? null,
            messages: merged.messages,
            recentMessages: state.hasMoreNewer
              ? state.recentMessages
              : merged.messages.slice(-recentPreviewCount),
          };
        });
      }),

    loadHistory: (older = false) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (current.loadingHistory || !current.token || (older && !current.hasMoreHistory)) return;
        const token = current.token;

        if (!older) {
          // 刷新首屏或回到最新：走统一替换逻辑，禁止将最新页直接拼进历史锚定窗口。
          const navSeq = ++navigationSeq;
          const loadSeq = ++activeOlderLoadSeq;
          yield* updateState((state) => ({
            ...state,
            loadingHistory: true,
            error: null,
            historyErrorRetryOlder: false,
          }));
          yield* resetToLatestWindow(token, navSeq, {
            failureMessage: '历史消息加载失败，点击重试',
            incrementResetSeq: current.hasMoreNewer,
          }).pipe(
            Effect.ensuring(
              updateState((state) =>
                state.token === token && loadSeq === activeOlderLoadSeq
                  ? { ...state, loadingHistory: false }
                  : state,
              ),
            ),
          );
          return;
        }

        const beforePosition = oldestHistoryPosition;
        if (!beforePosition) return;
        const winVer = committedWindowVersion;
        const loadSeq = ++activeOlderLoadSeq;
        yield* updateState((state) => ({
          ...state,
          loadingHistory: true,
          error: null,
          historyErrorRetryOlder: false,
        }));

        const task = Effect.gen(function* () {
          const startedSeq = bookmarkMutationSeq;
          const page = yield* provideApi(fetchOlderMessagesEffect(token, beforePosition));
          const observed = collectMainBookmarks(page.messages);
          let applied = false;
          yield* updateState((state) => {
            if (state.token !== token || winVer !== committedWindowVersion) return state;
            applied = true;
            return applyHistory({ ...state, error: null }, page);
          });
          if (applied) {
            yield* reconcileServerBookmarks(observed, startedSeq);
          }
        });

        yield* task.pipe(
          Effect.catch((error) =>
            Effect.gen(function* () {
              if (error instanceof AuthError) {
                yield* handleAuthExpired('登录已过期，请重新登录');
                return;
              }
              yield* updateState((state) =>
                state.token === token && winVer === committedWindowVersion
                  ? {
                      ...state,
                      error: formatUserError(error, '历史消息加载失败，点击重试'),
                      historyErrorRetryOlder: true,
                    }
                  : state,
              );
            }),
          ),
          Effect.ensuring(
            updateState((state) =>
              state.token === token && loadSeq === activeOlderLoadSeq
                ? { ...state, loadingHistory: false }
                : state,
            ),
          ),
        );
      }),

    // loadNewerHistory 在历史锚定窗口模式下向下连续翻页；触达最新后自动对齐最新一页并无缝切回实时模式。
    loadNewerHistory: Effect.gen(function* () {
      const current = yield* getState;
      const anchor = current.messages.at(-1);
      if (!current.token || !current.hasMoreNewer || current.loadingNewer || !anchor) return;
      const token = current.token;
      const winVer = committedWindowVersion;
      const loadSeq = ++activeNewerLoadSeq;
      yield* updateState((state) => ({ ...state, loadingNewer: true, newerError: null }));

      const task = Effect.gen(function* () {
        const startedSeq = bookmarkMutationSeq;
        const page = yield* provideApi(fetchMessageContextEffect(token, anchor.id, 'newer'));
        const observed = collectMainBookmarks(page.messages);
        const incoming = (page.messages ?? []).map(chatMessageFromRow);
        if (page.has_more_after) {
          let applied = false;
          yield* updateState((state) => {
            if (state.token !== token || winVer !== committedWindowVersion) return state;
            applied = true;
            const merged = mergeMessageList(state.messages, incoming);
            return {
              ...state,
              messages: merged.messages,
              hasMoreNewer: true,
              newerError: null,
            };
          });
          if (applied) {
            yield* reconcileServerBookmarks(observed, startedSeq);
          }
          return;
        }

        // 向下翻页已触达最新一侧，再补拉一次最新页并与并发 WS 推送合并，无缝恢复实时模式。
        const initial = yield* provideApi(fetchInitialMessagesEffect(token));
        const latestMessages = (initial.messages ?? []).map(chatMessageFromRow);
        collectMainBookmarks(initial.messages, observed);
        let applied = false;
        let needWsResync = false;
        yield* updateState((state) => {
          if (state.token !== token || winVer !== committedWindowVersion) return state;
          applied = true;
          const afterPage = mergeMessageList(state.messages, incoming).messages;
          if (touchesLatestPage(afterPage, latestMessages)) {
            const combined = mergeMessageList(afterPage, latestMessages).messages;
            const reconciled = mergeBufferedEventsAfterCursor(initial, combined);
            needWsResync = reconciled.needWsResync;
            return {
              ...state,
              messages: reconciled.messages,
              recentMessages: reconciled.messages.slice(-recentPreviewCount),
              hasMoreNewer: false,
              newerError: null,
              mainThinking: reconciled.mainThinking,
              currentStatus: reconciled.currentStatus,
              mainFailed: reconciled.mainFailed,
              pendingCredentialRequest: reconciled.pendingCredentialRequest,
              pendingFormRequest: reconciled.pendingFormRequest,
            };
          }
          return {
            ...state,
            messages: afterPage,
            hasMoreNewer: true,
            newerError: null,
          };
        });
        if (applied) {
          yield* reconcileServerBookmarks(observed, startedSeq);
          if (needWsResync) {
            yield* startConnectionLoop(true);
          }
        }
      });

      yield* task.pipe(
        Effect.catch((error) =>
          Effect.gen(function* () {
            if (error instanceof AuthError) {
              yield* handleAuthExpired('登录已过期，请重新登录');
              return;
            }
            yield* updateState((state) =>
              state.token === token && winVer === committedWindowVersion
                ? {
                    ...state,
                    newerError: {
                      message: formatUserError(error, '后续消息加载失败，点击重试'),
                      action: 'newer',
                    },
                  }
                : state,
            );
          }),
        ),
        Effect.ensuring(
          updateState((state) =>
            state.token === token && loadSeq === activeNewerLoadSeq
              ? { ...state, loadingNewer: false }
              : state,
          ),
        ),
      );
    }),

    // jumpToMessage 将主聊天流定位到指定历史消息：已在当前列表原地命中，否则复用预取上下文或拉取上下文切入历史窗口。
    jumpToMessage: (messageID, prefetched) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        const navSeq = ++navigationSeq;
        // 原地命中时不替换窗口，也不影响当前窗口正在进行的翻页请求。
        if (current.messages.some((message) => message.id === messageID)) {
          return true;
        }
        const token = current.token;
        if (prefetched && prefetched.messages.some((message) => message.id === messageID)) {
          return yield* applyContextWindow(token, navSeq, prefetched);
        }
        const startedSeq = bookmarkMutationSeq;
        const result = yield* provideApi(
          fetchMessageContextEffect(token, messageID, 'around'),
        ).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
        const latest = yield* getState;
        if (latest.token !== token || navSeq !== navigationSeq) {
          return false;
        }
        const observed = collectMainBookmarks(result.messages);
        const messages = (result.messages ?? []).map(chatMessageFromRow);
        const applied = yield* applyContextWindow(token, navSeq, {
          messages,
          hasMoreBefore: result.has_more_before,
          hasMoreAfter: result.has_more_after,
        });
        if (applied) {
          yield* reconcileServerBookmarks(observed, startedSeq);
        }
        return applied;
      }),

    // returnToLatest 退出历史锚定窗口模式并取消在途跳转，必要时拉取最新一页消息并通知列表滚回最新底部。
    returnToLatest: Effect.gen(function* () {
      const current = yield* getState;
      if (!current.token) return;
      const navSeq = ++navigationSeq;
      if (!current.hasMoreNewer) {
        yield* updateState((state) => ({
          ...state,
          latestResetSeq: state.latestResetSeq + 1,
        }));
        return;
      }
      const token = current.token;
      const loadSeq = ++activeNewerLoadSeq;
      yield* updateState((state) => ({ ...state, loadingNewer: true, newerError: null }));
      yield* resetToLatestWindow(token, navSeq).pipe(
        Effect.ensuring(
          updateState((state) =>
            state.token === token && loadSeq === activeNewerLoadSeq
              ? { ...state, loadingNewer: false }
              : state,
          ),
        ),
      );
    }),

    searchMessages: (keyword, before) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        return yield* provideApi(searchMessagesEffect(current.token, keyword, before)).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
      }),

    listBookmarks: (options) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        const token = current.token;
        const startedSeq = bookmarkMutationSeq;
        const trimmedKeyword = options?.keyword?.trim();
        const result = yield* provideApi(
          listBookmarksEffect(token, {
            keyword: trimmedKeyword ? trimmedKeyword : undefined,
            before: options?.before,
          }),
        ).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
        const latest = yield* getState;
        if (latest.token === token) {
          const observed = new Map<string, boolean>();
          for (const item of result.bookmarks) {
            observed.set(item.message_id, true);
          }
          // 无筛选且已返回全部收藏（无下一页）时，不在服务端列表中的旧 true 覆盖也一并解除。
          if (!trimmedKeyword && !options?.before && !result.next_before) {
            for (const [id, value] of Object.entries(latest.bookmarkOverrides)) {
              if (value && !observed.has(id)) {
                observed.set(id, false);
              }
            }
          }
          yield* reconcileServerBookmarks(observed, startedSeq);
        }
        return result;
      }),

    listChatFiles: (options) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        const trimmedKeyword = options.keyword?.trim();
        return yield* provideApi(
          listChatFilesEffect(current.token, {
            kind: options.kind,
            keyword: trimmedKeyword ? trimmedKeyword : undefined,
            before: options.before,
          }),
        ).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
      }),

    setMessageBookmark: (messageID, nextBookmarked, currentBookmarked) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        const token = current.token;
        const deferred = yield* Deferred.make<boolean, ChatCommandError>();
        bookmarkMutationSeq += 1;
        lastBookmarkMutationSeq.set(messageID, bookmarkMutationSeq);

        let entry = bookmarkSyncs.get(messageID);
        if (!entry) {
          entry = {
            committed: currentBookmarked,
            desired: nextBookmarked,
            inFlight: false,
            waiters: [{ target: nextBookmarked, deferred }],
          };
          bookmarkSyncs.set(messageID, entry);
        } else {
          entry.desired = nextBookmarked;
          entry.waiters.push({ target: nextBookmarked, deferred });
        }
        yield* applyBookmarkState(messageID, nextBookmarked);

        // 仅在没有在途协程时为该消息在会话 Scope 内启动独立串行写入协程，避免不同消息互相中断或组件卸载取消请求。
        if (!entry.inFlight) {
          entry.inFlight = true;
          const activeEntry = entry;
          const worker = yield* Effect.forkIn(
            Effect.ensuring(
              Effect.gen(function* () {
                while (activeEntry.desired !== activeEntry.committed) {
                  const sending = activeEntry.desired;
                  const exit = yield* Effect.exit(
                    provideApi(setMessageBookmarkEffect(token, messageID, sending)),
                  );
                  const latest = yield* getState;
                  if (latest.token !== token) {
                    const authErr = new AuthError({ message: '登录已过期，请重新登录' });
                    for (const waiter of activeEntry.waiters) {
                      yield* Deferred.fail(waiter.deferred, authErr);
                    }
                    activeEntry.waiters = [];
                    return;
                  }
                  if (Exit.isSuccess(exit)) {
                    activeEntry.committed = sending;
                    bookmarkMutationSeq += 1;
                    lastBookmarkMutationSeq.set(messageID, bookmarkMutationSeq);
                    yield* applyBookmarkState(messageID, activeEntry.desired);
                    if (activeEntry.desired === activeEntry.committed) {
                      for (const waiter of activeEntry.waiters) {
                        yield* Deferred.succeed(waiter.deferred, activeEntry.committed);
                      }
                      activeEntry.waiters = [];
                    } else {
                      const remaining: BookmarkWaiter[] = [];
                      for (const waiter of activeEntry.waiters) {
                        if (waiter.target === sending) {
                          yield* Deferred.succeed(waiter.deferred, sending);
                        } else {
                          remaining.push(waiter);
                        }
                      }
                      activeEntry.waiters = remaining;
                    }
                    continue;
                  }
                  const error = Cause.squash(exit.cause);
                  if (error instanceof AuthError) {
                    yield* handleAuthExpired('登录已过期，请重新登录');
                    for (const waiter of activeEntry.waiters) {
                      yield* Deferred.failCause(waiter.deferred, exit.cause);
                    }
                    activeEntry.waiters = [];
                    return;
                  }
                  // 在途期间用户已点回原已确认态：失败后与最新意图一致，静默收敛无需报错。
                  if (activeEntry.desired === activeEntry.committed) {
                    yield* applyBookmarkState(messageID, activeEntry.committed);
                    for (const waiter of activeEntry.waiters) {
                      yield* Deferred.succeed(waiter.deferred, activeEntry.committed);
                    }
                    activeEntry.waiters = [];
                    return;
                  }
                  activeEntry.desired = activeEntry.committed;
                  yield* applyBookmarkState(messageID, activeEntry.committed);
                  for (const waiter of activeEntry.waiters) {
                    yield* Deferred.failCause(waiter.deferred, exit.cause);
                  }
                  activeEntry.waiters = [];
                  return;
                }
                for (const waiter of activeEntry.waiters) {
                  yield* Deferred.succeed(waiter.deferred, activeEntry.committed);
                }
                activeEntry.waiters = [];
              }),
              Effect.sync(() => {
                activeEntry.inFlight = false;
                bookmarkWorkers.delete(messageID);
                if (
                  activeEntry.desired === activeEntry.committed &&
                  bookmarkSyncs.get(messageID) === activeEntry
                ) {
                  bookmarkSyncs.delete(messageID);
                }
              }),
            ),
            sessionScope,
          );
          bookmarkWorkers.set(messageID, worker);
        }

        return yield* Deferred.await(deferred);
      }),
    loadMessageContext: (messageID, direction) =>
      Effect.gen(function* () {
        const current = yield* getState;
        if (!current.token) {
          return yield* Effect.fail(new AuthError({ message: '登录已过期，请重新登录' }));
        }
        const token = current.token;
        const startedSeq = bookmarkMutationSeq;
        const result = yield* provideApi(
          fetchMessageContextEffect(token, messageID, direction),
        ).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
        const latest = yield* getState;
        if (latest.token === token) {
          const observed = new Map<string, boolean>();
          for (const row of result.messages ?? []) {
            if (row.sender === 'main') observed.set(row.id, row.bookmarked === true);
          }
          yield* reconcileServerBookmarks(observed, startedSeq);
        }
        return result;
      }),

    trimOlderMessages: (maxCount = latestMessageWindow) =>
      SubscriptionRef.modify(stateRef, (state) => {
        if (state.loadingHistory || state.hasMoreNewer || state.messages.length <= maxCount) {
          return [0, state] as const;
        }
        const removed = state.messages.length - maxCount;
        const kept = state.messages.slice(removed);
        oldestHistoryPosition = kept[0]?.position;
        return [removed, { ...state, messages: kept, hasMoreHistory: true }] as const;
      }),

    send: (parts, clientMessageID) =>
      Effect.gen(function* () {
        const current = yield* getState;
        const text = parts.flatMap((part) => (part.type === 'text' ? [part.text] : [])).join('');
        const quotes = parts.flatMap((part) => (part.type === 'quote' ? [part.quote] : []));
        const images = parts.flatMap((part) => (part.type === 'image' ? [part.image] : []));
        const files = parts.flatMap((part) => (part.type === 'file' ? [part.file] : []));
        const trimmed = text.trim();
        if (
          (!trimmed && quotes.length === 0 && images.length === 0 && files.length === 0) ||
          Array.from(trimmed + quotes.map((quote) => quote.text + (quote.comment ?? '')).join(''))
            .length > 64000 ||
          !current.token
        ) {
          return false;
        }
        const token = current.token;
        const created = yield* provideApi(sendMessageEffect(token, clientMessageID, parts)).pipe(
          Effect.tapError((error) =>
            error instanceof AuthError ? handleAuthExpired('登录已过期，请重新登录') : Effect.void,
          ),
        );
        const latest = yield* getState;
        if (latest.token === token && latest.hasMoreNewer) {
          // 历史锚定窗口下发送新消息后立即切回最新模式，避免新消息与历史切片拼接断层；先更新最近消息缓存。
          const navSeq = ++navigationSeq;
          const loadSeq = ++activeNewerLoadSeq;
          yield* updateState((state) =>
            state.token === token
              ? {
                  ...state,
                  loadingNewer: true,
                  newerError: null,
                  recentMessages: mergeRows(state.recentMessages, {
                    messages: [created.message],
                  }).messages.slice(-recentPreviewCount),
                }
              : state,
          );
          yield* resetToLatestWindow(token, navSeq, {
            extraRow: created.message,
            failureMessage: '消息已发送，但刷新最新聊天失败，请重试',
          }).pipe(
            Effect.ensuring(
              updateState((state) =>
                state.token === token && loadSeq === activeNewerLoadSeq
                  ? { ...state, loadingNewer: false }
                  : state,
              ),
            ),
          );
        } else {
          // 仅合并刚落库的消息，不把 lastChangeCursor 直接跳到该值，避免跳过此前尚未推到的助手消息。
          yield* updateState((state) => {
            if (state.token !== token) return state;
            const merged = mergeRows(state.messages, { messages: [created.message] });
            return {
              ...state,
              messages: merged.messages,
              recentMessages: merged.messages.slice(-recentPreviewCount),
              error: null,
            };
          });
        }
        if (!activeConnection && navigator.onLine && !suspended) {
          yield* startConnectionLoop(false);
        }
        return true;
      }),
  };
});
