// 本文件实现聊天页内的只读定时安排（schedule）看板弹窗：支持筛选与搜索安排、查看触发规则与上下文以及复制内容。

import { useEffect, useMemo, useRef, useState } from 'react';
import { useAtomRefresh, useAtomValue } from '@effect/atom-react';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError, isAuthFailure } from '../../../lib/errors.js';
import type { ScheduleItem } from '../../../lib/schedules.js';
import { schedulesAtom } from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';

type FilterKind = 'all' | 'recurring' | 'once' | 'paused';

const emptySchedules: readonly ScheduleItem[] = [];

// isExpiredPausedOneTime 判断一条已暂停的一次性安排是否已经过了原定触发时间。
function isExpiredPausedOneTime(item: ScheduleItem, nowMs: number): boolean {
  if (!item.paused || item.cron !== null) return false;
  const targetMs = new Date(item.next_run_at).getTime();
  return !Number.isNaN(targetMs) && targetMs <= nowMs;
}

// formatDateTime 将服务端 ISO 时间格式化为本地清晰中文时间。
function formatDateTime(iso: string): string {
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

// formatShortDateTime 用于左侧卡片紧凑展示下次触发时间。
function formatShortDateTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  return date.toLocaleString('zh-CN', {
    year: sameYear ? undefined : 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

// formatRelativeCountdown 计算下次触发时间相对于当前时刻的可读倒计时。
function formatRelativeCountdown(iso: string, nowMs: number): string {
  const targetMs = new Date(iso).getTime();
  if (Number.isNaN(targetMs)) return '';
  const diffSeconds = Math.round((targetMs - nowMs) / 1000);
  if (diffSeconds <= 30) return '即将触发';
  if (diffSeconds < 3600) return `${Math.ceil(diffSeconds / 60)} 分钟后`;
  const hours = Math.floor(diffSeconds / 3600);
  const minutes = Math.floor((diffSeconds % 3600) / 60);
  if (hours < 24) {
    return minutes > 0 ? `${hours} 小时 ${minutes} 分钟后` : `${hours} 小时后`;
  }
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours > 0 ? `${days} 天 ${remHours} 小时后` : `${days} 天后`;
}

// ChatSchedules 在聊天页内以双栏只读模态框展示当前账号的全部定时安排，支持筛选、搜索与详情阅读。
export function ChatSchedules({ token, onClose }: { token: string; onClose: () => void }) {
  const listAtom = schedulesAtom(token);
  const schedulesResult = useAtomValue(listAtom);
  const refreshSchedules = useAtomRefresh(listAtom);

  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [searchText, setSearchText] = useState('');
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [copiedContextID, setCopiedContextID] = useState<string | null>(null);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // 每 30 秒推进一次倒计时显示，确保打开看板期间“还有多久触发”持续准确。
  useEffect(() => {
    const timer = setInterval(() => setNowMs(Date.now()), 30000);
    return () => {
      clearInterval(timer);
      clearTimeout(copyTimer.current);
    };
  }, []);

  const authExpired =
    AsyncResult.isFailure(schedulesResult) && isAuthFailure(schedulesResult.cause);

  const schedules = AsyncResult.isSuccess(schedulesResult)
    ? schedulesResult.value.schedules
    : emptySchedules;

  const pausedCount = useMemo(() => schedules.filter((item) => item.paused).length, [schedules]);
  const activeCount = schedules.length - pausedCount;
  const recurringCount = useMemo(
    () => schedules.filter((item) => item.cron !== null).length,
    [schedules],
  );
  const onceCount = schedules.length - recurringCount;

  const filteredSchedules = useMemo(() => {
    const query = searchText.trim().toLowerCase();
    return schedules.filter((item) => {
      if (filterKind === 'recurring' && item.cron === null) return false;
      if (filterKind === 'once' && item.cron !== null) return false;
      if (filterKind === 'paused' && !item.paused) return false;
      if (!query) return true;
      return (
        item.title.toLowerCase().includes(query) ||
        item.context.toLowerCase().includes(query) ||
        (item.cron?.toLowerCase().includes(query) ?? false) ||
        (item.timezone?.toLowerCase().includes(query) ?? false)
      );
    });
  }, [schedules, filterKind, searchText]);

  // 列表更新后优先停留在当前选中的安排，否则回落到筛选后第一项或全部第一项。
  const activeSchedule = useMemo(() => {
    if (selectedID) {
      const matched = schedules.find((item) => item.id === selectedID);
      if (matched) return matched;
    }
    return filteredSchedules[0] ?? schedules[0] ?? null;
  }, [schedules, filteredSchedules, selectedID]);

  const handleRefresh = () => {
    setNowMs(Date.now());
    refreshSchedules();
  };

  const handleCopyContext = async (item: ScheduleItem) => {
    await navigator.clipboard.writeText(item.context);
    setCopiedContextID(item.id);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedContextID(null), 1800);
  };

  const hasLoaded = AsyncResult.isSuccess(schedulesResult);
  const hasSchedules = hasLoaded && schedules.length > 0;

  return (
    <ModalDialog
      open
      className={`${DIALOG_SURFACE_CLASS} flex flex-col w-[min(1040px,calc(100vw-48px))] h-app-dialog max-w-none max-h-none text-sm leading-5 max-md:w-full max-md:h-app-screen max-md:m-0 max-md:border-0 max-md:rounded-none`}
      ariaLabelledBy="chat-schedules-title"
      onClose={onClose}
    >
      <header className="flex-none flex items-center justify-between gap-3 px-5 pt-4 pb-3.5 border-b border-line bg-surface max-md:px-3.5 max-md:pt-safe max-md:pb-3">
        <div className="flex items-center gap-2 min-w-0">
          {!authExpired && hasSchedules && (
            <button
              type="button"
              className={`${BTN_SECONDARY_CLASS} md:hidden min-h-[34px]! px-3! py-1! text-[14px]!`}
              aria-label={mobileListOpen ? '返回详情' : '展开安排列表'}
              aria-expanded={mobileListOpen}
              onClick={() => setMobileListOpen((open) => !open)}
            >
              {mobileListOpen ? '详情' : '列表'}
            </button>
          )}
          <div className="min-w-0">
            <h2
              id="chat-schedules-title"
              className="m-0 text-lg leading-6 font-semibold tracking-tight"
            >
              定时安排
            </h2>
            <p className="mt-0.5 text-[14px] leading-[20px] text-ink-muted truncate max-md:hidden">
              {hasSchedules
                ? pausedCount > 0
                  ? `生效中 ${activeCount} 项 · 已暂停 ${pausedCount} 项 · ${recurringCount} 项周期 · ${onceCount} 项一次性`
                  : `当前生效 ${activeCount} 项 · ${recurringCount} 项周期 · ${onceCount} 项一次性`
                : '查看 aether 的一次性与周期定时安排'}
            </p>
          </div>
        </div>

        <div className="flex-none flex items-center gap-2">
          {!authExpired && hasLoaded && (
            <button
              type="button"
              className={`${BTN_SECONDARY_CLASS} min-h-[34px]! px-3! py-1! text-[14px]!`}
              disabled={schedulesResult.waiting}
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
            <h3 className="m-0 text-[19px] leading-7 font-semibold">登录已失效</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              当前会话已过期，请刷新页面或重新登录后查看定时安排。
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={onClose}>
              关闭
            </button>
          </section>
        </div>
      ) : AsyncResult.isInitial(schedulesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="status"
        >
          <p>正在读取定时安排…</p>
        </div>
      ) : AsyncResult.isFailure(schedulesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[19px] leading-7 font-semibold">无法读取定时安排</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              {formatCauseError(schedulesResult.cause, '定时安排加载失败，请稍后重试')}
            </p>
            <button type="button" className={BTN_PRIMARY_CLASS} onClick={handleRefresh}>
              重新加载
            </button>
          </section>
        </div>
      ) : !hasSchedules ? (
        <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
          <section className="w-[420px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[19px] leading-7 font-semibold">还没有定时安排</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              到期时 aether 会自动收到保存的上下文并执行提醒、巡检或周期总结；直接在聊天里告诉
              aether 即可创建。
            </p>
          </section>
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex bg-canvas">
          <aside
            className={`flex-none w-[310px] flex flex-col min-h-0 bg-surface-muted border-r border-line ${
              mobileListOpen ? 'max-md:w-full max-md:border-r-0' : 'max-md:hidden'
            }`}
            aria-label="定时安排列表"
          >
            <div className="flex-none px-3 pt-3 pb-2.5 border-b border-line flex flex-col gap-2.5">
              <div
                className="grid grid-cols-4 gap-1 p-1 rounded-md bg-canvas border border-line"
                role="tablist"
                aria-label="按触发类型与状态筛选"
              >
                {(
                  [
                    { key: 'all', label: `全部 ${schedules.length}` },
                    { key: 'recurring', label: `周期 ${recurringCount}` },
                    { key: 'once', label: `单次 ${onceCount}` },
                    { key: 'paused', label: `暂停 ${pausedCount}` },
                  ] as const
                ).map((tab) => {
                  const active = filterKind === tab.key;
                  return (
                    <button
                      key={tab.key}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      className={`h-7 px-1.5 rounded-sm text-xs font-medium whitespace-nowrap transition-colors ${
                        active
                          ? 'bg-surface text-ink font-semibold shadow-row'
                          : 'bg-transparent text-ink-muted hover:text-ink'
                      }`}
                      onClick={() => setFilterKind(tab.key)}
                    >
                      {tab.label}
                    </button>
                  );
                })}
              </div>
              <input
                type="search"
                className="w-full h-10 px-2.5 py-1.5 border border-line-strong rounded-md bg-canvas text-ink text-[16px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                aria-label="搜索定时安排"
                placeholder="搜索标题、上下文或 Cron…"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
              />
            </div>

            <div
              className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2.5 pt-2.5 pb-4.5 max-md:pb-safe flex flex-col gap-1.5"
              role="listbox"
              aria-label="全部定时安排"
            >
              {filteredSchedules.length === 0 ? (
                <p className="px-3.5 py-5 text-[14.5px] text-ink-muted text-center">
                  没有符合当前筛选条件的定时安排
                </p>
              ) : (
                filteredSchedules.map((item) => {
                  const isActive = activeSchedule?.id === item.id;
                  const isRecurring = item.cron !== null;
                  const expiredPaused = isExpiredPausedOneTime(item, nowMs);
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="option"
                      aria-selected={isActive}
                      className={`w-full flex flex-col gap-1.5 px-3 py-2.5 border rounded-md text-left transition-colors ${
                        isActive
                          ? 'bg-surface border-line text-ink shadow-row'
                          : 'bg-transparent border-transparent text-ink-secondary hover:bg-quote-surface hover:text-ink'
                      } ${item.paused && !isActive ? 'opacity-75' : ''}`}
                      onClick={() => {
                        setSelectedID(item.id);
                        setMobileListOpen(false);
                      }}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <span className="flex-1 min-w-0 text-[15px] leading-[22px] font-semibold text-ink break-words line-clamp-2">
                          {item.title}
                        </span>
                        <div className="flex-none flex items-center gap-1">
                          {item.system_key !== null && (
                            <span className="px-1.5 py-0.5 rounded-xs border border-line bg-canvas text-ink-secondary text-[12px] font-medium leading-4 whitespace-nowrap">
                              系统
                            </span>
                          )}
                          {item.paused && (
                            <span className="px-1.5 py-0.5 rounded-xs border border-line bg-canvas text-ink-muted text-[12px] font-semibold leading-4 whitespace-nowrap">
                              已暂停
                            </span>
                          )}
                          <span
                            className={`px-1.5 py-0.5 rounded-xs text-[12px] font-semibold leading-4 whitespace-nowrap ${
                              isRecurring
                                ? 'bg-surface-muted text-accent-text'
                                : 'bg-gold-soft text-warning'
                            }`}
                          >
                            {isRecurring ? '周期' : '单次'}
                          </span>
                        </div>
                      </div>
                      <div className="flex items-center justify-between gap-2 text-xs text-ink-muted">
                        <span
                          className={`truncate ${item.paused ? 'text-ink-muted' : 'font-medium text-ink-secondary'}`}
                        >
                          {item.paused
                            ? expiredPaused
                              ? '已暂停 · 原定时间已过'
                              : '已暂停'
                            : formatRelativeCountdown(item.next_run_at, nowMs)}
                        </span>
                        <span
                          className={`flex-none text-[12.5px] ${
                            item.paused && isRecurring ? '' : 'font-mono tabular-nums'
                          }`}
                        >
                          {item.paused && isRecurring
                            ? '恢复后重算'
                            : formatShortDateTime(item.next_run_at)}
                        </span>
                      </div>
                      {isRecurring && (
                        <div className="font-mono text-[12.5px] text-ink-muted truncate">
                          {item.cron} · {item.timezone}
                        </div>
                      )}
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
            aria-label="定时安排详情"
          >
            {!activeSchedule ? (
              <div className="flex-1 min-h-0 flex items-center justify-center p-7 text-center text-ink-muted">
                <p>从左侧选择一条定时安排查看详情</p>
              </div>
            ) : (
              <>
                <div className="flex-none flex items-center justify-between gap-3 px-5 py-2.5 max-md:px-3.5 bg-surface border-b border-line">
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`flex-none px-2 py-0.5 rounded-xs text-xs font-semibold whitespace-nowrap ${
                        activeSchedule.cron !== null
                          ? 'bg-surface-muted text-accent-text'
                          : 'bg-gold-soft text-warning'
                      }`}
                    >
                      {activeSchedule.cron !== null ? '周期安排' : '一次性安排'}
                    </span>
                    {activeSchedule.system_key !== null && (
                      <span className="flex-none px-2 py-0.5 rounded-xs border border-line bg-canvas text-ink-secondary text-xs font-medium whitespace-nowrap">
                        系统内置
                      </span>
                    )}
                    {activeSchedule.paused && (
                      <span className="flex-none px-2 py-0.5 rounded-xs border border-line bg-canvas text-ink-muted text-xs font-semibold whitespace-nowrap">
                        已暂停
                      </span>
                    )}
                    <span className="text-xs text-ink-muted truncate">
                      {activeSchedule.paused
                        ? '已暂停，不会触发'
                        : formatRelativeCountdown(activeSchedule.next_run_at, nowMs)}
                    </span>
                  </div>
                </div>

                <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3.5 max-md:pt-4 max-md:pb-safe">
                  <article className="max-w-[780px] mx-auto px-7 pt-6 pb-7 max-md:px-4.5 max-md:pt-5 max-md:pb-6 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card flex flex-col gap-5">
                    <h3 className="m-0 text-xl leading-7 font-semibold text-ink break-words">
                      {activeSchedule.title}
                    </h3>

                    <dl className="m-0 grid grid-cols-2 max-sm:grid-cols-1 gap-3 p-4 rounded-md bg-canvas border border-line">
                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">下次触发</dt>
                        <dd className="m-0 font-mono text-[15px] font-semibold text-ink tabular-nums">
                          {activeSchedule.paused ? (
                            <span className="font-sans font-medium text-ink-secondary">
                              {activeSchedule.cron !== null
                                ? '已暂停（恢复后按 Cron 重算）'
                                : isExpiredPausedOneTime(activeSchedule, nowMs)
                                  ? `已暂停（原定 ${formatDateTime(activeSchedule.next_run_at)} 已过）`
                                  : `已暂停（原定 ${formatDateTime(activeSchedule.next_run_at)}）`}
                            </span>
                          ) : (
                            formatDateTime(activeSchedule.next_run_at)
                          )}
                        </dd>
                      </div>

                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">触发规则</dt>
                        <dd className="m-0 text-[15px] text-ink">
                          {activeSchedule.cron !== null ? (
                            <code className="font-mono font-semibold">{activeSchedule.cron}</code>
                          ) : (
                            '一次性（投递后自动移除）'
                          )}
                        </dd>
                      </div>

                      {activeSchedule.timezone !== null && (
                        <div className="flex flex-col gap-0.5">
                          <dt className="text-xs font-medium text-ink-muted">执行时区</dt>
                          <dd className="m-0 font-mono text-[15px] text-ink">
                            {activeSchedule.timezone}
                          </dd>
                        </div>
                      )}

                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">创建与更新</dt>
                        <dd className="m-0 text-xs leading-5 text-ink-secondary tabular-nums">
                          创建于 {formatDateTime(activeSchedule.created_at)}
                          {activeSchedule.updated_at !== activeSchedule.created_at &&
                            ` · 更新于 ${formatDateTime(activeSchedule.updated_at)}`}
                        </dd>
                      </div>
                    </dl>

                    <section className="flex flex-col gap-2">
                      <div className="flex items-center justify-between gap-2">
                        <h4 className="m-0 text-[14.5px] font-semibold text-ink-secondary">
                          执行上下文
                        </h4>
                        <button
                          type="button"
                          className={`${BTN_SECONDARY_CLASS} min-h-[30px]! px-2.5! py-0.5! text-xs!`}
                          onClick={() => void handleCopyContext(activeSchedule)}
                        >
                          {copiedContextID === activeSchedule.id ? '已复制' : '复制内容'}
                        </button>
                      </div>
                      <div className="px-4 py-3.5 rounded-md border border-line bg-canvas text-[16px] leading-[26px] text-ink whitespace-pre-wrap break-words">
                        {activeSchedule.context}
                      </div>
                    </section>
                  </article>
                </div>
              </>
            )}
          </section>
        </div>
      )}
    </ModalDialog>
  );
}
