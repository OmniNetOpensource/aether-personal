// 本文件是管理看板根组件：身份认证完全由 Cloudflare Access 托管，打开即直达单用户降序 Trace 阅读流。

import { useCallback, useEffect, useState } from 'react';
import { useAtom, useAtomMount, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatAdminCause } from './api.js';
import {
  authExpiredAtom,
  knownUsersAtom,
  loadEarlierTimelineAtom,
  loadSubagentTraceAtom,
  loadTimelineMessageAtom,
  notifyToastAtom,
  refreshTimelineAtom,
  selectedUserAtom,
  snapshotDataAtom,
  subagentTracesAtom,
  timelineAutoRefreshAtom,
  timelineDataAtom,
  timelineFullItemsAtom,
  timelineLoadErrorAtom,
  toastMessageAtom,
} from './state.js';
import { TimelinePage } from './Timeline.js';
import { Empty } from './ui.js';

// AdminApp 直接呈现极简居中 Trace 控制台：顶部仅保留账号选择与刷新，认证由 Cloudflare Access 在边缘完成。
export function AdminApp() {
  useAtomMount(timelineAutoRefreshAtom);

  const [selectedUser, setSelectedUser] = useAtom(selectedUserAtom);
  const knownUsers = useAtomValue(knownUsersAtom);
  const snapshot = useAtomValue(snapshotDataAtom);
  const timeline = useAtomValue(timelineDataAtom);
  const fullItems = useAtomValue(timelineFullItemsAtom);
  const subagentTraces = useAtomValue(subagentTracesAtom);
  const loadError = useAtomValue(timelineLoadErrorAtom);
  const authExpired = useAtomValue(authExpiredAtom);
  const toast = useAtomValue(toastMessageAtom);

  const refreshTimelineResult = useAtomValue(refreshTimelineAtom);
  const triggerRefreshTimeline = useAtomSet(refreshTimelineAtom);
  const triggerLoadSubagentTrace = useAtomSet(loadSubagentTraceAtom);
  const loadEarlier = useAtomSet(loadEarlierTimelineAtom, { mode: 'promiseExit' });
  const loadFullMessage = useAtomSet(loadTimelineMessageAtom, { mode: 'promiseExit' });
  const notify = useAtomSet(notifyToastAtom);

  // 超长内容展开状态属于纯界面记忆，跨 15 秒自动刷新保留。
  const [timelineOpen] = useState(() => new Map<string, boolean>());

  // 首次进入或切换账号时立即拉取最新运行过程。
  useEffect(() => {
    triggerRefreshTimeline(undefined);
  }, [selectedUser, triggerRefreshTimeline]);

  // handleLoadSubagentTrace 按当前选中用户拉取单个 subagent 子代理的内部执行过程。
  const handleLoadSubagentTrace = useCallback(
    (subagentID: string) => {
      if (!selectedUser) return;
      triggerLoadSubagentTrace({ userID: selectedUser, subagentID });
    },
    [selectedUser, triggerLoadSubagentTrace],
  );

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

  const timelineBusy = AsyncResult.isWaiting(refreshTimelineResult);

  return (
    <div className="console-page">
      <main className="console-shell">
        <header className="toolbar">
          <select
            id="user-filter"
            className="account-select"
            aria-label="选择账号"
            value={selectedUser}
            onChange={(event) => setSelectedUser(event.target.value)}
          >
            <option value="">选择账号</option>
            {[...knownUsers].map(([id, username]) => (
              <option key={id} value={id}>
                {username}
              </option>
            ))}
          </select>
          <button
            type="button"
            className="refresh-btn"
            disabled={timelineBusy}
            onClick={() => triggerRefreshTimeline(undefined)}
          >
            <span
              className={timelineBusy ? 'refresh-icon is-spinning' : 'refresh-icon'}
              aria-hidden="true"
            >
              ↻
            </span>
            {timelineBusy ? '更新中' : '刷新'}
          </button>
        </header>

        {loadError ? (
          <div className="load-error" role="alert">
            <span>{`${loadError}${snapshot ? ' 当前保留上次成功的数据。' : ''}`}</span>
            {authExpired ? (
              <button
                type="button"
                className="expand-link"
                onClick={() => window.location.reload()}
              >
                刷新页面
              </button>
            ) : null}
          </div>
        ) : null}

        <div aria-live="polite">
          {!snapshot ? (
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
              <div className="loading-card">正在读取运行数据…</div>
            )
          ) : (
            <TimelinePage
              user={selectedUser}
              snapshot={snapshot}
              timeline={timeline}
              openState={timelineOpen}
              fullItems={fullItems}
              subagentTraces={subagentTraces}
              onLoadSubagentTrace={handleLoadSubagentTrace}
              onLoadFull={(id, button) => void handleLoadFull(id, button)}
              onLoadEarlier={(button) => void handleLoadEarlier(button)}
              notify={notify}
            />
          )}
        </div>
      </main>

      <div id="toast" role="status" aria-live="polite" className={toast ? 'show' : ''}>
        {toast}
      </div>
    </div>
  );
}
