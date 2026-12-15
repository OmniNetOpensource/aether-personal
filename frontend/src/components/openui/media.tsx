// 本文件为 OpenUI 提供私有图片、图集、实体列表和图文卡片。使用附带只读 Cookie 的同源图片地址。

import { useRef, useState } from 'react';
import { defineComponent, useIsStreaming } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { safeLink } from '../../lib/platform.js';
import {
  imageDownloadURL,
  ImagePreview,
  type PreviewGroup,
} from '../chat/attachments/ImagePreview.js';

// 独立图片、图集主图和封面可放大，缩略图由外层卡片或图集处理点击。
type Picture = {
  source: string;
  alt: string;
  layout: 'inline' | 'gallery' | 'cover' | 'thumbnail';
  getGroup?: () => PreviewGroup;
};

// 仅允许站内私有图片对象路径，防止流式半截字符串或外部地址触发无效请求。
const PRIVATE_IMAGE_RE = /^oss:\/\/[^/]+\/aether-chat\/[^/]+\/[^/]+\.(png|jpg|gif|webp)$/;

// 缩略图和大图始终从同一个站内接口读取。
function imageURL(source: string) {
  return '/api/media/image?source=' + encodeURIComponent(source);
}

// OpenUI 不含上传时的文件名。保存时从已校验的图片引用取扩展名，避免把图注当文件名。
function previewImage(source: string, alt: string) {
  return {
    url: imageURL(source),
    name: alt,
    downloadURL: imageDownloadURL(source, '图片' + source.slice(source.lastIndexOf('.'))),
  };
}

// 将加载失败绑定到原地址。图集切换时保留主图按钮，让弹窗关闭后能恢复焦点。
function SitePicture({ source, alt, layout, getGroup }: Picture) {
  const [failedSource, setFailedSource] = useState<string | null>(null);
  const isThumbnail = layout === 'thumbnail';
  if (failedSource === source)
    return (
      <button
        type="button"
        className={
          isThumbnail
            ? 'relative z-20 flex size-full items-center justify-center text-xs text-ink-muted transition-colors hover:text-ink motion-reduce:transition-none'
            : 'relative z-20 text-xs text-ink-muted'
        }
        onClick={() => setFailedSource(null)}
      >
        重试图片
      </button>
    );
  if (isThumbnail)
    return (
      <img
        className="block size-full object-cover"
        src={imageURL(source)}
        alt={alt}
        loading="lazy"
        onError={() => setFailedSource(source)}
      />
    );
  return (
    <ImagePreview
      layout={layout}
      image={previewImage(source, alt)}
      getGroup={getGroup}
      onError={() => setFailedSource(source)}
    />
  );
}

// 流式生成期间只在完整图片对象名出现后请求图片，权限检查始终由服务端完成。
function PrivateImage(props: Picture) {
  const streaming = useIsStreaming();
  if (!PRIVATE_IMAGE_RE.test(props.source))
    return (
      <span className="text-xs text-ink-muted">{streaming ? '等待图片' : '图片引用不可用'}</span>
    );
  return <SitePicture {...props} />;
}

// 外层承接横向 Stack 的拉伸，内层让图片决定图注的居中范围，长图注不撑宽竖图。
export const Image = defineComponent({
  name: 'Image',
  description: 'Full image from a private oss:// reference.',
  props: z.object({
    source: z.string(),
    alt: z.string(),
    caption: z.string().optional(),
    cover: z.boolean().optional(),
  }),
  component: ({ props }) => (
    <div>
      <figure
        className={
          props.cover
            ? 'w-full'
            : 'w-fit min-w-[min(174px,100%)] max-w-[min(468px,100%)] [&>button]:mx-auto'
        }
      >
        <PrivateImage
          source={props.source}
          alt={props.alt}
          layout={props.cover ? 'cover' : 'inline'}
        />
        {props.caption && (
          <figcaption className="mt-1 text-center text-[13px] leading-5 text-ink-muted [contain:inline-size]">
            {props.caption}
          </figcaption>
        )}
      </figure>
    </div>
  ),
});

// 图集缩略图与大图共用站内地址，选中项跟随流式数组的长度。
export const ImageGallery = defineComponent({
  name: 'ImageGallery',
  description: 'Selectable image gallery.',
  props: z.object({ items: z.array(z.object({ source: z.string(), caption: z.string() })) }),
  component: function Gallery({ props }) {
    const [choice, select] = useState(0);
    const strip = useRef<HTMLDivElement>(null);
    const items = props.items ?? [];
    if (!items.length) return null;
    const index = Math.min(choice, items.length - 1);
    const current = items[index];
    // 只移动缩略栏，不让切图滚动外层对话。三像素的边距为选中轮廓留空。
    function choose(next: number) {
      select(next);
      const row = strip.current;
      const thumbnail = row?.children[next];
      if (!row || !thumbnail) return;
      const bounds = row.getBoundingClientRect();
      const target = thumbnail.getBoundingClientRect();
      if (target.left < bounds.left + 3) row.scrollLeft += target.left - bounds.left - 3;
      else if (target.right > bounds.right - 3) row.scrollLeft += target.right - bounds.right + 3;
    }

    // 只把完整引用交给大图预览。流式生成的半截条目仍保留原位，关闭时映射回对应的缩略图。
    function getGroup(): PreviewGroup {
      const available = items.filter((item) => PRIVATE_IMAGE_RE.test(item.source));
      return {
        images: available.map((item) => previewImage(item.source, item.caption)),
        index: available.indexOf(current),
        onSelect: (next) => choose(items.indexOf(available[next])),
      };
    }

    // 固定 3:2 展示区，图片按原比例靠下居中，横图、竖图与全景图的底边始终紧贴图注。
    return (
      <div className="@container w-full min-w-0 max-w-[378px]">
        <figure>
          <div className="flex aspect-[3/2] w-full items-end justify-center">
            <PrivateImage
              source={current.source}
              alt={current.caption}
              layout="gallery"
              getGroup={getGroup}
            />
          </div>
          {/* 图注叠在同一格，只有当前项可见，整组按最高的图注预留空间。 */}
          <figcaption className="mt-1 grid text-center text-[13px] leading-5 text-ink-muted [contain:inline-size]">
            {items.map((item, i) => (
              <span
                key={i}
                aria-hidden={i !== index}
                className={`[grid-area:1/1] ${i === index ? '' : 'invisible'}`}
              >
                {item.caption}
              </span>
            ))}
          </figcaption>
        </figure>
        {/* 短列表居中，超出时从第一张起横向滚动，内边距留给选中轮廓。 */}
        <div
          ref={strip}
          className="mt-[7px] flex justify-center-safe gap-[7px] overflow-x-auto p-[3px] scrollbar-thin-line"
        >
          {items.map((item, i) => (
            <div
              key={i}
              className={`relative aspect-[1.23] w-[min(40px,20%)] shrink-0 overflow-hidden rounded-[7px] bg-surface-muted [&>button]:size-full [&>button]:leading-none ${i === index ? 'outline-1 outline-offset-2 outline-gold' : ''}`}
            >
              <button
                type="button"
                aria-pressed={i === index}
                aria-label={item.caption}
                className="absolute inset-0 z-10 rounded-[7px] focus-visible:-outline-offset-2"
                onClick={() => choose(i)}
              />
              <PrivateImage source={item.source} alt={item.caption} layout="thumbnail" />
            </div>
          ))}
        </div>
      </div>
    );
  },
});

// 实体以同一顺序呈现图片、主次文字与尾部数值。
export const EntityList = defineComponent({
  name: 'EntityList',
  description: 'Compact list of places, products or other entities.',
  props: z.object({
    items: z.array(
      z.object({
        title: z.string(),
        detail: z.string().optional(),
        value: z.string().optional(),
        source: z.string().optional(),
      }),
    ),
  }),
  component: ({ props }) => (
    <ul className="openui-panel divide-y divide-line">
      {(props.items ?? []).map((item, i) => (
        <li key={i} className="flex items-center gap-2.5 py-3 first:pt-0 last:pb-0">
          {item.source && (
            <div className="size-[54px] shrink-0 overflow-hidden rounded-md">
              <PrivateImage source={item.source} alt={item.title} layout="thumbnail" />
            </div>
          )}
          <div className="min-w-0 flex-1">
            <h3 className="text-[15px] leading-[22px] font-medium">{item.title}</h3>
            <p className="text-[13px] leading-5 text-ink-muted">{item.detail}</p>
          </div>
          <span className="max-w-[35%] text-right text-[13px] leading-5 text-ink-muted">
            {item.value}
          </span>
        </li>
      ))}
    </ul>
  ),
});

// 图文卡片按卡片自身宽度切换左右或上下布局，在轮播中也能复用。
export const VisualCard = defineComponent({
  name: 'VisualCard',
  description: 'Image-led recommendation.',
  props: z.object({
    source: z.string(),
    title: z.string(),
    detail: z.string(),
    subtitle: z.string().optional(),
    badge: z.string().optional(),
  }),
  component: ({ props }) => (
    <div className="openui-panel @container">
      <div className="grid items-center gap-3.5 @min-[500px]:grid-cols-2 @min-[500px]:gap-5">
        <div className="aspect-[1.65] overflow-hidden rounded-md">
          <PrivateImage source={props.source} alt={props.title} layout="thumbnail" />
        </div>
        <div className="flex flex-col gap-3">
          {props.badge && (
            <span className="self-start rounded-full bg-surface-muted px-2.5 py-0.5 text-xs">
              {props.badge}
            </span>
          )}
          <div>
            <h3 className="text-[17px] leading-6 font-semibold">{props.title}</h3>
            <p className="mt-1 text-[13px] leading-5 text-ink-muted">{props.subtitle}</p>
          </div>
          <p className="text-[14px] leading-[21px] text-ink-secondary">{props.detail}</p>
        </div>
      </div>
    </div>
  ),
});

// 轮播复用图文卡片，原生横向滚动与吸附同时支持触屏、触控板和按钮。
export const Carousel = defineComponent({
  name: 'Carousel',
  description: 'Horizontal visual recommendations.',
  props: z.object({ items: z.array(VisualCard.ref), title: z.string().optional() }),
  component: function Slides({ props, renderNode }) {
    const rail = useRef<HTMLDivElement>(null);
    // 以实际卡片距离为步长，避免窄屏累计偏移。
    function move(direction: number) {
      const row = rail.current;
      if (!row || row.children.length < 2) return;
      const step =
        row.children[1].getBoundingClientRect().left - row.children[0].getBoundingClientRect().left;
      const end = row.scrollWidth - row.clientWidth;
      const left =
        direction > 0 && row.scrollLeft >= end - 1
          ? 0
          : direction < 0 && row.scrollLeft <= 1
            ? end
            : row.scrollLeft + direction * step;
      row.scrollTo({ left });
    }
    return (
      <div className="openui-panel @container">
        <div className="mb-4 flex items-center gap-2">
          <h3 className="mr-auto text-[17px] leading-6 font-semibold">{props.title}</h3>
          {(props.items?.length ?? 0) > 1 &&
            [-1, 1].map((d) => (
              <button
                key={d}
                type="button"
                aria-label={d < 0 ? '上一项' : '下一项'}
                className="grid size-8 shrink-0 place-items-center rounded-full bg-surface-muted"
                onClick={() => move(d)}
              >
                <svg
                  viewBox="0 0 16 16"
                  className={`size-4 fill-none stroke-current stroke-[1.6] ${d < 0 ? 'rotate-180' : ''}`}
                >
                  <path d="M6 3.5 10.5 8 6 12.5" />
                </svg>
              </button>
            ))}
        </div>
        <div
          ref={rail}
          className="openui-rail flex snap-x snap-mandatory gap-2.5 overflow-x-auto motion-safe:scroll-smooth [scrollbar-width:none] [&>*]:w-[81%] [&>*]:shrink-0 [&>*]:snap-start @min-[500px]:[&>*]:w-[43%]"
        >
          {renderNode(props.items ?? [])}
        </div>
      </div>
    );
  },
});

// 链接仅在点击时打开，标题和摘要由模型给出，预览图不直接加载外部地址；整卡通过拉伸链接响应点击，同时保留文字选择与图片重试交互。
export const LinkCard = defineComponent({
  name: 'LinkCard',
  description: 'HTTP(S) link with an optional R2 thumbnail.',
  props: z.object({
    url: z.string(),
    title: z.string(),
    description: z.string().optional(),
    source: z.string().optional(),
  }),
  component: ({ props }) => {
    const streaming = useIsStreaming();
    const href = safeLink(props.url);
    if (!href) return null;
    const host = new URL(href).hostname.replace(/^www\./, '');
    const description = props.description?.trim();
    const source = props.source?.trim();
    // 流式阶段保留占位；流结束后若图片引用无效，直接退回无图布局避免窄框挤入报错文字。
    const showThumb = Boolean(source && (streaming || PRIVATE_IMAGE_RE.test(source)));
    return (
      <div
        data-has-thumb={showThumb ? '' : undefined}
        className="openui-link group has-[a:focus-visible]:outline-2 has-[a:focus-visible]:outline-offset-2 has-[a:focus-visible]:outline-forest-border"
      >
        <div className="openui-link-inner relative flex h-full min-w-0 items-stretch justify-between gap-3.5 @max-[360px]:gap-3">
          <a
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="flex min-w-0 flex-1 flex-col justify-center text-ink no-underline after:absolute after:inset-0 after:content-[''] focus-visible:outline-none"
          >
            <h3 className="openui-link-title relative z-10 m-0 line-clamp-2 text-[15px] leading-[21px] font-medium text-ink">
              {props.title}
            </h3>
            {description && (
              <p className="relative z-10 mt-[3px] line-clamp-1 text-[13px] leading-[19px] text-ink-secondary">
                {description}
              </p>
            )}
            <span
              title={host}
              className="relative z-10 mt-1.5 flex w-fit max-w-full items-center gap-1 text-[12px] leading-4 text-ink-muted transition-colors duration-[160ms] group-hover:text-ink motion-reduce:transition-none"
            >
              <span className="truncate">{host}</span>
              <svg
                viewBox="0 0 16 16"
                aria-hidden="true"
                className="size-3 shrink-0 fill-none stroke-current stroke-[1.6] [stroke-linecap:round] [stroke-linejoin:round] transition-transform duration-[160ms] group-hover:translate-x-[1px] group-hover:-translate-y-[1px] motion-reduce:transition-none"
              >
                <path d="M5 11 11 5M5.5 5H11v5.5" />
              </svg>
            </span>
          </a>
          {showThumb && source && (
            <div className="grid min-h-[72px] w-24 shrink-0 place-items-center overflow-hidden rounded-sm border border-line bg-surface-muted @max-[360px]:w-[72px] @max-[260px]:hidden">
              <PrivateImage source={source} alt={props.title} layout="thumbnail" />
            </div>
          )}
        </div>
      </div>
    );
  },
});
