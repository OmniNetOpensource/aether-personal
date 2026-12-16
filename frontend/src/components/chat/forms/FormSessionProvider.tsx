// 本文件管理当前表单的编辑、手动暂存和提交回执。列表行卸载不影响填写，旧回执不会修改下一问。
import { useEffect, useEffectEvent, useMemo, useRef, useState, type ReactNode } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Effect, Exit, Option } from 'effect';
import { Atom } from 'effect/reactivity';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import { ApiClient, ApiClientLive } from '../../../lib/api.js';
import { listChatFilesEffect } from '../../../lib/chatApi.js';
import {
  isFormAttachment,
  saveFormDraftEffect,
  type FormAttachment,
  type FormFieldValue,
} from '../../../lib/forms.js';
import { uploadSingleAttachmentEffect } from '../../../lib/messageAttachments.js';
import { formDraft } from './draft.js';
import {
  appRuntime,
  cancelCredentialRequestAtom,
  cancelFormRequestAtom,
  chatStateAtom,
  sendMessageAtom,
  submitCredentialRequestAtom,
  submitFormRequestAtom,
  syncInteractionAtom,
} from '../../../lib/runtime.js';
import {
  InteractionContext,
  isSecretField,
  type CredentialSession,
  type FormSession,
} from './context.js';

// 把上传放在列表外。切组或消息离屏继续上传，移除文件、隐藏字段或替换请求时中断上传。
function FormUpload({
  token,
  upload,
  onFinish,
}: {
  token: string;
  upload: Extract<FormAttachment, { status: 'uploading' }>;
  onFinish: (result: FormAttachment) => void;
}) {
  const finish = useEffectEvent(onFinish);
  useEffect(() => {
    const controller = new AbortController();
    const task = Effect.flatMap(ApiClient, (api) =>
      uploadSingleAttachmentEffect(api, token, upload.file, upload.kind),
    ).pipe(Effect.provide(ApiClientLive));
    void Effect.runPromiseExit(task, { signal: controller.signal }).then((result) => {
      if (controller.signal.aborted) return;
      finish(
        Exit.isSuccess(result)
          ? { status: 'ready', part: result.value }
          : {
              status: 'failed',
              file: upload.file,
              error: formatCauseError(result.cause, '上传失败，请重试。'),
            },
      );
    });
    return () => controller.abort();
  }, [token, upload]);
  return null;
}

// 普通表单和登录各自维护提交状态。虚拟列表行卸载后仍然互斥，迟到的回执不能修改下一问。
function useRequestState(id: string | undefined) {
  const sync = useAtomSet(syncInteractionAtom, { mode: 'promiseExit' });
  const inFlight = useRef<string | null>(null);
  const initial = { id, error: '', busy: false, saving: false, needsSync: false };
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

  // 暂存是可重复的覆盖写入，失败后可以直接重试。正式提交或取消结果未知时必须先同步。
  async function resolve(execute: () => Promise<Exit.Exit<void, unknown>>, onSaved?: () => void) {
    if (!id || state.busy || state.needsSync || inFlight.current === id) return;
    inFlight.current = id;
    change({ busy: true, saving: !!onSaved, error: '' });
    try {
      const result = await execute();
      if (Exit.isSuccess(result)) {
        onSaved?.();
        return;
      }
      const error = Option.getOrNull(Cause.findErrorOption(result.cause));
      if (error instanceof HttpApiError && (error.status === 404 || error.status === 409)) {
        await resync();
      } else if (onSaved) {
        change({ error: formatCauseError(result.cause, '暂存失败，请重试。') });
      } else if (error instanceof HttpApiError && error.status === 400) {
        change({ busy: false, error: error.message });
      } else {
        change({ busy: false, needsSync: true, error: '暂时无法确认结果，请先同步状态。' });
      }
    } finally {
      if (onSaved) change({ busy: false, saving: false });
      if (inFlight.current === id) inFlight.current = null;
    }
  }

  return {
    saving: state.saving,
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
  const formAction = submitFormRequestAtom(request?.id ?? '');
  const submit = useAtomSet(formAction, { mode: 'promiseExit' });
  const resetForm = useAtomSet(formAction);
  const cancel = useAtomSet(cancelFormRequestAtom, { mode: 'promiseExit' });
  const loginAction = submitCredentialRequestAtom(login?.id ?? '');
  const submitLogin = useAtomSet(loginAction, { mode: 'promiseExit' });
  const resetLogin = useAtomSet(loginAction);
  const cancelLogin = useAtomSet(cancelCredentialRequestAtom, { mode: 'promiseExit' });
  const send = useAtomSet(sendMessageAtom, { mode: 'promiseExit' });
  const formState = useRequestState(request?.id);
  const loginState = useRequestState(login?.id);
  const [draft, setDraft] = useState(() => formDraft(request));
  if (draft.id !== request?.id) setDraft(formDraft(request));

  // 所有文件字段共享同一页账号附件，只有打开选择器才请求，包含助手在正文中交付的文件。
  const recentFiles = useMemo(
    () =>
      token
        ? appRuntime.atom(listChatFilesEffect(token, { kind: sandboxAvailable ? 'all' : 'image' }))
        : null,
    [token, sandboxAvailable],
  );

  // 已完成的问答只追加更正，不会重新打开服务端请求或再次执行确认动作。
  async function correct(text: string, clientMessageID: string) {
    const result = await send({ parts: [{ type: 'text', text }], clientMessageID });
    if (Exit.isFailure(result)) return formatCauseError(result.cause, '发送失败，请重试。');
    return result.value ? '' : '发送失败，请重试。';
  }

  // 只在点击时收集可见的普通字段。若上传在保存期间完成，仍需再暂存新附件。
  function saveDraft() {
    if (!request || !token) return;
    const values: Record<string, FormFieldValue> = Object.create(null);
    for (const group of draft.groups) {
      for (const field of group.fields) {
        if (!isSecretField(field)) values[field.name] = draft.values[field.name];
      }
    }
    const save = saveFormDraftEffect(token, request.id, values, draft.view.group);
    void formState.resolve(
      () => Effect.runPromiseExit(save.pipe(Effect.provide(ApiClientLive))),
      () => setDraft((current) => (current === draft ? { ...current, saved: true } : current)),
    );
  }

  const active: FormSession | null =
    request && token && recentFiles && draft.id === request.id
      ? {
          ...formState.feedback,
          request,
          saved: draft.saved,
          saving: formState.saving,
          saveDraft,
          values: draft.values,
          groups: draft.groups,
          view: draft.view,
          recentFiles,
          navigate: (view) =>
            setDraft((current) =>
              current.id === request.id
                ? { ...current, view, saved: current.saved && current.view.group === view.group }
                : current,
            ),
          update: (name, value) => {
            formState.clearError();
            setDraft((current) =>
              current.id === request.id
                ? formDraft(request, { previous: current, name, value })
                : current,
            );
          },
          submit: (values = draft.values) =>
            void formState.resolve(() =>
              submit({ token, values }).finally(() => resetForm(Atom.Reset)),
            ),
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
      {active &&
        token &&
        Object.entries(active.values).map(([name, value]) =>
          isFormAttachment(value) && value.status === 'uploading' ? (
            <FormUpload
              key={active.request.id + '-' + name}
              token={token}
              upload={value}
              onFinish={(result) =>
                setDraft((current) =>
                  current.values[name] === value
                    ? formDraft(active.request, { previous: current, name, value: result })
                    : current,
                )
              }
            />
          ) : null,
        )}
      {children}
    </InteractionContext>
  );
}
