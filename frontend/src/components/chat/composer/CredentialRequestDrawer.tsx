// 本文件实现紧贴聊天输入框上方滑出的凭据抽屉组件：支持折叠/展开、一键选用同站已保存账号、输入新账号密码自动加密保存，以及 409 冲突静默收起。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError, isConflictFailure } from '../../../lib/errors.js';
import {
  cancelCredentialRequestAtom,
  dismissPendingCredentialRequestAtom,
  submitCredentialRequestAtom,
} from '../../../lib/runtime.js';
import type { PendingCredentialRequest } from '../../../lib/serverEvents.js';
import { RequestDrawer } from './RequestDrawer.js';

// CredentialRequestDrawer 仅在 Agent 发出待填凭据请求时挂载于聊天输入框正上方，提交或卸载后立即清空内存密码。
export function CredentialRequestDrawer({
  token,
  request,
}: {
  token: string;
  request: PendingCredentialRequest;
}) {
  const submitRequest = useAtomSet(submitCredentialRequestAtom, { mode: 'promiseExit' });
  const cancelRequest = useAtomSet(cancelCredentialRequestAtom, { mode: 'promiseExit' });
  const dismissRequest = useAtomSet(dismissPendingCredentialRequestAtom, { mode: 'promiseExit' });

  const savedAccounts = request.saved_accounts ?? [];
  const hasSavedAccounts = savedAccounts.length > 0;

  const [showNewForm, setShowNewForm] = useState(!hasSavedAccounts);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  // handleSubmitNew 提交新输入的账号密码；后端加密保存或覆盖后唤醒 Main 继续登录。
  async function handleSubmitNew(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmedUsername = username.trim();
    if (!trimmedUsername || !password || submitting) return;
    setSubmitting(true);
    setError('');
    try {
      const exit = await submitRequest({
        token,
        requestID: request.id,
        input: { username: trimmedUsername, password },
      });
      if (Exit.isFailure(exit)) {
        if (isConflictFailure(exit.cause)) {
          setUsername('');
          setPassword('');
          await dismissRequest(request.id);
          return;
        }
        setError(formatCauseError(exit.cause, '提交账号密码失败，请稍后重试。'));
        return;
      }
      setUsername('');
      setPassword('');
    } finally {
      setSubmitting(false);
    }
  }

  // handleUseSaved 一键选用同站点已保存的某条账号凭据继续登录。
  async function handleUseSaved(credentialID: string) {
    if (submitting) return;
    setSubmitting(true);
    setError('');
    try {
      const exit = await submitRequest({
        token,
        requestID: request.id,
        input: { credentialID },
      });
      if (Exit.isFailure(exit)) {
        if (isConflictFailure(exit.cause)) {
          await dismissRequest(request.id);
          return;
        }
        setError(formatCauseError(exit.cause, '选用已保存账号失败，请稍后重试。'));
        return;
      }
      setUsername('');
      setPassword('');
    } finally {
      setSubmitting(false);
    }
  }

  // handleCancel 取消本次登录凭据请求并通知 Agent 停止等待。
  async function handleCancel() {
    if (submitting) return;
    setSubmitting(true);
    setError('');
    try {
      const exit = await cancelRequest({ token, requestID: request.id });
      if (Exit.isFailure(exit)) {
        if (isConflictFailure(exit.cause)) {
          setUsername('');
          setPassword('');
          await dismissRequest(request.id);
          return;
        }
        setError(formatCauseError(exit.cause, '取消登录请求失败，请稍后重试。'));
        return;
      }
      setUsername('');
      setPassword('');
    } finally {
      setSubmitting(false);
    }
  }

  const inputBoxClass =
    'flex items-center gap-1.5 min-h-[42px] pl-[11px] pr-2 rounded-[11px] bg-surface border border-line-strong transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none';
  const inputFieldClass =
    'flex-1 min-w-0 border-0 outline-0 focus-visible:outline-0 bg-transparent text-ink font-[inherit] text-[16px] leading-6 py-[7px] placeholder:text-ink-muted/72';

  return (
    <RequestDrawer
      kind="登录"
      title={`登录 ${request.site_name}`}
      badge={request.site}
      submitting={submitting}
      onCancel={handleCancel}
    >
      <div className="pt-2.5 flex flex-col gap-[11px]">
        <p className="m-0 text-[14.5px] leading-[21px] text-ink-muted">{request.reason}</p>

        {hasSavedAccounts && (
          <div className="flex flex-col gap-1.5">
            {savedAccounts.map((account) => (
              <div
                key={account.id}
                className="flex items-center justify-between gap-2.5 px-[11px] py-2 rounded-md bg-surface border border-line"
              >
                <div className="flex items-center gap-2 min-w-0">
                  <span
                    className="size-6 rounded-full bg-ft-default-bg text-ft-default-fg text-xs font-[650] grid place-items-center shrink-0"
                    aria-hidden="true"
                  >
                    {account.username.trim().slice(0, 1).toUpperCase() || '?'}
                  </span>
                  <span
                    className="text-[15px] font-[550] text-ink truncate"
                    title={account.username}
                  >
                    {account.username}
                  </span>
                </div>
                <button
                  type="button"
                  className="appearance-none border-0 bg-primary-action text-primary-action-fg font-[inherit] text-[14px] font-semibold px-3 py-[5px] rounded-full cursor-pointer shrink-0 transition-[background-color,opacity] duration-140 ease-in-out hover:enabled:bg-primary-action-hover disabled:opacity-60 disabled:cursor-default motion-reduce:transition-none"
                  disabled={submitting}
                  onClick={() => void handleUseSaved(account.id)}
                >
                  {submitting ? '处理中…' : '使用此账号'}
                </button>
              </div>
            ))}
            <button
              type="button"
              className="appearance-none border-0 bg-transparent text-ink-secondary font-[inherit] text-[14px] font-[550] py-0.5 cursor-pointer self-start hover:enabled:text-ink"
              disabled={submitting}
              onClick={() => setShowNewForm((prev) => !prev)}
            >
              {showNewForm ? '− 收起新账号表单' : '+ 使用其他账号或更新密码'}
            </button>
          </div>
        )}

        {showNewForm && (
          <form className="flex flex-col gap-2.5" onSubmit={(event) => void handleSubmitNew(event)}>
            <div className="grid grid-cols-2 max-[600px]:grid-cols-1 gap-2.5">
              <div className="flex flex-col gap-1 min-w-0">
                <label
                  className="text-xs font-semibold text-ink-secondary"
                  htmlFor={`cred-user-${request.id}`}
                >
                  账号 / 邮箱
                </label>
                <div className={inputBoxClass}>
                  <input
                    id={`cred-user-${request.id}`}
                    className={inputFieldClass}
                    type="text"
                    autoComplete="username"
                    value={username}
                    disabled={submitting}
                    placeholder="用户名、邮箱或手机号"
                    maxLength={200}
                    onChange={(event) => {
                      setUsername(event.currentTarget.value);
                      setError('');
                    }}
                  />
                </div>
              </div>

              <div className="flex flex-col gap-1 min-w-0">
                <label
                  className="text-xs font-semibold text-ink-secondary"
                  htmlFor={`cred-pass-${request.id}`}
                >
                  密码
                </label>
                <div className={inputBoxClass}>
                  <input
                    id={`cred-pass-${request.id}`}
                    className={inputFieldClass}
                    type={showPassword ? 'text' : 'password'}
                    autoComplete="current-password"
                    value={password}
                    disabled={submitting}
                    placeholder="请输入密码"
                    maxLength={1024}
                    onChange={(event) => {
                      setPassword(event.currentTarget.value);
                      setError('');
                    }}
                  />
                  <button
                    type="button"
                    className="appearance-none border-0 bg-transparent text-ink-muted size-[26px] rounded-[7px] grid place-items-center cursor-pointer shrink-0 hover:enabled:bg-surface-muted hover:enabled:text-ink"
                    disabled={submitting}
                    aria-label={showPassword ? '隐藏密码' : '显示密码'}
                    title={showPassword ? '隐藏密码' : '显示密码'}
                    onClick={() => setShowPassword((prev) => !prev)}
                  >
                    <svg
                      className="size-[15px] fill-none stroke-current stroke-[1.8] [stroke-linecap:round] [stroke-linejoin:round]"
                      viewBox="0 0 24 24"
                      aria-hidden="true"
                    >
                      <path d="M2 12s3.8-6.5 10-6.5S22 12 22 12s-3.8 6.5-10 6.5S2 12 2 12Z" />
                      <circle cx="12" cy="12" r="2.8" />
                      {showPassword && <path d="M4 4l16 16" />}
                    </svg>
                  </button>
                </div>
              </div>
            </div>

            {error && (
              <p
                className="m-0 px-[11px] py-2 rounded-[10px] bg-error-soft text-error text-[14px] leading-[20px]"
                role="alert"
              >
                {error}
              </p>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2.5">
              <span className="inline-flex items-center gap-1.5 text-xs text-ink-muted">
                <svg
                  className="size-3.5 fill-none stroke-current stroke-[1.8] shrink-0"
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                >
                  <path d="M12 3 5 6v6c0 4.5 3 7.8 7 9 4-1.2 7-4.5 7-9V6l-7-3Z" />
                </svg>
                <span>加密自动保存，密码不会进入聊天记录</span>
              </span>
              <button
                type="submit"
                className="appearance-none border-0 bg-primary-action text-primary-action-fg font-[inherit] text-[14.5px] font-semibold px-[15px] py-[7px] rounded-full cursor-pointer inline-flex items-center gap-[7px] transition-[background-color,opacity] duration-140 ease-in-out hover:enabled:bg-primary-action-hover disabled:opacity-60 disabled:cursor-default motion-reduce:transition-none"
                disabled={submitting || !username.trim() || !password}
              >
                {submitting && (
                  <span
                    className="size-3 rounded-full border-2 border-current border-t-transparent animate-spin [animation-duration:700ms] motion-reduce:animate-none"
                    aria-hidden="true"
                  />
                )}
                <span>{submitting ? '正在保存…' : '保存并继续'}</span>
              </button>
            </div>
          </form>
        )}

        {!showNewForm && error && (
          <p
            className="m-0 px-[11px] py-2 rounded-[10px] bg-error-soft text-error text-[14px] leading-[20px]"
            role="alert"
          >
            {error}
          </p>
        )}
      </div>
    </RequestDrawer>
  );
}
