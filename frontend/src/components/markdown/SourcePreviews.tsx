// 本文件为每个消息列表共用一张悬浮来源卡，只在气泡实际展开期间订阅网页信息。

import { PreviewCard } from '@base-ui/react/preview-card';
import { useAtomValue } from '@effect/atom-react';
import { Effect } from 'effect';
import { AsyncResult, Atom } from 'effect/reactivity';
import { useMemo, useState, type ReactNode } from 'react';
import { fetchLinkPreviewEffect, type LinkPreview } from '../../lib/chatApi.js';
import { appRuntime, chatStateAtom } from '../../lib/runtime.js';
import { LinkCardView } from '../LinkCardView.js';
import { createLruCache } from './cache.js';

// 正文提供可信的跳转目标，网页标题加载前先用气泡原文。
export type SourceLink = { href: string; label: ReactNode };

// 切换目标或关闭浮层即解除订阅，未完成的请求随之中断，只有读到的信息进入列表缓存。
function SourcePreviewCard({
  source,
  token,
  cache,
}: {
  source: SourceLink;
  token: string;
  cache: ReturnType<typeof createLruCache<LinkPreview>>;
}) {
  const { href, label } = source;
  const atom = useMemo(
    () =>
      appRuntime
        .atom(
          Effect.gen(function* () {
            const cached = cache.get(href);
            if (cached) return cached;
            const data = yield* fetchLinkPreviewEffect(token, href);
            if (data.title || data.description || data.image) cache.set(href, data);
            return data;
          }),
        )
        .pipe(Atom.setIdleTTL(0)),
    [cache, href, token],
  );
  const result = useAtomValue(atom);
  const preview = AsyncResult.isSuccess(result) ? result.value : undefined;
  const [imageFailed, setImageFailed] = useState(false);

  // 不可读的页面仍保留原链接，缩略图解码失败时整个图片栏一起移除。
  return (
    <LinkCardView
      href={href}
      title={preview?.title ?? label}
      description={preview?.description}
      thumbnail={
        preview?.image && !imageFailed ? (
          // 配图不参与高度计算，竖版海报也只占用原卡的缩略图区域。
          <span className="pointer-events-none relative block size-full">
            <img
              src={preview.image}
              alt=""
              className="absolute inset-0 size-full object-cover"
              onError={() => setImageFailed(true)}
            />
          </span>
        ) : null
      }
    />
  );
}

// Portal 避开折叠正文和表格的裁切，浮层不参与消息高度测量，也不进入引用选区。
export function SourcePreviews({
  children,
  handle,
}: {
  children: ReactNode;
  handle?: PreviewCard.Handle<SourceLink>;
}) {
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const [cache] = useState(() => createLruCache<LinkPreview>(24));
  return (
    <PreviewCard.Root<SourceLink> handle={handle}>
      {({ payload }) => (
        <>
          {children}
          {payload && token && (
            <PreviewCard.Portal>
              <PreviewCard.Positioner
                sideOffset={8}
                collisionPadding={12}
                className="z-[60] data-[anchor-hidden]:invisible"
              >
                <PreviewCard.Popup className="w-[min(440px,calc(100vw-24px))] font-sans text-[16px] leading-[26px] font-normal text-ink [overflow-wrap:anywhere] outline-none motion-safe:animate-surface-pop [&_.openui-link]:shadow-popover [&_.openui-link:hover]:shadow-popover-focus">
                  <SourcePreviewCard
                    key={payload.href}
                    source={payload}
                    token={token}
                    cache={cache}
                  />
                </PreviewCard.Popup>
              </PreviewCard.Positioner>
            </PreviewCard.Portal>
          )}
        </>
      )}
    </PreviewCard.Root>
  );
}
