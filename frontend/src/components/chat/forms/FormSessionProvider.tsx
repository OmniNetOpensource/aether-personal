// 本文件在聊天页统一管理待填请求的内存草稿、提交互斥与回执同步，避免离屏卸载、跨端操作或迟到响应串到下一问。
import { useRef, useState, type ReactNode } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import type { FormFieldValue } from '../../../lib/forms.js';
import {
  cancelFormRequestAtom,
  chatStateAtom,
  sendMessageAtom,
  submitFormRequestAtom,
  syncFormRequestAtom,
} from '../../../lib/runtime.js';
import type { PendingFormRequest } from '../../../lib/serverEvents.js';
import { InteractionContext, isSecretField, type FormSession } from './context.js';

// 只按照当前请求的服务端字段预填。草稿不写入浏览器存储，切换请求时整份替换。
function initialDraft(request: PendingFormRequest | null) {
  const values: Record<string, FormFieldValue> = Object.create(null);
  for (const field of request?.fields ?? []) {
    const value = field.default_value;
    if (field.type === 'checkbox') values[field.name] = value === true;
    else if (field.type === 'multiselect') values[field.name] = Array.isArray(value) ? value : [];
    else values[field.name] = !isSecretField(field) && typeof value === 'string' ? value : '';
  }
  return { id: request?.id, values, error: '', busy: false, needsSync: false };
}

// Provider 位于聊天列表外，WebSocket 换题时只销毁旧请求的草稿，不重挂载整个列表。
export function FormSessionProvider({ children }: { children: ReactNode }) {
  const request = useAtomValue(chatStateAtom, (state) => state.pendingFormRequest);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const submit = useAtomSet(submitFormRequestAtom, { mode: 'promiseExit' });
  const cancel = useAtomSet(cancelFormRequestAtom, { mode: 'promiseExit' });
  const sync = useAtomSet(syncFormRequestAtom, { mode: 'promiseExit' });
  const send = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });
  const [draft, setDraft] = useState(() => initialDraft(request));
  const inFlight = useRef<string | null>(null);
  if (draft.id !== request?.id) setDraft(initialDraft(request));

  // 对照请求 ID 再更新，防止旧请求的异步响应覆盖已经到达的新题。
  function change(patch: Partial<typeof draft>) {
    setDraft((current) => (current.id === draft.id ? { ...current, ...patch } : current));
  }

  // 断网时无法判断服务端是否提交过，先核对最新消息，绝不自动重发。
  async function resync() {
    if (!request) return;
    change({ busy: true });
    const result = await sync(request.id);
    if (Exit.isFailure(result)) {
      change({
        busy: false,
        needsSync: true,
        error: formatCauseError(result.cause, '暂时无法同步，请重试。'),
      });
      return;
    }
    change({ busy: false, needsSync: false, error: '' });
  }

  // 提交与取消都由服务端原子推进，只有明确的字段错误允许直接改填。
  async function resolve(values: FormSession['values'] | null) {
    if (!request || !token || draft.busy || draft.needsSync || inFlight.current === request.id)
      return;
    inFlight.current = request.id;
    change({ busy: true, error: '' });
    try {
      const args = { token, requestID: request.id };
      const result = values === null ? await cancel(args) : await submit({ ...args, values });
      if (Exit.isSuccess(result)) return;
      const failure = Cause.findErrorOption(result.cause);
      const error = Option.getOrNull(failure);
      if (error instanceof HttpApiError && error.status === 409) {
        await resync();
      } else if (error instanceof HttpApiError && error.status === 400) {
        change({ busy: false, error: error.message });
      } else {
        change({ busy: false, needsSync: true, error: '暂时无法确认结果，请先同步状态。' });
      }
    } finally {
      if (inFlight.current === request.id) inFlight.current = null;
    }
  }

  // 已完成的问答只追加更正，不会重新打开服务端请求或再次执行确认动作。
  async function correct(text: string, clientMessageID: string) {
    const result = await send({ parts: [{ type: 'text', text }], clientMessageID });
    if (Exit.isFailure(result)) return formatCauseError(result.cause, '发送失败，请重试。');
    return result.value ? '' : '发送失败，请重试。';
  }

  const active: FormSession | null =
    request && token && draft.id === request.id
      ? {
          request,
          values: draft.values,
          busy: draft.busy,
          error: draft.error,
          needsSync: draft.needsSync,
          update: (name, value) =>
            change({ values: { ...draft.values, [name]: value }, error: '' }),
          submit: (values = draft.values) => void resolve(values),
          cancel: () => void resolve(null),
          sync: () => void resync(),
        }
      : null;
  return <InteractionContext value={{ active, correct }}>{children}</InteractionContext>;
}
