// 本文件提供带明文/密文切换按钮的共享密码输入组件，供登录注册页与账号设置弹窗复用。

import { useState } from 'react';

// PasswordInputProps 定义密码输入框的受控值、自动填充模式与容器样式类。
export interface PasswordInputProps {
  readonly id: string;
  readonly value: string;
  readonly onChange: (value: string) => void;
  readonly placeholder: string;
  readonly ariaLabel: string;
  readonly autoComplete: 'current-password' | 'new-password';
  readonly className?: string;
  readonly maxLength?: number;
  readonly required?: boolean;
  readonly disabled?: boolean;
}

// PasswordInput 用弹性布局将输入框与显隐切换按钮并排放置，兼容系统密码管理器填充且不遮挡输入文字。
export function PasswordInput({
  id,
  value,
  onChange,
  placeholder,
  ariaLabel,
  autoComplete,
  className = '',
  maxLength = 128,
  required = false,
  disabled = false,
}: PasswordInputProps) {
  const [visible, setVisible] = useState(false);

  return (
    <div
      className={`flex w-full items-center rounded-xl border border-line-strong bg-canvas transition-[border-color,box-shadow] duration-150 motion-reduce:transition-none focus-within:border-forest-border focus-within:shadow-focus-ring ${className}`.trim()}
    >
      <input
        id={id}
        className="h-full min-w-0 flex-1 border-0 bg-transparent px-4 text-[16px] text-ink placeholder:text-ink-muted focus:outline-none focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60"
        type={visible ? 'text' : 'password'}
        placeholder={placeholder}
        aria-label={ariaLabel}
        autoComplete={autoComplete}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        value={value}
        maxLength={maxLength}
        required={required}
        disabled={disabled}
        onChange={(event) => onChange(event.target.value)}
      />
      <button
        type="button"
        className="mr-1.5 inline-flex size-8 shrink-0 items-center justify-center rounded-lg bg-transparent text-ink-muted transition-colors duration-150 motion-reduce:transition-none hover:enabled:bg-surface-muted hover:enabled:text-ink focus-visible:outline-2 focus-visible:outline-gold disabled:opacity-50"
        aria-label={visible ? '隐藏密码' : '显示密码'}
        aria-pressed={visible}
        disabled={disabled}
        onClick={() => setVisible((current) => !current)}
      >
        {visible ? (
          <svg
            className="size-[18px] fill-none stroke-current stroke-[1.8]"
            viewBox="0 0 24 24"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
          >
            <path d="M3 3l18 18" />
            <path d="M10.6 10.7a3 3 0 0 0 4.2 4.2" />
            <path d="M9.9 5.1A10.7 10.7 0 0 1 12 4.9c5.3 0 9.1 4.1 10 7.1a12 12 0 0 1-3.3 4.7" />
            <path d="M6.6 6.7A12.4 12.4 0 0 0 2 12c.9 3 4.7 7.1 10 7.1 1.7 0 3.2-.4 4.5-1.1" />
          </svg>
        ) : (
          <svg
            className="size-[18px] fill-none stroke-current stroke-[1.8]"
            viewBox="0 0 24 24"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
          >
            <path d="M2 12c.9-3 4.7-7.1 10-7.1S21.1 9 22 12c-.9 3-4.7 7.1-10 7.1S2.9 15 2 12Z" />
            <circle cx="12" cy="12" r="3" />
          </svg>
        )}
      </button>
    </div>
  );
}
