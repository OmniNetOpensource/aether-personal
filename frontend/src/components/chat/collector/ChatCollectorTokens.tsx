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
import {
  BTN_PRIMARY_CLASS,
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';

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

// ChatCollectorTokens 管理当前用户的外部采集器令牌；后端按紧急决策与累积阈值自动唤醒 Main，不暴露额外周期开关。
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

  const smallSecondaryBtnClass = `${BTN_SECONDARY_CLASS} min-h-[34px]! py-[5px]! px-3! text-[13px]!`;

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className={`${DIALOG_SURFACE_CLASS} w-[min(520px,calc(100vw-32px))] max-h-[min(720px,calc(100dvh-32px))] overflow-auto!`}
      ariaLabelledBy="chat-collector-title"
      onClose={onClose}
    >
      <header className="flex items-center justify-between gap-3 pt-[18px] px-5 pb-[15px] border-b border-line">
        <div>
          <h2
            id="chat-collector-title"
            className="m-0 text-lg leading-6 font-[650] tracking-[-0.01em]"
          >
            消息采集
          </h2>
          <p className="mt-0.5 mb-0 text-[12.5px] leading-[18px] text-ink-muted">
            外部通知静默上报，紧急即时唤醒、日常累积汇总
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
      <div className="pt-4 px-5 pb-5">
        <p className="m-0 mb-3.5 text-ink-secondary text-[13.5px] leading-[1.55]">
          外部采集器将通知/消息静默上报到数据库，重要或紧急消息会即时唤醒
          aether，普通消息累积到一定时间或长度后自动汇总一次；平时也可随时在对话里查询历史采集记录。
        </p>

        <div className="mb-3.5 py-3 px-3.5 border border-line rounded-md bg-canvas">
          <p className="m-0 mb-1.5 text-[12.5px] font-semibold text-ink-muted">
            事件上报地址（POST）
          </p>
          <div className="flex items-center gap-2">
            <code className="flex-1 min-w-0 wrap-anywhere font-mono text-[12.5px] leading-[1.5] text-ink">
              {ingestURL}
            </code>
            <button
              type="button"
              className={smallSecondaryBtnClass}
              onClick={() => void copyText('url', ingestURL)}
            >
              {copiedField === 'url' ? '已复制' : '复制'}
            </button>
          </div>
        </div>

        {createdToken && (
          <div className="mb-3.5 py-3 px-3.5 border border-forest-border rounded-md bg-gold-soft">
            <p className="m-0 mb-1.5 text-[12.5px] font-semibold text-ink-muted">
              新采集令牌（仅显示这一次）
            </p>
            <div className="flex items-center gap-2">
              <code className="flex-1 min-w-0 wrap-anywhere font-mono text-[12.5px] leading-[1.5] text-ink">
                {createdToken}
              </code>
              <button
                type="button"
                className={smallSecondaryBtnClass}
                onClick={() => void copyText('token', createdToken)}
              >
                {copiedField === 'token' ? '已复制' : '复制'}
              </button>
            </div>
            <p className="mt-2 mb-0 text-[12.5px] text-warning">
              关闭弹层后无法再次查看明文，请立刻填入本地采集器的 config.json。
            </p>
          </div>
        )}

        <form className="flex gap-2 mb-4" onSubmit={handleCreate}>
          <input
            type="text"
            className="flex-1 min-w-0 min-h-[42px] py-2 px-3 border border-line-strong rounded-md bg-canvas text-ink text-[14.5px] transition-[border-color,box-shadow] duration-140 ease-in-out focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none motion-reduce:transition-none"
            value={name}
            maxLength={80}
            placeholder="输入采集器名称，如 MacBook 通知中心"
            disabled={busy}
            onChange={(event) => setName(event.target.value)}
          />
          <button type="submit" className={BTN_PRIMARY_CLASS} disabled={busy || !name.trim()}>
            {creating ? '生成中…' : '生成令牌'}
          </button>
        </form>

        {error && (
          <p className="m-0 mb-3 py-2.5 px-3 rounded-sm bg-error-soft text-error text-[13.5px]">
            {error}
          </p>
        )}

        {payload ? (
          payload.tokens.length > 0 ? (
            <ul className="grid gap-2 m-0 p-0 list-none">
              {payload.tokens.map((item) => (
                <li
                  key={item.id}
                  className="flex items-center justify-between gap-2.5 py-[11px] px-3.5 border border-line rounded-md bg-canvas"
                >
                  <div className="min-w-0">
                    <p className="m-0 text-[14.5px] font-semibold wrap-anywhere">{item.name}</p>
                    <p className="mt-0.5 mb-0 text-[12.5px] text-ink-muted">
                      创建于 {formatTime(item.created_at)} · 最后上报{' '}
                      {formatTime(item.last_used_at)}
                    </p>
                  </div>
                  <button
                    type="button"
                    className={smallSecondaryBtnClass}
                    disabled={busy}
                    onClick={() => void handleRevoke(item.id)}
                  >
                    {revokingID === item.id ? '撤销中…' : '撤销'}
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <p className="m-0 text-ink-muted text-[13.5px]">还没有创建采集令牌。</p>
          )
        ) : (
          !loadError && <p className="m-0 text-ink-muted text-[13.5px]">正在读取…</p>
        )}
      </div>
    </ModalDialog>
  );
}
