// 本文件基于 @base-ui/react Dialog 封装统一模态框，通过 Portal 挂载到 body 隔离父级样式继承，集中处理焦点管理、嵌套弹窗、Escape 键与遮罩收起。

import { Dialog } from '@base-ui/react/dialog';
import type { ReactNode } from 'react';

// 跨弹窗共用的 Neutral Zinc 外壳、关闭按钮与主次操作按钮 Tailwind 基元类。
export const DIALOG_SURFACE_CLASS =
  'p-0 overflow-hidden border border-line-strong rounded-[16px] bg-surface text-ink shadow-dialog';
export const DIALOG_CLOSE_CLASS =
  'grid place-items-center flex-none size-8 p-0 border-0 rounded-[8px] bg-transparent text-ink-muted transition-[background-color,color] duration-150 ease-out hover:enabled:bg-surface-muted hover:enabled:text-ink motion-reduce:transition-none [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
export const BTN_PRIMARY_CLASS =
  'inline-flex items-center justify-center h-9 px-4 py-2 rounded-[8px] border-0 bg-primary-action text-primary-action-fg text-sm font-medium leading-5 no-underline whitespace-nowrap transition-[background-color,transform] duration-150 ease-out hover:enabled:bg-primary-action-hover active:enabled:scale-[0.98] motion-reduce:transition-none';
export const BTN_SECONDARY_CLASS =
  'inline-flex items-center justify-center h-9 px-4 py-2 rounded-[8px] border border-line-strong bg-surface text-ink text-sm font-medium leading-5 no-underline whitespace-nowrap transition-[background-color,border-color,transform] duration-150 ease-out hover:enabled:bg-surface-muted active:enabled:scale-[0.98] motion-reduce:transition-none';

// ModalDialog 包装 Base UI 模态框的 Portal 隔离、焦点约束与关闭拦截，避免各浮层重复实现弹窗基础设施。
export function ModalDialog({
  open = true,
  canClose = true,
  closeOnBackdrop = true,
  className,
  backdropClassName = 'bg-dialog-backdrop backdrop-blur-[2px]',
  initialFocus,
  onKeyDown,
  ariaLabel,
  ariaLabelledBy,
  onClose,
  children,
}: {
  open?: boolean;
  canClose?: boolean;
  closeOnBackdrop?: boolean;
  className?: string;
  backdropClassName?: string;
  initialFocus?: Dialog.Popup.Props['initialFocus'];
  onKeyDown?: Dialog.Popup.Props['onKeyDown'];
  ariaLabel?: string;
  ariaLabelledBy?: string;
  onClose: () => void;
  children: ReactNode;
}) {
  return (
    <Dialog.Root
      open={open}
      modal
      disablePointerDismissal={!canClose || !closeOnBackdrop}
      onOpenChange={(nextOpen, eventDetails) => {
        if (!nextOpen) {
          if (!canClose) {
            eventDetails.cancel();
            return;
          }
          onClose();
        }
      }}
    >
      <Dialog.Portal>
        {/* forceRender 确保嵌套弹窗（如文件图片预览）也渲染各自遮罩。 */}
        <Dialog.Backdrop forceRender className={`fixed inset-0 z-50 ${backdropClassName}`} />
        <Dialog.Viewport className="fixed inset-0 z-50 flex items-center justify-center">
          <Dialog.Popup
            className={className ? `outline-none ${className}` : 'outline-none'}
            aria-label={ariaLabel}
            aria-labelledby={ariaLabelledBy}
            initialFocus={initialFocus}
            onKeyDown={onKeyDown}
          >
            {children}
          </Dialog.Popup>
        </Dialog.Viewport>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
