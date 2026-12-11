// 本文件实现助手消息「分享为图片」的无框磨砂预览弹窗与 2x 高清 PNG 导出，支持卡片浅/深色切换、复制图片、保存 PNG 与移动端系统分享。

import { useEffect, useRef, useState } from 'react';
import { Dialog } from '@base-ui/react/dialog';
import { domToBlob } from 'modern-screenshot';
import type { ChatMessage } from '../../../lib/ChatController.js';
import { useTheme, type ThemeMode } from '../../../lib/theme.js';
import { AetherBrandIcon, ThemeModeIcon } from '../../AetherBrandIcon.js';
import { Markdown } from '../../markdown/Markdown.js';

type RenderResult =
  | { readonly key: string; readonly status: 'ready'; readonly blob: Blob }
  | { readonly key: string; readonly status: 'error' };

type ActionFeedback =
  | { readonly kind: 'copied' | 'saved' }
  | { readonly kind: 'error'; readonly message: string }
  | null;

// padTwo 将月、日、时、分补齐为两位数字，供卡片时间与导出文件名共用。
function padTwo(value: number): string {
  return String(value).padStart(2, '0');
}

// formatShareDate 生成紧凑的杂志风时间戳（YYYY.MM.DD · HH:mm）。
function formatShareDate(date: Date): string {
  return `${date.getFullYear()}.${padTwo(date.getMonth() + 1)}.${padTwo(date.getDate())} · ${padTwo(date.getHours())}:${padTwo(date.getMinutes())}`;
}

// shareFileName 生成带消息时间的导出文件名。
function shareFileName(date: Date): string {
  return `aether-${date.getFullYear()}${padTwo(date.getMonth() + 1)}${padTwo(date.getDate())}-${padTwo(date.getHours())}${padTwo(date.getMinutes())}.png`;
}

// waitForCardReady 等待字体与两帧布局稳定，确保异步语法高亮与字体落位后再截图。
async function waitForCardReady(): Promise<void> {
  if ('fonts' in document) {
    await document.fonts.ready;
  }
  await new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  });
}

// supportsFileShare 判断当前浏览器是否支持通过系统分享面板直接发送 PNG 文件（主要覆盖移动端 PWA）。
function supportsFileShare(blob: Blob, fileName: string): boolean {
  if (typeof navigator.share !== 'function' || typeof navigator.canShare !== 'function') {
    return false;
  }
  return navigator.canShare({
    files: [new File([blob], fileName, { type: 'image/png' })],
  });
}

// ShareMessageModal 呈现无外框沉浸式分享图预览与底部悬浮磨砂胶囊操作坞；打开后静默生成并缓存 PNG Blob，确保点击分享或复制时处于同步用户手势内。
export function ShareMessageModal({
  message,
  onClose,
}: {
  message: ChatMessage;
  onClose: () => void;
}) {
  const { theme: appTheme } = useTheme();
  const [cardTheme, setCardTheme] = useState<ThemeMode>(appTheme);
  const [renderAttempt, setRenderAttempt] = useState(0);
  const [rendered, setRendered] = useState<RenderResult | null>(null);
  const [feedback, setFeedback] = useState<ActionFeedback>(null);
  const posterRef = useRef<HTMLDivElement>(null);
  const feedbackTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const renderKey = `${cardTheme}:${renderAttempt}:${message.text}`;
  const renderState = rendered?.key === renderKey ? rendered : ({ status: 'rendering' } as const);

  // 卸载时清理反馈恢复计时器，避免组件关闭后更新状态。
  useEffect(() => {
    return () => {
      if (feedbackTimerRef.current !== undefined) clearTimeout(feedbackTimerRef.current);
    };
  }, []);

  // 打开弹窗、切换卡片深浅色或点击重试时，后台渲染并缓存 2x 高清 PNG Blob。
  useEffect(() => {
    let cancelled = false;

    void (async () => {
      try {
        await waitForCardReady();
        const node = posterRef.current;
        if (cancelled || !node) return;
        const blob = await domToBlob(node, {
          type: 'image/png',
          scale: 2,
          // design-guard-allow: modern-screenshot requires explicit canvas hex matching data-share-theme
          backgroundColor: cardTheme === 'dark' ? '#0f0f12' : '#f3f3f4',
          style: {
            borderRadius: '0',
            boxShadow: 'none',
          },
        });
        if (!cancelled) {
          setRendered({ key: renderKey, status: 'ready', blob });
        }
      } catch {
        if (!cancelled) {
          setRendered({ key: renderKey, status: 'error' });
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [renderKey, cardTheme]);

  // showFeedback 展示短暂的操作结果提示并在两秒后自动复原。
  function showFeedback(next: NonNullable<ActionFeedback>) {
    setFeedback(next);
    if (feedbackTimerRef.current !== undefined) clearTimeout(feedbackTimerRef.current);
    feedbackTimerRef.current = setTimeout(() => setFeedback(null), 2200);
  }

  // copyImage 将缓存的 PNG Blob 写入系统剪贴板。
  async function copyImage() {
    if (renderState.status !== 'ready') return;
    if (typeof ClipboardItem === 'undefined' || !navigator.clipboard?.write) {
      showFeedback({ kind: 'error', message: '当前浏览器不支持复制图片，请保存 PNG' });
      return;
    }
    try {
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': renderState.blob })]);
      showFeedback({ kind: 'copied' });
    } catch {
      showFeedback({ kind: 'error', message: '复制图片失败，请保存 PNG' });
    }
  }

  // saveImage 触发本地下载 PNG 文件并立即释放临时 Object URL。
  function saveImage() {
    if (renderState.status !== 'ready') return;
    const url = URL.createObjectURL(renderState.blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = shareFileName(message.createdAt);
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    showFeedback({ kind: 'saved' });
  }

  // nativeShare 在支持文件分享的移动端浏览器上调起系统分享面板，用户主动取消时静默返回。
  async function nativeShare() {
    if (renderState.status !== 'ready') return;
    const file = new File([renderState.blob], shareFileName(message.createdAt), {
      type: 'image/png',
    });
    try {
      await navigator.share({ files: [file] });
    } catch (error) {
      if (error instanceof DOMException && error.name === 'AbortError') return;
      showFeedback({ kind: 'error', message: '调起系统分享失败，请保存 PNG' });
    }
  }

  const readyBlob = renderState.status === 'ready' ? renderState.blob : null;
  const canSystemShare =
    readyBlob !== null && supportsFileShare(readyBlob, shareFileName(message.createdAt));

  return (
    <Dialog.Root
      open
      modal
      onOpenChange={(nextOpen) => {
        if (!nextOpen) onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Backdrop
          forceRender
          className="fixed inset-0 z-50 bg-lightbox-scrim backdrop-blur-[10px]"
        />
        <Dialog.Viewport className="fixed inset-0 z-50 flex flex-col items-center justify-center overflow-hidden">
          <Dialog.Popup
            aria-label="分享为图片"
            className="relative flex size-full flex-col items-center justify-between outline-none"
          >
            {/* 右上角悬浮关闭圆钮 */}
            <button
              type="button"
              // design-guard-allow: fixed dark overlay control over lightbox scrim
              className="fixed top-[max(14px,env(safe-area-inset-top))] right-[max(14px,env(safe-area-inset-right))] z-10 grid size-8 place-items-center rounded-full border border-white/14 bg-[#18181d]/70 text-on-scrim/80 backdrop-blur-[12px] transition-[background-color,color] duration-150 ease-out hover:bg-[#27272e]/90 hover:text-on-scrim motion-reduce:transition-none [&_svg]:size-[15px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.7] [&_svg]:[stroke-linecap:round]"
              aria-label="关闭分享预览"
              title="关闭（Esc）"
              onClick={onClose}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M6 6l12 12M18 6 6 18" />
              </svg>
            </button>

            {/* 卡片预览滚动舞台：点击卡片外空白区域直接关闭 */}
            <div
              className="flex min-h-0 w-full flex-1 items-start justify-center overflow-y-auto px-4 pt-[max(56px,calc(env(safe-area-inset-top)+44px))] pb-6 scrollbar-thin-line"
              onClick={(event) => {
                if (event.target === event.currentTarget) onClose();
              }}
            >
              {/* 实际导出的 PNG 分享图画布 */}
              <div
                ref={posterRef}
                data-share-theme={cardTheme}
                className="my-auto w-[min(560px,100%)] rounded-[18px] bg-canvas p-6 text-ink shadow-[0_28px_64px_-16px_rgba(0,0,0,0.52),0_4px_16px_rgba(0,0,0,0.24),0_0_0_1px_rgba(255,255,255,0.08)] max-[520px]:p-4"
              >
                <article
                  className={`rounded-[18px] border border-line bg-surface px-[30px] pt-7 pb-[26px] max-[520px]:px-5 max-[520px]:py-5 ${
                    cardTheme === 'dark'
                      ? 'shadow-[0_1px_2px_rgba(0,0,0,0.3),0_16px_36px_-12px_rgba(0,0,0,0.5),inset_0_1px_0_rgba(255,255,255,0.05)]'
                      : 'shadow-[0_1px_2px_rgba(0,0,0,0.03),0_12px_32px_-12px_rgba(0,0,0,0.08)]'
                  }`}
                >
                  <header className="flex items-center justify-between gap-3">
                    <div className="inline-flex items-center gap-2">
                      <AetherBrandIcon className="size-[22px] rounded-[6px]" />
                      <span className="text-[14px] leading-[18px] font-semibold tracking-[-0.015em] text-ink">
                        aether
                      </span>
                    </div>
                    <time
                      dateTime={message.createdAt.toISOString()}
                      className="text-[12px] leading-4 text-ink-muted/75 tabular-nums tracking-[0.01em]"
                    >
                      {formatShareDate(message.createdAt)}
                    </time>
                  </header>

                  <div
                    className="my-[18px] h-[2px] w-6 rounded-full bg-gold/90"
                    aria-hidden="true"
                  />

                  <div className="share-card-markdown">
                    <Markdown text={message.text} isStreaming={false} />
                  </div>
                </article>
              </div>
            </div>

            {/* 底部悬浮磨砂胶囊操作坞 */}
            <div className="flex flex-none flex-col items-center gap-2 px-4 pt-1 pb-[max(20px,calc(env(safe-area-inset-bottom)+14px))]">
              {feedback?.kind === 'error' ? (
                <p
                  role="alert"
                  // design-guard-allow: fixed dark overlay feedback pill over lightbox scrim
                  className="m-0 rounded-full bg-[#18181d]/85 px-3 py-1 text-[12.5px] leading-[18px] text-error backdrop-blur-[12px]"
                >
                  {feedback.message}
                </p>
              ) : null}

              <div
                role="toolbar"
                aria-label="分享图片操作"
                // design-guard-allow: fixed dark floating toolbar over lightbox scrim
                className="inline-flex items-center gap-1.5 rounded-full border border-white/12 bg-[#18181d]/82 p-1.5 text-on-scrim shadow-[0_12px_32px_rgba(0,0,0,0.45),inset_0_1px_0_rgba(255,255,255,0.08)] backdrop-blur-[16px]"
              >
                <button
                  type="button"
                  // design-guard-allow: fixed dark toolbar icon button over lightbox scrim
                  className="grid size-[34px] place-items-center rounded-full bg-transparent p-0 text-[#d4d4d8] transition-[background-color,color] duration-150 ease-out hover:bg-white/10 hover:text-on-scrim motion-reduce:transition-none [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.7] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
                  title={cardTheme === 'dark' ? '切换为浅色卡片' : '切换为深色卡片'}
                  aria-label={cardTheme === 'dark' ? '切换为浅色卡片' : '切换为深色卡片'}
                  onClick={() => {
                    setFeedback(null);
                    setCardTheme((current) => (current === 'dark' ? 'light' : 'dark'));
                  }}
                >
                  <ThemeModeIcon theme={cardTheme} />
                </button>

                <span className="mx-0.5 h-4 w-px bg-white/14" aria-hidden="true" />

                {renderState.status === 'error' ? (
                  <button
                    type="button"
                    // design-guard-allow: fixed light primary pill on dark scrim toolbar
                    className="inline-flex h-[34px] items-center justify-center gap-1.5 rounded-full bg-[#fafafa] px-3.5 text-[13.5px] leading-[18px] font-medium whitespace-nowrap text-[#18181b] transition-[background-color,transform] duration-150 ease-out hover:bg-[#e4e4e7] active:scale-[0.97] motion-reduce:transition-none"
                    onClick={() => {
                      setFeedback(null);
                      setRenderAttempt((count) => count + 1);
                    }}
                  >
                    图片生成失败，重试
                  </button>
                ) : (
                  <>
                    <button
                      type="button"
                      disabled={renderState.status !== 'ready'}
                      // design-guard-allow: fixed light text action on dark scrim toolbar
                      className="inline-flex h-[34px] items-center justify-center gap-1.5 rounded-full bg-transparent px-3.5 text-[13.5px] leading-[18px] font-medium whitespace-nowrap text-[#f4f4f5] transition-[background-color,transform] duration-150 ease-out hover:enabled:bg-white/10 active:enabled:scale-[0.97] motion-reduce:transition-none [&_svg]:size-[14.5px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.75] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
                      onClick={() => void copyImage()}
                    >
                      {feedback?.kind === 'copied' ? (
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <path d="M5 12.5 9.5 17 19 7.5" />
                        </svg>
                      ) : (
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <rect x="9" y="9" width="11" height="11" rx="2" />
                          <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                        </svg>
                      )}
                      <span>
                        {renderState.status === 'rendering'
                          ? '生成中…'
                          : feedback?.kind === 'copied'
                            ? '已复制'
                            : '复制图片'}
                      </span>
                    </button>

                    {canSystemShare ? (
                      <button
                        type="button"
                        // design-guard-allow: fixed light text action on dark scrim toolbar
                        className="inline-flex h-[34px] items-center justify-center gap-1.5 rounded-full bg-transparent px-3.5 text-[13.5px] leading-[18px] font-medium whitespace-nowrap text-[#f4f4f5] transition-[background-color,transform] duration-150 ease-out hover:bg-white/10 active:scale-[0.97] motion-reduce:transition-none [&_svg]:size-[14.5px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.75] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
                        onClick={() => void nativeShare()}
                      >
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <path d="M12 15V4" />
                          <path d="m7.5 8.5 4.5-4.5 4.5 4.5" />
                          <path d="M5 14.5v3.5a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3.5" />
                        </svg>
                        <span>系统分享</span>
                      </button>
                    ) : null}

                    <button
                      type="button"
                      disabled={renderState.status !== 'ready'}
                      // design-guard-allow: fixed light primary pill on dark scrim toolbar
                      className="inline-flex h-[34px] items-center justify-center gap-1.5 rounded-full bg-[#fafafa] px-3.5 text-[13.5px] leading-[18px] font-medium whitespace-nowrap text-[#18181b] transition-[background-color,transform] duration-150 ease-out hover:enabled:bg-[#e4e4e7] active:enabled:scale-[0.97] motion-reduce:transition-none [&_svg]:size-[14.5px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.75] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
                      onClick={saveImage}
                    >
                      {feedback?.kind === 'saved' ? (
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <path d="M5 12.5 9.5 17 19 7.5" />
                        </svg>
                      ) : (
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <path d="M12 4v11" />
                          <path d="m7.5 10.5 4.5 4.5 4.5-4.5" />
                          <path d="M5 18.5h14" />
                        </svg>
                      )}
                      <span>{feedback?.kind === 'saved' ? '已保存' : '保存 PNG'}</span>
                    </button>
                  </>
                )}
              </div>
            </div>
          </Dialog.Popup>
        </Dialog.Viewport>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
