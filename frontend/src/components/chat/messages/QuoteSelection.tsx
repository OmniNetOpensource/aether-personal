// 本文件负责选中一条消息的可见正文后的引用入口、极简批注浮层，以及引用位置的记录与回看高亮；位置只依赖标成正文的文字。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { RefObject } from 'react';
import type { MessageQuote } from '../../../lib/messageAttachments.js';

const quotePopoverMaxWidth = 380;
const quotePopoverViewportMargin = 12;
const quotePopoverMaxHeight = 120;

// quoteTextNodes 只收集可引用的正文，跳过账号、未提交的表单草稿、工具栏和公式隐藏文本。
function quoteTextNodes(root: Element): Text[] {
  const nodes: Text[] = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  let node = walker.nextNode();
  while (node) {
    if (
      node instanceof Text &&
      node.parentElement?.closest('[data-quote-text]') &&
      !node.parentElement.closest(
        'button, header, [data-credential], [data-form-draft], .katex-mathml, [hidden], [aria-hidden="true"]',
      )
    )
      nodes.push(node);
    node = walker.nextNode();
  }
  return nodes;
}

// clampPopoverLeft 确保居中定位的极简浮层在桌面与窄屏下都不超出视口左右安全边距。
function clampPopoverLeft(centerX: number): number {
  const width = Math.min(window.innerWidth - quotePopoverViewportMargin * 2, quotePopoverMaxWidth);
  const half = width / 2;
  return Math.round(
    Math.min(
      window.innerWidth - quotePopoverViewportMargin - half,
      Math.max(quotePopoverViewportMargin + half, centerX),
    ),
  );
}

// QuoteCommentPopover 提供只含自增高 textarea 与提交按钮的极简浮层，供选区新建引用与点击托盘引用卡再编辑共用。
export function QuoteCommentPopover({
  left,
  top,
  placement,
  initialValue = '',
  ariaLabel = '输入引用批注',
  onSubmit,
  onClose,
}: {
  left: number;
  top: number;
  placement: 'above' | 'below';
  initialValue?: string;
  ariaLabel?: string;
  onSubmit: (comment: string) => void;
  onClose: () => void;
}) {
  const [value, setValue] = useState(initialValue);
  const [clampedLeft, setClampedLeft] = useState(() => clampPopoverLeft(left));
  const formRef = useRef<HTMLFormElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    const syncPosition = () => setClampedLeft(clampPopoverLeft(left));
    syncPosition();
    window.addEventListener('resize', syncPosition);
    return () => window.removeEventListener('resize', syncPosition);
  }, [left]);

  // 挂载后自动聚焦并将光标移到末尾，同时按内容撑开初始高度。
  useLayoutEffect(() => {
    const textarea = textareaRef.current;
    if (!textarea) return;
    textarea.focus({ preventScroll: true });
    textarea.setSelectionRange(textarea.value.length, textarea.value.length);
  }, []);

  useLayoutEffect(() => {
    const textarea = textareaRef.current;
    if (!textarea) return;
    textarea.style.height = 'auto';
    textarea.style.height = `${Math.min(textarea.scrollHeight, quotePopoverMaxHeight)}px`;
  }, [value]);

  // 点击浮层外部或按下 Escape 时直接关闭，不留额外按钮干扰视觉。
  useEffect(() => {
    const closeOnOutside = (event: PointerEvent) => {
      if (event.target instanceof Node && !formRef.current?.contains(event.target)) {
        onClose();
      }
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        onClose();
      }
    };
    document.addEventListener('pointerdown', closeOnOutside);
    document.addEventListener('keydown', closeOnEscape);
    return () => {
      document.removeEventListener('pointerdown', closeOnOutside);
      document.removeEventListener('keydown', closeOnEscape);
    };
  }, [onClose]);

  const submit = () => {
    onSubmit(value.trim());
  };

  return (
    <form
      ref={formRef}
      className={`pointer-events-auto fixed z-30 flex w-[min(calc(100vw-24px),380px)] -translate-x-1/2 items-end gap-[6px] rounded-lg border border-line bg-surface py-[6px] pr-[6px] pl-[14px] text-ink shadow-popover transition-shadow duration-[140ms] ease-in-out focus-within:shadow-popover-focus motion-reduce:transition-none ${
        placement === 'above' ? 'translate-y-[calc(-100%-12px)]' : 'translate-y-[12px]'
      }`}
      style={{ left: clampedLeft, top }}
      aria-label={ariaLabel}
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      <textarea
        ref={textareaRef}
        className="max-h-[120px] min-h-[26px] min-w-0 flex-1 resize-none overflow-y-auto border-0 bg-transparent py-1 font-sans text-[16px] leading-[26px] text-ink outline-none placeholder:text-ink-muted focus-visible:outline-0 scrollbar-thin-line"
        rows={1}
        value={value}
        aria-label={ariaLabel}
        placeholder="输入对这段引文的说明…"
        onChange={(event) => setValue(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (
            event.key === 'Enter' &&
            !event.shiftKey &&
            !event.nativeEvent.isComposing &&
            event.keyCode !== 229
          ) {
            event.preventDefault();
            submit();
          }
        }}
      />
      <button
        type="submit"
        className="grid size-[32px] shrink-0 place-items-center rounded-full bg-gold p-0 text-on-gold focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:outline-offset-2 [&_svg]:block [&_svg]:size-[17px]"
        aria-label="插入引用"
        title="插入引用（Enter）"
      >
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2.2"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="M12 19V5m-6 6 6-6 6 6" />
        </svg>
      </button>
    </form>
  );
}

interface PendingSelection {
  readonly quote: MessageQuote;
  readonly left: number;
  readonly top: number;
  readonly bottom: number;
}

interface ComposingQuote {
  readonly quote: MessageQuote;
  readonly left: number;
  readonly top: number;
  readonly placement: 'above' | 'below';
}

// QuoteSelection 只允许同一条消息内的选择；点「引用」后原地展开极简批注浮层，期间临时高亮所选原文。
export function QuoteSelection({
  container,
  onQuote,
}: {
  container: RefObject<HTMLDivElement | null>;
  onQuote: (quote: MessageQuote) => void;
}) {
  const [selection, setSelection] = useState<PendingSelection | null>(null);
  const [composing, setComposing] = useState<ComposingQuote | null>(null);
  const composingOpen = composing !== null;

  useEffect(() => {
    if (composingOpen) return;
    const update = () => {
      const selected = window.getSelection();
      if (!selected || selected.isCollapsed || selected.rangeCount === 0) return setSelection(null);
      const range = selected.getRangeAt(0);
      const element = container.current;
      if (!element) return setSelection(null);
      // 整段选择的终点可能落在正文外；按实际选中的文字判断归属，忽略段尾空白。
      const selectedNodes = quoteTextNodes(element).filter((node) => {
        if (!range.intersectsNode(node)) return false;
        const start = range.startContainer === node ? range.startOffset : 0;
        const end = range.endContainer === node ? range.endOffset : node.length;
        return node.data.slice(start, end).trim().length > 0;
      });
      const body = selectedNodes[0]?.parentElement?.closest('[data-quote-body]');
      if (
        !body ||
        selectedNodes.some((node) => node.parentElement?.closest('[data-quote-body]') !== body)
      )
        return setSelection(null);
      const messageId = body.getAttribute('data-message-id');
      if (!messageId) return setSelection(null);
      const nodes = quoteTextNodes(body);
      let offset = 0,
        from: number | undefined,
        to = 0;
      for (const node of nodes) {
        if (range.intersectsNode(node)) {
          const start = range.startContainer === node ? range.startOffset : 0;
          const end = range.endContainer === node ? range.endOffset : node.length;
          if (end > start) {
            from ??= offset + start;
            to = offset + end;
          }
        }
        offset += node.length;
      }
      if (from === undefined) return setSelection(null);
      const text = nodes
        .map((node) => node.data)
        .join('')
        .slice(from, to);
      if (!text.trim()) return setSelection(null);
      // 锚点是选区外接矩形的上边中点；样式再把按钮水平居中并抬到选区上方。
      const rect = range.getBoundingClientRect();
      const center = rect.left + rect.width / 2;
      const left = Math.round(Math.min(window.innerWidth - 48, Math.max(48, center)));
      const top = Math.round(Math.max(80, rect.top));
      const bottom = Math.round(rect.bottom);
      setSelection((current) =>
        current &&
        current.left === left &&
        current.top === top &&
        current.bottom === bottom &&
        current.quote.message_id === messageId &&
        current.quote.start === from &&
        current.quote.end === to &&
        current.quote.text === text
          ? current
          : { quote: { text, message_id: messageId, start: from, end: to }, left, top, bottom },
      );
    };
    // 滚动和窗口尺寸变化时重算锚点，按钮跟着选区移动；批注浮层打开后不因聚焦变化清空。
    let frame = 0;
    const reposition = () => {
      const selected = window.getSelection();
      if (!selected || selected.isCollapsed || selected.rangeCount === 0) return;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(update);
    };
    document.addEventListener('selectionchange', update);
    window.addEventListener('resize', reposition);
    const element = container.current;
    element?.addEventListener('scroll', reposition, { passive: true });
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener('selectionchange', update);
      window.removeEventListener('resize', reposition);
      element?.removeEventListener('scroll', reposition);
    };
  }, [container, composingOpen]);

  // 浮层关闭或组件卸载时清除临时选区高亮，避免页面残留底色。
  useEffect(() => {
    if (!composing && 'highlights' in CSS) {
      CSS.highlights.delete('quote-draft');
    }
    return () => {
      if ('highlights' in CSS) CSS.highlights.delete('quote-draft');
    };
  }, [composing]);

  const openComposer = () => {
    if (!selection) return;
    const selected = window.getSelection();
    if (
      selected &&
      selected.rangeCount > 0 &&
      'highlights' in CSS &&
      typeof Highlight !== 'undefined'
    ) {
      CSS.highlights.set('quote-draft', new Highlight(selected.getRangeAt(0).cloneRange()));
    }
    const placement = selection.top < 110 ? 'below' : 'above';
    setComposing({
      quote: selection.quote,
      left: selection.left,
      top: placement === 'below' ? selection.bottom : selection.top,
      placement,
    });
    setSelection(null);
    selected?.removeAllRanges();
  };

  if (composing) {
    return (
      <QuoteCommentPopover
        left={composing.left}
        top={composing.top}
        placement={composing.placement}
        onSubmit={(comment) => {
          onQuote(comment ? { ...composing.quote, comment } : composing.quote);
          setComposing(null);
        }}
        onClose={() => setComposing(null)}
      />
    );
  }

  if (!selection) return null;
  return (
    <button
      type="button"
      className="group fixed z-20 -translate-x-1/2 translate-y-[calc(-100%-28px)] rounded-[11px] border-0 bg-transparent p-0 whitespace-nowrap select-none"
      style={{ left: selection.left, top: selection.top }}
      onPointerDown={(event) => event.preventDefault()}
      onClick={openComposer}
    >
      <span
        className="absolute inset-0 rounded-[9px] bg-keycap-edge shadow-keycap transition-shadow duration-[100ms] ease-in-out group-active:shadow-keycap-active motion-reduce:transition-none" // enter-guard-allow: 3D keycap edge layer behind keycap face
        aria-hidden="true"
      />
      <span className="relative inline-flex -translate-y-[3px] items-center gap-[6px] rounded-[9px] bg-keycap-face px-[12px] py-[6px] text-[14px] leading-[1.3] font-semibold text-keycap-fg shadow-[inset_0_1px_0_rgb(255_255_255/25%),inset_0_-1px_2px_rgb(0_0_0/16%)] transition-[translate,transform,filter] duration-[100ms] ease-[cubic-bezier(0.2,0.8,0.2,1)] group-hover:-translate-y-[4px] group-hover:brightness-[1.05] group-active:-translate-y-[1px] motion-reduce:transition-none">
        <svg
          className="size-[12px] shrink-0"
          viewBox="0 0 24 24"
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M10 5H3v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Zm11 0h-7v7h4c0 2-1 3-3 4v3c4-1 6-4 6-8V5Z" />
        </svg>
        <span>引用</span>
      </span>
    </button>
  );
}

// highlightQuote 按引用范围定位长消息中的原文；不支持文本高亮时仍滚动到对应文字并提示整条消息。
export function highlightQuote(
  body: HTMLElement,
  quote: MessageQuote,
  viewport: HTMLElement,
): () => void {
  const nodes = quoteTextNodes(body);
  body.setAttribute('data-quote-target', '');
  const ranges: Range[] = [];
  if (
    nodes
      .map((node) => node.data)
      .join('')
      .slice(quote.start, quote.end) === quote.text
  ) {
    let offset = 0;
    for (const node of nodes) {
      const start = Math.max(0, quote.start - offset),
        end = Math.min(node.length, quote.end - offset);
      if (end > start) {
        const range = document.createRange();
        range.setStart(node, start);
        range.setEnd(node, end);
        ranges.push(range);
      }
      offset += node.length;
    }
  }
  let highlight: Highlight | undefined;
  if ('highlights' in CSS && typeof Highlight !== 'undefined') {
    highlight = new Highlight(...ranges);
    CSS.highlights.set('quote-source', highlight);
  }
  // 按引用首段的矩形滚动，避免很长的正文按整条消息居中后，引用仍在屏幕外。
  const target = ranges[0]?.getBoundingClientRect() ?? body.getBoundingClientRect();
  viewport.scrollBy({
    top:
      target.top -
      viewport.getBoundingClientRect().top -
      (viewport.clientHeight - target.height) / 2,
    behavior: 'instant',
  });
  return () => {
    body.removeAttribute('data-quote-target');
    if (highlight && 'highlights' in CSS && CSS.highlights.get('quote-source') === highlight) {
      CSS.highlights.delete('quote-source');
    }
  };
}
