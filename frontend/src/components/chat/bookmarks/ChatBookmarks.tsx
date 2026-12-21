// 本文件展示收藏架浮层：按收藏时间倒序列出已收藏的助手回答，支持关键词筛选、游标分页与内嵌上下文原文阅读。

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useAtomSuspense, useAtomValue } from '@effect/atom-react';
import { Cause, Effect, Exit } from 'effect';
import type { ChatBookmark } from '../../../lib/chatApi.js';
import type { MessageContextWindow } from '../../../lib/ChatController.js';
import { formatCauseError } from '../../../lib/errors.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import { chatSessionAtom, chatStateAtom } from '../../../lib/runtime.js';
import {
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { MessageTimestamp, messageDayLabel, sameDay } from '../messages/MessageTimestamp.js';
import {
  HistoryMessages,
  type ChatJumpTarget,
  type HistorySelection,
  useHistoryPreview,
} from '../history/ChatHistoryContext.js';

// BookmarksState 统一记录当前筛选词、已拉取的收藏列表、翻页游标与加载/失败状态。
type BookmarksState = {
  readonly keyword: string;
  readonly bookmarks: readonly ChatBookmark[];
  readonly before?: string;
} & (
  | { readonly status: 'waiting' | 'loading' | 'ready' | 'invalid' }
  | { readonly status: 'error'; readonly error: string }
);

// ChatBookmarks 复用历史搜索的响应式双栏布局与 HistoryMessages 原文阅读区；右侧取消收藏时保留原文以防误触。
export function ChatBookmarks({
  onClose,
  onJump,
}: {
  onClose: () => void;
  onJump: (target: ChatJumpTarget) => void;
}) {
  const { value: session } = useAtomSuspense(chatSessionAtom);
  const bookmarkOverrides = useAtomValue(chatStateAtom, (state) => state.bookmarkOverrides);

  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const trigger = useRef<{ button: HTMLButtonElement; top: number; index: number } | null>(null);
  const contextRef = useRef<MessageContextWindow | null>(null);
  const composing = useRef(false);

  const [text, setText] = useState('');
  const [selected, setSelected] = useState<HistorySelection | null>(null);
  const [restoreFeedback, setRestoreFeedback] = useState<{
    readonly messageID: string;
    readonly status: 'pending' | 'failed';
  } | null>(null);
  const [state, setState] = useState<BookmarksState>({
    status: 'loading',
    keyword: '',
    bookmarks: [],
  });
  const { keyword, bookmarks } = state;

  // 输入法确认选词后触发筛选；清空关键词时立刻回到全量收藏列表。
  const changeKeyword = (value: string) => {
    const next = value.trim();
    if (next === keyword) return;
    trigger.current = null;
    setSelected(null);
    if (!next) {
      setState({ status: 'loading', keyword: '', bookmarks: [] });
      return;
    }
    setState({
      status: Array.from(next).length > 200 ? 'invalid' : 'waiting',
      keyword: next,
      bookmarks: [],
    });
  };

  // 打开浮层及后续筛选/翻页时拉取收藏列表，并在切换词或卸载时自动中断旧 Effect。
  useEffect(() => {
    if (state.status === 'waiting') {
      const timer = setTimeout(() => {
        setState((current) => (current === state ? { ...state, status: 'loading' } : current));
      }, 250);
      return () => clearTimeout(timer);
    }
    if (state.status !== 'loading') return;
    return Effect.runCallback(
      session.listBookmarks({ keyword: state.keyword || undefined, before: state.before }),
      {
        onExit(exit) {
          if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) return;
          setState((current) => {
            if (current !== state) return current;
            if (Exit.isFailure(exit)) {
              return {
                ...state,
                status: 'error',
                error: formatCauseError(exit.cause, '收藏架加载失败，请重试'),
              };
            }
            return {
              status: 'ready',
              keyword: state.keyword,
              bookmarks: state.before
                ? [...state.bookmarks, ...exit.value.bookmarks]
                : exit.value.bookmarks,
              before: exit.value.next_before,
            };
          });
        },
      },
    );
  }, [session, state]);

  // 列表宽度随右侧阅读区开合变化，按点击行相对位置修正滚动；若原条目已被取消移除则把焦点落到相邻项或搜索框。
  useLayoutEffect(() => {
    const origin = trigger.current;
    const container = list.current;
    if (!origin || !container) return;
    const { button, top, index } = origin;
    if (!selected?.quote && button.isConnected && button.getClientRects().length) {
      const rect = button.getBoundingClientRect();
      const visibleTop = Math.max(0, Math.min(top, container.clientHeight - rect.height));
      container.scrollTop += rect.top - container.getBoundingClientRect().top - visibleTop;
      button.focus({ preventScroll: true });
    } else if (!selected) {
      const fallback =
        container.querySelector<HTMLButtonElement>(`[data-bookmark-hit="${index}"]`) ??
        container.querySelector<HTMLButtonElement>(
          `[data-bookmark-hit="${Math.max(0, index - 1)}"]`,
        ) ??
        container.querySelector<HTMLButtonElement>('[data-bookmark-hit]');
      (fallback ?? input.current)?.focus({ preventScroll: true });
    }
    if (selected) back.current?.focus({ preventScroll: true });
    else trigger.current = null;
  }, [selected]);

  // 结合会话级乐观覆盖表过滤已取消收藏的条目，无需等待刷新回包即可从左侧移除。
  const visibleBookmarks = useMemo(
    () => bookmarks.filter((item) => bookmarkOverrides[item.message_id] !== false),
    [bookmarks, bookmarkOverrides],
  );

  const invalid = state.status === 'invalid';
  const pattern = useMemo(() => {
    if (!keyword || invalid) return null;
    return new RegExp(`(${keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'giu');
  }, [keyword, invalid]);
  const pending = state.status === 'loading' || state.status === 'waiting';
  const quote = selected?.quote;
  const anchorID = quote?.message_id ?? selected?.id;
  const selectedRemoved = selected !== null && bookmarkOverrides[selected.id] === false;

  const navigateQuote = useCallback((source: MessageQuote) => {
    setSelected((current) => current && { id: current.id, quote: source });
  }, []);
  const handleContextChange = useCallback((context: MessageContextWindow | null) => {
    contextRef.current = context;
  }, []);

  const goBack = () => {
    setSelected(selected && quote ? { id: selected.id, quote: null } : null);
  };
  const { preview, onKeyDown } = useHistoryPreview(selected ? goBack : undefined);
  const closeButton = (
    <button type="button" className={DIALOG_CLOSE_CLASS} aria-label="关闭收藏架" onClick={onClose}>
      <svg viewBox="0 0 24 24" aria-hidden="true">
        <path d="M6 6l12 12M18 6 6 18" />
      </svg>
    </button>
  );

  return (
    <ModalDialog
      className={`${DIALOG_SURFACE_CLASS} origin-top-right motion-safe:animate-surface-pop max-[700px]:fixed max-[700px]:top-[var(--app-top,0px)] max-[700px]:inset-x-0 max-[700px]:h-app-screen max-[700px]:w-full max-[700px]:rounded-none max-[700px]:border-0 ${
        selected
          ? 'min-[700px]:h-[min(684px,calc(var(--app-height,100dvh)-48px))] min-[700px]:w-[min(1000px,calc(100vw-48px))]'
          : 'min-[700px]:h-[min(620px,calc(var(--app-height,100dvh)-48px))] min-[700px]:w-[620px]'
      }`}
      initialFocus={input}
      ariaLabel="收藏架"
      onKeyDown={onKeyDown}
      onClose={onClose}
    >
      <div className="flex h-full min-w-0">
        <section
          className={`min-w-0 flex-col ${selected ? 'hidden w-[344px] shrink-0 bg-surface-muted min-[900px]:flex' : 'flex flex-1'}`}
          aria-label="已收藏列表"
          onKeyDown={(event) => {
            if (event.key === 'Escape' && composing.current) event.stopPropagation();
            if (
              event.nativeEvent.isComposing ||
              event.keyCode === 229 ||
              composing.current ||
              event.altKey ||
              event.ctrlKey ||
              event.metaKey ||
              event.shiftKey
            )
              return;
            const target = event.target;
            const fromInput = target === input.current;
            if (fromInput && event.key === 'Enter') {
              event.preventDefault();
              if (state.status === 'waiting' || (state.status === 'error' && !state.before)) {
                setState({ ...state, status: 'loading' });
              } else list.current?.querySelector<HTMLButtonElement>('[data-bookmark-hit]')?.click();
              return;
            }
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
            const hit =
              target instanceof HTMLButtonElement ? target.dataset.bookmarkHit : undefined;
            if (!fromInput && hit === undefined) return;
            event.preventDefault();
            const current = fromInput ? -1 : Number(hit);
            const next = current + (event.key === 'ArrowDown' ? 1 : -1);
            if (next < 0) input.current?.focus();
            else
              list.current
                ?.querySelector<HTMLButtonElement>(`[data-bookmark-hit="${next}"]`)
                ?.focus();
          }}
        >
          <header className="flex h-[66px] shrink-0 items-center gap-3 border-b border-line pr-4 pl-5 text-ink-muted max-[700px]:h-[calc(60px+env(safe-area-inset-top))] max-[700px]:gap-2 max-[700px]:px-3.5 max-[700px]:pt-[env(safe-area-inset-top)]">
            <div
              role="search"
              className="flex min-w-0 flex-1 items-center gap-2.5 focus-within:text-ink"
            >
              <svg
                viewBox="0 0 24 24"
                className="size-[18px] shrink-0 fill-none stroke-current stroke-[1.8] [stroke-linecap:round]"
                aria-hidden="true"
              >
                <circle cx="10.5" cy="10.5" r="6.5" />
                <path d="m16 16 4 4" />
              </svg>
              <input
                ref={input}
                type="text"
                role="searchbox"
                className="h-11 w-full min-w-0 border-0 bg-transparent p-0 text-[16px] leading-[26px] text-ink outline-none placeholder:text-ink-muted focus-visible:outline-none"
                aria-label="搜索已收藏的回答"
                placeholder="搜索已收藏的回答"
                autoComplete="off"
                enterKeyHint="search"
                value={text}
                onChange={(event) => {
                  setText(event.currentTarget.value);
                  if (!composing.current) changeKeyword(event.currentTarget.value);
                }}
                onCompositionStart={() => {
                  composing.current = true;
                }}
                onCompositionEnd={(event) => {
                  composing.current = false;
                  changeKeyword(event.currentTarget.value);
                }}
              />
              {text && (
                <button
                  className={DIALOG_CLOSE_CLASS}
                  type="button"
                  aria-label="清空搜索"
                  onClick={() => {
                    setText('');
                    changeKeyword('');
                    input.current?.focus();
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <circle cx="12" cy="12" r="9" />
                    <path d="m9 9 6 6m0-6-6 6" />
                  </svg>
                </button>
              )}
            </div>
            {!selected && (
              <>
                <div className="max-[700px]:hidden">{closeButton}</div>
                <button
                  type="button"
                  className="h-11 bg-transparent pl-2 text-[15px] leading-5 font-medium text-ink-secondary min-[700px]:hidden"
                  onClick={onClose}
                >
                  取消
                </button>
              </>
            )}
          </header>
          <div
            ref={list}
            key={keyword}
            className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-[calc(18px+env(safe-area-inset-bottom))]"
            aria-busy={pending}
          >
            {visibleBookmarks.length === 0 && state.status !== 'error' && (
              <p
                role="status"
                className="mx-4 my-[72px] text-center text-sm leading-[22px] text-ink-muted"
              >
                {invalid
                  ? '搜索词不能超过 200 个字符'
                  : pending
                    ? '正在加载收藏…'
                    : keyword
                      ? '没有找到匹配的收藏回答'
                      : '还没有收藏的回答'}
              </p>
            )}
            {visibleBookmarks.map((item, index) => {
              const bookmarkedAt = new Date(item.bookmarked_at);
              const messageCreatedAt = new Date(item.message_created_at);
              const startsDay =
                index === 0 ||
                !sameDay(bookmarkedAt, new Date(visibleBookmarks[index - 1].bookmarked_at));
              return (
                <div key={item.id}>
                  {startsDay && (
                    <div className="flex items-center gap-2.5 px-3 pt-[17px] pb-1.5 text-ink-muted">
                      <h3 className="text-[13px] leading-[18px] font-medium">
                        {messageDayLabel(bookmarkedAt)}
                      </h3>
                      <span className="h-px flex-1 bg-line" aria-hidden="true" />
                      {index === 0 && (
                        <span role="status" className="text-xs leading-4 tabular-nums">
                          {state.before
                            ? `已加载 ${visibleBookmarks.length} 条`
                            : `共 ${visibleBookmarks.length} 条`}
                        </span>
                      )}
                    </div>
                  )}
                  <button
                    data-bookmark-hit={index}
                    type="button"
                    aria-current={item.message_id === selected?.id ? 'true' : undefined}
                    className={`block w-full rounded-sm bg-transparent px-3 pt-2.5 pb-[11px] text-left text-ink transition-colors duration-160 motion-reduce:transition-none ${
                      selected
                        ? 'hover:bg-quote-surface aria-current:bg-surface aria-current:shadow-row'
                        : 'hover:bg-surface-muted'
                    }`}
                    onClick={(event) => {
                      const button = event.currentTarget;
                      trigger.current = {
                        button,
                        top:
                          button.getBoundingClientRect().top -
                          list.current!.getBoundingClientRect().top,
                        index,
                      };
                      setSelected({ id: item.message_id, quote: null });
                    }}
                  >
                    <span className="mb-1 flex items-baseline justify-between gap-3 text-[13px] leading-[18px] font-medium text-ink-secondary">
                      <span>aether</span>
                      <MessageTimestamp createdAt={messageCreatedAt} />
                    </span>
                    <span className="line-clamp-2 text-[15px] leading-[22px] wrap-anywhere">
                      {pattern ? (
                        <BookmarkExcerpt text={item.excerpt} pattern={pattern} />
                      ) : (
                        item.excerpt
                      )}
                    </span>
                  </button>
                </div>
              );
            })}
            {state.status === 'error' && (
              <p
                role="alert"
                className="mx-3 mt-4 rounded-md bg-error-soft px-3 py-2.5 text-sm leading-5 wrap-anywhere text-error"
              >
                {state.error}
              </p>
            )}
            {(state.before || state.status === 'error') && (
              <div className="mt-3 text-center">
                <button
                  type="button"
                  className={BTN_SECONDARY_CLASS}
                  disabled={pending}
                  onClick={() => setState({ ...state, status: 'loading' })}
                >
                  {pending ? '正在加载…' : state.status === 'error' ? '重试' : '加载更多收藏'}
                </button>
              </div>
            )}
          </div>
          <footer className="flex h-[43px] shrink-0 items-center gap-4 border-t border-line px-5 text-xs leading-4 text-ink-muted max-[700px]:hidden [&_kbd]:mr-1 [&_kbd]:rounded-xs [&_kbd]:border [&_kbd]:border-line-strong [&_kbd]:px-1 [&_kbd]:py-px [&_kbd]:font-sans">
            <span>
              <kbd>↑</kbd>
              <kbd>↓</kbd>选择
            </span>
            <span>
              <kbd>↵</kbd>查看原文
            </span>
            <span>
              <kbd>Esc</kbd>
              {selected ? '返回' : '关闭'}
            </span>
          </footer>
        </section>

        {selected && anchorID && (
          <section className="flex min-w-0 flex-1 flex-col bg-island" aria-label="聊天原文">
            <header className="flex h-[66px] shrink-0 items-center gap-2 border-b border-line pr-4 pl-6 max-[900px]:gap-1 max-[900px]:px-2.5 max-[700px]:h-[calc(60px+env(safe-area-inset-top))] max-[700px]:pt-[env(safe-area-inset-top)] [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]">
              <button
                ref={back}
                type="button"
                className={`mr-auto inline-flex h-11 items-center gap-1 rounded-sm bg-transparent text-sm leading-5 font-medium text-ink-secondary hover:text-ink ${quote ? '' : 'min-[900px]:hidden'}`}
                onClick={goBack}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="m15 6-6 6 6 6" />
                </svg>
                {quote ? '返回原文' : '返回'}
              </button>
              {!quote && (
                <h2 className="mr-auto text-[16px] leading-[22px] font-semibold max-[900px]:hidden">
                  聊天原文
                </h2>
              )}
              <button
                type="button"
                className="mr-1 inline-flex h-9 shrink-0 items-center gap-1 rounded-sm bg-transparent px-2 text-sm leading-5 font-medium text-ink-secondary hover:bg-surface-muted hover:text-ink"
                onClick={() =>
                  onJump({
                    messageID: anchorID,
                    quote: quote ?? null,
                    searchPattern: quote ? null : pattern,
                    context: contextRef.current,
                  })
                }
              >
                跳转至原文
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M7 17 17 7M9 7h8v8" />
                </svg>
              </button>
              {closeButton}
            </header>
            {selectedRemoved && (
              <div
                role="status"
                className={`mx-6 mt-3 flex items-center justify-between gap-3 rounded-md px-3 py-2 text-[14px] leading-5 max-[700px]:mx-3.5 ${
                  restoreFeedback?.messageID === selected.id && restoreFeedback.status === 'failed'
                    ? 'bg-error-soft text-error'
                    : 'bg-surface-muted text-ink-secondary'
                }`}
              >
                <span>
                  {restoreFeedback?.messageID === selected.id && restoreFeedback.status === 'failed'
                    ? '重新收藏失败，请重试'
                    : '已从收藏架移除，原文仍保留供继续阅读'}
                </span>
                <button
                  type="button"
                  disabled={
                    restoreFeedback?.messageID === selected.id &&
                    restoreFeedback.status === 'pending'
                  }
                  className="shrink-0 border-0 bg-transparent p-0 text-[14px] leading-5 font-medium text-current underline"
                  onClick={async () => {
                    const targetID = selected.id;
                    setRestoreFeedback({ messageID: targetID, status: 'pending' });
                    const exit = await Effect.runPromiseExit(
                      session.setMessageBookmark(targetID, true, false),
                    );
                    if (Exit.isFailure(exit)) {
                      setRestoreFeedback({ messageID: targetID, status: 'failed' });
                    } else {
                      setRestoreFeedback(null);
                    }
                  }}
                >
                  {restoreFeedback?.messageID === selected.id &&
                  restoreFeedback.status === 'pending'
                    ? '正在收藏…'
                    : restoreFeedback?.messageID === selected.id &&
                        restoreFeedback.status === 'failed'
                      ? '重试'
                      : '重新收藏'}
                </button>
              </div>
            )}
            <HistoryMessages
              key={anchorID}
              selected={selected}
              onQuoteNavigate={navigateQuote}
              preview={preview}
              searchPattern={pattern}
              onContextChange={handleContextChange}
            />
          </section>
        )}
      </div>
    </ModalDialog>
  );
}

// 筛选命中时缩短命中词之前的过长前缀，让关键词落入前两行可见范围。
function BookmarkExcerpt({ text, pattern }: { text: string; pattern: RegExp }) {
  const parts = text.split(pattern);
  if (parts.length > 1 && text.length > 32) {
    const prefix = Array.from(parts[0]);
    if (prefix.length > 10) parts[0] = `…${prefix.slice(-10).join('')}`;
  }
  return parts.map((part, index) =>
    index % 2 ? (
      <mark key={index} className="rounded-[3px] bg-gold/25 text-ink">
        {part}
      </mark>
    ) : (
      part
    ),
  );
}
