// 本文件是助手消息气泡组件：渲染可折叠的 Markdown 正文，或展示 aether 从工作区发回的独立图片与可下载文件气泡。

import type { ChatMessage } from '../../../lib/ChatController.js';
import { Markdown } from '../../markdown/Markdown.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { InlineSpeechPlayer } from './InlineSpeechPlayer.js';

// AssistantMessageBubble 把折叠按钮与内联朗读播放器放在引用正文之外，Markdown 标成可引用正文，确保引用位置只计算原文；文件与图片附件独立渲染。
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
          {enableSpeech && message.text.trim() !== '' ? (
            <InlineSpeechPlayer messageID={message.id} />
          ) : null}
        </div>
      </article>
    </div>
  );
}
