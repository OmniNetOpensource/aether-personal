// 本文件提供聊天账号菜单内的「账号与密码」设置弹窗，支持修改用户名、绑定/换绑中国大陆手机号以及设置或更新登录密码。

import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { normalizeChinaPhone } from '../../../lib/chatApi.js';
import { formatCauseError } from '../../../lib/errors.js';
import {
  bindPhoneAtom,
  chatStateAtom,
  sendBindPhoneSmsCodeAtom,
  updateAccountAtom,
} from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { PasswordInput } from '../../PasswordInput.js';

const bindSmsCooldownSeconds = 60;

// ChatAccountSettings 将修改用户名、绑定手机号与设置/修改密码拆分为独立表单，避免改一项时误填其他项。
export function ChatAccountSettings({ onClose }: { onClose: () => void }) {
  const currentUsername = useAtomValue(chatStateAtom, (state) => state.username);
  const currentPhone = useAtomValue(chatStateAtom, (state) => state.phone);
  const hasPassword = useAtomValue(chatStateAtom, (state) => state.hasPassword);
  const smsEnabled = useAtomValue(chatStateAtom, (state) => state.smsLoginAvailable);
  const updateAccount = useAtomSet(updateAccountAtom, { mode: 'promiseExit' });
  const sendBindSmsCode = useAtomSet(sendBindPhoneSmsCodeAtom, { mode: 'promiseExit' });
  const bindPhone = useAtomSet(bindPhoneAtom, { mode: 'promiseExit' });

  const [username, setUsername] = useState(currentUsername);
  const [savingUsername, setSavingUsername] = useState(false);
  const [usernameError, setUsernameError] = useState('');
  const [usernameNotice, setUsernameNotice] = useState('');

  const [phoneInput, setPhoneInput] = useState('');
  const [phoneCode, setPhoneCode] = useState('');
  const [sendingPhoneCode, setSendingPhoneCode] = useState(false);
  const [phoneCooldown, setPhoneCooldown] = useState(0);
  const [phoneSentOnce, setPhoneSentOnce] = useState(false);
  const [savingPhone, setSavingPhone] = useState(false);
  const [phoneError, setPhoneError] = useState('');
  const [phoneNotice, setPhoneNotice] = useState('');

  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [savingPassword, setSavingPassword] = useState(false);
  const [passwordError, setPasswordError] = useState('');
  const [passwordNotice, setPasswordNotice] = useState('');

  const busy = savingUsername || savingPhone || savingPassword || sendingPhoneCode;

  useEffect(() => {
    if (phoneCooldown <= 0) return;
    const timer = window.setInterval(() => {
      setPhoneCooldown((current) => (current <= 1 ? 0 : current - 1));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [phoneCooldown]);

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

  // handleSendBindPhoneCode 校验中国大陆手机号后发送绑定/换绑验证码，并启动 60 秒冷却。
  async function handleSendBindPhoneCode() {
    if (busy || phoneCooldown > 0) return;
    const normalizedPhone = normalizeChinaPhone(phoneInput);
    if (!normalizedPhone) {
      setPhoneError('请输入正确的 11 位中国大陆手机号');
      setPhoneNotice('');
      return;
    }

    setSendingPhoneCode(true);
    setPhoneError('');
    setPhoneNotice('');
    try {
      const exit = await sendBindSmsCode({ phone: normalizedPhone });
      if (Exit.isFailure(exit)) {
        setPhoneError(formatCauseError(exit.cause, '发送验证码失败，请稍后重试'));
        return;
      }
      setPhoneSentOnce(true);
      setPhoneCooldown(bindSmsCooldownSeconds);
      setPhoneNotice('验证码已发送，5 分钟内有效');
    } finally {
      setSendingPhoneCode(false);
    }
  }

  // handleBindPhone 核验绑定验证码并更新当前账号绑定的手机号。
  async function handleBindPhone(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const normalizedPhone = normalizeChinaPhone(phoneInput);
    const trimmedCode = phoneCode.trim();
    if (!normalizedPhone) {
      setPhoneError('请输入正确的 11 位中国大陆手机号');
      setPhoneNotice('');
      return;
    }
    if (!/^\d{6}$/.test(trimmedCode)) {
      setPhoneError('请输入 6 位数字验证码');
      setPhoneNotice('');
      return;
    }

    setSavingPhone(true);
    setPhoneError('');
    setPhoneNotice('');
    try {
      const exit = await bindPhone({ phone: normalizedPhone, code: trimmedCode });
      if (Exit.isFailure(exit)) {
        setPhoneError(formatCauseError(exit.cause, '绑定手机号失败，请稍后重试'));
        return;
      }
      setPhoneInput('');
      setPhoneCode('');
      setPhoneCooldown(0);
      setPhoneSentOnce(false);
      setPhoneNotice(currentPhone ? '手机号已更换' : '手机号已绑定');
    } finally {
      setSavingPhone(false);
    }
  }

  // handleSavePassword 校验密码长度（已设密账号同时验证当前密码）后保存登录密码。
  async function handleSavePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (hasPassword && !currentPassword) {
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
      const exit = await updateAccount(
        hasPassword ? { currentPassword, newPassword } : { newPassword },
      );
      if (Exit.isFailure(exit)) {
        setPasswordError(formatCauseError(exit.cause, '更新密码失败，请稍后重试'));
        return;
      }
      setCurrentPassword('');
      setNewPassword('');
      setPasswordNotice(hasPassword ? '密码已更新' : '登录密码已设置');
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
          <p className="mt-0.5 text-[14px] leading-[20px] text-ink-muted">
            {smsEnabled ? '管理登录用户名、绑定手机号与登录密码' : '修改登录用户名或更新登录密码'}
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
            className="text-[15px] font-semibold text-ink-secondary"
            htmlFor="account-username-input"
          >
            用户名
          </label>
          <div className="flex items-stretch gap-2 max-sm:flex-col">
            <input
              id="account-username-input"
              className="min-h-11 min-w-0 flex-1 rounded-xl border border-line-strong bg-canvas px-3 text-[16px] text-ink placeholder:text-ink-muted transition-[border-color,box-shadow] duration-150 focus:border-forest-border focus:shadow-focus-ring focus:outline-none disabled:opacity-60"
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
              className={`${BTN_PRIMARY_CLASS} h-11 shrink-0`}
              disabled={busy || !username.trim()}
            >
              {savingUsername ? '保存中…' : '保存用户名'}
            </button>
          </div>
          {usernameError && (
            <p
              className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[14.5px] text-error"
              role="alert"
            >
              {usernameError}
            </p>
          )}
          {usernameNotice && <p className="m-0 text-[14.5px] text-accent-text">{usernameNotice}</p>}
        </form>

        {smsEnabled && (
          <form
            className="flex flex-col gap-2.5 border-t border-line pt-4.5"
            onSubmit={handleBindPhone}
          >
            <div className="flex items-baseline justify-between gap-2">
              <label
                className="text-[15px] font-semibold text-ink-secondary"
                htmlFor="account-phone-input"
              >
                手机号
              </label>
              <span className="text-[13px] leading-[18px] tabular-nums text-ink-muted">
                {currentPhone ? `已绑定 ${currentPhone}` : '未绑定'}
              </span>
            </div>

            <div className="flex min-h-11 w-full items-center rounded-xl border border-line-strong bg-canvas transition-[border-color,box-shadow] duration-150 focus-within:border-forest-border focus-within:shadow-focus-ring">
              <span className="inline-flex h-full shrink-0 select-none items-center border-r border-line pr-2.5 pl-3 text-[15px] font-medium tabular-nums text-ink-secondary">
                +86
              </span>
              <input
                id="account-phone-input"
                className="min-h-11 min-w-0 flex-1 border-0 bg-transparent px-3 text-[16px] tabular-nums text-ink placeholder:text-ink-muted focus:outline-none disabled:opacity-60"
                type="tel"
                inputMode="numeric"
                autoComplete="tel-national"
                value={phoneInput}
                placeholder={currentPhone ? '输入新的中国大陆手机号' : '输入中国大陆手机号'}
                maxLength={14}
                disabled={busy}
                onChange={(event) => {
                  setPhoneInput(event.target.value);
                  setPhoneError('');
                  setPhoneNotice('');
                }}
              />
            </div>

            <div className="flex items-stretch gap-2">
              <input
                id="account-phone-code"
                className="min-h-11 min-w-0 flex-1 rounded-xl border border-line-strong bg-canvas px-3 text-[16px] tabular-nums tracking-[0.08em] text-ink placeholder:tracking-normal placeholder:text-ink-muted transition-[border-color,box-shadow] duration-150 focus:border-forest-border focus:shadow-focus-ring focus:outline-none disabled:opacity-60"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                value={phoneCode}
                placeholder="6 位验证码"
                aria-label="短信验证码"
                maxLength={6}
                disabled={busy}
                onChange={(event) => {
                  setPhoneCode(event.target.value.replace(/\D/g, '').slice(0, 6));
                  setPhoneError('');
                }}
              />
              <button
                type="button"
                className="inline-flex h-11 min-w-[108px] shrink-0 items-center justify-center rounded-xl border border-line-strong bg-surface px-3 text-[14px] font-medium tabular-nums text-ink whitespace-nowrap transition-[background-color,border-color,color] duration-150 hover:enabled:bg-surface-muted disabled:cursor-not-allowed disabled:text-ink-muted motion-reduce:transition-none"
                disabled={busy || phoneCooldown > 0 || !normalizeChinaPhone(phoneInput)}
                onClick={() => void handleSendBindPhoneCode()}
              >
                {sendingPhoneCode
                  ? '发送中…'
                  : phoneCooldown > 0
                    ? `${phoneCooldown}s 后重发`
                    : phoneSentOnce
                      ? '重新获取'
                      : '获取验证码'}
              </button>
            </div>

            {phoneError && (
              <p
                className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[14.5px] text-error"
                role="alert"
              >
                {phoneError}
              </p>
            )}
            {phoneNotice && <p className="m-0 text-[14.5px] text-accent-text">{phoneNotice}</p>}
            <div className="mt-0.5 flex justify-end">
              <button
                type="submit"
                className={BTN_PRIMARY_CLASS}
                disabled={busy || !normalizeChinaPhone(phoneInput) || phoneCode.trim().length !== 6}
              >
                {savingPhone ? '保存中…' : currentPhone ? '更换手机号' : '绑定手机号'}
              </button>
            </div>
          </form>
        )}

        <form
          className="flex flex-col gap-2.5 border-t border-line pt-4.5"
          onSubmit={handleSavePassword}
        >
          <p className="m-0 text-[15px] font-semibold text-ink-secondary">
            {hasPassword ? '修改密码' : '设置登录密码'}
          </p>
          {!hasPassword && (
            <p className="m-0 text-[13.5px] leading-5 text-ink-muted">
              当前为纯手机验证码账号，设置密码后也可使用用户名与密码登录。
            </p>
          )}
          <div className="flex flex-col gap-2.5">
            {hasPassword && (
              <PasswordInput
                id="account-current-password"
                className="h-11 text-[16px]"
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
            )}
            <PasswordInput
              id="account-new-password"
              className="h-11 text-[16px]"
              placeholder={hasPassword ? '新密码（至少 8 位）' : '设置密码（至少 8 位）'}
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
              className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[14.5px] text-error"
              role="alert"
            >
              {passwordError}
            </p>
          )}
          {passwordNotice && <p className="m-0 text-[14.5px] text-accent-text">{passwordNotice}</p>}
          <div className="mt-0.5 flex justify-end">
            <button
              type="submit"
              className={BTN_PRIMARY_CLASS}
              disabled={busy || (hasPassword && !currentPassword) || !newPassword}
            >
              {savingPassword ? '保存中…' : hasPassword ? '更新密码' : '保存密码'}
            </button>
          </div>
        </form>
      </div>
    </ModalDialog>
  );
}
