// 本文件是用户消息气泡组件：将连续的图片与文件归入单排横向滚动的大号托盘卡片展示，文字与引用按原顺序渲染且可折叠，底部右对齐展示发送时间。

import { FileAttachmentCard } from '../attachments/FileAttachmentCard.js';
import { ImagePreview } from '../attachments/ImagePreview.js';
import { CollapsibleMessage } from './CollapsibleMessage.js';
import { MessageTimestamp } from './MessageTimestamp.js';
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
  // 纯图片或纯文件气泡收紧外层留白，含正文或引用时沿用 design.md 的 16px/26px 克制气泡内边距。
  const isPureAttachments =
    message.parts.length > 0 &&
    message.parts.every((part) => part.type === 'image' || part.type === 'file');
  const bubblePaddingClass = isPureAttachments
    ? 'p-[7px] max-[699px]:p-[6px]'
    : 'px-[14px] py-[10px] max-[699px]:px-[12px] max-[699px]:py-[9px]';
  const bubbleCornerClass = `${joinedWithPrevious ? 'rounded-tr-[6px]' : ''} ${
    endsGroup ? 'rounded-br-[6px]' : 'rounded-br-[6px]'
  }`;
  const userTextClass =
    'font-sans text-[16px] leading-[26px] font-normal whitespace-pre-wrap [overflow-wrap:anywhere]';
  const sentQuoteBlockquoteClass =
    'm-0 max-h-[150px] overflow-auto border-l-2 border-user-quote-bar pl-[10px] font-sans text-[14.5px] leading-[22px] whitespace-pre-wrap opacity-[0.88] [overflow-wrap:anywhere]';
  const blocks = groupMessageParts(message.parts);

  return (
    <div className={`flex flex-row justify-end ${joinedWithPrevious ? 'mt-2' : 'mt-4'}`}>
      <article
        className="flex min-w-0 max-w-[min(82%,640px)] flex-col items-end max-[699px]:max-w-[88%]"
        aria-label="你"
      >
        <div
          data-chat-bubble
          data-user-bubble
          className={`min-w-0 max-w-full rounded-[18px] border border-user-bubble-border bg-user-bubble text-user-text shadow-user-bubble data-[quote-target]:outline-2 data-[quote-target]:outline-gold data-[quote-target]:outline-offset-4 ${bubblePaddingClass} ${bubbleCornerClass}`}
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
              {blocks.map((block, index) =>
                block.type === 'attachments' ? (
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
                          className="size-[64px] shrink-0 overflow-hidden rounded-md border border-user-file-border bg-user-file-surface text-user-text no-underline transition-[background-color,border-color] duration-[120ms] ease-in-out motion-reduce:transition-none [&>button]:size-full [&>button]:rounded-none [&>button>img]:size-full [&>button>img]:object-cover [&>span]:grid [&>span]:size-full [&>span]:place-items-center [&>span]:p-[4px] [&>span]:text-center [&>span]:text-[11px] [&>span]:leading-[1.2] [&>span]:text-user-file-muted"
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
                      index > 0 && blocks[index - 1]?.type === 'text' ? ' mt-[6px]' : ''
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
        <div className="mt-1 flex justify-end pr-0.5">
          <MessageTimestamp createdAt={message.createdAt} />
        </div>
      </article>
    </div>
  );
}
