// 本文件展示聊天共享文件浮层：支持按类型筛选、文件名搜索、图片预览、原文件名下载、游标翻页与回溯原消息上下文。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Effect, Exit, Fiber } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import type { ChatSharedFile, ChatSharedFileKind } from '../../../lib/chatApi.js';
import { formatCauseError } from '../../../lib/errors.js';
import { formatFileSize } from '../../../lib/messageAttachments.js';
import { chatSessionAtom, chatStateAtom, listChatFilesAtom } from '../../../lib/runtime.js';
import { ModalDialog } from '../../ModalDialog.js';
import { ChatHistoryContext } from '../history/ChatHistoryContext.js';
import '../history/chatSearch.css';
import './chatFiles.css';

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

// ChatSharedFiles 复用与历史搜索一致的模态浮层，集中查看当前用户对话中收发的全部文件与图片。
export function ChatSharedFiles({
  onClose,
  onLatest,
}: {
  onClose: () => void;
  onLatest: () => void;
}) {
  const fetchFiles = useAtomSet(listChatFilesAtom, { mode: 'promiseExit' });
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
  const [previewImage, setPreviewImage] = useState<{
    readonly name: string;
    readonly url: string;
  } | null>(null);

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
      className={`history-search-dialog shared-files-dialog${selected ? ' is-browsing' : ''}`}
      ariaLabel={selected ? '查看原消息上下文' : '共享文件'}
      onClose={onClose}
    >
      <section className="history-search-panel" hidden={selected !== null}>
        <header className="history-search-header shared-files-header">
          <div className="history-search-title">
            <h2>共享文件</h2>
            <button
              type="button"
              className="history-close"
              onClick={onClose}
              aria-label="关闭共享文件"
            >
              <span className="history-desktop-close" aria-hidden="true">
                ×
              </span>
              <span className="history-mobile-close" aria-hidden="true">
                取消
              </span>
            </button>
          </div>
          <div className="shared-files-tabs" role="tablist" aria-label="附件类型筛选">
            {kindTabs.map((tab) => (
              <button
                key={tab.value}
                type="button"
                role="tab"
                aria-selected={kind === tab.value}
                className={kind === tab.value ? 'shared-files-tab is-active' : 'shared-files-tab'}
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
            <div className="history-search-input">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <circle cx="10.5" cy="10.5" r="6.5" />
                <path d="m16 16 4 4" />
              </svg>
              <input
                ref={input}
                type="search"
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
                  className="history-search-clear"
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
          className="history-search-results"
          aria-busy={
            (!keywordTooLong && activeState === null) ||
            refreshing ||
            (activeState?.status === 'ready' && activeState.loadingMore)
          }
        >
          {keywordTooLong ? (
            <div className="history-search-empty" role="alert">
              <p>搜索词不能超过 200 个字符</p>
            </div>
          ) : activeState === null || activeState.status === 'idle' ? (
            <p className="history-search-empty" role="status">
              正在加载文件…
            </p>
          ) : activeState.status === 'error' ? (
            <div className="history-search-empty" role="alert">
              <p>{activeState.error}</p>
              <button
                type="button"
                onClick={() =>
                  setForcedRefresh((current) => ({ cacheKey, nonce: current.nonce + 1 }))
                }
              >
                重试
              </button>
            </div>
          ) : activeState.files.length === 0 ? (
            <p className="history-search-empty" role="status">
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
              <div className="history-search-summary">
                <span>{trimmedKeyword ? `文件名包含“${trimmedKeyword}”` : '对话中收发的附件'}</span>
                <span>最新在前</span>
              </div>
              <ul className="shared-files-list">
                {activeState.files.map((item) => (
                  <SharedFileRow
                    key={`${item.message_id}:${item.part_index}`}
                    item={item}
                    onPreviewImage={(name, url) => setPreviewImage({ name, url })}
                    onViewContext={(button) => {
                      triggerButton.current = button;
                      setSelected({ messageID: item.message_id, name: item.name || '附件' });
                    }}
                  />
                ))}
              </ul>
              {activeState.error && (
                <p className="history-search-error" role="alert">
                  {activeState.error}
                </p>
              )}
              {activeState.nextBefore && (
                <button
                  type="button"
                  className="history-search-more"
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

        <footer className="history-search-footer">
          <span>包含你与 aether 收发的文件和图片</span>
          <span className="history-search-escape">
            <kbd>Esc</kbd> 关闭
          </span>
        </footer>
      </section>

      {selected && (
        <ChatHistoryContext
          messageID={selected.messageID}
          keyword=""
          backLabel="返回文件列表"
          title={`原消息 · ${selected.name}`}
          onBack={() => {
            setSelected(null);
            requestAnimationFrame(() => triggerButton.current?.focus({ preventScroll: true }));
          }}
          onClose={onClose}
          onLatest={onLatest}
        />
      )}

      <ModalDialog
        open={previewImage !== null}
        className="image-preview"
        ariaLabel={previewImage?.name ?? '图片预览'}
        onClose={() => setPreviewImage(null)}
      >
        {previewImage && (
          <>
            <button
              type="button"
              className="image-preview-close"
              aria-label="关闭图片"
              onClick={() => setPreviewImage(null)}
            >
              ×
            </button>
            <img src={previewImage.url} alt={previewImage.name} />
          </>
        )}
      </ModalDialog>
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
  onPreviewImage: (name: string, url: string) => void;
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

  return (
    <li className="shared-file-item">
      <div className="shared-file-media">
        {item.kind === 'image' && item.url ? (
          <button
            type="button"
            className="shared-file-thumb"
            aria-label={`预览图片：${displayName}`}
            onClick={() => onPreviewImage(displayName, item.url)}
          >
            <img src={item.url} alt={displayName} loading="lazy" />
          </button>
        ) : (
          <div className="shared-file-icon-box" aria-hidden="true">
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

      <div className="shared-file-body">
        <div className="shared-file-name" title={displayName}>
          {displayName}
        </div>
        <div className="shared-file-meta">
          <span className="history-hit-sender">{item.sender === 'user' ? '你' : 'aether'}</span>
          <span>{formatFileSize(item.size)}</span>
          <time dateTime={item.created_at}>{formattedTime}</time>
        </div>
        {!item.download_url && <div className="shared-file-unavailable">链接暂不可用</div>}
      </div>

      <div className="shared-file-actions">
        {item.download_url && (
          <a
            className="shared-file-action"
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
          className="shared-file-action"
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
