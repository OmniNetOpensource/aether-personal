// 本文件在登录卡片和升级前的独立抽屉里复用账号选择与加密提交。密码草稿只属于当前挂载的表单。
import { useContext, useId, useState } from 'react';
import { InteractionContext, type CredentialSession } from '../forms/context.js';
import { FormFeedback } from '../forms/FormFields.js';

// 已保存账号只提交 ID。手动输入同名账号时提示用户将更新密码。
export function CredentialForm({ login }: { login: CredentialSession }) {
  const sandboxAvailable = useContext(InteractionContext)?.sandboxAvailable;
  const { request, busy, needsSync } = login;
  const accounts = request.saved_accounts ?? [];
  const [selectedID, setSelectedID] = useState(accounts.length === 1 ? accounts[0].id : '');
  const [adding, setAdding] = useState(false);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const passwordID = useId();
  const manual = adding || accounts.length === 0;
  const updating = manual && accounts.some((account) => account.username === username.trim());
  const allowed = manual
    ? username.trim() !== '' && password !== ''
    : accounts.some((account) => account.id === selectedID);
  const submitLabel = manual ? (updating ? '更新并继续' : '保存并继续') : '使用此账号';

  // 请求发出后浏览器可能已停用。仍然允许取消，但不再展示账号或收集密码。
  if (!sandboxAvailable) {
    return (
      <div className="flex flex-col gap-3">
        <div className="ui-note">
          <span>当前账号暂时无法使用浏览器。</span>
          <button
            type="button"
            className="ui-link"
            disabled={busy || needsSync}
            onClick={login.cancel}
          >
            取消登录
          </button>
        </div>
        <FormFeedback form={login} />
      </div>
    );
  }

  // 切换输入方式后清除手填内容，不能把旧密码带到另一个账号。
  function switchMode() {
    setAdding(!manual);
    setUsername('');
    setPassword('');
    setShowPassword(false);
  }

  return (
    <form
      data-credential=""
      className="flex min-w-0 flex-col gap-4"
      autoComplete="off"
      onSubmit={(event) => {
        event.preventDefault();
        if (busy || needsSync || !allowed) return;
        if (manual) {
          login.submit({ username: username.trim(), password });
          setPassword('');
          setShowPassword(false);
        } else login.submit({ credentialID: selectedID });
      }}
    >
      <p className="m-0 text-sm leading-[21px] text-ink-secondary">{request.reason}</p>
      <fieldset className="flex min-w-0 flex-col gap-4" disabled={busy || needsSync}>
        {manual ? (
          <div className="ui-fields">
            <label className="ui-field">
              <span className="ui-label">账号</span>
              <span className="ui-control">
                <input
                  type="text"
                  autoComplete="off"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  placeholder="输入登录账号"
                  value={username}
                  onChange={(event) => setUsername(event.currentTarget.value)}
                  required
                />
              </span>
            </label>
            <div className="ui-field">
              <label htmlFor={passwordID} className="ui-label">
                密码
              </label>
              <div className="ui-control">
                <input
                  id={passwordID}
                  type={showPassword ? 'text' : 'password'}
                  autoComplete="new-password"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  placeholder="输入登录密码"
                  value={password}
                  onChange={(event) => setPassword(event.currentTarget.value)}
                  required
                />
                <button
                  type="button"
                  className="ui-link -mr-2 shrink-0"
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                  aria-pressed={showPassword}
                  onClick={() => setShowPassword(!showPassword)}
                >
                  {showPassword ? '隐藏' : '显示'}
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="ui-choices select-none" role="radiogroup" aria-label="选择已保存账号">
            {accounts.map((account) => (
              <label className="ui-choice" key={account.id}>
                <input
                  type="radio"
                  name={request.id}
                  checked={selectedID === account.id}
                  onChange={() => setSelectedID(account.id)}
                />
                <bdi className="min-w-0 flex-1 text-[16px] leading-6 font-medium [overflow-wrap:anywhere]">
                  {account.username}
                </bdi>
              </label>
            ))}
          </div>
        )}
        {manual && (
          <div className="text-[13px] leading-5 text-ink-muted" aria-live="polite">
            {updating && '将更新这个账号的密码。'}密码会加密保存，不会发送给模型。
          </div>
        )}
        <div className="ui-actions">
          {accounts.length > 0 && (
            <button type="button" className="ui-link mr-auto -ml-2.5" onClick={switchMode}>
              {manual ? '返回已存账号' : '使用其他账号'}
            </button>
          )}
          <button type="button" className="ui-link" onClick={login.cancel}>
            取消
          </button>
          <button type="submit" className="ui-primary" disabled={!allowed}>
            {busy ? '处理中…' : submitLabel}
          </button>
        </div>
      </fieldset>
      <FormFeedback form={login} />
    </form>
  );
}
