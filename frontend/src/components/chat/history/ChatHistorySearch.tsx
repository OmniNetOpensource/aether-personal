// 本文件从最近消息进入历史搜索，维护关键词、分页和选中项，宽屏并排阅读原文，窄屏逐层返回。

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useAtomSuspense } from '@effect/atom-react';
import { Cause, Effect, Exit } from 'effect';
import type { MessageContextWindow } from '../../../lib/ChatController.js';
import { formatCauseError } from '../../../lib/errors.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import { chatSessionAtom } from '../../../lib/runtime.js';
import type { ChatSearchHit } from '../../../lib/serverEvents.js';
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
} from './ChatHistoryContext.js';

// 首次搜索与翻页共用一次请求。是否保留已有结果由本次查询的游标决定。
type SearchState = {
  readonly keyword: string;
  readonly results: readonly ChatSearchHit[];
  readonly before?: string;
} & (
  | { readonly status: 'waiting' | 'loading' | 'ready' | 'invalid' }
  | { readonly status: 'error'; readonly error: string }
);

// ChatHistorySearch 的生命周期与弹窗一致。关闭时不保存搜索词，仅在点击跳转至原文时把目标交给主聊天流。
export function ChatHistorySearch({
  onClose,
  onJump,
}: {
  onClose: () => void;
  onJump: (target: ChatJumpTarget) => void;
}) {
  const { value: session } = useAtomSuspense(chatSessionAtom);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const trigger = useRef<{ button: HTMLButtonElement; top: number } | null>(null);
  const contextRef = useRef<MessageContextWindow | null>(null);
  const composing = useRef(false);
  const [text, setText] = useState('');
  const [selected, setSelected] = useState<HistorySelection | null>(null);

  // 只截取打开时最新落库的六条消息（即使主列表处于历史窗口也保持显示最近聊天），后续推送不会挤动正在点的条目。
  const [recent] = useState<readonly ChatSearchHit[]>(() => {
    const current = Effect.runSync(session.getState);
    const source = current.hasMoreNewer ? current.recentMessages : current.messages.slice(-6);
    return source
      .slice(-6)
      .reverse()
      .map((message) => {
        // 只有附件或引用的消息也保留能辨认的内容。
        let excerpt = message.text.trim();
        if (!excerpt) {
          const part = message.parts[0];
          if (part?.type === 'quote') excerpt = part.quote.comment || part.quote.text;
          else if (part?.type === 'file') excerpt = part.file.name;
          else if (part?.type === 'image') excerpt = part.image.name;
          else if (part?.type === 'text') excerpt = part.text;
        }
        return {
          id: message.id,
          sender: message.isUser ? 'user' : 'main',
          created_at: message.createdAt.toISOString(),
          excerpt: excerpt.slice(0, 240) || '消息',
        };
      });
  });
  const [state, setState] = useState<SearchState>({
    status: 'ready',
    keyword: '',
    results: recent,
  });
  const { keyword, results } = state;

  // 在输入法确认选词之后更新查询。清空与超长输入都直接结束当前请求。
  const changeKeyword = (value: string) => {
    const next = value.trim();
    if (next === keyword) return;
    trigger.current = null;
    setSelected(null);
    if (!next) {
      setState({ status: 'ready', keyword: '', results: recent });
      return;
    }
    setState({
      status: Array.from(next).length > 200 ? 'invalid' : 'waiting',
      keyword: next,
      results: [],
    });
  };

  // 等待输入时允许回车直接发出。换词或卸载时同步取消定时器或中断这一轮的 Effect。
  useEffect(() => {
    if (state.status === 'waiting') {
      const timer = setTimeout(() => {
        setState((current) => (current === state ? { ...state, status: 'loading' } : current));
      }, 300);
      return () => clearTimeout(timer);
    }
    if (state.status !== 'loading') return;
    return Effect.runCallback(session.searchMessages(state.keyword, state.before), {
      onExit(exit) {
        if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) return;
        setState((current) => {
          // 即使连续输入相同的词，前一次翻页也不能写入另一轮查询。
          if (current !== state) return current;
          if (Exit.isFailure(exit)) {
            return {
              ...state,
              status: 'error',
              error: formatCauseError(exit.cause, '搜索失败，请重试'),
            };
          }
          return {
            status: 'ready',
            keyword: state.keyword,
            results: state.before ? [...state.results, ...exit.value.results] : exit.value.results,
            before: exit.value.next_before,
          };
        });
      },
    });
  }, [session, state]);

  // 列表宽度随阅读区开合变化，按点击行在列表里的相对位置修正滚动，窄屏返回也能接着读。
  useLayoutEffect(() => {
    const origin = trigger.current;
    const container = list.current;
    if (!origin || !container) return;
    const { button, top } = origin;
    if (!selected?.quote && button.getClientRects().length) {
      // 回车可能直接打开已滚出视口的第一行，换行也可能令选中行变高。
      const rect = button.getBoundingClientRect();
      const visibleTop = Math.max(0, Math.min(top, container.clientHeight - rect.height));
      container.scrollTop += rect.top - container.getBoundingClientRect().top - visibleTop;
      button.focus({ preventScroll: true });
    }
    if (selected) back.current?.focus({ preventScroll: true });
    else trigger.current = null;
  }, [selected]);

  // 查询词按字面匹配。翻页时复用同一正则，避免原文重新定位、打断阅读。
  const invalid = state.status === 'invalid';
  const pattern = useMemo(() => {
    if (!keyword || invalid) return null;
    return new RegExp(`(${keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'giu');
  }, [keyword, invalid]);
  const pending = state.status === 'loading' || state.status === 'waiting';
  const quote = selected?.quote;
  const anchorID = quote?.message_id ?? selected?.id;

  // 复用引用与上下文回调，避免搜索翻页或上下文同步引起整棵弹窗树重绘。
  const navigateQuote = useCallback((source: MessageQuote) => {
    setSelected((current) => current && { id: current.id, quote: source });
  }, []);
  const handleContextChange = useCallback((context: MessageContextWindow | null) => {
    contextRef.current = context;
  }, []);

  // 返回只退出当前阅读层，关闭与跳转至主聊天原文由主页面处理。
  const goBack = () => {
    setSelected(selected && quote ? { id: selected.id, quote: null } : null);
  };
  const { preview, onKeyDown } = useHistoryPreview(selected ? goBack : undefined);
  const closeButton = (
    <button type="button" className={DIALOG_CLOSE_CLASS} aria-label="关闭搜索" onClick={onClose}>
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
      ariaLabel="搜索历史聊天"
      onKeyDown={onKeyDown}
      onClose={onClose}
    >
      <div className="flex h-full min-w-0">
        <section
          className={`min-w-0 flex-col ${selected ? 'hidden w-[344px] shrink-0 bg-surface-muted min-[900px]:flex' : 'flex flex-1'}`}
          aria-label="历史消息列表"
          onKeyDown={(event) => {
            // 选词时 Esc 只交给输入法，不向上触发弹窗的逐层返回。
            if (event.key === 'Escape' && composing.current) event.stopPropagation();
            // 使用原生按钮焦点浏览结果，只有回车或点击才读取原文。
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
              } else list.current?.querySelector<HTMLButtonElement>('[data-history-hit]')?.click();
              return;
            }
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
            const hit = target instanceof HTMLButtonElement ? target.dataset.historyHit : undefined;
            if (!fromInput && hit === undefined) return;
            event.preventDefault();
            const current = fromInput ? -1 : Number(hit);
            const next = current + (event.key === 'ArrowDown' ? 1 : -1);
            if (next < 0) input.current?.focus();
            else
              list.current
                ?.querySelector<HTMLButtonElement>(`[data-history-hit="${next}"]`)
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
                aria-label="搜索聊天记录"
                placeholder="搜索聊天记录"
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
            {results.length === 0 && state.status !== 'error' && (
              <p
                role="status"
                className="mx-4 my-[72px] text-center text-sm leading-[22px] text-ink-muted"
              >
                {!keyword
                  ? '输入关键词，查找聊天记录'
                  : invalid
                    ? '搜索词不能超过 200 个字符'
                    : pending
                      ? '正在搜索…'
                      : '没有找到相关消息，试试更短的关键词'}
              </p>
            )}
            {results.map((hit, index) => {
              const createdAt = new Date(hit.created_at);
              const startsDay =
                index === 0 ||
                (keyword !== '' && !sameDay(createdAt, new Date(results[index - 1].created_at)));
              return (
                <div key={hit.id}>
                  {startsDay && (
                    <div className="flex items-center gap-2.5 px-3 pt-[17px] pb-1.5 text-ink-muted">
                      <h3 className="text-[13px] leading-[18px] font-medium">
                        {keyword ? messageDayLabel(createdAt) : '最近消息'}
                      </h3>
                      <span className="h-px flex-1 bg-line" aria-hidden="true" />
                      {keyword && index === 0 && (
                        <span role="status" className="text-xs leading-4 tabular-nums">
                          {state.before
                            ? `已加载 ${results.length} 条`
                            : `${results.length} 条结果`}
                        </span>
                      )}
                    </div>
                  )}
                  <button
                    data-history-hit={index}
                    type="button"
                    aria-current={hit.id === selected?.id ? 'true' : undefined}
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
                      };
                      setSelected({ id: hit.id, quote: null });
                    }}
                  >
                    <span className="mb-1 flex items-baseline justify-between gap-3 text-[13px] leading-[18px] font-medium text-ink-secondary">
                      <span>{hit.sender === 'user' ? '你' : 'aether'}</span>
                      <MessageTimestamp createdAt={createdAt} timeOnly={Boolean(keyword)} />
                    </span>
                    <span className="line-clamp-2 text-[15px] leading-[22px] wrap-anywhere">
                      {pattern ? (
                        <SearchExcerpt text={hit.excerpt} pattern={pattern} />
                      ) : (
                        hit.excerpt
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
                  {pending ? '正在加载…' : state.status === 'error' ? '重试' : '加载更多结果'}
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

// 短消息保留完整语境。长片段在第一次命中之前可能还有 70 个字，缩短前缀让命中词进入前两行。
function SearchExcerpt({ text, pattern }: { text: string; pattern: RegExp }) {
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
