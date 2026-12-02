// 本文件是用户消息气泡组件：将连续的图片与文件归入单排横向滚动的大号托盘卡片展示，文字与引用按原顺序渲染且可折叠。

import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import type { MessagePart, MessageQuote } from '../../../lib/messageAttachments.js';
import type { ChatMessage } from '../../../lib/ChatController.js';

type AttachmentPart = Extract<MessagePart, { readonly type: 'image' | 'file' }>;

type BubbleBlock =
  | { readonly type: 'attachments'; readonly items: readonly AttachmentPart[] }
  | Extract<MessagePart, { readonly type: 'quote' | 'text' }>;

// groupMessageParts 把连续的图片与工作区文件合并进同一个单排托盘块，文字和引用保持原本先后顺序。
function groupMessageParts(parts: readonly MessagePart[]): BubbleBlock[] {
  const blocks: BubbleBlock[] = [];
  let pendingAttachments: AttachmentPart[] = [];

  const flushAttachments = () => {
    if (pendingAttachments.length === 0) return;
    blocks.push({ type: 'attachments', items: pendingAttachments });
    pendingAttachments = [];
  };

  for (const part of parts) {
    if (part.type === 'image' || part.type === 'file') {
      pendingAttachments.push(part);
    } else {
      flushAttachments();
      blocks.push(part);
    }
  }
  flushAttachments();
  return blocks;
}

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
  // 纯图片或纯文件气泡收紧外层留白，含正文或引用时沿用标准内边距。
  const bubbleModifier =
    message.parts.length > 0 &&
    message.parts.every((part) => part.type === 'image' || part.type === 'file')
      ? 'bubble--attachments'
      : '';
  const blocks = groupMessageParts(message.parts);

  return (
    <div className={`message-row user-row ${joinedWithPrevious ? 'joined' : ''}`}>
      <article className="message-column" aria-label="你">
        <div
          className={`bubble user-bubble ${bubbleModifier} ${joinedWithPrevious ? 'join-top' : ''} ${endsGroup ? 'group-end' : ''}`}
        >
          <CollapsibleMessage expanded={expanded} onExpandedChange={onExpandedChange}>
            <div data-quote-body data-message-id={message.id}>
              {blocks.map((block, index) =>
                block.type === 'attachments' ? (
                  <div className="user-attachments" key={index} aria-label="消息附件">
                    {block.items.map((item, itemIndex) =>
                      item.type === 'image' ? (
                        <div
                          className="user-attachment-card user-attachment-card--image"
                          key={itemIndex}
                        >
                          <ImagePreview image={item.image} />
                        </div>
                      ) : (
                        <FileAttachmentCard file={item.file} variant="tray" key={itemIndex} />
                      ),
                    )}
                  </div>
                ) : block.type === 'quote' ? (
                  block.quote.comment ? (
                    <div className="sent-quote-group" key={index}>
                      <button
                        type="button"
                        className="sent-quote"
                        onClick={() => onQuoteNavigate(block.quote)}
                        aria-label="查看引用原文"
                      >
                        <blockquote>{block.quote.text}</blockquote>
                      </button>
                      <p className="user-text sent-quote-comment" data-quote-text>
                        {block.quote.comment}
                      </p>
                    </div>
                  ) : (
                    <button
                      type="button"
                      className="sent-quote"
                      key={index}
                      onClick={() => onQuoteNavigate(block.quote)}
                      aria-label="查看引用原文"
                    >
                      <blockquote>{block.quote.text}</blockquote>
                    </button>
                  )
                ) : (
                  <p className="user-text" data-quote-text key={index}>
                    {block.text}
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
