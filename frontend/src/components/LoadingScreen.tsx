// 本文件是首屏连接加载组件：在 HTML 预渲染外壳与 WebSocket 握手期间展示 aether 角色唤醒动画，零外部图片请求。

// 复用呼吸波纹与省略号跳动工具类，保持首屏唤醒视觉与减弱动态降级一致。
const RIPPLE_CLASS =
  'col-start-1 row-start-1 size-[84px] rounded-full border-[1.5px] border-gold/33 pointer-events-none animate-loading-ripple motion-reduce:animate-none motion-reduce:opacity-24';
const ELLIPSIS_DOT_CLASS =
  'inline-block w-[0.32em] text-center animate-loading-dot motion-reduce:animate-none';

// LoadingScreen 在应用初始化与异步页面加载期间渲染，保持唤醒阶段视觉稳定不闪屏；连接受阻时展示失败原因与手动重试入口。
export function LoadingScreen({
  error,
  onRetry,
}: {
  readonly error?: string | null;
  readonly onRetry?: () => void;
} = {}) {
  return (
    <main
      className="flex flex-1 min-h-0 w-full h-full items-center justify-center bg-forest bg-forest-glow"
      aria-busy="true"
    >
      <div
        className="flex flex-col items-center gap-[10px] select-none"
        role="status"
        aria-live="polite"
        aria-label="正在连接 aether"
      >
        <div className="grid place-items-center size-[136px]" aria-hidden="true">
          <span className="col-start-1 row-start-1 size-[104px] rounded-full bg-radial from-gold/16 from-0% to-gold/0 to-72% pointer-events-none" />
          <span className={RIPPLE_CLASS} />
          <span className={`${RIPPLE_CLASS} [animation-delay:-1.4s]`} />
          <svg
            className="col-start-1 row-start-1 size-[112px] overflow-visible"
            viewBox="0 0 120 120"
            fill="none"
          >
            <defs>
              <radialGradient id="loading-mascot-coat" cx="36%" cy="26%" r="74%">
                <stop offset="0%" stopColor="#fffaf0" />
                <stop offset="52%" stopColor="#f6d794" />
                <stop offset="86%" stopColor="#e8be6f" />
                <stop offset="100%" stopColor="#d8a855" />
              </radialGradient>
            </defs>
            <ellipse
              className="fill-forest-deep opacity-36 [transform-box:fill-box] origin-center animate-loading-shadow motion-reduce:animate-none"
              cx="60"
              cy="104"
              rx="23"
              ry="4.8"
            />
            <g className="[transform-box:fill-box] origin-bottom animate-loading-bounce motion-reduce:animate-none">
              <path
                d="M 60 22 C 75 22, 94 54, 94 78 C 94 93, 80 96, 60 96 C 40 96, 26 93, 26 78 C 26 54, 45 22, 60 22 Z"
                fill="url(#loading-mascot-coat)"
              />
              <ellipse
                cx="48"
                cy="36"
                rx="9.5"
                ry="5"
                transform="rotate(-28 48 36)"
                fill="#ffffff"
                fillOpacity="0.45"
              />
              <g className="[transform-box:fill-box] origin-center animate-loading-blink motion-reduce:animate-none">
                <circle cx="49" cy="52" r="4.1" fill="#18271e" />
                <circle cx="47.7" cy="50.6" r="1.35" fill="#fffdf6" />
                <circle cx="50.3" cy="53.2" r="0.65" fill="#fffdf6" fillOpacity="0.55" />
                <circle cx="71" cy="52" r="4.1" fill="#18271e" />
                <circle cx="69.7" cy="50.6" r="1.35" fill="#fffdf6" />
                <circle cx="72.3" cy="53.2" r="0.65" fill="#fffdf6" fillOpacity="0.55" />
              </g>
            </g>
          </svg>
        </div>
        <p
          className="inline-flex items-baseline text-on-forest-muted text-[16px] leading-[24px] tracking-[0.02em]"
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
          <div className="flex flex-col items-center gap-[10px] max-w-[320px] px-[24px] text-center">
            <p className="text-on-forest-error text-[14px] leading-[20px]" role="alert">
              {error}
            </p>
            {onRetry && (
              <button
                type="button"
                className="px-[14px] py-[6px] rounded-full border border-forest-border bg-transparent text-on-forest text-[13px] leading-[18px] cursor-pointer hover:bg-forest-hover"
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
