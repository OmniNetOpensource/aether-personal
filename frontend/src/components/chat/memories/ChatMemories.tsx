// 本文件实现聊天内只读记忆浏览弹窗，由 Effect Atom 驱动文件清单、按需 Markdown 预览以及嵌套的远程记忆 MCP 接入管理弹窗。

import { useEffect, useMemo, useRef, useState } from 'react';
import { useAtomRefresh, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError, isAuthFailure } from '../../../lib/errors.js';
import type { MemoryFileSummary } from '../../../lib/memories.js';
import { formatFileSize } from '../../../lib/messageAttachments.js';
import {
  memoryFileContentAtom,
  memoryFilesAtom,
  oauthConnectionsAtom,
  revokeOAuthConnectionAtom,
} from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { Markdown } from '../../markdown/Markdown.js';

const emptyMemoryFiles: readonly MemoryFileSummary[] = [];

// ChatMemories 在聊天页内以双栏模态框展示当前账号的只读记忆文件，并提供远程 MCP 接入管理。
export function ChatMemories({ token, onClose }: { token: string; onClose: () => void }) {
  const filesAtom = memoryFilesAtom(token);
  const filesResult = useAtomValue(filesAtom);
  const refreshFiles = useAtomRefresh(filesAtom);

  const [selectedPath, setSelectedPath] = useState<string | null>(null);
  const [filterText, setFilterText] = useState('');
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [mcpDialogOpen, setMcpDialogOpen] = useState(false);
  const [subAuthExpired, setSubAuthExpired] = useState(false);
  const [refreshSignal, setRefreshSignal] = useState(0);

  const authExpired =
    subAuthExpired || (AsyncResult.isFailure(filesResult) && isAuthFailure(filesResult.cause));

  const files = AsyncResult.isSuccess(filesResult) ? filesResult.value : emptyMemoryFiles;

  // 列表更新后尽量停留在用户上次选中的文件，否则优先落到根文档 /memories/memory.md。
  const activePath = useMemo(() => {
    if (selectedPath && files.some((item) => item.path === selectedPath)) return selectedPath;
    if (files.some((item) => item.path === '/memories/memory.md')) return '/memories/memory.md';
    return files[0]?.path ?? null;
  }, [files, selectedPath]);

  const filteredFiles = useMemo(() => {
    const query = filterText.trim().toLowerCase();
    if (!query) return files;
    return files.filter((item) => item.path.toLowerCase().includes(query));
  }, [files, filterText]);

  const handleRefresh = () => {
    refreshFiles();
    setRefreshSignal((value) => value + 1);
  };

  const activeSummary = activePath ? files.find((item) => item.path === activePath) : undefined;
  const hasFiles = AsyncResult.isSuccess(filesResult) && files.length > 0;

  return (
    <ModalDialog
      open
      className={`${DIALOG_SURFACE_CLASS} open:flex flex-col w-[min(1040px,calc(100vw-48px))] h-app-dialog max-w-none max-h-none text-sm leading-5 max-md:w-full max-md:h-app-screen max-md:m-0 max-md:border-0 max-md:rounded-none`}
      ariaLabelledBy="chat-memories-title"
      onClose={onClose}
    >
      <header className="flex-none flex items-center justify-between gap-3 px-5 pt-4 pb-3.5 border-b border-line bg-surface max-md:px-3.5 max-md:pt-safe max-md:pb-3">
        <div className="flex items-center gap-2 min-w-0">
          {!authExpired && hasFiles && (
            <button
              type="button"
              className={`${BTN_SECONDARY_CLASS} md:hidden min-h-[34px]! px-3! py-1! text-[13px]!`}
              aria-label={mobileListOpen ? '返回正文' : '展开文件列表'}
              aria-expanded={mobileListOpen}
              onClick={() => setMobileListOpen((open) => !open)}
            >
              {mobileListOpen ? '正文' : '文件'}
            </button>
          )}
          <div className="min-w-0">
            <h2
              id="chat-memories-title"
              className="m-0 text-lg leading-6 font-semibold tracking-tight"
            >
              记忆
            </h2>
            <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted truncate max-md:hidden">
              个人长期记忆与远程 MCP 接入
            </p>
          </div>
        </div>
        <div className="flex-none flex items-center gap-2">
          {!authExpired && (
            <>
              <button
                type="button"
                className={`${BTN_SECONDARY_CLASS} min-h-[34px]! px-3! py-1! text-[13px]!`}
                onClick={() => setMcpDialogOpen(true)}
              >
                MCP 接入
              </button>
              <button
                type="button"
                className={`${BTN_SECONDARY_CLASS} min-h-[34px]! px-3! py-1! text-[13px]!`}
                disabled={filesResult.waiting}
                onClick={handleRefresh}
              >
                刷新
              </button>
            </>
          )}
          <button type="button" className={DIALOG_CLOSE_CLASS} aria-label="关闭" onClick={onClose}>
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M6 6l12 12M18 6 6 18" />
            </svg>
          </button>
        </div>
      </header>

      {authExpired ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">登录已失效</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              当前会话已过期，请刷新页面或重新登录后查看记忆。
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={onClose}>
              关闭
            </button>
          </section>
        </div>
      ) : AsyncResult.isInitial(filesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="status"
        >
          <p>正在读取记忆…</p>
        </div>
      ) : AsyncResult.isFailure(filesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">无法读取记忆</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              {formatCauseError(filesResult.cause, '记忆加载失败，请稍后重试')}
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={handleRefresh}>
              重新加载
            </button>
          </section>
        </div>
      ) : files.length === 0 ? (
        <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">还没有记忆文件</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              当你和 aether 沟通长期偏好、常用规范或项目背景时，aether 会自动整理并保存在这里。
            </p>
          </section>
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex bg-canvas">
          <aside
            className={`flex-none w-[270px] flex flex-col min-h-0 bg-surface-muted border-r border-line ${
              mobileListOpen ? 'max-md:w-full max-md:border-r-0' : 'max-md:hidden'
            }`}
            aria-label="记忆文件列表"
          >
            <div className="flex-none px-3.5 pt-3 pb-1.5 text-xs font-semibold text-ink-muted">
              <span>记忆文件 ({files.length})</span>
            </div>
            <div className="flex-none px-3 pt-1 pb-3 border-b border-line">
              <input
                type="search"
                className="w-full h-9 px-2.5 py-1.5 border border-line-strong rounded-md bg-canvas text-ink text-[13px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                aria-label="筛选记忆文件"
                placeholder="筛选文件路径…"
                value={filterText}
                onChange={(event) => setFilterText(event.target.value)}
              />
            </div>
            <div
              className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2 pt-2.5 pb-4.5 max-md:pb-safe flex flex-col gap-0.5"
              role="listbox"
              aria-label="记忆文件"
            >
              {filteredFiles.length === 0 ? (
                <p className="px-3.5 py-4.5 text-[13px] text-ink-muted text-center">
                  没有匹配“{filterText.trim()}”的文件
                </p>
              ) : (
                filteredFiles.map((file) => {
                  const isActive = file.path === activePath;
                  const displayPath = file.path.startsWith('/memories/')
                    ? file.path.slice('/memories/'.length)
                    : file.path;
                  return (
                    <button
                      key={file.path}
                      type="button"
                      role="option"
                      aria-selected={isActive}
                      className={`w-full flex items-center justify-between gap-2 min-h-[38px] max-md:min-h-[42px] px-2.5 py-1.5 border rounded-[10px] text-[13px] max-md:text-sm text-left transition-colors ${
                        isActive
                          ? 'bg-surface border-line text-ink font-semibold shadow-row'
                          : 'bg-transparent border-transparent text-ink-secondary hover:bg-quote-surface hover:text-ink'
                      }`}
                      title={file.path}
                      onClick={() => {
                        setSelectedPath(file.path);
                        setMobileListOpen(false);
                      }}
                    >
                      <span className="flex-1 min-w-0 truncate">{displayPath}</span>
                      <span className="flex-none font-mono text-[11.5px] text-ink-muted tabular-nums">
                        {formatFileSize(file.bytes)}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </aside>

          <section
            className={`flex-1 min-w-0 min-h-0 flex flex-col bg-canvas ${
              mobileListOpen ? 'max-md:hidden' : ''
            }`}
            aria-label="记忆内容预览"
          >
            {!activePath ? (
              <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
                <p>从左侧选择一个记忆文件查看内容</p>
              </div>
            ) : (
              <MemoryFilePreview
                token={token}
                path={activePath}
                fallbackUpdatedAt={activeSummary?.updated_at}
                refreshSignal={refreshSignal}
                onAuthExpired={() => setSubAuthExpired(true)}
              />
            )}
          </section>
        </div>
      )}

      {mcpDialogOpen && !authExpired && (
        <MemoryMCPDialog
          token={token}
          onAuthExpired={() => {
            setMcpDialogOpen(false);
            setSubAuthExpired(true);
          }}
          onClose={() => setMcpDialogOpen(false)}
        />
      )}
    </ModalDialog>
  );
}

// MemoryFilePreview 按文件路径订阅对应的内容 Atom，切换文件时旧请求由 AtomRegistry 自动取消。
function MemoryFilePreview({
  token,
  path,
  fallbackUpdatedAt,
  refreshSignal,
  onAuthExpired,
}: {
  token: string;
  path: string;
  fallbackUpdatedAt?: string;
  refreshSignal: number;
  onAuthExpired: () => void;
}) {
  const detailAtom = memoryFileContentAtom(`${token}\0${path}`);
  const detailResult = useAtomValue(detailAtom);
  const refreshDetail = useAtomRefresh(detailAtom);
  const [copiedPath, setCopiedPath] = useState<string | null>(null);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const appliedRefresh = useRef(refreshSignal);
  const copied = copiedPath === path;

  useEffect(() => () => clearTimeout(copyTimer.current), []);

  // 仅响应用户点击顶栏「刷新」引发的递增信号，避免首次挂载重复拉取。
  useEffect(() => {
    if (refreshSignal === appliedRefresh.current) return;
    appliedRefresh.current = refreshSignal;
    refreshDetail();
  }, [refreshSignal, refreshDetail]);

  useEffect(() => {
    if (AsyncResult.isFailure(detailResult) && isAuthFailure(detailResult.cause)) {
      onAuthExpired();
    }
  }, [detailResult, onAuthExpired]);

  const activeDetail = AsyncResult.isSuccess(detailResult) ? detailResult.value : undefined;
  const activeUpdatedAt = activeDetail?.updated_at ?? fallbackUpdatedAt;

  const copyActiveContent = async () => {
    if (!activeDetail) return;
    await navigator.clipboard.writeText(activeDetail.content);
    setCopiedPath(path);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedPath(null), 1800);
  };

  return (
    <>
      <div className="flex-none flex items-center justify-between gap-3 px-5 py-2.5 max-md:px-3.5 bg-surface border-b border-line">
        <div className="flex items-baseline flex-wrap gap-x-3 gap-y-1 min-w-0">
          <span className="font-mono text-[13px] font-semibold text-ink break-words" title={path}>
            {path}
          </span>
          {activeUpdatedAt && (
            <span className="text-xs text-ink-muted whitespace-nowrap">
              更新于 {formatUpdatedAt(activeUpdatedAt)}
            </span>
          )}
        </div>
        <button
          type="button"
          className={`${BTN_SECONDARY_CLASS} flex-none min-h-[34px]! px-3! py-1! text-[13px]!`}
          disabled={!activeDetail}
          onClick={() => void copyActiveContent()}
        >
          {copied ? '已复制' : '复制原文'}
        </button>
      </div>

      <div className="flex-1 min-h-0 overflow-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3 max-md:pt-3.5 max-md:pb-safe">
        {AsyncResult.isInitial(detailResult) ? (
          <div
            className="h-full flex items-center justify-center p-7 text-center text-ink-muted"
            role="status"
          >
            <p>正在读取 {path}…</p>
          </div>
        ) : AsyncResult.isFailure(detailResult) ? (
          <div
            className="h-full flex items-center justify-center p-7 text-center text-ink-muted"
            role="alert"
          >
            <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
              <h3 className="m-0 text-[17px] leading-6 font-semibold">读取失败</h3>
              <p className="m-0 text-sm leading-[22px] text-ink-muted">
                {formatCauseError(detailResult.cause, '无法读取该记忆文件')}
              </p>
              <button type="button" className={BTN_PRIMARY_CLASS} onClick={refreshDetail}>
                重试
              </button>
            </section>
          </div>
        ) : (
          <article className="max-w-[780px] mx-auto px-7 pt-6 pb-8 max-md:px-4.5 max-md:pt-5 max-md:pb-6.5 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card text-[19px] leading-[1.75]">
            {detailResult.value.content.trim() === '' ? (
              <p className="text-ink-muted italic">（空文件）</p>
            ) : (
              <Markdown text={detailResult.value.content} />
            )}
          </article>
        )}
      </div>
    </>
  );
}

// MemoryMCPDialog 展示远程记忆 MCP 接入地址与当前账号已授权的外部应用清单，支持一键复制地址与随时撤销授权。
function MemoryMCPDialog({
  token,
  onAuthExpired,
  onClose,
}: {
  token: string;
  onAuthExpired: () => void;
  onClose: () => void;
}) {
  const connectionsAtom = oauthConnectionsAtom(token);
  const connectionsResult = useAtomValue(connectionsAtom);
  const refreshConnections = useAtomRefresh(connectionsAtom);
  const revokeConnection = useAtomSet(revokeOAuthConnectionAtom, { mode: 'promiseExit' });

  const [revokingID, setRevokingID] = useState<string | null>(null);
  const [actionError, setActionError] = useState('');
  const [urlCopied, setUrlCopied] = useState(false);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(copyTimer.current), []);

  useEffect(() => {
    if (AsyncResult.isFailure(connectionsResult) && isAuthFailure(connectionsResult.cause)) {
      onAuthExpired();
    }
  }, [connectionsResult, onAuthExpired]);

  const mcpURL = AsyncResult.isSuccess(connectionsResult) ? connectionsResult.value.mcp_url : '';
  const connections = AsyncResult.isSuccess(connectionsResult)
    ? connectionsResult.value.connections
    : [];
  const error =
    actionError ||
    (AsyncResult.isFailure(connectionsResult)
      ? formatCauseError(connectionsResult.cause, '无法读取 MCP 接入信息')
      : '');

  const copyURL = async () => {
    if (!mcpURL) return;
    await navigator.clipboard.writeText(mcpURL);
    setUrlCopied(true);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setUrlCopied(false), 1800);
  };

  const revoke = async (connectionID: string) => {
    if (revokingID) return;
    setRevokingID(connectionID);
    setActionError('');
    try {
      const exit = await revokeConnection({ token, connectionID });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          onAuthExpired();
          return;
        }
        setActionError(formatCauseError(exit.cause, '撤销授权失败'));
        return;
      }
      refreshConnections();
    } finally {
      setRevokingID(null);
    }
  };

  return (
    <ModalDialog
      open
      canClose={revokingID === null}
      className={`${DIALOG_SURFACE_CLASS} w-[min(520px,calc(100vw-32px))] max-h-app-dialog overflow-auto! text-sm leading-[22px]`}
      ariaLabelledBy="chat-memories-mcp-title"
      onClose={onClose}
    >
      <header className="flex items-center justify-between gap-3 px-5 pt-4.5 pb-3.5 border-b border-line">
        <h2
          id="chat-memories-mcp-title"
          className="m-0 text-lg leading-6 font-semibold tracking-tight"
        >
          远程记忆 MCP
        </h2>
        <button
          type="button"
          className={DIALOG_CLOSE_CLASS}
          aria-label="关闭"
          disabled={revokingID !== null}
          onClick={onClose}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </header>

      {AsyncResult.isInitial(connectionsResult) ? (
        <div className="flex flex-col gap-4.5 px-5 pt-4.5 pb-5">
          <p className="m-0 text-[13px] text-ink-muted">正在读取接入信息…</p>
        </div>
      ) : (
        <div className="flex flex-col gap-4.5 px-5 pt-4.5 pb-5">
          <section className="flex flex-col gap-2">
            <h3 className="m-0 text-sm font-semibold text-ink">
              接入地址（Streamable HTTP + OAuth 2.1）
            </h3>
            {mcpURL ? (
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 px-3 py-2 border border-line rounded-md bg-canvas text-ink font-mono text-[12.5px] break-all">
                  {mcpURL}
                </code>
                <button
                  type="button"
                  className={`${BTN_SECONDARY_CLASS} min-h-[34px]! px-3! py-1! text-[13px]!`}
                  onClick={() => void copyURL()}
                >
                  {urlCopied ? '已复制' : '复制地址'}
                </button>
              </div>
            ) : (
              <p className="m-0 text-[13px] text-ink-muted">
                当前部署尚未配置 PUBLIC_ORIGIN，暂不可用。
              </p>
            )}
            <p className="m-0 text-[13px] text-ink-muted">
              在 ChatGPT Developer Mode、Gemini Apps Developer Mode、Claude 或 Cursor
              中填入此地址并选择 OAuth 授权，即可与 aether 双向共享同一份记忆。
            </p>
          </section>

          <section className="flex flex-col gap-2">
            <h3 className="m-0 text-sm font-semibold text-ink">
              已授权应用 ({connections.length})
            </h3>
            {connections.length === 0 ? (
              <p className="m-0 text-[13px] text-ink-muted">还没有已授权的外部应用。</p>
            ) : (
              <ul className="list-none m-0 p-0 flex flex-col gap-2">
                {connections.map((item) => (
                  <li
                    key={item.id}
                    className="flex items-center justify-between gap-3 px-3.5 py-2.5 border border-line rounded-md bg-canvas"
                  >
                    <div className="min-w-0 flex flex-col gap-0.5">
                      <span className="text-sm font-semibold text-ink break-words">
                        {item.client_name}
                      </span>
                      <span className="text-xs text-ink-muted">
                        授权于 {formatUpdatedAt(item.created_at)}
                        {item.last_used_at
                          ? ` · 最近使用 ${formatUpdatedAt(item.last_used_at)}`
                          : ' · 尚未调用'}
                      </span>
                    </div>
                    <button
                      type="button"
                      className="flex-none h-8 px-2.5 border border-line-strong rounded-[10px] bg-surface text-error text-[13px] font-medium transition-colors hover:enabled:bg-error-soft"
                      disabled={revokingID !== null}
                      onClick={() => void revoke(item.id)}
                    >
                      {revokingID === item.id ? '撤销中…' : '撤销授权'}
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>

          {error && (
            <p
              className="m-0 px-3 py-2.5 rounded-sm bg-error-soft text-[13px] text-error"
              role="alert"
            >
              {error}
            </p>
          )}
        </div>
      )}
    </ModalDialog>
  );
}

// formatUpdatedAt 用本地中文短时间展示文件与授权的更新时间。
function formatUpdatedAt(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}
