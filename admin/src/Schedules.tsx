// 本文件实现管理看板「定时安排」只读观测视图：展示全站或单账号的一次性与周期定时安排概览、筛选搜索列表与触发详情。

import { useEffect, useMemo, useState } from 'react';
import { formatNumber, type AdminScheduleItem, type AdminSchedules } from './api.js';
import { CopyButton, Empty } from './ui.js';

type FilterKind = 'all' | 'recurring' | 'once' | 'paused';

// isExpiredPausedOneTime 判断已暂停的一次性安排是否已经过了原定触发时间。
function isExpiredPausedOneTime(item: AdminScheduleItem, nowMs: number): boolean {
  if (!item.paused || item.cron !== null) return false;
  const targetMs = new Date(item.next_run_at).getTime();
  return !Number.isNaN(targetMs) && targetMs <= nowMs;
}

// formatDateTime 将服务端 ISO 时间格式化为完整的本地中文日期时间。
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

// formatShortDateTime 在左侧列表卡片中紧凑展示下次触发时间，当年省略年份。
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

// SchedulesPage 渲染管理看板「定时安排」只读面板：顶部 4 格概览卡 + 主从双栏筛选与详情阅读区。
export function SchedulesPage({
  data,
  selectedUserID,
  notify,
}: {
  data: AdminSchedules;
  selectedUserID: string;
  notify: (message: string) => void;
}) {
  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [searchText, setSearchText] = useState('');
  const [mobileShowDetail, setMobileShowDetail] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());

  // 每 30 秒推进一次倒计时显示，确保停留看板期间“还有多久触发”持续准确。
  useEffect(() => {
    const timer = setInterval(() => setNowMs(Date.now()), 30_000);
    return () => clearInterval(timer);
  }, []);

  const schedules = data.schedules;
  const showUserBadge = selectedUserID === '';

  const stats = useMemo(() => {
    let pausedCount = 0;
    let recurringCount = 0;
    let systemCount = 0;
    let expiredPausedCount = 0;
    let nextActive: AdminScheduleItem | null = null;

    for (const item of schedules) {
      if (item.paused) {
        pausedCount++;
        if (isExpiredPausedOneTime(item, nowMs)) expiredPausedCount++;
      } else if (!nextActive || item.next_run_at < nextActive.next_run_at) {
        nextActive = item;
      }
      if (item.cron !== null) recurringCount++;
      if (item.system_key !== null) systemCount++;
    }

    return {
      totalCount: schedules.length,
      activeCount: schedules.length - pausedCount,
      pausedCount,
      recurringCount,
      onceCount: schedules.length - recurringCount,
      systemCount,
      expiredPausedCount,
      nextActive,
    };
  }, [schedules, nowMs]);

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
        item.username.toLowerCase().includes(query) ||
        (item.cron?.toLowerCase().includes(query) ?? false) ||
        (item.timezone?.toLowerCase().includes(query) ?? false)
      );
    });
  }, [schedules, filterKind, searchText]);

  // 列表刷新后优先保持当前选中项，否则回落到筛选后第一项或全量第一项。
  const activeSchedule = useMemo(() => {
    if (selectedID) {
      const matched = schedules.find((item) => item.id === selectedID);
      if (matched) return matched;
    }
    return filteredSchedules[0] ?? schedules[0] ?? null;
  }, [schedules, filteredSchedules, selectedID]);

  if (schedules.length === 0) {
    return (
      <Empty
        title={selectedUserID ? '该账号暂无定时安排' : '当前还没有定时安排'}
        description="当 Agent 创建一次性提醒、周期巡检或系统预置安排后，这里会自动展示触发规则、倒计时与执行上下文。"
      />
    );
  }

  const filterTabs: readonly { readonly key: FilterKind; readonly label: string }[] = [
    { key: 'all', label: `全部 ${stats.totalCount}` },
    { key: 'recurring', label: `周期 ${stats.recurringCount}` },
    { key: 'once', label: `单次 ${stats.onceCount}` },
    { key: 'paused', label: `暂停 ${stats.pausedCount}` },
  ];

  function handlePickSchedule(id: string) {
    setSelectedID(id);
    setMobileShowDetail(true);
  }

  return (
    <div className="space-y-3">
      {/* 顶部 4 格定时安排概览指标卡 */}
      <section className="grid grid-cols-4 gap-2.5 max-[820px]:grid-cols-2">
        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">生效中</div>
          <div className="mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.activeCount)}
          </div>
          <div
            className="mt-0.5 truncate text-[11.5px] text-ink-muted"
            title={stats.nextActive?.title}
          >
            {stats.nextActive
              ? `最近：${formatRelativeCountdown(stats.nextActive.next_run_at, nowMs)} · ${stats.nextActive.title}`
              : '暂无待触发安排'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">周期安排</div>
          <div className="mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.recurringCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {stats.systemCount > 0 ? `含系统内置 ${stats.systemCount} 项` : '按 Cron 周期触发'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">一次性安排</div>
          <div className="mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.onceCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">到期投递后自动移除</div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">已暂停</div>
          <div
            className={`mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] tabular-nums ${
              stats.pausedCount > 0 ? 'text-gold-fg' : 'text-ink'
            }`}
          >
            {formatNumber(stats.pausedCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {stats.expiredPausedCount > 0
              ? `其中 ${stats.expiredPausedCount} 项一次性时间已过`
              : stats.pausedCount > 0
                ? '暂停期间不会触发'
                : '全部安排均处于启用状态'}
          </div>
        </div>
      </section>

      {/* 主从双栏工作区：窄屏下按 mobileShowDetail 在列表与详情间切换 */}
      <section className="grid grid-cols-[316px_minmax(0,1fr)] items-start gap-3 max-[860px]:grid-cols-1">
        {/* 左侧定时安排筛选与列表 */}
        <aside
          className={`overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            mobileShowDetail ? 'max-[860px]:hidden' : ''
          }`}
          aria-label="定时安排列表"
        >
          <div className="space-y-2 border-b border-line-subtle p-2.5">
            <div className="relative flex items-center">
              <svg
                className="pointer-events-none absolute left-2.5 size-3.5 text-ink-muted"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                <circle cx="11" cy="11" r="8" />
                <path d="m21 21-4.3-4.3" />
              </svg>
              <input
                type="search"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
                placeholder={
                  showUserBadge ? '搜索标题、上下文、Cron 或账号…' : '搜索标题、上下文或 Cron…'
                }
                aria-label="搜索定时安排"
                className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
              />
            </div>

            <div
              className="grid grid-cols-4 gap-[2px] rounded-[9px] border border-card-border bg-tab-track p-[2px]"
              role="tablist"
              aria-label="按触发类型与状态筛选"
            >
              {filterTabs.map((tab) => {
                const active = filterKind === tab.key;
                return (
                  <button
                    key={tab.key}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    onClick={() => setFilterKind(tab.key)}
                    className={`h-[26px] rounded-[6px] px-1 text-[11.5px] font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[120ms] motion-reduce:transition-none ${
                      active
                        ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                        : 'bg-transparent text-ink-muted hover:text-ink'
                    }`}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
          </div>

          <div
            className="max-h-[calc(100vh-290px)] space-y-1 overflow-y-auto p-1.5 max-[860px]:max-h-none"
            role="listbox"
            aria-label="全部定时安排"
          >
            {filteredSchedules.length === 0 ? (
              <div className="px-3 py-10 text-center text-[12.5px] text-ink-muted">
                没有符合当前筛选条件的定时安排
              </div>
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
                    onClick={() => handlePickSchedule(item.id)}
                    className={`relative flex w-full flex-col gap-1.5 rounded-[9px] px-3 py-2.5 text-left transition-[background-color,color] duration-[120ms] motion-reduce:transition-none ${
                      isActive
                        ? 'bg-surface-muted text-ink'
                        : 'bg-transparent text-ink-secondary hover:bg-surface-muted/70 hover:text-ink'
                    } ${item.paused && !isActive ? 'opacity-75' : ''}`}
                  >
                    {isActive ? (
                      <span
                        aria-hidden="true"
                        className="absolute top-[8px] bottom-[8px] left-[2px] w-[2.5px] rounded-full bg-gold"
                      />
                    ) : null}

                    <div className="flex items-start justify-between gap-2">
                      <span className="min-w-0 flex-1 line-clamp-2 text-[13px] leading-[1.4] font-medium text-ink [overflow-wrap:anywhere]">
                        {item.title}
                      </span>
                      <div className="flex shrink-0 items-center gap-1">
                        {item.system_key !== null ? (
                          <span className="rounded-[5px] border border-card-border bg-surface px-[5px] py-[1px] text-[11px] font-medium text-ink-secondary whitespace-nowrap">
                            系统
                          </span>
                        ) : null}
                        {item.paused ? (
                          <span className="rounded-[5px] border border-card-border bg-surface px-[5px] py-[1px] text-[11px] font-medium text-ink-muted whitespace-nowrap">
                            已暂停
                          </span>
                        ) : null}
                        <span
                          className={`rounded-[5px] px-[5px] py-[1px] text-[11px] font-medium whitespace-nowrap ${
                            isRecurring
                              ? 'bg-source-chip-bg text-source-chip-fg'
                              : 'bg-gold-soft text-gold-fg'
                          }`}
                        >
                          {isRecurring ? '周期' : '单次'}
                        </span>
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-2 text-[11.5px] text-ink-muted">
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
                        className={`shrink-0 ${
                          item.paused && isRecurring ? '' : 'font-mono tabular-nums'
                        }`}
                      >
                        {item.paused && isRecurring
                          ? '恢复后重算'
                          : formatShortDateTime(item.next_run_at)}
                      </span>
                    </div>

                    {isRecurring || showUserBadge ? (
                      <div className="flex items-center justify-between gap-2 text-[11px] text-ink-muted">
                        <span className="min-w-0 truncate font-mono">
                          {isRecurring ? `${item.cron} · ${item.timezone ?? 'UTC'}` : '一次性安排'}
                        </span>
                        {showUserBadge ? (
                          <span className="max-w-[110px] shrink-0 truncate rounded-[5px] bg-source-chip-bg px-[6px] py-[1px] text-[11px] font-medium text-source-chip-fg">
                            {item.username}
                          </span>
                        ) : null}
                      </div>
                    ) : null}
                  </button>
                );
              })
            )}
          </div>
        </aside>

        {/* 右侧定时安排只读详情 */}
        <article
          className={`min-w-0 overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            !mobileShowDetail ? 'max-[860px]:hidden' : ''
          }`}
          aria-label="定时安排详情"
        >
          {!activeSchedule ? (
            <div className="px-6 py-16 text-center text-[13px] text-ink-muted">
              从左侧选择一条定时安排查看详情。
            </div>
          ) : (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line-subtle px-4 py-3">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => setMobileShowDetail(false)}
                    className="hidden h-[26px] items-center gap-1 rounded-[6px] border border-card-border px-2 text-[12px] font-medium text-ink-secondary hover:bg-surface-muted hover:text-ink max-[860px]:inline-flex"
                  >
                    ← 列表
                  </button>
                  <span
                    className={`rounded-[6px] px-2 py-[2px] text-[11.5px] font-medium whitespace-nowrap ${
                      activeSchedule.cron !== null
                        ? 'bg-source-chip-bg text-source-chip-fg'
                        : 'bg-gold-soft text-gold-fg'
                    }`}
                  >
                    {activeSchedule.cron !== null ? '周期安排' : '一次性安排'}
                  </span>
                  {activeSchedule.system_key !== null ? (
                    <span className="rounded-[6px] border border-card-border bg-surface-muted px-2 py-[2px] text-[11.5px] font-medium text-ink-secondary whitespace-nowrap">
                      {`系统内置 · ${activeSchedule.system_key}`}
                    </span>
                  ) : null}
                  {activeSchedule.paused ? (
                    <span className="rounded-[6px] border border-card-border bg-surface-muted px-2 py-[2px] text-[11.5px] font-medium text-ink-muted whitespace-nowrap">
                      已暂停
                    </span>
                  ) : null}
                  <span className="truncate text-[12px] text-ink-muted">
                    {activeSchedule.paused
                      ? '已暂停，不会触发'
                      : formatRelativeCountdown(activeSchedule.next_run_at, nowMs)}
                  </span>
                </div>

                <div className="inline-flex shrink-0 items-center gap-1.5">
                  <CopyButton
                    label="ID"
                    value={activeSchedule.id}
                    notify={notify}
                    ariaLabel="复制定时安排 ID"
                  />
                  <CopyButton
                    label="上下文"
                    value={activeSchedule.context}
                    notify={notify}
                    ariaLabel="复制执行上下文"
                  />
                </div>
              </div>

              <div className="space-y-4 px-5 py-4">
                <h3 className="text-[16px] leading-[1.45] font-semibold text-ink [overflow-wrap:anywhere]">
                  {activeSchedule.title}
                </h3>

                <dl className="m-0 grid grid-cols-2 gap-3 rounded-[10px] border border-line-subtle bg-canvas p-3.5 max-[600px]:grid-cols-1">
                  <div className="flex flex-col gap-0.5">
                    <dt className="text-[11.5px] font-medium text-ink-muted">归属账号</dt>
                    <dd className="m-0 truncate text-[13px] font-medium text-ink">
                      {activeSchedule.username}
                    </dd>
                  </div>

                  <div className="flex flex-col gap-0.5">
                    <dt className="text-[11.5px] font-medium text-ink-muted">下次触发</dt>
                    <dd className="m-0 font-mono text-[13px] font-medium text-ink tabular-nums">
                      {activeSchedule.paused ? (
                        <span className="font-sans text-ink-secondary">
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
                    <dt className="text-[11.5px] font-medium text-ink-muted">触发规则</dt>
                    <dd className="m-0 text-[13px] text-ink">
                      {activeSchedule.cron !== null ? (
                        <code className="font-mono font-medium">{activeSchedule.cron}</code>
                      ) : (
                        '一次性（投递后自动移除）'
                      )}
                    </dd>
                  </div>

                  {activeSchedule.timezone !== null ? (
                    <div className="flex flex-col gap-0.5">
                      <dt className="text-[11.5px] font-medium text-ink-muted">执行时区</dt>
                      <dd className="m-0 font-mono text-[13px] text-ink">
                        {activeSchedule.timezone}
                      </dd>
                    </div>
                  ) : null}

                  <div className="col-span-2 flex flex-col gap-0.5 max-[600px]:col-span-1">
                    <dt className="text-[11.5px] font-medium text-ink-muted">创建与更新</dt>
                    <dd className="m-0 text-[12px] leading-[1.5] text-ink-secondary tabular-nums">
                      {`创建于 ${formatDateTime(activeSchedule.created_at)}`}
                      {activeSchedule.updated_at !== activeSchedule.created_at
                        ? ` · 更新于 ${formatDateTime(activeSchedule.updated_at)}`
                        : ''}
                    </dd>
                  </div>
                </dl>

                <section className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <h4 className="m-0 text-[13px] font-semibold text-ink-secondary">执行上下文</h4>
                    <span className="font-mono text-[11.5px] text-ink-muted tabular-nums">
                      {`${formatNumber(activeSchedule.context.length)} 字`}
                    </span>
                  </div>
                  <div className="rounded-[10px] border border-line bg-code-surface px-4 py-3.5 text-[13.5px] leading-[1.7] text-ink whitespace-pre-wrap [overflow-wrap:anywhere]">
                    {activeSchedule.context}
                  </div>
                </section>
              </div>
            </>
          )}
        </article>
      </section>
    </div>
  );
}
