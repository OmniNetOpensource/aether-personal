// 本文件为草稿、历史消息和 OpenUI 提供同一个图片预览：缩略图点击后打开原图，支持 Escape 和关闭按钮。

import { useState } from 'react';
import type { MessageImage } from '../../../lib/messageAttachments.js';
import { ModalDialog } from '../../ModalDialog.js';

// ImagePreview 使用受控模态对话框管理焦点，使键盘与触摸用户都能查看附件。
export function ImagePreview({
  image,
  layout = 'attachment',
  onError,
}: {
  image: Pick<MessageImage, 'url' | 'name'>;
  layout?: 'attachment' | 'inline' | 'cover';
  onError?: () => void;
}) {
  const [open, setOpen] = useState(false);
  if (!image.url) {
    return (
      <span className="inline-block text-xs text-ink-muted">图片暂时不可用，请重新加载历史</span>
    );
  }
  return (
    <>
      <button
        type="button"
        className={`block p-0 rounded-[10px] overflow-hidden bg-transparent ${layout === 'attachment' ? '' : 'w-full'}`}
        aria-label={`查看图片：${image.name}`}
        onClick={() => setOpen(true)}
      >
        <img
          className={
            layout === 'cover'
              ? 'block w-full aspect-[3.4] object-cover'
              : layout === 'inline'
                ? 'block w-full max-h-[560px] object-contain'
                : 'block w-[180px] h-[140px] object-contain'
          }
          onError={onError}
          src={image.url}
          alt={image.name}
          loading="lazy"
        />
      </button>
      <ModalDialog
        open={open}
        className="flex flex-col max-w-[96vw] max-h-[94dvh] px-2 pt-1 pb-2 border-0 rounded-md bg-surface text-ink shadow-dialog"
        backdropClassName="bg-lightbox-scrim"
        ariaLabel={image.name}
        onClose={() => setOpen(false)}
      >
        {open && (
          <>
            <button
              type="button"
              className="self-end -mr-0.5 mb-0.5 grid place-items-center size-[30px] p-0 rounded-sm bg-transparent text-inherit text-2xl leading-none transition-colors duration-140 ease-in-out hover:bg-surface-muted motion-reduce:transition-none"
              aria-label="关闭图片"
              onClick={() => setOpen(false)}
            >
              ×
            </button>
            <img
              className="block max-w-[90vw] max-h-[82dvh] object-contain"
              src={image.url}
              alt={image.name}
            />
          </>
        )}
      </ModalDialog>
    </>
  );
}
