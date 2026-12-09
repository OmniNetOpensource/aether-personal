// 本文件提供聊天账号菜单内的「已保存账号」管理弹层：仅展示站点名、账号名与更新时间，不回显密码，支持行内覆盖更新密码与删除。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomRefresh, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError } from '../../../lib/errors.js';
import {
  deleteCredentialAtom,
  savedCredentialsAtom,
  updateCredentialPasswordAtom,
} from '../../../lib/runtime.js';
import { DIALOG_CLOSE_CLASS, DIALOG_SURFACE_CLASS, ModalDialog } from '../../ModalDialog.js';

// formatUpdatedAt 将后端 ISO 时间格式化为本机简短时间。
function formatUpdatedAt(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString('zh-CN', { hour12: false });
}

// ChatSavedCredentials 管理当前用户已加密保存的第三方站点登录凭据，不提供手动新建入口。
export function ChatSavedCredentials({ token, onClose }: { token: string; onClose: () => void }) {
  const credentialsAtom = savedCredentialsAtom(token);
  const result = useAtomValue(credentialsAtom);
  const refreshCredentials = useAtomRefresh(credentialsAtom);
  const updatePassword = useAtomSet(updateCredentialPasswordAtom, { mode: 'promiseExit' });
  const deleteCredential = useAtomSet(deleteCredentialAtom, { mode: 'promiseExit' });

  const [editingID, setEditingID] = useState<string | null>(null);
  const [newPassword, setNewPassword] = useState('');
  const [showNewPassword, setShowNewPassword] = useState(false);
  const [savingID, setSavingID] = useState<string | null>(null);
  const [deletingID, setDeletingID] = useState<string | null>(null);
  const [actionError, setActionError] = useState('');

  const payload = AsyncResult.isSuccess(result) ? result.value : null;
  const busy = savingID !== null || deletingID !== null;

  // startEditing 展开指定记录的行内改密表单，并清空此前输入。
  function startEditing(credentialID: string) {
    if (busy) return;
    setEditingID(credentialID);
    setNewPassword('');
    setShowNewPassword(false);
    setActionError('');
  }

  // cancelEditing 收起行内改密表单并清除内存密码。
  function cancelEditing() {
    if (busy) return;
    setEditingID(null);
    setNewPassword('');
    setShowNewPassword(false);
    setActionError('');
  }

  // handleSavePassword 提交覆盖后的新密码并刷新列表。
  async function handleSavePassword(event: FormEvent<HTMLFormElement>, credentialID: string) {
    event.preventDefault();
    if (!newPassword || busy) return;
    setSavingID(credentialID);
    setActionError('');
    try {
      const exit = await updatePassword({ token, credentialID, password: newPassword });
      if (Exit.isFailure(exit)) {
        setActionError(formatCauseError(exit.cause, '更新密码失败，请稍后重试。'));
        return;
      }
      setEditingID(null);
      setNewPassword('');
      setShowNewPassword(false);
      refreshCredentials();
    } finally {
      setSavingID(null);
    }
  }

  // handleDelete 删除指定已保存账号并刷新列表。
  async function handleDelete(credentialID: string) {
    if (busy) return;
    setDeletingID(credentialID);
    setActionError('');
    try {
      const exit = await deleteCredential({ token, credentialID });
      if (Exit.isFailure(exit)) {
        setActionError(formatCauseError(exit.cause, '删除已保存账号失败，请稍后重试。'));
        return;
      }
      if (editingID === credentialID) {
        setEditingID(null);
        setNewPassword('');
      }
      refreshCredentials();
    } finally {
      setDeletingID(null);
    }
  }

  const loadError = AsyncResult.isFailure(result) ? '暂时无法读取已保存账号列表，请稍后重试。' : '';
  const error = actionError || loadError;

  const pillBtnBase =
    'appearance-none border font-[inherit] text-[12.5px] font-[550] px-[11px] py-[5px] rounded-full cursor-pointer transition-[background-color,color] duration-140 ease-in-out disabled:opacity-55 disabled:cursor-default motion-reduce:transition-none';
  const defaultPillBtn = `${pillBtnBase} border-line-strong bg-surface text-ink-secondary hover:enabled:bg-surface-muted hover:enabled:text-ink`;
  const dangerPillBtn = `${pillBtnBase} border-transparent bg-error-soft text-error hover:enabled:bg-surface-muted hover:enabled:text-ink`;
  const primaryPillBtn = `${pillBtnBase} border-transparent bg-primary-action text-primary-action-fg hover:enabled:bg-primary-action-hover hover:enabled:text-primary-action-fg`;

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className={`${DIALOG_SURFACE_CLASS} open:flex flex-col w-[min(520px,calc(100vw-32px))] max-h-app-dialog`}
      ariaLabelledBy="chat-creds-title"
      onClose={onClose}
    >
      <header className="shrink-0 flex items-center justify-between gap-3 px-5 pt-[18px] pb-[15px] border-b border-line">
        <div>
          <h2 id="chat-creds-title" className="m-0 text-lg leading-6 font-[650] tracking-[-0.01em]">
            已保存账号
          </h2>
          <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted">
            仅用于电脑端自动代填登录，加密存储且不回显密码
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

      <div className="flex-1 min-h-0 overflow-y-auto px-5 pt-4 pb-5">
        {error && (
          <p
            className="mb-3 px-3 py-2.5 rounded-sm bg-error-soft text-error text-[13.5px]"
            role="alert"
          >
            {error}
          </p>
        )}

        {AsyncResult.isInitial(result) ? (
          <p className="m-0 px-2 py-5 text-center text-ink-muted text-[13.5px] leading-[1.6]">
            正在读取已保存账号…
          </p>
        ) : payload && payload.credentials.length > 0 ? (
          <ul className="grid gap-2.5 m-0 p-0 list-none">
            {payload.credentials.map((item) => {
              const isEditing = editingID === item.id;
              const isSaving = savingID === item.id;
              const isDeleting = deletingID === item.id;
              return (
                <li
                  key={item.id}
                  className="flex flex-col gap-2.5 px-3.5 py-3 border border-line rounded-md bg-canvas"
                >
                  <div className="flex items-center justify-between gap-2.5">
                    <div className="min-w-0 flex flex-col gap-[3px]">
                      <div className="flex flex-wrap items-center gap-[7px]">
                        <span className="text-[14.5px] font-[650] text-ink [overflow-wrap:anywhere]">
                          {item.site_name}
                        </span>
                        {item.site !== item.site_name && (
                          <span className="font-mono text-xs text-ink-muted">{item.site}</span>
                        )}
                      </div>
                      <div className="flex flex-wrap gap-2 text-[12.5px] text-ink-secondary">
                        <span>{item.username}</span>
                        <span className="text-ink-muted">
                          {`更新于 ${formatUpdatedAt(item.updated_at)}`}
                        </span>
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      <button
                        type="button"
                        className={defaultPillBtn}
                        disabled={busy}
                        onClick={() => (isEditing ? cancelEditing() : startEditing(item.id))}
                      >
                        {isEditing ? '收起' : '更新密码'}
                      </button>
                      <button
                        type="button"
                        className={dangerPillBtn}
                        disabled={busy}
                        onClick={() => void handleDelete(item.id)}
                      >
                        {isDeleting ? '删除中…' : '删除'}
                      </button>
                    </div>
                  </div>

                  {isEditing && (
                    <form
                      className="flex flex-wrap items-center gap-2 pt-2.5 border-t border-dashed border-line"
                      onSubmit={(event) => void handleSavePassword(event, item.id)}
                    >
                      <div className="flex-1 min-w-[180px] flex items-center gap-1.5 min-h-9 pl-[11px] pr-2 border border-line-strong rounded-md bg-surface transition-[border-color,box-shadow] duration-140 ease-in-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none">
                        <input
                          className="flex-1 min-w-0 border-0 outline-0 focus-visible:outline-0 bg-transparent text-ink font-[inherit] text-[13.5px] py-1.5"
                          type={showNewPassword ? 'text' : 'password'}
                          autoComplete="new-password"
                          value={newPassword}
                          disabled={busy}
                          placeholder="输入新密码覆盖原记录"
                          maxLength={1024}
                          aria-label={`为 ${item.site_name} 输入新密码`}
                          onChange={(event) => {
                            setNewPassword(event.currentTarget.value);
                            setActionError('');
                          }}
                        />
                        <button
                          type="button"
                          className="appearance-none border-0 bg-transparent text-ink-muted size-[26px] rounded-[7px] grid place-items-center cursor-pointer shrink-0 hover:enabled:bg-surface-muted hover:enabled:text-ink"
                          disabled={busy}
                          aria-label={showNewPassword ? '隐藏密码' : '显示密码'}
                          title={showNewPassword ? '隐藏密码' : '显示密码'}
                          onClick={() => setShowNewPassword((prev) => !prev)}
                        >
                          <svg
                            className="size-[15px] fill-none stroke-current stroke-[1.8] [stroke-linecap:round] [stroke-linejoin:round]"
                            viewBox="0 0 24 24"
                            aria-hidden="true"
                          >
                            <path d="M2 12s3.8-6.5 10-6.5S22 12 22 12s-3.8 6.5-10 6.5S2 12 2 12Z" />
                            <circle cx="12" cy="12" r="2.8" />
                            {showNewPassword && <path d="M4 4l16 16" />}
                          </svg>
                        </button>
                      </div>
                      <button
                        type="submit"
                        className={primaryPillBtn}
                        disabled={busy || !newPassword}
                      >
                        {isSaving ? '保存中…' : '保存'}
                      </button>
                      <button
                        type="button"
                        className={defaultPillBtn}
                        disabled={busy}
                        onClick={cancelEditing}
                      >
                        取消
                      </button>
                    </form>
                  )}
                </li>
              );
            })}
          </ul>
        ) : (
          <div className="m-0 px-2 py-5 text-center text-ink-muted text-[13.5px] leading-[1.6]">
            <strong className="block mb-1 text-[14.5px] text-ink-secondary">
              还没有已保存的账号
            </strong>
            当 aether 在电脑上需要登录网站时，会从输入框上方滑出填写抽屉并自动加密保存。
          </div>
        )}
      </div>
    </ModalDialog>
  );
}
