// 本文件把 OpenUI 表单、确认、登录与四类独立问答组件接入聊天会话。只有服务端登记的当前消息能提交，流式草稿和分享预览保持只读。
import { useContext, type ReactNode } from 'react';
import { defineComponent, useIsStreaming } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { CredentialForm } from '../chat/credentials/CredentialForm.js';
import { usesGroupedForm } from '../chat/forms/draft.js';
import { GroupedForm } from '../chat/forms/GroupedForm.js';
import {
  InteractionContext,
  InteractionMessage,
  OpenUIBlockMeta,
  usesFormDrawer,
  type FormSession,
} from '../chat/forms/context.js';
import {
  canSubmit,
  FormDraftButton,
  FormFeedback,
  FormFields,
} from '../chat/forms/FormFields.js';
import { isQuestionComponent, QuestionCard } from './QuestionCard.js';
import type { PendingFormRequest } from '../../lib/serverEvents.js';

// 与 Go 的可选字符串一致，JSON null 和省略都表示没有补充文案。
const optionalText = z.string().nullish();

// 只从正文取得展示文案。可提交的字段定义、选项、默认值与请求 ID 来自服务端登记记录。
const presentation = z.object({
  title: z.string(),
  description: optionalText,
  badge: optionalText,
  value: optionalText,
  detail: optionalText,
  cancel_label: optionalText,
  submit_label: optionalText,
  max_selected: z.number().nullish(),
  options: z.array(z.string()).nullish(),
  choices: z
    .array(
      z.object({
        label: optionalText,
        description: optionalText,
        detail: optionalText,
        summary: optionalText,
      }),
    )
    .nullish(),
});
type Presentation = z.infer<typeof presentation>;
type ComponentName = NonNullable<PendingFormRequest['component']> | 'Credential';

// 标题旁的小字只显示额外信息，例如限选数或日期。
function Heading({ title, badge, hint }: { title: string; badge?: string; hint?: string }) {
  return (
    <header className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">{title}</h3>
      {badge && <span className="ui-badge">{badge}</span>}
      {hint && <span className="text-[13px] leading-5 text-ink-muted">{hint}</span>}
    </header>
  );
}

// FormCard 承载单槽表单（Form）与执行前确认（Confirm），受服务端唯一 pending 请求约束。
function FormCard({ form, spec }: { form: FormSession; spec: Presentation }) {
  const { request, values } = form;
  const kind = request.component;
  const confirm = kind === 'Confirm';
  const disabled = form.busy || form.needsSync;
  const allowed = confirm || canSubmit(form);
  const label = request.submit_label || (kind === 'Form' ? '提交' : '确认');
  const footer = (
    <div className={kind === 'Form' ? 'ui-actions gap-[9px]' : 'ui-actions'}>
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
      <Heading title={request.title} badge={spec.badge ?? undefined} />
      {request.description && !confirm && (
        <div className="text-sm leading-[21px] text-ink-secondary">{request.description}</div>
      )}
      <fieldset className="flex min-w-0 flex-col gap-[18px]" disabled={disabled}>
        {kind === 'Form' ? (
          <FormFields form={form}>{footer}</FormFields>
        ) : (
          <>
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
            {footer}
          </>
        )}
      </fieldset>
      <FormFeedback form={form} />
    </form>
  );
}

// 历史回执只传递真实状态。四类独立问答组件交由三态 QuestionCard 处理；表单与确认卡片永远不能再次授权。
function Interaction({ kind, spec }: { kind: ComponentName; spec: Presentation }) {
  const session = useContext(InteractionContext);
  const message = useContext(InteractionMessage);
  const { allowSingleInteraction } = useContext(OpenUIBlockMeta);
  const streaming = useIsStreaming();
  if (isQuestionComponent(kind)) {
    return <QuestionCard kind={kind} spec={spec} streaming={streaming} />;
  }
  const active = session?.active;
  const status = message?.formStatus;
  if (streaming || message?.isStreaming) return <div className="ui-help">正在准备交互…</div>;
  if (!message || !session || !allowSingleInteraction) return <div>{spec.title}</div>;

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

  // 只有已结束生成、请求 ID 所属消息和组件均匹配时才提供可操作控件。
  if (
    status !== 'pending' ||
    !active ||
    active.request.message_id !== message.id ||
    active.request.component !== kind ||
    active.request.title !== spec.title.trim()
  ) {
    const state =
      status === 'submitted'
        ? kind === 'Confirm'
          ? '已确认'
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
  interaction('Question', '点选或自行回答问题。'),
  interaction('Choice', '比较单选方案，选中后再提交。'),
  interaction('MultiChoice', '勾选多个偏好并提交。'),
  interaction('Confirm', '让用户明确同意或取消一项操作。'),
  interaction('QuickReply', '点选一条简短回复。'),
  interaction('Credential', '选择同站已保存账号或加密提交新账号，供浏览器代填。'),
];
