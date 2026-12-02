// 本文件组合上方独立附件托盘、正文与引用编辑器和发送工具栏：支持先占位后校验的并发上传队列与可靠发送。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { RefObject } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError } from '../../../lib/errors.js';
import { formatFileSize } from '../../../lib/messageAttachments.js';
import type {
  ComposerAttachment,
  MessagePart,
  MessageQuote,
} from '../../../lib/messageAttachments.js';
import {
  addAttachmentsAtom,
  chatStateAtom,
  clearAttachmentsAtom,
  composerAttachmentsAtom,
  removeAttachmentAtom,
  retryAttachmentAtom,
  sendMessageAtom,
} from '../../../lib/runtime.js';
import { FileTypeBadge } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { RichMessageInput } from './RichMessageInput.js';
import type { RichMessageInputHandle } from './RichMessageInput.js';

// MessageComposerHandle 供消息列表把选区引用插入当前光标处。
export interface MessageComposerHandle {
  insertQuote: (quote: MessageQuote) => void;
}

// AttachmentTrayCard 渲染上方单排托盘中的单张附件卡片，覆盖上传中、failed 图层重试与就绪三态。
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

// MessageComposer 管理上方独立附件托盘与下方文字/引用草稿，通过 Effect Atom 驱动并发上传与可靠发送。
export function MessageComposer({
  composerRef,
}: {
  composerRef: RefObject<MessageComposerHandle | null>;
}) {
  const email = useAtomValue(chatStateAtom, (state) => state.email);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const connected = useAtomValue(chatStateAtom, (state) => state.connected);
  const desktopAvailable = useAtomValue(chatStateAtom, (state) => state.desktopAvailable);
  const attachments = useAtomValue(composerAttachmentsAtom);

  const addAttachments = useAtomSet(addAttachmentsAtom);
  const retryAttachment = useAtomSet(retryAttachmentAtom);
  const removeAttachment = useAtomSet(removeAttachmentAtom);
  const clearAttachments = useAtomSet(clearAttachmentsAtom);
  const sendMessage = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });

  const draftKey = `aether_draft:${email}`;
  const [parts, setParts] = useState<readonly MessagePart[]>(() => {
    try {
      const text = sessionStorage.getItem(draftKey);
      return text ? [{ type: 'text', text }] : [];
    } catch {
      return [];
    }
  });
  const initialParts = useRef(parts);
  const [error, setError] = useState('');
  const input = useRef<RichMessageInputHandle | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const trayRef = useRef<HTMLDivElement>(null);
  const prevAttachmentCount = useRef(attachments.length);
  const composerPadding = useRef<HTMLDivElement>(null);
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  // 同一份草稿重发时沿用同一个消息 ID：上次其实已保存、只是确认没送达时，服务器按 ID 去重，不会存成两条。
  const clientMessageID = useRef(crypto.randomUUID());

  useEffect(() => {
    composerRef.current = {
      insertQuote: (quote) => input.current?.insert([{ type: 'quote', quote }]),
    };
    return () => {
      composerRef.current = null;
    };
  }, [composerRef]);

  useEffect(() => {
    const text = parts.flatMap((part) => (part.type === 'text' ? [part.text] : [])).join('');
    try {
      if (text) sessionStorage.setItem(draftKey, text);
      else sessionStorage.removeItem(draftKey);
    } catch {
      /* 禁用存储时草稿仍保留在内存。 */
    }
  }, [parts, draftKey]);

  // 登录会话变更时清空上一会话残留的在途上传与预览 URL。
  const prevToken = useRef(token);
  useEffect(() => {
    if (prevToken.current !== token) {
      prevToken.current = token;
      clearAttachments();
    }
  }, [token, clearAttachments]);

  // 追加新附件后将单排托盘滚到最右侧，让新插入的占位卡片立即可见。
  useLayoutEffect(() => {
    if (attachments.length > prevAttachmentCount.current && trayRef.current) {
      trayRef.current.scrollLeft = trayRef.current.scrollWidth;
    }
    prevAttachmentCount.current = attachments.length;
  }, [attachments.length]);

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

  const hasPendingOrFailedAttachments = attachments.some((item) => item.status !== 'ready');
  const hasContent =
    attachments.length > 0 || parts.some((part) => part.type !== 'text' || part.text.trim());

  // send 在提交边界检查总长度与附件就绪状态，等服务器保存后才清空正文与托盘，失败时保留内容并显示错误。
  const send = async () => {
    if (sendingRef.current || hasPendingOrFailedAttachments || !hasContent) return;
    if (parts.filter((part) => part.type === 'quote').length > 20) {
      setError('每条消息最多添加 20 段引用');
      return;
    }
    const text = parts
      .flatMap((part) =>
        part.type === 'text' ? [part.text] : part.type === 'quote' ? [part.quote.text] : [],
      )
      .join('');
    if (Array.from(text).length > 64000) {
      setError('正文和引用合计不能超过 64,000 个字符');
      return;
    }
    const readyAttachmentParts: MessagePart[] = [];
    for (const item of attachments) {
      if (item.status !== 'ready') return;
      readyAttachmentParts.push(item.part);
    }
    const outgoingParts: MessagePart[] = [...readyAttachmentParts, ...parts];

    sendingRef.current = true;
    setSending(true);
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
        input.current?.clear();
        setParts([]);
        clearAttachments();
        clientMessageID.current = crypto.randomUUID();
      }
    } finally {
      sendingRef.current = false;
      setSending(false);
    }
  };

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
      <form
        className={`composer${sending ? ' is-sending' : ''}`}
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
        {attachments.length > 0 && (
          <div className="composer-attachments" ref={trayRef} aria-label="待发送附件">
            {attachments.map((item) => (
              <AttachmentTrayCard
                key={item.id}
                item={item}
                disabled={sending}
                onRetry={handleRetryAttachment}
                onRemove={handleRemoveAttachment}
              />
            ))}
          </div>
        )}
        <RichMessageInput
          inputRef={input}
          initialParts={initialParts.current}
          onChange={(value) => {
            setParts(value);
            setError('');
            clientMessageID.current = crypto.randomUUID();
          }}
          onFiles={addFiles}
          onSubmit={() => void send()}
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
  );
}
