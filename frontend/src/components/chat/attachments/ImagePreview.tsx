// 本文件提供聊天图片预览入口。纯图片消息和 OpenUI 图片可操作原图，草稿和混排附件保留轻量预览。

import { useRef, useState } from 'react';
import type { MessageImage, MessagePart } from '../../../lib/messageAttachments.js';
import { ModalDialog } from '../../ModalDialog.js';
import { ImageViewer } from './ImageViewer.js';

// 只有明确提供下载地址的站内图片启用工具栏。草稿即使已经上传，也不改变原来的预览方式。
type PreviewImage = Pick<MessageImage, 'url' | 'name'> & { downloadURL?: string };

// 同一组图片复用一个列表，关闭后将最终位置同步给有选中态的 OpenUI 图集。
export type PreviewGroup = {
  images: readonly PreviewImage[];
  index: number;
  onSelect?: (index: number) => void;
  error?: string;
};

// 同源图片地址只能用于 img。保存走附件下载接口，始终取未经缩放、旋转的原文件。
export function imageDownloadURL(source: string, name: string) {
  return '/api/media/download?' + new URLSearchParams({ source, name });
}

// 从原消息取图，不受文字分段影响。没有预览地址的历史附件仍由消息原位提示。
export function messageImageGroup(
  parts: readonly MessagePart[],
  selected: Extract<MessagePart, { type: 'image' }>,
): PreviewGroup {
  const available = parts.filter(
    (part): part is typeof selected => part.type === 'image' && !!part.image.url,
  );
  return {
    index: available.indexOf(selected),
    images: available.map(({ image }) => ({
      name: image.name,
      url: image.url,
      downloadURL: imageDownloadURL(image.storage_url, image.name),
    })),
  };
}

// 保留同一个对话框与关闭按钮，切图只重建图片视图，避免焦点返回聊天列表。
export function ImageLightbox({
  preview,
  onChange,
}: {
  preview: PreviewGroup | null;
  onChange: (next: PreviewGroup | null) => void;
}) {
  const closeButton = useRef<HTMLButtonElement>(null);
  const image = preview?.images[preview.index];
  const interactive = image?.downloadURL !== undefined;
  const multiple = preview && preview.images.length > 1;

  // 主图留在弹窗打开时的位置，直到关闭再更新，避免切换期间重复加载同一张图。
  function onClose() {
    preview?.onSelect?.(preview.index);
    onChange(null);
  }

  // 按消息顺序切换，不在第一张和最后一张之间循环。
  function move(step: number) {
    if (!multiple) return;
    const next = preview.index + step;
    if (next >= 0 && next < preview.images.length) onChange({ ...preview, index: next });
  }

  return (
    <ModalDialog
      open={preview !== null}
      className={
        interactive
          ? 'relative size-full overflow-hidden'
          : 'mt-[calc(32px+env(safe-area-inset-top)-env(safe-area-inset-bottom))]'
      }
      backdropClassName="bg-lightbox-scrim backdrop-blur-[10px]"
      initialFocus={interactive ? closeButton : undefined}
      ariaLabel={image?.name || '图片预览'}
      onClose={onClose}
      onKeyDown={(event) => {
        if (!multiple || event.altKey || event.ctrlKey || event.metaKey) return;
        if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
        event.preventDefault();
        move(event.key === 'ArrowLeft' ? -1 : 1);
      }}
    >
      {image && (
        <>
          <button
            ref={closeButton}
            type="button"
            className="fixed top-[calc(12px+env(safe-area-inset-top))] right-[max(12px,env(safe-area-inset-right))] z-10 grid size-8 place-items-center rounded-full bg-tray-close-bg text-on-scrim transition-colors duration-150 hover:bg-tray-close-bg-hover focus-visible:outline-on-scrim motion-reduce:transition-none"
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
          {(multiple || preview?.error) && (
            <span
              aria-live="polite"
              className="pointer-events-none absolute top-[calc(12px+env(safe-area-inset-top))] left-[max(12px,env(safe-area-inset-left))] z-10 max-w-[calc(100%-72px)] rounded-full bg-tray-close-bg px-3 py-1.5 text-[13px] leading-5 text-on-scrim tabular-nums"
            >
              {preview.error ?? `${preview.index + 1} / ${preview.images.length}`}
            </span>
          )}
          {multiple &&
            [-1, 1].map((step) => (
              <button
                key={step}
                type="button"
                aria-label={step === -1 ? '上一张' : '下一张'}
                aria-disabled={
                  preview.index + step < 0 || preview.index + step >= preview.images.length
                }
                className={`absolute top-1/2 z-10 grid size-[34px] -translate-y-1/2 place-items-center rounded-full bg-tray-close-bg text-on-scrim hover:bg-tray-close-bg-hover aria-disabled:cursor-default aria-disabled:text-on-scrim/35 pointer-coarse:size-10 ${step === -1 ? 'left-[max(12px,env(safe-area-inset-left))]' : 'right-[max(12px,env(safe-area-inset-right))]'}`}
                onClick={() => move(step)}
              >
                <svg
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                  className="size-[17px] fill-none stroke-current stroke-[1.75] [stroke-linecap:round] [stroke-linejoin:round]"
                >
                  <path d={step === -1 ? 'm15 5-7 7 7 7' : 'm9 5 7 7-7 7'} />
                </svg>
              </button>
            ))}
          {image.downloadURL !== undefined ? (
            <ImageViewer
              key={`${preview.index}:${image.url}`}
              url={image.url}
              name={image.name}
              downloadURL={image.downloadURL}
              onMove={move}
              onClose={onClose}
            />
          ) : (
            <img
              className="block max-h-[calc(100dvh-60px-env(safe-area-inset-top)-env(safe-area-inset-bottom))] max-w-[96vw] object-contain"
              src={image.url}
              alt={image.name}
            />
          )}
        </>
      )}
    </ModalDialog>
  );
}

// 单图按原始比例缩小。只有托盘、拼图缩略图和指定为封面的图片填满容器并裁切。
const previewLayouts = {
  thumbnail: 'size-full [&>img]:size-full [&>img]:object-cover',
  user: 'w-fit max-w-full rounded-[14px] [&>img]:max-h-[232px]',
  mixed:
    'w-fit max-w-full rounded-[14px] border border-bubble-border bg-surface-muted [&>img]:max-w-[min(280px,100%)] [&>img]:max-h-[260px]',
  inline: 'w-fit max-w-[min(468px,100%)] rounded-lg [&>img]:max-h-[312px]',
  gallery: 'w-fit max-w-full rounded-lg [&>img]:max-h-[66.6667cqw]',
  cover: 'w-full rounded-md [&>img]:aspect-[3.4] [&>img]:w-full [&>img]:object-cover',
};

// ImagePreview 使用受控模态对话框管理焦点，使键盘与触摸用户都能查看附件。
export function ImagePreview({
  image,
  getGroup,
  layout = 'thumbnail',
  onError,
}: {
  image: PreviewImage;
  getGroup?: () => PreviewGroup;
  layout?: keyof typeof previewLayouts;
  onError?: () => void;
}) {
  const [preview, setPreview] = useState<PreviewGroup | null>(null);
  if (!image.url) {
    return (
      <span className="inline-block text-xs text-ink-muted">图片暂时不可用，请重新加载历史</span>
    );
  }
  return (
    <>
      <button
        type="button"
        className={`block cursor-zoom-in overflow-hidden p-0 focus-visible:outline-gold focus-visible:-outline-offset-2 ${previewLayouts[layout]}`}
        aria-label={`查看图片：${image.name}`}
        onClick={() => setPreview(getGroup ? getGroup() : { images: [image], index: 0 })}
      >
        <img
          className="block h-auto max-w-full"
          onError={onError}
          src={image.url}
          alt={image.name}
          loading="lazy"
        />
      </button>
      <ImageLightbox preview={preview} onChange={setPreview} />
    </>
  );
}
