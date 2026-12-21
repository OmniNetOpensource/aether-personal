// 本文件实现 OpenUI Question 卡片的独立单向三态（preparing → active → answered）：未回答前完整展开，仅在回答或跳过后折叠为只读。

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
import {
  InteractionContext,
  InteractionMessage,
  QuestionPosition,
} from '../chat/forms/context.js';
import { GrowingText } from '../chat/forms/FormFields.js';

export interface QuestionChoice {
  readonly label?: string | null;
  readonly description?: string | null;
}

export interface QuestionSpec {
  readonly title: string;
  readonly description?: string | null;
  readonly cancel_label?: string | null;
  readonly choices?: readonly QuestionChoice[] | null;
}

// QuestionCardState 表达单道 Question 的严格单向生命周期：流式生成中 → 未回答展开态 → 已回答/已跳过折叠只读态。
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
const questionLine = /^([a-zA-Z_]\w*)\s*=\s*Question\s*\(/;
const openUIIdent = /^[a-zA-Z_]\w*$/;

// countOpenUIQuestions 按与后端 inline_forms.go 相同的 Stack 引用规则统计单个 openui 块内的问题数量，用于确定多块顺序偏移。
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

// QuestionCard 独立管理单道问题的回答与跳过请求，多个问题在同一条或跨条消息中并行存在且互不干扰。
export function QuestionCard({ spec, streaming }: { spec: QuestionSpec; streaming: boolean }) {
  const session = useContext(InteractionContext);
  const message = useContext(InteractionMessage);
  const position = useContext(QuestionPosition);
  const trimmedTitle = spec.title.trim();
  const record =
    message?.questions?.find(
      (item) => item.position === position && item.title === trimmedTitle,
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
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const inFlight = useRef(false);

  // 已回答或已跳过态直接折叠为紧凑只读条，禁止再次回答。
  if (state.kind === 'answered') {
    return (
      <div className="ui-receipt">
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{spec.title}</span>
        <span className="ui-badge shrink-0">
          {state.status === 'skipped' ? '已跳过' : '已回答'}
        </span>
        {state.answer && (
          <p className="w-full text-sm leading-[21px] font-normal whitespace-pre-wrap text-ink-secondary [overflow-wrap:anywhere]">
            {state.answer}
          </p>
        )}
      </div>
    );
  }

  const choices = (spec.choices ?? []).flatMap((choice) => {
    const label = choice.label?.trim();
    return label ? [{ label, description: choice.description }] : [];
  });
  const activeState = state.kind === 'active' ? state : null;
  // 流式阶段统一用卡片外框，避免选项说明尚未吐出时外框跳变；落库后再按是否含说明区分紧凑与详版。
  const compact =
    state.kind !== 'preparing' &&
    choices.length > 0 &&
    choices.every((choice) => !choice.description);

  // 统一处理回答与跳过的并发锁、409 跨端同步与失败回显。
  async function execute(action: () => Promise<Exit.Exit<void, unknown>>, fallback: string) {
    if (!activeState || inFlight.current) return;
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

  function submitAnswer(raw: string) {
    const text = raw.trim();
    if (!text || !activeState) return;
    void execute(
      () => runAnswer({ token: activeState.token, answer: text }).finally(() => resetAnswer(Atom.Reset)),
      '提交回答失败，请重试。',
    );
  }

  function submitSkip() {
    if (!activeState) return;
    void execute(
      () => runSkip({ token: activeState.token }).finally(() => resetSkip(Atom.Reset)),
      '跳过问题失败，请重试。',
    );
  }

  const choiceList =
    choices.length > 0 ? (
      <div
        className={compact ? 'ui-replies' : 'ui-answers'}
        role="group"
        aria-label={spec.title}
        onKeyDown={
          activeState
            ? (event) => {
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
                  submitAnswer(choice.label);
                }
              }
            : undefined
        }
      >
        {choices.map((choice, index) => {
          const content = compact ? (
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
              {activeState && (
                <svg
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                  className="size-4 shrink-0 fill-none stroke-current stroke-[1.7] text-ink-muted [stroke-linecap:round] [stroke-linejoin:round] max-[355px]:hidden"
                >
                  <path d="m9 6 6 6-6 6" />
                </svg>
              )}
            </>
          );

          return activeState ? (
            <button
              type="button"
              key={`${choice.label}:${index}`}
              aria-keyshortcuts={index < 9 ? String(index + 1) : undefined}
              className={compact ? 'ui-suggestion' : 'ui-answer'}
              onClick={() => submitAnswer(choice.label)}
            >
              {content}
            </button>
          ) : (
            <div
              key={`${choice.label}:${index}`}
              data-readonly=""
              className={compact ? 'ui-suggestion' : 'ui-answer'}
            >
              {content}
            </div>
          );
        })}
        {activeState && compact && !writing && (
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
    ) : null;

  return (
    <section className={compact ? 'flex flex-col gap-3' : 'openui-panel flex flex-col gap-3.5'}>
      {compact ? (
        <div>{spec.title}</div>
      ) : (
        <header className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">
            {spec.title}
          </h3>
          <span className="text-[13px] leading-5 text-ink-muted">
            {state.kind === 'preparing' ? '生成中…' : '点选即回复'}
          </span>
        </header>
      )}
      {spec.description && <div className="ui-help">{spec.description}</div>}
      {activeState ? (
        <fieldset className="flex min-w-0 flex-col gap-3.5" disabled={busy}>
          {choiceList}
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
                    submitAnswer(draft);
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
                onClick={() => submitAnswer(draft)}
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
      ) : (
        choiceList
      )}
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
    </section>
  );
}
