// 本文件在聊天页统一管理待填请求的内存草稿、提交互斥与回执同步，避免离屏卸载、跨端操作或迟到响应串到下一问。
import { useRef, useState, type ReactNode } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { Atom } from 'effect/reactivity';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import type { FormFieldValue } from '../../../lib/forms.js';
import {
  cancelCredentialRequestAtom,
  cancelFormRequestAtom,
  chatStateAtom,
  sendMessageAtom,
  submitCredentialRequestAtom,
  submitFormRequestAtom,
  syncInteractionAtom,
} from '../../../lib/runtime.js';
import type { PendingFormRequest } from '../../../lib/serverEvents.js';
import {
  InteractionContext,
  isSecretField,
  type CredentialSession,
  type FormSession,
} from './context.js';

// 只按照当前请求的服务端字段预填。草稿不写入浏览器存储，切换请求时整份替换。
function initialDraft(request: PendingFormRequest | null) {
  const values: Record<string, FormFieldValue> = Object.create(null);
  for (const field of request?.fields ?? []) {
    const value = field.default_value;
    if (field.type === 'checkbox') values[field.name] = value === true;
    else if (field.type === 'multiselect') values[field.name] = Array.isArray(value) ? value : [];
    else values[field.name] = !isSecretField(field) && typeof value === 'string' ? value : '';
  }
  return { id: request?.id, values };
}

// 普通表单和登录各自维护提交状态。虚拟列表行卸载后仍然互斥，迟到的回执不能修改下一问。
function useRequestState(id: string | undefined) {
  const sync = useAtomSet(syncInteractionAtom, { mode: 'promiseExit' });
  const inFlight = useRef<string | null>(null);
  const initial = { id, error: '', busy: false, needsSync: false };
  const [state, setState] = useState(initial);
  if (state.id !== id) setState(initial);

  // 只修改本次请求的显示状态，绝不把提交内容放进共享状态。
  function change(patch: Partial<typeof state>) {
    setState((current) => (current.id === id ? { ...current, ...patch } : current));
  }

  // 断网时无法判断服务端是否提交过，先核对最新消息，绝不自动重发。
  async function resync() {
    if (!id) return;
    change({ busy: true });
    const result = await sync(id);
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

  // 账号已删除或请求已被处理时刷新待填记录。只有明确的字段错误允许直接修改重试。
  async function resolve(execute: () => Promise<Exit.Exit<void, unknown>>) {
    if (!id || state.busy || state.needsSync || inFlight.current === id) return;
    inFlight.current = id;
    change({ busy: true, error: '' });
    try {
      const result = await execute();
      if (Exit.isSuccess(result)) return;
      const error = Option.getOrNull(Cause.findErrorOption(result.cause));
      if (error instanceof HttpApiError && (error.status === 404 || error.status === 409)) {
        await resync();
      } else if (error instanceof HttpApiError && error.status === 400) {
        change({ busy: false, error: error.message });
      } else {
        change({ busy: false, needsSync: true, error: '暂时无法确认结果，请先同步状态。' });
      }
    } finally {
      if (inFlight.current === id) inFlight.current = null;
    }
  }

  return {
    feedback: {
      busy: state.busy,
      error: state.error,
      needsSync: state.needsSync,
      sync: () => void resync(),
    },
    clearError: () => {
      if (state.error) change({ error: '' });
    },
    resolve,
  };
}

// Provider 位于聊天列表外。两种交互只共享回执处理，登录始终走独立凭据接口。
export function FormSessionProvider({ children }: { children: ReactNode }) {
  const request = useAtomValue(chatStateAtom, (state) => state.pendingFormRequest);
  const login = useAtomValue(chatStateAtom, (state) => state.pendingCredentialRequest);
  const sandboxAvailable = useAtomValue(chatStateAtom, (state) => state.sandboxAvailable);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const submit = useAtomSet(submitFormRequestAtom, { mode: 'promiseExit' });
  const cancel = useAtomSet(cancelFormRequestAtom, { mode: 'promiseExit' });
  const loginAction = submitCredentialRequestAtom(login?.id ?? '');
  const submitLogin = useAtomSet(loginAction, { mode: 'promiseExit' });
  const resetLogin = useAtomSet(loginAction);
  const cancelLogin = useAtomSet(cancelCredentialRequestAtom, { mode: 'promiseExit' });
  const send = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });
  const formState = useRequestState(request?.id);
  const loginState = useRequestState(login?.id);
  const [draft, setDraft] = useState(() => initialDraft(request));
  if (draft.id !== request?.id) setDraft(initialDraft(request));

  // 已完成的问答只追加更正，不会重新打开服务端请求或再次执行确认动作。
  async function correct(text: string, clientMessageID: string) {
    const result = await send({ parts: [{ type: 'text', text }], clientMessageID });
    if (Exit.isFailure(result)) return formatCauseError(result.cause, '发送失败，请重试。');
    return result.value ? '' : '发送失败，请重试。';
  }

  const active: FormSession | null =
    request && token && draft.id === request.id
      ? {
          ...formState.feedback,
          request,
          values: draft.values,
          update: (name, value) => {
            formState.clearError();
            setDraft((current) =>
              current.id === request.id
                ? { ...current, values: { ...current.values, [name]: value } }
                : current,
            );
          },
          submit: (values = draft.values) =>
            void formState.resolve(() => submit({ token, requestID: request.id, values })),
          cancel: () => void formState.resolve(() => cancel({ token, requestID: request.id })),
        }
      : null;

  const credential: CredentialSession | null =
    login && token
      ? {
          ...loginState.feedback,
          request: login,
          // Atom.fn 会缓存最后一次入参和结果。成功或失败后都清除，不让密码留到聊天页卸载。
          submit: (input) =>
            void loginState.resolve(() =>
              submitLogin({ token, input }).finally(() => resetLogin(Atom.Reset)),
            ),
          cancel: () => void loginState.resolve(() => cancelLogin({ token, requestID: login.id })),
        }
      : null;
  return (
    <InteractionContext value={{ active, credential, sandboxAvailable, correct }}>
      {children}
    </InteractionContext>
  );
}
