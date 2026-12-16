// 本文件只承载保密字段与未关联消息的独立表单，沿用输入框上方的可折叠抽屉。
import { useContext, useState } from 'react';
import { InteractionContext, isSecretField } from '../forms/context.js';
import { FormDraftButton, FormFields, FormFeedback, canSubmit } from '../forms/FormFields.js';
import { usesGroupedForm } from '../forms/draft.js';
import { GroupedForm } from '../forms/GroupedForm.js';

// 抽屉和正文共用同一条待填请求。保密内容只在这里输入，不会出现在 Markdown 和分享截图中。
export function FormRequestDrawer() {
  const form = useContext(InteractionContext)?.active;
  const [collapsed, setCollapsed] = useState(false);
  if (!form) return null;
  const { request, busy: submitting } = form;
  const grouped = usesGroupedForm(request);
  const requiredCount = request.fields.filter((field) => field.required).length;
  const hasSecretField = request.fields.some(isSecretField);
  const secretHint = request.fields.every(isSecretField)
    ? '保密内容会交给助手处理，聊天记录仅显示掩码。'
    : '保密内容不暂存。提交后会交给助手处理，聊天记录仅显示掩码。';
  const badgeText =
    requiredCount === request.fields.length
      ? requiredCount + ' 项必填'
      : request.fields.length + ' 项';
  const toggleCollapsed = () => setCollapsed((prev) => !prev);
  const ghostBtnClass = 'ui-link inline-flex items-center gap-1 px-2 h-7';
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
          <span className="min-w-0 flex flex-wrap items-center gap-[7px]">
            <span className="m-0 text-[16px] leading-6 font-semibold text-ink">
              {request.title}
            </span>
            {!grouped && (
              <span className="text-[12.5px] leading-4 px-2 py-px rounded-full bg-surface border border-line text-ink-secondary">
                {badgeText}
              </span>
            )}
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
            disabled={submitting || form.needsSync}
            onClick={form.cancel}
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
        inert={collapsed}
      >
        <div className="overflow-hidden">
          {grouped ? (
            <>
              <GroupedForm key={request.id} form={form} drawer />
              {hasSecretField && <p className="ui-help">{secretHint}</p>}
            </>
          ) : (
            <form
              className="flex flex-col gap-2.5 pt-2.5"
              autoComplete="off"
              onSubmit={(event) => {
                event.preventDefault();
                if (canSubmit(form)) form.submit();
              }}
            >
              {request.description && (
                <p className="m-0 text-sm text-ink-muted">{request.description}</p>
              )}
              <fieldset
                className="min-w-0 max-h-[min(320px,42dvh)] overflow-y-auto scrollbar-thin-line p-1"
                disabled={submitting || form.needsSync}
              >
                <FormFields form={form} drawer />
              </fieldset>
              <FormFeedback form={form} />
              <div className="flex flex-wrap items-center justify-between gap-2.5">
                <span className="text-xs text-ink-muted">
                  {hasSecretField ? secretHint : '提交后助手会继续处理。'}
                </span>
                <div className="ui-actions ml-auto gap-[9px]">
                  <FormDraftButton form={form} />
                  <button
                    className="ui-primary"
                    type="submit"
                    disabled={submitting || form.needsSync || !canSubmit(form)}
                  >
                    {submitting && !form.saving ? '处理中…' : request.submit_label || '提交'}
                  </button>
                </div>
              </div>
            </form>
          )}
        </div>
      </div>
    </section>
  );
}
