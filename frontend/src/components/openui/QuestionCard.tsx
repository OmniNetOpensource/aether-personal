// 本文件实现四类独立问答组件（Question/Choice/MultiChoice/QuickReply）的单向三态（preparing → active → answered）：未回答前完整展开，仅在回答或跳过后折叠为只读。

import { useContext, useRef, useState } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { Atom } from 'effect/reactivity';
import { formatCauseError, HttpApiError } from '../../lib/errors.js';
import {
  answerQuestionAtom,
  skipQuestionAtom,
  syncQuestionMessageAtom,
} from '../../lib/runtime.js';
import type { MessageQuestion } from '../../lib/serverEvents.js';
import { InteractionContext, InteractionMessage, QuestionPosition } from '../chat/forms/context.js';
import { GrowingText } from '../chat/forms/FormFields.js';
import { InteractionReceipt } from './InteractionReceipt.js';

export type QuestionComponentName = 'Question' | 'Choice' | 'MultiChoice' | 'QuickReply';

export interface QuestionChoice {
  readonly label?: string | null;
  readonly description?: string | null;
  readonly detail?: string | null;
  readonly summary?: string | null;
}

export interface QuestionSpec {
  readonly title: string;
  readonly description?: string | null;
  readonly badge?: string | null;
  readonly cancel_label?: string | null;
  readonly submit_label?: string | null;
  readonly choices?: readonly QuestionChoice[] | null;
  readonly options?: readonly string[] | null;
  readonly max_selected?: number | null;
}

// QuestionCardState 表达单道问答的严格单向生命周期：流式生成中 → 未回答展开态 → 已回答/已跳过折叠只读态。
export type QuestionCardState =
  | { readonly kind: 'preparing' }
  | {
      readonly kind: 'active';
      readonly question: MessageQuestion;
      readonly messageID: string;
      readonly token: string;
    }
  | {
      readonly kind: 'answered';
      readonly status: 'answered' | 'skipped';
      readonly answer: string;
    };

const stackChildrenRoot = /^root\s*=\s*Stack\(\s*\[([^\]]*)\]/;
const questionLine = /^([a-zA-Z_]\w*)\s*=\s*(Question|Choice|MultiChoice|QuickReply)\s*\(/;
const openUIIdent = /^[a-zA-Z_]\w*$/;

// isQuestionComponent 判断 OpenUI 组件名是否属于走独立 message_questions 生命周期的四类问答组件。
export function isQuestionComponent(name: unknown): name is QuestionComponentName {
  return (
    name === 'Question' || name === 'Choice' || name === 'MultiChoice' || name === 'QuickReply'
  );
}

// countOpenUIQuestions 按与后端 inline_forms.go 相同的 Stack 引用规则统计单个 openui 块内的独立问答数量，用于确定多块顺序偏移。
export function countOpenUIQuestions(code: string): number {
  const lines = code
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
  if (lines.length === 0) return 0;
  const stackMatch = stackChildrenRoot.exec(lines[0]);
  if (!stackMatch) return 0;
  const defined = new Set<string>();
  for (let i = 1; i < lines.length; i += 1) {
    const match = questionLine.exec(lines[i]);
    if (match) defined.add(match[1]);
  }
  if (defined.size === 0) return 0;
  const seen = new Set<string>();
  let count = 0;
  for (const rawIdent of stackMatch[1].split(',')) {
    const ident = rawIdent.trim();
    if (!openUIIdent.test(ident) || !defined.has(ident) || seen.has(ident)) continue;
    seen.add(ident);
    count += 1;
  }
  return count;
}

// resolveQuestionState 根据流式标记、消息内独立问题记录与会话令牌推导唯一三态。
export function resolveQuestionState({
  streaming,
  isMessageStreaming,
  messageID,
  formStatus,
  token,
  record,
}: {
  streaming: boolean;
  isMessageStreaming: boolean;
  messageID: string | null;
  formStatus?: string;
  token: string | null;
  record: MessageQuestion | null;
}): QuestionCardState {
  if (streaming || isMessageStreaming) return { kind: 'preparing' };
  if (messageID && token && record && record.status === 'active') {
    return { kind: 'active', question: record, messageID, token };
  }
  const skipped = record ? record.status === 'skipped' : formStatus === 'cancelled';
  return {
    kind: 'answered',
    status: skipped ? 'skipped' : 'answered',
    answer: record?.answer ?? '',
  };
}

// buildQuestionReceiptBody 为已回答或已跳过的四类问答卡片渲染只读说明与全部候选项，并轻度标出用户当时选中的条目。
function buildQuestionReceiptBody(
  kind: QuestionComponentName,
  spec: QuestionSpec,
  status: 'answered' | 'skipped',
  answer: string,
) {
  const description = spec.description?.trim() || '';
  const choices = (spec.choices ?? []).flatMap((choice) => {
    const label = choice.label?.trim();
    return label
      ? [
          {
            label,
            description: choice.description?.trim() || '',
            detail: choice.detail?.trim() || '',
            summary: choice.summary?.trim() || '',
          },
        ]
      : [];
  });
  const options = (spec.options ?? []).map((item) => item.trim()).filter(Boolean);
  if (!description && choices.length === 0 && options.length === 0) return null;

  const trimmedAnswer = status === 'answered' ? answer.trim() : '';
  const selectedMulti =
    kind === 'MultiChoice' && trimmedAnswer
      ? new Set(trimmedAnswer.split('、').map((item) => item.trim()))
      : null;
  const isSelected = (label: string) =>
    trimmedAnswer !== '' &&
    (selectedMulti ? selectedMulti.has(label) || trimmedAnswer === label : trimmedAnswer === label);

  return (
    <>
      {description && (
        <p className="m-0 text-sm leading-[21px] whitespace-pre-wrap text-ink-secondary [overflow-wrap:anywhere]">
          {description}
        </p>
      )}
      {choices.length > 0 && (
        <ul className="flex min-w-0 flex-col gap-1.5">
          {choices.map((choice, index) => {
            const selected = isSelected(choice.label);
            return (
              <li
                key={`${choice.label}:${index}`}
                className={`flex min-w-0 items-start justify-between gap-3 rounded-md px-2.5 py-2 ${selected ? 'bg-surface-muted text-ink' : 'text-ink-secondary'}`}
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span
                      className={`text-sm leading-[21px] [overflow-wrap:anywhere] ${selected ? 'font-medium text-ink' : 'font-normal text-ink-secondary'}`}
                    >
                      {choice.label}
                    </span>
                    {selected && (
                      <svg
                        role="img"
                        aria-label="已选"
                        viewBox="0 0 24 24"
                        className="size-3.5 shrink-0 fill-none stroke-current stroke-[2] text-ink [stroke-linecap:round] [stroke-linejoin:round]"
                      >
                        <path d="M5 13l4 4L19 7" />
                      </svg>
                    )}
                  </div>
                  {choice.description && (
                    <div className="mt-0.5 text-[13px] leading-5 text-ink-muted [overflow-wrap:anywhere]">
                      {choice.description}
                    </div>
                  )}
                  {choice.summary && (
                    <div className="mt-0.5 text-[13px] leading-5 text-ink-secondary [overflow-wrap:anywhere]">
                      {choice.summary}
                    </div>
                  )}
                </div>
                {choice.detail && (
                  <span className="shrink-0 text-right text-sm leading-[21px] font-medium tabular-nums text-ink">
                    {choice.detail}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {choices.length === 0 && options.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {options.map((option, index) => {
            const selected = isSelected(option);
            return (
              <span
                key={`${option}:${index}`}
                className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-3 py-1 text-[13px] leading-5 [overflow-wrap:anywhere] ${selected ? 'border-line-strong bg-surface-muted font-medium text-ink' : 'border-line text-ink-secondary'}`}
              >
                {selected && (
                  <svg
                    aria-hidden="true"
                    viewBox="0 0 24 24"
                    className="size-3 shrink-0 fill-none stroke-current stroke-[2.2] [stroke-linecap:round] [stroke-linejoin:round]"
                  >
                    <path d="M5 13l4 4L19 7" />
                  </svg>
                )}
                {option}
              </span>
            );
          })}
        </div>
      )}
    </>
  );
}

// QuestionCard 独立管理单道问答（Question/Choice/MultiChoice/QuickReply）的回答与跳过请求，多题并行且互不干扰。
export function QuestionCard({
  kind,
  spec,
  streaming,
}: {
  kind: QuestionComponentName;
  spec: QuestionSpec;
  streaming: boolean;
}) {
  const session = useContext(InteractionContext);
  const message = useContext(InteractionMessage);
  const position = useContext(QuestionPosition);
  const trimmedTitle = spec.title.trim();
  const record =
    message?.questions?.find(
      (item) =>
        item.position === position &&
        item.title === trimmedTitle &&
        (!item.component || item.component === kind),
    ) ?? null;

  const state = resolveQuestionState({
    streaming,
    isMessageStreaming: message?.isStreaming === true,
    messageID: message?.id ?? null,
    formStatus: message?.formStatus,
    token: session?.token ?? null,
    record,
  });

  const questionID = record?.id ?? '';
  const answerAction = answerQuestionAtom(questionID);
  const skipAction = skipQuestionAtom(questionID);
  const runAnswer = useAtomSet(answerAction, { mode: 'promiseExit' });
  const resetAnswer = useAtomSet(answerAction);
  const runSkip = useAtomSet(skipAction, { mode: 'promiseExit' });
  const resetSkip = useAtomSet(skipAction);
  const syncQuestionMessage = useAtomSet(syncQuestionMessageAtom, { mode: 'promiseExit' });

  const [writing, setWriting] = useState(false);
  const [draft, setDraft] = useState('');
  const [selectedChoice, setSelectedChoice] = useState<string | null>(null);
  const [selectedMulti, setSelectedMulti] = useState<readonly string[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const inFlight = useRef(false);

  // 已回答或已跳过态折叠为只读回执条，支持展开回看原说明与候选项，始终禁止再次回答。
  if (state.kind === 'answered') {
    const badge = state.status === 'skipped' ? '已跳过' : kind === 'Choice' ? '已选择' : '已回答';
    return (
      <InteractionReceipt title={spec.title} badge={badge} subtitle={state.answer || undefined}>
        {buildQuestionReceiptBody(kind, spec, state.status, state.answer)}
      </InteractionReceipt>
    );
  }

  // 流式阶段统一用卡片外框只读展示已解析的标题、说明与选项，避免结构跳变。
  if (state.kind === 'preparing') {
    const streamedChoices = (spec.choices ?? []).flatMap((choice) => {
      const label = choice.label?.trim();
      return label ? [{ label, description: choice.description }] : [];
    });
    const streamedOptions = (spec.options ?? []).map((item) => item.trim()).filter(Boolean);
    return (
      <section className="openui-panel flex flex-col gap-3.5">
        <header className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">
            {spec.title}
          </h3>
          <span className="text-[13px] leading-5 text-ink-muted">生成中…</span>
        </header>
        {spec.description && <div className="ui-help">{spec.description}</div>}
        {streamedChoices.length > 0 && (
          <div className="ui-answers" role="group" aria-label={spec.title}>
            {streamedChoices.map((choice, index) => (
              <div key={`${choice.label}:${index}`} data-readonly="" className="ui-answer">
                <kbd aria-hidden="true">{index + 1}</kbd>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="text-[15px] leading-[22px] font-medium">{choice.label}</span>
                  {choice.description && (
                    <span className="text-sm leading-[21px] font-normal text-ink-muted max-[540px]:text-[13px] max-[540px]:leading-5">
                      {choice.description}
                    </span>
                  )}
                </span>
              </div>
            ))}
          </div>
        )}
        {streamedChoices.length === 0 && streamedOptions.length > 0 && (
          <div className="ui-replies" role="group" aria-label={spec.title}>
            {streamedOptions.map((option, index) => (
              <div key={`${option}:${index}`} data-readonly="" className="ui-suggestion">
                {option}
              </div>
            ))}
          </div>
        )}
      </section>
    );
  }

  const activeState = state;
  const field = activeState.question.fields?.[0];
  const title = activeState.question.title;
  const description = activeState.question.description || spec.description || '';
  const submitLabel = activeState.question.submit_label || spec.submit_label || '';

  // 统一处理回答与跳过的并发锁、409 跨端同步与失败回显。
  async function execute(action: () => Promise<Exit.Exit<void, unknown>>, fallback: string) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError('');
    try {
      const result = await action();
      if (Exit.isSuccess(result)) return;
      const failure = Option.getOrNull(Cause.findErrorOption(result.cause));
      if (failure instanceof HttpApiError && failure.status === 409) {
        const synced = await syncQuestionMessage(activeState.messageID);
        if (Exit.isFailure(synced)) {
          setError('该问题已在其他端处理，但同步失败，请刷新页面。');
        }
        return;
      }
      setError(formatCauseError(result.cause, fallback));
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  function submitTextAnswer(raw: string) {
    const text = raw.trim();
    if (!text) return;
    void execute(
      () =>
        runAnswer({ token: activeState.token, answer: text }).finally(() =>
          resetAnswer(Atom.Reset),
        ),
      '提交回答失败，请重试。',
    );
  }

  function submitMultiAnswer(items: readonly string[]) {
    if (items.length === 0) return;
    void execute(
      () =>
        runAnswer({ token: activeState.token, answer: items }).finally(() =>
          resetAnswer(Atom.Reset),
        ),
      '提交选择失败，请重试。',
    );
  }

  function submitSkip() {
    void execute(
      () => runSkip({ token: activeState.token }).finally(() => resetSkip(Atom.Reset)),
      '跳过问题失败，请重试。',
    );
  }

  const feedback = (
    <>
      {busy && (
        <span className="ui-help" role="status">
          发送中…
        </span>
      )}
      {error && (
        <p className="ui-note ui-error" role="alert">
          {error}
        </p>
      )}
    </>
  );

  // QuickReply：点选服务端登记的短回复立即发送，同时支持跳过。
  if (kind === 'QuickReply') {
    const options = field?.options ?? [];
    return (
      <div className="flex min-w-0 flex-col gap-3">
        <div>{title}</div>
        {description && <div className="ui-help">{description}</div>}
        <fieldset className="ui-replies" disabled={busy}>
          {options.map((label) => (
            <button
              key={label}
              className="ui-suggestion"
              type="button"
              onClick={() => submitTextAnswer(label)}
            >
              {label}
            </button>
          ))}
          <button type="button" className="ui-link text-ink-muted" onClick={submitSkip}>
            {spec.cancel_label || '跳过'}
          </button>
        </fieldset>
        {feedback}
      </div>
    );
  }

  // Choice / MultiChoice：先在卡片内选好再提交，选项与限选数均取自服务端字段定义。
  if (kind === 'Choice' || kind === 'MultiChoice') {
    const options = field?.options ?? [];
    const defaultChoice = typeof field?.default_value === 'string' ? field.default_value : '';
    const choiceValue = selectedChoice ?? defaultChoice;
    const defaultMulti = Array.isArray(field?.default_value)
      ? field.default_value.filter((item): item is string => typeof item === 'string')
      : [];
    const multiValue = selectedMulti ?? defaultMulti;
    const maxSelected = field?.max_selected;
    const full = maxSelected !== undefined && multiValue.length >= maxSelected;
    const badge =
      kind === 'MultiChoice' && maxSelected ? '最多选 ' + maxSelected + ' 项' : spec.badge;
    const summary =
      kind === 'Choice'
        ? spec.choices?.find((item) => item.label?.trim() === choiceValue)?.summary
        : undefined;
    const allowed = kind === 'Choice' ? choiceValue.trim() !== '' : multiValue.length > 0;

    return (
      <form
        className="openui-panel openui-card"
        autoComplete="off"
        onSubmit={(event) => {
          event.preventDefault();
          if (busy || !allowed) return;
          if (kind === 'Choice') submitTextAnswer(choiceValue);
          else submitMultiAnswer(multiValue);
        }}
      >
        <header className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">
            {title}
          </h3>
          {badge && <span className="ui-badge">{badge}</span>}
        </header>
        {description && (
          <div className="text-sm leading-[21px] text-ink-secondary">{description}</div>
        )}
        <fieldset className="flex min-w-0 flex-col gap-[18px]" disabled={busy}>
          {kind === 'Choice' ? (
            <div className="ui-choices" role="radiogroup" aria-label={title}>
              {options.map((label, index) => {
                const item = spec.choices?.[index];
                const times =
                  item?.description && /^(\d{1,2}:\d{2})\s*→\s*(\d{1,2}:\d{2})$/.exec(label);
                return (
                  <label className="ui-choice" key={label}>
                    <input
                      type="radio"
                      name={activeState.question.id}
                      checked={choiceValue === label}
                      onChange={() => {
                        setSelectedChoice(label);
                        if (error) setError('');
                      }}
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
          ) : (
            <div className="ui-pills" data-multiple="true" role="group" aria-label={title}>
              {options.map((option) => {
                const checked = multiValue.includes(option);
                return (
                  <label key={option} className="ui-pill">
                    <input
                      type="checkbox"
                      name={activeState.question.id}
                      checked={checked}
                      disabled={!checked && full}
                      onChange={() => {
                        setSelectedMulti(
                          checked
                            ? multiValue.filter((item) => item !== option)
                            : [...multiValue, option],
                        );
                        if (error) setError('');
                      }}
                    />
                    {checked && (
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
            </div>
          )}
          <div className="ui-actions">
            {kind === 'MultiChoice' && (
              <span className="ui-help mr-auto" aria-live="polite">
                {multiValue.length === maxSelected ? '已选满 ' : '已选 '}
                {multiValue.length} 项
              </span>
            )}
            {summary && (
              <span className="mr-auto text-sm text-ink-secondary" aria-live="polite">
                {summary}
              </span>
            )}
            <button type="button" className="ui-link" onClick={submitSkip}>
              {spec.cancel_label || '跳过'}
            </button>
            <button type="submit" className="ui-primary" disabled={!allowed}>
              {busy ? '处理中…' : submitLabel || '选好了'}
            </button>
          </div>
        </fieldset>
        {error && (
          <p className="ui-note ui-error" role="alert">
            {error}
          </p>
        )}
      </form>
    );
  }

  // Question：点选建议项或自由输入回答，支持 1–9 快捷键与跳过。
  const choices = (spec.choices ?? []).flatMap((choice) => {
    const label = choice.label?.trim();
    return label ? [{ label, description: choice.description }] : [];
  });
  const compact = choices.length > 0 && choices.every((choice) => !choice.description);

  return (
    <section className={compact ? 'flex flex-col gap-3' : 'openui-panel flex flex-col gap-3.5'}>
      {compact ? (
        <div>{title}</div>
      ) : (
        <header className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">
            {title}
          </h3>
          <span className="text-[13px] leading-5 text-ink-muted">点选即回复</span>
        </header>
      )}
      {description && <div className="ui-help">{description}</div>}
      <fieldset className="flex min-w-0 flex-col gap-3.5" disabled={busy}>
        {choices.length > 0 && (
          <div
            className={compact ? 'ui-replies' : 'ui-answers'}
            role="group"
            aria-label={title}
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
                submitTextAnswer(choice.label);
              }
            }}
          >
            {choices.map((choice, index) => (
              <button
                type="button"
                key={`${choice.label}:${index}`}
                aria-keyshortcuts={index < 9 ? String(index + 1) : undefined}
                className={compact ? 'ui-suggestion' : 'ui-answer'}
                onClick={() => submitTextAnswer(choice.label)}
              >
                {compact ? (
                  choice.label
                ) : (
                  <>
                    <kbd aria-hidden="true">{index + 1}</kbd>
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
              <>
                <button type="button" className="ui-link" onClick={() => setWriting(true)}>
                  自己回答
                </button>
                <button type="button" className="ui-link text-ink-muted" onClick={submitSkip}>
                  {spec.cancel_label || '跳过'}
                </button>
              </>
            )}
          </div>
        )}
        {(!compact || writing) && (
          <div className="ui-free">
            <GrowingText
              rows={1}
              aria-label="输入自己的回答"
              placeholder="也可以自己回答…"
              maxLength={500}
              value={draft}
              onChange={(event) => {
                setDraft(event.target.value);
                if (error) setError('');
              }}
              onKeyDown={(event) => {
                if (
                  event.key === 'Enter' &&
                  !event.shiftKey &&
                  !event.nativeEvent.isComposing &&
                  event.nativeEvent.keyCode !== 229
                ) {
                  event.preventDefault();
                  submitTextAnswer(draft);
                }
              }}
            />
            <button type="button" className="ui-link shrink-0" onClick={submitSkip}>
              {spec.cancel_label || '跳过'}
            </button>
            <button
              className="ui-send"
              type="button"
              aria-label="发送回答"
              disabled={!draft.trim()}
              onClick={() => submitTextAnswer(draft)}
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
      </fieldset>
      {feedback}
    </section>
  );
}
