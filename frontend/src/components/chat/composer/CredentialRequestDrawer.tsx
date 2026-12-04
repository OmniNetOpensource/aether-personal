// 本文件实现紧贴聊天输入框上方滑出的凭据抽屉组件：支持折叠/展开、一键选用同站已保存账号、输入新账号密码自动加密保存，以及 409 冲突静默收起。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { formatCauseError, HttpApiError } from '../../../lib/errors.js';
import {
  cancelCredentialRequestAtom,
  dismissPendingCredentialRequestAtom,
  submitCredentialRequestAtom,
} from '../../../lib/runtime.js';
import type { PendingCredentialRequest } from '../../../lib/serverEvents.js';

// isConflictFailure 判断提交或取消失败是否因为该请求已在其他设备处理完毕（HTTP 409）。
function isConflictFailure(cause: Cause.Cause<unknown>): boolean {
  const failure = Cause.findErrorOption(cause);
  return (
    Option.isSome(failure) && failure.value instanceof HttpApiError && failure.value.status === 409
  );
}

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

  const [collapsed, setCollapsed] = useState(false);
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

  const toggleCollapsed = () => {
    if (submitting) return;
    setCollapsed((prev) => !prev);
  };

  return (
    <section
      className={`cred-drawer${collapsed ? ' is-collapsed' : ''}`}
      aria-label={`登录 ${request.site_name}`}
    >
      <button
        type="button"
        className="cred-drawer-handle-row"
        disabled={submitting}
        aria-label={collapsed ? '展开登录抽屉' : '收起登录抽屉'}
        title={collapsed ? '展开登录抽屉' : '收起登录抽屉'}
        onClick={toggleCollapsed}
      >
        <span className="cred-drawer-handle-bar" aria-hidden="true" />
      </button>

      <div className="cred-drawer-head">
        <button
          type="button"
          className="cred-drawer-title-trigger"
          disabled={submitting}
          aria-expanded={!collapsed}
          onClick={toggleCollapsed}
        >
          <span className="cred-drawer-lock" aria-hidden="true">
            <svg viewBox="0 0 24 24">
              <rect x="4" y="11" width="16" height="10" rx="2.5" />
              <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
            </svg>
          </span>
          <span className="cred-drawer-head-text">
            <span className="cred-drawer-title">{`登录 ${request.site_name}`}</span>
            <span className="cred-drawer-site-pill">{request.site}</span>
            {collapsed && <span className="cred-drawer-peek-hint">· 点击展开填写</span>}
          </span>
        </button>

        <div className="cred-drawer-head-actions">
          <button
            type="button"
            className="cred-drawer-ghost-btn"
            disabled={submitting}
            onClick={toggleCollapsed}
          >
            <span>{collapsed ? '展开' : '收起'}</span>
            <svg className="cred-drawer-chevron" viewBox="0 0 24 24" aria-hidden="true">
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
          <button
            type="button"
            className="cred-drawer-ghost-btn"
            disabled={submitting}
            onClick={() => void handleCancel()}
          >
            取消
          </button>
        </div>
      </div>

      <div className="cred-drawer-body-clip" aria-hidden={collapsed}>
        <div className="cred-drawer-body-inner">
          <div className="cred-drawer-body">
            <p className="cred-drawer-reason">{request.reason}</p>

            {hasSavedAccounts && (
              <div className="cred-drawer-saved-list">
                {savedAccounts.map((account) => (
                  <div key={account.id} className="cred-drawer-saved-row">
                    <div className="cred-drawer-saved-user">
                      <span className="cred-drawer-avatar" aria-hidden="true">
                        {account.username.trim().slice(0, 1).toUpperCase() || '?'}
                      </span>
                      <span className="cred-drawer-saved-name" title={account.username}>
                        {account.username}
                      </span>
                    </div>
                    <button
                      type="button"
                      className="cred-drawer-use-btn"
                      disabled={submitting}
                      onClick={() => void handleUseSaved(account.id)}
                    >
                      {submitting ? '处理中…' : '使用此账号'}
                    </button>
                  </div>
                ))}
                <button
                  type="button"
                  className="cred-drawer-toggle-new"
                  disabled={submitting}
                  onClick={() => setShowNewForm((prev) => !prev)}
                >
                  {showNewForm ? '− 收起新账号表单' : '+ 使用其他账号或更新密码'}
                </button>
              </div>
            )}

            {showNewForm && (
              <form className="cred-drawer-form" onSubmit={(event) => void handleSubmitNew(event)}>
                <div className="cred-drawer-fields">
                  <div className="cred-drawer-field">
                    <label htmlFor={`cred-user-${request.id}`}>账号 / 邮箱</label>
                    <div className="cred-drawer-input-box">
                      <input
                        id={`cred-user-${request.id}`}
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

                  <div className="cred-drawer-field">
                    <label htmlFor={`cred-pass-${request.id}`}>密码</label>
                    <div className="cred-drawer-input-box">
                      <input
                        id={`cred-pass-${request.id}`}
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
                        className="cred-drawer-eye-btn"
                        disabled={submitting}
                        aria-label={showPassword ? '隐藏密码' : '显示密码'}
                        title={showPassword ? '隐藏密码' : '显示密码'}
                        onClick={() => setShowPassword((prev) => !prev)}
                      >
                        <svg viewBox="0 0 24 24" aria-hidden="true">
                          <path d="M2 12s3.8-6.5 10-6.5S22 12 22 12s-3.8 6.5-10 6.5S2 12 2 12Z" />
                          <circle cx="12" cy="12" r="2.8" />
                          {showPassword && <path d="M4 4l16 16" />}
                        </svg>
                      </button>
                    </div>
                  </div>
                </div>

                {error && (
                  <p className="cred-drawer-error" role="alert">
                    {error}
                  </p>
                )}

                <div className="cred-drawer-footer">
                  <span className="cred-drawer-privacy">
                    <svg viewBox="0 0 24 24" aria-hidden="true">
                      <path d="M12 3 5 6v6c0 4.5 3 7.8 7 9 4-1.2 7-4.5 7-9V6l-7-3Z" />
                    </svg>
                    <span>加密自动保存，密码不会进入聊天记录</span>
                  </span>
                  <button
                    type="submit"
                    className="cred-drawer-submit-btn"
                    disabled={submitting || !username.trim() || !password}
                  >
                    {submitting && <span className="cred-drawer-spinner" aria-hidden="true" />}
                    <span>{submitting ? '正在保存…' : '保存并继续'}</span>
                  </button>
                </div>
              </form>
            )}

            {!showNewForm && error && (
              <p className="cred-drawer-error" role="alert">
                {error}
              </p>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
