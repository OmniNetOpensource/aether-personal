// 本文件为搜索和共享文件提供独立的原文阅读区，按消息定位、双向翻页并保留引用与链接预览。

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { Dialog } from '@base-ui/react/dialog';
import { PreviewCard } from '@base-ui/react/preview-card';
import { useAtomSuspense } from '@effect/atom-react';
import { Cause, Effect, Exit } from 'effect';
import { chatMessageFromRow, type ChatMessage } from '../../../lib/ChatController.js';
import { formatCauseError } from '../../../lib/errors.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import { chatSessionAtom } from '../../../lib/runtime.js';
import { BTN_SECONDARY_CLASS } from '../../ModalDialog.js';
import { SourcePreviews, type SourceLink } from '../../markdown/SourcePreviews.js';
import { ChatMessageEntry, getMessageGroupState } from '../messages/ChatMessageEntry.js';
import { highlightQuote } from '../messages/QuoteSelection.js';

// id 保留最初选中的消息，quote 指向正在读的引用。即使两者指向同一条消息，每次定位也有独立的选择。
export type HistorySelection = { readonly id: string; readonly quote: MessageQuote | null };

// 翻页按钮卸载后焦点可能回到弹窗本身，两个入口都在 Popup 上先收起链接预览，再处理返回。
export function useHistoryPreview(onBack?: () => void) {
  const [preview] = useState(() => PreviewCard.createHandle<SourceLink>());
  const onKeyDown: Dialog.Popup.Props['onKeyDown'] = (event) => {
    if (event.key !== 'Escape' || event.nativeEvent.isComposing || event.keyCode === 229) return;
    const dismiss = preview.isOpen ? () => preview.close() : onBack;
    if (!dismiss) return;

    // Base UI 在 Popup 和 document 各有一个关闭监听，本次返回只退出最上层。
    event.preventBaseUIHandler();
    event.stopPropagation();
    event.preventDefault();
    dismiss();
  };
  return { preview, onKeyDown };
}

// 共享文件保留全屏原消息窗口。搜索在自己的弹窗中直接嵌入同一个阅读区。
export function SharedFileContext({
  messageID,
  title,
  preview,
  onBack,
  onClose,
  onLatest,
}: {
  messageID: string;
  title: string;
  preview: PreviewCard.Handle<SourceLink>;
  onBack: () => void;
  onClose: () => void;
  onLatest: () => void;
}) {
  const back = useRef<HTMLButtonElement>(null);
  const [selected, setSelected] = useState<HistorySelection>({ id: messageID, quote: null });

  // 重新点击同一张引用卡片时也要重新定位。
  const navigateQuote = useCallback(
    (quote: MessageQuote) => setSelected({ id: messageID, quote }),
    [messageID],
  );

  // 打开原文和跳转引用时都把焦点落到全屏窗口的返回按钮。
  useLayoutEffect(() => {
    back.current?.focus({ preventScroll: true });
  }, [selected]);

  return (
    <section className="relative flex h-full flex-col bg-forest text-on-forest">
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
          返回文件列表
        </button>
        <p className="m-0 text-sm leading-6 text-ink-muted [overflow-wrap:anywhere] max-[600px]:col-start-1 max-[600px]:row-start-2 max-[600px]:pl-[22px] max-[600px]:text-xs max-[600px]:text-on-forest-muted">
          {title}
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
      <HistoryMessages
        key={selected.quote?.message_id ?? selected.id}
        selected={selected}
        onQuoteNavigate={navigateQuote}
        preview={preview}
      />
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

// 首次围绕目标加载，之后分别从两端接着读。
type Direction = 'around' | 'older' | 'newer';

// 方向与错误一起保存，失败时只在发起请求的那一侧显示重试。
type ContextState = {
  readonly messages: readonly ChatMessage[];
  readonly hasMoreBefore: boolean;
  readonly hasMoreAfter: boolean;
} & (
  | { readonly status: 'loading'; readonly direction: Direction }
  | { readonly status: 'ready' }
  | { readonly status: 'error'; readonly direction: Direction; readonly error: string }
);

// HistoryMessages 以目标消息为 React key。切换目标会释放旧请求和高亮，列表及主聊天保持挂载。
export function HistoryMessages({
  selected,
  onQuoteNavigate,
  preview,
  searchPattern,
}: {
  selected: HistorySelection;
  onQuoteNavigate: (quote: MessageQuote) => void;
  preview: PreviewCard.Handle<SourceLink>;
  // 搜索入口传入关键词正则，查看最近消息时传 null。共享文件入口不传此项。
  searchPattern?: RegExp | null;
}) {
  const { value: session } = useAtomSuspense(chatSessionAtom);
  const viewport = useRef<HTMLDivElement>(null);
  const target = useRef<HTMLDivElement>(null);
  const prependAnchor = useRef<{ scrollHeight: number; scrollTop: number } | null>(null);
  const messageID = selected.quote?.message_id ?? selected.id;
  // 目标只在本次定位内保持手动收起。再次进入引用或返回原文时先展开，复用已加载的上下文。
  const [collapsedTarget, setCollapsedTarget] = useState<HistorySelection | null>(null);
  const [expanded, setExpanded] = useState(() => new Set<string>());
  const [state, setState] = useState<ContextState>({
    status: 'loading',
    direction: 'around',
    messages: [],
    hasMoreBefore: false,
    hasMoreAfter: false,
  });
  const fromSearch = searchPattern !== undefined;

  // 服务端按时间正序返回不含边界消息的前页和后页，可直接拼接。每次只加载一个方向。
  useEffect(() => {
    if (state.status !== 'loading') return;
    const { direction, messages } = state;
    const edge = direction === 'older' ? 0 : messages.length - 1;
    const anchorID = direction === 'around' ? messageID : messages[edge].id;
    return Effect.runCallback(session.loadMessageContext(anchorID, direction), {
      onExit(exit) {
        if (Exit.isFailure(exit)) {
          if (!Cause.hasInterruptsOnly(exit.cause)) {
            setState({
              ...state,
              status: 'error',
              error: formatCauseError(exit.cause, '历史消息加载失败'),
            });
          }
          return;
        }

        // 在页面插入之前记录滚动位置，等待网络时读者仍可自由滚动。
        const element = viewport.current;
        if (direction === 'older' && element) {
          prependAnchor.current = {
            scrollHeight: element.scrollHeight,
            scrollTop: element.scrollTop,
          };
        }
        const page = (exit.value.messages ?? []).map(chatMessageFromRow);
        setState({
          status: 'ready',
          messages: direction === 'older' ? [...page, ...messages] : [...messages, ...page],
          hasMoreBefore: direction === 'newer' ? state.hasMoreBefore : exit.value.has_more_before,
          hasMoreAfter: direction === 'older' ? state.hasMoreAfter : exit.value.has_more_after,
        });
      },
    });
  }, [session, messageID, state]);

  // 上翻时抵消新增高度，下翻时保留当前视口，不重复跳转到命中消息。
  useLayoutEffect(() => {
    const saved = prependAnchor.current;
    const element = viewport.current;
    if (!saved || !element) return;
    prependAnchor.current = null;
    element.scrollTop = saved.scrollTop + element.scrollHeight - saved.scrollHeight;
  }, [state.messages]);

  // 命中词尽量放在视口上方三分之一处。文件名或原始 Markdown 没有对应文字节点时定位到整条消息。
  const loaded = state.messages.length > 0;
  useLayoutEffect(() => {
    const element = viewport.current;
    const row = target.current;
    const bubble = row?.querySelector<HTMLElement>('[data-chat-bubble]');
    if (!loaded || !element || !row || !bubble) return;
    if (selected.quote) return highlightQuote(bubble, selected.quote, element);

    const highlighted = searchPattern ? highlightSearchKeyword(bubble, searchPattern) : null;
    const rect = (highlighted?.firstRange ?? row).getBoundingClientRect();
    const offset = fromSearch ? element.clientHeight / 3 : 90;
    element.scrollTop += rect.top - element.getBoundingClientRect().top - offset;
    if (fromSearch && !highlighted?.firstRange) row.setAttribute('data-located', '');
    return () => {
      row.removeAttribute('data-located');
      highlighted?.cleanup();
    };
  }, [loaded, selected, searchPattern, fromSearch]);

  // 普通消息按 ID 记录展开状态，收起时由 CollapsibleMessage 维持按钮在视口中的位置。
  const changeExpanded = useCallback((id: string, value: boolean) => {
    setExpanded((current) => {
      const next = new Set(current);
      if (value) next.add(id);
      else next.delete(id);
      return next;
    });
  }, []);

  // 仅目标行关心当前选择，切换同一消息内的选区时其他气泡无需重绘。
  const changeTargetExpanded = useCallback(
    (_id: string, value: boolean) => {
      setCollapsedTarget(value ? null : selected);
    },
    [selected],
  );

  // 首次读取和两端翻页共用加载与重试入口。失败后仍可浏览已经读到的消息。
  const pageControl = (direction: Direction, label: string) => {
    const failed = state.status === 'error' && state.direction === direction;
    const loading = state.status === 'loading' && state.direction === direction;
    return (
      <div className="text-center">
        {failed && (
          <p
            role="alert"
            className="mx-3 mb-1 rounded-md bg-error-soft px-3 py-2.5 text-sm leading-5 text-error"
          >
            {state.error}
          </p>
        )}
        <button
          className={
            direction === 'around'
              ? BTN_SECONDARY_CLASS
              : fromSearch
                ? 'my-2 inline-flex min-h-11 items-center rounded-sm bg-transparent px-3 text-[13px] leading-5 text-ink-muted hover:bg-surface-muted hover:text-ink'
                : 'block mx-auto my-2 min-h-[44px] px-4 py-2.5 border-0 rounded-md bg-transparent text-on-forest-muted text-sm hover:bg-forest-hover'
          }
          type="button"
          disabled={state.status === 'loading'}
          onClick={() => setState({ ...state, status: 'loading', direction })}
        >
          {loading ? '正在加载…' : failed ? '重试' : label}
        </button>
      </div>
    );
  };

  return (
    <div
      ref={viewport}
      data-history-context-viewport=""
      className="min-h-0 w-full flex-1 overflow-auto overscroll-contain [overflow-anchor:none] focus-visible:-outline-offset-3"
      tabIndex={0}
      aria-label="历史消息上下文"
      aria-busy={state.status === 'loading'}
    >
      {!loaded && (
        <div className="px-6 py-14 text-center text-sm leading-5 text-ink-muted">
          {state.status === 'loading' ? (
            <p role="status">正在加载原文…</p>
          ) : (
            pageControl('around', '重试')
          )}
        </div>
      )}
      <div
        className={
          fromSearch
            ? 'mx-auto w-full max-w-[800px] px-7 pb-[calc(18px+env(safe-area-inset-bottom))] max-[700px]:px-3.5'
            : 'mx-auto w-full max-w-[800px] px-8 pt-4 pb-[calc(100px+env(safe-area-inset-bottom))] max-[600px]:px-[18px] max-[600px]:pt-3'
        }
      >
        {state.hasMoreBefore &&
          pageControl('older', fromSearch ? '更早的消息' : '查看更早的消息 ↑')}
        <SourcePreviews handle={preview}>
          {state.messages.map((message, index) => {
            const isAnchor = message.id === messageID;
            const fileTarget = isAnchor && !fromSearch;
            return (
              <div
                key={message.id}
                ref={isAnchor ? target : undefined}
                data-history-message={message.id}
                className={
                  fileTarget
                    ? 'flow-root pt-6 pb-[22px] text-ink [&_[data-chat-bubble]]:outline-2 [&_[data-chat-bubble]]:outline-gold [&_[data-chat-bubble]]:outline-offset-[5px]'
                    : 'flow-root text-ink data-[located]:rounded-md data-[located]:bg-surface-muted/60'
                }
              >
                {fileTarget && (
                  <p className="mb-[9px] text-xs leading-[22px] text-on-forest">
                    {selected.quote ? '引用原文' : '找到的消息'}
                  </p>
                )}
                <ChatMessageEntry
                  message={message}
                  {...getMessageGroupState(state.messages, index)}
                  expanded={isAnchor ? collapsedTarget !== selected : expanded.has(message.id)}
                  onExpandedChange={isAnchor ? changeTargetExpanded : changeExpanded}
                  onQuoteNavigate={onQuoteNavigate}
                />
              </div>
            );
          })}
        </SourcePreviews>
        {state.hasMoreAfter &&
          pageControl('newer', fromSearch ? '后面的消息' : '继续查看后面的消息 ↓')}
      </div>
    </div>
  );
}

// highlightSearchKeyword 在已渲染的正文中建立高亮范围，不改 Markdown DOM，也不影响复制与代码按钮。
function highlightSearchKeyword(root: HTMLElement, pattern: RegExp) {
  if (!('highlights' in CSS) || typeof Highlight === 'undefined') return null;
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
  // 匹配按字符位置递增，两个边界共用一个向前移动的游标，长回复中不为每次命中重扫节点。
  const text = nodes.map((node) => node.data).join('');
  const highlight = new Highlight();
  let firstRange: Range | undefined;
  let index = 0;
  let offset = 0;
  for (const match of text.matchAll(pattern)) {
    const range = document.createRange();
    while (offset + nodes[index].length <= match.index) offset += nodes[index++].length;
    range.setStart(nodes[index], match.index - offset);
    const end = match.index + match[0].length;
    while (offset + nodes[index].length < end) offset += nodes[index++].length;
    range.setEnd(nodes[index], end - offset);
    firstRange ??= range;
    highlight.add(range);
  }
  if (!firstRange) return null;
  CSS.highlights.set('chat-search-match', highlight);
  return { firstRange, cleanup: () => CSS.highlights.delete('chat-search-match') };
}
