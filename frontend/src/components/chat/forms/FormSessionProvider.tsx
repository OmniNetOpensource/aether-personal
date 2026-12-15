// 本文件在聊天页统一管理待填请求的内存草稿、提交互斥与回执同步，避免离屏卸载、跨端操作或迟到响应串到下一问。
import { useEffect, useEffectEvent, useMemo, useRef, useState, type ReactNode } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Effect, Exit, Option } from 'effect';
import { Atom } from 'effect/reactivity';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import { ApiClient, ApiClientLive } from '../../../lib/api.js';
import { latestMessageWindow } from '../../../lib/ChatController.js';
import { isFormAttachment, type FormAttachment } from '../../../lib/forms.js';
import {
  attachmentInfo,
  uploadSingleAttachmentEffect,
  type AttachmentPart,
} from '../../../lib/messageAttachments.js';
import { formDraft } from './draft.js';
import {
  cancelCredentialRequestAtom,
  cancelFormRequestAtom,
  chatStateAtom,
  sendMessageAtom,
  submitCredentialRequestAtom,
  submitFormRequestAtom,
  syncInteractionAtom,
} from '../../../lib/runtime.js';
import { InteractionContext, type CredentialSession, type FormSession } from './context.js';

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

  // 只在存在文件字段时订阅聊天记录，复用最近附件不必重复下载再上传。
  const withFiles = request?.fields.some((field) => field.type === 'file');
  const messages = useAtomValue(chatStateAtom, (state) => (withFiles ? state.messages : null));
  const recentFiles = useMemo(() => {
    const files = new Map<string, AttachmentPart>();
    for (const message of messages?.slice(-latestMessageWindow).reverse() ?? []) {
      for (const part of message.parts) {
        if (part.type !== 'file' && part.type !== 'image') continue;
        if (part.type === 'file' && !sandboxAvailable) continue;
        const source = attachmentInfo(part).storage_url;
        if (!files.has(source)) files.set(source, part);
      }
    }
    return [...files.values()];
  }, [messages, sandboxAvailable]);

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
          groups: draft.groups,
          view: draft.view,
          recentFiles,
          navigate: (view) =>
            setDraft((current) => (current.id === request.id ? { ...current, view } : current)),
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
