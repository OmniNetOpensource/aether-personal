// 本文件是管理看板根组件：身份认证完全由 Cloudflare Access 托管，顶部提供「运行过程」与「使用统计」双视图切换及账号/时间筛选。

import { useCallback, useEffect, useState } from 'react';
import { useAtom, useAtomMount, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { AnalyticsPage } from './Analytics.js';
import { formatAdminCause } from './api.js';
import {
  activeTabAtom,
  analyticsDataAtom,
  analyticsLoadErrorAtom,
  analyticsRangeAtom,
  authExpiredAtom,
  knownUsersAtom,
  loadEarlierTimelineAtom,
  loadTimelineMessageAtom,
  notifyToastAtom,
  refreshAnalyticsAtom,
  refreshTimelineAtom,
  selectedUserAtom,
  snapshotDataAtom,
  timelineAutoRefreshAtom,
  timelineDataAtom,
  timelineFullItemsAtom,
  timelineLoadErrorAtom,
  toastMessageAtom,
  type AdminTab,
  type AnalyticsRange,
} from './state.js';
import { TimelinePage } from './Timeline.js';
import { Empty } from './ui.js';

const analyticsRangeOptions: readonly { readonly value: AnalyticsRange; readonly label: string }[] =
  [
    { value: '24h', label: '24 小时' },
    { value: '7d', label: '7 天' },
    { value: '30d', label: '30 天' },
  ];

const tabOptions: readonly { readonly value: AdminTab; readonly label: string }[] = [
  { value: 'trace', label: '运行过程' },
  { value: 'analytics', label: '使用统计' },
];

// AdminApp 承载「运行过程」Trace 流与「使用统计」聚合看板，顶栏控件随当前视图切换。
export function AdminApp() {
  useAtomMount(timelineAutoRefreshAtom);

  const [activeTab, setActiveTab] = useAtom(activeTabAtom);
  const [analyticsRange, setAnalyticsRange] = useAtom(analyticsRangeAtom);
  const [selectedUser, setSelectedUser] = useAtom(selectedUserAtom);
  const knownUsers = useAtomValue(knownUsersAtom);
  const snapshot = useAtomValue(snapshotDataAtom);
  const timeline = useAtomValue(timelineDataAtom);
  const fullItems = useAtomValue(timelineFullItemsAtom);
  const timelineLoadError = useAtomValue(timelineLoadErrorAtom);
  const analyticsData = useAtomValue(analyticsDataAtom);
  const analyticsLoadError = useAtomValue(analyticsLoadErrorAtom);
  const authExpired = useAtomValue(authExpiredAtom);
  const toast = useAtomValue(toastMessageAtom);

  const refreshTimelineResult = useAtomValue(refreshTimelineAtom);
  const triggerRefreshTimeline = useAtomSet(refreshTimelineAtom);
  const refreshAnalyticsResult = useAtomValue(refreshAnalyticsAtom);
  const triggerRefreshAnalytics = useAtomSet(refreshAnalyticsAtom);
  const loadEarlier = useAtomSet(loadEarlierTimelineAtom, { mode: 'promiseExit' });
  const loadFullMessage = useAtomSet(loadTimelineMessageAtom, { mode: 'promiseExit' });
  const notify = useAtomSet(notifyToastAtom);

  // 超长内容展开状态属于纯界面记忆，跨 15 秒自动刷新保留。
  const [timelineOpen] = useState(() => new Map<string, boolean>());

  // 切入对应视图或调整账号/时间筛选时立即拉取最新数据。
  useEffect(() => {
    if (activeTab === 'trace') {
      triggerRefreshTimeline(undefined);
    } else {
      triggerRefreshAnalytics(undefined);
    }
  }, [activeTab, selectedUser, analyticsRange, triggerRefreshTimeline, triggerRefreshAnalytics]);

  // handleLoadFull 按条读取时间线全文与截图，成功后按钮自动消失，失败时恢复按钮。
  const handleLoadFull = useCallback(
    async (id: string, button: HTMLButtonElement) => {
      button.disabled = true;
      const exit = await loadFullMessage(id);
      if (Exit.isFailure(exit) && !Cause.hasInterruptsOnly(exit.cause)) {
        notify(formatAdminCause(exit.cause));
        button.disabled = false;
      }
    },
    [loadFullMessage, notify],
  );

  // handleLoadEarlier 向前翻一页时间线，失败时提示并恢复按钮。
  const handleLoadEarlier = useCallback(
    async (button: HTMLButtonElement) => {
      button.disabled = true;
      const exit = await loadEarlier(undefined);
      if (Exit.isFailure(exit) && !Cause.hasInterruptsOnly(exit.cause)) {
        notify(formatAdminCause(exit.cause));
        button.disabled = false;
      }
    },
    [loadEarlier, notify],
  );

  const isAnalytics = activeTab === 'analytics';
  const busy = isAnalytics
    ? AsyncResult.isWaiting(refreshAnalyticsResult)
    : AsyncResult.isWaiting(refreshTimelineResult);
  const loadError = isAnalytics ? analyticsLoadError : timelineLoadError;
  const hasPreviousData = isAnalytics ? Boolean(analyticsData) : Boolean(snapshot);
  const triggerRefresh = isAnalytics
    ? () => triggerRefreshAnalytics(undefined)
    : () => triggerRefreshTimeline(undefined);

  const segmentedShellClass =
    'inline-flex h-[38px] items-center rounded-[10px] border border-card-border bg-surface p-[3px] shadow-card';
  const segmentedItemBaseClass =
    'h-[30px] rounded-[7px] px-3 text-[13px] font-[550] whitespace-nowrap transition-[background-color,color] duration-[140ms] motion-reduce:transition-none';

  return (
    <div className="min-h-screen bg-canvas px-5 pt-6 pb-10 max-[640px]:px-3 max-[640px]:pt-[14px] max-[640px]:pb-8">
      <main className="mx-auto max-w-[1280px]">
        <header className="sticky top-0 z-10 flex flex-wrap items-center justify-between gap-[10px] bg-canvas pt-[10px] pb-4">
          <div className="flex flex-wrap items-center gap-2 max-[640px]:w-full">
            <div className={segmentedShellClass} role="tablist" aria-label="看板视图">
              {tabOptions.map((option) => {
                const selected = activeTab === option.value;
                return (
                  <button
                    key={option.value}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    className={`${segmentedItemBaseClass} ${
                      selected
                        ? 'bg-tab-active-bg text-tab-active-fg'
                        : 'bg-transparent text-ink-secondary hover:text-ink'
                    }`}
                    onClick={() => setActiveTab(option.value)}
                  >
                    {option.label}
                  </button>
                );
              })}
            </div>

            <div className="grid min-w-[168px] items-center max-[640px]:min-w-0 max-[640px]:flex-1">
              <select
                id="user-filter"
                className="col-start-1 row-start-1 h-[38px] w-full min-w-0 cursor-pointer appearance-none rounded-[10px] border border-card-border bg-surface py-0 pr-[34px] pl-[13px] text-[13.5px] font-[550] text-ink shadow-card hover:border-line-strong"
                aria-label="选择账号"
                value={selectedUser}
                onChange={(event) => setSelectedUser(event.target.value)}
              >
                <option value="">{isAnalytics ? '全部账号' : '选择账号'}</option>
                {[...knownUsers].map(([id, username]) => (
                  <option key={id} value={id}>
                    {username}
                  </option>
                ))}
              </select>
              <svg
                className="pointer-events-none col-start-1 row-start-1 mr-[11px] h-[5px] w-[10px] justify-self-end text-ink-muted"
                viewBox="0 0 10 5"
                fill="currentColor"
                aria-hidden="true"
              >
                <path d="M0 0L5 5L10 0Z" />
              </svg>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 max-[640px]:w-full max-[640px]:justify-between">
            {isAnalytics ? (
              <div className={segmentedShellClass} role="group" aria-label="统计时间范围">
                {analyticsRangeOptions.map((option) => {
                  const pressed = analyticsRange === option.value;
                  return (
                    <button
                      key={option.value}
                      type="button"
                      aria-pressed={pressed}
                      className={`${segmentedItemBaseClass} ${
                        pressed
                          ? 'bg-tab-active-bg text-tab-active-fg'
                          : 'bg-transparent text-ink-secondary hover:text-ink'
                      }`}
                      onClick={() => setAnalyticsRange(option.value)}
                    >
                      {option.label}
                    </button>
                  );
                })}
              </div>
            ) : null}

            <button
              type="button"
              className="inline-flex h-[38px] items-center gap-[6px] whitespace-nowrap rounded-[10px] border border-card-border bg-surface px-[14px] text-[13px] font-[550] text-ink-secondary shadow-card transition-[background-color,color,border-color] duration-[140ms] hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
              disabled={busy}
              onClick={triggerRefresh}
            >
              <span
                className={
                  busy
                    ? 'inline-block leading-none animate-spin motion-reduce:animate-none'
                    : 'inline-block leading-none'
                }
                aria-hidden="true"
              >
                ↻
              </span>
              {busy ? '更新中' : '刷新'}
            </button>
          </div>
        </header>

        {loadError ? (
          <div
            className="mb-[14px] flex flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-[10px] bg-error-soft px-[14px] py-[11px] text-[13px] leading-[1.6] text-error"
            role="alert"
          >
            <span>{`${loadError}${hasPreviousData ? ' 当前保留上次成功的数据。' : ''}`}</span>
            {authExpired ? (
              <button
                type="button"
                className="inline-flex items-center bg-transparent py-[2px] text-[12.5px] font-semibold text-error hover:underline"
                onClick={() => window.location.reload()}
              >
                刷新页面
              </button>
            ) : null}
          </div>
        ) : null}

        <div aria-live="polite">
          {isAnalytics ? (
            !analyticsData ? (
              loadError ? (
                <Empty
                  title={authExpired ? '需要重新验证身份' : '暂时没有读取到使用统计'}
                  description={
                    authExpired
                      ? '点击上方「刷新页面」通过 Cloudflare Access 重新认证。'
                      : '恢复连接后点击右上角刷新。'
                  }
                />
              ) : (
                <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
                  正在读取使用统计…
                </div>
              )
            ) : (
              <AnalyticsPage
                report={analyticsData}
                range={analyticsRange}
                selectedUserID={selectedUser}
                selectedUsername={knownUsers.get(selectedUser) ?? ''}
                onSelectUser={setSelectedUser}
              />
            )
          ) : !snapshot ? (
            loadError ? (
              <Empty
                title={authExpired ? '需要重新验证身份' : '暂时没有读取到数据'}
                description={
                  authExpired
                    ? '点击上方「刷新页面」通过 Cloudflare Access 重新认证。'
                    : '恢复连接后点击右上角刷新。'
                }
              />
            ) : (
              <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
                正在读取运行数据…
              </div>
            )
          ) : (
            <TimelinePage
              user={selectedUser}
              timeline={timeline}
              openState={timelineOpen}
              fullItems={fullItems}
              onLoadFull={(id, button) => void handleLoadFull(id, button)}
              onLoadEarlier={(button) => void handleLoadEarlier(button)}
              notify={notify}
            />
          )}
        </div>
      </main>

      <div
        id="toast"
        role="status"
        aria-live="polite"
        className={`pointer-events-none fixed bottom-6 left-1/2 z-50 max-w-[90vw] -translate-x-1/2 rounded-[9px] bg-forest px-[18px] py-[10px] text-[12.5px] leading-[1.6] text-on-forest shadow-lg shadow-forest-deep/15 transition-opacity duration-[160ms] dark:shadow-black/40 motion-reduce:transition-none ${toast ? 'opacity-100' : 'opacity-0'}`}
      >
        {toast}
      </div>
    </div>
  );
}
