// 本文件提供聊天图片的预览入口，以及草稿、消息、OpenUI 和共享文件共用的无框原图弹窗。

import { useState } from 'react';
import type { MessageImage } from '../../../lib/messageAttachments.js';
import { ModalDialog } from '../../ModalDialog.js';

// 本地草稿和站内图片都只需展示地址与替代文本。
type PreviewImage = Pick<MessageImage, 'url' | 'name'>;

// 弹窗只包住原图，让外侧留白仍可点击关闭。顶部给悬浮按钮留出空间，避免挡住截图内容。
export function ImageLightbox({
  image,
  onClose,
}: {
  image: PreviewImage | null;
  onClose: () => void;
}) {
  return (
    <ModalDialog
      open={image !== null}
      className="mt-[calc(32px+env(safe-area-inset-top)-env(safe-area-inset-bottom))]"
      backdropClassName="bg-lightbox-scrim backdrop-blur-[10px]"
      ariaLabel={image?.name || '图片预览'}
      onClose={onClose}
    >
      {image && (
        <>
          <button
            type="button"
            className="fixed top-[calc(12px+env(safe-area-inset-top))] right-[max(12px,env(safe-area-inset-right))] grid size-8 place-items-center rounded-full bg-tray-close-bg text-on-scrim transition-colors duration-150 hover:bg-tray-close-bg-hover focus-visible:outline-on-scrim motion-reduce:transition-none"
            aria-label="关闭图片"
            onClick={onClose}
          >
            <svg
              viewBox="0 0 24 24"
              className="size-4 fill-none stroke-current stroke-[1.7] [stroke-linecap:round]"
              aria-hidden="true"
            >
              <path d="M6 6l12 12M18 6 6 18" />
            </svg>
          </button>
          <img
            className="block max-h-[calc(100dvh-60px-env(safe-area-inset-top)-env(safe-area-inset-bottom))] max-w-[96vw] object-contain"
            src={image.url}
            alt={image.name}
          />
        </>
      )}
    </ModalDialog>
  );
}

// ImagePreview 使用受控模态对话框管理焦点，使键盘与触摸用户都能查看附件。
export function ImagePreview({
  image,
  layout = 'attachment',
  onError,
}: {
  image: PreviewImage;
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
      <ImageLightbox image={open ? image : null} onClose={() => setOpen(false)} />
    </>
  );
}
