// 本文件用 TanStack Virtual 展示聊天历史，通过 Effect Atom 订阅消息与连接态，负责翻页、回收旧历史、展开锚定和引用回看。

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { Effect, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { latestMessageWindow } from '../../../lib/ChatController.js';
import type { ChatMessage, MessageContextWindow } from '../../../lib/ChatController.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import {
  chatSessionAtom,
  chatStateAtom,
  loadHistoryAtom,
  loadNewerHistoryAtom,
  returnToLatestAtom,
  speechPlayerStateAtom,
  trimOlderMessagesAtom,
} from '../../../lib/runtime.js';
import { highlightSearchKeyword, type ChatJumpTarget } from '../history/ChatHistoryContext.js';
import { ChatMessageEntry, getMessageGroupState } from './ChatMessageEntry.js';
import { QuoteSelection, highlightQuote } from './QuoteSelection.js';

// LocateTarget 统一表示主聊天流内待定位并高亮的目标（来自搜索/收藏跳转原文或引用回看）。
interface LocateTarget {
  readonly messageID: string;
  readonly quote: MessageQuote | null;
  readonly searchPattern: RegExp | null;
  readonly focusViewport?: boolean;
}

// PendingToggle 记录用户主动点击展开或收起时的锚定快照，供虚拟列表在尺寸变化同帧决定滚动补偿。
interface PendingToggle {
  readonly id: string;
  readonly action: 'expand' | 'collapse';
  readonly stickyCollapse?: {
    readonly keepTop: boolean;
    readonly footerBottomInViewport: number;
  };
}
// ChatJumpRequest 是带递增序号的原文跳转请求，由 ChatPage 传递给主聊天列表消费。
export interface ChatJumpRequest extends ChatJumpTarget {
  readonly seq: number;
}

const defaultMessageRowHeight = 120;
const virtualOverscanCount = 6;
const atBottomThreshold = 160;
const pinnedBottomThreshold = 4;
const listTrackClass = 'flow-root mx-auto w-full max-w-[800px] px-6 max-[699px]:px-[14px]';

// ChatMessageList 由 TanStack Virtual 计算可见行与偏移，并按展开、收起与贴底场景显式控制尺寸变化的滚动补偿。
export function ChatMessageList({
  onQuote,
  jumpRequest = null,
  onJumpConsumed,
  focusSpeechRequest = 0,
  onSpeechOffscreenChange,
}: {
  onQuote: (quote: MessageQuote) => void;
  jumpRequest?: ChatJumpRequest | null;
  onJumpConsumed?: (seq: number) => void;
  focusSpeechRequest?: number;
  onSpeechOffscreenChange?: (offscreen: boolean) => void;
}) {
  const sessionResult = useAtomValue(chatSessionAtom);
  const committedMessages = useAtomValue(chatStateAtom, (state) => state.messages);
  const streamingDraft = useAtomValue(chatStateAtom, (state) => state.streamingDraft);
  const hasMoreNewer = useAtomValue(chatStateAtom, (state) => state.hasMoreNewer);
  const loadingNewer = useAtomValue(chatStateAtom, (state) => state.loadingNewer);
  const newerError = useAtomValue(chatStateAtom, (state) => state.newerError);
  const latestResetSeq = useAtomValue(chatStateAtom, (state) => state.latestResetSeq);
  const messages = useMemo<readonly ChatMessage[]>(() => {
    // 历史锚定窗口模式下不拼接最新流式草稿，避免旧历史下方出现断层新回复。
    if (!streamingDraft || hasMoreNewer) return committedMessages;
    if (committedMessages.some((message) => message.id === streamingDraft.replyId)) {
      return committedMessages;
    }
    return [
      ...committedMessages,
      {
        id: streamingDraft.replyId,
        text: streamingDraft.text,
        parts: [{ type: 'text', text: streamingDraft.text }],
        isUser: false,
        createdAt: streamingDraft.startedAt,
        position: `stream:${streamingDraft.replyId}`,
        isStreaming: true,
      },
    ];
  }, [committedMessages, streamingDraft, hasMoreNewer]);
  const mainFailed = useAtomValue(chatStateAtom, (state) => state.mainFailed);
  const loadingHistory = useAtomValue(chatStateAtom, (state) => state.loadingHistory);
  const hasMoreHistory = useAtomValue(chatStateAtom, (state) => state.hasMoreHistory);
  const historyErrorRetryOlder = useAtomValue(
    chatStateAtom,
    (state) => state.historyErrorRetryOlder,
  );
  const chatError = useAtomValue(chatStateAtom, (state) => state.error);
  const activeSpeechMessageID = useAtomValue(speechPlayerStateAtom, (state) =>
    state.status === 'loading' || state.status === 'playing' || state.status === 'paused'
      ? state.messageID
      : null,
  );
  const loadHistory = useAtomSet(loadHistoryAtom, { mode: 'promiseExit' });
  const loadNewerHistory = useAtomSet(loadNewerHistoryAtom, { mode: 'promiseExit' });
  const returnToLatest = useAtomSet(returnToLatestAtom, { mode: 'promiseExit' });
  const trimOlderMessages = useAtomSet(trimOlderMessagesAtom, { mode: 'promiseExit' });

  const viewport = useRef<HTMLDivElement | null>(null);
  const viewportObserver = useRef<ResizeObserver | null>(null);
  const lastJumpSeq = useRef(0);
  const lastLatestResetSeq = useRef(latestResetSeq);
  const lastFocusSpeechRequest = useRef(focusSpeechRequest);
  const lastSpeechOffscreen = useRef(false);
  const initialPositioned = useRef(false);
  const browsingHistory = useRef(false);
  const atBottomRef = useRef(true);
  const isScrollingRef = useRef(false);
  const lastStartReachedID = useRef<string | null>(null);
  const lastEndReachedID = useRef<string | null>(null);
  const trimTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const scheduleTrimRef = useRef<() => void>(() => {});
  const loadOlderRef = useRef<() => void>(() => {});
  const loadNewerRef = useRef<() => void>(() => {});
  const scrollToEndRef = useRef<() => void>(() => {});
  const navigation = useRef<LocateTarget | null>(null);
  const clearHighlight = useRef<() => void>(() => {});
  const pendingToggle = useRef<PendingToggle | null>(null);
  const [headerHeight, setHeaderHeight] = useState(0);
  const [locateTarget, setLocateTarget] = useState<LocateTarget | null>(null);
  const [locateError, setLocateError] = useState('');
  const [navigatingTarget, setNavigatingTarget] = useState(false);
  const [pinOlderHistory, setPinOlderHistory] = useState(false);
  const [expandedMessages, setExpandedMessages] = useState(() => new Set<string>());
  const [atBottom, setAtBottom] = useState(true);

  // 草稿与正式回复共用 ID。每条流式回复只在开始时记录展开状态，结束后仍可手动收起。
  const streamingReplyID = streamingDraft?.replyId;
  useEffect(() => {
    if (!streamingReplyID) return;
    setExpandedMessages((current) =>
      current.has(streamingReplyID) ? current : new Set(current).add(streamingReplyID),
    );
  }, [streamingReplyID]);

  const messagesRef = useRef(messages);
  messagesRef.current = messages;
  const loadingHistoryRef = useRef(loadingHistory);
  loadingHistoryRef.current = loadingHistory;
  const hasMoreNewerRef = useRef(hasMoreNewer);
  hasMoreNewerRef.current = hasMoreNewer;
  const activeSpeechMessageIDRef = useRef(activeSpeechMessageID);
  activeSpeechMessageIDRef.current = activeSpeechMessageID;

  // anchorTo: 'end' 自动按消息 key 保持头部翻页与头部回收的阅读位置；
  // directDomUpdates 在 ResizeObserver 同帧直接更新容器高度与各行 top，避免展开时和下一条消息重叠一帧；
  // scrollEndThreshold: -1 把全部高度变化的滚动补偿决策收口到下方的 shouldAdjustScrollPositionOnItemSizeChange。
  const virtualizer = useVirtualizer({
    count: messages.length,
    getScrollElement: () => viewport.current,
    estimateSize: () => defaultMessageRowHeight,
    getItemKey: (index) => messages[index].id,
    overscan: virtualOverscanCount,
    scrollMargin: headerHeight,
    anchorTo: 'end',
    followOnAppend: false,
    scrollEndThreshold: -1,
    directDomUpdates: true,
    directDomUpdatesMode: 'position',
    onChange: (instance) => {
      isScrollingRef.current = instance.isScrolling;
      if (!instance.isScrolling) scheduleTrimRef.current();
      if (!instance.scrollElement || !initialPositioned.current) return;
      const nextAtBottom = instance.isAtEnd(atBottomThreshold);
      if (nextAtBottom !== atBottomRef.current) {
        atBottomRef.current = nextAtBottom;
        setAtBottom(nextAtBottom);
        if (!nextAtBottom) setPinOlderHistory(false);
        else scheduleTrimRef.current();
      }
      const range = instance.range;
      if (!range) return;
      if (range.startIndex > 0) {
        lastStartReachedID.current = null;
      } else {
        const firstMessage = messagesRef.current[0];
        if (
          browsingHistory.current &&
          firstMessage &&
          lastStartReachedID.current !== firstMessage.id
        ) {
          lastStartReachedID.current = firstMessage.id;
          loadOlderRef.current();
        }
      }
      const lastIndex = messagesRef.current.length - 1;
      if (range.endIndex < lastIndex) {
        lastEndReachedID.current = null;
      } else {
        const lastMessage = messagesRef.current[lastIndex];
        if (
          browsingHistory.current &&
          hasMoreNewerRef.current &&
          lastMessage &&
          lastEndReachedID.current !== lastMessage.id
        ) {
          lastEndReachedID.current = lastMessage.id;
          loadNewerRef.current();
        }
      }
    },
  });

  // 显式控制单条消息尺寸变化时是否调整 scrollTop：
  // 展开锁行顶（不补偿）、非吸附收起锁按钮与下方内容（同步补偿）、吸附态收起按顶部可见性保头或回正按钮位置、停在最新底部时继续贴底，其余沿用视口上方补偿规则。
  useLayoutEffect(() => {
    virtualizer.shouldAdjustScrollPositionOnItemSizeChange = (item, delta, instance) => {
      if (pendingToggle.current?.id === item.key) {
        const pending = pendingToggle.current;
        pendingToggle.current = null;
        if (pending.action !== 'collapse') return false;
        if (pending.stickyCollapse) {
          if (pending.stickyCollapse.keepTop) return false;
          const targetScrollTop = Math.max(
            0,
            item.end + delta - pending.stickyCollapse.footerBottomInViewport,
          );
          // 等本轮 resizeItem 提交新高度与各行位置后，在同一帧绘制前把视口回正到按钮原位。
          queueMicrotask(() => {
            instance.scrollToOffset(targetScrollTop, { behavior: 'auto' });
          });
          return false;
        }
        return true;
      }
      if (
        instance.isAtEnd(pinnedBottomThreshold) &&
        !browsingHistory.current &&
        !navigation.current &&
        !hasMoreNewerRef.current
      ) {
        return true;
      }
      const scrollOffset = instance.scrollOffset ?? 0;
      const isFirstMeasure = !instance.itemSizeCache.has(item.key);
      return isFirstMeasure
        ? item.start < scrollOffset
        : item.end <= scrollOffset && instance.scrollDirection !== 'backward';
    };
  }, [virtualizer]);

  // 首次有消息（或清空后重新加载）时直接定位到最新底部。
  useLayoutEffect(() => {
    if (messages.length === 0) {
      initialPositioned.current = false;
      return;
    }
    if (initialPositioned.current) return;
    initialPositioned.current = true;
    virtualizer.scrollToEnd({ behavior: 'auto' });
  }, [messages.length, virtualizer]);

  // 追踪页头高度作为虚拟列表 scrollMargin；输入框增高或移动键盘缩窄视口时，若原本已在底部则同步保持贴底。
  const bindViewport = useCallback((scroller: HTMLDivElement | null) => {
    viewportObserver.current?.disconnect();
    viewportObserver.current = null;
    viewport.current = scroller;
    if (!scroller) return;
    const header = scroller.querySelector<HTMLElement>('[data-chat-list-header]');
    const footer = scroller.querySelector<HTMLElement>('[data-chat-list-footer]');
    let lastClientHeight = scroller.clientHeight;
    let lastHeaderHeight = header?.offsetHeight ?? 0;
    let lastFooterHeight = footer?.offsetHeight ?? 0;
    setHeaderHeight(lastHeaderHeight);
    const observer = new ResizeObserver(() => {
      const nextClientHeight = scroller.clientHeight;
      const nextHeaderHeight = header?.offsetHeight ?? 0;
      const nextFooterHeight = footer?.offsetHeight ?? 0;
      const viewportShrank = nextClientHeight < lastClientHeight;
      const footerGrew = nextFooterHeight > lastFooterHeight;
      lastClientHeight = nextClientHeight;
      lastFooterHeight = nextFooterHeight;
      if (nextHeaderHeight !== lastHeaderHeight) {
        lastHeaderHeight = nextHeaderHeight;
        setHeaderHeight(nextHeaderHeight);
      }
      if (
        (viewportShrank || footerGrew) &&
        atBottomRef.current &&
        !isScrollingRef.current &&
        !navigation.current &&
        !hasMoreNewerRef.current
      ) {
        scrollToEndRef.current();
      }
    });
    observer.observe(scroller);
    if (header) observer.observe(header);
    if (footer) observer.observe(footer);
    viewportObserver.current = observer;
  }, []);

  // 停在最新底部且滚动静止后，延后回收头部超出窗口的旧历史及对应展开记录；若正在朗读较早消息则暂缓回收以便随时回跳。
  const scheduleTrim = useCallback(() => {
    clearTimeout(trimTimer.current);
    const activeSpeechInTrimmedTail = () => {
      const speechID = activeSpeechMessageIDRef.current;
      if (!speechID) return false;
      const list = messagesRef.current;
      const index = list.findIndex((message) => message.id === speechID);
      return index >= 0 && index < list.length - latestMessageWindow;
    };
    const canTrim = () =>
      atBottomRef.current &&
      !isScrollingRef.current &&
      !navigatingTarget &&
      !pinOlderHistory &&
      !loadingHistoryRef.current &&
      !hasMoreNewerRef.current &&
      !activeSpeechInTrimmedTail() &&
      messagesRef.current.length > latestMessageWindow;
    if (!canTrim()) return;
    trimTimer.current = setTimeout(() => {
      if (!canTrim()) return;
      void trimOlderMessages(latestMessageWindow).then((exit) => {
        if (!Exit.isSuccess(exit) || exit.value === 0) return;
        lastStartReachedID.current = null;
        const kept = messagesRef.current.slice(-latestMessageWindow);
        const keptIDs = new Set(kept.map((message) => message.id));
        setExpandedMessages((current) => {
          if (current.size === 0) return current;
          let changed = false;
          const next = new Set<string>();
          for (const id of current) {
            if (keptIDs.has(id)) next.add(id);
            else changed = true;
          }
          return changed ? next : current;
        });
      });
    }, 180);
  }, [navigatingTarget, pinOlderHistory, trimOlderMessages]);
  scheduleTrimRef.current = scheduleTrim;

  useEffect(() => {
    scheduleTrim();
    return () => clearTimeout(trimTimer.current);
  }, [scheduleTrim, messages.length, atBottom]);

  // 用户主动滚轮、触摸或按键时标记正在浏览历史，允许顶部的向上加载触发。
  const handleUserScrollStart = useCallback(() => {
    browsingHistory.current = true;
  }, []);

  // 屏幕足够高时点击翻页可能仍在底部阈值内，临时锁定避免刚拉回的历史被立即裁掉。
  const loadOlderHistory = useCallback(() => {
    if (atBottomRef.current) setPinOlderHistory(true);
    void loadHistory(true);
  }, [loadHistory]);
  loadOlderRef.current = loadOlderHistory;

  const loadNewer = useCallback(() => {
    void loadNewerHistory(undefined);
  }, [loadNewerHistory]);
  loadNewerRef.current = loadNewer;

  // scrollToEnd 直接跳到最新消息底部，由虚拟列表在底部行测高收敛时保持贴底。
  const scrollToEnd = useCallback(() => {
    if (messagesRef.current.length === 0) return;
    virtualizer.scrollToEnd({ behavior: 'auto' });
  }, [virtualizer]);
  scrollToEndRef.current = scrollToEnd;

  // 回到底部按钮取消尚在进行的原文定位；统一经 returnToLatest 递增窗口代次，必要时拉回最新一页并贴底。
  const scrollToBottom = useCallback(() => {
    browsingHistory.current = false;
    navigation.current = null;
    lastStartReachedID.current = null;
    lastEndReachedID.current = null;
    setNavigatingTarget(false);
    setPinOlderHistory(false);
    setLocateTarget(null);
    setLocateError('');
    clearHighlight.current();
    void returnToLatest(undefined);
    if (document.activeElement?.hasAttribute('data-scroll-to-bottom')) {
      viewport.current?.focus({ preventScroll: true });
    }
  }, [returnToLatest]);

  // 回到最新聊天或历史窗口下发消息后，等最新列表挂载完成立即贴底。
  useLayoutEffect(() => {
    if (latestResetSeq === lastLatestResetSeq.current) return;
    lastLatestResetSeq.current = latestResetSeq;
    browsingHistory.current = false;
    navigation.current = null;
    lastStartReachedID.current = null;
    lastEndReachedID.current = null;
    setNavigatingTarget(false);
    setPinOlderHistory(false);
    setLocateTarget(null);
    setLocateError('');
    clearHighlight.current();
    scrollToEnd();
  }, [latestResetSeq, scrollToEnd]);

  // 人已经贴在底部时，仅在原本就处于实时模式期间，新消息插入、流式内容增长或失败提示出现才跟到底部；
  // 向下翻页触底自然切回实时模式时保留当前阅读位置，不跳过刚加载的最后一批消息。
  const tailMessageID = messages.at(-1)?.id;
  const streamingSeq = streamingDraft?.seq ?? 0;
  const footerActive = mainFailed && !hasMoreNewer;
  const previousTailMessageID = useRef<string | undefined>(tailMessageID);
  const previousFooterActive = useRef(footerActive);
  const previousHasMoreNewer = useRef(hasMoreNewer);
  useEffect(() => {
    const previousTail = previousTailMessageID.current;
    const previousFooter = previousFooterActive.current;
    const wasAnchored = previousHasMoreNewer.current;
    previousTailMessageID.current = tailMessageID;
    previousFooterActive.current = footerActive;
    previousHasMoreNewer.current = hasMoreNewer;

    const tailAppended = Boolean(previousTail && tailMessageID && tailMessageID !== previousTail);
    const footerAppeared = footerActive && !previousFooter;
    if (
      (tailAppended || footerAppeared) &&
      !wasAnchored &&
      !hasMoreNewer &&
      atBottomRef.current &&
      !navigation.current
    ) {
      browsingHistory.current = false;
      scrollToEnd();
    }
  }, [tailMessageID, footerActive, hasMoreNewer, scrollToEnd]);

  // 流式输出期间若用户仍停在底部，随每个增量帧平滑跟底，避免新渲染出的正文或 OpenUI 卡片滚出视口。
  useEffect(() => {
    if (streamingSeq === 0) return;
    if (
      atBottomRef.current &&
      !browsingHistory.current &&
      !navigation.current &&
      !hasMoreNewerRef.current
    ) {
      scrollToEnd();
    }
  }, [streamingSeq, scrollToEnd]);

  useEffect(
    () => () => {
      navigation.current = null;
      clearHighlight.current();
      clearTimeout(trimTimer.current);
      viewportObserver.current?.disconnect();
    },
    [],
  );

  // finishNavigation 统一释放当前定位状态，避免失败或异常提前返回时残留 navigation.current 阻塞后续跟底。
  const finishNavigation = useCallback((target: LocateTarget, errorMessage?: string) => {
    if (navigation.current !== target) return;
    navigation.current = null;
    setNavigatingTarget(false);
    setLocateTarget(null);
    if (errorMessage) setLocateError(errorMessage);
  }, []);

  // locateMessage 统一处理「跳转至原文」、「点击引用回看」与「回跳离窗朗读消息」：先确保目标消息进入主列表，再展开并定位高亮。
  const locateMessage = useCallback(
    async (target: LocateTarget, prefetched?: MessageContextWindow | null) => {
      if (!AsyncResult.isSuccess(sessionResult)) return;
      const session = sessionResult.value;
      navigation.current = target;
      browsingHistory.current = false;
      lastStartReachedID.current = null;
      lastEndReachedID.current = null;
      setNavigatingTarget(true);
      clearHighlight.current();
      setLocateError('');

      const exit = await Effect.runPromiseExit(
        session.jumpToMessage(target.messageID, prefetched ?? undefined),
      );
      if (navigation.current !== target) return;
      if (Exit.isFailure(exit) || !exit.value) {
        finishNavigation(
          target,
          target.quote ? '暂时找不到引用原文，请重试' : '找不到这条历史消息，请重试',
        );
        return;
      }
      setExpandedMessages((set) => new Set(set).add(target.messageID));
      setLocateTarget(target);
    },
    [finishNavigation, sessionResult],
  );

  // 响应历史搜索或收藏架的「跳转至原文」请求，消费后立刻通知父组件释放预取上下文。
  useEffect(() => {
    if (!jumpRequest || jumpRequest.seq === lastJumpSeq.current) return;
    lastJumpSeq.current = jumpRequest.seq;
    const { seq, messageID, quote, searchPattern, context } = jumpRequest;
    onJumpConsumed?.(seq);
    void locateMessage({ messageID, quote, searchPattern, focusViewport: true }, context);
  }, [jumpRequest, locateMessage, onJumpConsumed]);

  const handleQuoteNavigate = useCallback(
    (quote: MessageQuote) => {
      void locateMessage({
        messageID: quote.message_id,
        quote: { ...quote },
        searchPattern: null,
      });
    },
    [locateMessage],
  );

  // 先将目标消息滚进视口居中，再等待该行挂载并完成精确高亮定位。
  useEffect(() => {
    if (!locateTarget) return;
    const index = messages.findIndex((message) => message.id === locateTarget.messageID);
    if (index < 0) {
      finishNavigation(
        locateTarget,
        locateTarget.quote ? '暂时找不到引用原文，请重试' : '找不到这条历史消息，请重试',
      );
      return;
    }
    virtualizer.scrollToIndex(index, { align: 'center', behavior: 'auto' });
  }, [finishNavigation, messages, locateTarget, virtualizer]);

  const virtualItems = virtualizer.getVirtualItems();
  const locateTargetMounted = Boolean(
    locateTarget && virtualItems.some((item) => item.key === locateTarget.messageID),
  );

  // 目标行挂载并完成首帧测高后停止虚拟列表自动收敛，再按引用、搜索词或整条消息精确滚动与短暂高亮。
  useEffect(() => {
    if (!locateTarget || !locateTargetMounted) return;
    const target = locateTarget;
    const frame = requestAnimationFrame(() => {
      if (navigation.current !== target) return;
      virtualizer.cancelScroll();
      const element = viewport.current;
      if (!element) {
        finishNavigation(target);
        return;
      }

      if (target.quote) {
        const body = element.querySelector<HTMLElement>(
          `[data-quote-body][data-message-id="${target.messageID}"]`,
        );
        if (!body) {
          finishNavigation(target, '暂时找不到引用原文，请重试');
          return;
        }
        finishNavigation(target);
        const clear = highlightQuote(body, target.quote, element);
        if (target.focusViewport) element.focus({ preventScroll: true });
        const release = () => {
          clearTimeout(timer);
          clear();
          if (clearHighlight.current === release) clearHighlight.current = () => {};
        };
        const timer = setTimeout(release, 3000);
        clearHighlight.current = release;
        return;
      }

      const row = element.querySelector<HTMLElement>(`[data-chat-row="${target.messageID}"]`);
      const bubble = row?.querySelector<HTMLElement>('[data-chat-bubble]');
      if (!row || !bubble) {
        finishNavigation(target, '找不到这条历史消息，请重试');
        return;
      }
      finishNavigation(target);
      const highlighted = target.searchPattern
        ? highlightSearchKeyword(bubble, target.searchPattern)
        : null;
      const rect = (highlighted?.firstRange ?? row).getBoundingClientRect();
      element.scrollTop +=
        rect.top - element.getBoundingClientRect().top - element.clientHeight / 3;
      if (!highlighted?.firstRange) row.setAttribute('data-located', '');
      if (target.focusViewport) element.focus({ preventScroll: true });
      const release = () => {
        clearTimeout(timer);
        row.removeAttribute('data-located');
        highlighted?.cleanup();
        if (clearHighlight.current === release) clearHighlight.current = () => {};
      };
      const timer = setTimeout(release, 3000);
      clearHighlight.current = release;
    });
    return () => cancelAnimationFrame(frame);
  }, [finishNavigation, locateTarget, locateTargetMounted, virtualizer]);

  // 记录用户主动切换展开或收起的目标消息；若在操作栏吸附态收起，同步记录消息顶与操作栏在视口内的相对位置。
  const handleExpandedChange = useCallback((messageID: string, expanded: boolean) => {
    let stickyCollapse: PendingToggle['stickyCollapse'];
    if (!expanded) {
      const scroller = viewport.current;
      const row = scroller?.querySelector<HTMLElement>(`[data-chat-row="${messageID}"]`);
      const footer = row?.querySelector<HTMLElement>('[data-message-footer]');
      if (scroller && row && footer?.dataset.stuck === 'true') {
        const scrollerRect = scroller.getBoundingClientRect();
        const rowTopInViewport = row.getBoundingClientRect().top - scrollerRect.top;
        const footerBottomInViewport = footer.getBoundingClientRect().bottom - scrollerRect.top;
        stickyCollapse = {
          keepTop: rowTopInViewport >= 0,
          footerBottomInViewport,
        };
      }
    }
    const toggle: PendingToggle = {
      id: messageID,
      action: expanded ? 'expand' : 'collapse',
      stickyCollapse,
    };
    pendingToggle.current = toggle;
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        if (pendingToggle.current === toggle) pendingToggle.current = null;
      });
    });
    setExpandedMessages((current) => {
      if (current.has(messageID) === expanded) return current;
      const next = new Set(current);
      if (expanded) next.add(messageID);
      else next.delete(messageID);
      return next;
    });
  }, []);

  const hasMessages = messages.length > 0;

  // 检测正在朗读的消息气泡是否滚出可视区或已随历史跳转离开当前窗口，保证右上角回跳胶囊始终可控。
  const speechIndex = activeSpeechMessageID
    ? messages.findIndex((message) => message.id === activeSpeechMessageID)
    : -1;
  const speechVirtualItem =
    speechIndex >= 0 ? virtualItems.find((item) => item.index === speechIndex) : undefined;
  const scrollerEl = viewport.current;
  const speechOffscreen = Boolean(
    activeSpeechMessageID &&
    (speechIndex < 0 ||
      !speechVirtualItem ||
      !scrollerEl ||
      speechVirtualItem.end <= scrollerEl.scrollTop ||
      speechVirtualItem.start >= scrollerEl.scrollTop + scrollerEl.clientHeight),
  );

  useEffect(() => {
    if (!onSpeechOffscreenChange) return;
    if (lastSpeechOffscreen.current === speechOffscreen) return;
    lastSpeechOffscreen.current = speechOffscreen;
    onSpeechOffscreenChange(speechOffscreen);
  }, [onSpeechOffscreenChange, speechOffscreen]);

  // 点击右上角回跳小胶囊时，在当前窗口内平滑滚回，若该消息已离开当前窗口则切回其所在上下文。
  useEffect(() => {
    if (focusSpeechRequest === lastFocusSpeechRequest.current) return;
    lastFocusSpeechRequest.current = focusSpeechRequest;
    const speechID = activeSpeechMessageIDRef.current;
    if (!speechID) return;
    const index = messagesRef.current.findIndex((message) => message.id === speechID);
    if (index < 0) {
      void locateMessage({
        messageID: speechID,
        quote: null,
        searchPattern: null,
        focusViewport: true,
      });
      return;
    }
    browsingHistory.current = true;
    virtualizer.scrollToIndex(index, { align: 'center', behavior: 'smooth' });
  }, [focusSpeechRequest, locateMessage, virtualizer]);

  const speechOnscreen = Boolean(activeSpeechMessageID) && !speechOffscreen;

  const floatingNotice =
    newerError?.action === 'latest'
      ? {
          message: newerError.message,
          actionLabel: loadingNewer ? '正在重试…' : '重试',
          disabled: loadingNewer,
          onAction: scrollToBottom,
        }
      : locateError
        ? {
            message: locateError,
            actionLabel: '关闭',
            disabled: false,
            onAction: () => setLocateError(''),
          }
        : null;

  return (
    <>
      <div
        ref={bindViewport}
        id="messages"
        className="isolate min-h-0 w-full flex-1 overflow-y-auto overscroll-y-contain [overflow-anchor:none] scrollbar-forest"
        aria-label="聊天消息"
        tabIndex={0}
        onWheel={handleUserScrollStart}
        onTouchStart={handleUserScrollStart}
        onKeyDown={handleUserScrollStart}
      >
        <div data-chat-list-header className={`${listTrackClass} pt-[64px]`}>
          {chatError && (
            <button
              type="button"
              className="bg-transparent p-[8px] text-left text-[16px] text-on-forest-error"
              onClick={() => void loadHistory(historyErrorRetryOlder)}
            >
              {chatError}
            </button>
          )}
          {hasMoreHistory && hasMessages && (
            <button
              type="button"
              className="mx-auto mb-[18px] block bg-transparent px-[12px] py-[8px] text-[15px] text-on-forest-muted"
              disabled={loadingHistory}
              onClick={loadOlderHistory}
            >
              {loadingHistory ? '正在加载…' : '加载更早的消息'}
            </button>
          )}
        </div>
        <div ref={virtualizer.containerRef} style={{ position: 'relative', width: '100%' }}>
          {virtualItems.map((virtualItem) => {
            const message = messages[virtualItem.index];
            const { joinedWithPrevious, endsGroup } = getMessageGroupState(
              messages,
              virtualItem.index,
            );
            return (
              <div
                key={virtualItem.key}
                data-index={virtualItem.index}
                ref={virtualizer.measureElement}
                style={{
                  position: 'absolute', // enter-guard-allow: TanStack Virtual row positioning
                  left: 0,
                  width: '100%',
                }}
              >
                <div
                  className={`${listTrackClass} rounded-md transition-colors duration-200 motion-reduce:transition-none data-[located]:bg-surface-muted/60`}
                  data-chat-row={message.id}
                >
                  <ChatMessageEntry
                    message={message}
                    joinedWithPrevious={joinedWithPrevious}
                    endsGroup={endsGroup}
                    expanded={expandedMessages.has(message.id)}
                    onExpandedChange={handleExpandedChange}
                    onQuoteNavigate={handleQuoteNavigate}
                    enableSpeech
                    stickyFooter
                  />
                </div>
              </div>
            );
          })}
        </div>
        <div data-chat-list-footer className={`${listTrackClass} pb-chat-footer`}>
          {hasMoreNewer && hasMessages && (
            <div className="mt-[18px] text-center">
              {newerError?.action === 'newer' && (
                <p className="mb-1 text-[14px] leading-5 text-on-forest-error" role="alert">
                  {newerError.message}
                </p>
              )}
              <button
                type="button"
                className="mx-auto block bg-transparent px-[12px] py-[8px] text-[15px] text-on-forest-muted"
                disabled={loadingNewer}
                onClick={loadNewer}
              >
                {loadingNewer
                  ? '正在加载…'
                  : newerError?.action === 'newer'
                    ? '重试'
                    : '加载更新的消息'}
              </button>
            </div>
          )}
          {mainFailed && !hasMoreNewer ? (
            <p className="text-[16px] text-on-forest-error" role="alert">
              回复失败，请再发一条消息重试。
            </p>
          ) : null}
        </div>
      </div>
      <QuoteSelection container={viewport} onQuote={onQuote} />
      {floatingNotice && (
        <div
          className={`pointer-events-none absolute left-1/2 z-[3] flex w-[min(calc(100%-28px),520px)] -translate-x-1/2 justify-center transition-[bottom] duration-[160ms] ease-[cubic-bezier(0.32,0.72,0,1)] motion-reduce:transition-none ${
            speechOnscreen ? 'bottom-floating-notice-speech' : 'bottom-floating-notice'
          }`} // enter-guard-allow: floating status strip centered over message feed
        >
          <div
            role="alert"
            className="pointer-events-auto flex max-w-full items-center gap-3 rounded-md bg-error-soft px-3 py-2 text-[14px] leading-5 text-error"
          >
            <span className="min-w-0 wrap-anywhere">{floatingNotice.message}</span>
            <button
              type="button"
              disabled={floatingNotice.disabled}
              className="shrink-0 bg-transparent p-0 text-[14px] leading-5 font-medium text-current underline"
              onClick={floatingNotice.onAction}
            >
              {floatingNotice.actionLabel}
            </button>
          </div>
        </div>
      )}
      {(!atBottom || hasMoreNewer) && (
        <div
          className={`pointer-events-none absolute inset-x-0 z-[3] mx-auto flex w-full max-w-[800px] justify-end px-6 transition-[bottom] duration-[160ms] ease-[cubic-bezier(0.32,0.72,0,1)] max-[699px]:px-[14px] motion-reduce:transition-none ${
            speechOnscreen ? 'bottom-scroll-btn-speech' : 'bottom-scroll-btn'
          }`} // enter-guard-allow: floating scroll-to-bottom control aligned to right edge of reading track
        >
          <button
            type="button"
            data-scroll-to-bottom
            className="pointer-events-auto grid size-9 place-items-center rounded-full border border-bubble-border bg-surface p-0 text-accent-text shadow-card transition-[background-color,scale] duration-[140ms] ease-in-out hover:bg-surface-muted active:scale-[0.95] pointer-coarse:size-10 motion-reduce:transition-none [&_svg]:size-[18px]"
            aria-label={hasMoreNewer ? '回到最新聊天' : '滚动到底部'}
            title={hasMoreNewer ? '回到最新聊天' : '滚动到底部'}
            disabled={loadingNewer}
            onPointerDown={(event) => {
              // 鼠标按下时保留输入焦点；WebKit 需要触摸的默认行为才能随后发出 click。
              if (event.pointerType === 'mouse') event.preventDefault();
            }}
            onClick={scrollToBottom}
          >
            <svg viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <path
                d="M12 5v14m-6-6 6 6 6-6"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </button>
        </div>
      )}
    </>
  );
}
