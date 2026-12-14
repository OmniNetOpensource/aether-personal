// 本文件为聊天历史和共享文件提供搜索输入框，输入法组词结束后再更新查询关键词。

import { useRef, useState, type RefObject } from 'react';

// ChatSearchForm 保留未确认的输入文本，各页面自行处理回车重试或刷新。
export function ChatSearchForm({
  input,
  label,
  placeholder,
  clearLabel,
  setKeyword,
  onSubmit,
}: {
  input: RefObject<HTMLInputElement | null>;
  label: string;
  placeholder: string;
  clearLabel: string;
  setKeyword: (keyword: string) => void;
  onSubmit: (text: string) => void;
}) {
  const composing = useRef(false);
  const [text, setText] = useState('');

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        if (!composing.current) {
          setKeyword(text);
          onSubmit(text);
        }
      }}
    >
      <div className="flex items-center gap-2.5 min-h-11 px-3 border border-line-strong rounded-md text-ink-muted bg-canvas transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none">
        <svg
          viewBox="0 0 24 24"
          className="flex-none size-5 fill-none stroke-current stroke-[1.8] [stroke-linecap:round] [stroke-linejoin:round]"
          aria-hidden="true"
        >
          <circle cx="10.5" cy="10.5" r="6.5" />
          <path d="m16 16 4 4" />
        </svg>
        <input
          ref={input}
          type="search"
          className="w-full min-w-0 py-2.5 border-0 outline-none focus-visible:outline-none text-ink bg-transparent leading-[26px] placeholder:text-ink-muted [&::-webkit-search-cancel-button]:appearance-none"
          aria-label={label}
          placeholder={placeholder}
          value={text}
          enterKeyHint="search"
          onChange={(event) => {
            setText(event.target.value);
            if (!composing.current) setKeyword(event.target.value);
          }}
          onCompositionStart={() => {
            composing.current = true;
          }}
          onCompositionEnd={(event) => {
            composing.current = false;
            setKeyword(event.currentTarget.value);
          }}
        />
        {text && (
          <button
            type="button"
            className="grid place-items-center w-9 h-11 p-0 flex-none border-0 rounded-sm text-ink-muted bg-transparent text-2xl hover:bg-quote-surface"
            aria-label={clearLabel}
            onClick={() => {
              setText('');
              setKeyword('');
              input.current?.focus();
            }}
          >
            ×
          </button>
        )}
      </div>
    </form>
  );
}
