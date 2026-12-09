// 本文件是助手消息气泡组件：渲染可折叠的 Markdown 正文、底部朗读与复制操作栏，以及 aether 从工作区发回的独立图片与可下载文件气泡。

import { useEffect, useRef, useState } from 'react';
import { trackEvent } from '../../../lib/analytics.js';
import type { ChatMessage } from '../../../lib/ChatController.js';
import { Markdown } from '../../markdown/Markdown.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { InlineSpeechPlayer } from './InlineSpeechPlayer.js';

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
      ? 'text-accent-text hover:bg-speech-surface hover:text-accent-text'
      : copyState === 'failed'
        ? 'text-error hover:bg-speech-surface hover:text-error'
        : 'text-ink-muted hover:bg-speech-surface hover:text-accent-text';

  return (
    <button
      type="button"
      className={`inline-flex h-[28px] shrink-0 items-center gap-[5px] rounded-full border-0 bg-transparent pr-[10px] pl-[7px] text-[13px] font-medium whitespace-nowrap transition-[background-color,color] duration-[140ms] ease-in-out first:-ml-[7px] [[data-speech-dock]+&]:-ml-[7px] pointer-coarse:min-h-[36px] motion-reduce:transition-none [&_svg]:size-[15px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.9] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round] ${copyToneClass}`}
      aria-label="复制这条消息"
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
      <span aria-live="polite">
        {copyState === 'copied' ? '已复制' : copyState === 'failed' ? '复制失败，重试' : '复制'}
      </span>
    </button>
  );
}

// AssistantMessageBubble 把折叠按钮与底部操作栏放在引用正文之外，Markdown 标成可引用正文，确保引用位置只计算原文；文件与图片附件独立渲染。
export function AssistantMessageBubble({
  message,
  joinedWithPrevious,
  endsGroup,
  expanded,
  onExpandedChange,
  enableSpeech = false,
}: {
  message: ChatMessage;
  joinedWithPrevious: boolean;
  endsGroup: boolean;
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
  enableSpeech?: boolean;
}) {
  const attachments = message.parts.filter((part) => part.type === 'image' || part.type === 'file');
  const hasText = message.text.trim() !== '';
  // 纯图片或纯文件气泡收紧外层留白，避免媒体与文件卡片再被厚气泡框包一层。
  const isPureMedia =
    !message.text && attachments.length > 0 && attachments.every((part) => part.type === 'image');
  const isPureFile =
    !message.text && attachments.length > 0 && attachments.every((part) => part.type === 'file');
  const bubblePaddingClass =
    isPureMedia || isPureFile
      ? 'p-[6px] max-[699px]:p-[5px]'
      : 'px-[18px] py-[11px] max-[699px]:px-[15px] max-[699px]:py-[10px]';
  const bubbleCornerClass = `${joinedWithPrevious ? 'rounded-tl-[7px]' : ''} ${
    endsGroup ? 'rounded-bl-[6px]' : 'rounded-bl-[7px]'
  }`;

  return (
    <div className={`flex flex-row ${joinedWithPrevious ? 'mt-[4px]' : 'mt-[14px]'}`}>
      <article
        className="flex w-fit min-w-0 max-w-[min(100%,780px)] flex-col items-stretch max-[699px]:max-w-full"
        aria-label="aether"
      >
        <div
          data-chat-bubble
          className={`min-w-0 max-w-full rounded-lg border border-bubble-border bg-surface shadow-card data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4 ${bubblePaddingClass} ${bubbleCornerClass}`}
        >
          <CollapsibleMessage
            variant="assistant"
            expanded={expanded}
            onExpandedChange={onExpandedChange}
          >
            {message.text ? (
              <div
                data-quote-body
                data-quote-text
                data-message-id={message.id}
                className="font-serif text-[20px] tracking-[0.005em] [overflow-wrap:anywhere] data-[quote-target]:rounded-sm data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4"
              >
                <Markdown text={message.text} />
              </div>
            ) : null}
            {attachments.map((part, index) =>
              part.type === 'image' ? (
                <div
                  className={`flex flex-wrap gap-[8px] ${
                    isPureMedia ? (index > 0 ? 'mt-[6px]' : 'my-0') : 'my-[6px]'
                  } [&>button]:max-w-full [&>button]:rounded-[14px] [&>button]:border [&>button]:border-bubble-border [&>button]:bg-surface-muted [&>button>img]:h-auto [&>button>img]:w-auto [&>button>img]:max-w-[min(280px,100%)] [&>button>img]:max-h-[260px] [&>button>img]:object-cover`}
                  key={index}
                >
                  <ImagePreview image={part.image} />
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
            )}
          </CollapsibleMessage>
          {hasText ? (
            <div className="mt-[10px] flex flex-wrap items-center justify-start gap-x-[4px] gap-y-[6px] border-t border-dashed border-line pt-[8px]">
              {enableSpeech ? <InlineSpeechPlayer messageID={message.id} /> : null}
              <CopyMessageButton text={message.text} />
            </div>
          ) : null}
        </div>
      </article>
    </div>
  );
}
