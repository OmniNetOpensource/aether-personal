// 本文件组装管理看板的 Effect Runtime 与全局 Atom 状态树：统一管理单用户降序运行过程的轮询、游标翻页与全文加载。

import { Effect, Schedule } from 'effect';
import { Atom } from 'effect/reactivity';
import {
  AdminApi,
  AdminApiLive,
  AdminCollectorSchema,
  AdminSkillListSchema,
  AdminSystemPromptSchema,
  AnalyticsSchema,
  MemoryFileSchema,
  MemoryListSchema,
  SkillDetailSchema,
  SnapshotSchema,
  TimelineItemSchema,
  TimelineSchema,
} from './api.js';
import type {
  AdminCollectorReport,
  AdminSkillList,
  AdminSystemPrompt,
  AnalyticsReport,
  MemoryFile,
  MemoryList,
  SkillDetail,
  Snapshot,
  Timeline,
  TimelineItem,
} from './api.js';

// AdminTab、AnalyticsRange 与 CollectorStatusFilter 分别表示顶层视图、统计窗口与采集事件状态筛选。
export type AdminTab = 'trace' | 'analytics' | 'memory' | 'skills' | 'prompt' | 'collector';
export type AnalyticsRange = '24h' | '7d' | '30d';
export type CollectorStatusFilter = 'all' | 'untriaged' | 'deferred' | 'delivered';

const analyticsRangeHours: Readonly<Record<AnalyticsRange, number>> = {
  '24h': 24,
  '7d': 7 * 24,
  '30d': 30 * 24,
};

// 默认按最近 30 天拉取（贴合后端 31 天单次窗口上限），更早记录通过游标向前翻页。
const defaultWindowHours = 30 * 24;

// adminRuntime 装配管理看板的纯 Effect HTTP 服务层。
export const adminRuntime = Atom.runtime(AdminApiLive);

// ---- 全局状态 Atom ----

export const activeTabAtom = Atom.make<AdminTab>('trace');
export const analyticsRangeAtom = Atom.make<AnalyticsRange>('7d');
export const selectedUserAtom = Atom.make('');
export const knownUsersAtom = Atom.make<ReadonlyMap<string, string>>(new Map());
export const snapshotDataAtom = Atom.make<Snapshot | null>(null);
export const analyticsDataAtom = Atom.make<AnalyticsReport | null>(null);
export const analyticsLoadErrorAtom = Atom.make('');
export const timelineDataAtom = Atom.make<(Timeline & { readonly key: string }) | null>(null);
export const timelineFullItemsAtom = Atom.make<ReadonlyMap<string, TimelineItem>>(new Map());
export const timelineWindowAtom = Atom.make<{ readonly from: string; readonly to: string } | null>(
  null,
);
export const timelineLoadErrorAtom = Atom.make('');
export const memoryListDataAtom = Atom.make<MemoryList | null>(null);
export const memoryListLoadErrorAtom = Atom.make('');
export const selectedMemoryPathAtom = Atom.make('');
export const memoryFileDataAtom = Atom.make<MemoryFile | null>(null);
export const memoryFileLoadErrorAtom = Atom.make('');
export const skillListDataAtom = Atom.make<AdminSkillList | null>(null);
export const skillListLoadErrorAtom = Atom.make('');
export const selectedSkillSlugAtom = Atom.make('');
export const skillDetailDataAtom = Atom.make<SkillDetail | null>(null);
export const skillDetailLoadErrorAtom = Atom.make('');
export const systemPromptDataAtom = Atom.make<AdminSystemPrompt | null>(null);
export const systemPromptLoadErrorAtom = Atom.make('');
export const collectorStatusAtom = Atom.make<CollectorStatusFilter>('all');
export const collectorSourceAtom = Atom.make('');
export const collectorQueryAtom = Atom.make('');
export const collectorDataAtom = Atom.make<
  (AdminCollectorReport & { readonly key: string }) | null
>(null);
export const collectorLoadErrorAtom = Atom.make('');
export const selectedCollectorEventIDAtom = Atom.make('');
export const authExpiredAtom = Atom.make(false);
export const browsingPagesAtom = Atom.make(false);
export const toastMessageAtom = Atom.make('');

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

// refreshAnalyticsAtom 并发拉取使用统计聚合数据与账号列表（若尚未加载），按浏览器本地 IANA 时区分桶。
export const refreshAnalyticsAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    const range = get(analyticsRangeAtom);

    const now = new Date();
    const hours = analyticsRangeHours[range];
    const windowRange = {
      from: new Date(now.getTime() - hours * 3600000).toISOString(),
      to: now.toISOString(),
    };
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const analyticsParams = new URLSearchParams({ ...windowRange, tz });
    if (userID) analyticsParams.set('user_id', userID);

    const snapshotParams = new URLSearchParams(windowRange);
    const needUsers = get(knownUsersAtom).size === 0;

    const [loadedAnalytics, loadedSnapshot] = yield* Effect.all(
      [
        api.getJson(`/admin/analytics?${analyticsParams}`, AnalyticsSchema),
        needUsers
          ? api.getJson(`/admin/snapshot?${snapshotParams}`, SnapshotSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(analyticsLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    get.set(authExpiredAtom, false);
    if (loadedSnapshot) {
      get.set(snapshotDataAtom, loadedSnapshot);
      const nextUsers = new Map(get(knownUsersAtom));
      for (const item of loadedSnapshot.users.items) {
        nextUsers.set(item.id, item.username);
      }
      get.set(knownUsersAtom, nextUsers);
    }
    get.set(analyticsDataAtom, loadedAnalytics);
    get.set(analyticsLoadErrorAtom, '');
  }),
);

// ---- 记忆只读看板（用户文件清单 + 单文件正文） ----

// refreshMemoriesAtom 拉取账号列表（若尚未加载）与选中账号的记忆清单，并默认打开根记忆或保留当前选中文件。
export const refreshMemoriesAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    const needUsers = get(knownUsersAtom).size === 0;

    const now = new Date();
    const snapshotParams = new URLSearchParams({
      from: new Date(now.getTime() - defaultWindowHours * 3600000).toISOString(),
      to: now.toISOString(),
    });
    const memoryParams = new URLSearchParams();
    if (userID) memoryParams.set('user_id', userID);

    const [loadedList, loadedSnapshot] = yield* Effect.all(
      [
        userID
          ? api.getJson(`/admin/memories?${memoryParams}`, MemoryListSchema)
          : Effect.succeed(null),
        needUsers
          ? api.getJson(`/admin/snapshot?${snapshotParams}`, SnapshotSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(memoryListLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    get.set(authExpiredAtom, false);
    if (loadedSnapshot) {
      get.set(snapshotDataAtom, loadedSnapshot);
      const nextUsers = new Map(get(knownUsersAtom));
      for (const item of loadedSnapshot.users.items) {
        nextUsers.set(item.id, item.username);
      }
      get.set(knownUsersAtom, nextUsers);
    }

    get.set(memoryListDataAtom, loadedList);
    get.set(memoryListLoadErrorAtom, '');

    if (!loadedList || loadedList.files.length === 0) {
      get.set(selectedMemoryPathAtom, '');
      get.set(memoryFileDataAtom, null);
      get.set(memoryFileLoadErrorAtom, '');
      return;
    }

    const currentPath = get(selectedMemoryPathAtom);
    const hasCurrent = loadedList.files.some((item) => item.path === currentPath);
    const rootFile = loadedList.files.find((item) => item.path === '/memories/memory.md');
    const nextPath = hasCurrent ? currentPath : (rootFile?.path ?? loadedList.files[0].path);
    get.set(selectedMemoryPathAtom, nextPath);

    const fileParams = new URLSearchParams({ user_id: userID, path: nextPath });
    const loadedFile = yield* api
      .getJson(`/admin/memories/file?${fileParams}`, MemoryFileSchema)
      .pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          get.set(memoryFileLoadErrorAtom, error.message);
          return Effect.void;
        }),
      );
    get.set(memoryFileDataAtom, loadedFile);
    get.set(memoryFileLoadErrorAtom, '');
  }),
);

// selectMemoryFileAtom 切换并读取当前账号下指定路径的记忆文件正文，自动中断前一次未完成的单文件加载。
export const selectMemoryFileAtom = adminRuntime.fn<string>()((filePath, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    if (!userID || !filePath) return;

    get.set(selectedMemoryPathAtom, filePath);
    get.set(memoryFileLoadErrorAtom, '');

    const fileParams = new URLSearchParams({ user_id: userID, path: filePath });
    const loadedFile = yield* api
      .getJson(`/admin/memories/file?${fileParams}`, MemoryFileSchema)
      .pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          get.set(memoryFileLoadErrorAtom, error.message);
          return Effect.void;
        }),
      );
    if (get(selectedUserAtom) !== userID || get(selectedMemoryPathAtom) !== filePath) return;
    get.set(authExpiredAtom, false);
    get.set(memoryFileDataAtom, loadedFile);
    get.set(memoryFileLoadErrorAtom, '');
  }),
);

// ---- Skills 只读看板（用户视角内置+个人清单 + 详情正文） ----

// refreshSkillsAtom 拉取账号列表（若尚未加载）与选中账号的 Skills 列表，并自动打开首个或上次选中的 Skill 正文。
export const refreshSkillsAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    const needUsers = get(knownUsersAtom).size === 0;

    const now = new Date();
    const snapshotParams = new URLSearchParams({
      from: new Date(now.getTime() - defaultWindowHours * 3600000).toISOString(),
      to: now.toISOString(),
    });
    const skillsParams = new URLSearchParams();
    if (userID) skillsParams.set('user_id', userID);

    const [loadedList, loadedSnapshot] = yield* Effect.all(
      [
        userID
          ? api.getJson(`/admin/skills?${skillsParams}`, AdminSkillListSchema)
          : Effect.succeed(null),
        needUsers
          ? api.getJson(`/admin/snapshot?${snapshotParams}`, SnapshotSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(skillListLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    get.set(authExpiredAtom, false);
    if (loadedSnapshot) {
      get.set(snapshotDataAtom, loadedSnapshot);
      const nextUsers = new Map(get(knownUsersAtom));
      for (const item of loadedSnapshot.users.items) {
        nextUsers.set(item.id, item.username);
      }
      get.set(knownUsersAtom, nextUsers);
    }

    get.set(skillListDataAtom, loadedList);
    get.set(skillListLoadErrorAtom, '');

    if (!loadedList || loadedList.skills.length === 0) {
      get.set(selectedSkillSlugAtom, '');
      get.set(skillDetailDataAtom, null);
      get.set(skillDetailLoadErrorAtom, '');
      return;
    }

    const currentSlug = get(selectedSkillSlugAtom);
    const hasCurrent = loadedList.skills.some((item) => item.slug === currentSlug);
    const nextSlug = hasCurrent ? currentSlug : loadedList.skills[0].slug;
    get.set(selectedSkillSlugAtom, nextSlug);

    const detailParams = new URLSearchParams({ user_id: userID, slug: nextSlug });
    const loadedDetail = yield* api
      .getJson(`/admin/skills/detail?${detailParams}`, SkillDetailSchema)
      .pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          get.set(skillDetailLoadErrorAtom, error.message);
          return Effect.void;
        }),
      );
    get.set(skillDetailDataAtom, loadedDetail);
    get.set(skillDetailLoadErrorAtom, '');
  }),
);

// selectSkillAtom 切换并读取当前账号下指定 slug 的 Skill 完整详情，自动中断前一次未完成的详情加载。
export const selectSkillAtom = adminRuntime.fn<string>()((slug, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    if (!userID || !slug) return;

    get.set(selectedSkillSlugAtom, slug);
    get.set(skillDetailLoadErrorAtom, '');

    const detailParams = new URLSearchParams({ user_id: userID, slug });
    const loadedDetail = yield* api
      .getJson(`/admin/skills/detail?${detailParams}`, SkillDetailSchema)
      .pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          get.set(skillDetailLoadErrorAtom, error.message);
          return Effect.void;
        }),
      );
    if (get(selectedUserAtom) !== userID || get(selectedSkillSlugAtom) !== slug) return;
    get.set(authExpiredAtom, false);
    get.set(skillDetailDataAtom, loadedDetail);
    get.set(skillDetailLoadErrorAtom, '');
  }),
);

// ---- 系统提示词只读看板（账号实时生效版或默认基础版 + 分区与辅助提示词） ----

// refreshSystemPromptAtom 拉取账号列表（若尚未加载）与当前视角的系统提示词快照；切换账号或手动刷新自动中断旧请求。
export const refreshSystemPromptAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    const needUsers = get(knownUsersAtom).size === 0;

    const now = new Date();
    const snapshotParams = new URLSearchParams({
      from: new Date(now.getTime() - defaultWindowHours * 3600000).toISOString(),
      to: now.toISOString(),
    });
    const promptPath = userID
      ? `/admin/system-prompt?${new URLSearchParams({ user_id: userID })}`
      : '/admin/system-prompt';

    const [loadedPrompt, loadedSnapshot] = yield* Effect.all(
      [
        api.getJson(promptPath, AdminSystemPromptSchema),
        needUsers
          ? api.getJson(`/admin/snapshot?${snapshotParams}`, SnapshotSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(systemPromptLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    if (get(selectedUserAtom) !== userID) return;
    get.set(authExpiredAtom, false);
    if (loadedSnapshot) {
      get.set(snapshotDataAtom, loadedSnapshot);
      const nextUsers = new Map(get(knownUsersAtom));
      for (const item of loadedSnapshot.users.items) {
        nextUsers.set(item.id, item.username);
      }
      get.set(knownUsersAtom, nextUsers);
    }
    get.set(systemPromptDataAtom, loadedPrompt);
    get.set(systemPromptLoadErrorAtom, '');
  }),
);

// buildCollectorQuery 为 Collector 首屏刷新与游标翻页组装一致的筛选参数与状态键。
function buildCollectorQuery(
  userID: string,
  status: CollectorStatusFilter,
  source: string,
  keyword: string,
  before: string | null = null,
): { readonly query: string; readonly key: string } {
  const params = new URLSearchParams();
  if (userID) params.set('user_id', userID);
  if (status !== 'all') params.set('status', status);
  if (source) params.set('source', source);
  const trimmed = keyword.trim();
  if (trimmed) params.set('q', trimmed);
  const key = params.toString();
  if (before) params.set('before', before);
  return { query: params.toString(), key };
}

// ---- Collector 只读看板（队列概览 + 令牌活跃度 + 决策审计事件流） ----

// refreshCollectorAtom 拉取账号列表（若尚未加载）与 Collector 观测快照，并自动保持或选中首条事件。
export const refreshCollectorAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const userID = get(selectedUserAtom);
    const status = get(collectorStatusAtom);
    const source = get(collectorSourceAtom);
    const keyword = get(collectorQueryAtom);
    const needUsers = get(knownUsersAtom).size === 0;

    const now = new Date();
    const snapshotParams = new URLSearchParams({
      from: new Date(now.getTime() - defaultWindowHours * 3600000).toISOString(),
      to: now.toISOString(),
    });
    const { query, key } = buildCollectorQuery(userID, status, source, keyword);

    const [loadedCollector, loadedSnapshot] = yield* Effect.all(
      [
        api.getJson(query ? `/admin/collector?${query}` : '/admin/collector', AdminCollectorSchema),
        needUsers
          ? api.getJson(`/admin/snapshot?${snapshotParams}`, SnapshotSchema)
          : Effect.succeed(null),
      ],
      { concurrency: 'unbounded' },
    ).pipe(
      Effect.tapError((error) => {
        if (error._tag === 'AdminAuthError') {
          get.set(authExpiredAtom, true);
        }
        get.set(collectorLoadErrorAtom, error.message);
        return Effect.void;
      }),
    );

    get.set(authExpiredAtom, false);
    if (loadedSnapshot) {
      get.set(snapshotDataAtom, loadedSnapshot);
      const nextUsers = new Map(get(knownUsersAtom));
      for (const item of loadedSnapshot.users.items) {
        nextUsers.set(item.id, item.username);
      }
      get.set(knownUsersAtom, nextUsers);
    }

    get.set(collectorDataAtom, { ...loadedCollector, key });
    get.set(collectorLoadErrorAtom, '');

    const currentID = get(selectedCollectorEventIDAtom);
    const stillVisible = loadedCollector.items.some((item) => item.id === currentID);
    if (!stillVisible) {
      get.set(selectedCollectorEventIDAtom, loadedCollector.items[0]?.id ?? '');
    }
  }),
);

// loadEarlierCollectorAtom 按 next_cursor 向后追加一页更早的采集事件。
export const loadEarlierCollectorAtom = adminRuntime.fn((_arg: void, get) =>
  Effect.gen(function* () {
    const api = yield* AdminApi;
    const current = get(collectorDataAtom);
    if (!current?.next_cursor) return;

    const userID = get(selectedUserAtom);
    const status = get(collectorStatusAtom);
    const source = get(collectorSourceAtom);
    const keyword = get(collectorQueryAtom);
    const { query, key } = buildCollectorQuery(
      userID,
      status,
      source,
      keyword,
      current.next_cursor,
    );
    if (key !== current.key) return;

    const pageData = yield* api
      .getJson(query ? `/admin/collector?${query}` : '/admin/collector', AdminCollectorSchema)
      .pipe(
        Effect.tapError((error) => {
          if (error._tag === 'AdminAuthError') {
            get.set(authExpiredAtom, true);
          }
          return Effect.void;
        }),
      );

    const latest = get(collectorDataAtom);
    if (!latest || latest.key !== current.key) return;
    const seen = new Set(latest.items.map((item) => item.id));
    const appended = pageData.items.filter((item) => !seen.has(item.id));
    get.set(collectorDataAtom, {
      ...latest,
      items: [...latest.items, ...appended],
      next_cursor: pageData.next_cursor,
    });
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
    const seenDeployments = new Set<string>();
    const mergedDeployments = [
      ...(pageData.deployments ?? []),
      ...(latestTimeline.deployments ?? []),
    ].filter((deployment) => {
      if (seenDeployments.has(deployment.id)) return false;
      seenDeployments.add(deployment.id);
      return true;
    });
    get.set(timelineDataAtom, {
      ...latestTimeline,
      items: [...pageData.items, ...latestTimeline.items],
      deployments: mergedDeployments,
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

// timelineAutoRefreshAtom 每 15 秒刷新运行过程，并在页面回到前台时补刷一次；认证失效或分页浏览时暂停。
export const timelineAutoRefreshAtom = adminRuntime.atom((get) =>
  Effect.gen(function* () {
    const registry = get.registry;
    const triggerIfActive = () => {
      if (
        document.hidden ||
        registry.get(activeTabAtom) !== 'trace' ||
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
            registry.get(activeTabAtom) === 'trace' &&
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
