// 本文件展示用户消息：图片独立排在配文上方，混合附件保留托盘，正文与引用可折叠，时间在右下角。

import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { MessageImages } from '../attachments/MessageImages.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import { MessageTimestamp } from './MessageTimestamp.js';
import type { MessagePart, MessageQuote } from '../../../lib/messageAttachments.js';
import type { ChatMessage } from '../../../lib/ChatController.js';

// 图片可独立成组，文件和图片混排时共用原托盘。
type BubbleBlock =
  | { type: 'images'; items: Extract<MessagePart, { type: 'image' }>[] }
  | { type: 'attachments'; items: Extract<MessagePart, { type: 'image' | 'file' }>[] }
  | Extract<MessagePart, { readonly type: 'quote' | 'text' }>;

// groupMessageParts 按连续的附件分组，不跨过文字或引用合并图片。
function groupMessageParts(parts: readonly MessagePart[]): BubbleBlock[] {
  const blocks: BubbleBlock[] = [];
  const hasFiles = parts.some((part) => part.type === 'file');

  for (const part of parts) {
    const last = blocks.at(-1);
    if (part.type === 'text' || part.type === 'quote') {
      blocks.push(part);
    } else if (part.type === 'image' && !hasFiles) {
      if (last?.type === 'images') last.items.push(part);
      else blocks.push({ type: 'images', items: [part] });
    } else if (last?.type === 'attachments') {
      last.items.push(part);
    } else {
      blocks.push({ type: 'attachments', items: [part] });
    }
  }
  return blocks;
}

// UserMessageBubble 共用整条正文的折叠容器，展开后仍可回看引用、预览图片与下载附件。只有用户自己写的文字可以再被引用。
export function UserMessageBubble({
  message,
  joinedWithPrevious,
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
  // 发送时托盘在正文之前。只分离开头的纯图片组，配文仍由原来的气泡负责折叠和引用。
  const blocks = groupMessageParts(message.parts);
  const images = blocks[0]?.type === 'images' ? blocks[0].items : null;
  const body = images ? blocks.slice(1) : blocks;

  // 文件托盘收紧留白，文字与引用沿用普通消息的内边距。
  const isPureAttachments = body.length === 1 && body[0].type === 'attachments';
  const bubblePaddingClass = isPureAttachments
    ? 'p-[7px] max-[699px]:p-[6px]'
    : 'px-[14px] py-[10px] max-[699px]:px-[12px] max-[699px]:py-[9px]';
  const bubbleCornerClass = joinedWithPrevious ? 'rounded-tr-[6px]' : '';
  const userTextClass =
    'font-sans text-[16px] leading-[26px] font-normal whitespace-pre-wrap [overflow-wrap:anywhere]';
  const sentQuoteBlockquoteClass =
    'm-0 max-h-[150px] overflow-auto border-l-2 border-user-quote-bar pl-[10px] font-sans text-[14.5px] leading-[22px] whitespace-pre-wrap opacity-[0.88] [overflow-wrap:anywhere]';

  return (
    <div className={`flex flex-row justify-end ${joinedWithPrevious ? 'mt-2' : 'mt-4'}`}>
      <article
        className="flex min-w-0 max-w-[min(82%,640px)] flex-col items-end max-[699px]:max-w-[88%]"
        aria-label="你"
      >
        <div
          data-chat-bubble
          className="flex min-w-0 max-w-full flex-col items-end gap-1.5 rounded-lg data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4"
        >
          {images && <MessageImages parts={images} messageParts={message.parts} sender="user" />}
          {body.length > 0 && (
            <div
              data-user-bubble
              className={`min-w-0 max-w-full rounded-[18px] rounded-br-[6px] border border-user-bubble-border bg-user-bubble text-user-text shadow-user-bubble ${bubblePaddingClass} ${bubbleCornerClass}`}
            >
              <CollapsibleMessage
                variant="user"
                expanded={expanded}
                onExpandedChange={onExpandedChange}
              >
                <div
                  data-quote-body
                  data-message-id={message.id}
                  className="data-[quote-target]:rounded-sm data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4"
                >
                  {body.map((block, index) =>
                    block.type === 'images' ? (
                      <div key={index} className="mb-2 flex justify-end last:mb-0">
                        <MessageImages
                          parts={block.items}
                          messageParts={message.parts}
                          sender="user"
                        />
                      </div>
                    ) : block.type === 'attachments' ? (
                      <div
                        className={`flex max-w-full flex-nowrap items-center gap-[8px] overflow-x-auto overflow-y-hidden overscroll-x-contain scrollbar-thin-user ${
                          isPureAttachments ? 'm-0' : 'mb-[8px] last:mb-0'
                        }`}
                        key={index}
                        aria-label="消息附件"
                      >
                        {block.items.map((item, itemIndex) =>
                          item.type === 'image' ? (
                            <div
                              className="size-[64px] shrink-0 overflow-hidden rounded-md border border-user-file-border bg-user-file-surface text-user-text [&>span]:grid [&>span]:size-full [&>span]:place-items-center [&>span]:p-1 [&>span]:text-center [&>span]:text-[11px] [&>span]:leading-[1.2] [&>span]:text-user-file-muted"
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
                        <div
                          className="mb-[10px] flex flex-col gap-[6px] rounded-md bg-user-quote-surface px-[11px] py-[9px]"
                          key={index}
                        >
                          <button
                            type="button"
                            data-sent-quote
                            className="mb-0 block w-full rounded-sm bg-transparent py-[2px] pr-[4px] pl-0 text-left text-inherit transition-colors duration-[140ms] ease-in-out hover:bg-user-quote-surface-hover motion-reduce:transition-none"
                            onClick={() => onQuoteNavigate(block.quote)}
                            aria-label="查看引用原文"
                          >
                            <blockquote className={sentQuoteBlockquoteClass}>
                              {block.quote.text}
                            </blockquote>
                          </button>
                          <p className={`m-0 ${userTextClass}`} data-quote-text>
                            {block.quote.comment}
                          </p>
                        </div>
                      ) : (
                        <button
                          type="button"
                          data-sent-quote
                          className="mb-[8px] block w-full rounded-md bg-user-quote-surface px-[12px] py-[9px] text-left text-inherit transition-colors duration-[140ms] ease-in-out hover:bg-user-quote-surface-hover motion-reduce:transition-none"
                          key={index}
                          onClick={() => onQuoteNavigate(block.quote)}
                          aria-label="查看引用原文"
                        >
                          <blockquote className={sentQuoteBlockquoteClass}>
                            {block.quote.text}
                          </blockquote>
                        </button>
                      )
                    ) : (
                      <p
                        className={`${userTextClass}${
                          index > 0 && body[index - 1]?.type === 'text' ? ' mt-[6px]' : ''
                        }`}
                        data-quote-text
                        key={index}
                      >
                        {block.text}
                      </p>
                    ),
                  )}
                </div>
              </CollapsibleMessage>
            </div>
          )}
        </div>
        <div className="mt-1 flex justify-end pr-0.5">
          <MessageTimestamp createdAt={message.createdAt} />
        </div>
      </article>
    </div>
  );
}
