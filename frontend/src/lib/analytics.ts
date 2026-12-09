// 本文件实现聊天前端的轻量产品埋点上报器：按会话缓冲功能事件，满批、定时或切后台时经 keepalive fetch 携带 Bearer 令牌发送，失败静默不干扰聊天。

export type AnalyticsEventName =
  | 'app_open'
  | 'send_message'
  | 'add_attachment'
  | 'play_speech'
  | 'copy_message'
  | 'quote_message'
  | 'open_shared_files'
  | 'open_history_search'
  | 'open_schedules'
  | 'open_memories'
  | 'open_skills'
  | 'open_collector'
  | 'open_credentials'
  | 'open_notifications'
  | 'open_account_settings'
  | 'open_desktop_viewer'
  | 'resolve_form_request'
  | 'resolve_credential_request';

export type AnalyticsProperties = Readonly<Record<string, string | number | boolean>>;

interface PendingAnalyticsEvent {
  readonly name: AnalyticsEventName;
  readonly occurred_at: string;
  readonly properties?: AnalyticsProperties;
}

const maxQueueLength = 100;
const flushBatchSize = 10;
const flushDelayMs = 5_000;
const reopenCooldownMs = 5 * 60_000;

let activeToken: string | null = null;
let sessionID = createSessionID();
let queue: PendingAnalyticsEvent[] = [];
let flushTimer: ReturnType<typeof setTimeout> | null = null;
let lastOpenAt = 0;

// createSessionID 为当前页面生命周期生成匿名会话标识，用于统计打开会话数。
function createSessionID(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

// detectSurface 区分以独立 PWA 图标启动还是普通浏览器标签页访问。
function detectSurface(): 'pwa' | 'web' {
  if (typeof window === 'undefined') return 'web';
  if (window.matchMedia?.('(display-mode: standalone)').matches) return 'pwa';
  const nav = navigator as Navigator & { readonly standalone?: boolean };
  return nav.standalone === true ? 'pwa' : 'web';
}

// detectDevice 粗粒度区分移动触屏与桌面端，辅助统计使用场景。
function detectDevice(): 'mobile' | 'desktop' {
  if (typeof window === 'undefined') return 'desktop';
  if (window.matchMedia?.('(pointer: coarse)').matches || window.innerWidth <= 768) {
    return 'mobile';
  }
  return 'desktop';
}

// clearFlushTimer 取消待触发的定时批量上报，避免重复或过期 flush。
function clearFlushTimer() {
  if (flushTimer !== null) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
}

// flushEvents 将当前缓冲事件打包经 fetch(keepalive: true) 发出；网络异常静默吞掉，绝不影响主流程。
export function flushAnalyticsEvents(tokenOverride?: string | null) {
  clearFlushTimer();
  const token = tokenOverride ?? activeToken;
  if (!token || queue.length === 0) return;

  const batch = queue.splice(0, 50);
  const body = JSON.stringify({
    session_id: sessionID,
    surface: detectSurface(),
    device: detectDevice(),
    events: batch,
  });

  void fetch('/api/analytics/events', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    body,
    keepalive: true,
  }).catch(() => {
    // 埋点属于辅助观测，上报失败静默放弃，避免打扰用户或堆积内存。
  });

  if (queue.length > 0) {
    flushTimer = setTimeout(() => flushAnalyticsEvents(), flushDelayMs);
  }
}

// trackEvent 记录一条功能埋点事件；未登录时直接忽略，满批立即发送，否则延后合并批量发送。
export function trackEvent(name: AnalyticsEventName, properties?: AnalyticsProperties) {
  if (!activeToken) return;
  if (queue.length >= maxQueueLength) {
    queue.shift();
  }
  queue.push({
    name,
    occurred_at: new Date().toISOString(),
    ...(properties ? { properties } : {}),
  });
  if (queue.length >= flushBatchSize) {
    flushAnalyticsEvents();
    return;
  }
  if (flushTimer === null) {
    flushTimer = setTimeout(() => flushAnalyticsEvents(), flushDelayMs);
  }
}

// flushAndResetAnalytics 在退出登录前尽力发出当前账号缓冲事件，再清空令牌并重置会话 ID 防止串账号。
export function flushAndResetAnalytics() {
  const previousToken = activeToken;
  flushAnalyticsEvents(previousToken);
  activeToken = null;
  queue = [];
  clearFlushTimer();
  sessionID = createSessionID();
  lastOpenAt = 0;
}

// bindAnalyticsSession 将登录态令牌与页面前后台/卸载事件绑定，记录 app_open 并在切后台或离开时兜底上报。
export function bindAnalyticsSession(token: string | null): () => void {
  if (!token) {
    flushAndResetAnalytics();
    return () => {};
  }
  if (activeToken && activeToken !== token) {
    flushAndResetAnalytics();
  }
  activeToken = token;

  const recordOpenIfNeeded = () => {
    const now = Date.now();
    if (now - lastOpenAt < reopenCooldownMs) return;
    lastOpenAt = now;
    trackEvent('app_open');
  };

  recordOpenIfNeeded();

  const onVisibilityChange = () => {
    if (document.hidden) {
      flushAnalyticsEvents();
    } else {
      recordOpenIfNeeded();
    }
  };
  const onPageHide = () => {
    flushAnalyticsEvents();
  };

  document.addEventListener('visibilitychange', onVisibilityChange);
  window.addEventListener('pagehide', onPageHide);
  return () => {
    document.removeEventListener('visibilitychange', onVisibilityChange);
    window.removeEventListener('pagehide', onPageHide);
    flushAnalyticsEvents(token);
  };
}
