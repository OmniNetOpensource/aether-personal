// 本文件是助手消息气泡组件：渲染可折叠的 Markdown 正文、底部朗读与复制操作栏，以及 aether 从工作区发回的独立图片与可下载文件气泡。

import { useEffect, useRef, useState } from 'react';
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
    } catch {
      setFeedback({ text, status: 'failed' });
    }
    if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => setFeedback(null), 2000);
  }

  return (
    <button
      type="button"
      className={`bubble-action-btn${copyState === 'copied' ? ' is-copied' : copyState === 'failed' ? ' is-error' : ''}`}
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
  const bubbleModifier =
    !message.text && attachments.length > 0
      ? attachments.every((part) => part.type === 'image')
        ? 'bubble--media'
        : attachments.every((part) => part.type === 'file')
          ? 'bubble--file'
          : ''
      : '';
  return (
    <div className={`message-row ${joinedWithPrevious ? 'joined' : ''}`}>
      <article className="message-column assistant-column" aria-label="aether">
        <div
          className={`bubble ${bubbleModifier} ${joinedWithPrevious ? 'join-top' : ''} ${endsGroup ? 'group-end' : ''}`}
        >
          <CollapsibleMessage expanded={expanded} onExpandedChange={onExpandedChange}>
            {message.text ? (
              <div data-quote-body data-quote-text data-message-id={message.id}>
                <Markdown text={message.text} />
              </div>
            ) : null}
            {attachments.map((part, index) =>
              part.type === 'image' ? (
                <div className="message-images" key={index}>
                  <ImagePreview image={part.image} />
                </div>
              ) : (
                <div className="message-files" key={index}>
                  <FileAttachmentCard file={part.file} />
                </div>
              ),
            )}
          </CollapsibleMessage>
          {hasText ? (
            <div className="bubble-action-bar">
              {enableSpeech ? <InlineSpeechPlayer messageID={message.id} /> : null}
              <CopyMessageButton text={message.text} />
            </div>
          ) : null}
        </div>
      </article>
    </div>
  );
}
