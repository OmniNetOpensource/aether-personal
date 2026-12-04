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
import { ModalDialog } from '../../ModalDialog.js';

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

  const loadError = AsyncResult.isFailure(result)
    ? '暂时无法读取已保存账号列表，请稍后重试。'
    : '';
  const error = actionError || loadError;

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className="aether-dialog chat-creds-dialog"
      ariaLabelledBy="chat-creds-title"
      onClose={onClose}
    >
      <header className="chat-creds-header">
        <div>
          <h2 id="chat-creds-title">已保存账号</h2>
          <p className="chat-creds-subtitle">仅用于电脑端自动代填登录，加密存储且不回显密码</p>
        </div>
        <button
          type="button"
          className="aether-dialog-close"
          aria-label="关闭"
          disabled={busy}
          onClick={onClose}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </header>

      <div className="chat-creds-body">
        {error && (
          <p className="chat-creds-error" role="alert">
            {error}
          </p>
        )}

        {AsyncResult.isInitial(result) ? (
          <p className="chat-creds-empty">正在读取已保存账号…</p>
        ) : payload && payload.credentials.length > 0 ? (
          <ul className="chat-creds-list">
            {payload.credentials.map((item) => {
              const isEditing = editingID === item.id;
              const isSaving = savingID === item.id;
              const isDeleting = deletingID === item.id;
              return (
                <li key={item.id} className="chat-creds-item">
                  <div className="chat-creds-item-top">
                    <div className="chat-creds-info">
                      <div className="chat-creds-title-row">
                        <span className="chat-creds-site-name">{item.site_name}</span>
                        {item.site !== item.site_name && (
                          <span className="chat-creds-domain">{item.site}</span>
                        )}
                      </div>
                      <div className="chat-creds-meta">
                        <span>{item.username}</span>
                        <span className="chat-creds-time">
                          {`更新于 ${formatUpdatedAt(item.updated_at)}`}
                        </span>
                      </div>
                    </div>
                    <div className="chat-creds-actions">
                      <button
                        type="button"
                        className="chat-creds-btn"
                        disabled={busy}
                        onClick={() => (isEditing ? cancelEditing() : startEditing(item.id))}
                      >
                        {isEditing ? '收起' : '更新密码'}
                      </button>
                      <button
                        type="button"
                        className="chat-creds-btn chat-creds-btn-danger"
                        disabled={busy}
                        onClick={() => void handleDelete(item.id)}
                      >
                        {isDeleting ? '删除中…' : '删除'}
                      </button>
                    </div>
                  </div>

                  {isEditing && (
                    <form
                      className="chat-creds-edit-row"
                      onSubmit={(event) => void handleSavePassword(event, item.id)}
                    >
                      <div className="chat-creds-pass-box">
                        <input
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
                          className="chat-creds-eye-btn"
                          disabled={busy}
                          aria-label={showNewPassword ? '隐藏密码' : '显示密码'}
                          title={showNewPassword ? '隐藏密码' : '显示密码'}
                          onClick={() => setShowNewPassword((prev) => !prev)}
                        >
                          <svg viewBox="0 0 24 24" aria-hidden="true">
                            <path d="M2 12s3.8-6.5 10-6.5S22 12 22 12s-3.8 6.5-10 6.5S2 12 2 12Z" />
                            <circle cx="12" cy="12" r="2.8" />
                            {showNewPassword && <path d="M4 4l16 16" />}
                          </svg>
                        </button>
                      </div>
                      <button
                        type="submit"
                        className="chat-creds-btn chat-creds-btn-primary"
                        disabled={busy || !newPassword}
                      >
                        {isSaving ? '保存中…' : '保存'}
                      </button>
                      <button
                        type="button"
                        className="chat-creds-btn"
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
          <div className="chat-creds-empty">
            <strong>还没有已保存的账号</strong>
            当 aether 在电脑上需要登录网站时，会从输入框上方滑出填写抽屉并自动加密保存。
          </div>
        )}
      </div>
    </ModalDialog>
  );
}
