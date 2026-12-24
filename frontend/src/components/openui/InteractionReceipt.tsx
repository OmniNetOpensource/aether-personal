// 本文件提供交互卡片终态折叠回执的可展开外框：有只读详情时使用原生 details/summary 折叠展开，无补充内容时保持静态回执条。

import type { ReactNode } from 'react';

export interface InteractionReceiptProps {
  readonly title: string;
  readonly badge: string;
  readonly subtitle?: string;
  readonly children?: ReactNode;
}

// InteractionReceipt 统一表单、确认、登录与四类问答卡片折叠后的只读回执外观，确保历史卡片只能回看、不可再次提交。
export function InteractionReceipt({ title, badge, subtitle, children }: InteractionReceiptProps) {
  if (!children) {
    return (
      <div className="ui-receipt">
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{title}</span>
        <span className="ui-badge shrink-0">{badge}</span>
        {subtitle && (
          <p className="w-full text-sm leading-[21px] font-normal whitespace-pre-wrap text-ink-secondary [overflow-wrap:anywhere]">
            {subtitle}
          </p>
        )}
      </div>
    );
  }

  return (
    <details className="ui-receipt-disclosure group">
      <summary className="ui-receipt-summary">
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{title}</span>
        <span className="inline-flex shrink-0 items-center gap-2">
          <span className="ui-badge">{badge}</span>
          <svg
            aria-hidden="true"
            viewBox="0 0 16 16"
            className="size-4 shrink-0 fill-none stroke-current stroke-[1.6] text-ink-muted motion-safe:transition-transform motion-safe:duration-[160ms] group-open:rotate-180"
          >
            <path d="m3 6 5 5 5-5" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        </span>
        {subtitle && (
          <p className="w-full text-sm leading-[21px] font-normal whitespace-pre-wrap text-ink-secondary [overflow-wrap:anywhere]">
            {subtitle}
          </p>
        )}
      </summary>
      <div className="ui-receipt-body">{children}</div>
    </details>
  );
}
