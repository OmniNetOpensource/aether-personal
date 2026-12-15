// 本文件负责已发送消息中的单图和多图排版，用户与助手共用，混有文件时仍由各自的附件列表展示。

import type { MessagePart } from '../../../lib/messageAttachments.js';
import { ImagePreview, messageImageGroup } from './ImagePreview.js';

// 每条消息最多八张。三张时首图跨行，五张和七张让上排少一张，按阅读顺序排满两行。
const imageGridLayouts: Record<number, string> = {
  2: 'aspect-[2] grid-cols-2 grid-rows-1',
  3: 'aspect-[1.58] grid-cols-[1.16fr_1fr] grid-rows-2 [&>:first-child]:row-span-2',
  4: 'aspect-[1.58] grid-cols-2 grid-rows-2',
  5: 'aspect-[1.58] grid-cols-6 grid-rows-[1.15fr_1fr] [&>*]:col-span-2 [&>:nth-child(-n+2)]:col-span-3',
  6: 'aspect-[1.65] grid-cols-3 grid-rows-2',
  7: 'aspect-[1.78] grid-cols-12 grid-rows-2 [&>*]:col-span-3 [&>:nth-child(-n+3)]:col-span-4',
  8: 'aspect-[2] grid-cols-4 grid-rows-2',
};

// 正文和引用可以把用户图片分成多组。预览时仍然沿着同一条消息的原始顺序切图。
export function MessageImages({
  parts,
  messageParts,
  sender,
}: {
  parts: readonly Extract<MessagePart, { readonly type: 'image' }>[];
  messageParts?: readonly MessagePart[];
  sender: 'user' | 'assistant';
}) {
  // 打开时才构造整组地址，网格中的每个按钮只渲染自己的缩略图。
  function preview(part: (typeof parts)[number], index: number) {
    return (
      <ImagePreview
        key={index}
        image={part.image}
        getGroup={() => messageImageGroup(messageParts ?? parts, part)}
        layout={parts.length > 1 ? 'thumbnail' : sender === 'user' ? 'user' : 'inline'}
      />
    );
  }
  if (parts.length === 1) {
    return preview(parts[0], 0);
  }
  return (
    <div
      className={`grid w-[376px] max-w-full gap-1 overflow-hidden rounded-lg [&>*]:min-h-0 [&>*]:min-w-0 [&>*]:rounded-xs [&>span]:grid [&>span]:place-items-center [&>span]:bg-surface-muted [&>span]:p-0.5 [&>span]:text-center [&>span]:text-[11px] [&>span]:leading-[1.2] ${imageGridLayouts[parts.length]}`}
      aria-label="消息图片"
    >
      {parts.map(preview)}
    </div>
  );
}
