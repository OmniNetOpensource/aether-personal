// 本文件组装管理看板的 Effect Runtime 与全局 Atom 状态树：统一管理单用户降序运行过程的轮询、游标翻页、全文及子过程加载。

import { Effect, Schedule } from 'effect';
import { Atom } from 'effect/reactivity';
import {
  AdminApi,
  AdminApiLive,
  SnapshotSchema,
  TimelineItemSchema,
  TimelineSchema,
} from './api.js';
import type { Snapshot, Timeline, TimelineItem } from './api.js';

// 默认按最近 30 天拉取（贴合后端 31 天单次窗口上限），更早记录通过游标向前翻页。
const defaultWindowHours = 30 * 24;

// SubagentTraceState 描述单个 subagent 卡片内嵌执行过程的加载与刷新状态。
export interface SubagentTraceState {
  readonly status: 'loading' | 'loaded' | 'refreshing' | 'error';
  readonly data: Timeline | null;
  readonly error: string;
}

// adminRuntime 装配管理看板的纯 Effect HTTP 服务层。
export const adminRuntime = Atom.runtime(AdminApiLive);

// ---- 全局状态 Atom ----

export const selectedUserAtom = Atom.make('');
export const knownUsersAtom = Atom.make<ReadonlyMap<string, string>>(new Map());
export const snapshotDataAtom = Atom.make<Snapshot | null>(null);
export const timelineDataAtom = Atom.make<(Timeline & { readonly key: string }) | null>(null);
export const timelineFullItemsAtom = Atom.make<ReadonlyMap<string, TimelineItem>>(new Map());
export const subagentTracesAtom = Atom.make<ReadonlyMap<string, SubagentTraceState>>(new Map());
export const timelineWindowAtom = Atom.make<{ readonly from: string; readonly to: string } | null>(
  null,
);
export const timelineLoadErrorAtom = Atom.make('');
export const authExpiredAtom = Atom.make(false);
export const browsingPagesAtom = Atom.make(false);
export const toastMessageAtom = Atom.make('');

// subagentRequestVersions 为每个子助手记录最新请求代际，防止并发或慢响应乱序覆盖新结果。
const subagentRequestVersions = new Map<string, number>();

// buildTimelineQuery 为首屏查询与游标翻页组装一致的时间窗口和用户参数。
function buildTimelineQuery(
  userID: string,
  windowRange: { readonly from: string; readonly to: string } | null,
  extra: Readonly<Record<string, string | null>> = {},
): string {
  const params = new URLSearchParams(windowRange ?? {});
  if (userID) params.set('user_id', userID);
  for (const [key, value] of Object.entries(extra)) {
    if (value != null) params.set(key, value);
  }
  return params.toString();
}

// notifyToastAtom 展示底部提示并在 4 秒后自动收起；新提示到来自动中断旧计时。
export const notifyToastAtom = adminRuntime.fn<string>()((message, get) =>
  Effect.gen(function* () {
    get.set(toastMessageAtom, message);
    yield* Effect.sleep('4 seconds');
    get.set(toastMessageAtom, '');
  }),
);

// ---- 运行过程（用户列表 + 降序时间线） ----

// refreshTimelineAtom 并发拉取用户列表快照与当前选中用户的时间线；新刷新自动中断旧在途请求。
export const refreshTimelineAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    get.set(browsingPagesAtom, false);

    const now = new Date();
    const windowRange = {
      from: new Date(now.getTime() - defaultWindowHours * 3600000).toISOString(),
      to: now.toISOString(),
    };
    get.set(timelineWindowAtom, windowRange);

    const snapshotQuery = new URLSearchParams(windowRange);
    if (userID) snapshotQuery.set('user_id', userID);
    const timelineQuery = buildTimelineQuery(userID, windowRange);

    const [loadedSnapshot, loadedTimeline] = yield* Effect.all(
      [
        api.getJson(`/admin/snapshot?${snapshotQuery}`, SnapshotSchema),
        userID
          ? api.getJson(`/admin/timeline?${timelineQuery}`, TimelineSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(timelineLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    const previousTimeline = get(timelineDataAtom);
    if (previousTimeline && previousTimeline.key !== userID) {
      get.set(subagentTracesAtom, new Map());
      subagentRequestVersions.clear();
    }

    get.set(authExpiredAtom, false);
    get.set(snapshotDataAtom, loadedSnapshot);
    const nextUsers = new Map(get(knownUsersAtom));
    for (const item of loadedSnapshot.users.items) {
      nextUsers.set(item.id, item.username);
    }
    get.set(knownUsersAtom, nextUsers);
    get.set(timelineDataAtom, loadedTimeline ? { ...loadedTimeline, key: userID } : null);
    get.set(timelineLoadErrorAtom, '');
  }),
);

// loadEarlierTimelineAtom 按 next_cursor 向前翻一页时间线并暂停自动刷新，避免覆盖已加载历史。
export const loadEarlierTimelineAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const currentTimeline = get(timelineDataAtom);
    const userID = get(selectedUserAtom);
    const windowRange = get(timelineWindowAtom);
    if (!currentTimeline?.next_cursor) return;

    const query = buildTimelineQuery(userID, windowRange, { before: currentTimeline.next_cursor });
    const pageData = yield* api.getJson(`/admin/timeline?${query}`, TimelineSchema).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        return Effect.void;
      }),
    );

    const latestTimeline = get(timelineDataAtom);
    if (!latestTimeline || latestTimeline.key !== currentTimeline.key) return;
    get.set(timelineDataAtom, {
      ...latestTimeline,
      items: [...pageData.items, ...latestTimeline.items],
      next_cursor: pageData.next_cursor,
    });
    get.set(browsingPagesAtom, true);
  }),
);

// loadTimelineMessageAtom 按条拉取截断消息的完整文本与签名截图，写入保留 Map 跨自动刷新复用。
export const loadTimelineMessageAtom = adminRuntime.fn<string>()(
  (id, get) =>
    Effect.gen(function* () {
      const api = yield* AdminApi;
      const full = yield* api.getJson(`/admin/timeline/messages/${id}`, TimelineItemSchema).pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          return Effect.void;
        }),
      );
      const nextFull = new Map(get(timelineFullItemsAtom));
      nextFull.set(id, full);
      get.set(timelineFullItemsAtom, nextFull);
      return full;
    }),
  { concurrent: true },
);

// loadSubagentTraceAtom 按子代理 ID 并发拉取 subagent 的完整内部过程；保留旧数据无闪烁刷新并按代际防乱序。
export const loadSubagentTraceAtom = adminRuntime.fn<{
  readonly userID: string;
  readonly subagentID: string;
}>()(
  ({ userID, subagentID }, get) =>
    Effect.gen(function* () {
      const api = yield* AdminApi;
      const version = (subagentRequestVersions.get(subagentID) ?? 0) + 1;
      subagentRequestVersions.set(subagentID, version);

      const previous = get(subagentTracesAtom).get(subagentID);
      const starting = new Map(get(subagentTracesAtom));
      starting.set(subagentID, {
        status: previous?.data ? 'refreshing' : 'loading',
        data: previous?.data ?? null,
        error: '',
      });
      get.set(subagentTracesAtom, starting);

      const params = new URLSearchParams({ user_id: userID, subagent_id: subagentID });
      const result = yield* api
        .getJson(`/admin/timeline?${params}`, TimelineSchema)
        .pipe(Effect.result);

      if (result._tag === 'Failure') {
        const error = result.failure;
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        if (
          subagentRequestVersions.get(subagentID) !== version ||
          get(selectedUserAtom) !== userID
        ) {
          return;
        }
        const current = get(subagentTracesAtom).get(subagentID);
        const failed = new Map(get(subagentTracesAtom));
        failed.set(subagentID, {
          status: 'error',
          data: current?.data ?? previous?.data ?? null,
          error: error.message,
        });
        get.set(subagentTracesAtom, failed);
        return;
      }

      if (subagentRequestVersions.get(subagentID) !== version || get(selectedUserAtom) !== userID) {
        return;
      }
      const loaded = new Map(get(subagentTracesAtom));
      loaded.set(subagentID, {
        status: 'loaded',
        data: result.success,
        error: '',
      });
      get.set(subagentTracesAtom, loaded);
    }),
  { concurrent: true },
);

// timelineAutoRefreshAtom 每 15 秒刷新运行过程，并在页面回到前台时补刷一次；认证失效或分页浏览时暂停。
export const timelineAutoRefreshAtom = adminRuntime.atom((get) =>
  Effect.gen(function* () {
    const registry = get.registry;
    const triggerIfActive = () => {
      if (
        document.hidden ||
        registry.get(browsingPagesAtom) ||
        registry.get(authExpiredAtom) ||
        document.querySelector('input:focus')
      ) {
        return;
      }
      registry.set(refreshTimelineAtom, undefined);
    };

    yield* Effect.acquireRelease(
      Effect.sync(() => {
        const onVisibility = () => {
          if (
            !document.hidden &&
            !registry.get(browsingPagesAtom) &&
            !registry.get(authExpiredAtom)
          ) {
            registry.set(refreshTimelineAtom, undefined);
          }
        };
        document.addEventListener('visibilitychange', onVisibility);
        return () => document.removeEventListener('visibilitychange', onVisibility);
      }),
      (cleanup) => Effect.sync(cleanup),
    );

    yield* Effect.repeat(
      Effect.sleep('15 seconds').pipe(Effect.andThen(Effect.sync(triggerIfActive))),
      Schedule.spaced('0 millis'),
    );
  }),
);
