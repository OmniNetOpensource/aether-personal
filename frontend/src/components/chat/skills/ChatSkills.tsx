// 本文件实现聊天页内的只读 Skills 浏览弹窗：支持浏览内置与个人 Skill、筛选搜索、刷新以及复制正文。

import { useEffect, useMemo, useRef, useState } from 'react';
import { useAtomRefresh, useAtomValue } from '@effect/atom-react';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError, isAuthFailure } from '../../../lib/errors.js';
import type { SkillSummary } from '../../../lib/skills.js';
import { skillDetailAtom, skillsAtom } from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';
import { Markdown } from '../../markdown/Markdown.js';

type FilterKind = 'all' | 'personal' | 'builtin' | 'disabled';

const emptySkills: readonly SkillSummary[] = [];

// formatUpdatedAt 以简洁本地时间格式展示个人 Skill 的最近更新时间。
function formatUpdatedAt(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return new Intl.DateTimeFormat('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(date);
}

// ChatSkills 在聊天页内提供内置与个人 Skills 的只读双栏浏览模态框，遵循 DESIGN.md 的森林书房深浅双色体系。
export function ChatSkills({ token, onClose }: { token: string; onClose: () => void }) {
  const listAtom = skillsAtom(token);
  const listResult = useAtomValue(listAtom);
  const refreshList = useAtomRefresh(listAtom);

  const [selectedSlug, setSelectedSlug] = useState<string | null>(null);
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [searchText, setSearchText] = useState('');
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [subAuthExpired, setSubAuthExpired] = useState(false);
  const [refreshSignal, setRefreshSignal] = useState(0);

  const authExpired =
    subAuthExpired || (AsyncResult.isFailure(listResult) && isAuthFailure(listResult.cause));

  const skills = AsyncResult.isSuccess(listResult) ? listResult.value : emptySkills;

  const personalCount = useMemo(
    () => skills.filter((item) => item.source === 'personal').length,
    [skills],
  );
  const builtinCount = skills.length - personalCount;
  const disabledCount = useMemo(() => skills.filter((item) => !item.enabled).length, [skills]);

  const filteredSkills = useMemo(() => {
    const query = searchText.trim().toLowerCase();
    return skills.filter((item) => {
      if (filterKind === 'personal' && item.source !== 'personal') return false;
      if (filterKind === 'builtin' && item.source !== 'builtin') return false;
      if (filterKind === 'disabled' && item.enabled) return false;
      if (!query) return true;
      return (
        item.slug.toLowerCase().includes(query) ||
        item.name.toLowerCase().includes(query) ||
        item.description.toLowerCase().includes(query)
      );
    });
  }, [skills, filterKind, searchText]);

  // 列表刷新后尽量停留在上次选中的 Skill，否则回落到筛选结果或全量列表第一项。
  const activeSummary = useMemo(() => {
    if (selectedSlug) {
      const matched = skills.find((item) => item.slug === selectedSlug);
      if (matched) return matched;
    }
    return filteredSkills[0] ?? skills[0] ?? null;
  }, [skills, filteredSkills, selectedSlug]);

  const handleRefresh = () => {
    refreshList();
    setRefreshSignal((value) => value + 1);
  };

  const hasList = AsyncResult.isSuccess(listResult);

  return (
    <ModalDialog
      open
      className={`${DIALOG_SURFACE_CLASS} open:flex flex-col w-[min(1040px,calc(100vw-48px))] h-app-dialog max-w-none max-h-none text-sm leading-5 max-md:w-full max-md:h-app-screen max-md:m-0 max-md:border-0 max-md:rounded-none`}
      ariaLabelledBy="chat-skills-title"
      onClose={onClose}
    >
      <header className="flex-none flex items-center justify-between gap-3 px-5 pt-4 pb-3.5 border-b border-line bg-surface max-md:px-3.5 max-md:pt-safe max-md:pb-3">
        <div className="flex items-center gap-2 min-w-0">
          {!authExpired && hasList && (
            <button
              type="button"
              className={`${BTN_SECONDARY_CLASS} md:hidden min-h-[34px]! px-3! py-1! text-[13px]!`}
              aria-label={mobileListOpen ? '返回正文' : '展开 Skill 列表'}
              aria-expanded={mobileListOpen}
              onClick={() => setMobileListOpen((open) => !open)}
            >
              {mobileListOpen ? '正文' : '列表'}
            </button>
          )}
          <div className="min-w-0">
            <h2
              id="chat-skills-title"
              className="m-0 text-lg leading-6 font-semibold tracking-tight"
            >
              Skills
            </h2>
            <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted truncate max-md:hidden">
              内置与个人工作流规范，启用后 aether 按需自动加载
            </p>
          </div>
        </div>
        <div className="flex-none flex items-center gap-2">
          {!authExpired && hasList && (
            <button
              type="button"
              className={`${BTN_SECONDARY_CLASS} min-h-[34px]! px-3! py-1! text-[13px]!`}
              disabled={listResult.waiting}
              onClick={handleRefresh}
            >
              刷新
            </button>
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
              当前会话已过期，请刷新页面或重新登录后查看 Skills。
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={onClose}>
              关闭
            </button>
          </section>
        </div>
      ) : AsyncResult.isInitial(listResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="status"
        >
          <p>正在读取 Skills…</p>
        </div>
      ) : AsyncResult.isFailure(listResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">无法读取 Skills</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              {formatCauseError(listResult.cause, 'Skills 列表加载失败，请稍后重试')}
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={handleRefresh}>
              重新加载
            </button>
          </section>
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex bg-canvas">
          <aside
            className={`flex-none w-[290px] flex flex-col min-h-0 bg-surface-muted border-r border-line ${
              mobileListOpen ? 'max-md:w-full max-md:border-r-0' : 'max-md:hidden'
            }`}
            aria-label="Skills 列表"
          >
            <div className="flex-none px-3 pt-3 pb-2 flex flex-wrap gap-1.5">
              {(
                [
                  { id: 'all', label: `全部 ${skills.length}` },
                  { id: 'personal', label: `个人 ${personalCount}` },
                  { id: 'builtin', label: `内置 ${builtinCount}` },
                  { id: 'disabled', label: `已停用 ${disabledCount}` },
                ] as const
              ).map((tab) => {
                const active = filterKind === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    className={`px-2.5 py-1 rounded-full text-xs font-semibold transition-colors ${
                      active
                        ? 'bg-primary-action text-primary-action-fg'
                        : 'bg-surface border border-line text-ink-secondary hover:text-ink'
                    }`}
                    onClick={() => setFilterKind(tab.id)}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
            <div className="flex-none px-3 pb-3 border-b border-line">
              <input
                type="search"
                className="w-full h-9 px-2.5 py-1.5 border border-line-strong rounded-md bg-canvas text-ink text-[13px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                aria-label="搜索 Skills"
                placeholder="搜索名称、标识或触发说明…"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
              />
            </div>
            <div
              className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2 pt-2.5 pb-4.5 max-md:pb-safe flex flex-col gap-1"
              role="listbox"
              aria-label="Skills"
            >
              {filteredSkills.length === 0 ? (
                <div className="px-3.5 py-5 text-[13px] text-ink-muted text-center">
                  <p className="m-0">
                    {searchText.trim()
                      ? `没有匹配“${searchText.trim()}”的 Skill`
                      : filterKind === 'personal'
                        ? '还没有个人 Skill'
                        : filterKind === 'disabled'
                          ? '没有已停用的 Skill'
                          : '暂无可用 Skill'}
                  </p>
                </div>
              ) : (
                filteredSkills.map((item) => {
                  const isActive = activeSummary?.slug === item.slug;
                  return (
                    <button
                      key={item.slug}
                      type="button"
                      role="option"
                      aria-selected={isActive}
                      className={`w-full flex flex-col gap-1 px-2.5 py-2 border rounded-[10px] text-left transition-colors ${
                        isActive
                          ? 'bg-surface border-line text-ink shadow-row'
                          : 'bg-transparent border-transparent text-ink-secondary hover:bg-quote-surface hover:text-ink'
                      } ${!item.enabled ? 'opacity-65' : ''}`}
                      onClick={() => {
                        setSelectedSlug(item.slug);
                        setMobileListOpen(false);
                      }}
                    >
                      <div className="flex items-center justify-between gap-2 min-w-0">
                        <span className="flex-1 min-w-0 truncate text-[13.5px] font-semibold">
                          {item.name}
                        </span>
                        <span
                          className={`flex-none px-1.5 py-0.5 rounded-full text-[11px] font-semibold ${
                            item.source === 'builtin'
                              ? 'bg-gold-soft text-warning'
                              : 'bg-surface border border-line text-ink-secondary'
                          }`}
                        >
                          {item.source === 'builtin' ? '内置' : '个人'}
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-2 min-w-0">
                        <span className="flex-1 min-w-0 truncate font-mono text-[11.5px] text-ink-muted">
                          {item.slug}
                        </span>
                        {!item.enabled && (
                          <span className="flex-none text-[11px] font-semibold text-ink-muted">
                            已停用
                          </span>
                        )}
                      </div>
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
            aria-label="Skill 详情"
          >
            {!activeSummary ? (
              <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
                <section className="w-[420px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
                  <h3 className="m-0 text-[17px] leading-6 font-semibold">还没有可用 Skill</h3>
                  <p className="m-0 text-sm leading-[22px] text-ink-muted">
                    直接在聊天里让 aether 帮你把常用流程整理为个人 Skill。
                  </p>
                </section>
              </div>
            ) : (
              <SkillDetailView
                token={token}
                summary={activeSummary}
                refreshSignal={refreshSignal}
                onAuthExpired={() => setSubAuthExpired(true)}
              />
            )}
          </section>
        </div>
      )}
    </ModalDialog>
  );
}

// SkillDetailView 按 slug 订阅详情 Atom，只读展示触发说明与 Markdown 渲染正文，并支持一键复制正文。
function SkillDetailView({
  token,
  summary,
  refreshSignal,
  onAuthExpired,
}: {
  token: string;
  summary: SkillSummary;
  refreshSignal: number;
  onAuthExpired: () => void;
}) {
  const detailAtom = skillDetailAtom(`${token}\0${summary.slug}`);
  const detailResult = useAtomValue(detailAtom);
  const refreshDetail = useAtomRefresh(detailAtom);
  const appliedRefresh = useRef(refreshSignal);
  const [copiedSlug, setCopiedSlug] = useState<string | null>(null);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(copyTimer.current), []);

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

  const detail = AsyncResult.isSuccess(detailResult) ? detailResult.value : undefined;
  const copied = copiedSlug === summary.slug;

  const copyContent = async () => {
    if (!detail) return;
    await navigator.clipboard.writeText(detail.content);
    setCopiedSlug(summary.slug);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedSlug(null), 1800);
  };

  return (
    <>
      <div className="flex-none flex flex-wrap items-center justify-between gap-2.5 px-5 py-3 max-md:px-3.5 bg-surface border-b border-line">
        <div className="flex flex-col gap-0.5 min-w-0">
          <div className="flex items-center flex-wrap gap-2 min-w-0">
            <h3 className="m-0 text-[15px] leading-5 font-semibold text-ink break-words">
              {summary.name}
            </h3>
            <span className="font-mono text-xs text-ink-muted">{summary.slug}</span>
            <span
              className={`px-2 py-0.5 rounded-full text-[11px] font-semibold ${
                summary.source === 'builtin'
                  ? 'bg-gold-soft text-warning'
                  : 'bg-surface-muted text-ink-secondary'
              }`}
            >
              {summary.source === 'builtin' ? '内置' : '个人'}
            </span>
            {!summary.enabled && (
              <span className="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-surface-muted text-ink-muted">
                已停用
              </span>
            )}
          </div>
          {summary.updated_at && (
            <span className="text-xs text-ink-muted">
              更新于 {formatUpdatedAt(summary.updated_at)}
            </span>
          )}
        </div>
        <button
          type="button"
          className={`${BTN_SECONDARY_CLASS} flex-none min-h-[32px]! px-3! py-1! text-[13px]!`}
          disabled={!detail}
          onClick={() => void copyContent()}
        >
          {copied ? '已复制' : '复制正文'}
        </button>
      </div>

      <div className="flex-1 min-h-0 overflow-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3 max-md:pt-3.5 max-md:pb-safe">
        <div className="max-w-[780px] mx-auto flex flex-col gap-4">
          <div className="px-4 py-3 border border-line rounded-md bg-surface text-sm leading-6 text-ink-secondary">
            <div className="text-xs font-semibold text-ink-muted mb-1">触发说明</div>
            <p className="m-0 break-words">{summary.description}</p>
          </div>

          {AsyncResult.isInitial(detailResult) ? (
            <div
              className="py-12 flex items-center justify-center text-center text-ink-muted"
              role="status"
            >
              <p>正在读取 Skill 正文…</p>
            </div>
          ) : AsyncResult.isFailure(detailResult) ? (
            <div
              className="py-10 flex items-center justify-center text-center text-ink-muted"
              role="alert"
            >
              <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
                <h3 className="m-0 text-[17px] leading-6 font-semibold">读取失败</h3>
                <p className="m-0 text-sm leading-[22px] text-ink-muted">
                  {formatCauseError(detailResult.cause, '无法读取该 Skill 正文')}
                </p>
                <button type="button" className={BTN_PRIMARY_CLASS} onClick={refreshDetail}>
                  重试
                </button>
              </section>
            </div>
          ) : (
            <article className="px-7 pt-6 pb-8 max-md:px-4.5 max-md:pt-5 max-md:pb-6.5 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card text-[19px] leading-[1.75]">
              <Markdown text={detailResult.value.content} />
            </article>
          )}
        </div>
      </div>
    </>
  );
}
