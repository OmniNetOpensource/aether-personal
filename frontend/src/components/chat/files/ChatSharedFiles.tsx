// 本文件展示收发文件浮层：按时间倒序列出对话中双方收发的文件与图片，支持类型筛选、文件名搜索、图片灯箱预览、原文件名下载、双栏原文阅读与跳转至原文。

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useAtomSuspense } from '@effect/atom-react';
import { Cause, Effect, Exit } from 'effect';
import type { ChatSharedFile, ChatSharedFileKind } from '../../../lib/chatApi.js';
import type { MessageContextWindow } from '../../../lib/ChatController.js';
import { formatCauseError } from '../../../lib/errors.js';
import { formatFileSize, type MessageQuote } from '../../../lib/messageAttachments.js';
import { chatSessionAtom } from '../../../lib/runtime.js';
import {
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { FileTypeBadge } from '../attachments/FileAttachmentCard.js';
import { ImageLightbox, imageDownloadURL, type PreviewGroup } from '../attachments/ImagePreview.js';
import {
  HistoryMessages,
  type ChatJumpTarget,
  type HistorySelection,
  useHistoryPreview,
} from '../history/ChatHistoryContext.js';
import { MessageTimestamp, messageDayLabel, sameDay } from '../messages/MessageTimestamp.js';

// FilesState 统一记录当前筛选类型、生效关键词、已拉取的附件列表、翻页游标与异步加载/错误状态。
type FilesState = {
  readonly kind: ChatSharedFileKind;
  readonly keyword: string;
  readonly files: readonly ChatSharedFile[];
  readonly before?: string;
} & (
  | { readonly status: 'waiting' | 'loading' | 'ready' | 'invalid' }
  | { readonly status: 'error'; readonly error: string }
);

const kindTabs: readonly { readonly value: ChatSharedFileKind; readonly label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'file', label: '文件' },
  { value: 'image', label: '图片' },
];

// fileItemKey 为单条对话附件生成唯一稳定的列表键，同一消息内的多个附件靠 part_index 区分。
function fileItemKey(item: ChatSharedFile): string {
  return `${item.message_id}:${item.part_index}`;
}

// fileDisplayName 返回可展示的文件名，历史数据缺省名称时按类型给出简洁回退。
function fileDisplayName(item: ChatSharedFile): string {
  return item.name || (item.kind === 'image' ? '未命名图片' : '未命名文件');
}

// ChatSharedFiles 复用收藏架与历史搜索的响应式双栏布局、HistoryMessages 原文区与 ImageLightbox 灯箱。
export function ChatSharedFiles({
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
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [lightbox, setLightbox] = useState<PreviewGroup | null>(null);
  const [state, setState] = useState<FilesState>({
    status: 'loading',
    kind: 'all',
    keyword: '',
    files: [],
  });
  const { kind, keyword, files } = state;

  // 切换类型标签时清空当前选中项并立即加载新类型的首页，保留当前有效关键词。
  const changeKind = (nextKind: ChatSharedFileKind) => {
    if (nextKind === kind) return;
    trigger.current = null;
    setSelected(null);
    setSelectedKey(null);
    setState({
      status: Array.from(keyword).length > 200 ? 'invalid' : 'loading',
      kind: nextKind,
      keyword,
      files: [],
    });
  };

  // 输入法确认选词后更新搜索关键词；清空时立即恢复全量列表，非空输入走 250ms 防抖。
  const changeKeyword = (value: string) => {
    const next = value.trim();
    if (next === keyword) return;
    trigger.current = null;
    setSelected(null);
    setSelectedKey(null);
    if (!next) {
      setState({ status: 'loading', kind, keyword: '', files: [] });
      return;
    }
    setState({
      status: Array.from(next).length > 200 ? 'invalid' : 'waiting',
      kind,
      keyword: next,
      files: [],
    });
  };

  // 打开浮层、切换筛选或翻页时按当前状态拉取列表，状态变更或卸载时自动中断旧 Effect。
  useEffect(() => {
    if (state.status === 'waiting') {
      const timer = setTimeout(() => {
        setState((current) => (current === state ? { ...state, status: 'loading' } : current));
      }, 250);
      return () => clearTimeout(timer);
    }
    if (state.status !== 'loading') return;
    return Effect.runCallback(
      session.listChatFiles({
        kind: state.kind,
        keyword: state.keyword || undefined,
        before: state.before,
      }),
      {
        onExit(exit) {
          if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) return;
          setState((current) => {
            if (current !== state) return current;
            if (Exit.isFailure(exit)) {
              return {
                ...state,
                status: 'error',
                error: formatCauseError(exit.cause, '收发文件加载失败，请重试'),
              };
            }
            return {
              status: 'ready',
              kind: state.kind,
              keyword: state.keyword,
              files: state.before ? [...state.files, ...exit.value.files] : exit.value.files,
              before: exit.value.next_before,
            };
          });
        },
      },
    );
  }, [session, state]);

  // 展开或收起右侧原文时保持点击条目在可视区原位，并将焦点交接给返回按钮或原条目。
  useLayoutEffect(() => {
    const origin = trigger.current;
    const container = list.current;
    if (!origin || !container) return;
    const { button, top } = origin;
    if (!selected?.quote && button.isConnected && button.getClientRects().length) {
      const rect = button.getBoundingClientRect();
      const visibleTop = Math.max(0, Math.min(top, container.clientHeight - rect.height));
      container.scrollTop += rect.top - container.getBoundingClientRect().top - visibleTop;
      button.focus({ preventScroll: true });
    }
    if (selected) back.current?.focus({ preventScroll: true });
    else trigger.current = null;
  }, [selected]);

  // 将当前结果按本地日历天分组，方便文件列表与图片网格共享一致的日期分隔结构。
  const dayGroups = useMemo(() => {
    const groups: {
      readonly label: string;
      readonly key: string;
      readonly entries: { readonly item: ChatSharedFile; readonly index: number }[];
    }[] = [];
    for (let index = 0; index < files.length; index++) {
      const item = files[index];
      const date = new Date(item.created_at);
      const prev = index > 0 ? new Date(files[index - 1].created_at) : null;
      if (!prev || !sameDay(date, prev)) {
        groups.push({
          label: messageDayLabel(date),
          key: `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`,
          entries: [{ item, index }],
        });
      } else {
        groups[groups.length - 1].entries.push({ item, index });
      }
    }
    return groups;
  }, [files]);

  // 打开灯箱时汇总当前已加载的可用图片，支持左右翻页浏览。
  const openImageLightbox = useCallback(
    (target: ChatSharedFile) => {
      const available = files.filter((item) => item.kind === 'image' && !!item.url);
      const index = available.findIndex((item) => fileItemKey(item) === fileItemKey(target));
      if (index < 0) return;
      setLightbox({
        index,
        images: available.map((item) => ({
          name: fileDisplayName(item),
          url: item.url,
          downloadURL: item.download_url || imageDownloadURL(item.storage_url, item.name),
        })),
      });
    },
    [files],
  );

  // 点击任意附件条目查看其所在原消息上下文。
  const openContext = useCallback((item: ChatSharedFile, button: HTMLButtonElement) => {
    const container = list.current;
    if (container) {
      trigger.current = {
        button,
        top: button.getBoundingClientRect().top - container.getBoundingClientRect().top,
      };
    }
    setSelectedKey(fileItemKey(item));
    setSelected({ id: item.message_id, quote: null });
  }, []);

  const invalid = state.status === 'invalid';
  const pattern = useMemo(() => {
    if (!keyword || invalid) return null;
    return new RegExp(`(${keyword.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'giu');
  }, [keyword, invalid]);
  const pending = state.status === 'loading' || state.status === 'waiting';
  const quote = selected?.quote;
  const anchorID = quote?.message_id ?? selected?.id;
  const isImageGrid = kind === 'image';

  const navigateQuote = useCallback((source: MessageQuote) => {
    setSelected((current) => current && { id: current.id, quote: source });
  }, []);
  const handleContextChange = useCallback((context: MessageContextWindow | null) => {
    contextRef.current = context;
  }, []);

  const goBack = () => {
    if (selected && quote) {
      setSelected({ id: selected.id, quote: null });
    } else {
      setSelected(null);
      setSelectedKey(null);
    }
  };
  const { preview, onKeyDown } = useHistoryPreview(selected ? goBack : undefined);
  const closeButton = (
    <button
      type="button"
      className={DIALOG_CLOSE_CLASS}
      aria-label="关闭收发文件"
      onClick={onClose}
    >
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
      ariaLabel="收发文件"
      onKeyDown={onKeyDown}
      onClose={onClose}
    >
      <div className="flex h-full min-w-0">
        <section
          className={`min-w-0 flex-col ${
            selected
              ? 'hidden w-[344px] shrink-0 border-r border-line bg-surface-muted min-[900px]:flex'
              : 'flex flex-1'
          }`}
          aria-label="收发文件列表"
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
              } else list.current?.querySelector<HTMLButtonElement>('[data-file-hit]')?.click();
              return;
            }
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
            const hit = target instanceof HTMLButtonElement ? target.dataset.fileHit : undefined;
            if (!fromInput && hit === undefined) return;
            event.preventDefault();
            const current = fromInput ? -1 : Number(hit);
            const next = current + (event.key === 'ArrowDown' ? 1 : -1);
            if (next < 0) input.current?.focus();
            else
              list.current?.querySelector<HTMLButtonElement>(`[data-file-hit="${next}"]`)?.focus();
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
                aria-label="搜索文件名"
                placeholder="搜索文件名"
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

          <div className="flex shrink-0 items-center justify-between gap-2.5 border-b border-line px-4 py-2 max-[700px]:px-3.5">
            <div
              role="tablist"
              aria-label="按类型筛选"
              className="inline-flex items-center gap-0.5 rounded-[10px] border border-line bg-canvas p-[3px]"
            >
              {kindTabs.map((tab) => {
                const active = tab.value === kind;
                return (
                  <button
                    key={tab.value}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    className={`rounded-[7px] border-0 px-3 py-1 text-[13px] leading-[18px] font-medium transition-[background-color,color] duration-140 motion-reduce:transition-none ${
                      active
                        ? 'bg-surface text-ink shadow-row'
                        : 'bg-transparent text-ink-secondary hover:text-ink'
                    }`}
                    onClick={() => changeKind(tab.value)}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
            {files.length > 0 && (
              <span
                role="status"
                className="text-xs leading-4 whitespace-nowrap text-ink-muted tabular-nums"
              >
                {state.before ? `已加载 ${files.length} 项` : `共 ${files.length} 项`}
              </span>
            )}
          </div>

          <div
            ref={list}
            key={`${kind}\0${keyword}`}
            className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-[calc(18px+env(safe-area-inset-bottom))]"
            aria-busy={pending}
          >
            {files.length === 0 && state.status !== 'error' && (
              <p
                role="status"
                className="mx-4 my-[72px] text-center text-sm leading-[22px] text-ink-muted"
              >
                {invalid
                  ? '搜索词不能超过 200 个字符'
                  : pending
                    ? '正在加载文件…'
                    : keyword
                      ? '没有找到匹配的文件'
                      : kind === 'image'
                        ? '还没有收发过图片'
                        : kind === 'file'
                          ? '还没有收发过文件'
                          : '还没有收发过文件或图片'}
              </p>
            )}

            {dayGroups.map((group) => (
              <div key={group.key}>
                <div className="flex items-center gap-2.5 px-3 pt-[17px] pb-1.5 text-ink-muted">
                  <h3 className="text-[13px] leading-[18px] font-medium">{group.label}</h3>
                  <span className="h-px flex-1 bg-line" aria-hidden="true" />
                </div>

                {isImageGrid ? (
                  <div
                    className={`grid gap-1.5 px-2 pt-0.5 pb-1 ${
                      selected ? 'grid-cols-2' : 'grid-cols-3'
                    }`}
                  >
                    {group.entries.map(({ item, index }) => (
                      <PhotoGridTile
                        key={fileItemKey(item)}
                        item={item}
                        index={index}
                        active={fileItemKey(item) === selectedKey}
                        onPreview={() => openImageLightbox(item)}
                        onOpenContext={(button) => openContext(item, button)}
                      />
                    ))}
                  </div>
                ) : (
                  group.entries.map(({ item, index }) => (
                    <SharedFileRow
                      key={fileItemKey(item)}
                      item={item}
                      index={index}
                      split={selected !== null}
                      active={fileItemKey(item) === selectedKey}
                      pattern={pattern}
                      onPreviewImage={() => openImageLightbox(item)}
                      onOpenContext={(button) => openContext(item, button)}
                    />
                  ))
                )}
              </div>
            ))}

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
                  {pending ? '正在加载…' : state.status === 'error' ? '重试' : '加载更多'}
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
                className={`mr-auto inline-flex h-11 items-center gap-1 rounded-sm bg-transparent text-sm leading-5 font-medium text-ink-secondary hover:text-ink ${
                  quote ? '' : 'min-[900px]:hidden'
                }`}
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
                    searchPattern: null,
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
              searchPattern={null}
              onContextChange={handleContextChange}
            />
          </section>
        )}
      </div>

      <ImageLightbox preview={lightbox} onChange={setLightbox} />
    </ModalDialog>
  );
}

// SharedFileRow 渲染单条收发文件或图片无框行：复用文件分类色标，提供图片灯箱预览、原文件名下载与查看原消息入口。
function SharedFileRow({
  item,
  index,
  split,
  active,
  pattern,
  onPreviewImage,
  onOpenContext,
}: {
  item: ChatSharedFile;
  index: number;
  split: boolean;
  active: boolean;
  pattern: RegExp | null;
  onPreviewImage: () => void;
  onOpenContext: (button: HTMLButtonElement) => void;
}) {
  const displayName = fileDisplayName(item);
  const createdAt = new Date(item.created_at);
  const hasPreview = item.kind === 'image' && !!item.url;

  return (
    <div
      className={`flex items-center gap-2.5 rounded-sm px-2.5 py-2 transition-colors duration-150 motion-reduce:transition-none ${
        active
          ? 'bg-surface shadow-row'
          : split
            ? 'hover:bg-quote-surface'
            : 'hover:bg-surface-muted'
      }`}
    >
      {hasPreview && (
        <button
          type="button"
          className="block size-10 shrink-0 cursor-zoom-in overflow-hidden rounded-[10px] border border-line bg-file-surface p-0"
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
      )}

      <button
        data-file-hit={index}
        type="button"
        aria-current={active ? 'true' : undefined}
        className="flex min-w-0 flex-1 items-center gap-2.5 border-0 bg-transparent p-0 text-left text-ink"
        onClick={(event) => onOpenContext(event.currentTarget)}
      >
        {!hasPreview &&
          (item.kind === 'image' ? (
            <span
              className="grid size-10 shrink-0 place-items-center rounded-[10px] border border-line bg-file-surface text-ink-muted"
              aria-hidden="true"
            >
              <svg
                viewBox="0 0 24 24"
                className="size-[18px] fill-none stroke-current stroke-[1.7] [stroke-linecap:round] [stroke-linejoin:round]"
              >
                <rect x="3.5" y="4.5" width="17" height="15" rx="2.2" />
                <circle cx="9" cy="10" r="1.5" />
                <path d="m4.5 16.5 4.8-4.5 3.4 3.2 2.5-2.3 4.3 3.6" />
              </svg>
            </span>
          ) : (
            <FileTypeBadge name={displayName} mimeType={item.mime_type} size="md" />
          ))}

        <span className="min-w-0 flex-1">
          <span
            className="block truncate text-[15px] leading-[22px] font-medium text-ink"
            title={displayName}
          >
            {pattern ? <HighlightedFileName text={displayName} pattern={pattern} /> : displayName}
          </span>
          <span className="mt-px flex items-center gap-1.5 truncate text-[12.5px] leading-[18px] text-ink-muted tabular-nums">
            <span className="font-medium text-ink-secondary">
              {item.sender === 'user' ? '你' : 'aether'}
            </span>
            <span aria-hidden="true">·</span>
            <span>{formatFileSize(item.size)}</span>
            <span aria-hidden="true">·</span>
            <MessageTimestamp createdAt={createdAt} timeOnly />
            {!item.download_url && (
              <>
                <span aria-hidden="true">·</span>
                <span className="text-error">链接暂不可用</span>
              </>
            )}
          </span>
        </span>
      </button>

      {item.download_url && (
        <a
          className="grid size-8 shrink-0 place-items-center rounded-[8px] bg-transparent text-ink-muted no-underline transition-[background-color,color] duration-140 hover:bg-quote-surface hover:text-ink focus-visible:bg-quote-surface focus-visible:text-ink motion-reduce:transition-none [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
          href={item.download_url}
          target="_blank"
          rel="noopener noreferrer"
          download={displayName}
          title="下载原文件"
          aria-label={`下载 ${displayName}`}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M12 4v11m0 0-4-4m4 4 4-4M5 19h14" />
          </svg>
        </a>
      )}
    </div>
  );
}

// PhotoGridTile 在图片筛选视图下渲染方形缩略图瓦片，点击图片看大图灯箱，右下角小图标直接定位原消息。
function PhotoGridTile({
  item,
  index,
  active,
  onPreview,
  onOpenContext,
}: {
  item: ChatSharedFile;
  index: number;
  active: boolean;
  onPreview: () => void;
  onOpenContext: (button: HTMLButtonElement) => void;
}) {
  const displayName = fileDisplayName(item);
  const createdAt = new Date(item.created_at);
  const timeText = `${String(createdAt.getHours()).padStart(2, '0')}:${String(createdAt.getMinutes()).padStart(2, '0')}`;

  return (
    <div
      className={`relative aspect-square overflow-hidden rounded-[10px] border bg-surface-muted ${
        active ? 'border-gold ring-1 ring-gold' : 'border-line'
      }`}
    >
      {item.url ? (
        <button
          type="button"
          className="block size-full cursor-zoom-in border-0 bg-transparent p-0"
          aria-label={`预览图片：${displayName}`}
          title={displayName}
          onClick={onPreview}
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
          className="grid size-full place-items-center text-xs text-ink-muted"
          title={displayName}
        >
          图片不可用
        </div>
      )}

      <div className="pointer-events-none absolute inset-x-0 bottom-0 flex items-center justify-between gap-1 bg-gradient-to-t from-tray-close-bg/90 via-tray-close-bg/45 to-transparent px-2 pt-5 pb-1.5 text-[11.5px] leading-4 text-on-scrim tabular-nums">
        <span className="truncate">
          {item.sender === 'user' ? '你' : 'aether'} · {timeText}
        </span>
        <button
          data-file-hit={index}
          type="button"
          aria-current={active ? 'true' : undefined}
          title="查看原消息"
          aria-label={`查看 ${displayName} 所在原消息`}
          className="pointer-events-auto grid size-6 shrink-0 place-items-center rounded-[6px] border-0 bg-tray-close-bg p-0 text-on-scrim transition-colors duration-140 hover:bg-tray-close-bg-hover motion-reduce:transition-none"
          onClick={(event) => onOpenContext(event.currentTarget)}
        >
          <svg
            viewBox="0 0 24 24"
            className="size-[13px] fill-none stroke-current stroke-[1.7] [stroke-linecap:round] [stroke-linejoin:round]"
            aria-hidden="true"
          >
            <path d="M5 6.5A2.5 2.5 0 0 1 7.5 4h9A2.5 2.5 0 0 1 19 6.5v7A2.5 2.5 0 0 1 16.5 16H10l-4 3.5V16H7.5A2.5 2.5 0 0 1 5 13.5v-7Z" />
          </svg>
        </button>
      </div>
    </div>
  );
}

// HighlightedFileName 高亮文件名中命中搜索词的片段。
function HighlightedFileName({ text, pattern }: { text: string; pattern: RegExp }) {
  return text.split(pattern).map((part, index) =>
    index % 2 ? (
      <mark key={index} className="rounded-[3px] bg-gold/25 text-ink">
        {part}
      </mark>
    ) : (
      part
    ),
  );
}
