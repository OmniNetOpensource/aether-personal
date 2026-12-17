// 本文件共用正文链接卡和来源悬浮卡的排版与点击区域，图片加载由各自调用方负责。

import type { ReactNode } from 'react';

// LinkCardView 让整张卡都能打开原链接，文字和缩略图内的重试按钮仍可独立操作。
export function LinkCardView({
  href,
  title,
  description,
  thumbnail,
}: {
  href: string;
  title: ReactNode;
  description?: string;
  thumbnail?: ReactNode;
}) {
  const host = new URL(href).hostname.replace(/^www\./, '');
  return (
    <div
      data-has-thumb={thumbnail ? '' : undefined}
      className="openui-link group has-[a:focus-visible]:outline-2 has-[a:focus-visible]:outline-offset-2 has-[a:focus-visible]:outline-forest-border"
    >
      <div className="openui-link-inner relative isolate flex h-full min-w-0 items-stretch justify-between gap-3.5 @max-[360px]:gap-3">
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className="flex min-w-0 flex-1 flex-col justify-center text-ink no-underline after:absolute after:inset-0 after:content-[''] focus-visible:outline-none"
        >
          <h3 className="openui-link-title relative z-[1] m-0 line-clamp-2 text-[15px] leading-[21px] font-medium text-ink">
            {title}
          </h3>
          {description && (
            <p className="relative z-[1] mt-[3px] line-clamp-1 text-[13px] leading-[19px] text-ink-secondary">
              {description}
            </p>
          )}
          <span
            title={host}
            className="relative z-[1] mt-1.5 flex w-fit max-w-full items-center gap-1 text-[12px] leading-4 text-ink-muted transition-colors duration-[160ms] group-hover:text-ink motion-reduce:transition-none"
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
        {thumbnail && (
          <div className="grid min-h-[72px] w-24 shrink-0 place-items-center overflow-hidden rounded-sm border border-line bg-surface-muted @max-[360px]:w-[72px] @max-[260px]:hidden">
            {thumbnail}
          </div>
        )}
      </div>
    </div>
  );
}
