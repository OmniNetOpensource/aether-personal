// 本文件提供凭据和表单请求共用的折叠外壳，输入草稿与提交逻辑由各自的抽屉管理。

import { useState, type ReactNode } from 'react';

// RequestDrawer 折叠时保留子表单，避免丢失输入和控件状态。
export function RequestDrawer({
  kind,
  title,
  badge,
  submitting,
  onCancel,
  children,
}: {
  kind: '登录' | '表单';
  title: string;
  badge: string;
  submitting: boolean;
  onCancel: () => Promise<void>;
  children: ReactNode;
}) {
  const [collapsed, setCollapsed] = useState(false);
  const login = kind === '登录';
  const toggleLabel = `${collapsed ? '展开' : '收起'}${kind}抽屉`;

  // 提交或取消尚未完成时锁定折叠状态。
  const toggleCollapsed = () => {
    if (submitting) return;
    setCollapsed((prev) => !prev);
  };

  const ghostBtnClass =
    'appearance-none border border-transparent bg-transparent text-ink-secondary font-[inherit] text-xs font-[550] h-7 px-[9px] rounded-full inline-flex items-center gap-1 cursor-pointer transition-[background-color,color] duration-140 ease-in-out hover:enabled:bg-surface-muted hover:enabled:text-ink disabled:opacity-48 disabled:cursor-default motion-reduce:transition-none';

  return (
    <section
      className={`relative z-[1] pointer-events-auto mx-3.5 max-[600px]:mx-2 bg-drawer-surface border border-b-0 border-bubble-border rounded-t-[18px] shadow-drawer flex flex-col text-ink transition-[padding,background-color] duration-180 ease-out motion-reduce:transition-none ${
        collapsed
          ? 'pt-1.5 px-3.5 pb-[22px]'
          : 'pt-2 px-4 pb-[26px] max-[600px]:px-3 max-[600px]:pb-6'
      }`}
      aria-label={title}
    >
      <button
        type="button"
        className="group/handle appearance-none border-0 bg-transparent w-full flex justify-center pb-1.5 cursor-pointer disabled:cursor-default"
        disabled={submitting}
        aria-label={toggleLabel}
        title={toggleLabel}
        onClick={toggleCollapsed}
      >
        <span
          className={`w-[34px] h-[3.5px] rounded-full bg-drawer-handle transition-[background-color,width] duration-140 ease-in-out motion-reduce:transition-none${
            !submitting ? ' group-hover/handle:bg-drawer-handle-hover group-hover/handle:w-11' : ''
          }`}
          aria-hidden="true"
        />
      </button>

      <div className="flex items-center justify-between gap-2.5">
        <button
          type="button"
          className="appearance-none border-0 bg-transparent p-0 m-0 flex items-center gap-[9px] min-w-0 flex-1 text-left cursor-pointer text-inherit font-[inherit] disabled:cursor-default"
          disabled={submitting}
          aria-expanded={!collapsed}
          onClick={toggleCollapsed}
        >
          <span
            className="size-7 shrink-0 rounded-sm bg-ft-default-bg text-ft-default-fg grid place-items-center"
            aria-hidden="true"
          >
            <svg
              className="size-[15px] fill-none stroke-current stroke-2 [stroke-linecap:round] [stroke-linejoin:round]"
              viewBox="0 0 24 24"
            >
              {login ? (
                <>
                  <rect x="4" y="11" width="16" height="10" rx="2.5" />
                  <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
                </>
              ) : (
                <>
                  <rect x="4" y="3" width="16" height="18" rx="2.5" />
                  <path d="M8 8h8M8 12h8M8 16h5" />
                </>
              )}
            </svg>
          </span>
          <span className="min-w-0 flex flex-wrap items-center gap-[7px]">
            <span className="m-0 text-[16px] leading-6 font-[650] text-ink">{title}</span>
            <span
              className={
                login
                  ? 'font-mono text-[12.5px] leading-4 px-2 py-[1px] rounded-full bg-surface border border-line text-ink-secondary'
                  : 'text-[12.5px] leading-4 px-2 py-px rounded-full bg-surface border border-line text-ink-secondary'
              }
            >
              {badge}
            </span>
            {collapsed && (
              <span className="text-xs text-ink-muted">
                {login ? '· 点击展开填写' : '· 已收起，点击展开填写'}
              </span>
            )}
          </span>
        </button>

        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            className={ghostBtnClass}
            disabled={submitting}
            onClick={toggleCollapsed}
          >
            <span>{collapsed ? '展开' : '收起'}</span>
            <svg
              className={`size-3.5 fill-none stroke-current stroke-2 [stroke-linecap:round] [stroke-linejoin:round] transition-transform duration-180 ease-out motion-reduce:transition-none${
                collapsed ? ' rotate-180' : ''
              }`}
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
          <button
            type="button"
            className={ghostBtnClass}
            disabled={submitting}
            onClick={() => void onCancel()}
          >
            取消
          </button>
        </div>
      </div>

      <div
        className={`grid transition-[grid-template-rows,opacity] duration-180 ease-out motion-reduce:transition-none ${
          collapsed ? 'grid-rows-[0fr] opacity-0' : 'grid-rows-[1fr] opacity-100'
        }`}
        aria-hidden={collapsed}
      >
        <div className="overflow-hidden">{children}</div>
      </div>
    </section>
  );
}
