// 本文件提供聊天账号菜单内的「消息采集」令牌管理弹层：展示事件上报地址、签发一次性采集令牌以及撤销已有令牌。

import { useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomRefresh, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError } from '../../../lib/errors.js';
import {
  collectorTokensAtom,
  createCollectorTokenAtom,
  deleteCollectorTokenAtom,
} from '../../../lib/runtime.js';
import { ModalDialog } from '../../ModalDialog.js';
import './chatCollector.css';

// resolveIngestURL 在后端未配置 PUBLIC_ORIGIN（如本地 dev）时补齐当前站点源，便于直接复制给采集器。
function resolveIngestURL(raw: string): string {
  if (!raw) return `${window.location.origin}/api/collector/events`;
  if (raw.startsWith('http://') || raw.startsWith('https://')) return raw;
  return `${window.location.origin}${raw}`;
}

// formatTime 将后端 ISO 时间格式化为本机简短时间，供列表展示创建时间与最后上报时间。
function formatTime(iso: string | null): string {
  if (!iso) return '尚未上报';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString('zh-CN', { hour12: false });
}

// ChatCollectorTokens 管理当前用户的外部采集器令牌；固定每日 10:00、13:00、16:00、19:00、22:00 汇总唤醒 Main，不暴露额外周期开关。
export function ChatCollectorTokens({ token, onClose }: { token: string; onClose: () => void }) {
  const tokensAtom = collectorTokensAtom(token);
  const result = useAtomValue(tokensAtom);
  const refreshTokens = useAtomRefresh(tokensAtom);
  const createToken = useAtomSet(createCollectorTokenAtom, { mode: 'promiseExit' });
  const deleteToken = useAtomSet(deleteCollectorTokenAtom, { mode: 'promiseExit' });

  const [name, setName] = useState('');
  const [creating, setCreating] = useState(false);
  const [revokingID, setRevokingID] = useState<string | null>(null);
  const [createdToken, setCreatedToken] = useState('');
  const [copiedField, setCopiedField] = useState<'url' | 'token' | null>(null);
  const [actionError, setActionError] = useState('');

  const payload = AsyncResult.isSuccess(result) ? result.value : null;
  const ingestURL = resolveIngestURL(payload?.ingest_url ?? '');
  const busy = creating || revokingID !== null;

  // copyText 复制上报地址或一次性令牌并短暂反馈已复制。
  async function copyText(field: 'url' | 'token', value: string) {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedField(field);
      setTimeout(() => {
        setCopiedField((current) => (current === field ? null : current));
      }, 1500);
    } catch {
      setActionError('复制失败，请手动选中复制。');
    }
  }

  // handleCreate 提交令牌名称，成功后展示一次性明文并刷新列表。
  async function handleCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || busy) return;
    setCreating(true);
    setActionError('');
    try {
      const exit = await createToken({ token, name: trimmed });
      if (Exit.isFailure(exit)) {
        setActionError(formatCauseError(exit.cause, '生成采集令牌失败，请稍后重试。'));
        return;
      }
      setCreatedToken(exit.value.token);
      setName('');
      refreshTokens();
    } finally {
      setCreating(false);
    }
  }

  // handleRevoke 立即删除一条采集令牌并刷新列表。
  async function handleRevoke(tokenID: string) {
    if (busy) return;
    setRevokingID(tokenID);
    setActionError('');
    try {
      const exit = await deleteToken({ token, tokenID });
      if (Exit.isFailure(exit)) {
        setActionError(formatCauseError(exit.cause, '撤销采集令牌失败，请稍后重试。'));
        return;
      }
      refreshTokens();
    } finally {
      setRevokingID(null);
    }
  }

  const loadError = AsyncResult.isFailure(result) ? '暂时无法读取采集令牌列表，请稍后重试。' : '';
  const error = actionError || loadError;

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className="aether-dialog chat-collector-dialog"
      ariaLabelledBy="chat-collector-title"
      onClose={onClose}
    >
      <header className="chat-collector-header">
        <div>
          <h2 id="chat-collector-title">消息采集</h2>
          <p className="chat-collector-subtitle">
            外部通知静默上报与每日 10 / 13 / 16 / 19 / 22 点汇总
          </p>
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
      <div className="chat-collector-body">
        <p className="chat-collector-hint">
          外部采集器将通知/消息静默上报到数据库，每天 10:00、13:00、16:00、19:00、22:00 自动汇总唤醒
          aether 一次；平时也可随时在对话里查询历史采集记录。
        </p>

        <div className="chat-collector-box">
          <p className="chat-collector-label">事件上报地址（POST）</p>
          <div className="chat-collector-copy-row">
            <code className="chat-collector-code">{ingestURL}</code>
            <button
              type="button"
              className="aether-btn-secondary chat-collector-btn-sm"
              onClick={() => void copyText('url', ingestURL)}
            >
              {copiedField === 'url' ? '已复制' : '复制'}
            </button>
          </div>
        </div>

        {createdToken && (
          <div className="chat-collector-box chat-collector-box-secret">
            <p className="chat-collector-label">新采集令牌（仅显示这一次）</p>
            <div className="chat-collector-copy-row">
              <code className="chat-collector-code">{createdToken}</code>
              <button
                type="button"
                className="aether-btn-secondary chat-collector-btn-sm"
                onClick={() => void copyText('token', createdToken)}
              >
                {copiedField === 'token' ? '已复制' : '复制'}
              </button>
            </div>
            <p className="chat-collector-secret-warn">
              关闭弹层后无法再次查看明文，请立刻填入本地采集器的 config.json。
            </p>
          </div>
        )}

        <form className="chat-collector-form" onSubmit={handleCreate}>
          <input
            type="text"
            value={name}
            maxLength={80}
            placeholder="输入采集器名称，如 MacBook 通知中心"
            disabled={busy}
            onChange={(event) => setName(event.target.value)}
          />
          <button type="submit" className="aether-btn-primary" disabled={busy || !name.trim()}>
            {creating ? '生成中…' : '生成令牌'}
          </button>
        </form>

        {error && <p className="chat-collector-error">{error}</p>}

        {payload ? (
          payload.tokens.length > 0 ? (
            <ul className="chat-collector-list">
              {payload.tokens.map((item) => (
                <li key={item.id} className="chat-collector-item">
                  <div className="chat-collector-item-info">
                    <p className="chat-collector-item-name">{item.name}</p>
                    <p className="chat-collector-item-meta">
                      创建于 {formatTime(item.created_at)} · 最后上报{' '}
                      {formatTime(item.last_used_at)}
                    </p>
                  </div>
                  <button
                    type="button"
                    className="aether-btn-secondary chat-collector-btn-sm"
                    disabled={busy}
                    onClick={() => void handleRevoke(item.id)}
                  >
                    {revokingID === item.id ? '撤销中…' : '撤销'}
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <p className="chat-collector-empty">还没有创建采集令牌。</p>
          )
        ) : (
          !loadError && <p className="chat-collector-empty">正在读取…</p>
        )}
      </div>
    </ModalDialog>
  );
}
