// 本文件提供聊天账号菜单内的「账号与密码」设置弹窗，支持修改用户名与验证旧密码后更新密码。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError } from '../../../lib/errors.js';
import { chatStateAtom, updateAccountAtom } from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { PasswordInput } from '../../PasswordInput.js';

// ChatAccountSettings 将修改用户名与修改密码拆为两个独立表单，避免改一项时误填另一项。
export function ChatAccountSettings({ onClose }: { onClose: () => void }) {
  const currentUsername = useAtomValue(chatStateAtom, (state) => state.username);
  const updateAccount = useAtomSet(updateAccountAtom, { mode: 'promiseExit' });

  const [username, setUsername] = useState(currentUsername);
  const [savingUsername, setSavingUsername] = useState(false);
  const [usernameError, setUsernameError] = useState('');
  const [usernameNotice, setUsernameNotice] = useState('');

  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [savingPassword, setSavingPassword] = useState(false);
  const [passwordError, setPasswordError] = useState('');
  const [passwordNotice, setPasswordNotice] = useState('');

  const busy = savingUsername || savingPassword;

  // handleSaveUsername 校验并保存新用户名，成功后同步更新当前会话显示的用户名。
  async function handleSaveUsername(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const trimmed = username.trim();
    if (trimmed.length < 2 || trimmed.length > 64 || /\s/.test(trimmed)) {
      setUsernameError('用户名需为 2 到 64 个字符，且不能包含空格');
      setUsernameNotice('');
      return;
    }
    if (trimmed.toLowerCase() === currentUsername) {
      setUsernameError('');
      setUsernameNotice('用户名未变化');
      return;
    }

    setSavingUsername(true);
    setUsernameError('');
    setUsernameNotice('');
    try {
      const exit = await updateAccount({ username: trimmed });
      if (Exit.isFailure(exit)) {
        setUsernameError(formatCauseError(exit.cause, '保存用户名失败，请稍后重试'));
        return;
      }
      setUsername(exit.value.username);
      setUsernameNotice('用户名已更新');
    } finally {
      setSavingUsername(false);
    }
  }

  // handleSavePassword 校验当前密码与新密码长度后更新登录密码。
  async function handleSavePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (!currentPassword) {
      setPasswordError('请输入当前密码');
      setPasswordNotice('');
      return;
    }
    if (newPassword.length < 8 || newPassword.length > 128) {
      setPasswordError('新密码长度需为 8 到 128 位');
      setPasswordNotice('');
      return;
    }

    setSavingPassword(true);
    setPasswordError('');
    setPasswordNotice('');
    try {
      const exit = await updateAccount({ currentPassword, newPassword });
      if (Exit.isFailure(exit)) {
        setPasswordError(formatCauseError(exit.cause, '更新密码失败，请稍后重试'));
        return;
      }
      setCurrentPassword('');
      setNewPassword('');
      setPasswordNotice('密码已更新');
    } finally {
      setSavingPassword(false);
    }
  }

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className={`${DIALOG_SURFACE_CLASS} w-[min(460px,calc(100vw-32px))] max-h-app-dialog overflow-auto!`}
      ariaLabelledBy="chat-account-settings-title"
      onClose={onClose}
    >
      <header className="flex items-center justify-between gap-3 border-b border-line px-5 pt-4 pb-3.5">
        <div className="min-w-0">
          <h2
            id="chat-account-settings-title"
            className="m-0 text-lg leading-6 font-semibold tracking-tight"
          >
            账号与密码
          </h2>
          <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted">
            修改登录用户名或更新登录密码
          </p>
        </div>
        <button
          type="button"
          className={DIALOG_CLOSE_CLASS}
          aria-label="关闭"
          disabled={busy}
          onClick={onClose}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </header>

      <div className="flex flex-col gap-4.5 px-5 pt-4.5 pb-5.5">
        <form className="flex flex-col gap-2.5" onSubmit={handleSaveUsername}>
          <label
            className="text-[13.5px] font-semibold text-ink-secondary"
            htmlFor="account-username-input"
          >
            用户名
          </label>
          <div className="flex items-stretch gap-2 max-sm:flex-col">
            <input
              id="account-username-input"
              className="min-h-11 min-w-0 flex-1 rounded-xl border border-line-strong bg-canvas px-3 text-[15px] text-ink placeholder:text-ink-muted transition-[border-color,box-shadow] duration-150 focus:border-forest-border focus:shadow-focus-ring focus:outline-none disabled:opacity-60"
              type="text"
              value={username}
              placeholder="2 到 64 个字符，不含空格"
              autoComplete="username"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              maxLength={64}
              disabled={busy}
              onChange={(event) => {
                setUsername(event.target.value);
                setUsernameNotice('');
              }}
            />
            <button
              type="submit"
              className={`${BTN_PRIMARY_CLASS} shrink-0`}
              disabled={busy || !username.trim()}
            >
              {savingUsername ? '保存中…' : '保存用户名'}
            </button>
          </div>
          {usernameError && (
            <p
              className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[13.5px] text-error"
              role="alert"
            >
              {usernameError}
            </p>
          )}
          {usernameNotice && <p className="m-0 text-[13.5px] text-accent-text">{usernameNotice}</p>}
        </form>

        <form
          className="flex flex-col gap-2.5 border-t border-line pt-4.5"
          onSubmit={handleSavePassword}
        >
          <p className="m-0 text-[13.5px] font-semibold text-ink-secondary">修改密码</p>
          <div className="flex flex-col gap-2.5">
            <PasswordInput
              id="account-current-password"
              className="h-11 text-[15px]"
              placeholder="当前密码"
              ariaLabel="当前密码"
              autoComplete="current-password"
              value={currentPassword}
              disabled={busy}
              onChange={(value) => {
                setCurrentPassword(value);
                setPasswordNotice('');
              }}
            />
            <PasswordInput
              id="account-new-password"
              className="h-11 text-[15px]"
              placeholder="新密码（至少 8 位）"
              ariaLabel="新密码"
              autoComplete="new-password"
              value={newPassword}
              disabled={busy}
              onChange={(value) => {
                setNewPassword(value);
                setPasswordNotice('');
              }}
            />
          </div>
          {passwordError && (
            <p
              className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[13.5px] text-error"
              role="alert"
            >
              {passwordError}
            </p>
          )}
          {passwordNotice && <p className="m-0 text-[13.5px] text-accent-text">{passwordNotice}</p>}
          <div className="mt-0.5 flex justify-end">
            <button
              type="submit"
              className={BTN_PRIMARY_CLASS}
              disabled={busy || !currentPassword || !newPassword}
            >
              {savingPassword ? '更新中…' : '更新密码'}
            </button>
          </div>
        </form>
      </div>
    </ModalDialog>
  );
}
