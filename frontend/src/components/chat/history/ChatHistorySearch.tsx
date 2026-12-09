// 本文件展示历史聊天搜索浮层：用 Effect Fiber 自动防抖与取消旧请求，分页浏览结果并打开原文上下文窗口。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Cause, Effect, Exit, Fiber } from 'effect';
import { formatCauseError } from '../../../lib/errors.js';
import { searchMessagesAtom } from '../../../lib/runtime.js';
import type { ChatSearchHit } from '../../../lib/serverEvents.js';
import { ModalDialog } from '../../ModalDialog.js';
import { ChatHistoryContext } from './ChatHistoryContext.js';

// 搜索状态区分首次读取和已有结果的翻页，失败时保留已读的片段供继续查看。
type SearchState =
  | { readonly status: 'idle' }
  | { readonly status: 'loading'; readonly keyword: string }
  | { readonly status: 'error'; readonly keyword: string; readonly error: string }
  | {
      readonly status: 'ready';
      readonly keyword: string;
      readonly results: readonly ChatSearchHit[];
      readonly nextBefore?: string;
      readonly loadingMore: boolean;
      readonly error: string | null;
    };

// ChatHistorySearch 使用模态对话框约束键盘焦点；搜索期间正常聊天继续收消息和保存草稿。
export function ChatHistorySearch({
  onClose,
  onLatest,
}: {
  onClose: () => void;
  onLatest: () => void;
}) {
  const runSearch = useAtomSet(searchMessagesAtom, { mode: 'promiseExit' });
  const input = useRef<HTMLInputElement>(null);
  const resultButton = useRef<HTMLButtonElement | null>(null);
  const composing = useRef(false);
  const activeKeyword = useRef('');
  const [text, setText] = useState('');
  const [keyword, setKeyword] = useState('');
  const [retry, setRetry] = useState(0);
  const [state, setState] = useState<SearchState>({ status: 'idle' });
  const [selected, setSelected] = useState<{
    readonly id: string;
    readonly keyword: string;
  } | null>(null);

  // 模态框通过 useLayoutEffect 打开后聚焦搜索框；IME 组词期间不发起中间关键词请求。
  useEffect(() => {
    input.current?.focus();
  }, []);

  // 关键词变更时中断上一次防抖与搜索 Fiber，迟到的回执无法覆盖新关键词结果。
  useEffect(() => {
    const trimmed = keyword.trim();
    activeKeyword.current = trimmed;
    if (!trimmed) {
      setState({ status: 'idle' });
      return;
    }
    if (Array.from(trimmed).length > 200) {
      setState({ status: 'error', keyword: trimmed, error: '搜索词不能超过 200 个字符' });
      return;
    }
    setState({ status: 'loading', keyword: trimmed });

    const fiber = Effect.runFork(
      Effect.sleep('300 millis').pipe(
        Effect.andThen(Effect.promise(() => runSearch({ keyword: trimmed }))),
        Effect.tap((exit) =>
          Effect.sync(() => {
            if (activeKeyword.current !== trimmed) return;
            if (Exit.isSuccess(exit)) {
              setState({
                status: 'ready',
                keyword: trimmed,
                results: exit.value.results,
                nextBefore: exit.value.next_before,
                loadingMore: false,
                error: null,
              });
            } else if (!Cause.hasInterruptsOnly(exit.cause)) {
              setState({
                status: 'error',
                keyword: trimmed,
                error: formatCauseError(exit.cause, '搜索失败，请重试'),
              });
            }
          }),
        ),
      ),
    );

    return () => {
      Effect.runFork(Fiber.interrupt(fiber));
    };
  }, [runSearch, keyword, retry]);

  // 翻页只在同一关键词的结果后追加，使用服务端返回的消息 ID 游标。
  const loadMore = async () => {
    if (state.status !== 'ready' || state.loadingMore || !state.nextBefore) return;
    const targetKeyword = state.keyword;
    setState({ ...state, loadingMore: true, error: null });
    const exit = await runSearch({ keyword: targetKeyword, before: state.nextBefore });
    if (activeKeyword.current !== targetKeyword) return;
    if (Exit.isSuccess(exit)) {
      setState((current) =>
        current.status === 'ready' && current.keyword === targetKeyword
          ? {
              ...current,
              results: [...current.results, ...exit.value.results],
              nextBefore: exit.value.next_before,
              loadingMore: false,
              error: null,
            }
          : current,
      );
    } else if (!Cause.hasInterruptsOnly(exit.cause)) {
      setState((current) =>
        current.status === 'ready' && current.keyword === targetKeyword
          ? {
              ...current,
              loadingMore: false,
              error: formatCauseError(exit.cause, '搜索失败，请重试'),
            }
          : current,
      );
    }
  };

  return (
    <ModalDialog
      className={`fixed m-0 p-0 overflow-hidden bg-surface text-ink shadow-dialog text-base backdrop:bg-dialog-backdrop backdrop:backdrop-blur-[2px] [&_button:disabled]:cursor-wait [&_button:disabled]:opacity-65 [&_button:focus-visible]:outline-[3px] [&_button:focus-visible]:outline-gold [&_button:focus-visible]:outline-offset-2 ${
        selected
          ? 'top-0 inset-x-0 bottom-auto w-full max-w-full h-app-screen max-h-none border-0 rounded-none'
          : 'top-[18px] right-[22px] bottom-auto left-auto w-[470px] h-[640px] max-w-[calc(100vw-44px)] max-h-[calc(100dvh-36px)] border border-line rounded-lg max-[600px]:top-0 max-[600px]:inset-x-0 max-[600px]:w-full max-[600px]:max-w-full max-[600px]:h-app-screen max-[600px]:max-h-none max-[600px]:border-0 max-[600px]:rounded-none'
      }`}
      ariaLabel={selected ? '查看历史消息上下文' : '搜索历史聊天'}
      onClose={onClose}
    >
      <section className="h-full flex flex-col [&[hidden]]:hidden" hidden={selected !== null}>
        <header className="flex-none pt-[18px] px-[22px] pb-5 border-b border-line max-[600px]:pt-[calc(12px+env(safe-area-inset-top))] max-[600px]:px-[18px] max-[600px]:pb-[18px]">
          <div className="flex items-center justify-between gap-3 mb-3.5 max-[600px]:mb-3">
            <h2 className="m-0 text-lg leading-[26px] font-[650] tracking-[-0.01em]">
              搜索历史聊天
            </h2>
            <button
              type="button"
              className="grid place-items-center flex-none size-9 p-0 border-0 rounded-[10px] bg-transparent text-ink-muted text-[22px] max-[600px]:text-[15px] transition-[background-color,color] duration-140 ease-in-out hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
              onClick={onClose}
              aria-label="关闭搜索"
            >
              <span className="max-[600px]:hidden" aria-hidden="true">
                ×
              </span>
              <span className="hidden max-[600px]:inline" aria-hidden="true">
                取消
              </span>
            </button>
          </div>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              if (!composing.current) {
                setKeyword(text);
                setRetry((value) => value + 1);
              }
            }}
          >
            <div className="flex items-center gap-2.5 min-h-11 px-3 border border-line-strong rounded-md text-ink-muted bg-canvas transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none">
              <svg
                viewBox="0 0 24 24"
                className="flex-none size-5 fill-none stroke-current stroke-[1.8] [stroke-linecap:round] [stroke-linejoin:round]"
                aria-hidden="true"
              >
                <circle cx="10.5" cy="10.5" r="6.5" />
                <path d="m16 16 4 4" />
              </svg>
              <input
                ref={input}
                type="search"
                className="w-full min-w-0 py-2.5 border-0 outline-none focus-visible:outline-none text-ink bg-transparent leading-[26px] placeholder:text-ink-muted [&::-webkit-search-cancel-button]:appearance-none"
                aria-label="搜索关键词"
                placeholder="搜索历史聊天"
                value={text}
                enterKeyHint="search"
                onChange={(event) => {
                  setText(event.target.value);
                  if (!composing.current) setKeyword(event.target.value);
                }}
                onCompositionStart={() => {
                  composing.current = true;
                }}
                onCompositionEnd={(event) => {
                  composing.current = false;
                  setKeyword(event.currentTarget.value);
                }}
              />
              {text && (
                <button
                  type="button"
                  className="grid place-items-center w-9 h-11 p-0 flex-none border-0 rounded-sm text-ink-muted bg-transparent text-2xl hover:bg-quote-surface"
                  aria-label="清空搜索"
                  onClick={() => {
                    setText('');
                    setKeyword('');
                    input.current?.focus();
                  }}
                >
                  ×
                </button>
              )}
            </div>
          </form>
        </header>
        <div
          className="flex-1 min-h-0 overflow-y-auto overscroll-contain [scrollbar-gutter:stable]"
          key={keyword}
          aria-busy={state.status === 'loading' || (state.status === 'ready' && state.loadingMore)}
        >
          {state.status === 'idle' ? (
            <p className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere">
              输入关键词，找回之前聊过的内容
            </p>
          ) : state.status === 'loading' ? (
            <p
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="status"
            >
              正在搜索…
            </p>
          ) : state.status === 'error' ? (
            <div
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="alert"
            >
              <p>{state.error}</p>
              <button
                type="button"
                className="mt-3.5 min-h-11 py-[7px] px-5 border border-line-strong rounded-md text-accent-text bg-surface"
                onClick={() => setRetry((value) => value + 1)}
              >
                重试
              </button>
            </div>
          ) : (
            <>
              <div className="flex justify-between items-baseline gap-4 pt-[18px] px-[22px] pb-[9px] text-ink-muted text-[13px] leading-[22px] max-[600px]:pt-4 max-[600px]:px-5 max-[600px]:pb-2 max-[600px]:text-xs">
                <span className="wrap-anywhere">包含“{state.keyword}”的消息</span>
                <span className="whitespace-nowrap">最新在前</span>
              </div>
              {state.results.length === 0 ? (
                <p
                  className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
                  role="status"
                >
                  没有找到相关消息，试试更短的关键词
                </p>
              ) : (
                <ul className="m-0 px-2.5 list-none">
                  {state.results.map((hit) => (
                    <li key={hit.id}>
                      <button
                        type="button"
                        className="block w-full py-3.5 px-3 max-[600px]:py-[18px] max-[600px]:px-2.5 border-0 border-b border-line rounded-none text-left text-ink bg-transparent transition-colors duration-140 ease-in-out hover:bg-surface-muted hover:rounded-md focus-visible:bg-surface-muted focus-visible:rounded-md motion-reduce:transition-none"
                        onClick={(event) => {
                          resultButton.current = event.currentTarget;
                          setSelected({ id: hit.id, keyword: state.keyword });
                        }}
                      >
                        <span className="flex items-baseline justify-between gap-3 mb-[7px] text-xs leading-[22px] text-ink-muted">
                          <span className="inline-flex items-center gap-[7px] font-[650] flex-none before:content-[''] before:size-1.5 before:rounded-full before:bg-forest-border">
                            {hit.sender === 'user' ? '你' : 'aether'}
                          </span>
                          <time dateTime={hit.created_at}>
                            {new Date(hit.created_at).toLocaleString('zh-CN', {
                              year: 'numeric',
                              month: 'numeric',
                              day: 'numeric',
                              hour: '2-digit',
                              minute: '2-digit',
                              hour12: false,
                            })}
                          </time>
                        </span>
                        <span className="block text-lg leading-[1.7] wrap-anywhere whitespace-pre-wrap">
                          <SearchHighlight text={hit.excerpt} keyword={state.keyword} />
                        </span>
                        <span className="block mt-2 text-ink-secondary text-[13px] leading-[22px]">
                          查看上下文{' '}
                          <span className="ml-[3px]" aria-hidden="true">
                            →
                          </span>
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
              {state.error && (
                <p className="py-2 px-[22px] text-error text-[15px]" role="alert">
                  {state.error}
                </p>
              )}
              {state.nextBefore && (
                <button
                  type="button"
                  className="w-[calc(100%-40px)] min-h-12 mt-2 mx-5 mb-3 p-2.5 border-0 rounded-[10px] text-ink-secondary bg-transparent hover:bg-quote-surface"
                  disabled={state.loadingMore}
                  onClick={() => void loadMore()}
                >
                  {state.loadingMore ? '正在加载…' : state.error ? '重试加载' : '加载更多结果'}
                </button>
              )}
            </>
          )}
        </div>
        <footer className="flex justify-between gap-3 flex-none py-3 px-[22px] border-t border-line text-ink-muted text-xs leading-5 max-[600px]:justify-center max-[600px]:pb-[calc(12px+env(safe-area-inset-bottom))]">
          <span>仅搜索你可见的聊天内容</span>
          <span className="max-[600px]:hidden">
            <kbd className="py-px px-1 border border-line rounded-xs [font:inherit]">Esc</kbd> 关闭
          </span>
        </footer>
      </section>
      {selected && (
        <ChatHistoryContext
          messageID={selected.id}
          keyword={selected.keyword}
          onBack={() => {
            setSelected(null);
            requestAnimationFrame(() => resultButton.current?.focus({ preventScroll: true }));
          }}
          onClose={onClose}
          onLatest={onLatest}
        />
      )}
    </ModalDialog>
  );
}

// SearchHighlight 按字面关键词生成 mark，不把消息片段当作 HTML 执行。
function SearchHighlight({ text, keyword }: { text: string; keyword: string }) {
  const pattern = new RegExp(`(${keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'gi');
  return text.split(pattern).map((part, index) =>
    index % 2 ? (
      <mark key={index} className="bg-gold text-on-gold rounded-[3px] px-px">
        {part}
      </mark>
    ) : (
      part
    ),
  );
}
