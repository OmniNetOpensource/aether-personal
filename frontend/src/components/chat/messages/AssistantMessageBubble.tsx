// 本文件是助手消息气泡组件：渲染可折叠的 Markdown 正文与行内演示、底部朗读/复制/收藏/分享/时间栏，以及 aether 从工作区发回的独立图片与可下载文件气泡。

import { Effect, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { useEffect, useRef, useState } from 'react';
import { useAtomValue } from '@effect/atom-react';
import { trackEvent } from '../../../lib/analytics.js';
import type { ChatMessage } from '../../../lib/ChatController.js';
import { chatSessionAtom, chatStateAtom } from '../../../lib/runtime.js';
import { Markdown } from '../../markdown/Markdown.js';
import { ArtifactMessage } from '../../openui/Artifact.js';
import { InteractionMessage } from '../forms/context.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { MessageImages } from '../attachments/MessageImages.js';
import { InlineSpeechPlayer } from './InlineSpeechPlayer.js';
import { MessageTimestamp } from './MessageTimestamp.js';
import { ShareMessageModal } from './ShareMessageModal.js';

// ACTION_ICON_BUTTON_BASE_CLASS 统一助手消息底部 28x28px（触屏 32x32px）幽灵按钮尺寸、线宽与过渡，填充方式按按钮状态互斥指定。
const ACTION_ICON_BUTTON_BASE_CLASS =
  'inline-grid size-7 shrink-0 place-items-center rounded-[6px] border-0 bg-transparent p-0 transition-[background-color,color] duration-[140ms] ease-out first:-ml-1.5 [[data-speech-dock]+&]:-ml-1.5 pointer-coarse:size-8 motion-reduce:transition-none [&_svg]:size-[14px] [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
const ACTION_ICON_BUTTON_CLASS = `${ACTION_ICON_BUTTON_BASE_CLASS} [&_svg]:fill-none`;

// CopyMessageButton 独立维护复制反馈状态，点击时只更新按钮本身而不触发整条 Markdown 正文重渲染。
function CopyMessageButton({ text }: { text: string }) {
  const [feedback, setFeedback] = useState<{
    readonly text: string;
    readonly status: 'copied' | 'failed';
  } | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const copyState = feedback?.text === text ? feedback.status : 'idle';

  // 卸载或正文变化时清除残留反馈计时器，避免回调覆盖已切换的消息状态。
  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    };
  }, [text]);

  // 写入剪贴板成功后展示短暂“已复制”反馈，失败时提示重试，两秒后恢复默认状态。
  async function copyText() {
    try {
      await navigator.clipboard.writeText(text);
      setFeedback({ text, status: 'copied' });
      trackEvent('copy_message');
    } catch {
      setFeedback({ text, status: 'failed' });
    }
    if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => setFeedback(null), 2000);
  }

  const copyToneClass =
    copyState === 'copied'
      ? 'text-ink hover:bg-surface-muted hover:text-ink'
      : copyState === 'failed'
        ? 'text-error hover:bg-surface-muted hover:text-error'
        : 'text-ink-muted hover:bg-surface-muted hover:text-ink';
  const copyLabel =
    copyState === 'copied' ? '已复制' : copyState === 'failed' ? '复制失败，重试' : '复制';

  return (
    <button
      type="button"
      className={`${ACTION_ICON_BUTTON_CLASS} ${copyToneClass}`}
      aria-label={copyLabel}
      title={copyLabel}
      onClick={() => void copyText()}
    >
      {copyState === 'copied' ? (
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M5 12.5 9.5 17 19 7.5" />
        </svg>
      ) : (
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <rect x="9" y="9" width="11" height="11" rx="2" />
          <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
        </svg>
      )}
      <span className="sr-only" aria-live="polite">
        {copyLabel}
      </span>
    </button>
  );
}

// BookmarkMessageButton 独立订阅单条消息的收藏覆盖态并直接驱动 ChatSession 按消息串行写入，避免不同消息共享 Atom 互相中断。
function BookmarkMessageButton({
  messageID,
  initialBookmarked,
}: {
  messageID: string;
  initialBookmarked: boolean;
}) {
  const sessionResult = useAtomValue(chatSessionAtom);
  const override = useAtomValue(chatStateAtom, (state) => state.bookmarkOverrides[messageID]);
  const bookmarked = override ?? initialBookmarked;
  const [failedAction, setFailedAction] = useState<'add' | 'remove' | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    };
  }, [messageID]);

  async function toggleBookmark() {
    if (!AsyncResult.isSuccess(sessionResult)) return;
    const nextBookmarked = !bookmarked;
    setFailedAction(null);
    if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    trackEvent('bookmark_message', { action: nextBookmarked ? 'add' : 'remove' });
    const exit = await Effect.runPromiseExit(
      sessionResult.value.setMessageBookmark(messageID, nextBookmarked, bookmarked),
    );
    if (Exit.isFailure(exit)) {
      setFailedAction(nextBookmarked ? 'add' : 'remove');
      timerRef.current = setTimeout(() => setFailedAction(null), 2000);
    }
  }

  const fillClass = bookmarked ? '[&_svg]:fill-current' : '[&_svg]:fill-none';
  const toneClass =
    failedAction !== null
      ? 'bg-error-soft text-error hover:bg-error-soft hover:text-error'
      : bookmarked
        ? 'text-gold hover:bg-surface-muted hover:text-gold'
        : 'text-ink-muted hover:bg-surface-muted hover:text-ink';
  const label =
    failedAction === 'add'
      ? '收藏失败，重试'
      : failedAction === 'remove'
        ? '取消收藏失败，重试'
        : bookmarked
          ? '取消收藏'
          : '收藏回答';

  return (
    <button
      type="button"
      className={`${ACTION_ICON_BUTTON_BASE_CLASS} ${fillClass} ${toneClass}`}
      aria-label={label}
      aria-pressed={bookmarked}
      title={label}
      onClick={() => void toggleBookmark()}
    >
      <svg viewBox="0 0 24 24" aria-hidden="true">
        <path d="M6.5 4.5h11a1.5 1.5 0 0 1 1.5 1.5v14l-7-4-7 4V6a1.5 1.5 0 0 1 1.5-1.5Z" />
      </svg>
      <span className="sr-only" aria-live="polite">
        {label}
      </span>
    </button>
  );
}

// ShareMessageButton 独立维护分享预览弹窗开关，关闭时不挂载截图卡片与弹窗节点，避免影响消息列表虚拟滚动性能。
function ShareMessageButton({ message }: { message: ChatMessage }) {
  const [open, setOpen] = useState(false);

  return (
    <>
      <button
        type="button"
        className={`${ACTION_ICON_BUTTON_CLASS} text-ink-muted hover:bg-surface-muted hover:text-ink`}
        aria-label="分享为图片"
        title="分享为图片"
        onClick={() => setOpen(true)}
      >
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M12 15V4" />
          <path d="m7.5 8.5 4.5-4.5 4.5 4.5" />
          <path d="M5 14.5v3.5a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3.5" />
        </svg>
      </button>
      {open ? <ShareMessageModal message={message} onClose={() => setOpen(false)} /> : null}
    </>
  );
}

// AssistantMessageBubble 把折叠按钮与底部操作栏放在引用正文之外，Markdown 标成可引用正文，确保引用位置只计算原文；文件与图片附件独立渲染。
export function AssistantMessageBubble({
  message,
  joinedWithPrevious,
  endsGroup: _endsGroup,
  expanded,
  onExpandedChange,
  enableSpeech = false,
  stickyFooter = false,
}: {
  message: ChatMessage;
  joinedWithPrevious: boolean;
  endsGroup: boolean;
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
  enableSpeech?: boolean;
  stickyFooter?: boolean;
}) {
  const attachments = message.parts.filter((part) => part.type === 'image' || part.type === 'file');
  const hasText = message.text.trim() !== '';
  const isStreaming = message.isStreaming === true;
  const hasActiveQuestion = message.questions?.some((item) => item.status === 'active') === true;
  // 连续图片只保留画面本身，纯文件沿用原有卡片。独立附件的时间仍放在下方。
  const images =
    attachments.length > 0 && attachments.every((part) => part.type === 'image')
      ? attachments
      : null;
  const isPureFile =
    !message.text && attachments.length > 0 && attachments.every((part) => part.type === 'file');
  const isStandalone = (!message.text && images !== null) || isPureFile;
  const containerClass = isPureFile
    ? 'rounded-[14px] border border-bubble-border bg-surface p-[6px] shadow-card max-[699px]:p-[5px]'
    : isStandalone
      ? 'w-fit rounded-lg'
      : 'bg-transparent px-0.5 py-0.5';

  return (
    <div className={`flex flex-row ${joinedWithPrevious ? 'mt-2' : 'mt-4'}`}>
      <article
        className="flex w-full min-w-0 max-w-full flex-col items-stretch"
        aria-label="aether"
      >
        <div
          data-chat-bubble
          className={`min-w-0 max-w-full data-[quote-target]:rounded-sm data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4 ${containerClass}`}
        >
          <CollapsibleMessage
            variant="assistant"
            expanded={expanded}
            disableCollapse={isStreaming || message.formStatus === 'pending' || hasActiveQuestion}
            stickyFooter={stickyFooter}
            onExpandedChange={onExpandedChange}
            footerActions={
              hasText && !isStreaming ? (
                <>
                  {enableSpeech ? <InlineSpeechPlayer messageID={message.id} /> : null}
                  <CopyMessageButton text={message.text} />
                  <BookmarkMessageButton
                    messageID={message.id}
                    initialBookmarked={message.bookmarked === true}
                  />
                  <ShareMessageButton message={message} />
                </>
              ) : undefined
            }
            footerMeta={
              !isStandalone && !isStreaming ? (
                <MessageTimestamp createdAt={message.createdAt} />
              ) : undefined
            }
          >
            {message.text ? (
              <div
                data-quote-body
                data-quote-text
                data-message-id={message.id}
                className="font-sans text-[16px] leading-[26px] font-normal text-ink [overflow-wrap:anywhere] data-[quote-target]:rounded-sm data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4"
              >
                <InteractionMessage value={message}>
                  <ArtifactMessage value={{ expanded, onExpandedChange }}>
                    <Markdown text={message.text} mode={isStreaming ? 'streaming' : 'message'} />
                  </ArtifactMessage>
                </InteractionMessage>
              </div>
            ) : null}
            {images ? (
              <div className={message.text ? 'my-1.5' : undefined}>
                <MessageImages parts={images} sender="assistant" />
              </div>
            ) : (
              attachments.map((part, index) =>
                part.type === 'image' ? (
                  <div className="my-1.5 flex" key={index}>
                    <ImagePreview image={part.image} layout="mixed" />
                  </div>
                ) : (
                  <div
                    className={
                      isPureFile
                        ? `${index > 0 ? 'mt-[4px]' : 'my-0'} [&>:is(a,div)]:border-transparent [&>:is(a,div)]:bg-transparent [&>:is(a,div)]:px-[10px] [&>:is(a,div)]:py-[6px] [&>:is(a,div):hover]:border-transparent [&>:is(a,div):hover]:bg-file-surface`
                        : 'my-[6px]'
                    }
                    key={index}
                  >
                    <FileAttachmentCard file={part.file} />
                  </div>
                ),
              )
            )}
          </CollapsibleMessage>
        </div>
        {isStandalone && !isStreaming ? (
          <div className="mt-1.5 flex justify-start pl-0.5">
            <MessageTimestamp createdAt={message.createdAt} />
          </div>
        ) : null}
      </article>
    </div>
  );
}
