// 本文件用 TanStack Virtual 展示聊天历史，通过 Effect Atom 订阅消息与连接态，负责翻页、回收旧历史、展开锚定和引用回看。

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { Effect, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { latestMessageWindow } from '../../../lib/ChatController.js';
import type { ChatMessage } from '../../../lib/ChatController.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import {
  chatSessionAtom,
  chatStateAtom,
  loadHistoryAtom,
  speechPlayerStateAtom,
  trimOlderMessagesAtom,
} from '../../../lib/runtime.js';
import { ChatMessageEntry, getMessageGroupState } from './ChatMessageEntry.js';
import { QuoteSelection, highlightQuote } from './QuoteSelection.js';

const defaultMessageRowHeight = 120;
const virtualOverscanCount = 6;
const atBottomThreshold = 160;
const pinnedBottomThreshold = 4;
const listTrackClass = 'flow-root mx-auto w-full max-w-[800px] px-6 max-[699px]:px-[14px]';

// ChatMessageList 由 TanStack Virtual 计算可见行与偏移，并按展开、收起与贴底场景显式控制尺寸变化的滚动补偿。
export function ChatMessageList({
  onQuote,
  latestRequest,
  focusSpeechRequest = 0,
  onSpeechOffscreenChange,
}: {
  onQuote: (quote: MessageQuote) => void;
  latestRequest: number;
  focusSpeechRequest?: number;
  onSpeechOffscreenChange?: (offscreen: boolean) => void;
}) {
  const sessionResult = useAtomValue(chatSessionAtom);
  const committedMessages = useAtomValue(chatStateAtom, (state) => state.messages);
  const streamingDraft = useAtomValue(chatStateAtom, (state) => state.streamingDraft);
  const messages = useMemo<readonly ChatMessage[]>(() => {
    if (!streamingDraft) return committedMessages;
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
  }, [committedMessages, streamingDraft]);
  const mainFailed = useAtomValue(chatStateAtom, (state) => state.mainFailed);
  const loadingHistory = useAtomValue(chatStateAtom, (state) => state.loadingHistory);
  const hasMoreHistory = useAtomValue(chatStateAtom, (state) => state.hasMoreHistory);
  const chatError = useAtomValue(chatStateAtom, (state) => state.error);
  const activeSpeechMessageID = useAtomValue(speechPlayerStateAtom, (state) =>
    state.status === 'loading' || state.status === 'playing' || state.status === 'paused'
      ? state.messageID
      : null,
  );
  const loadHistory = useAtomSet(loadHistoryAtom, { mode: 'promiseExit' });
  const trimOlderMessages = useAtomSet(trimOlderMessagesAtom, { mode: 'promiseExit' });

  const viewport = useRef<HTMLDivElement | null>(null);
  const viewportObserver = useRef<ResizeObserver | null>(null);
  const lastLatestRequest = useRef(latestRequest);
  const lastFocusSpeechRequest = useRef(focusSpeechRequest);
  const lastSpeechOffscreen = useRef(false);
  const initialPositioned = useRef(false);
  const browsingHistory = useRef(false);
  const atBottomRef = useRef(true);
  const isScrollingRef = useRef(false);
  const lastStartReachedID = useRef<string | null>(null);
  const trimTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const scheduleTrimRef = useRef<() => void>(() => {});
  const loadOlderRef = useRef<() => void>(() => {});
  const scrollToEndRef = useRef<() => void>(() => {});
  const navigation = useRef<MessageQuote | null>(null);
  const clearHighlight = useRef<() => void>(() => {});
  const pendingToggle = useRef<{ id: string; action: 'expand' | 'collapse' } | null>(null);
  const [headerHeight, setHeaderHeight] = useState(0);
  const [quoteTarget, setQuoteTarget] = useState<MessageQuote | null>(null);
  const [quoteError, setQuoteError] = useState('');
  const [navigatingQuote, setNavigatingQuote] = useState(false);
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
        return;
      }
      const firstMessage = messagesRef.current[0];
      if (
        browsingHistory.current &&
        firstMessage &&
        lastStartReachedID.current !== firstMessage.id
      ) {
        lastStartReachedID.current = firstMessage.id;
        loadOlderRef.current();
      }
    },
  });

  // 显式控制单条消息尺寸变化时是否调整 scrollTop：
  // 展开锁行顶（不补偿）、收起锁按钮与下方内容（同步补偿）、停在最新底部时继续贴底，其余沿用视口上方补偿规则。
  useLayoutEffect(() => {
    virtualizer.shouldAdjustScrollPositionOnItemSizeChange = (item, _delta, instance) => {
      if (pendingToggle.current?.id === item.key) {
        const { action } = pendingToggle.current;
        pendingToggle.current = null;
        return action === 'collapse';
      }
      if (
        instance.isAtEnd(pinnedBottomThreshold) &&
        !browsingHistory.current &&
        !navigation.current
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
        !navigation.current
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
      !navigatingQuote &&
      !pinOlderHistory &&
      !loadingHistoryRef.current &&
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
  }, [navigatingQuote, pinOlderHistory, trimOlderMessages]);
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

  // scrollToEnd 直接跳到最新消息底部，由虚拟列表在底部行测高收敛时保持贴底。
  const scrollToEnd = useCallback(() => {
    if (messagesRef.current.length === 0) return;
    virtualizer.scrollToEnd({ behavior: 'auto' });
  }, [virtualizer]);
  scrollToEndRef.current = scrollToEnd;

  // 回到底部按钮取消尚在翻页或等待高亮的引用，并立即跳到最新消息底部。
  const scrollToBottom = useCallback(() => {
    browsingHistory.current = false;
    navigation.current = null;
    setNavigatingQuote(false);
    setPinOlderHistory(false);
    setQuoteTarget(null);
    clearHighlight.current();
    scrollToEnd();
    if (document.activeElement?.hasAttribute('data-scroll-to-bottom')) {
      viewport.current?.focus({ preventScroll: true });
    }
  }, [scrollToEnd]);

  // 人已经贴在底部时，新消息插入、流式内容增长或失败提示出现立即跟到底部；正在看更早消息时保持原地不动。
  const tailMessageID = messages.at(-1)?.id;
  const streamingSeq = streamingDraft?.seq ?? 0;
  const footerActive = mainFailed;
  const previousTailMessageID = useRef<string | undefined>(tailMessageID);
  const previousFooterActive = useRef(footerActive);
  useEffect(() => {
    const previousTail = previousTailMessageID.current;
    const previousFooter = previousFooterActive.current;
    previousTailMessageID.current = tailMessageID;
    previousFooterActive.current = footerActive;

    const tailAppended = Boolean(previousTail && tailMessageID && tailMessageID !== previousTail);
    const footerAppeared = footerActive && !previousFooter;
    if ((tailAppended || footerAppeared) && atBottomRef.current && !navigation.current) {
      browsingHistory.current = false;
      scrollToEnd();
    }
  }, [tailMessageID, footerActive, scrollToEnd]);

  // 流式输出期间若用户仍停在底部，随每个增量帧平滑跟底，避免新渲染出的正文或 OpenUI 卡片滚出视口。
  useEffect(() => {
    if (streamingSeq === 0) return;
    if (atBottomRef.current && !browsingHistory.current && !navigation.current) {
      scrollToEnd();
    }
  }, [streamingSeq, scrollToEnd]);

  // 从搜索返回最新聊天时，复用回底按钮的行为。
  useEffect(() => {
    if (latestRequest !== lastLatestRequest.current) {
      lastLatestRequest.current = latestRequest;
      scrollToBottom();
    }
  }, [latestRequest, scrollToBottom]);

  useEffect(
    () => () => {
      navigation.current = null;
      clearHighlight.current();
      clearTimeout(trimTimer.current);
      viewportObserver.current?.disconnect();
    },
    [],
  );

  // 引用可能指向更早的一页；先取到消息并展开正文，再滚到被引用的文字。
  const navigateQuote = useCallback(
    async (quote: MessageQuote) => {
      if (!AsyncResult.isSuccess(sessionResult)) return;
      const session = sessionResult.value;
      const target = { ...quote };
      navigation.current = target;
      browsingHistory.current = false;
      setNavigatingQuote(true);
      clearHighlight.current();
      setQuoteError('');
      let current = Effect.runSync(session.getState);
      while (!current.messages.some((message) => message.id === quote.message_id)) {
        const count = current.messages.length;
        if (current.hasMoreHistory && !current.loadingHistory) {
          await Effect.runPromise(session.loadHistory(true));
        }
        if (navigation.current !== target) return;
        current = Effect.runSync(session.getState);
        if (current.messages.length === count) {
          setNavigatingQuote(false);
          setQuoteError('暂时找不到引用原文，请加载历史后重试');
          return;
        }
      }
      setExpandedMessages((set) => new Set(set).add(quote.message_id));
      setQuoteTarget(target);
    },
    [sessionResult],
  );

  const handleQuoteNavigate = useCallback(
    (quote: MessageQuote) => {
      void navigateQuote(quote);
    },
    [navigateQuote],
  );

  // 先将引用所在消息滚进视口居中，再等待该行挂载并完成高亮定位。
  useEffect(() => {
    if (!quoteTarget) return;
    const index = messages.findIndex((message) => message.id === quoteTarget.message_id);
    if (index < 0) {
      setNavigatingQuote(false);
      setQuoteTarget(null);
      setQuoteError('暂时找不到引用原文，请加载历史后重试');
      return;
    }
    virtualizer.scrollToIndex(index, { align: 'center', behavior: 'auto' });
  }, [messages, quoteTarget, virtualizer]);

  const virtualItems = virtualizer.getVirtualItems();
  const quoteTargetMounted = Boolean(
    quoteTarget && virtualItems.some((item) => item.key === quoteTarget.message_id),
  );

  // 目标行挂载并完成首帧测高后停止虚拟列表的自动收敛，再按引用字符范围精确居中与高亮。
  useEffect(() => {
    if (!quoteTarget || !quoteTargetMounted) return;
    const quote = quoteTarget;
    const frame = requestAnimationFrame(() => {
      if (navigation.current !== quote) return;
      virtualizer.cancelScroll();
      setNavigatingQuote(false);
      setQuoteTarget(null);
      const element = viewport.current;
      const body = element?.querySelector<HTMLElement>(
        `[data-quote-body][data-message-id="${quote.message_id}"]`,
      );
      if (!element || !body) {
        setQuoteError('暂时找不到引用原文，请加载历史后重试');
        return;
      }
      const clear = highlightQuote(body, quote, element);
      const timer = setTimeout(clear, 3000);
      clearHighlight.current = () => {
        clearTimeout(timer);
        clear();
      };
    });
    return () => cancelAnimationFrame(frame);
  }, [quoteTarget, quoteTargetMounted, virtualizer]);

  // 记录用户主动切换展开或收起的目标消息，供 TanStack Virtual 同帧决定是否补偿 scrollTop。
  const handleExpandedChange = useCallback((messageID: string, expanded: boolean) => {
    const toggle = {
      id: messageID,
      action: expanded ? ('expand' as const) : ('collapse' as const),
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

  // 检测正在朗读的消息气泡是否滚出当前可视区，仅滚出视口时通知右上角显示回跳小胶囊。
  const speechIndex = activeSpeechMessageID
    ? messages.findIndex((message) => message.id === activeSpeechMessageID)
    : -1;
  const speechVirtualItem =
    speechIndex >= 0 ? virtualItems.find((item) => item.index === speechIndex) : undefined;
  const scrollerEl = viewport.current;
  const speechOffscreen = Boolean(
    activeSpeechMessageID &&
    speechIndex >= 0 &&
    (!speechVirtualItem ||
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

  // 点击右上角回跳小胶囊时平滑滚回正在朗读的气泡所在位置。
  useEffect(() => {
    if (focusSpeechRequest === lastFocusSpeechRequest.current) return;
    lastFocusSpeechRequest.current = focusSpeechRequest;
    const speechID = activeSpeechMessageIDRef.current;
    if (!speechID) return;
    const index = messagesRef.current.findIndex((message) => message.id === speechID);
    if (index < 0) return;
    browsingHistory.current = true;
    virtualizer.scrollToIndex(index, { align: 'center', behavior: 'smooth' });
  }, [focusSpeechRequest, virtualizer]);

  return (
    <>
      <div
        ref={bindViewport}
        id="messages"
        className="min-h-0 w-full flex-1 overflow-y-auto overscroll-y-contain [overflow-anchor:none] scrollbar-forest"
        aria-label="聊天消息"
        tabIndex={0}
        onWheel={handleUserScrollStart}
        onTouchStart={handleUserScrollStart}
        onKeyDown={handleUserScrollStart}
      >
        <div data-chat-list-header className={`${listTrackClass} pt-[64px]`}>
          {quoteError && (
            <p className="text-[16px] text-on-forest-error" role="status">
              {quoteError}
            </p>
          )}
          {chatError && (
            <button
              type="button"
              className="bg-transparent p-[8px] text-left text-[16px] text-on-forest-error"
              onClick={() => void loadHistory(false)}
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
                <div className={listTrackClass} data-chat-row={message.id}>
                  <ChatMessageEntry
                    message={message}
                    joinedWithPrevious={joinedWithPrevious}
                    endsGroup={endsGroup}
                    expanded={expandedMessages.has(message.id)}
                    onExpandedChange={handleExpandedChange}
                    onQuoteNavigate={handleQuoteNavigate}
                    enableSpeech
                  />
                </div>
              </div>
            );
          })}
        </div>
        <div data-chat-list-footer className={`${listTrackClass} pb-chat-footer`}>
          {mainFailed ? (
            <p
              className="mt-4 rounded-md bg-surface-muted px-3 py-2.5 text-sm leading-5 font-normal text-ink-secondary"
              role="alert"
            >
              System overload, please wait.
            </p>
          ) : null}
        </div>
      </div>
      <QuoteSelection container={viewport} onQuote={onQuote} />
      {!atBottom && (
        <button
          type="button"
          data-scroll-to-bottom
          className="absolute bottom-scroll-btn left-1/2 z-[3] grid size-[42px] -translate-x-1/2 place-items-center rounded-full border border-bubble-border bg-surface p-0 text-accent-text shadow-card transition-[background-color,scale] duration-[140ms] ease-in-out hover:bg-surface-muted active:scale-[0.95] motion-reduce:transition-none [&_svg]:size-[24px]" // enter-guard-allow: floating scroll-to-bottom button over message feed
          aria-label="滚动到底部"
          title="滚动到底部"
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
      )}
    </>
  );
}
