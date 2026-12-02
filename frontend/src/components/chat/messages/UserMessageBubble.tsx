// 本文件是用户消息气泡组件：按原顺序展示可折叠的文字、引用、图片与工作区文件，发送状态仍由输入框负责。

import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import type { MessageQuote } from '../../../lib/messageAttachments.js';
import type { ChatMessage } from '../../../lib/ChatController.js';

// UserMessageBubble 共用整条正文的折叠容器，展开后仍可回看引用、预览图片与下载附件。只有用户自己写的文字可以再被引用。
export function UserMessageBubble({
  message,
  joinedWithPrevious,
  endsGroup,
  onQuoteNavigate,
  expanded,
  onExpandedChange,
}: {
  message: ChatMessage;
  joinedWithPrevious: boolean;
  endsGroup: boolean;
  onQuoteNavigate: (quote: MessageQuote) => void;
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
}) {
  // 纯图片或纯文件气泡收紧外层留白，图文混排或含引用时沿用标准正文内边距。
  const bubbleModifier =
    message.parts.length > 0
      ? message.parts.every((part) => part.type === 'image')
        ? 'bubble--media'
        : message.parts.every((part) => part.type === 'file')
          ? 'bubble--file'
          : ''
      : '';
  return (
    <div className={`message-row user-row ${joinedWithPrevious ? 'joined' : ''}`}>
      <article className="message-column" aria-label="你">
        <div
          className={`bubble user-bubble ${bubbleModifier} ${joinedWithPrevious ? 'join-top' : ''} ${endsGroup ? 'group-end' : ''}`}
        >
          <CollapsibleMessage expanded={expanded} onExpandedChange={onExpandedChange}>
            <div data-quote-body data-message-id={message.id}>
              {message.parts.map((part, index) =>
                part.type === 'quote' ? (
                  part.quote.comment ? (
                    <div className="sent-quote-group" key={index}>
                      <button
                        type="button"
                        className="sent-quote"
                        onClick={() => onQuoteNavigate(part.quote)}
                        aria-label="查看引用原文"
                      >
                        <blockquote>{part.quote.text}</blockquote>
                      </button>
                      <p className="user-text sent-quote-comment" data-quote-text>
                        {part.quote.comment}
                      </p>
                    </div>
                  ) : (
                    <button
                      type="button"
                      className="sent-quote"
                      key={index}
                      onClick={() => onQuoteNavigate(part.quote)}
                      aria-label="查看引用原文"
                    >
                      <blockquote>{part.quote.text}</blockquote>
                    </button>
                  )
                ) : part.type === 'image' ? (
                  <div className="message-images" key={index}>
                    <ImagePreview image={part.image} />
                  </div>
                ) : part.type === 'file' ? (
                  <div className="message-files" key={index}>
                    <FileAttachmentCard file={part.file} />
                  </div>
                ) : (
                  <p className="user-text" data-quote-text key={index}>
                    {part.text}
                  </p>
                ),
              )}
            </div>
          </CollapsibleMessage>
        </div>
      </article>
    </div>
  );
}
