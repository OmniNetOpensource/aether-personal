// 本文件承载分组填写、定位缺项和提交前核对。只有核对页的确认按钮会把整份答案交给助手。
import { Fragment, useEffect, useRef, useState } from 'react';
import { isFormAttachment, type FormFieldValue } from '../../../lib/forms.js';
import { attachmentInfo } from '../../../lib/messageAttachments.js';
import type { PendingFormField } from '../../../lib/serverEvents.js';
import { Chevron } from './CalendarField.js';
import { isSecretField, type FormSession } from './context.js';
import { needsAnswer, type FormView } from './draft.js';
import { FormDraftButton, FormFeedback, FormFields } from './FormFields.js';

// 组标题和核对页只显示可读值。保密字段即使在抽屉中核对也只显示掩码。
function displayValue(field: PendingFormField, value: FormFieldValue) {
  if (isFormAttachment(value))
    return value.status === 'ready' ? attachmentInfo(value.part).name : '';
  if (typeof value === 'boolean') return value ? '是' : '否';
  if (typeof value !== 'string') return value.join('、');
  if (!value.trim()) return '';
  if (isSecretField(field)) return '••••••';
  return value.trim() + (field.unit ? ' ' + field.unit : '');
}

// 失败的文件在原字段提供重试。其他缺项说明该选、勾选还是填写。
function issue(field: PendingFormField, value: FormFieldValue) {
  if (isFormAttachment(value))
    return value.status === 'failed' ? '请重试或移除上传失败的附件。' : '请等附件上传完成。';
  if (field.type === 'checkbox') return '请勾选「' + field.label + '」。';
  if (field.type === 'number' && value !== '') return '请检查「' + field.label + '」的数字格式。';
  const choose =
    field.type === 'date' ||
    field.type === 'select' ||
    field.type === 'multiselect' ||
    field.type === 'file';
  return (choose ? '请选择「' : '请填写「') + field.label + '」。';
}

// 抽屉沿用原有标题和取消入口，消息内表单使用一张完整卡片。
export function GroupedForm({
  form,
  drawer = false,
  cancelLabel,
}: {
  form: FormSession;
  drawer?: boolean;
  cancelLabel?: string;
}) {
  const { request, values, view } = form;
  const root = useRef<HTMLFormElement>(null);
  const [invalid, setInvalid] = useState('');
  const review = view.mode === 'review';
  const all = view.mode === 'all';
  const disabled = form.busy || form.needsSync;
  const groups = form.groups.map((group) => ({
    ...group,
    missing: group.fields.filter((field) => needsAnswer(field, values[field.name])),
  }));
  const fields = groups.flatMap((group) => group.fields);
  const unfinishedFile = fields.some((field) => {
    const value = values[field.name];
    return isFormAttachment(value) && value.status !== 'ready';
  });
  const required = fields.filter((field) => field.required);
  const complete = required.filter((field) => !needsAnswer(field, values[field.name])).length;
  const firstMissing = groups.find((group) => group.missing.length);
  const active = groups.find((group) => group.id === view.group);
  const submitting = form.busy && !form.saving;
  const nextLabel = !firstMissing ? '核对信息' : all ? '定位缺项' : '继续';

  // 列表贴底时，过高的表单会把当前问题推到视口上方。首帧测量后只调整本次阅读位置，不抢焦点。
  useEffect(() => {
    const sheet = root.current!;
    const viewport = sheet.closest('#messages');
    if (!viewport) return;
    const frame = requestAnimationFrame(() => {
      if (Math.ceil(viewport.scrollTop + viewport.clientHeight) < viewport.scrollHeight) return;
      const current = sheet.querySelector('[data-group][aria-expanded="true"]') ?? sheet;
      const top = viewport.getBoundingClientRect().top;
      const groupTop = current.getBoundingClientRect().top - top;
      if (groupTop >= 64) return;
      // 尽量带上助手的提问，前文太长时优先显示正在填写的分组。
      const rowTop = sheet.closest('[data-chat-row]')!.getBoundingClientRect().top - top;
      viewport.scrollBy({ top: Math.max(rowTop - 64, groupTop - viewport.clientHeight / 3) });
    });
    return () => cancelAnimationFrame(frame);
  }, []);

  // 等列表中的分组完成切换再定位。只响应用户的导航操作，不在收到新问题时抢走输入焦点。
  function navigate(next: FormView, field?: PendingFormField) {
    setInvalid(field?.name ?? '');
    form.navigate(next);
    requestAnimationFrame(() => {
      const sheet = root.current;
      if (!sheet) return;
      const target = field
        ? sheet.querySelector<HTMLElement>('[data-form-field="' + field.name + '"]')
        : next.mode === 'group' && next.group
          ? sheet.querySelector<HTMLElement>('[data-group="' + next.group + '"]')
          : sheet;
      const focus = field
        ? target?.querySelector<HTMLElement>(
            'input:not([hidden]):enabled, select, textarea, button:enabled',
          )
        : target;
      focus?.focus({ preventScroll: true });
      target?.scrollIntoView({ block: field ? 'center' : 'start' });
    });
  }

  // 先解决当前组，再跳到下一处缺项。输入框内按回车最多进入核对页。
  function advance() {
    if (disabled || review) return;
    if (!firstMissing) {
      navigate({ mode: 'review', group: view.group });
      return;
    }
    const target = !all && active?.missing.length ? active : firstMissing;
    const field = target.missing[0];
    if (target === active || all) navigate({ mode: 'group', group: target.id }, field);
    else navigate({ mode: 'group', group: target.id });
  }

  return (
    <form
      ref={root}
      data-form-draft
      className={drawer ? 'min-w-0 pt-2' : 'openui-panel openui-card scroll-mt-16 gap-0'}
      autoComplete="off"
      noValidate
      tabIndex={-1}
      onSubmit={(event) => {
        event.preventDefault();
        advance();
      }}
    >
      <fieldset className="min-w-0" disabled={disabled}>
        <div className="flex min-w-0 items-center justify-between gap-2.5 pb-4 max-[650px]:gap-1.5 max-[650px]:pb-3">
          <div className="flex min-w-0 flex-wrap items-center gap-2 max-[650px]:gap-[5px]">
            {!drawer && (
              <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">
                {request.title}
              </h3>
            )}
            <span className="ui-badge tabular-nums">{fields.length} 项</span>
          </div>
          {review ? (
            <span className="shrink-0 text-[13px] leading-5 text-ink-muted">核对信息</span>
          ) : (
            groups.length > 1 && (
              <button
                type="button"
                className="shrink-0 py-1 text-[13px] leading-5 font-medium text-ink-secondary hover:underline hover:underline-offset-3"
                onClick={() =>
                  navigate({
                    mode: all ? 'group' : 'all',
                    group: view.group ?? firstMissing?.id ?? groups[0].id,
                  })
                }
              >
                {all ? '按组填写' : '展开全部'}
              </button>
            )
          )}
        </div>
        {request.description && !review && (
          <p className="pb-3 text-sm leading-[21px] text-ink-secondary">{request.description}</p>
        )}

        <div
          className={
            drawer ? 'max-h-[min(320px,42dvh)] overflow-y-auto px-1 scrollbar-thin-line' : ''
          }
        >
          {groups.map((group) => {
            const open =
              review || (all ? !view.collapsed?.includes(group.id) : group.id === view.group);
            const title = group.fields[0].group || (groups.length === 1 ? '填写信息' : group.title);
            const missing = group.missing.length;
            const error = group.missing.find((field) => field.name === invalid);
            const answers = group.fields
              .map((field) => ({
                field,
                text: displayValue(field, values[field.name]),
              }))
              .filter((answer) => answer.text);
            // 折叠时只概括选项和日期，不在组标题展开联系方式、备注或文件名。
            const summary = missing
              ? '还差 ' + missing + ' 项'
              : answers
                  .filter(
                    ({ field }) =>
                      field.type === 'select' ||
                      field.type === 'multiselect' ||
                      field.type === 'date',
                  )
                  .slice(0, 3)
                  .map(({ text }) => text)
                  .join(' · ') || (answers.length ? '已填好' : '选填');
            const bodyID = request.id + '-group-' + group.id;

            // 按组填写时只展开当前组。展开全部后可以逐组收起，核对时点击组标题返回编辑。
            function toggle() {
              if (all) {
                const collapsed = view.collapsed ?? [];
                form.navigate({
                  ...view,
                  group: group.id,
                  collapsed: open
                    ? [...collapsed, group.id]
                    : collapsed.filter((id) => id !== group.id),
                });
              } else if (!review && open) {
                form.navigate({ mode: 'group', group: null });
              } else navigate({ mode: 'group', group: group.id });
            }

            return (
              <section key={group.id} className="min-w-0 border-t border-line">
                <h4>
                  <button
                    type="button"
                    data-group={group.id}
                    className="flex w-full min-w-0 scroll-mt-16 items-center gap-2.5 py-[15px] text-left max-[650px]:py-3"
                    aria-expanded={review ? undefined : open}
                    aria-controls={bodyID}
                    onClick={toggle}
                  >
                    <span className="flex min-w-0 flex-1 items-baseline justify-between gap-x-3.5 gap-y-0.5 max-[650px]:flex-wrap">
                      <span
                        className={
                          open
                            ? 'text-[15px] leading-[22px] font-semibold'
                            : 'text-[15px] leading-[22px] font-medium'
                        }
                      >
                        {title}
                      </span>
                      {!open && (
                        <span className="min-w-0 max-w-[65%] truncate text-right text-[13px] leading-5 font-normal text-ink-muted max-[650px]:max-w-full">
                          {summary}
                        </span>
                      )}
                    </span>
                    <span className="flex shrink-0 items-center gap-2 text-[13px] leading-5 font-normal text-ink-muted">
                      {review
                        ? '修改'
                        : open
                          ? missing
                            ? '还差 ' + missing + ' 项'
                            : '已填好'
                          : ''}
                      {!review && (
                        <span className={open ? 'rotate-180' : ''}>
                          <Chevron direction="down" />
                        </span>
                      )}
                    </span>
                  </button>
                </h4>
                <div id={bodyID} hidden={!open}>
                  {open &&
                    (review ? (
                      answers.length ? (
                        <dl className="grid grid-cols-[minmax(86px,0.8fr)_minmax(0,2.2fr)] gap-x-[15px] gap-y-[9px] pb-4 text-sm leading-[21px] [overflow-wrap:anywhere]">
                          {answers.map(({ field, text }) => (
                            <Fragment key={field.name}>
                              <dt className="text-ink-muted">{field.label}</dt>
                              <dd className="whitespace-pre-wrap">{text}</dd>
                            </Fragment>
                          ))}
                        </dl>
                      ) : (
                        <p className="ui-help pb-4">未填写选填项</p>
                      )
                    ) : (
                      <div className="grid min-w-0 gap-4 pb-[18px] max-[650px]:pb-4">
                        <FormFields
                          key={all ? 'all' : 'group'}
                          form={form}
                          fields={group.fields}
                          drawer={drawer || all || window.matchMedia('(max-width: 650px)').matches}
                        />
                        {error && (
                          <div className="ui-note ui-error" role="alert">
                            {issue(error, values[error.name])}
                          </div>
                        )}
                      </div>
                    ))}
                </div>
              </section>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2.5 border-t border-line pt-[15px] max-[650px]:gap-2 max-[650px]:pt-[13px]">
          <span
            className="min-w-[80px] flex-1 text-[13px] leading-5 text-ink-muted tabular-nums max-[480px]:basis-full"
            aria-live="polite"
          >
            {review
              ? request.description || '确认后发送给助手'
              : required.length
                ? '必填已完成 ' + complete + ' / ' + required.length
                : '均为选填'}
          </span>
          <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-[9px] max-[480px]:w-full max-[480px]:gap-[7px]">
            {review ? (
              <button
                type="button"
                className="ui-link px-1.5 max-[480px]:mr-auto max-[380px]:px-0"
                onClick={() => navigate({ mode: 'group', group: view.group ?? groups[0].id })}
              >
                返回修改
              </button>
            ) : (
              !drawer && (
                <button
                  type="button"
                  className="ui-link px-1.5 max-[480px]:mr-auto"
                  onClick={form.cancel}
                >
                  {cancelLabel || '取消'}
                </button>
              )
            )}
            <FormDraftButton form={form} />
            {review ? (
              <button
                type="button"
                className="ui-primary max-[380px]:px-2.5"
                disabled={!!firstMissing}
                onClick={() => form.submit()}
              >
                {submitting ? '处理中…' : request.submit_label || '确认提交'}
              </button>
            ) : (
              <button type="submit" className="ui-primary">
                {submitting ? '处理中…' : nextLabel}
              </button>
            )}
          </div>
        </div>
        {unfinishedFile && (
          <p className="ui-help">
            {form.saved
              ? '其他内容已暂存。重新打开时，未上传成功的附件需要重新选择。'
              : '只有上传成功的附件才会暂存。'}
          </p>
        )}
      </fieldset>
      <FormFeedback form={form} />
    </form>
  );
}
