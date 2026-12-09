// 本文件统一封装原生 <dialog> 模态框，集中处理挂载显示、Escape 键收起、阻止关闭态与点击遮罩关闭。

import { useLayoutEffect, useRef } from 'react';
import type { ReactNode } from 'react';

// 跨弹窗共用的纸面外壳、关闭按钮与主次操作按钮 Tailwind 基元类。
export const DIALOG_SURFACE_CLASS =
  'm-auto p-0 overflow-hidden border border-line rounded-lg bg-surface text-ink shadow-dialog backdrop:bg-dialog-backdrop backdrop:backdrop-blur-[2px]';
export const DIALOG_CLOSE_CLASS =
  'grid place-items-center flex-none size-9 p-0 border-0 rounded-[10px] bg-transparent text-ink-muted transition-[background-color,color] duration-140 ease-in-out hover:enabled:bg-surface-muted hover:enabled:text-ink motion-reduce:transition-none [&_svg]:size-[18px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-2 [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
export const BTN_PRIMARY_CLASS =
  'inline-flex items-center justify-center min-h-10 px-4 py-2 rounded-[10px] border-0 bg-primary-action text-primary-action-fg text-sm font-semibold leading-5 no-underline whitespace-nowrap transition-[background-color,transform] duration-140 ease-in-out hover:enabled:bg-primary-action-hover active:enabled:scale-[0.98] motion-reduce:transition-none';
export const BTN_SECONDARY_CLASS =
  'inline-flex items-center justify-center min-h-10 px-4 py-2 rounded-[10px] border border-line-strong bg-surface-muted text-ink text-sm font-semibold leading-5 no-underline whitespace-nowrap transition-[background-color,border-color,transform] duration-140 ease-in-out hover:enabled:bg-canvas active:enabled:scale-[0.98] motion-reduce:transition-none';

// ModalDialog 包装原生模态框的焦点约束与关闭交互，避免各浮层重复实现 showModal 与关闭监听。
export function ModalDialog({
  open = true,
  canClose = true,
  closeOnBackdrop = true,
  closeOnEscape = true,
  className,
  ariaLabel,
  ariaLabelledBy,
  onClose,
  children,
}: {
  open?: boolean;
  canClose?: boolean;
  closeOnBackdrop?: boolean;
  closeOnEscape?: boolean;
  className?: string;
  ariaLabel?: string;
  ariaLabelledBy?: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);

  // 随 open 属性同步原生顶层模态状态，组件卸载时立即关闭以恢复页面交互。
  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (open && !element.open) element.showModal();
    else if (!open && element.open) element.close();
    return () => {
      if (element.open) element.close();
    };
  }, [open]);

  return (
    <dialog
      ref={dialog}
      className={className}
      aria-label={ariaLabel}
      aria-labelledby={ariaLabelledBy}
      onKeyDown={(event) => {
        // 输入法组词或嵌套子弹窗打开时，不拦截属于内层元素的 Escape 按键；远程接管控制时交由画布转发给云电脑。
        if (
          closeOnEscape &&
          event.key === 'Escape' &&
          !event.nativeEvent.isComposing &&
          event.target instanceof Element &&
          event.target.closest('dialog') === event.currentTarget
        ) {
          event.preventDefault();
          event.stopPropagation();
          if (canClose) onClose();
        }
      }}
      onCancel={(event) => {
        event.preventDefault();
        if (closeOnEscape && canClose) onClose();
      }}
      onClick={(event) => {
        if (!closeOnBackdrop || !canClose || event.target !== event.currentTarget) return;
        const rect = event.currentTarget.getBoundingClientRect();
        if (
          event.clientX < rect.left ||
          event.clientX > rect.right ||
          event.clientY < rect.top ||
          event.clientY > rect.bottom
        ) {
          onClose();
        }
      }}
    >
      {children}
    </dialog>
  );
}
