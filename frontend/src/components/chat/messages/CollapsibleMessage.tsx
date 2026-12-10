// 本文件为用户和助手消息提供按实际高度折叠与展开的正文容器，保留完整内容、引用位置与普通滚动容器的收起按钮锚定。

import { useId, useLayoutEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';

// 折叠阈值按渲染高度计算，文字换行、代码块和图片都计入正文。
const collapsedMessageHeight = 360;

// CollapsibleMessage 负责正文测量与折叠切换；展开状态由列表按消息 ID 保存，避免虚拟行卸载后丢失。
export function CollapsibleMessage({
  expanded,
  onExpandedChange,
  variant = 'assistant',
  disableCollapse = false,
  footerActions,
  footerMeta,
  children,
}: {
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
  variant?: 'assistant' | 'user';
  disableCollapse?: boolean;
  footerActions?: ReactNode;
  footerMeta?: ReactNode;
  children: ReactNode;
}) {
  const clip = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const toggleButton = useRef<HTMLButtonElement>(null);
  const collapseButtonTop = useRef<number | null>(null);
  const bodyId = useId();
  const [overflows, setOverflows] = useState(false);

  // 测量不受外层裁切影响的完整正文；图片加载、代码高亮和窗口换行后重新判断。
  useLayoutEffect(() => {
    const element = body.current;
    if (!element) return;
    const measure = () => {
      setOverflows(element.getBoundingClientRect().height > collapsedMessageHeight);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // 历史上下文窗口使用普通滚动容器：收起后按点击前按钮距视口顶部的位置补齐 scrollTop，让按钮和下方内容停在原位。
  // 主聊天列表的展开与收起锚定由 ChatMessageList 里的 TanStack Virtual 同帧处理，不在这里重复改 scrollTop。
  useLayoutEffect(() => {
    const previousButtonTop = collapseButtonTop.current;
    collapseButtonTop.current = null;
    if (expanded || previousButtonTop === null) return;
    const button = toggleButton.current;
    const viewport = clip.current?.closest<HTMLElement>(
      '[data-history-context-viewport], .history-context-viewport',
    );
    if (!button || !viewport) return;
    const currentButtonTop =
      button.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
    const delta = currentButtonTop - previousButtonTop;
    if (Math.abs(delta) >= 0.5) viewport.scrollTop += delta;
  }, [expanded]);

  // 首次挂载就限制未展开的高度，避免虚拟列表先量全文、再因折叠反复移动与重挂载；流式输出中禁用折叠。
  const effectiveExpanded = disableCollapse || expanded;
  const collapsed = !disableCollapse && overflows && !expanded;
  const collapsedFadeClass =
    "overflow-clip after:pointer-events-none after:absolute after:inset-x-0 after:bottom-0 after:h-[64px] after:content-['']"; // enter-guard-allow: bottom gradient fade overlay inside clipped collapsible message body
  const toggleControl =
    !disableCollapse && overflows ? (
      <button
        ref={toggleButton}
        type="button"
        className={`inline-flex items-center border-0 bg-transparent p-0 font-sans text-[13.5px] leading-5 font-medium whitespace-nowrap text-ink-muted transition-colors duration-[140ms] ease-out hover:text-ink pointer-coarse:min-h-[32px] motion-reduce:transition-none ${
          variant === 'user' ? 'self-start' : ''
        }`}
        aria-expanded={expanded}
        aria-controls={bodyId}
        onClick={() => {
          if (expanded) {
            const viewport = clip.current?.closest<HTMLElement>(
              '[data-history-context-viewport], .history-context-viewport',
            );
            const button = toggleButton.current;
            if (viewport && button) {
              collapseButtonTop.current =
                button.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
            }
          }
          onExpandedChange(!expanded);
        }}
      >
        {expanded ? '收起' : '展开全文'}
      </button>
    ) : null;

  return (
    <>
      <div
        id={bodyId}
        ref={clip}
        className={`relative${
          collapsed
            ? ` ${collapsedFadeClass} ${
                variant === 'user'
                  ? 'after:bg-collapse-fade-user'
                  : 'after:bg-collapse-fade-surface'
              }`
            : ''
        }`}
        style={
          !effectiveExpanded ? { maxHeight: collapsedMessageHeight, overflow: 'clip' } : undefined
        }
        onFocusCapture={(event) => {
          // 键盘移到被裁切的链接或附件时展开正文，让获得焦点的内容始终可见。
          const focused = event.target.getBoundingClientRect();
          const visible = event.currentTarget.getBoundingClientRect();
          if (collapsed && (focused.bottom > visible.bottom || focused.top < visible.top)) {
            onExpandedChange(true);
          }
        }}
      >
        <div className="flow-root" ref={body}>
          {children}
        </div>
      </div>
      {variant === 'assistant' ? (
        footerActions || toggleControl || footerMeta ? (
          <div className="mt-1.5 flex flex-wrap items-center gap-x-0.5 gap-y-1.5">
            {footerActions}
            {footerActions && (toggleControl || footerMeta) ? (
              <span className="mx-1.5 h-3 w-px shrink-0 bg-line" aria-hidden="true" />
            ) : null}
            {toggleControl}
            {toggleControl && footerMeta ? (
              <span
                className="mx-1.5 text-[12px] leading-4 text-ink-muted/55 select-none"
                aria-hidden="true"
              >
                ·
              </span>
            ) : null}
            {footerMeta}
          </div>
        ) : null
      ) : toggleControl ? (
        <div className="mt-2 flex items-center">{toggleControl}</div>
      ) : null}
    </>
  );
}
