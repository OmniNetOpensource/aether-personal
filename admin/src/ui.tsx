// 本文件是管理看板的共用小组件：列表搜索、阅读模式、空状态、轻量 ID 复制按钮，以及默认直展、仅超长时柔和截断的 Clampable 容器。

import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';

const clampHeights: Record<'prose' | 'code', number> = {
  prose: 168,
  code: 156,
};

// 超长内容使用 mask-image 柔和渐隐截断，适配任意浅深表面，无需绝对定位遮罩层。
const clampMaskClasses: Record<'prose' | 'code', string> = {
  prose:
    'max-h-[168px] overflow-hidden [-webkit-mask-image:linear-gradient(to_bottom,black_64%,transparent_100%)] [mask-image:linear-gradient(to_bottom,black_64%,transparent_100%)]',
  code: 'max-h-[156px] overflow-hidden [-webkit-mask-image:linear-gradient(to_bottom,black_64%,transparent_100%)] [mask-image:linear-gradient(to_bottom,black_64%,transparent_100%)]',
};

// Empty 是列表为空或尚未选择账号时的占位说明。
export function Empty({ title, description }: { title: string; description: string }) {
  return (
    <div className="rounded-[14px] border border-card-border bg-surface px-6 py-14 text-center text-ink-muted shadow-card">
      <h3 className="text-[15px] font-semibold text-ink">{title}</h3>
      <p className="mt-2 text-[13px] leading-[1.7]">{description}</p>
    </div>
  );
}

// CopyButton 将原始 ID、提交哈希或代码文本收进轻量按钮，点击直接写入剪贴板。
export function CopyButton({
  label,
  value,
  notify,
  title = value,
  ariaLabel = `复制${label}`,
  className = 'rounded-[5px] bg-transparent px-[6px] py-[2px] text-[12px] text-ink-muted transition-[background-color,color] duration-[120ms] hover:bg-source-chip-bg hover:text-ink motion-reduce:transition-none',
}: {
  label: string;
  value: string;
  notify: (message: string) => void;
  title?: string;
  ariaLabel?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  // 选中复制必须发生在点击当次，不能等 Clipboard API 异步失败后再做。页面没有焦点时直接走这条。
  function copy() {
    const copySelection = () => {
      const area = document.createElement('textarea');
      area.value = value;
      area.setAttribute('readonly', '');
      area.style.position = 'fixed';
      area.style.left = '-9999px';
      document.body.append(area);
      area.select();
      const ok = document.execCommand('copy');
      area.remove();
      return ok;
    };
    const finish = (ok: boolean) => {
      if (!ok) {
        notify('无法写入剪贴板，请稍后重试');
        return;
      }
      setCopied(true);
      if (timer.current) clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 1200);
    };
    if (!navigator.clipboard?.writeText || !document.hasFocus()) {
      finish(copySelection());
      return;
    }
    navigator.clipboard.writeText(value).then(
      () => finish(true),
      () => finish(copySelection()),
    );
  }

  return (
    <button type="button" className={className} title={title} aria-label={ariaLabel} onClick={copy}>
      {copied ? '已复制' : label}
    </button>
  );
}

// Clampable 默认完整展示内容，仅当真实渲染高度超出阈值时渐隐截断并提供「展开全部 / 收起」；展开状态跨自动刷新保持。
export function Clampable({
  storageKey,
  variant = 'prose',
  openState,
  children,
}: {
  storageKey: string;
  variant?: 'prose' | 'code';
  openState: Map<string, boolean>;
  children: ReactNode;
}) {
  const innerRef = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(() => openState.get(storageKey) ?? false);
  const [overflows, setOverflows] = useState(false);

  useLayoutEffect(() => {
    const el = innerRef.current;
    if (!el) return;
    const limit = clampHeights[variant];
    const measure = () => {
      setOverflows(el.scrollHeight > limit + 8);
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [variant, children]);

  const toggle = () => {
    const next = !expanded;
    openState.set(storageKey, next);
    setExpanded(next);
  };

  const clamped = overflows && !expanded;

  return (
    <>
      <div>
        <div ref={innerRef} className={clamped ? clampMaskClasses[variant] : undefined}>
          {children}
        </div>
      </div>
      {overflows ? (
        <button
          type="button"
          className="mt-[6px] inline-flex items-center bg-transparent py-[2px] text-[12.5px] font-medium text-accent-text hover:underline"
          onClick={toggle}
        >
          {expanded ? '收起' : '展开全部'}
        </button>
      ) : null}
    </>
  );
}

// SearchField 复用搜索图标和受控输入，筛选或提交时机仍由页面决定。
export function SearchField({
  value,
  onChange,
  placeholder,
  label,
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  label: string;
}) {
  return (
    <>
      <svg
        className="pointer-events-none absolute left-2.5 size-3.5 text-ink-muted"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <circle cx="11" cy="11" r="8" />
        <path d="m21 21-4.3-4.3" />
      </svg>
      <input
        type="search"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        aria-label={label}
        className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
      />
    </>
  );
}

// 阅读模式由各页持有，切换文件时保留当前选择。
export type ReaderMode = 'rendered' | 'source';

// ReaderModeSwitch 在渲染内容和原始文本之间切换。
export function ReaderModeSwitch({
  mode,
  onChange,
}: {
  mode: ReaderMode;
  onChange: (mode: ReaderMode) => void;
}) {
  return (
    <div
      className="inline-flex h-[28px] items-center gap-[2px] rounded-[8px] border border-card-border bg-tab-track p-[2px]"
      role="group"
      aria-label="阅读模式"
    >
      {(['rendered', 'source'] as const).map((choice) => (
        <button
          key={choice}
          type="button"
          aria-pressed={mode === choice}
          onClick={() => onChange(choice)}
          className={`h-[22px] rounded-[6px] px-2 text-[11.5px] font-medium transition-colors duration-[120ms] ${
            mode === choice
              ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
              : 'text-ink-muted hover:text-ink'
          }`}
        >
          {choice === 'rendered' ? '渲染' : '源码'}
        </button>
      ))}
    </div>
  );
}

// formatShortChars 在列表中紧凑显示字符数。
export function formatShortChars(chars: number): string {
  if (chars < 1000) return String(chars);
  return `${(chars / 1000).toFixed(1)}k`;
}
