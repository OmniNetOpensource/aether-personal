// 本文件展示独立的历史上下文窗口：按消息 ID 定位、展开并高亮原文，使用 Effect Atom 请求上下文并自动中断过期请求。

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { PreviewCard } from '@base-ui/react/preview-card';
import { useAtomSet } from '@effect/atom-react';
import { Cause, Exit } from 'effect';
import { chatMessageFromRow } from '../../../lib/ChatController.js';
import type { ChatMessage } from '../../../lib/ChatController.js';
import { formatCauseError } from '../../../lib/errors.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import { loadMessageContextAtom } from '../../../lib/runtime.js';
import { SourcePreviews, type SourceLink } from '../../markdown/SourcePreviews.js';
import { ChatMessageEntry, getMessageGroupState } from '../messages/ChatMessageEntry.js';
import { highlightQuote } from '../messages/QuoteSelection.js';

// 已加载的历史与正常聊天分开保存，单侧翻页失败时仍保留当前内容。
type ContextState =
  | { readonly status: 'loading' }
  | { readonly status: 'error'; readonly error: string }
  | {
      readonly status: 'ready';
      readonly messages: readonly ChatMessage[];
      readonly hasMoreBefore: boolean;
      readonly hasMoreAfter: boolean;
      readonly loading: 'older' | 'newer' | null;
      readonly error: string | null;
    };

// ChatHistoryContext 共用聊天气泡与时间分组，命中的长消息默认展开，向上翻页时按高度差保持当前阅读位置。
export function ChatHistoryContext({
  messageID,
  keyword,
  backLabel = '返回搜索结果',
  title,
  onBack,
  onClose,
  onLatest,
}: {
  messageID: string;
  keyword: string;
  backLabel?: string;
  title?: string;
  onBack: () => void;
  onClose: () => void;
  onLatest: () => void;
}) {
  const loadContext = useAtomSet(loadMessageContextAtom, { mode: 'promiseExit' });
  const viewport = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const paging = useRef(false);
  const activeAnchorID = useRef(messageID);
  const pendingAnchorScroll = useRef(false);
  const prependAnchor = useRef<{ scrollHeight: number; scrollTop: number } | null>(null);
  const clearQuoteHighlight = useRef<() => void>(() => {});
  const [anchor, setAnchor] = useState<{ readonly id: string; readonly quote?: MessageQuote }>({
    id: messageID,
  });
  const [state, setState] = useState<ContextState>({ status: 'loading' });
  const [retry, setRetry] = useState(0);
  const [expanded, setExpanded] = useState(() => new Set([messageID]));
  const [preview] = useState(() => PreviewCard.createHandle<SourceLink>());

  // 每次锚点切换发起新请求，AtomResultFn 自动中断上一条未完成的上下文加载。
  useEffect(() => {
    let active = true;
    activeAnchorID.current = anchor.id;
    paging.current = false;
    pendingAnchorScroll.current = true;
    prependAnchor.current = null;
    setState({ status: 'loading' });
    back.current?.focus({ preventScroll: true });

    void loadContext({ messageID: anchor.id, direction: 'around' }).then((exit) => {
      if (!active) return;
      if (Exit.isSuccess(exit)) {
        setState({
          status: 'ready',
          messages: (exit.value.messages ?? []).map(chatMessageFromRow),
          hasMoreBefore: exit.value.has_more_before,
          hasMoreAfter: exit.value.has_more_after,
          loading: null,
          error: null,
        });
      } else if (!Cause.hasInterruptsOnly(exit.cause)) {
        setState({
          status: 'error',
          error: formatCauseError(exit.cause, '历史消息加载失败'),
        });
      }
    });

    return () => {
      active = false;
      clearQuoteHighlight.current();
      clearQuoteHighlight.current = () => {};
    };
  }, [loadContext, anchor, retry]);

  // 向上翻出更早一页后按容器新增高度补齐 scrollTop，保持正在阅读的内容不跳动。
  const readyMessages = state.status === 'ready' ? state.messages : null;
  useLayoutEffect(() => {
    const saved = prependAnchor.current;
    const element = viewport.current;
    if (!saved || !element) return;
    prependAnchor.current = null;
    element.scrollTop = saved.scrollTop + (element.scrollHeight - saved.scrollHeight);
  }, [readyMessages]);

  // 维持锚点消息中的关键词高亮，并在首次就绪或跳转引用时把目标片段滚到视口合适位置。
  const ready = state.status === 'ready';
  useLayoutEffect(() => {
    if (!ready) return;
    const element = viewport.current;
    const targetRow = element?.querySelector<HTMLElement>(`[data-history-message="${anchor.id}"]`);
    const bubble = targetRow?.querySelector<HTMLElement>('[data-chat-bubble]');
    if (!element || !targetRow) return;

    const highlighted = bubble ? highlightSearchKeyword(bubble, keyword) : null;
    if (pendingAnchorScroll.current) {
      pendingAnchorScroll.current = false;
      if (anchor.quote && bubble) {
        clearQuoteHighlight.current();
        clearQuoteHighlight.current = highlightQuote(bubble, anchor.quote, element);
      } else if (highlighted?.firstRange) {
        const rect = highlighted.firstRange.getBoundingClientRect();
        element.scrollTop += rect.top - element.getBoundingClientRect().top - 90;
      } else {
        const rect = targetRow.getBoundingClientRect();
        element.scrollTop += rect.top - element.getBoundingClientRect().top - 90;
      }
    }
    return () => {
      highlighted?.cleanup();
    };
  }, [ready, anchor, keyword, expanded]);

  // 展开状态按消息 ID 记录；收起长消息时的滚动锚定由 CollapsibleMessage 同步维护。
  const changeExpanded = useCallback((targetID: string, value: boolean) => {
    setExpanded((current) => {
      if (current.has(targetID) === value) return current;
      const next = new Set(current);
      if (value) next.add(targetID);
      else next.delete(targetID);
      return next;
    });
  }, []);

  const handleQuoteNavigate = useCallback((quote: MessageQuote) => {
    setExpanded((current) => new Set(current).add(quote.message_id));
    setAnchor({ id: quote.message_id, quote });
  }, []);

  // 两侧分页始终从本窗口的边界继续，新增消息去重后按原行位置排序；向上翻页前记录当前高度以保阅读位置。
  const loadPage = async (direction: 'older' | 'newer') => {
    if (state.status !== 'ready' || paging.current) return;
    const edge = direction === 'older' ? state.messages[0] : state.messages.at(-1);
    if (!edge) return;
    const targetAnchorID = anchor.id;
    paging.current = true;
    setState({ ...state, loading: direction, error: null });
    try {
      const exit = await loadContext({ messageID: edge.id, direction });
      if (activeAnchorID.current !== targetAnchorID) return;
      if (Exit.isSuccess(exit)) {
        const element = viewport.current;
        if (direction === 'older' && element) {
          prependAnchor.current = {
            scrollHeight: element.scrollHeight,
            scrollTop: element.scrollTop,
          };
        }
        setState((current) => {
          if (current.status !== 'ready') return current;
          const messages = new Map(current.messages.map((message) => [message.id, message]));
          for (const row of exit.value.messages ?? [])
            messages.set(row.id, chatMessageFromRow(row));
          return {
            ...current,
            messages: [...messages.values()].sort((a, b) => a.position.localeCompare(b.position)),
            hasMoreBefore:
              direction === 'older' ? exit.value.has_more_before : current.hasMoreBefore,
            hasMoreAfter: direction === 'newer' ? exit.value.has_more_after : current.hasMoreAfter,
            loading: null,
            error: null,
          };
        });
      } else if (!Cause.hasInterruptsOnly(exit.cause)) {
        setState((current) =>
          current.status === 'ready'
            ? {
                ...current,
                loading: null,
                error: formatCauseError(exit.cause, '历史消息加载失败，请重试'),
              }
            : current,
        );
      }
    } finally {
      if (activeAnchorID.current === targetAnchorID) paging.current = false;
    }
  };

  const contextRowClass =
    'flow-root w-full max-w-[800px] mx-auto px-8 max-[600px]:px-[18px] text-ink';
  const contextPageBtnClass =
    'block mx-auto my-2 min-h-[44px] px-4 py-2.5 border-0 rounded-md bg-transparent text-on-forest-muted text-sm hover:bg-forest-hover';

  return (
    <section
      className="relative flex h-full flex-col bg-forest text-on-forest"
      onKeyDown={(event) => {
        // 鼠标悬停不移动键盘焦点，先关闭预览，避免 Esc 同时退出历史窗口。
        if (event.key !== 'Escape' || event.nativeEvent.isComposing || !preview.isOpen) return;
        event.preventDefault();
        event.stopPropagation();
        preview.close();
      }}
    >
      <header className="flex flex-none items-center justify-between gap-4 border-b border-line bg-surface px-6 pt-[max(10px,env(safe-area-inset-top))] pb-2.5 text-ink max-[600px]:grid max-[600px]:grid-cols-[1fr_44px] max-[600px]:gap-x-2 max-[600px]:gap-y-0 max-[600px]:border-forest-border max-[600px]:bg-forest max-[600px]:px-[18px] max-[600px]:pt-[max(8px,env(safe-area-inset-top))] max-[600px]:pb-3 max-[600px]:text-on-forest">
        <button
          ref={back}
          type="button"
          className="inline-flex flex-none items-center gap-2 min-h-[44px] py-2 border-0 bg-transparent text-accent-text max-[600px]:col-start-1 max-[600px]:row-start-1 max-[600px]:text-on-forest max-[600px]:text-[16px]"
          onClick={onBack}
        >
          <span aria-hidden="true" className="text-[28px] font-normal">
            ‹
          </span>{' '}
          {backLabel}
        </button>
        <p className="m-0 text-sm leading-6 text-ink-muted [overflow-wrap:anywhere] max-[600px]:col-start-1 max-[600px]:row-start-2 max-[600px]:pl-[22px] max-[600px]:text-xs max-[600px]:text-on-forest-muted">
          {title ?? `历史消息 · 搜索“${keyword}”`}
        </p>
        <button
          type="button"
          className="grid flex-none size-9 place-items-center p-0 border-0 rounded-[10px] bg-transparent text-[22px] text-ink-muted transition-[background-color,color] duration-140 ease-in-out hover:bg-surface-muted hover:text-ink motion-reduce:transition-none max-[600px]:col-start-2 max-[600px]:row-span-2 max-[600px]:row-start-1 max-[600px]:text-[27px] max-[600px]:text-on-forest-muted"
          onClick={onClose}
          aria-label="关闭历史浏览"
        >
          ×
        </button>
      </header>
      {state.status === 'loading' ? (
        <div
          data-history-context-viewport=""
          className="flex-1 w-full min-h-0 overflow-auto overscroll-contain [overflow-anchor:none] -outline-offset-[3px]"
          tabIndex={0}
          aria-label="历史消息上下文"
          aria-busy="true"
        >
          <p className="m-0 px-6 py-14 text-center text-on-forest-muted" role="status">
            正在加载上下文…
          </p>
        </div>
      ) : state.status === 'error' ? (
        <div
          data-history-context-viewport=""
          className="flex-1 w-full min-h-0 overflow-auto overscroll-contain [overflow-anchor:none] -outline-offset-[3px]"
          tabIndex={0}
          aria-label="历史消息上下文"
        >
          <div className="m-0 px-6 py-14 text-center text-on-forest-muted" role="alert">
            <p>{state.error}</p>
            <button
              type="button"
              className="mt-3.5 min-h-[44px] rounded-md border border-line-strong bg-surface px-5 py-[7px] text-accent-text"
              onClick={() => setRetry((value) => value + 1)}
            >
              重试
            </button>
          </div>
        </div>
      ) : (
        <div
          ref={viewport}
          data-history-context-viewport=""
          className="flex-1 w-full min-h-0 overflow-auto overscroll-contain [overflow-anchor:none] -outline-offset-[3px]"
          tabIndex={0}
          aria-label="历史消息上下文"
          aria-busy={state.loading !== null}
        >
          <div className={`${contextRowClass} pt-4 max-[600px]:pt-3`}>
            {state.hasMoreBefore && (
              <button
                type="button"
                className={contextPageBtnClass}
                disabled={state.loading !== null}
                onClick={() => void loadPage('older')}
              >
                {state.loading === 'older' ? '正在加载…' : '查看更早的消息 ↑'}
              </button>
            )}
          </div>
          <SourcePreviews handle={preview}>
            {state.messages.map((message, index) => {
              const { joinedWithPrevious, endsGroup } = getMessageGroupState(state.messages, index);
              const isAnchor = message.id === anchor.id;
              return (
                <div
                  key={message.id}
                  data-history-message={message.id}
                  className={
                    isAnchor
                      ? `${contextRowClass} pt-6 pb-[22px] [&_[data-chat-bubble]]:outline-2 [&_[data-chat-bubble]]:outline-gold [&_[data-chat-bubble]]:outline-offset-[5px]`
                      : contextRowClass
                  }
                >
                  {isAnchor && (
                    <p className="m-0 mb-[9px] text-xs leading-[22px] text-on-forest">
                      {anchor.quote ? '引用原文' : '找到的消息'}
                    </p>
                  )}
                  <ChatMessageEntry
                    message={message}
                    joinedWithPrevious={joinedWithPrevious}
                    endsGroup={endsGroup}
                    expanded={expanded.has(message.id)}
                    onExpandedChange={changeExpanded}
                    onQuoteNavigate={handleQuoteNavigate}
                  />
                </div>
              );
            })}
          </SourcePreviews>
          <div className={`${contextRowClass} pb-[calc(100px+env(safe-area-inset-bottom))]`}>
            {state.error && (
              <p className="text-center text-on-forest-error" role="alert">
                {state.error}
              </p>
            )}
            {state.hasMoreAfter && (
              <button
                type="button"
                className={contextPageBtnClass}
                disabled={state.loading !== null}
                onClick={() => void loadPage('newer')}
              >
                {state.loading === 'newer' ? '正在加载…' : '继续查看后面的消息 ↓'}
              </button>
            )}
          </div>
        </div>
      )}
      <button
        type="button"
        className="absolute left-1/2 bottom-[calc(20px+env(safe-area-inset-bottom))] -translate-x-1/2 flex items-center gap-3 min-h-[48px] px-5 py-2.5 border border-line-strong rounded-[30px] bg-surface text-accent-text shadow-popover whitespace-nowrap" // enter-guard-allow: 回到最新聊天悬浮胶囊叠加在历史滚动列表底部
        onClick={onLatest}
      >
        回到最新聊天{' '}
        <span aria-hidden="true" className="text-[23px]">
          ↓
        </span>
      </button>
    </section>
  );
}

// highlightSearchKeyword 在已渲染的正文中建立高亮范围，不改 Markdown DOM，也不影响复制与代码按钮。
function highlightSearchKeyword(root: HTMLElement, keyword: string) {
  if (!keyword.trim() || !('highlights' in CSS) || typeof Highlight === 'undefined') return null;
  const nodes: Text[] = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  let node = walker.nextNode();
  while (node) {
    if (node instanceof Text) {
      const parent = node.parentElement;
      const button = parent?.closest('button');
      // 引用卡片虽然是按钮，其快照仍属于聊天正文；代码复制、时间戳等非正文元素不参与搜索高亮。
      if (
        !parent?.closest('header, time, .katex-mathml, [hidden], [aria-hidden="true"]') &&
        (!button || button.hasAttribute('data-sent-quote'))
      )
        nodes.push(node);
    }
    node = walker.nextNode();
  }
  const pattern = new RegExp(keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi');
  const text = nodes.map((node) => node.data).join('');
  const ranges: Range[] = [];
  // 搜索基于拼接后的可见文字，再把字符位置映射回文本节点，允许命中跨越 Markdown 格式。
  for (const match of text.matchAll(pattern)) {
    let offset = 0;
    const range = document.createRange();
    for (const node of nodes) {
      if (match.index >= offset && match.index < offset + node.length)
        range.setStart(node, match.index - offset);
      const end = match.index + match[0].length;
      if (end > offset && end <= offset + node.length) {
        range.setEnd(node, end - offset);
        break;
      }
      offset += node.length;
    }
    ranges.push(range);
  }
  CSS.highlights.set('chat-search-match', new Highlight(...ranges));
  return { firstRange: ranges[0], cleanup: () => CSS.highlights.delete('chat-search-match') };
}
