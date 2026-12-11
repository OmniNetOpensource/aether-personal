// 本文件实现紧贴聊天输入框上方滑出的通用表单抽屉组件：支持手机验证码自动填充、多类型泛化表单控件、保密字段掩码切换、折叠/展开与 409 冲突静默收起。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import type { FormFieldValue } from '../../../lib/forms.js';
import {
  cancelFormRequestAtom,
  dismissPendingFormRequestAtom,
  submitFormRequestAtom,
} from '../../../lib/runtime.js';
import type { PendingFormField, PendingFormRequest } from '../../../lib/serverEvents.js';

// isConflictFailure 判断提交或取消失败是否因为该表单已在其他设备处理完毕或已被取代（HTTP 409）。
function isConflictFailure(cause: Cause.Cause<unknown>): boolean {
  const failure = Cause.findErrorOption(cause);
  return (
    Option.isSome(failure) && failure.value instanceof HttpApiError && failure.value.status === 409
  );
}

// isFieldSecret 判断字段是否需要按保密方式处理（掩码输入并在聊天流脱敏为 ••••••）。
function isFieldSecret(field: PendingFormField): boolean {
  return field.secret === true || field.type === 'password';
}

// isCompactField 判断字段在多字段表单中是否适合与相邻短输入框两列并排展示。
function isCompactField(field: PendingFormField, totalFields: number): boolean {
  if (totalFields <= 1) return false;
  return (
    field.type === 'text' ||
    field.type === 'number' ||
    field.type === 'date' ||
    field.type === 'password' ||
    field.type === 'otp'
  );
}

// buildFieldRows 将连续的短输入控件成对排入两列网格，长文本与选项类控件独占整行，保持抽屉紧凑可读。
function buildFieldRows(fields: readonly PendingFormField[]): PendingFormField[][] {
  const rows: PendingFormField[][] = [];
  let pendingCompact: PendingFormField | null = null;

  for (const field of fields) {
    if (isCompactField(field, fields.length)) {
      if (pendingCompact) {
        rows.push([pendingCompact, field]);
        pendingCompact = null;
      } else {
        pendingCompact = field;
      }
      continue;
    }
    if (pendingCompact) {
      rows.push([pendingCompact]);
      pendingCompact = null;
    }
    rows.push([field]);
  }
  if (pendingCompact) {
    rows.push([pendingCompact]);
  }
  return rows;
}

// initialValuesForRequest 根据服务端下发的字段定义与合法默认值初始化本地表单草稿。
function initialValuesForRequest(request: PendingFormRequest): Record<string, FormFieldValue> {
  const initial: Record<string, FormFieldValue> = {};
  for (const field of request.fields) {
    if (isFieldSecret(field)) {
      initial[field.name] = '';
      continue;
    }
    switch (field.type) {
      case 'checkbox':
        initial[field.name] = field.default_value === true;
        break;
      case 'multiselect':
        initial[field.name] = Array.isArray(field.default_value)
          ? field.default_value.filter((item): item is string => typeof item === 'string')
          : [];
        break;
      default:
        initial[field.name] =
          typeof field.default_value === 'string'
            ? field.default_value
            : typeof field.default_value === 'number'
              ? String(field.default_value)
              : '';
        break;
    }
  }
  return initial;
}

// isFieldSatisfied 检查单个必填字段当前是否已填写或勾选，用于控制提交按钮可用态。
function isFieldSatisfied(field: PendingFormField, value: FormFieldValue | undefined): boolean {
  if (!field.required) return true;
  switch (field.type) {
    case 'checkbox':
      return value === true;
    case 'multiselect':
      return Array.isArray(value) && value.length > 0;
    case 'password':
      return typeof value === 'string' && value.length > 0;
    default:
      return typeof value === 'string' && value.trim().length > 0;
  }
}

// FormRequestDrawer 仅在 Agent 发出待填通用表单请求时挂载于聊天输入框正上方，提交、取消或卸载后立即清空内存草稿。
export function FormRequestDrawer({
  token,
  request,
}: {
  token: string;
  request: PendingFormRequest;
}) {
  const submitRequest = useAtomSet(submitFormRequestAtom, { mode: 'promiseExit' });
  const cancelRequest = useAtomSet(cancelFormRequestAtom, { mode: 'promiseExit' });
  const dismissRequest = useAtomSet(dismissPendingFormRequestAtom, { mode: 'promiseExit' });

  const [collapsed, setCollapsed] = useState(false);
  const [values, setValues] = useState<Record<string, FormFieldValue>>(() =>
    initialValuesForRequest(request),
  );
  const [revealed, setRevealed] = useState<Record<string, boolean>>({});
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const requiredCount = request.fields.filter((field) => field.required).length;
  const hasSecretField = request.fields.some(isFieldSecret);
  const canSubmit = request.fields.every((field) => isFieldSatisfied(field, values[field.name]));
  const rows = buildFieldRows(request.fields);

  const badgeText =
    requiredCount > 0 && requiredCount === request.fields.length
      ? `${requiredCount} 项必填`
      : `${request.fields.length} 项`;

  // clearLocalState 清空组件内存中的全部表单草稿与明文显隐状态，防止敏感输入滞留内存。
  const clearLocalState = () => {
    setValues({});
    setRevealed({});
  };

  // updateField 更新单个字段值并清除上次提交错误提示。
  const updateField = (name: string, nextValue: FormFieldValue) => {
    setValues((current) => ({ ...current, [name]: nextValue }));
    setError('');
  };

  // toggleMultiOption 切换多选字段中的单个选项。
  const toggleMultiOption = (name: string, option: string) => {
    setValues((current) => {
      const existing = Array.isArray(current[name]) ? current[name] : [];
      const next = existing.includes(option)
        ? existing.filter((item) => item !== option)
        : [...existing, option];
      return { ...current, [name]: next };
    });
    setError('');
  };

  // toggleRevealed 切换单个保密字段的掩码与明文可见性。
  const toggleRevealed = (name: string) => {
    setRevealed((current) => ({ ...current, [name]: !current[name] }));
  };

  // handleSubmit 提交通用表单，后端落库并生成脱敏气泡后收起抽屉；409 冲突时静默收起。
  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canSubmit || submitting) return;
    setSubmitting(true);
    setError('');
    try {
      const exit = await submitRequest({
        token,
        requestID: request.id,
        values,
      });
      if (Exit.isFailure(exit)) {
        if (isConflictFailure(exit.cause)) {
          clearLocalState();
          await dismissRequest(request.id);
          return;
        }
        setError(formatCauseError(exit.cause, '提交表单失败，请稍后重试。'));
        return;
      }
      clearLocalState();
    } finally {
      setSubmitting(false);
    }
  }

  // handleCancel 取消当前表单请求并通知 Agent 停止等待。
  async function handleCancel() {
    if (submitting) return;
    setSubmitting(true);
    setError('');
    try {
      const exit = await cancelRequest({ token, requestID: request.id });
      if (Exit.isFailure(exit)) {
        if (isConflictFailure(exit.cause)) {
          clearLocalState();
          await dismissRequest(request.id);
          return;
        }
        setError(formatCauseError(exit.cause, '取消表单请求失败，请稍后重试。'));
        return;
      }
      clearLocalState();
    } finally {
      setSubmitting(false);
    }
  }

  const toggleCollapsed = () => {
    if (submitting) return;
    setCollapsed((prev) => !prev);
  };

  const ghostBtnClass =
    'appearance-none border border-transparent bg-transparent text-ink-secondary font-[inherit] text-xs font-[550] h-7 px-[9px] rounded-full inline-flex items-center gap-1 cursor-pointer transition-[background-color,color] duration-140 ease-in-out hover:enabled:bg-surface-muted hover:enabled:text-ink disabled:opacity-48 disabled:cursor-default motion-reduce:transition-none';
  const inputBoxClass =
    'flex items-center gap-1.5 min-h-[42px] pl-[11px] pr-2 rounded-[11px] bg-surface border border-line-strong transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none';
  const inputFieldClass =
    'flex-1 min-w-0 border-0 outline-0 focus-visible:outline-0 bg-transparent text-ink font-[inherit] text-[16px] leading-6 py-[7px] placeholder:text-ink-muted/72';

  // renderField 按字段类型与保密属性渲染对应控件、标签、说明与掩码切换按钮。
  const renderField = (field: PendingFormField) => {
    const fieldID = `form-${request.id}-${field.name}`;
    const secret = isFieldSecret(field);
    const isRevealed = revealed[field.name] === true;
    const rawValue = values[field.name];
    const stringValue = typeof rawValue === 'string' ? rawValue : '';

    if (field.type === 'checkbox') {
      const checked = rawValue === true;
      return (
        <div key={field.name} className="flex flex-col gap-1 min-w-0">
          <label
            htmlFor={fieldID}
            className="flex items-center gap-2 px-[11px] py-2 rounded-[11px] bg-surface border border-line text-[14.5px] text-ink cursor-pointer transition-colors duration-140 ease-in-out hover:border-line-strong motion-reduce:transition-none"
          >
            <input
              id={fieldID}
              type="checkbox"
              className="size-[15px] m-0 accent-primary-action cursor-pointer disabled:cursor-default"
              checked={checked}
              disabled={submitting}
              onChange={(event) => updateField(field.name, event.currentTarget.checked)}
            />
            <span className="min-w-0 flex-1 leading-5">
              {field.label}
              {/* design-guard-allow: required field asterisk marker */}
              {field.required && <span className="ml-1 text-error font-bold">*</span>}
            </span>
          </label>
          {field.description && (
            <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
          )}
        </div>
      );
    }

    const labelRow = (
      <div className="flex items-center justify-between gap-1.5">
        <label
          className="inline-flex items-center gap-1 text-xs font-semibold leading-4 text-ink-secondary"
          htmlFor={
            field.type === 'multiselect' ||
            (field.type === 'select' && (field.options?.length ?? 0) <= 4)
              ? undefined
              : fieldID
          }
        >
          <span>{field.label}</span>
          {/* design-guard-allow: required field asterisk marker */}
          {field.required && <span className="text-error font-bold">*</span>}
        </label>
        {secret && (
          <span className="inline-flex items-center gap-[3px] text-[12px] font-[550] leading-4 px-1.5 py-px rounded-full bg-surface-muted text-ink-secondary shrink-0">
            <svg
              className="size-[11px] fill-none stroke-current stroke-2"
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              <rect x="4" y="11" width="16" height="10" rx="2" />
              <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
            </svg>
            <span>保密字段</span>
          </span>
        )}
      </div>
    );

    const eyeButton = secret ? (
      <button
        type="button"
        className="appearance-none border-0 bg-transparent text-ink-muted size-[26px] rounded-[7px] grid place-items-center cursor-pointer shrink-0 hover:enabled:bg-surface-muted hover:enabled:text-ink"
        disabled={submitting}
        aria-label={isRevealed ? `隐藏${field.label}` : `显示${field.label}`}
        title={isRevealed ? '隐藏内容' : '显示内容'}
        onClick={() => toggleRevealed(field.name)}
      >
        <svg
          className="size-[15px] fill-none stroke-current stroke-[1.8] [stroke-linecap:round] [stroke-linejoin:round]"
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path d="M2 12s3.8-6.5 10-6.5S22 12 22 12s-3.8 6.5-10 6.5S2 12 2 12Z" />
          <circle cx="12" cy="12" r="2.8" />
          {isRevealed && <path d="M4 4l16 16" />}
        </svg>
      </button>
    ) : null;

    if (field.type === 'select') {
      const options = field.options ?? [];
      if (options.length <= 4) {
        return (
          <div key={field.name} className="flex flex-col gap-1 min-w-0">
            {labelRow}
            <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label={field.label}>
              {options.map((option) => {
                const selected = stringValue === option;
                return (
                  <button
                    key={option}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    disabled={submitting}
                    className={`appearance-none border text-[14px] font-[550] leading-5 px-[11px] py-[5px] rounded-full inline-flex items-center gap-[5px] cursor-pointer transition-[background-color,border-color,color] duration-140 ease-in-out disabled:opacity-60 disabled:cursor-default motion-reduce:transition-none ${
                      selected
                        ? 'bg-primary-action border-primary-action text-primary-action-fg'
                        : 'bg-surface border-line-strong text-ink-secondary hover:enabled:border-forest-border hover:enabled:text-ink'
                    }`}
                    onClick={() =>
                      updateField(field.name, selected && !field.required ? '' : option)
                    }
                  >
                    {option}
                  </button>
                );
              })}
            </div>
            {field.description && (
              <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
            )}
          </div>
        );
      }
      return (
        <div key={field.name} className="flex flex-col gap-1 min-w-0">
          {labelRow}
          <div className={inputBoxClass}>
            <select
              id={fieldID}
              className={`${inputFieldClass} cursor-pointer`}
              value={stringValue}
              disabled={submitting}
              onChange={(event) => updateField(field.name, event.currentTarget.value)}
            >
              <option value="">{field.placeholder || `请选择${field.label}`}</option>
              {options.map((option) => (
                <option key={option} value={option}>
                  {option}
                </option>
              ))}
            </select>
          </div>
          {field.description && (
            <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
          )}
        </div>
      );
    }

    if (field.type === 'multiselect') {
      const options = field.options ?? [];
      const selectedList = Array.isArray(rawValue) ? rawValue : [];
      return (
        <div key={field.name} className="flex flex-col gap-1 min-w-0">
          {labelRow}
          <div className="flex flex-wrap gap-1.5" role="group" aria-label={field.label}>
            {options.map((option) => {
              const selected = selectedList.includes(option);
              return (
                <button
                  key={option}
                  type="button"
                  aria-pressed={selected}
                  disabled={submitting}
                  className={`appearance-none border text-[14px] font-[550] leading-5 px-[11px] py-[5px] rounded-full inline-flex items-center gap-[5px] cursor-pointer transition-[background-color,border-color,color] duration-140 ease-in-out disabled:opacity-60 disabled:cursor-default motion-reduce:transition-none ${
                    selected
                      ? 'bg-primary-action border-primary-action text-primary-action-fg'
                      : 'bg-surface border-line-strong text-ink-secondary hover:enabled:border-forest-border hover:enabled:text-ink'
                  }`}
                  onClick={() => toggleMultiOption(field.name, option)}
                >
                  {selected && (
                    <svg
                      className="size-3 fill-none stroke-current stroke-[2.4] [stroke-linecap:round] [stroke-linejoin:round]"
                      viewBox="0 0 24 24"
                      aria-hidden="true"
                    >
                      <path d="M5 13l4 4L19 7" />
                    </svg>
                  )}
                  <span>{option}</span>
                </button>
              );
            })}
          </div>
          {field.description && (
            <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
          )}
        </div>
      );
    }

    if (field.type === 'textarea') {
      return (
        <div key={field.name} className="flex flex-col gap-1 min-w-0">
          {labelRow}
          <div className="flex items-start gap-1.5 px-[11px] py-[7px] rounded-[11px] bg-surface border border-line-strong transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none">
            <textarea
              id={fieldID}
              className={`flex-1 min-w-0 min-h-[52px] max-h-[140px] border-0 outline-0 focus-visible:outline-0 resize-y bg-transparent text-ink font-[inherit] text-[16px] leading-6 placeholder:text-ink-muted/72${
                secret && !isRevealed ? ' [-webkit-text-security:disc]' : ''
              }`}
              rows={2}
              value={stringValue}
              disabled={submitting}
              placeholder={field.placeholder || ''}
              maxLength={4000}
              onChange={(event) => updateField(field.name, event.currentTarget.value)}
            />
            {eyeButton}
          </div>
          {field.description && (
            <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
          )}
        </div>
      );
    }

    const isOTP = field.type === 'otp';
    const inputType = secret
      ? isRevealed
        ? 'text'
        : 'password'
      : field.type === 'number'
        ? 'number'
        : field.type === 'date'
          ? 'date'
          : 'text';
    const inputMode = isOTP ? 'numeric' : field.type === 'number' ? 'decimal' : undefined;
    const autoComplete = isOTP ? 'one-time-code' : secret ? 'off' : undefined;

    return (
      <div key={field.name} className="flex flex-col gap-1 min-w-0">
        {labelRow}
        <div className={inputBoxClass}>
          <input
            id={fieldID}
            className={`${inputFieldClass}${
              isOTP
                ? ' font-mono text-[18px] font-semibold tracking-[0.22em] placeholder:font-sans placeholder:text-[15px] placeholder:font-normal placeholder:tracking-normal'
                : ''
            }`}
            type={inputType}
            inputMode={inputMode}
            autoComplete={autoComplete}
            value={stringValue}
            disabled={submitting}
            placeholder={field.placeholder || (isOTP ? '请输入验证码' : '')}
            maxLength={field.type === 'password' ? 1024 : 500}
            onChange={(event) => updateField(field.name, event.currentTarget.value)}
          />
          {eyeButton}
        </div>
        {field.description && (
          <span className="text-[13px] leading-[18px] text-ink-muted">{field.description}</span>
        )}
      </div>
    );
  };

  return (
    <section
      className={`relative z-[1] pointer-events-auto mx-3.5 max-[600px]:mx-2 bg-drawer-surface border border-b-0 border-bubble-border rounded-t-[18px] shadow-drawer flex flex-col text-ink transition-[padding,background-color] duration-180 ease-out motion-reduce:transition-none ${
        collapsed
          ? 'pt-1.5 px-3.5 pb-[22px]'
          : 'pt-2 px-4 pb-[26px] max-[600px]:px-3 max-[600px]:pb-6'
      }`}
      aria-label={request.title}
    >
      <button
        type="button"
        className="group/handle appearance-none border-0 bg-transparent w-full flex justify-center pb-1.5 cursor-pointer disabled:cursor-default"
        disabled={submitting}
        aria-label={collapsed ? '展开表单抽屉' : '收起表单抽屉'}
        title={collapsed ? '展开表单抽屉' : '收起表单抽屉'}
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
              <rect x="4" y="3" width="16" height="18" rx="2.5" />
              <path d="M8 8h8M8 12h8M8 16h5" />
            </svg>
          </span>
          <span className="min-w-0 flex flex-wrap items-center gap-[7px]">
            <span className="m-0 text-[16px] leading-6 font-[650] text-ink">{request.title}</span>
            <span className="text-[12.5px] leading-4 px-2 py-px rounded-full bg-surface border border-line text-ink-secondary">
              {badgeText}
            </span>
            {collapsed && <span className="text-xs text-ink-muted">· 已收起，点击展开填写</span>}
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
            onClick={() => void handleCancel()}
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
        <div className="overflow-hidden">
          <form
            className="pt-2.5 flex flex-col gap-2.5"
            onSubmit={(event) => void handleSubmit(event)}
          >
            {request.description && (
              <p className="m-0 text-[14.5px] leading-[21px] text-ink-muted">
                {request.description}
              </p>
            )}

            <div className="max-h-[min(320px,42dvh)] overflow-y-auto scrollbar-thin-line flex flex-col gap-2.5 pr-1 py-px">
              {rows.map((row, rowIndex) =>
                row.length === 2 ? (
                  <div key={rowIndex} className="grid grid-cols-2 max-[600px]:grid-cols-1 gap-2.5">
                    {row.map(renderField)}
                  </div>
                ) : (
                  renderField(row[0])
                ),
              )}
            </div>

            {error && (
              <p
                className="m-0 px-[11px] py-2 rounded-[10px] bg-error-soft text-error text-[14px] leading-[20px]"
                role="alert"
              >
                {error}
              </p>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2.5 pt-0.5">
              <span className="inline-flex items-center gap-1.5 text-xs text-ink-muted">
                {hasSecretField ? (
                  <>
                    <svg
                      className="size-3.5 fill-none stroke-current stroke-[1.8] shrink-0"
                      viewBox="0 0 24 24"
                      aria-hidden="true"
                    >
                      <path d="M12 3 5 6v6c0 4.5 3 7.8 7 9 4-1.2 7-4.5 7-9V6l-7-3Z" />
                    </svg>
                    <span>保密字段仅传给 aether 使用，聊天记录显示为 ••••••</span>
                  </>
                ) : (
                  <span>提交后将在聊天记录中留档并唤醒 aether 继续</span>
                )}
              </span>
              <button
                type="submit"
                className="appearance-none border-0 bg-primary-action text-primary-action-fg font-[inherit] text-[14.5px] font-semibold px-4 py-[7px] rounded-full cursor-pointer inline-flex items-center gap-[7px] transition-[background-color,opacity] duration-140 ease-in-out hover:enabled:bg-primary-action-hover disabled:opacity-60 disabled:cursor-default motion-reduce:transition-none"
                disabled={submitting || !canSubmit}
              >
                {submitting && (
                  <span
                    className="size-3 rounded-full border-2 border-current border-t-transparent animate-spin [animation-duration:700ms] motion-reduce:animate-none"
                    aria-hidden="true"
                  />
                )}
                <span>{submitting ? '正在提交…' : request.submit_label || '提交'}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </section>
  );
}
