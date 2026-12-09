// 本文件是首屏连接加载组件：在 HTML 预渲染外壳与 WebSocket 握手期间展示 aether 品牌图标与克制呼吸环。

import { AetherBrandIcon } from './AetherBrandIcon.js';

const RIPPLE_CLASS =
  'col-start-1 row-start-1 size-[76px] rounded-[22px] border border-line-strong pointer-events-none animate-loading-ripple motion-reduce:animate-none motion-reduce:opacity-30';
const ELLIPSIS_DOT_CLASS =
  'inline-block w-[0.32em] text-center animate-loading-dot motion-reduce:animate-none';

// LoadingScreen 在应用初始化与异步页面加载期间渲染，保持 Neutral Zinc 首屏稳定不闪屏；连接受阻时展示失败原因与手动重试入口。
export function LoadingScreen({
  error,
  onRetry,
}: {
  readonly error?: string | null;
  readonly onRetry?: () => void;
} = {}) {
  return (
    <main
      className="flex flex-1 min-h-0 w-full h-full items-center justify-center bg-forest"
      aria-busy="true"
    >
      <div
        className="flex flex-col items-center gap-3 select-none"
        role="status"
        aria-live="polite"
        aria-label="正在连接 aether"
      >
        <div className="grid place-items-center size-[112px]" aria-hidden="true">
          <span className={RIPPLE_CLASS} />
          <span className={`${RIPPLE_CLASS} [animation-delay:-1.2s]`} />
          <div className="col-start-1 row-start-1 animate-loading-bounce motion-reduce:animate-none">
            <AetherBrandIcon className="size-16 rounded-[18px]" />
          </div>
        </div>
        <p
          className="inline-flex items-baseline text-ink-muted text-sm leading-[22px] font-medium"
          aria-hidden="true"
        >
          正在连接
          <span>
            <span className={ELLIPSIS_DOT_CLASS}>.</span>
            <span className={`${ELLIPSIS_DOT_CLASS} [animation-delay:0.2s]`}>.</span>
            <span className={`${ELLIPSIS_DOT_CLASS} [animation-delay:0.4s]`}>.</span>
          </span>
        </p>
        {error && (
          <div className="flex flex-col items-center gap-2.5 max-w-[320px] px-6 text-center">
            <p className="text-error text-sm leading-5" role="alert">
              {error}
            </p>
            {onRetry && (
              <button
                type="button"
                className="h-8 px-3.5 rounded-full border border-line-strong bg-surface text-ink text-xs font-medium cursor-pointer transition-colors hover:bg-surface-muted"
                onClick={onRetry}
              >
                立即重试
              </button>
            )}
          </div>
        )}
      </div>
    </main>
  );
}
