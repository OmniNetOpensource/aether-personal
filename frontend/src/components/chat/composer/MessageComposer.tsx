// 本文件组合上方统一附件与引用托盘、自增高纯文本输入区和发送工具栏：支持先占位后校验的并发上传队列、长粘贴文本自动转 .md 附件、批注引用编辑与可靠发送。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { RefObject } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError } from '../../../lib/errors.js';
import { formatFileSize, nextTrayOrder } from '../../../lib/messageAttachments.js';
import type {
  ComposerAttachment,
  MessagePart,
  MessageQuote,
} from '../../../lib/messageAttachments.js';
import {
  addAttachmentsAtom,
  chatStateAtom,
  clearAttachmentsAtom,
  completeDefaultPushAtom,
  composerAttachmentsAtom,
  removeAttachmentAtom,
  retryAttachmentAtom,
  sendMessageAtom,
} from '../../../lib/runtime.js';
import { requestDefaultPushPermission } from '../../../lib/push.js';
import { FileTypeBadge } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { QuoteCommentPopover } from '../messages/QuoteSelection.js';
import { DesktopViewer } from '../desktop/DesktopViewer.js';
import { CredentialRequestDrawer } from './CredentialRequestDrawer.js';

const maxQuotesPerMessage = 20;
const maxMessageCharacters = 64000;
const mainTextareaMaxHeight = 240;
const pasteToMarkdownMaxChars = 4000;
const pasteToMarkdownMaxLines = 100;

// shouldConvertPastedTextToMarkdown 判断单次粘贴的纯文本是否超过字符或行数阈值，决定是否转为 .md 附件。
function shouldConvertPastedTextToMarkdown(text: string): boolean {
  if (text.length > pasteToMarkdownMaxChars) return true;
  let lineCount = 1;
  let index = -1;
  while ((index = text.indexOf('\n', index + 1)) !== -1) {
    lineCount += 1;
    if (lineCount > pasteToMarkdownMaxLines) return true;
  }
  return false;
}

// createPastedMarkdownFile 将过长的粘贴纯文本封装为本地时间戳命名的 UTF-8 Markdown 文件，复用到现有附件上传托盘。
function createPastedMarkdownFile(text: string): File {
  const now = new Date();
  const pad = (value: number) => String(value).padStart(2, '0');
  const stamp = [
    now.getFullYear(),
    pad(now.getMonth() + 1),
    pad(now.getDate()),
    '-',
    pad(now.getHours()),
    pad(now.getMinutes()),
    pad(now.getSeconds()),
  ].join('');
  const normalized = text.replace(/\r\n?/g, '\n');
  return new File([normalized], `pasted-${stamp}.md`, { type: 'text/markdown' });
}

// MessageComposerHandle 供消息列表把带批注的选区引用插入顶部混合托盘。
export interface MessageComposerHandle {
  insertQuote: (quote: MessageQuote) => void;
}

interface DraftQuote {
  readonly id: string;
  readonly order: number;
  readonly quote: MessageQuote;
}

type TrayItem =
  | { readonly kind: 'attachment'; readonly order: number; readonly item: ComposerAttachment }
  | { readonly kind: 'quote'; readonly order: number; readonly item: DraftQuote };

interface EditingQuoteState {
  readonly id: string;
  readonly comment: string;
  readonly left: number;
  readonly top: number;
}

// AttachmentTrayCard 渲染上方单排托盘中的单张图片或文件卡片，覆盖上传中、failed 图层重试与就绪三态。
function AttachmentTrayCard({
  item,
  disabled,
  onRetry,
  onRemove,
}: {
  item: ComposerAttachment;
  disabled: boolean;
  onRetry: (id: string) => void;
  onRemove: (id: string) => void;
}) {
  const isImage = item.kind === 'image';

  return (
    <div className={`tray-card tray-card--${item.kind} is-${item.status}`}>
      {isImage ? (
        item.status === 'ready' ? (
          <ImagePreview
            image={item.previewUrl ? { ...item.part.image, url: item.previewUrl } : item.part.image}
          />
        ) : (
          <img className="tray-image-thumb" src={item.previewUrl} alt={item.name} />
        )
      ) : (
        <>
          <FileTypeBadge
            name={item.name}
            mimeType={item.status === 'ready' ? item.part.file.mime_type : item.file.type}
            uploading={item.status === 'uploading'}
          />
          <span className="tray-file-meta" title={`${item.name} (${formatFileSize(item.size)})`}>
            <span className="tray-file-name">{item.name}</span>
            <span className="tray-file-size">{formatFileSize(item.size)}</span>
          </span>
        </>
      )}

      {isImage && item.status === 'uploading' && (
        <div
          className="tray-overlay tray-overlay--uploading"
          role="status"
          aria-label={`${item.name} 上传中`}
        >
          <span className="attachment-spinner" aria-hidden="true" />
        </div>
      )}

      {item.status === 'failed' && (
        <button
          type="button"
          className="tray-overlay tray-overlay--failed"
          disabled={disabled}
          title={`${item.name}：${item.error}（点击重试）`}
          aria-label={`${item.name} 上传失败：${item.error}，点击重试`}
          onClick={() => onRetry(item.id)}
        >
          {isImage ? (
            <>
              <span className="tray-failed-row">
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.2"
                  aria-hidden="true"
                >
                  <path
                    d="M21 12a9 9 0 1 1-2.64-6.36M21 3v6h-6"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
              </span>
              <span className="tray-failed-hint">失败</span>
            </>
          ) : (
            <>
              <span className="tray-failed-row">
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.2"
                  aria-hidden="true"
                >
                  <path
                    d="M21 12a9 9 0 1 1-2.64-6.36M21 3v6h-6"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
                <span>失败 · 重试</span>
              </span>
              <span className="tray-failed-hint">{item.error}</span>
            </>
          )}
        </button>
      )}

      <button
        type="button"
        className="tray-remove"
        disabled={disabled}
        aria-label={`移除 ${item.name}`}
        title={item.status === 'uploading' ? `取消并移除 ${item.name}` : `移除 ${item.name}`}
        onClick={() => onRemove(item.id)}
      >
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path
            d="m4 4 8 8M12 4l-8 8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
          />
        </svg>
      </button>
    </div>
  );
}

// QuoteTrayCard 渲染上方托盘中与文件卡等高（48px）的引用卡片，点击主体可重新编辑批注。
function QuoteTrayCard({
  draft,
  editing,
  disabled,
  onEdit,
  onRemove,
}: {
  draft: DraftQuote;
  editing: boolean;
  disabled: boolean;
  onEdit: (draft: DraftQuote, anchor: HTMLElement) => void;
  onRemove: (id: string) => void;
}) {
  const comment = draft.quote.comment ?? '';
  const primary = comment || `“${draft.quote.text}”`;
  const secondary = comment ? `“${draft.quote.text}”` : '引用原文 · 点击可写批注';
  const tooltip = comment
    ? `批注：${comment}\n原文：${draft.quote.text}`
    : `引用原文：${draft.quote.text}（点击补充批注）`;

  return (
    <div className={`tray-card tray-card--quote${editing ? ' is-editing' : ''}`}>
      <button
        type="button"
        className="tray-quote-body"
        disabled={disabled}
        title={tooltip}
        aria-label={comment ? `编辑引用批注：${comment}` : `为引用补充批注：${draft.quote.text}`}
        onClick={(event) => onEdit(draft, event.currentTarget.parentElement ?? event.currentTarget)}
      >
        <span className="tray-quote-badge" aria-hidden="true">
          <svg viewBox="0 0 24 24" fill="currentColor">
            <path d="M10 5H3v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Zm11 0h-7v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Z" />
          </svg>
        </span>
        <span className="tray-file-meta">
          <span className="tray-file-name">{primary}</span>
          <span className="tray-file-size">{secondary}</span>
        </span>
      </button>
      <button
        type="button"
        className="tray-remove"
        disabled={disabled}
        aria-label="移除引用"
        title="移除引用"
        onClick={() => onRemove(draft.id)}
      >
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path
            d="m4 4 8 8M12 4l-8 8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
          />
        </svg>
      </button>
    </div>
  );
}

// MessageComposer 管理上方混合托盘（图片、文件、引用）与下方自增高纯文本输入区，通过 Effect Atom 驱动并发上传与可靠发送。
export function MessageComposer({
  composerRef,
}: {
  composerRef: RefObject<MessageComposerHandle | null>;
}) {
  const username = useAtomValue(chatStateAtom, (state) => state.username);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const connected = useAtomValue(chatStateAtom, (state) => state.connected);
  const desktopAvailable = useAtomValue(chatStateAtom, (state) => state.desktopAvailable);
  const desktopRunning = useAtomValue(chatStateAtom, (state) => state.desktopRunning);
  const mainThinking = useAtomValue(chatStateAtom, (state) => state.mainThinking);
  const currentStatus = useAtomValue(chatStateAtom, (state) => state.currentStatus);
  const pendingCredentialRequest = useAtomValue(
    chatStateAtom,
    (state) => state.pendingCredentialRequest,
  );
  const attachments = useAtomValue(composerAttachmentsAtom);

  const addAttachments = useAtomSet(addAttachmentsAtom);
  const retryAttachment = useAtomSet(retryAttachmentAtom);
  const removeAttachment = useAtomSet(removeAttachmentAtom);
  const clearAttachments = useAtomSet(clearAttachmentsAtom);
  const sendMessage = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });
  const completeDefaultPush = useAtomSet(completeDefaultPushAtom);

  const draftKey = `aether_draft:${username}`;
  const [text, setText] = useState(() => {
    try {
      return sessionStorage.getItem(draftKey) ?? '';
    } catch {
      return '';
    }
  });
  const [draftQuotes, setDraftQuotes] = useState<readonly DraftQuote[]>([]);
  const draftQuotesRef = useRef(draftQuotes);
  const [editingQuote, setEditingQuote] = useState<EditingQuoteState | null>(null);
  const [error, setError] = useState('');
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const trayRef = useRef<HTMLDivElement>(null);
  const composerPadding = useRef<HTMLDivElement>(null);
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  // 同一份草稿重发时沿用同一个消息 ID：上次其实已保存、只是确认没送达时，服务器按 ID 去重，不会存成两条。
  const clientMessageID = useRef(crypto.randomUUID());

  const trayItems: TrayItem[] = [
    ...attachments.map((item): TrayItem => ({ kind: 'attachment', order: item.order, item })),
    ...draftQuotes.map((item): TrayItem => ({ kind: 'quote', order: item.order, item })),
  ].sort((a, b) => a.order - b.order);
  const prevTrayCount = useRef(trayItems.length);

  useEffect(() => {
    draftQuotesRef.current = draftQuotes;
  }, [draftQuotes]);

  useEffect(() => {
    composerRef.current = {
      insertQuote: (quote) => {
        if (sendingRef.current) return;
        if (draftQuotesRef.current.length >= maxQuotesPerMessage) {
          setError(`每条消息最多添加 ${maxQuotesPerMessage} 段引用`);
          return;
        }
        clientMessageID.current = crypto.randomUUID();
        setError('');
        setDraftQuotes((current) => [
          ...current,
          { id: crypto.randomUUID(), order: nextTrayOrder(), quote },
        ]);
      },
    };
    return () => {
      composerRef.current = null;
    };
  }, [composerRef]);

  useEffect(() => {
    try {
      if (text) sessionStorage.setItem(draftKey, text);
      else sessionStorage.removeItem(draftKey);
    } catch {
      /* 禁用存储时草稿仍保留在内存。 */
    }
  }, [text, draftKey]);

  // 登录会话变更时清空上一会话残留的在途上传、预览 URL 与内存引用草稿。
  const prevToken = useRef(token);
  useEffect(() => {
    if (prevToken.current !== token) {
      prevToken.current = token;
      clearAttachments();
      setDraftQuotes([]);
      setEditingQuote(null);
    }
  }, [token, clearAttachments]);

  // 正文内容变化时同步调整原生 textarea 高度，避免多行文本挤压或出现多余滚动条。
  useLayoutEffect(() => {
    const textarea = textareaRef.current;
    if (!textarea) return;
    textarea.style.height = 'auto';
    textarea.style.height = `${Math.min(textarea.scrollHeight, mainTextareaMaxHeight)}px`;
  }, [text]);

  // 追加新附件或引用后将单排托盘滚到最右侧，让新插入的卡片立即可见。
  useLayoutEffect(() => {
    if (trayItems.length > prevTrayCount.current && trayRef.current) {
      trayRef.current.scrollLeft = trayRef.current.scrollWidth;
    }
    prevTrayCount.current = trayItems.length;
  }, [trayItems.length]);

  useLayoutEffect(() => {
    const element = composerPadding.current;
    if (!element) return;
    const resize = () => {
      element.parentElement?.style.setProperty('--composer-height', `${element.offsetHeight}px`);
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // addFiles 直接把选入、粘贴或拖放的文件交给托盘队列（先占位后校验），上传期间允许随时继续追加。
  const addFiles = (files: File[]) => {
    if (sendingRef.current || files.length === 0 || !token) return;
    clientMessageID.current = crypto.randomUUID();
    addAttachments({ token, files, workspaceEnabled: desktopAvailable });
  };

  const handleRetryAttachment = (id: string) => {
    if (sendingRef.current || !token) return;
    retryAttachment({ id, token, workspaceEnabled: desktopAvailable });
  };

  const handleRemoveAttachment = (id: string) => {
    if (sendingRef.current) return;
    clientMessageID.current = crypto.randomUUID();
    removeAttachment(id);
  };

  const handleEditQuote = (draft: DraftQuote, anchor: HTMLElement) => {
    if (sendingRef.current) return;
    const rect = anchor.getBoundingClientRect();
    setEditingQuote({
      id: draft.id,
      comment: draft.quote.comment ?? '',
      left: Math.round(rect.left + rect.width / 2),
      top: Math.round(rect.top),
    });
  };

  const handleSaveQuoteComment = (id: string, comment: string) => {
    if (sendingRef.current) return;
    clientMessageID.current = crypto.randomUUID();
    setError('');
    setDraftQuotes((current) =>
      current.map((item) => {
        if (item.id !== id) return item;
        const { comment: _previous, ...baseQuote } = item.quote;
        return {
          ...item,
          quote: comment ? { ...baseQuote, comment } : baseQuote,
        };
      }),
    );
    setEditingQuote(null);
  };

  const handleRemoveQuote = (id: string) => {
    if (sendingRef.current) return;
    clientMessageID.current = crypto.randomUUID();
    setError('');
    setDraftQuotes((current) => current.filter((item) => item.id !== id));
    setEditingQuote((current) => (current?.id === id ? null : current));
  };

  const hasPendingOrFailedAttachments = attachments.some((item) => item.status !== 'ready');
  const hasContent = trayItems.length > 0 || text.trim().length > 0;

  // send 在提交边界检查总长度与附件就绪状态，等服务器保存后才清空正文与托盘，失败时保留内容并显示错误。
  const send = async () => {
    if (sendingRef.current || hasPendingOrFailedAttachments || !hasContent) return;
    if (draftQuotes.length > maxQuotesPerMessage) {
      setError(`每条消息最多添加 ${maxQuotesPerMessage} 段引用`);
      return;
    }
    const totalCharacters = Array.from(
      text + draftQuotes.map((item) => item.quote.text + (item.quote.comment ?? '')).join(''),
    ).length;
    if (totalCharacters > maxMessageCharacters) {
      setError('正文、引用和批注合计不能超过 64,000 个字符');
      return;
    }

    const outgoingParts: MessagePart[] = [];
    for (const entry of trayItems) {
      if (entry.kind === 'attachment') {
        if (entry.item.status !== 'ready') return;
        outgoingParts.push(entry.item.part);
      } else {
        outgoingParts.push({ type: 'quote', quote: entry.item.quote });
      }
    }
    if (text.trim()) {
      outgoingParts.push({ type: 'text', text });
    }

    // 首次发消息时在同步用户手势内触发系统通知授权（每台设备仅自动询问一次），不阻塞消息发送。
    const pendingPush = token ? requestDefaultPushPermission() : null;
    if (pendingPush && token) {
      completeDefaultPush({
        token,
        vapidPublicKey: pendingPush.vapidPublicKey,
        permission: pendingPush.permission,
      });
    }

    sendingRef.current = true;
    setSending(true);
    setEditingQuote(null);
    setError('');
    try {
      const exit = await sendMessage({
        parts: outgoingParts,
        clientMessageID: clientMessageID.current,
      });
      if (Exit.isFailure(exit)) {
        setError(`发送失败：${formatCauseError(exit.cause, '请稍后重试')}`);
        return;
      }
      if (exit.value) {
        setText('');
        setDraftQuotes([]);
        clearAttachments();
        clientMessageID.current = crypto.randomUUID();
        textareaRef.current?.focus({ preventScroll: true });
      }
    } finally {
      sendingRef.current = false;
      setSending(false);
    }
  };

  const showDesktopDrawer = Boolean(desktopRunning && token);
  const showCredentialDrawer = Boolean(pendingCredentialRequest && token);
  const showStatusTab = connected && currentStatus !== '';
  const topDrawerCount = (showDesktopDrawer ? 1 : 0) + (showCredentialDrawer ? 1 : 0);
  const hasTopDrawer = showDesktopDrawer || showCredentialDrawer || showStatusTab;

  return (
    <div className="composer-padding" ref={composerPadding}>
      {!connected && (
        <p className="composer-connection-hint" role="status">
          {typeof navigator !== 'undefined' && !navigator.onLine
            ? '当前处于离线状态，可先编辑草稿，恢复网络后自动连接'
            : '连接已中断，正在重新连接…'}
        </p>
      )}
      {error && (
        <p className="error composer-error" role="alert">
          {error}
        </p>
      )}
      {editingQuote && (
        <QuoteCommentPopover
          key={editingQuote.id}
          left={editingQuote.left}
          top={editingQuote.top}
          placement="above"
          initialValue={editingQuote.comment}
          ariaLabel="编辑引用批注"
          onSubmit={(comment) => handleSaveQuoteComment(editingQuote.id, comment)}
          onClose={() => setEditingQuote(null)}
        />
      )}
      <div className="composer-drawer-unit">
        {showStatusTab && (
          <div
            className={`composer-status-tab${topDrawerCount === 1 ? ' is-stacked-1' : topDrawerCount === 2 ? ' is-stacked-2' : ''}`}
            role="status"
            aria-live="polite"
          >
            <span className="thinking-dots" aria-hidden="true">
              <span className="dot" />
              <span className="dot" />
              <span className="dot" />
            </span>
            <span key={currentStatus} className="composer-status-text">
              {currentStatus}
            </span>
          </div>
        )}
        {showDesktopDrawer && token && (
          <DesktopViewer
            token={token}
            agentThinking={mainThinking}
            hasCredentialDrawer={showCredentialDrawer}
          />
        )}
        {showCredentialDrawer && pendingCredentialRequest && token && (
          <CredentialRequestDrawer
            key={pendingCredentialRequest.id}
            token={token}
            request={pendingCredentialRequest}
          />
        )}
        <form
          className={`composer${sending ? ' is-sending' : ''}${hasTopDrawer ? ' has-top-drawer' : ''}`}
          onSubmit={(event) => {
            event.preventDefault();
            void send();
          }}
          onDragOver={(event) => {
            if (event.dataTransfer.types.includes('Files')) {
              event.preventDefault();
              event.dataTransfer.dropEffect = 'copy';
            }
          }}
          onDrop={(event) => {
            if (event.dataTransfer.files.length) {
              event.preventDefault();
              addFiles(Array.from(event.dataTransfer.files));
            }
          }}
        >
          <input
            ref={fileInput}
            type="file"
            multiple
            accept={desktopAvailable ? undefined : 'image/png,image/jpeg,image/gif,image/webp'}
            hidden
            aria-label={desktopAvailable ? '选择图片或文件' : '选择图片'}
            onChange={(event) => {
              addFiles(Array.from(event.currentTarget.files ?? []));
              event.currentTarget.value = '';
            }}
          />
          {trayItems.length > 0 && (
            <div className="composer-attachments" ref={trayRef} aria-label="待发送附件与引用">
              {trayItems.map((entry) =>
                entry.kind === 'attachment' ? (
                  <AttachmentTrayCard
                    key={entry.item.id}
                    item={entry.item}
                    disabled={sending}
                    onRetry={handleRetryAttachment}
                    onRemove={handleRemoveAttachment}
                  />
                ) : (
                  <QuoteTrayCard
                    key={entry.item.id}
                    draft={entry.item}
                    editing={editingQuote?.id === entry.item.id}
                    disabled={sending}
                    onEdit={handleEditQuote}
                    onRemove={handleRemoveQuote}
                  />
                ),
              )}
            </div>
          )}
          <textarea
            ref={textareaRef}
            id="message-input"
            className="rich-message-input"
            rows={1}
            value={text}
            aria-label="消息"
            enterKeyHint="enter"
            aria-keyshortcuts="Control+Enter"
            disabled={sending}
            onChange={(event) => {
              setText(event.currentTarget.value);
              setError('');
              clientMessageID.current = crypto.randomUUID();
            }}
            onKeyDown={(event) => {
              if (
                event.key === 'Enter' &&
                !event.shiftKey &&
                event.ctrlKey &&
                !event.metaKey &&
                !event.nativeEvent.isComposing &&
                event.keyCode !== 229
              ) {
                event.preventDefault();
                void send();
              }
            }}
            onPaste={(event) => {
              const files = Array.from(event.clipboardData?.files ?? []);
              if (files.length) {
                event.preventDefault();
                addFiles(files);
                return;
              }
              if (!desktopAvailable || !token) return;
              const pastedText = event.clipboardData?.getData('text/plain') ?? '';
              if (shouldConvertPastedTextToMarkdown(pastedText)) {
                event.preventDefault();
                addFiles([createPastedMarkdownFile(pastedText)]);
              }
            }}
          />
          <div className="composer-tools">
            <button
              type="button"
              className="attach-button"
              aria-label={desktopAvailable ? '添加图片或文件' : '添加图片'}
              title={
                desktopAvailable
                  ? '添加图片或文件（上限 50 MB），也可粘贴或拖入'
                  : '添加图片，也可粘贴或拖入'
              }
              disabled={sending}
              onClick={() => fileInput.current?.click()}
            >
              <svg
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                aria-hidden="true"
              >
                <path d="M12 5v14M5 12h14" />
              </svg>
            </button>
            <span className="composer-shortcut" aria-hidden="true">
              <kbd>Ctrl</kbd>
              <span>↵</span>
              <span>发送</span>
            </span>
            <button
              type="submit"
              className={`send-button${sending ? ' is-sending' : ''}`}
              aria-label={sending ? '发送中' : '发送消息'}
              aria-busy={sending}
              disabled={sending || hasPendingOrFailedAttachments || !hasContent}
            >
              {sending ? (
                <span className="send-spinner" aria-hidden="true" />
              ) : (
                <svg
                  className="send-arrow"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  aria-hidden="true"
                >
                  <path d="M12 19V5m-6 6 6-6 6 6" />
                </svg>
              )}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
