// 本文件组合上方统一附件与引用托盘、自增高纯文本输入区和发送工具栏：支持并发上传队列、长粘贴文本转 .md 附件、批注引用编辑、底部实时语音听写与可靠发送。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { RefObject } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { AuthError, HttpApiError, formatCauseError } from '../../../lib/errors.js';
import {
  formatDictationError,
  maxDictationDurationMs,
  startLiveDictation,
} from '../../../lib/liveDictation.js';
import type { LiveDictationController } from '../../../lib/liveDictation.js';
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
  stopMessageSpeechAtom,
  transcribeAudioAtom,
} from '../../../lib/runtime.js';
import { requestDefaultPushPermission } from '../../../lib/push.js';
import { FileTypeBadge } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { QuoteCommentPopover } from '../messages/QuoteSelection.js';
import { CredentialRequestDrawer } from './CredentialRequestDrawer.js';
import { FormRequestDrawer } from './FormRequestDrawer.js';

const maxQuotesPerMessage = 20;
const maxMessageCharacters = 64000;
const mainTextareaMaxHeight = 240;
const pasteToMarkdownMaxChars = 4000;
const pasteToMarkdownMaxLines = 100;
const dictationWaveBarCount = 36;
const initialDictationLevels: readonly number[] = Array.from(
  { length: dictationWaveBarCount },
  () => 0,
);

type DictationStatus = 'idle' | 'requesting' | 'listening' | 'finishing';

interface DictationSpan {
  prefix: string;
  committed: string;
  suffix: string;
  userEdited: boolean;
  nextSeq: number;
  nextFlushSeq: number;
  readonly results: Map<number, string>;
}

// formatDictationClock 将听写秒数格式化为 m:ss，配合 tabular-nums 防止计时宽度跳动。
function formatDictationClock(seconds: number): string {
  const safe = Math.max(0, Math.floor(seconds));
  const mins = Math.floor(safe / 60);
  const secs = String(safe % 60).padStart(2, '0');
  return `${mins}:${secs}`;
}

// joinDictationSegment 将新识别出的分句平滑拼到已有文本后：仅在前后均为 ASCII 词字符时补单空格，避免中文间出现多余空格或英文单词粘连。
function joinDictationSegment(existing: string, addition: string): string {
  const trimmed = addition.trim();
  if (!trimmed) return existing;
  if (!existing) return trimmed;
  const lastChar = existing[existing.length - 1] ?? '';
  const firstChar = trimmed[0] ?? '';
  if (/[A-Za-z0-9]/.test(lastChar) && /[A-Za-z0-9]/.test(firstChar)) {
    return `${existing} ${trimmed}`;
  }
  return existing + trimmed;
}

// isFatalDictationCause 判断转写失败是否属于登录失效或后端未配置凭证，命中时应立即中止本次听写。
function isFatalDictationCause(cause: Cause.Cause<unknown>): boolean {
  const failure = Cause.findErrorOption(cause);
  if (Option.isNone(failure)) return false;
  if (failure.value instanceof AuthError) return true;
  return failure.value instanceof HttpApiError && failure.value.status === 503;
}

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
  const isFailed = item.status === 'failed';
  const isUploading = item.status === 'uploading';

  return (
    <div
      className={`grid grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)] h-12 border rounded-[10px] overflow-hidden shrink-0 select-none [&_button:focus-visible]:outline-2 [&_button:focus-visible]:outline-forest-border [&_button:focus-visible]:-outline-offset-2 ${
        isImage ? 'w-12 bg-surface' : 'min-w-[132px] max-w-[196px] bg-file-surface'
      } ${isFailed ? 'border-error' : 'border-line'}`}
    >
      {isImage ? (
        <div className="col-start-1 row-start-1 size-full [&_button]:size-full [&_button]:rounded-none [&_img]:size-full [&_img]:object-cover">
          {item.status === 'ready' ? (
            <ImagePreview
              image={
                item.previewUrl ? { ...item.part.image, url: item.previewUrl } : item.part.image
              }
            />
          ) : (
            <img className="block size-full object-cover" src={item.previewUrl} alt={item.name} />
          )}
        </div>
      ) : (
        <div
          className={`col-start-1 row-start-1 flex items-center gap-[7px] pl-1.5 pr-[26px] min-w-0${
            isFailed ? ' opacity-16' : ''
          }`}
        >
          <FileTypeBadge
            name={item.name}
            mimeType={item.status === 'ready' ? item.part.file.mime_type : item.file.type}
            uploading={isUploading}
          />
          <span
            className={`flex flex-col flex-1 min-w-0 overflow-hidden gap-[1px]${
              isUploading ? ' opacity-72' : ''
            }`}
            title={`${item.name} (${formatFileSize(item.size)})`}
          >
            <span className="text-[14px] font-medium leading-[1.25] text-ink truncate">
              {item.name}
            </span>
            <span className="text-[12px] leading-[1.2] text-ink-muted truncate">
              {formatFileSize(item.size)}
            </span>
          </span>
        </div>
      )}

      {isImage && isUploading && (
        <div
          className="col-start-1 row-start-1 z-[1] grid place-items-center bg-tray-scrim"
          role="status"
          aria-label={`${item.name} 上传中`}
        >
          <span
            className="size-4 rounded-full border-2 border-on-scrim/32 border-t-on-scrim animate-spin [animation-duration:750ms] motion-reduce:animate-none"
            aria-hidden="true"
          />
        </div>
      )}

      {isFailed && (
        <button
          type="button"
          className={`col-start-1 row-start-1 z-[1] flex flex-col justify-center gap-[1px] size-full rounded-none bg-tray-failed-scrim backdrop-blur-[2.5px] text-on-scrim transition-colors duration-120 ease-in-out hover:enabled:bg-tray-failed-scrim-hover motion-reduce:transition-none ${
            isImage
              ? 'items-center text-center pt-2.5 px-[3px] pb-[3px]'
              : 'items-start text-left py-[3px] pl-2 pr-[26px]'
          }`}
          disabled={disabled}
          title={`${item.name}：${item.error}（点击重试）`}
          aria-label={`${item.name} 上传失败：${item.error}，点击重试`}
          onClick={() => onRetry(item.id)}
        >
          {isImage ? (
            <>
              <span className="inline-flex items-center gap-[3px] text-[12.5px] font-semibold leading-[1.2]">
                <svg
                  className="size-3 shrink-0"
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
              <span className="max-w-full text-[11px] leading-[1.2] opacity-92 truncate">失败</span>
            </>
          ) : (
            <>
              <span className="inline-flex items-center gap-[3px] text-[12.5px] font-semibold leading-[1.2]">
                <svg
                  className="size-3 shrink-0"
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
              <span className="max-w-full text-[11px] leading-[1.2] opacity-92 truncate">
                {item.error}
              </span>
            </>
          )}
        </button>
      )}

      <button
        type="button"
        className={`col-start-1 row-start-1 z-[2] grid place-items-center p-0 transition-[background-color,color] duration-120 ease-in-out motion-reduce:transition-none ${
          isImage
            ? 'self-start justify-self-end mt-0.5 mr-0.5 size-[18px] rounded-full bg-tray-close-bg text-on-scrim hover:enabled:bg-tray-close-bg-hover'
            : isFailed
              ? 'self-center justify-self-end mr-[3px] size-[22px] rounded-[6px] bg-transparent text-on-scrim/88 hover:enabled:bg-on-scrim/18 hover:enabled:text-on-scrim'
              : 'self-center justify-self-end mr-[3px] size-[22px] rounded-[6px] bg-transparent text-ink-muted hover:enabled:bg-line hover:enabled:text-ink'
        }`}
        disabled={disabled}
        aria-label={`移除 ${item.name}`}
        title={isUploading ? `取消并移除 ${item.name}` : `移除 ${item.name}`}
        onClick={() => onRemove(item.id)}
      >
        <svg
          className={isImage ? 'size-2.5' : 'size-3'}
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
        >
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
    <div
      className={`grid grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)] h-12 min-w-[156px] max-w-[244px] border rounded-[10px] bg-file-surface overflow-hidden shrink-0 select-none hover:border-forest-border [&_button:focus-visible]:outline-2 [&_button:focus-visible]:outline-forest-border [&_button:focus-visible]:-outline-offset-2 ${
        editing ? 'border-forest-border shadow-focus-ring' : 'border-line-strong'
      }`}
    >
      <button
        type="button"
        className="col-start-1 row-start-1 flex items-center gap-[7px] min-w-0 size-full pl-1.5 pr-[26px] rounded-none bg-transparent text-inherit text-left"
        disabled={disabled}
        title={tooltip}
        aria-label={comment ? `编辑引用批注：${comment}` : `为引用补充批注：${draft.quote.text}`}
        onClick={(event) => onEdit(draft, event.currentTarget.parentElement ?? event.currentTarget)}
      >
        <span
          className="grid place-items-center size-[34px] rounded-sm shrink-0 bg-ft-default-bg text-ft-default-fg"
          aria-hidden="true"
        >
          <svg className="size-[15px]" viewBox="0 0 24 24" fill="currentColor">
            <path d="M10 5H3v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Zm11 0h-7v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Z" />
          </svg>
        </span>
        <span className="flex flex-col flex-1 min-w-0 overflow-hidden gap-[1px]">
          <span className="text-[14px] font-medium leading-[1.25] text-ink truncate">
            {primary}
          </span>
          <span className="text-[12px] leading-[1.2] text-ink-muted truncate">{secondary}</span>
        </span>
      </button>
      <button
        type="button"
        className="col-start-1 row-start-1 z-[2] self-center justify-self-end mr-[3px] grid place-items-center size-[22px] p-0 rounded-[6px] bg-transparent text-ink-muted transition-[background-color,color] duration-120 ease-in-out hover:enabled:bg-line hover:enabled:text-ink motion-reduce:transition-none"
        disabled={disabled}
        aria-label="移除引用"
        title="移除引用"
        onClick={() => onRemove(draft.id)}
      >
        <svg className="size-3" viewBox="0 0 16 16" fill="none" aria-hidden="true">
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
  const sandboxAvailable = useAtomValue(chatStateAtom, (state) => state.sandboxAvailable);
  const currentStatus = useAtomValue(chatStateAtom, (state) => state.currentStatus);
  const pendingCredentialRequest = useAtomValue(
    chatStateAtom,
    (state) => state.pendingCredentialRequest,
  );
  const pendingFormRequest = useAtomValue(chatStateAtom, (state) => state.pendingFormRequest);
  const attachments = useAtomValue(composerAttachmentsAtom);

  const addAttachments = useAtomSet(addAttachmentsAtom);
  const retryAttachment = useAtomSet(retryAttachmentAtom);
  const removeAttachment = useAtomSet(removeAttachmentAtom);
  const clearAttachments = useAtomSet(clearAttachmentsAtom);
  const sendMessage = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });
  const completeDefaultPush = useAtomSet(completeDefaultPushAtom);
  const stopMessageSpeech = useAtomSet(stopMessageSpeechAtom);
  const transcribeAudio = useAtomSet(transcribeAudioAtom, { mode: 'promiseExit' });

  const draftKey = `aether_draft:${username}`;
  const [text, setText] = useState(() => {
    try {
      return sessionStorage.getItem(draftKey) ?? '';
    } catch {
      return '';
    }
  });
  const textRef = useRef(text);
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

  // 实时语音听写状态：上方输入框始终保持可见，听写仅在底部工具栏展示胶囊并按分句序号写入光标区间。
  const [dictationStatus, setDictationStatus] = useState<DictationStatus>('idle');
  const dictationStatusRef = useRef<DictationStatus>('idle');
  const [dictationSeconds, setDictationSeconds] = useState(0);
  const [dictationLevels, setDictationLevels] = useState<readonly number[]>(initialDictationLevels);
  const dictationGenRef = useRef(0);
  const dictationCaptureRef = useRef<LiveDictationController | null>(null);
  const dictationAbortRef = useRef<AbortController | null>(null);
  const dictationTimerRef = useRef<number | null>(null);
  const dictationInFlightRef = useRef(0);
  const dictationSpanRef = useRef<DictationSpan>({
    prefix: '',
    committed: '',
    suffix: '',
    userEdited: false,
    nextSeq: 0,
    nextFlushSeq: 0,
    results: new Map(),
  });

  const setDictationMode = (next: DictationStatus) => {
    dictationStatusRef.current = next;
    setDictationStatus(next);
  };

  const clearDictationTimer = () => {
    if (dictationTimerRef.current !== null) {
      window.clearInterval(dictationTimerRef.current);
      dictationTimerRef.current = null;
    }
  };

  useEffect(() => {
    textRef.current = text;
  }, [text]);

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
        textareaRef.current?.focus({ preventScroll: true });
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

  // teardownDictationHardware 立即释放麦克风轨道、中止未完成的授权申请并清除计时器。
  const teardownDictationHardware = () => {
    clearDictationTimer();
    dictationAbortRef.current?.abort();
    dictationAbortRef.current = null;
    dictationCaptureRef.current?.cancel();
    dictationCaptureRef.current = null;
    dictationInFlightRef.current = 0;
  };

  // flushOrderedDictation 按分句序号顺序将已返回的转写文本合并进上方输入框，防止并发返回导致语序错乱。
  const flushOrderedDictation = () => {
    const span = dictationSpanRef.current;
    let changed = false;
    while (span.results.has(span.nextFlushSeq)) {
      const piece = span.results.get(span.nextFlushSeq) ?? '';
      span.results.delete(span.nextFlushSeq);
      span.nextFlushSeq += 1;
      const merged = joinDictationSegment(span.committed, piece);
      if (merged !== span.committed) {
        span.committed = merged;
        changed = true;
      }
    }
    if (!changed) return;
    const combinedPrefix = joinDictationSegment(span.prefix, span.committed);
    const nextText = combinedPrefix + span.suffix;
    textRef.current = nextText;
    setText(nextText);
    clientMessageID.current = crypto.randomUUID();
    requestAnimationFrame(() => {
      const textarea = textareaRef.current;
      if (textarea && span.suffix === '') {
        textarea.scrollTop = textarea.scrollHeight;
      }
    });
  };

  // dispatchDictationChunk 将单段 16kHz WAV 发往后端识别；完成时按序上屏，遇 401/503 立即中止听写并保留已识别文本。
  const dispatchDictationChunk = (wav: Uint8Array, sessionGen: number, activeToken: string) => {
    const span = dictationSpanRef.current;
    const seq = span.nextSeq;
    span.nextSeq += 1;
    dictationInFlightRef.current += 1;

    void transcribeAudio({ token: activeToken, wav })
      .then((exit) => {
        if (sessionGen !== dictationGenRef.current) return;
        if (Exit.isSuccess(exit)) {
          span.results.set(seq, exit.value.text);
          flushOrderedDictation();
          return;
        }
        span.results.set(seq, '');
        flushOrderedDictation();
        const message = formatCauseError(exit.cause, '语音识别失败，请稍后重试');
        setError(message);
        if (isFatalDictationCause(exit.cause)) {
          dictationGenRef.current += 1;
          teardownDictationHardware();
          setDictationMode('idle');
          setDictationLevels(initialDictationLevels);
          setDictationSeconds(0);
        }
      })
      .finally(() => {
        if (sessionGen !== dictationGenRef.current) return;
        dictationInFlightRef.current = Math.max(0, dictationInFlightRef.current - 1);
        if (dictationStatusRef.current === 'finishing' && dictationInFlightRef.current === 0) {
          setDictationMode('idle');
          setDictationLevels(initialDictationLevels);
          setDictationSeconds(0);
          textareaRef.current?.focus({ preventScroll: true });
        }
      });
  };

  // finishDictation 结束采集并冲刷缓冲区尾音，等全部在途分句写回输入框后切回待机态并聚焦输入框。
  const finishDictation = () => {
    if (dictationStatusRef.current !== 'listening') return;
    const sessionGen = dictationGenRef.current;
    clearDictationTimer();
    const trailing = dictationCaptureRef.current?.finish() ?? null;
    dictationCaptureRef.current = null;
    if (trailing && token) {
      dispatchDictationChunk(trailing, sessionGen, token);
    }
    if (dictationInFlightRef.current > 0) {
      setDictationMode('finishing');
    } else {
      setDictationMode('idle');
      setDictationLevels(initialDictationLevels);
      setDictationSeconds(0);
      textareaRef.current?.focus({ preventScroll: true });
    }
  };

  // cancelDictation 立即中止采集与在途识别；若期间用户未手动编辑输入框，则精确撤回本次听写写入的文字。
  const cancelDictation = () => {
    if (dictationStatusRef.current === 'idle') return;
    dictationGenRef.current += 1;
    teardownDictationHardware();
    const span = dictationSpanRef.current;
    if (!span.userEdited) {
      const restored = span.prefix + span.suffix;
      textRef.current = restored;
      setText(restored);
      clientMessageID.current = crypto.randomUUID();
    }
    setDictationMode('idle');
    setDictationLevels(initialDictationLevels);
    setDictationSeconds(0);
    setError('');
    textareaRef.current?.focus({ preventScroll: true });
  };

  // startDictation 停掉全局朗读、记录当前光标区间并打开麦克风，实时将 VAD 分句转写写入上方输入框。
  const startDictation = async () => {
    if (sendingRef.current || dictationStatusRef.current !== 'idle' || !token) return;
    if (!connected) {
      setError('当前处于离线状态，恢复网络后才能使用语音输入');
      return;
    }

    stopMessageSpeech(undefined);
    setError('');

    const currentText = textRef.current;
    const textarea = textareaRef.current;
    const start =
      textarea && document.activeElement === textarea
        ? (textarea.selectionStart ?? currentText.length)
        : currentText.length;
    const end =
      textarea && document.activeElement === textarea
        ? (textarea.selectionEnd ?? start)
        : currentText.length;

    dictationSpanRef.current = {
      prefix: currentText.slice(0, start),
      committed: '',
      suffix: currentText.slice(end),
      userEdited: false,
      nextSeq: 0,
      nextFlushSeq: 0,
      results: new Map(),
    };

    const sessionGen = dictationGenRef.current + 1;
    dictationGenRef.current = sessionGen;
    dictationInFlightRef.current = 0;
    const abortController = new AbortController();
    dictationAbortRef.current = abortController;
    setDictationLevels(initialDictationLevels);
    setDictationSeconds(0);
    setDictationMode('requesting');

    try {
      const capture = await startLiveDictation(
        {
          onLevel: (level) => {
            if (sessionGen !== dictationGenRef.current) return;
            setDictationLevels((prev) => [...prev.slice(1), level]);
          },
          onUtterance: (wav) => {
            if (sessionGen !== dictationGenRef.current) return;
            dispatchDictationChunk(wav, sessionGen, token);
          },
          onInterrupted: () => {
            if (sessionGen !== dictationGenRef.current) return;
            clearDictationTimer();
            dictationCaptureRef.current = null;
            setError('麦克风录音已中断，已保留之前识别的文字');
            if (dictationInFlightRef.current > 0) {
              setDictationMode('finishing');
            } else {
              setDictationMode('idle');
              setDictationLevels(initialDictationLevels);
              setDictationSeconds(0);
            }
          },
        },
        abortController.signal,
      );

      if (sessionGen !== dictationGenRef.current) {
        capture.cancel();
        return;
      }
      dictationAbortRef.current = null;
      dictationCaptureRef.current = capture;
      setDictationMode('listening');

      const startedAt = Date.now();
      dictationTimerRef.current = window.setInterval(() => {
        if (sessionGen !== dictationGenRef.current) return;
        const elapsedMs = Date.now() - startedAt;
        setDictationSeconds(Math.floor(elapsedMs / 1000));
        if (elapsedMs >= maxDictationDurationMs) {
          finishDictation();
        }
      }, 250);
    } catch (err) {
      if (sessionGen !== dictationGenRef.current) return;
      dictationAbortRef.current = null;
      setDictationMode('idle');
      setDictationLevels(initialDictationLevels);
      setDictationSeconds(0);
      if (err instanceof DOMException && err.name === 'AbortError') return;
      setError(formatDictationError(err));
    }
  };

  const dictationActionsRef = useRef({ finish: finishDictation, cancel: cancelDictation });
  useEffect(() => {
    dictationActionsRef.current = { finish: finishDictation, cancel: cancelDictation };
  });

  // 听写中按 Esc 取消、页面切后台自动收尾冲刷，防止移动端锁屏或切出后残留麦克风占用。
  useEffect(() => {
    if (dictationStatus !== 'requesting' && dictationStatus !== 'listening') return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        dictationActionsRef.current.cancel();
      }
    };
    const onVisibilityChange = () => {
      if (!document.hidden) return;
      if (dictationStatusRef.current === 'listening') {
        dictationActionsRef.current.finish();
      } else if (dictationStatusRef.current === 'requesting') {
        dictationActionsRef.current.cancel();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [dictationStatus]);

  // 组件卸载时彻底释放麦克风轨道与定时器，避免离开页面后浏览器仍显示录音状态。
  useEffect(() => {
    return () => {
      dictationGenRef.current += 1;
      teardownDictationHardware();
    };
  }, []);

  // 登录会话变更时清空上一会话残留的在途上传、预览 URL、内存引用草稿与在途语音听写。
  const prevToken = useRef(token);
  useEffect(() => {
    if (prevToken.current !== token) {
      prevToken.current = token;
      dictationGenRef.current += 1;
      teardownDictationHardware();
      setDictationMode('idle');
      setDictationLevels(initialDictationLevels);
      setDictationSeconds(0);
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
    addAttachments({ token, files, workspaceEnabled: sandboxAvailable });
  };

  const handleRetryAttachment = (id: string) => {
    if (sendingRef.current || !token) return;
    retryAttachment({ id, token, workspaceEnabled: sandboxAvailable });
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
    textareaRef.current?.focus({ preventScroll: true });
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
    if (
      sendingRef.current ||
      dictationStatusRef.current !== 'idle' ||
      hasPendingOrFailedAttachments ||
      !hasContent
    ) {
      return;
    }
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

  const showCredentialDrawer = Boolean(pendingCredentialRequest && token);
  const showFormDrawer = Boolean(pendingFormRequest && token);
  const hasInteractiveDrawer = showCredentialDrawer || showFormDrawer;
  const showStatusTab = connected && currentStatus !== '';
  const topDrawerCount = (showCredentialDrawer ? 1 : 0) + (showFormDrawer ? 1 : 0);
  const hasTopDrawer = hasInteractiveDrawer || showStatusTab;

  const statusTabStackClass =
    topDrawerCount === 1
      ? 'z-0 max-w-[calc(100%-60px)] ml-[30px] -mb-3 pt-[5px] px-[13px] pb-[17px] rounded-t-md bg-surface-muted max-[699px]:max-w-[calc(100%-48px)] max-[699px]:ml-6'
      : topDrawerCount >= 2
        ? 'z-0 max-w-[calc(100%-84px)] ml-[42px] -mb-3 pt-[5px] px-3 pb-[17px] rounded-t-md bg-surface-muted max-[699px]:max-w-[calc(100%-68px)] max-[699px]:ml-[34px]'
        : 'z-[1] max-w-[calc(100%-36px)] ml-[18px] pt-[7px] px-3.5 pb-5 rounded-t-[14px] bg-drawer-surface max-[699px]:max-w-[calc(100%-28px)] max-[699px]:ml-3.5 max-[699px]:pt-1.5 max-[699px]:px-3 max-[699px]:pb-[19px]';

  return (
    <div
      className="absolute inset-x-0 bottom-0 z-[3] mx-auto w-full max-w-[800px] bg-transparent pointer-events-none pt-2.5 px-6 pb-composer-safe max-[699px]:px-[14px] max-[699px]:pb-composer-safe-sm" // enter-guard-allow: 输入框底部悬浮于消息列表上方
      ref={composerPadding}
    >
      {!connected && (
        <p
          className="flex items-center gap-2 mb-2 px-3 py-2 rounded-md border border-forest-border bg-forest-hover text-on-forest text-sm leading-5 before:content-[''] before:size-[7px] before:shrink-0 before:rounded-full before:bg-gold before:animate-status-pulse motion-reduce:before:animate-none"
          role="status"
        >
          {typeof navigator !== 'undefined' && !navigator.onLine
            ? '当前处于离线状态，可先编辑草稿，恢复网络后自动连接'
            : '连接已中断，正在重新连接…'}
        </p>
      )}
      {error && (
        <p
          className="mb-2 px-3 py-2.5 rounded-md bg-error-soft text-error text-sm leading-5 pointer-events-auto"
          role="alert"
        >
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
      <div className="flex flex-col items-stretch pointer-events-none">
        {showStatusTab && (
          <div
            className={`relative self-start inline-flex items-center gap-2 border border-b-0 border-bubble-border shadow-drawer pointer-events-auto animate-status-tab motion-reduce:animate-none ${statusTabStackClass}`}
            role="status"
            aria-live="polite"
          >
            <span className="inline-flex flex-row items-center gap-1 shrink-0" aria-hidden="true">
              <span className="size-[5px] rounded-full bg-ink-muted animate-thinking-dot motion-reduce:animate-none" />
              <span className="size-[5px] rounded-full bg-ink-muted animate-thinking-dot [animation-delay:180ms] motion-reduce:animate-none" />
              <span className="size-[5px] rounded-full bg-ink-muted animate-thinking-dot [animation-delay:360ms] motion-reduce:animate-none" />
            </span>
            <span
              key={currentStatus}
              className="min-w-0 truncate font-sans text-[14.5px] font-medium leading-[20px] tracking-[0.01em] text-ink-secondary animate-status-text motion-reduce:animate-none"
            >
              {currentStatus}
            </span>
          </div>
        )}
        {showCredentialDrawer && pendingCredentialRequest && token && (
          <CredentialRequestDrawer
            key={pendingCredentialRequest.id}
            token={token}
            request={pendingCredentialRequest}
          />
        )}
        {showFormDrawer && pendingFormRequest && token && (
          <div className={showCredentialDrawer ? 'relative z-[1] -mt-3.5' : undefined}>
            <FormRequestDrawer
              key={pendingFormRequest.id}
              token={token}
              request={pendingFormRequest}
            />
          </div>
        )}
        <form
          className={`flex flex-col items-stretch gap-2 p-2.5 bg-surface border rounded-[26px] pointer-events-auto transition-[box-shadow,border-color] duration-160 ease-out focus-within:border-forest-border focus-within:shadow-composer-focus motion-reduce:transition-none ${
            dictationStatus === 'listening'
              ? 'border-forest-border shadow-composer-focus'
              : 'border-line-strong shadow-composer'
          }${hasTopDrawer ? ' relative z-[2] -mt-3.5' : ''}`}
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
            accept={sandboxAvailable ? undefined : 'image/png,image/jpeg,image/gif,image/webp'}
            hidden
            aria-label={sandboxAvailable ? '选择图片或文件' : '选择图片'}
            onChange={(event) => {
              addFiles(Array.from(event.currentTarget.files ?? []));
              event.currentTarget.value = '';
            }}
          />
          {trayItems.length > 0 && (
            <div
              className="flex flex-nowrap items-center gap-2 pt-0.5 px-0.5 pb-2 border-b border-line overflow-x-auto overflow-y-hidden overscroll-x-contain scrollbar-thin-line"
              ref={trayRef}
              aria-label="待发送附件与引用"
            >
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
            className={`relative block w-full min-w-0 min-h-9 max-h-[240px] border-0 outline-none focus-visible:outline-0 resize-none overflow-y-auto whitespace-pre-wrap [overflow-wrap:anywhere] font-sans text-[16px] leading-[26px] text-ink pt-0.5 px-1.5 pb-1 bg-transparent placeholder:text-ink-muted scrollbar-thin-line transition-opacity duration-150 ease-out motion-reduce:transition-none${
              sending ? ' opacity-45' : ''
            }`}
            rows={1}
            value={text}
            aria-label="消息"
            enterKeyHint="enter"
            aria-keyshortcuts="Control+Enter"
            disabled={sending}
            onChange={(event) => {
              const nextValue = event.currentTarget.value;
              setText(nextValue);
              setError('');
              clientMessageID.current = crypto.randomUUID();
              if (dictationStatusRef.current !== 'idle') {
                // 听写中途手动改字时把当前文本固化为新前缀，后续语音无缝续写，不覆盖手改内容。
                const span = dictationSpanRef.current;
                span.prefix = nextValue;
                span.committed = '';
                span.suffix = '';
                span.userEdited = true;
              }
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
                if (dictationStatusRef.current === 'idle') {
                  void send();
                }
              }
            }}
            onPaste={(event) => {
              const files = Array.from(event.clipboardData?.files ?? []);
              if (files.length) {
                event.preventDefault();
                addFiles(files);
                return;
              }
              if (!sandboxAvailable || !token) return;
              const pastedText = event.clipboardData?.getData('text/plain') ?? '';
              if (shouldConvertPastedTextToMarkdown(pastedText)) {
                event.preventDefault();
                addFiles([createPastedMarkdownFile(pastedText)]);
              }
            }}
          />
          <div className="flex items-center gap-2 px-0.5 min-h-8 pointer-coarse:min-h-10">
            {dictationStatus === 'idle' ? (
              <>
                <button
                  type="button"
                  className="grid place-items-center shrink-0 size-8 pointer-coarse:size-10 rounded-full border border-line bg-transparent text-ink-muted transition-colors hover:bg-surface-muted hover:text-ink focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2"
                  aria-label={sandboxAvailable ? '添加图片或文件' : '添加图片'}
                  title={
                    sandboxAvailable
                      ? '添加图片或文件（上限 50 MB），也可粘贴或拖入'
                      : '添加图片，也可粘贴或拖入'
                  }
                  disabled={sending}
                  onClick={() => fileInput.current?.click()}
                >
                  <svg
                    className="size-4"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.6"
                    strokeLinecap="round"
                    aria-hidden="true"
                  >
                    <path d="M12 5v14M5 12h14" />
                  </svg>
                </button>
                <span
                  className="inline-flex items-center gap-1 ms-auto me-1 text-ink-muted text-[12px] leading-4 select-none pointer-coarse:invisible"
                  aria-hidden="true"
                >
                  <kbd className="px-1 border border-line-strong rounded-[4px] font-mono text-[11px]">
                    Ctrl
                  </kbd>
                  <span>↵</span>
                  <span>发送</span>
                </span>
                <button
                  type="button"
                  className="grid place-items-center shrink-0 size-8 pointer-coarse:size-10 rounded-full border border-line bg-transparent text-ink-muted transition-colors hover:bg-surface-muted hover:text-ink focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2 disabled:opacity-45"
                  aria-label="语音输入"
                  title="语音输入（边说边实时转文字）"
                  disabled={sending || !token}
                  onClick={() => void startDictation()}
                >
                  <svg
                    className="size-4"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.6"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                  >
                    <rect x="9" y="3.5" width="6" height="11" rx="3" />
                    <path d="M6 11.5a6 6 0 0 0 12 0M12 17.5v3M9 20.5h6" />
                  </svg>
                </button>
                <button
                  type="submit"
                  className={`group/send flex items-center justify-center shrink-0 size-8 pointer-coarse:size-10 rounded-full shadow-row transition-[background-color,transform] duration-150 ease-out focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2 motion-reduce:transition-none ${
                    sending
                      ? 'bg-primary-action disabled:opacity-100 disabled:cursor-progress'
                      : 'bg-primary-action hover:enabled:bg-primary-action-hover active:enabled:scale-[0.94] disabled:bg-surface-muted disabled:shadow-none disabled:opacity-100'
                  }`}
                  aria-label={sending ? '发送中' : '发送消息'}
                  aria-busy={sending}
                  disabled={sending || hasPendingOrFailedAttachments || !hasContent}
                >
                  {sending ? (
                    <span
                      className="size-4 shrink-0 rounded-full border-2 border-primary-action-fg/28 border-t-primary-action-fg animate-spin [animation-duration:700ms] motion-reduce:animate-none"
                      aria-hidden="true"
                    />
                  ) : (
                    <svg
                      className="block size-4 text-primary-action-fg group-disabled/send:text-ink-muted"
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
              </>
            ) : (
              <>
                <div
                  className="flex flex-1 min-w-0 h-8 pointer-coarse:h-10 items-center gap-2.5 pl-1 pr-2.5 rounded-full bg-surface-muted"
                  role="status"
                  aria-live="polite"
                >
                  {dictationStatus !== 'finishing' ? (
                    <button
                      type="button"
                      className="grid place-items-center shrink-0 size-6 pointer-coarse:size-8 rounded-full bg-transparent text-ink-muted transition-colors hover:bg-line hover:text-ink focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2"
                      aria-label="取消语音输入"
                      title="取消（Esc）"
                      onClick={cancelDictation}
                    >
                      <svg
                        className="size-3.5"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="1.8"
                        strokeLinecap="round"
                        aria-hidden="true"
                      >
                        <path d="M6 6l12 12M18 6 6 18" />
                      </svg>
                    </button>
                  ) : (
                    <span className="w-1.5 shrink-0" aria-hidden="true" />
                  )}
                  <span
                    className={`size-[7px] shrink-0 rounded-full bg-gold ${
                      dictationStatus === 'listening'
                        ? 'animate-status-pulse motion-reduce:animate-none'
                        : 'opacity-70'
                    }`}
                    aria-hidden="true"
                  />
                  {dictationStatus === 'listening' ? (
                    <div
                      className="flex flex-1 min-w-0 h-5 items-center justify-between gap-[2.5px] overflow-hidden max-[699px]:[&>span:nth-child(even)]:hidden"
                      aria-hidden="true"
                    >
                      {dictationLevels.map((level, index) => {
                        const height = Math.max(3, Math.round(3 + level * 16));
                        const isActive = level > 0.08;
                        return (
                          <span
                            key={index}
                            className={`w-[2.5px] rounded-full transition-[height,background-color] duration-100 ease-out motion-reduce:transition-none ${
                              isActive ? 'bg-gold opacity-90' : 'bg-speech-wave-idle opacity-65'
                            }`}
                            style={{ height: `${height}px` }}
                          />
                        );
                      })}
                    </div>
                  ) : (
                    <span className="flex-1 min-w-0 truncate text-[13.5px] leading-5 text-ink-secondary">
                      {dictationStatus === 'requesting' ? '正在打开麦克风…' : '正在整理尾音…'}
                    </span>
                  )}
                  {dictationStatus !== 'requesting' && (
                    <span
                      className={`shrink-0 min-w-[34px] text-right text-[13px] font-medium tabular-nums ${
                        dictationStatus === 'finishing' ? 'text-ink-muted' : 'text-ink'
                      }`}
                    >
                      {formatDictationClock(dictationSeconds)}
                    </span>
                  )}
                </div>
                <button
                  type="button"
                  className="flex items-center justify-center shrink-0 size-8 pointer-coarse:size-10 rounded-full bg-primary-action text-primary-action-fg shadow-row transition-[background-color,transform] duration-150 ease-out hover:enabled:bg-primary-action-hover active:enabled:scale-[0.94] disabled:opacity-75 disabled:cursor-progress focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2 motion-reduce:transition-none"
                  aria-label={dictationStatus === 'listening' ? '完成语音输入' : '语音处理中'}
                  title={dictationStatus === 'listening' ? '完成语音输入' : undefined}
                  aria-busy={dictationStatus !== 'listening'}
                  disabled={dictationStatus !== 'listening'}
                  onClick={finishDictation}
                >
                  {dictationStatus === 'listening' ? (
                    <svg
                      className="size-4"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2.1"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      aria-hidden="true"
                    >
                      <path d="M5 12.5 10 17.5 19 7" />
                    </svg>
                  ) : (
                    <span
                      className="size-4 shrink-0 rounded-full border-2 border-primary-action-fg/28 border-t-primary-action-fg animate-spin [animation-duration:700ms] motion-reduce:animate-none"
                      aria-hidden="true"
                    />
                  )}
                </button>
              </>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}
