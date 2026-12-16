// 本文件把 OpenUI 表单、问答与网站登录接入聊天会话。只有服务端登记的当前消息能提交，流式草稿和分享预览保持只读。
import { useContext, useRef, useState, type ReactNode } from 'react';
import { defineComponent, useIsStreaming } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { CredentialForm } from '../chat/credentials/CredentialForm.js';
import { usesGroupedForm } from '../chat/forms/draft.js';
import { GroupedForm } from '../chat/forms/GroupedForm.js';
import {
  InteractionContext,
  InteractionMessage,
  usesFormDrawer,
  type FormSession,
} from '../chat/forms/context.js';
import {
  canSubmit,
  FormDraftButton,
  FormFeedback,
  FormFields,
  GrowingText,
  Options,
} from '../chat/forms/FormFields.js';
import type { PendingFormRequest } from '../../lib/serverEvents.js';

// 与 Go 的可选字符串一致，JSON null 和省略都表示没有补充文案。
const optionalText = z.string().nullish();

// 只从正文取得展示文案。表单字段、默认值、可提交的选择和请求 ID 来自账号下的待填记录。
const presentation = z.object({
  title: z.string(),
  description: optionalText,
  badge: optionalText,
  value: optionalText,
  detail: optionalText,
  cancel_label: optionalText,
  choices: z
    .array(
      z.object({
        label: z.string(),
        description: optionalText,
        detail: optionalText,
        summary: optionalText,
      }),
    )
    .nullish(),
});
type Presentation = z.infer<typeof presentation>;
type ComponentName = NonNullable<PendingFormRequest['component']> | 'Credential';

// 标题旁的小字只显示额外信息，例如限选数、日期或「点选即回复」。
function Heading({ title, badge, hint }: { title: string; badge?: string; hint?: string }) {
  return (
    <header className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">{title}</h3>
      {badge && <span className="ui-badge">{badge}</span>}
      {hint && <span className="text-[13px] leading-5 text-ink-muted">{hint}</span>}
    </header>
  );
}

// 提问将答案直接作为用户的一条回复。没有选项说明时用短答，仍可展开自由输入。
function Question({
  spec,
  form,
  onCorrect,
  onClose,
}: {
  spec: Presentation;
  form?: FormSession;
  onCorrect?: (text: string, id: string) => Promise<string>;
  onClose?: () => void;
}) {
  const choices = spec.choices ?? [];
  const compact = choices.every((choice) => !choice.description);
  const [writing, setWriting] = useState(false);
  const [revision, setRevision] = useState('');
  const [sending, setSending] = useState(false);
  const [error, setError] = useState('');
  const correction = useRef<{ text: string; id: string } | null>(null);
  const value = typeof form?.values.answer === 'string' ? form.values.answer : revision;
  const busy = form?.busy || form?.needsSync || sending;

  // 上一次更正的网络结果未知时，重试同一回答要沿用消息 ID，不能重复落库。
  async function answer(raw: string) {
    const text = raw.trim();
    if (!text || busy) return;
    if (form) {
      form.submit({ answer: text });
      return;
    }
    if (!onCorrect) return;
    const message = '关于「' + spec.title + '」，我改选：' + text;
    if (correction.current?.text !== message)
      correction.current = { id: crypto.randomUUID(), text: message };
    setSending(true);
    const failure = await onCorrect(message, correction.current.id);
    setSending(false);
    if (failure) setError(failure);
    else onClose?.();
  }

  // 数字快捷键只在选项列表获得焦点时生效，避免拦截聊天输入框和中文输入法按键。
  const actions = (
    <div
      className={compact ? 'ui-replies' : 'ui-answers'}
      role="group"
      aria-label={spec.title}
      onKeyDown={(event) => {
        if (
          event.nativeEvent.isComposing ||
          event.altKey ||
          event.ctrlKey ||
          event.metaKey ||
          event.shiftKey ||
          event.repeat
        )
          return;
        if (!/^[1-9]$/.test(event.key)) return;
        const choice = choices[Number(event.key) - 1];
        if (choice) {
          event.preventDefault();
          void answer(choice.label);
        }
      }}
    >
      {choices.map((choice, i) => (
        <button
          type="button"
          key={choice.label}
          aria-keyshortcuts={i < 9 ? String(i + 1) : undefined}
          className={compact ? 'ui-suggestion' : 'ui-answer'}
          onClick={() => void answer(choice.label)}
        >
          {compact ? (
            choice.label
          ) : (
            <>
              <kbd aria-hidden="true">{i + 1}</kbd>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-[15px] leading-[22px] font-medium">{choice.label}</span>
                {choice.description && (
                  <span className="text-sm leading-[21px] font-normal text-ink-muted max-[540px]:text-[13px] max-[540px]:leading-5">
                    {choice.description}
                  </span>
                )}
              </span>
              <svg
                viewBox="0 0 24 24"
                aria-hidden="true"
                className="size-4 shrink-0 fill-none stroke-current stroke-[1.7] text-ink-muted [stroke-linecap:round] [stroke-linejoin:round] max-[355px]:hidden"
              >
                <path d="m9 6 6 6-6 6" />
              </svg>
            </>
          )}
        </button>
      ))}
      {compact && !writing && (
        <button type="button" className="ui-link" onClick={() => setWriting(true)}>
          自己回答
        </button>
      )}
    </div>
  );

  return (
    <section className={compact ? 'flex flex-col gap-3' : 'openui-panel flex flex-col gap-3.5'}>
      {compact ? (
        <div>{spec.title}</div>
      ) : (
        <Heading title={spec.title} hint={form ? '点选即回复' : '更正回答'} />
      )}
      {spec.description && <div className="ui-help">{spec.description}</div>}
      <fieldset className="flex min-w-0 flex-col gap-3.5" disabled={busy}>
        {actions}
        {(!compact || writing) && (
          <div className="ui-free">
            <GrowingText
              rows={1}
              aria-label="输入自己的回答"
              placeholder="也可以自己回答…"
              maxLength={500}
              value={value}
              onChange={(event) =>
                form ? form.update('answer', event.target.value) : setRevision(event.target.value)
              }
              onKeyDown={(event) => {
                if (
                  event.key === 'Enter' &&
                  !event.shiftKey &&
                  !event.nativeEvent.isComposing &&
                  event.nativeEvent.keyCode !== 229
                ) {
                  event.preventDefault();
                  void answer(value);
                }
              }}
            />
            <button
              type="button"
              className="ui-link shrink-0"
              onClick={form ? form.cancel : onClose}
            >
              {form ? spec.cancel_label || '跳过' : '取消'}
            </button>
            <button
              className="ui-send"
              type="button"
              aria-label="发送回答"
              disabled={!value.trim()}
              onClick={() => void answer(value)}
            >
              <svg
                viewBox="0 0 24 24"
                aria-hidden="true"
                className="size-4 fill-none stroke-current stroke-2 [stroke-linecap:round] [stroke-linejoin:round]"
              >
                <path d="M12 19V5m-6 6 6-6 6 6" />
              </svg>
            </button>
          </div>
        )}
        {compact && !writing && onClose && (
          <button className="ui-link self-start" type="button" onClick={onClose}>
            取消更正
          </button>
        )}
      </fieldset>
      {busy && !form?.needsSync && (
        <span className="ui-help" role="status">
          发送中…
        </span>
      )}
      {form && <FormFeedback form={form} />}
      {error && (
        <p className="ui-note ui-error" role="alert">
          {error}
        </p>
      )}
    </section>
  );
}

// 对比型单选可以先切换再提交。右侧值和底部摘要只做展示，提交值取自服务端选项。
function ChoiceRows({ form, spec }: { form: FormSession; spec: Presentation }) {
  return (
    <div className="ui-choices" role="radiogroup" aria-label={form.request.title}>
      {form.request.fields[0].options?.map((label, i) => {
        const item = spec.choices?.[i];
        // 时间段沿用两端数值与中间说明的排版。提交与回显始终使用完整标签。
        const times = item?.description && /^(\d{1,2}:\d{2})\s*→\s*(\d{1,2}:\d{2})$/.exec(label);
        return (
          <label className="ui-choice" key={label}>
            <input
              type="radio"
              name={form.request.id}
              checked={form.values.answer === label}
              onChange={() => form.update('answer', label)}
            />
            {times ? (
              <span className="openui-pair mr-auto min-w-0 max-w-[328px] flex-1 text-[19px] leading-[26px] font-semibold tracking-[-0.025em] max-[600px]:gap-[7px] max-[355px]:gap-[5px] max-[355px]:text-[16px]">
                <time>{times[1]}</time>
                <span className="min-w-0 text-center text-[13px] leading-5 font-normal tracking-normal text-ink-muted max-[600px]:gap-1 max-[600px]:text-xs max-[355px]:gap-0">
                  {item.description}
                </span>
                <time>{times[2]}</time>
              </span>
            ) : (
              <span className="min-w-0 flex-1">
                <span className="block text-[17px] leading-6 font-semibold tracking-[-0.02em]">
                  {label}
                </span>
                {item?.description && <span className="ui-help">{item.description}</span>}
              </span>
            )}
            {item?.detail && (
              <span className="max-w-[40%] text-right text-[17px] leading-6 font-semibold">
                {item.detail}
              </span>
            )}
          </label>
        );
      })}
    </div>
  );
}

// 根据字段生成确认前的摘要，避免把展示值重新拼成模型参数。
function FormCard({ form, spec }: { form: FormSession; spec: Presentation }) {
  const { request, values } = form;
  const kind = request.component;
  const field = request.fields[0];
  const confirm = kind === 'Confirm';
  const multi = kind === 'MultiChoice';
  const count = Array.isArray(values.answer) ? values.answer.length : 0;
  const disabled = form.busy || form.needsSync;
  const allowed = confirm || canSubmit(form);
  const summary =
    kind === 'Choice'
      ? spec.choices?.find((item) => item.label.trim() === values.answer)?.summary
      : undefined;
  const badge = multi && field.max_selected ? '最多选 ' + field.max_selected + ' 项' : spec.badge;
  const label = request.submit_label || (kind === 'Form' ? '提交' : confirm ? '确认' : '选好了');
  const footer = (
    <div className={kind === 'Form' ? 'ui-actions gap-[9px]' : 'ui-actions'}>
      {multi && (
        <span className="ui-help mr-auto" aria-live="polite">
          {count === field.max_selected ? '已选满 ' : '已选 '}
          {count} 项
        </span>
      )}
      {summary && (
        <span className="mr-auto text-sm text-ink-secondary" aria-live="polite">
          {summary}
        </span>
      )}
      <button
        type="button"
        className={kind === 'Form' ? 'ui-link mr-auto px-1.5' : 'ui-link'}
        onClick={form.cancel}
      >
        {spec.cancel_label || (confirm ? '不用了' : '取消')}
      </button>
      {kind === 'Form' && <FormDraftButton form={form} />}
      <button type="submit" className="ui-primary" disabled={!allowed}>
        {form.busy && !form.saving ? '处理中…' : label}
      </button>
    </div>
  );

  return (
    <form
      className="openui-panel openui-card"
      autoComplete="off"
      onSubmit={(event) => {
        event.preventDefault();
        if (!disabled && allowed) form.submit(confirm ? { answer: true } : values);
      }}
    >
      <Heading title={request.title} badge={badge ?? undefined} />
      {request.description && !confirm && (
        <div className="text-sm leading-[21px] text-ink-secondary">{request.description}</div>
      )}
      <fieldset className="flex min-w-0 flex-col gap-[18px]" disabled={disabled}>
        {kind === 'Form' ? (
          <FormFields form={form}>{footer}</FormFields>
        ) : (
          <>
            {kind === 'Choice' && <ChoiceRows form={form} spec={spec} />}
            {multi && <Options form={form} field={field} />}
            {confirm && (
              <div className="ui-confirm">
                {(spec.value || spec.detail) && (
                  <div className="min-w-0">
                    <span className="block text-[24px] leading-8 font-semibold tracking-[-0.03em]">
                      {spec.value}
                    </span>
                    <span className="ui-help">{spec.detail}</span>
                  </div>
                )}
                {request.description && (
                  <div className="min-w-0 text-[15px] leading-[23px] text-ink-secondary">
                    {request.description}
                  </div>
                )}
              </div>
            )}
            {footer}
          </>
        )}
      </fieldset>
      <FormFeedback form={form} />
    </form>
  );
}

// 快捷回复只允许发送已登记的短答案，用户也可以直接从聊天框另行回答。
function QuickReplies({ form }: { form: FormSession }) {
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div>{form.request.title}</div>
      {form.request.description && <div className="ui-help">{form.request.description}</div>}
      <fieldset className="ui-replies" disabled={form.busy || form.needsSync}>
        {form.request.fields[0].options?.map((label) => (
          <button
            key={label}
            className="ui-suggestion"
            type="button"
            onClick={() => form.submit({ answer: label })}
          >
            {label}
          </button>
        ))}
      </fieldset>
      <FormFeedback form={form} />
    </div>
  );
}

// 历史回执只传递真实状态。重选是新的聊天消息，确认卡片永远不能再次授权。
function Interaction({ kind, spec }: { kind: ComponentName; spec: Presentation }) {
  const session = useContext(InteractionContext);
  const message = useContext(InteractionMessage);
  const streaming = useIsStreaming();
  const [editing, setEditing] = useState(false);
  const active = session?.active;
  const status = message?.formStatus;
  if (streaming || message?.isStreaming) return <div className="ui-help">正在准备交互…</div>;
  if (!message || !session) return <div>{spec.title}</div>;

  // 站点和账号只从已登录用户的待填记录读取。历史、分享和其他消息都拿不到输入控件。
  const login = session.credential;
  if (kind === 'Credential' && !status && !session.sandboxAvailable) {
    return <div className="ui-note">当前账号暂时无法使用浏览器登录。</div>;
  }
  if (kind === 'Credential' && status === 'pending' && login?.request.message_id === message.id) {
    return (
      <section className="openui-panel openui-card" data-credential="">
        <Heading title={spec.title} badge={login.request.site} />
        <CredentialForm key={login.request.id} login={login} />
      </section>
    );
  }

  if (status === 'submitted' && kind === 'Question') {
    if (editing)
      return <Question spec={spec} onCorrect={session.correct} onClose={() => setEditing(false)} />;
    return (
      <div className="flex items-baseline gap-3">
        <span>{spec.title}</span>
        <button type="button" className="ui-link shrink-0" onClick={() => setEditing(true)}>
          重选
        </button>
      </div>
    );
  }

  // 只有已结束生成、请求 ID 所属消息和组件均匹配时才提供可操作控件。
  if (
    status !== 'pending' ||
    !active ||
    active.request.message_id !== message.id ||
    active.request.component !== kind ||
    active.request.title !== spec.title.trim()
  ) {
    if (status === 'submitted' && kind === 'QuickReply') return <div>{spec.title}</div>;
    const state =
      status === 'submitted'
        ? kind === 'Confirm'
          ? '已确认'
          : kind === 'Choice'
            ? '已选择'
            : '已提交'
        : status === 'cancelled'
          ? '已取消'
          : status === 'superseded'
            ? '已替换'
            : status === 'pending'
              ? '等待同步'
              : '不可用';
    return (
      <div className="ui-receipt">
        <span>{spec.title}</span>
        <span className="ui-badge">{state}</span>
      </div>
    );
  }
  if (usesFormDrawer(active.request))
    return <div className="ui-note">请在输入框上方填写「{active.request.title}」。</div>;
  if (kind === 'Question') return <Question form={active} spec={spec} />;
  if (kind === 'QuickReply') return <QuickReplies form={active} />;
  if (kind === 'Form' && usesGroupedForm(active.request)) {
    return (
      <GroupedForm
        key={active.request.id}
        form={active}
        cancelLabel={spec.cancel_label ?? undefined}
      />
    );
  }
  return <FormCard form={active} spec={spec} />;
}

// 每个组件只接收一个位置参数。流式过程中参数可能不完整，等到有标题再展示。
function interaction(kind: ComponentName, description: string) {
  const schema = z.object({ spec: presentation });
  return defineComponent({
    name: kind,
    description,
    props: schema,
    component: ({ props }): ReactNode => {
      const parsed = schema.safeParse(props);
      return parsed.success ? <Interaction kind={kind} spec={parsed.data.spec} /> : null;
    },
  });
}

export const interactionComponents = [
  interaction('Form', '收集关联字段，长表单按组填写、核对后一次提交。'),
  interaction('Question', '点选或自行回答问题，允许后续更正。'),
  interaction('Choice', '比较单选方案，选中后再提交。'),
  interaction('MultiChoice', '勾选多个偏好并提交。'),
  interaction('Confirm', '让用户明确同意或取消一项操作。'),
  interaction('QuickReply', '点选一条简短回复。'),
  interaction('Credential', '选择同站已保存账号或加密提交新账号，供浏览器代填。'),
];
