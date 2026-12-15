// 本文件为消息内表单和保密抽屉共用字段、选择控件、提交反馈和自适应高度输入框。
import { useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import type { PendingFormField } from '../../../lib/serverEvents.js';
import { isSecretField, type FormSession, type RequestState } from './context.js';
import { CalendarField } from './CalendarField.js';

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
  return form.request.fields.every((field) => {
    if (!field.required) return true;
    const value = form.values[field.name];
    if (typeof value === 'boolean') return value;
    if (typeof value === 'string')
      return (field.type === 'password' ? value : value.trim()).length > 0;
    return value.length > 0;
  });
}

// 多选达到上限时，已选项仍然可以取消。单选可用方向键切换。
export function Options({ form, field }: { form: FormSession; field: PendingFormField }) {
  const value = form.values[field.name];
  const multiple = field.type === 'multiselect';
  const selected = Array.isArray(value) ? value : [];
  const full = field.max_selected !== undefined && selected.length >= field.max_selected;
  return (
    <div
      className="ui-pills"
      data-multiple={multiple}
      role={multiple ? 'group' : 'radiogroup'}
      aria-label={field.label}
    >
      {field.options?.map((option) => {
        const checked = multiple ? selected.includes(option) : value === option;
        return (
          <label key={option} className="ui-pill">
            <input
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
                else form.update(field.name, option);
              }}
            />
            {multiple && checked && (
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
      {!multiple && !field.required && value !== '' && (
        <button type="button" className="ui-link" onClick={() => form.update(field.name, '')}>
          清空
        </button>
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
  if (field.type === 'date')
    return (
      <CalendarField field={field} value={text} onChange={update} initiallyOpen={initiallyOpen} />
    );
  if (field.type === 'checkbox')
    return (
      <div className="ui-wide">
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
  if (pills)
    return (
      <div className="ui-wide">
        {label}
        <Options form={form} field={field} />
        {hint}
      </div>
    );
  if (field.type === 'select')
    return (
      <label className="ui-field">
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
    <div className={field.type === 'textarea' ? 'ui-wide' : 'ui-field'}>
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
            type={
              secret && !revealed
                ? 'password'
                : field.type === 'number' && !secret
                  ? 'number'
                  : 'text'
            }
            step={field.type === 'number' ? 'any' : undefined}
            inputMode={otp ? 'numeric' : field.type === 'number' ? 'decimal' : undefined}
            autoComplete={otp ? 'one-time-code' : 'off'}
            required={field.required}
            value={text}
            maxLength={field.type === 'password' ? 1024 : 500}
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
  drawer = false,
  children,
}: {
  form: FormSession;
  drawer?: boolean;
  children?: ReactNode;
}) {
  const [first, ...rest] = form.request.fields;
  const side =
    !drawer &&
    first.type === 'date' &&
    rest.length > 0 &&
    rest.length <= 4 &&
    !rest.some((field) => field.type === 'date');
  return (
    <div className="ui-fields" data-side={side} data-single={rest.length === 0}>
      <FieldInput
        form={form}
        field={first}
        initiallyOpen={!drawer && first.type === 'date' && (side || !rest.length)}
      />
      <div className="ui-remaining">
        {rest.map((field) => (
          <FieldInput key={field.name} form={form} field={field} />
        ))}
        {children}
      </div>
    </div>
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
