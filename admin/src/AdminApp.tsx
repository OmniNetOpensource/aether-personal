// 本文件是管理看板根组件：身份认证完全由 Cloudflare Access 托管，顶部提供「使用统计」「运行过程」「记忆」「Skills」「系统提示词」与「Collector」六视图切换及账号/时间筛选。

import { useCallback, useEffect, useState } from 'react';
import { useAtom, useAtomMount, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { AnalyticsPage } from './Analytics.js';
import { formatAdminCause } from './api.js';
import { CollectorPage } from './Collector.js';
import { MemoriesPage } from './Memories.js';
import { SkillsPage } from './Skills.js';
import { SystemPromptPage } from './SystemPrompt.js';
import {
  activeTabAtom,
  analyticsDataAtom,
  analyticsLoadErrorAtom,
  analyticsRangeAtom,
  authExpiredAtom,
  collectorDataAtom,
  collectorLoadErrorAtom,
  collectorQueryAtom,
  collectorSourceAtom,
  collectorStatusAtom,
  knownUsersAtom,
  loadEarlierCollectorAtom,
  loadEarlierTimelineAtom,
  loadTimelineMessageAtom,
  memoryFileDataAtom,
  memoryFileLoadErrorAtom,
  memoryListDataAtom,
  memoryListLoadErrorAtom,
  notifyToastAtom,
  refreshAnalyticsAtom,
  refreshCollectorAtom,
  refreshMemoriesAtom,
  refreshSkillsAtom,
  refreshSystemPromptAtom,
  refreshTimelineAtom,
  selectedCollectorEventIDAtom,
  selectedMemoryPathAtom,
  selectedSkillSlugAtom,
  selectedUserAtom,
  selectMemoryFileAtom,
  selectSkillAtom,
  skillDetailDataAtom,
  skillDetailLoadErrorAtom,
  skillListDataAtom,
  skillListLoadErrorAtom,
  snapshotDataAtom,
  systemPromptDataAtom,
  systemPromptLoadErrorAtom,
  timelineAutoRefreshAtom,
  timelineDataAtom,
  timelineFullItemsAtom,
  timelineLoadErrorAtom,
  toastMessageAtom,
  type AdminTab,
  type AnalyticsRange,
} from './state.js';
import { TimelinePage } from './Timeline.js';
import { useTheme } from './theme.js';
import { Empty } from './ui.js';

const analyticsRangeOptions: readonly { readonly value: AnalyticsRange; readonly label: string }[] =
  [
    { value: '24h', label: '24h' },
    { value: '7d', label: '7 天' },
    { value: '30d', label: '30 天' },
  ];

const tabOptions: readonly { readonly value: AdminTab; readonly label: string }[] = [
  { value: 'analytics', label: '使用统计' },
  { value: 'trace', label: '运行过程' },
  { value: 'memory', label: '记忆' },
  { value: 'skills', label: 'Skills' },
  { value: 'prompt', label: '系统提示词' },
  { value: 'collector', label: 'Collector' },
];

// AdminApp 承载「使用统计」「运行过程」「记忆」「Skills」「系统提示词」与「Collector」六视图，顶栏控件随当前视图切换。
export function AdminApp() {
  useAtomMount(timelineAutoRefreshAtom);

  const { theme, toggle: toggleTheme } = useTheme();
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
  const memoryListData = useAtomValue(memoryListDataAtom);
  const memoryListLoadError = useAtomValue(memoryListLoadErrorAtom);
  const selectedMemoryPath = useAtomValue(selectedMemoryPathAtom);
  const memoryFileData = useAtomValue(memoryFileDataAtom);
  const memoryFileLoadError = useAtomValue(memoryFileLoadErrorAtom);
  const skillListData = useAtomValue(skillListDataAtom);
  const skillListLoadError = useAtomValue(skillListLoadErrorAtom);
  const selectedSkillSlug = useAtomValue(selectedSkillSlugAtom);
  const skillDetailData = useAtomValue(skillDetailDataAtom);
  const skillDetailLoadError = useAtomValue(skillDetailLoadErrorAtom);
  const systemPromptData = useAtomValue(systemPromptDataAtom);
  const systemPromptLoadError = useAtomValue(systemPromptLoadErrorAtom);
  const [collectorStatus, setCollectorStatus] = useAtom(collectorStatusAtom);
  const [collectorSource, setCollectorSource] = useAtom(collectorSourceAtom);
  const [collectorQuery, setCollectorQuery] = useAtom(collectorQueryAtom);
  const [selectedCollectorEventID, setSelectedCollectorEventID] = useAtom(
    selectedCollectorEventIDAtom,
  );
  const collectorData = useAtomValue(collectorDataAtom);
  const collectorLoadError = useAtomValue(collectorLoadErrorAtom);
  const authExpired = useAtomValue(authExpiredAtom);
  const toast = useAtomValue(toastMessageAtom);

  const refreshTimelineResult = useAtomValue(refreshTimelineAtom);
  const triggerRefreshTimeline = useAtomSet(refreshTimelineAtom);
  const refreshAnalyticsResult = useAtomValue(refreshAnalyticsAtom);
  const triggerRefreshAnalytics = useAtomSet(refreshAnalyticsAtom);
  const refreshMemoriesResult = useAtomValue(refreshMemoriesAtom);
  const triggerRefreshMemories = useAtomSet(refreshMemoriesAtom);
  const selectMemoryFileResult = useAtomValue(selectMemoryFileAtom);
  const triggerSelectMemoryFile = useAtomSet(selectMemoryFileAtom);
  const refreshSkillsResult = useAtomValue(refreshSkillsAtom);
  const triggerRefreshSkills = useAtomSet(refreshSkillsAtom);
  const selectSkillResult = useAtomValue(selectSkillAtom);
  const triggerSelectSkill = useAtomSet(selectSkillAtom);
  const refreshSystemPromptResult = useAtomValue(refreshSystemPromptAtom);
  const triggerRefreshSystemPrompt = useAtomSet(refreshSystemPromptAtom);
  const refreshCollectorResult = useAtomValue(refreshCollectorAtom);
  const triggerRefreshCollector = useAtomSet(refreshCollectorAtom);
  const loadEarlierCollector = useAtomSet(loadEarlierCollectorAtom, { mode: 'promiseExit' });
  const loadEarlier = useAtomSet(loadEarlierTimelineAtom, { mode: 'promiseExit' });
  const loadFullMessage = useAtomSet(loadTimelineMessageAtom, { mode: 'promiseExit' });
  const notify = useAtomSet(notifyToastAtom);

  // 超长内容展开状态属于纯界面记忆，跨 15 秒自动刷新保留。
  const [timelineOpen] = useState(() => new Map<string, boolean>());

  // 切入对应视图或调整账号/时间/采集筛选时立即拉取最新数据。
  useEffect(() => {
    if (activeTab === 'trace') {
      triggerRefreshTimeline(undefined);
    } else if (activeTab === 'memory') {
      triggerRefreshMemories(undefined);
    } else if (activeTab === 'skills') {
      triggerRefreshSkills(undefined);
    } else if (activeTab === 'prompt') {
      triggerRefreshSystemPrompt(undefined);
    } else if (activeTab === 'collector') {
      triggerRefreshCollector(undefined);
    } else {
      triggerRefreshAnalytics(undefined);
    }
  }, [
    activeTab,
    selectedUser,
    analyticsRange,
    collectorStatus,
    collectorSource,
    collectorQuery,
    triggerRefreshTimeline,
    triggerRefreshMemories,
    triggerRefreshSkills,
    triggerRefreshSystemPrompt,
    triggerRefreshCollector,
    triggerRefreshAnalytics,
  ]);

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

  // handleLoadEarlierCollector 向后追加一页更早的采集事件，失败时提示并恢复按钮。
  const handleLoadEarlierCollector = useCallback(
    async (button: HTMLButtonElement) => {
      button.disabled = true;
      const exit = await loadEarlierCollector(undefined);
      if (Exit.isFailure(exit) && !Cause.hasInterruptsOnly(exit.cause)) {
        notify(formatAdminCause(exit.cause));
      }
      button.disabled = false;
    },
    [loadEarlierCollector, notify],
  );

  const isAnalytics = activeTab === 'analytics';
  const isMemory = activeTab === 'memory';
  const isSkills = activeTab === 'skills';
  const isPrompt = activeTab === 'prompt';
  const isCollector = activeTab === 'collector';
  const busy = isAnalytics
    ? AsyncResult.isWaiting(refreshAnalyticsResult)
    : isMemory
      ? AsyncResult.isWaiting(refreshMemoriesResult)
      : isSkills
        ? AsyncResult.isWaiting(refreshSkillsResult)
        : isPrompt
          ? AsyncResult.isWaiting(refreshSystemPromptResult)
          : isCollector
            ? AsyncResult.isWaiting(refreshCollectorResult)
            : AsyncResult.isWaiting(refreshTimelineResult);
  const loadError = isAnalytics
    ? analyticsLoadError
    : isMemory
      ? memoryListLoadError
      : isSkills
        ? skillListLoadError
        : isPrompt
          ? systemPromptLoadError
          : isCollector
            ? collectorLoadError
            : timelineLoadError;
  const hasPreviousData = isAnalytics
    ? Boolean(analyticsData)
    : isMemory
      ? Boolean(memoryListData)
      : isSkills
        ? Boolean(skillListData)
        : isPrompt
          ? Boolean(systemPromptData)
          : isCollector
            ? Boolean(collectorData)
            : Boolean(snapshot);
  const triggerRefresh = isAnalytics
    ? () => triggerRefreshAnalytics(undefined)
    : isMemory
      ? () => triggerRefreshMemories(undefined)
      : isSkills
        ? () => triggerRefreshSkills(undefined)
        : isPrompt
          ? () => triggerRefreshSystemPrompt(undefined)
          : isCollector
            ? () => triggerRefreshCollector(undefined)
            : () => triggerRefreshTimeline(undefined);

  const segmentedShellClass =
    'inline-flex h-[34px] items-center gap-[2px] rounded-[10px] border border-card-border bg-tab-track p-[3px]';
  const segmentedItemBaseClass =
    'h-[26px] rounded-[7px] px-[11px] text-[12.5px] font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] motion-reduce:transition-none';

  return (
    <div className="min-h-screen bg-canvas px-5 pt-4 pb-10 max-[640px]:px-3 max-[640px]:pt-3 max-[640px]:pb-8">
      <main className="mx-auto max-w-[1280px]">
        <header className="sticky top-0 z-10 mb-1 flex flex-wrap items-center justify-between gap-[10px] border-b border-line-subtle bg-canvas/95 py-3 backdrop-blur-xs">
          <div className="flex flex-wrap items-center gap-2.5 max-[640px]:w-full">
            <div className="mr-1 inline-flex items-center gap-2 select-none">
              <img
                src="/app-icon.png"
                alt=""
                aria-hidden="true"
                className="size-6 rounded-[6px] object-cover shadow-xs"
              />
              <span className="text-[14.5px] font-semibold tracking-[-0.02em] text-ink">
                aether
              </span>
            </div>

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
                        ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                        : 'bg-transparent text-ink-muted hover:text-ink'
                    }`}
                    onClick={() => setActiveTab(option.value)}
                  >
                    {option.label}
                  </button>
                );
              })}
            </div>

            <div className="grid min-w-[144px] items-center max-[640px]:min-w-0 max-[640px]:flex-1">
              <select
                id="user-filter"
                className="col-start-1 row-start-1 h-[34px] w-full min-w-0 cursor-pointer appearance-none rounded-[10px] border border-card-border bg-surface py-0 pr-8 pl-3 text-[12.5px] font-medium text-ink shadow-card transition-[border-color] duration-[140ms] hover:border-line-strong motion-reduce:transition-none"
                aria-label="选择账号"
                value={selectedUser}
                onChange={(event) => setSelectedUser(event.target.value)}
              >
                <option value="">
                  {isAnalytics || isCollector
                    ? '全部账号'
                    : isPrompt
                      ? '默认（不限账号）'
                      : '选择账号'}
                </option>
                {[...knownUsers].map(([id, username]) => (
                  <option key={id} value={id}>
                    {username}
                  </option>
                ))}
              </select>
              <svg
                className="pointer-events-none col-start-1 row-start-1 mr-[10px] size-3.5 justify-self-end text-ink-muted"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                <path d="m6 9 6 6 6-6" />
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
                          ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                          : 'bg-transparent text-ink-muted hover:text-ink'
                      }`}
                      onClick={() => setAnalyticsRange(option.value)}
                    >
                      {option.label}
                    </button>
                  );
                })}
              </div>
            ) : null}

            <div className="inline-flex items-center gap-2">
              <button
                type="button"
                className="inline-flex h-[34px] items-center gap-[6px] whitespace-nowrap rounded-[10px] border border-card-border bg-surface px-3 text-[12.5px] font-medium text-ink-secondary shadow-card transition-[background-color,color,border-color] duration-[140ms] hover:border-line-strong hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
                disabled={busy}
                onClick={triggerRefresh}
              >
                <svg
                  className={busy ? 'size-3.5 animate-spin motion-reduce:animate-none' : 'size-3.5'}
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.8"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  aria-hidden="true"
                >
                  <path d="M21 12a9 9 0 1 1-2.64-6.36" />
                  <path d="M21 3v6h-6" />
                </svg>
                {busy ? '更新中' : '刷新'}
              </button>

              <button
                type="button"
                className="grid size-[34px] place-items-center rounded-[10px] border border-card-border bg-surface text-ink-secondary shadow-card transition-[background-color,color,border-color] duration-[140ms] hover:border-line-strong hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
                aria-label={theme === 'dark' ? '切换浅色模式' : '切换深色模式'}
                title={theme === 'dark' ? '切换浅色模式' : '切换深色模式'}
                onClick={toggleTheme}
              >
                {theme === 'dark' ? (
                  <svg
                    className="size-[15px]"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.75"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                  >
                    <circle cx="12" cy="12" r="4" />
                    <path d="M12 2v2" />
                    <path d="M12 20v2" />
                    <path d="m4.93 4.93 1.41 1.41" />
                    <path d="m17.66 17.66 1.41 1.41" />
                    <path d="M2 12h2" />
                    <path d="M20 12h2" />
                    <path d="m6.34 17.66-1.41 1.41" />
                    <path d="m19.07 4.93-1.41 1.41" />
                  </svg>
                ) : (
                  <svg
                    className="size-[15px]"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.75"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                  >
                    <path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z" />
                  </svg>
                )}
              </button>
            </div>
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

        <div aria-live="polite" className="pt-3">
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
          ) : isMemory ? (
            <MemoriesPage
              userID={selectedUser}
              list={memoryListData}
              selectedPath={selectedMemoryPath}
              file={memoryFileData}
              fileLoading={
                AsyncResult.isWaiting(selectMemoryFileResult) ||
                AsyncResult.isWaiting(refreshMemoriesResult)
              }
              fileError={memoryFileLoadError}
              onSelectFile={(path) => triggerSelectMemoryFile(path)}
              notify={notify}
            />
          ) : isSkills ? (
            <SkillsPage
              userID={selectedUser}
              list={skillListData}
              selectedSlug={selectedSkillSlug}
              detail={skillDetailData}
              detailLoading={
                AsyncResult.isWaiting(selectSkillResult) ||
                AsyncResult.isWaiting(refreshSkillsResult)
              }
              detailError={skillDetailLoadError}
              onSelectSkill={(slug) => triggerSelectSkill(slug)}
              notify={notify}
            />
          ) : isPrompt ? (
            !systemPromptData ? (
              loadError ? (
                <Empty
                  title={authExpired ? '需要重新验证身份' : '暂时没有读取到系统提示词'}
                  description={
                    authExpired
                      ? '点击上方「刷新页面」通过 Cloudflare Access 重新认证。'
                      : '恢复连接后点击右上角刷新。'
                  }
                />
              ) : (
                <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
                  正在读取系统提示词…
                </div>
              )
            ) : (
              <SystemPromptPage data={systemPromptData} notify={notify} />
            )
          ) : isCollector ? (
            !collectorData ? (
              loadError ? (
                <Empty
                  title={authExpired ? '需要重新验证身份' : '暂时没有读取到 Collector 数据'}
                  description={
                    authExpired
                      ? '点击上方「刷新页面」通过 Cloudflare Access 重新认证。'
                      : '恢复连接后点击右上角刷新。'
                  }
                />
              ) : (
                <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
                  正在读取 Collector 队列与事件…
                </div>
              )
            ) : (
              <CollectorPage
                report={collectorData}
                selectedUserID={selectedUser}
                statusFilter={collectorStatus}
                sourceFilter={collectorSource}
                searchQuery={collectorQuery}
                selectedEventID={selectedCollectorEventID}
                onChangeStatus={setCollectorStatus}
                onChangeSource={setCollectorSource}
                onChangeQuery={setCollectorQuery}
                onSelectEvent={setSelectedCollectorEventID}
                onLoadEarlier={(button) => void handleLoadEarlierCollector(button)}
                notify={notify}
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
        className={`pointer-events-none fixed bottom-6 left-1/2 z-50 max-w-[90vw] -translate-x-1/2 rounded-[10px] bg-forest px-[18px] py-[10px] text-[12.5px] leading-[1.6] text-on-forest shadow-toast transition-opacity duration-[160ms] motion-reduce:transition-none ${toast ? 'opacity-100' : 'opacity-0'}`}
      >
        {toast}
      </div>
    </div>
  );
}
