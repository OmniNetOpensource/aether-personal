// 本文件提供消息内表单和抽屉共用的输入控件、手动暂存按钮与提交反馈。
import { useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import { isFormAttachment } from '../../../lib/forms.js';
import type { PendingFormField } from '../../../lib/serverEvents.js';
import { isSecretField, type FormSession, type RequestState } from './context.js';
import { CalendarField, Chevron } from './CalendarField.js';
import { FileField } from './FileField.js';
import { needsAnswer } from './draft.js';

// 文本框始终禁用拖动，按实际行高增高到上限，超过后只滚动内容。
export function GrowingText({ value, ...props }: ComponentProps<'textarea'>) {
  const input = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const field = input.current!;
    field.style.height = 'auto';
    field.style.height = field.scrollHeight + 'px';
  }, [value]);
  return (
    <textarea
      {...props}
      ref={input}
      value={value}
      className="ui-textarea resize-none overflow-y-auto scrollbar-thin-line"
    />
  );
}

// 保留服务端的必填语义，选填字段可以清空，必选勾选项必须明确同意。
export function canSubmit(form: FormSession) {
  return form.groups.every((group) =>
    group.fields.every((field) => !needsAnswer(field, form.values[field.name])),
  );
}

// 多选达到上限时，已选项仍然可以取消。单选可用方向键切换。
export function Options({
  form,
  field,
  searchable = false,
}: {
  form: FormSession;
  field: PendingFormField;
  searchable?: boolean;
}) {
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const toggle = useRef<HTMLButtonElement>(null);
  const value = form.values[field.name];
  const multiple = field.type === 'multiselect';
  const selected = Array.isArray(value) ? value : [];
  const full = field.max_selected !== undefined && selected.length >= field.max_selected;
  const keyword = query.trim().toLowerCase();
  const choices = keyword
    ? field.options?.filter((option) => option.toLowerCase().includes(keyword))
    : field.options;

  // 收起搜索后还原所有候选项，焦点回到当前选值。
  function close() {
    setQuery('');
    setOpen(false);
    toggle.current?.focus({ preventScroll: true });
  }

  const options = (
    <div
      className={searchable ? 'mt-1 max-h-48 overflow-y-auto scrollbar-thin-line' : 'ui-pills'}
      data-multiple={multiple}
      role={multiple ? 'group' : 'radiogroup'}
      aria-label={field.label}
    >
      {(!searchable || open) &&
        choices?.map((option) => {
          const checked = multiple ? selected.includes(option) : value === option;
          return (
            <label
              key={option}
              className={
                searchable
                  ? 'flex min-h-10 cursor-pointer items-center gap-2 rounded-sm px-2.5 py-2 text-[15px] leading-[22px] hover:bg-surface-muted has-disabled:cursor-default has-disabled:opacity-50'
                  : 'ui-pill'
              }
            >
              <input
                className={searchable ? 'size-4 shrink-0 accent-primary-action' : undefined}
                type={multiple ? 'checkbox' : 'radio'}
                name={form.request.id + '-' + field.name}
                checked={checked}
                disabled={!checked && full}
                onChange={() => {
                  if (multiple)
                    form.update(
                      field.name,
                      checked ? selected.filter((item) => item !== option) : [...selected, option],
                    );
                  else {
                    form.update(field.name, option);
                    if (searchable) close();
                  }
                }}
              />
              {!searchable && multiple && checked && (
                <svg
                  className="size-[13px] shrink-0 fill-none stroke-current stroke-[2.4] [stroke-linecap:round] [stroke-linejoin:round]"
                  aria-hidden="true"
                  viewBox="0 0 24 24"
                >
                  <path d="M5 13l4 4L19 7" />
                </svg>
              )}
              {option}
            </label>
          );
        })}
      {searchable && choices?.length === 0 && (
        <p className="ui-help p-2" role="status">
          没有匹配的选项
        </p>
      )}
      {!multiple && !field.required && value !== '' && (
        <button type="button" className="ui-link" onClick={() => form.update(field.name, '')}>
          清空
        </button>
      )}
    </div>
  );
  if (!searchable) return options;

  const summary = multiple ? selected.join('、') : typeof value === 'string' ? value : '';
  return (
    <div
      onKeyDown={(event) => {
        if (!open || event.nativeEvent.isComposing) return;
        if (event.key === 'Escape') {
          event.preventDefault();
          close();
        }
        if (event.key === 'Enter' && event.target instanceof HTMLInputElement)
          event.preventDefault();
      }}
    >
      <button
        ref={toggle}
        type="button"
        className="ui-date-toggle"
        aria-expanded={open}
        aria-label={field.label + '，' + (summary || '搜索选择')}
        onClick={() => (open ? close() : setOpen(true))}
      >
        <span className="min-w-0 [overflow-wrap:anywhere]">
          {summary || field.placeholder || '搜索选择'}
        </span>
        <span className={open ? 'rotate-180' : ''}>
          <Chevron direction="down" />
        </span>
      </button>
      {open && (
        <div className="mt-2">
          <div className="ui-control">
            <input
              autoFocus
              type="search"
              aria-label={'搜索' + field.label}
              placeholder={'搜索' + field.label}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
          </div>
          {options}
        </div>
      )}
    </div>
  );
}

// FieldInput 只渲染服务端登记过的字段，不读取模型在正文里指定的 HTML 或事件。
function FieldInput({
  field,
  form,
  initiallyOpen = false,
}: {
  field: PendingFormField;
  form: FormSession;
  initiallyOpen?: boolean;
}) {
  const [revealed, setRevealed] = useState(false);
  const id = 'field-' + form.request.id + '-' + field.name;
  const value = form.values[field.name];
  const text = typeof value === 'string' ? value : '';
  const update = (next: string | boolean) => form.update(field.name, next);
  const otp = field.type === 'otp';
  const secret = isSecretField(field);
  const searchable = field.searchable || (field.options?.length ?? 0) > 10;
  const pills =
    field.type === 'multiselect' || (field.type === 'select' && (field.options?.length ?? 0) <= 4);
  const label = (
    <span className="ui-label">
      {field.label}
      {!field.required && <small>选填</small>}
      {field.max_selected && <small>最多选 {field.max_selected} 项</small>}
    </span>
  );
  const hint = field.description && <p className="ui-help">{field.description}</p>;
  const placeholder = field.placeholder || (otp ? '请输入验证码' : '');
  if (field.type === 'file') return <FileField field={field} form={form} />;
  if (field.type === 'date')
    return (
      <CalendarField field={field} value={text} onChange={update} initiallyOpen={initiallyOpen} />
    );
  if (field.type === 'checkbox')
    return (
      <div className="ui-wide" data-form-field={field.name}>
        <label className="inline-flex items-center gap-2">
          <input
            className="size-4 shrink-0 cursor-pointer accent-primary-action"
            type="checkbox"
            checked={value === true}
            required={field.required}
            onChange={(event) => update(event.target.checked)}
          />
          {label}
        </label>
        {hint}
      </div>
    );
  if (pills || searchable)
    return (
      <div className={searchable ? 'ui-field' : 'ui-wide'} data-form-field={field.name}>
        {label}
        <Options form={form} field={field} searchable={searchable} />
        {hint}
      </div>
    );
  if (field.type === 'select')
    return (
      <label className="ui-field" data-form-field={field.name}>
        {label}
        <select
          className="ui-control"
          value={text}
          required={field.required}
          onChange={(e) => update(e.target.value)}
        >
          <option value="" disabled={field.required}>
            {placeholder || '请选择'}
          </option>
          {field.options?.map((option) => (
            <option value={option} key={option}>
              {option}
            </option>
          ))}
        </select>
        {hint}
      </label>
    );

  // 密码和验证码在输入框中掩码。多行保密字段沿用抽屉的文本遮罩。
  return (
    <div
      className={field.type === 'textarea' ? 'ui-wide' : 'ui-field'}
      data-form-field={field.name}
    >
      <label htmlFor={id}>{label}</label>
      <div className="ui-control">
        {field.type === 'textarea' ? (
          <GrowingText
            id={id}
            rows={2}
            value={text}
            maxLength={4000}
            placeholder={placeholder}
            required={field.required}
            data-masked={secret && !revealed}
            onChange={(e) => update(e.target.value)}
          />
        ) : (
          <input
            id={id}
            type={secret && !revealed ? 'password' : 'text'}
            inputMode={otp ? 'numeric' : field.type === 'number' ? 'decimal' : undefined}
            autoComplete={otp ? 'one-time-code' : 'off'}
            required={field.required}
            value={text}
            maxLength={field.type === 'password' ? 1024 : field.type === 'number' ? 64 : 500}
            placeholder={placeholder}
            onChange={(e) => update(e.target.value)}
          />
        )}
        {field.unit && <span className="shrink-0 text-sm text-ink-muted">{field.unit}</span>}
        {secret && (
          <button
            type="button"
            className="ui-link shrink-0"
            aria-pressed={revealed}
            onClick={() => setRevealed(!revealed)}
          >
            {revealed ? '隐藏' : '显示'}
          </button>
        )}
      </div>
      {hint}
    </div>
  );
}

// 首项为日期时，宽屏展开为日历和其他字段两栏。其余场景按原有阅读顺序排列。
export function FormFields({
  form,
  fields = form.request.fields,
  drawer = false,
  children,
}: {
  form: FormSession;
  fields?: readonly PendingFormField[];
  drawer?: boolean;
  children?: ReactNode;
}) {
  const [first, ...rest] = fields;
  // 切换级联分支时一起清掉搜索词和展开态。
  const key = (field: PendingFormField) => {
    const parent = field.cascade && form.values[field.cascade.field];
    return field.name + ':' + (typeof parent === 'string' ? parent : '');
  };
  const side =
    !drawer &&
    first.type === 'date' &&
    rest.length > 0 &&
    rest.length <= 4 &&
    !rest.some((field) => field.type === 'date');
  return (
    <div className="ui-fields" data-side={side} data-single={rest.length === 0}>
      <FieldInput
        key={key(first)}
        form={form}
        field={first}
        initiallyOpen={!drawer && first.type === 'date' && (side || !rest.length)}
      />
      <div className="ui-remaining">
        {rest.map((field) => (
          <FieldInput key={key(field)} form={form} field={field} />
        ))}
        {children}
      </div>
    </div>
  );
}

// 暂存不触发表单提交或必填校验。仅含验证码等保密字段的请求不显示此按钮。
export function FormDraftButton({ form }: { form: FormSession }) {
  if (form.request.component !== 'Form') return null;
  const fields = form.request.fields.filter(
    (field) => !isSecretField(field) && Object.hasOwn(form.values, field.name),
  );
  if (!fields.length) return null;
  // 只有上传中的本地文件时还没有可写入的内容。其他普通字段仍可单独暂存。
  const available = fields.some((field) => {
    const value = form.values[field.name];
    return !isFormAttachment(value) || value.status === 'ready';
  });

  return (
    <button
      type="button"
      className="ui-link min-w-[78px] bg-surface-muted px-2 text-ink enabled:hover:bg-forest-hover disabled:text-ink-muted disabled:opacity-100 max-[380px]:min-w-16 max-[380px]:px-1"
      onClick={form.saveDraft}
      disabled={!available || form.busy || form.needsSync || form.saved}
      aria-live="polite"
    >
      {form.saving ? '暂存中…' : form.saved ? '已暂存' : '暂存'}
    </button>
  );
}

// 结果不明确时只开放同步按钮，失败后保留已填内容。
export function FormFeedback({ form }: { form: RequestState }) {
  if (!form.error) return null;
  return (
    <div className={form.needsSync ? 'ui-note' : 'ui-note ui-error'} role="alert">
      <span>{form.error}</span>
      {form.needsSync && (
        <button className="ui-link" type="button" disabled={form.busy} onClick={form.sync}>
          {form.busy ? '同步中…' : '重新同步'}
        </button>
      )}
    </div>
  );
}
