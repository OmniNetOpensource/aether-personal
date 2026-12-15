// 本文件展示聊天共享文件浮层：支持按类型筛选、文件名搜索、图片预览、原文件名下载、游标翻页与回溯原消息上下文。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Effect, Exit, Fiber } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import type { ChatSharedFile, ChatSharedFileKind } from '../../../lib/chatApi.js';
import { formatCauseError } from '../../../lib/errors.js';
import { formatFileSize } from '../../../lib/messageAttachments.js';
import {
  chatSessionAtom,
  chatStateAtom,
  listChatFilesAtom,
  loadMessageContextAtom,
} from '../../../lib/runtime.js';
import { ModalDialog } from '../../ModalDialog.js';
import {
  ImageLightbox,
  messageImageGroup,
  type PreviewGroup,
} from '../attachments/ImagePreview.js';
import { SharedFileContext, useHistoryPreview } from '../history/ChatHistoryContext.js';

// SharedFilesState 记录最近一次异步请求对应的列表、翻页与错误态，翻页或后台静默刷新出错时保留已展示的附件。
type SharedFilesState =
  | { readonly status: 'idle'; readonly cacheKey: ''; readonly requestKey: '' }
  | {
      readonly status: 'error';
      readonly cacheKey: string;
      readonly requestKey: string;
      readonly error: string;
    }
  | {
      readonly status: 'ready';
      readonly cacheKey: string;
      readonly requestKey: string;
      readonly files: readonly ChatSharedFile[];
      readonly nextBefore?: string;
      readonly loadingMore: boolean;
      readonly error: string | null;
    };

const kindTabs: readonly { readonly value: ChatSharedFileKind; readonly label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'file', label: '文件' },
  { value: 'image', label: '图片' },
];

// ChatSharedFiles 集中查看当前用户对话中收发的全部文件与图片。
export function ChatSharedFiles({
  onClose,
  onLatest,
}: {
  onClose: () => void;
  onLatest: () => void;
}) {
  const fetchFiles = useAtomSet(listChatFilesAtom, { mode: 'promiseExit' });
  const loadContext = useAtomSet(loadMessageContextAtom, { mode: 'promiseExit' });
  const sessionResult = useAtomValue(chatSessionAtom);
  const session = AsyncResult.isSuccess(sessionResult) ? sessionResult.value : null;
  const filesVersion = useAtomValue(chatStateAtom, (chat) => chat.filesVersion);
  const input = useRef<HTMLInputElement>(null);
  const triggerButton = useRef<HTMLButtonElement | null>(null);
  const composing = useRef(false);
  const activeRequestKey = useRef('');
  const previousKeyword = useRef('');
  const handledForceNonce = useRef(0);

  const [kind, setKind] = useState<ChatSharedFileKind>('all');
  const [text, setText] = useState('');
  const [keyword, setKeyword] = useState('');
  const [forcedRefresh, setForcedRefresh] = useState<{
    readonly cacheKey: string;
    readonly nonce: number;
  }>({ cacheKey: '', nonce: 0 });
  const [state, setState] = useState<SharedFilesState>({
    status: 'idle',
    cacheKey: '',
    requestKey: '',
  });
  const [selected, setSelected] = useState<{
    readonly messageID: string;
    readonly name: string;
  } | null>(null);
  const [preview, setPreview] = useState<PreviewGroup | null>(null);
  const { preview: sourcePreview, onKeyDown } = useHistoryPreview();

  const trimmedKeyword = keyword.trim();
  const keywordTooLong = Array.from(trimmedKeyword).length > 200;
  const cacheKey = `${kind}\0${trimmedKeyword}`;
  const currentForceNonce = forcedRefresh.cacheKey === cacheKey ? forcedRefresh.nonce : 0;
  const requestKey = `${cacheKey}\0${filesVersion}\0${currentForceNonce}`;
  const cached =
    !keywordTooLong && session
      ? session.getCachedChatFiles(kind, trimmedKeyword)
      : ({ status: 'miss' } as const);

  // 优先复用会话内新鲜缓存；新附件到达或显式强制刷新时走 SWR（保留旧列表后台静默拉取），关键词变化走 250ms 防抖并自动中断旧请求。
  useEffect(() => {
    const keywordChanged = previousKeyword.current !== trimmedKeyword;
    previousKeyword.current = trimmedKeyword;
    const isForced = currentForceNonce > handledForceNonce.current;
    if (isForced) handledForceNonce.current = currentForceNonce;
    activeRequestKey.current = requestKey;
    if (keywordTooLong) return;

    const lookup = session
      ? session.getCachedChatFiles(kind, trimmedKeyword)
      : ({ status: 'miss' } as const);

    if (!isForced && lookup.status === 'fresh') return;

    const hasCachedFallback = lookup.status !== 'miss';
    const delay = keywordChanged && !hasCachedFallback ? Effect.sleep('250 millis') : Effect.void;
    const fiber = Effect.runFork(
      delay.pipe(
        Effect.andThen(
          Effect.promise(() =>
            fetchFiles({ kind, keyword: trimmedKeyword ? trimmedKeyword : undefined }),
          ),
        ),
        Effect.tap((exit) =>
          Effect.sync(() => {
            if (activeRequestKey.current !== requestKey) return;
            if (Exit.isSuccess(exit)) {
              setState({
                status: 'ready',
                cacheKey,
                requestKey,
                files: exit.value.files,
                nextBefore: exit.value.next_before,
                loadingMore: false,
                error: null,
              });
            } else if (!Cause.hasInterruptsOnly(exit.cause)) {
              const errorMessage = formatCauseError(exit.cause, '共享文件加载失败，请重试');
              if (hasCachedFallback) {
                setState({
                  status: 'ready',
                  cacheKey,
                  requestKey,
                  files: lookup.entry.files,
                  nextBefore: lookup.entry.nextBefore,
                  loadingMore: false,
                  error: errorMessage,
                });
              } else {
                setState({
                  status: 'error',
                  cacheKey,
                  requestKey,
                  error: errorMessage,
                });
              }
            }
          }),
        ),
      ),
    );

    return () => {
      Effect.runFork(Fiber.interrupt(fiber));
    };
  }, [
    fetchFiles,
    session,
    kind,
    trimmedKeyword,
    keywordTooLong,
    cacheKey,
    requestKey,
    currentForceNonce,
  ]);

  const hasCurrentResult = state.requestKey === requestKey;
  const refreshing =
    !hasCurrentResult &&
    cached.status !== 'miss' &&
    (cached.status === 'stale' || currentForceNonce > 0);
  const activeState: SharedFilesState | null = hasCurrentResult
    ? state
    : cached.status !== 'miss'
      ? {
          status: 'ready',
          cacheKey,
          requestKey,
          files: cached.entry.files,
          nextBefore: cached.entry.nextBefore,
          loadingMore: false,
          error: null,
        }
      : null;

  // 文件列表按消息聚合、消息内按附件位置升序。只在搜索或分页可能截断该组时读取原消息。
  async function openImage(
    item: ChatSharedFile,
    page: Extract<SharedFilesState, { status: 'ready' }>,
  ) {
    const incomplete =
      trimmedKeyword || (page.nextBefore && page.files.at(-1)?.message_id === item.message_id);
    const photos = incomplete
      ? [item]
      : page.files.filter(
          (file) => file.message_id === item.message_id && file.kind === 'image' && file.url,
        );
    const initial = {
      index: photos.indexOf(item),
      images: photos.map((file) => ({
        name: file.name || '未命名图片',
        url: file.url,
        downloadURL: file.download_url,
      })),
    };
    setPreview(initial);
    if (!incomplete) return;

    // 单张立即可用。优先从本地会话补齐同组照片，关闭或改看其他图片后丢弃迟到的请求结果。
    const local =
      session &&
      Effect.runSync(session.getState).messages.find((row) => row.id === item.message_id);
    let parts = local?.parts;
    if (!parts) {
      const result = await loadContext({ messageID: item.message_id, direction: 'around' });
      if (Exit.isFailure(result)) {
        if (!Cause.hasInterruptsOnly(result.cause)) {
          const error = formatCauseError(result.cause, '同组图片加载失败，请重新打开');
          setPreview((current) => (current === initial ? { ...initial, error } : current));
        }
        return;
      }
      parts = result.value.messages?.find((row) => row.id === item.message_id)?.parts;
    }
    // SQL 的 WITH ORDINALITY 从 1 开始计数，包含正文和引用在内的所有消息片段。
    const target = parts?.[item.part_index - 1];
    if (parts && target?.type === 'image' && target.image.url) {
      const group = messageImageGroup(parts, target);
      setPreview((current) => (current === initial ? group : current));
    }
  }

  // 翻页沿用服务端返回的 (message_id, part_index) 复合游标，确保多附件消息跨页不漏项、不重复，并避免与首页静默刷新并发错位。
  const loadMore = async () => {
    if (
      activeState?.status !== 'ready' ||
      activeState.loadingMore ||
      refreshing ||
      !activeState.nextBefore
    ) {
      return;
    }
    const targetRequestKey = requestKey;
    const requestedBefore = activeState.nextBefore;
    setState({ ...activeState, loadingMore: true, error: null });
    const exit = await fetchFiles({
      kind,
      keyword: trimmedKeyword ? trimmedKeyword : undefined,
      before: requestedBefore,
    });
    if (activeRequestKey.current !== targetRequestKey) return;
    if (Exit.isSuccess(exit)) {
      setState((current) =>
        current.status === 'ready' &&
        current.requestKey === targetRequestKey &&
        current.nextBefore === requestedBefore
          ? {
              ...current,
              files: [...current.files, ...exit.value.files],
              nextBefore: exit.value.next_before,
              loadingMore: false,
              error: null,
            }
          : current,
      );
    } else if (!Cause.hasInterruptsOnly(exit.cause)) {
      setState((current) =>
        current.status === 'ready' &&
        current.requestKey === targetRequestKey &&
        current.nextBefore === requestedBefore
          ? {
              ...current,
              loadingMore: false,
              error: formatCauseError(exit.cause, '共享文件加载失败，请重试'),
            }
          : current,
      );
    }
  };

  return (
    <ModalDialog
      className={`fixed m-0 p-0 overflow-hidden bg-surface text-ink shadow-dialog text-base [&_button:disabled]:cursor-wait [&_button:disabled]:opacity-65 [&_button:focus-visible]:outline-[3px] [&_button:focus-visible]:outline-gold [&_button:focus-visible]:outline-offset-2 ${
        selected
          ? 'top-0 inset-x-0 bottom-auto w-full max-w-full h-app-screen max-h-none border-0 rounded-none'
          : 'top-[18px] right-[22px] bottom-auto left-auto w-[470px] h-[640px] max-w-[calc(100vw-44px)] max-h-[calc(100dvh-36px)] border border-line rounded-lg max-[600px]:top-0 max-[600px]:inset-x-0 max-[600px]:w-full max-[600px]:max-w-full max-[600px]:h-app-screen max-[600px]:max-h-none max-[600px]:border-0 max-[600px]:rounded-none'
      }`}
      ariaLabel={selected ? '查看原消息上下文' : '共享文件'}
      onKeyDown={onKeyDown}
      onClose={onClose}
    >
      <section className="h-full flex flex-col [&[hidden]]:hidden" hidden={selected !== null}>
        <header className="flex-none pt-[18px] px-[22px] pb-4 border-b border-line max-[600px]:pt-[calc(12px+env(safe-area-inset-top))] max-[600px]:px-[18px] max-[600px]:pb-4">
          <div className="flex items-center justify-between gap-3 mb-3.5 max-[600px]:mb-3">
            <h2 className="m-0 text-lg leading-[26px] font-[650] tracking-[-0.01em]">共享文件</h2>
            <button
              type="button"
              className="grid place-items-center flex-none size-9 p-0 border-0 rounded-[10px] bg-transparent text-ink-muted text-[22px] max-[600px]:text-[15px] transition-[background-color,color] duration-140 ease-in-out hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
              onClick={onClose}
              aria-label="关闭共享文件"
            >
              <span className="max-[600px]:hidden" aria-hidden="true">
                ×
              </span>
              <span className="hidden max-[600px]:inline" aria-hidden="true">
                取消
              </span>
            </button>
          </div>
          <div
            className="inline-grid grid-cols-3 w-full gap-[3px] p-[3px] mb-3 rounded-md bg-surface-muted"
            role="tablist"
            aria-label="附件类型筛选"
          >
            {kindTabs.map((tab) => (
              <button
                key={tab.value}
                type="button"
                role="tab"
                aria-selected={kind === tab.value}
                className={`min-h-[34px] py-[5px] px-2.5 border-0 rounded-[9px] text-[15px] font-[550] leading-5 transition-[background-color,color,box-shadow] duration-140 ease-in-out motion-reduce:transition-none ${
                  kind === tab.value
                    ? 'text-accent-text bg-surface shadow-row'
                    : 'text-ink-secondary bg-transparent hover:text-ink'
                }`}
                onClick={() => setKind(tab.value)}
              >
                {tab.label}
              </button>
            ))}
          </div>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              if (!composing.current) {
                setKeyword(text);
                setForcedRefresh((current) => ({
                  cacheKey: `${kind}\0${text.trim()}`,
                  nonce: current.nonce + 1,
                }));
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
                aria-label="按文件名筛选"
                placeholder="按文件名筛选"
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
                  aria-label="清空筛选"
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
          aria-busy={
            (!keywordTooLong && activeState === null) ||
            refreshing ||
            (activeState?.status === 'ready' && activeState.loadingMore)
          }
        >
          {keywordTooLong ? (
            <div
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="alert"
            >
              <p>搜索词不能超过 200 个字符</p>
            </div>
          ) : activeState === null || activeState.status === 'idle' ? (
            <p
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="status"
            >
              正在加载文件…
            </p>
          ) : activeState.status === 'error' ? (
            <div
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="alert"
            >
              <p>{activeState.error}</p>
              <button
                type="button"
                className="mt-3.5 min-h-11 py-[7px] px-5 border border-line-strong rounded-md text-accent-text bg-surface"
                onClick={() =>
                  setForcedRefresh((current) => ({ cacheKey, nonce: current.nonce + 1 }))
                }
              >
                重试
              </button>
            </div>
          ) : activeState.files.length === 0 ? (
            <p
              className="m-0 py-12 px-6 text-center text-ink-muted text-base leading-7 wrap-anywhere"
              role="status"
            >
              {trimmedKeyword
                ? '没有找到匹配的文件，试试更短的关键词'
                : kind === 'file'
                  ? '对话里还没有收发过文件'
                  : kind === 'image'
                    ? '对话里还没有收发过图片'
                    : '对话里还没有收发过文件或图片'}
            </p>
          ) : (
            <>
              <div className="flex justify-between items-baseline gap-4 pt-[18px] px-[22px] pb-[9px] text-ink-muted text-[14px] leading-[22px] max-[600px]:pt-4 max-[600px]:px-5 max-[600px]:pb-2 max-[600px]:text-xs">
                <span className="wrap-anywhere">
                  {trimmedKeyword ? `文件名包含“${trimmedKeyword}”` : '对话中收发的附件'}
                </span>
                <span className="whitespace-nowrap">最新在前</span>
              </div>
              <ul className="flex flex-col gap-2 m-0 pt-1 px-4 pb-3.5 list-none">
                {activeState.files.map((item) => (
                  <SharedFileRow
                    key={`${item.message_id}:${item.part_index}`}
                    item={item}
                    onPreviewImage={() => void openImage(item, activeState)}
                    onViewContext={(button) => {
                      triggerButton.current = button;
                      setSelected({ messageID: item.message_id, name: item.name || '附件' });
                    }}
                  />
                ))}
              </ul>
              {activeState.error && (
                <p className="py-2 px-[22px] text-error text-[16px]" role="alert">
                  {activeState.error}
                </p>
              )}
              {activeState.nextBefore && (
                <button
                  type="button"
                  className="w-[calc(100%-40px)] min-h-12 mt-2 mx-5 mb-3 p-2.5 border-0 rounded-[10px] text-ink-secondary bg-transparent hover:bg-quote-surface"
                  disabled={activeState.loadingMore || refreshing}
                  onClick={() => void loadMore()}
                >
                  {activeState.loadingMore
                    ? '正在加载…'
                    : activeState.error
                      ? '重试加载'
                      : '加载更多'}
                </button>
              )}
            </>
          )}
        </div>

        <footer className="flex justify-between gap-3 flex-none py-3 px-[22px] border-t border-line text-ink-muted text-xs leading-5 max-[600px]:justify-center max-[600px]:pb-[calc(12px+env(safe-area-inset-bottom))]">
          <span>包含你与 aether 收发的文件和图片</span>
          <span className="max-[600px]:hidden">
            <kbd className="py-px px-1 border border-line rounded-xs [font:inherit]">Esc</kbd> 关闭
          </span>
        </footer>
      </section>

      {selected && (
        <SharedFileContext
          messageID={selected.messageID}
          title={`原消息 · ${selected.name}`}
          preview={sourcePreview}
          onBack={() => {
            setSelected(null);
            requestAnimationFrame(() => triggerButton.current?.focus({ preventScroll: true }));
          }}
          onClose={onClose}
          onLatest={onLatest}
        />
      )}

      <ImageLightbox preview={preview} onChange={setPreview} />
    </ModalDialog>
  );
}

// SharedFileRow 渲染单条共享文件或图片，提供图片灯箱预览、原文件名下载与查看原消息入口。
function SharedFileRow({
  item,
  onPreviewImage,
  onViewContext,
}: {
  item: ChatSharedFile;
  onPreviewImage: () => void;
  onViewContext: (button: HTMLButtonElement) => void;
}) {
  const displayName = item.name || (item.kind === 'image' ? '未命名图片' : '未命名文件');
  const formattedTime = new Date(item.created_at).toLocaleString('zh-CN', {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });

  const actionClass =
    'grid place-items-center size-9 p-0 border-0 rounded-[10px] text-ink-secondary bg-transparent no-underline transition-[background-color,color] duration-140 ease-in-out hover:text-accent-text hover:bg-surface-muted focus-visible:text-accent-text focus-visible:bg-surface-muted motion-reduce:transition-none [&_svg]:size-[18px] [&_svg]:stroke-current [&_svg]:stroke-[1.8] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';

  return (
    <li className="flex items-center gap-3 py-2.5 px-3 border border-line rounded-md bg-canvas transition-[border-color,background-color] duration-140 ease-in-out hover:border-line-strong hover:bg-surface motion-reduce:transition-none">
      <div className="flex-none">
        {item.kind === 'image' && item.url ? (
          <button
            type="button"
            className="block size-12 p-0 rounded-[10px] overflow-hidden border border-line bg-file-surface"
            aria-label={`预览图片：${displayName}`}
            onClick={onPreviewImage}
          >
            <img
              src={item.url}
              alt={displayName}
              loading="lazy"
              className="block size-full object-cover"
            />
          </button>
        ) : (
          <div
            className="grid place-items-center size-12 rounded-[10px] overflow-hidden border border-line bg-file-surface text-ink-secondary [&_svg]:size-[22px] [&_svg]:stroke-current [&_svg]:stroke-[1.7] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
            aria-hidden="true"
          >
            {item.kind === 'image' ? (
              <svg viewBox="0 0 24 24" fill="none">
                <rect x="3.5" y="4.5" width="17" height="15" rx="2.2" />
                <circle cx="9" cy="10" r="1.5" />
                <path d="m4.5 16.5 4.8-4.5 3.4 3.2 2.5-2.3 4.3 3.6" />
              </svg>
            ) : (
              <svg viewBox="0 0 24 24" fill="none">
                <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Z" />
                <path d="M14 3v5h5" />
              </svg>
            )}
          </div>
        )}
      </div>

      <div className="flex-1 min-w-0">
        <div className="text-[16px] font-semibold leading-6 text-ink truncate" title={displayName}>
          {displayName}
        </div>
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 mt-[3px] text-xs leading-[18px] text-ink-muted">
          <span className="inline-flex items-center gap-[7px] font-[650] flex-none before:content-[''] before:size-1.5 before:rounded-full before:bg-forest-border">
            {item.sender === 'user' ? '你' : 'aether'}
          </span>
          <span>{formatFileSize(item.size)}</span>
          <time dateTime={item.created_at}>{formattedTime}</time>
        </div>
        {!item.download_url && (
          <div className="mt-0.5 text-xs leading-[18px] text-error">链接暂不可用</div>
        )}
      </div>

      <div className="flex items-center gap-1 flex-none">
        {item.download_url && (
          <a
            className={actionClass}
            href={item.download_url}
            target="_blank"
            rel="noopener noreferrer"
            download={displayName}
            title="下载"
            aria-label={`下载 ${displayName}`}
          >
            <svg viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <path d="M12 4v11m0 0-4-4m4 4 4-4M5 19h14" />
            </svg>
          </a>
        )}
        <button
          type="button"
          className={actionClass}
          title="查看原消息"
          aria-label={`查看 ${displayName} 所在原消息`}
          onClick={(event) => onViewContext(event.currentTarget)}
        >
          <svg viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="M5 6.5A2.5 2.5 0 0 1 7.5 4h9A2.5 2.5 0 0 1 19 6.5v7A2.5 2.5 0 0 1 16.5 16H10l-4 3.5V16H7.5A2.5 2.5 0 0 1 5 13.5v-7Z" />
          </svg>
        </button>
      </div>
    </li>
  );
}
