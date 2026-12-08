// 本文件封装浏览器 Web Push 环境检测、Service Worker 订阅管理与后端 /api/push/* 接口调用。

import { Effect, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { ApiClient } from './api.js';
import type { ApiError } from './api.js';
import { HttpApiError } from './errors.js';
import type { AuthError, NetworkError } from './errors.js';

// PushConfigSchema 描述服务端返回的 Web Push 启用状态与 VAPID 公钥。
export const PushConfigSchema = Schema.Struct({
  enabled: Schema.Boolean,
  vapid_public_key: Schema.optional(Schema.String),
});
export type PushConfig = typeof PushConfigSchema.Type;

// DevicePushEnvironment 区分当前浏览环境对 Web Push 的支持形态。
export type DevicePushEnvironment = 'supported' | 'ios_browser' | 'unsupported';

// DevicePushState 描述「消息通知」弹窗在单台设备上的完整可观测状态。
export type DevicePushState =
  | { readonly kind: 'unconfigured' }
  | { readonly kind: 'ios_browser_guide' }
  | { readonly kind: 'unsupported' }
  | { readonly kind: 'denied' }
  | { readonly kind: 'disabled'; readonly vapidPublicKey: string }
  | { readonly kind: 'enabled'; readonly vapidPublicKey: string; readonly endpoint: string };

// PushOperationError 用于包装浏览器 Service Worker / PushManager API 抛出的本地错误。
export class PushOperationError extends Error {
  readonly _tag = 'PushOperationError';
}

const serviceWorkerURL = '/sw.js';
const pushOptOutKey = 'aether_push_opt_out';
const pushPromptedKey = 'aether_push_prompted';

// cachedVapidPublicKey 在登录后缓存服务端 VAPID 公钥，供首次发消息时在同步用户手势内触发系统授权框。
let cachedVapidPublicKey: string | null = null;
let gesturePromptInFlight = false;

// readPushFlag 安全读取本机通知偏好标记，浏览器禁用 localStorage 时返回 false。
function readPushFlag(key: string): boolean {
  try {
    return localStorage.getItem(key) === '1';
  } catch {
    return false;
  }
}

// writePushFlag 安全写入或清除本机通知偏好标记。
function writePushFlag(key: string, enabled: boolean): void {
  try {
    if (enabled) localStorage.setItem(key, '1');
    else localStorage.removeItem(key);
  } catch {
    // 浏览器禁用本地存储时忽略偏好持久化。
  }
}

// detectPushEnvironment 识别 iOS 非独立 PWA、普通不支持环境与完整支持 Web Push 的环境。
export function detectPushEnvironment(): DevicePushEnvironment {
  if (typeof window === 'undefined' || typeof navigator === 'undefined') {
    return 'unsupported';
  }
  const isIOS =
    /iPad|iPhone|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  const isStandalone =
    window.matchMedia?.('(display-mode: standalone)').matches === true ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true;
  if (isIOS && !isStandalone) {
    return 'ios_browser';
  }
  if (
    !window.isSecureContext ||
    !('serviceWorker' in navigator) ||
    !('PushManager' in window) ||
    !('Notification' in window)
  ) {
    return 'unsupported';
  }
  return 'supported';
}

// urlBase64ToUint8Array 将无填充 Base64URL VAPID 公钥转为 pushManager.subscribe 所需的字节数组。
function urlBase64ToUint8Array(base64URL: string): Uint8Array<ArrayBuffer> {
  const padding = '='.repeat((4 - (base64URL.length % 4)) % 4);
  const base64 = (base64URL + padding).replace(/-/g, '+').replace(/_/g, '/');
  const raw = atob(base64);
  const buffer = new ArrayBuffer(raw.length);
  const output = new Uint8Array(buffer);
  for (let i = 0; i < raw.length; i += 1) {
    output[i] = raw.charCodeAt(i);
  }
  return output;
}

// bytesEqual 比较当前订阅绑定的 applicationServerKey 与后端当前 VAPID 公钥是否一致。
function bytesEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

// serializePushSubscription 提取后端登记所需的 endpoint、p256dh 与 auth 字段。
function serializePushSubscription(subscription: PushSubscription): {
  readonly endpoint: string;
  readonly keys: { readonly p256dh: string; readonly auth: string };
} | null {
  const json = subscription.toJSON();
  const endpoint = typeof json.endpoint === 'string' ? json.endpoint : subscription.endpoint;
  const p256dh = json.keys?.p256dh;
  const auth = json.keys?.auth;
  if (!endpoint || !p256dh || !auth) return null;
  return { endpoint, keys: { p256dh, auth } };
}

// getExistingRegistration 只查询已注册的根作用域 Service Worker，不主动触发新注册。
async function getExistingRegistration(): Promise<ServiceWorkerRegistration | undefined> {
  if (detectPushEnvironment() !== 'supported') return undefined;
  return navigator.serviceWorker.getRegistration('/');
}

// ensureRegistration 注册并等待根作用域 Service Worker 就绪。
async function ensureRegistration(): Promise<ServiceWorkerRegistration> {
  await navigator.serviceWorker.register(serviceWorkerURL, { scope: '/' });
  return navigator.serviceWorker.ready;
}

// subscriptionMatchesKey 判断浏览器现有订阅是否使用了同一个 VAPID 公钥。
function subscriptionMatchesKey(subscription: PushSubscription, expectedKey: Uint8Array): boolean {
  const currentKey = subscription.options?.applicationServerKey;
  if (!currentKey) return false;
  return bytesEqual(new Uint8Array(currentKey), expectedKey);
}

// fetchPushConfigEffect 读取服务端 Web Push 启用状态与 VAPID 公钥。
export function fetchPushConfigEffect(
  token: string,
): Effect.Effect<PushConfig, ApiError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    return yield* api.requestJson('/api/push/config', token, PushConfigSchema, {
      headers: { Accept: 'application/json' },
      fallbackError: '暂时无法读取通知配置，请稍后重试',
    });
  });
}

// savePushSubscriptionEffect 向后端登记或刷新当前设备的推送订阅。
export function savePushSubscriptionEffect(
  token: string,
  subscription: PushSubscription,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError | PushOperationError, ApiClient> {
  return Effect.gen(function* () {
    const payload = serializePushSubscription(subscription);
    if (!payload) {
      return yield* Effect.fail(new PushOperationError('浏览器未返回完整的推送加密密钥，请重试'));
    }
    const api = yield* ApiClient;
    yield* api.requestVoid('/api/push/subscriptions', token, {
      method: 'POST',
      body: HttpBody.jsonUnsafe(payload),
      fallbackError: '保存设备通知订阅失败，请稍后重试',
    });
  });
}

// deletePushSubscriptionEffect 从后端删除当前设备的推送订阅。
export function deletePushSubscriptionEffect(
  token: string,
  endpoint: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid('/api/push/subscriptions', token, {
      method: 'DELETE',
      body: HttpBody.jsonUnsafe({ endpoint }),
      fallbackError: '关闭设备通知失败，请稍后重试',
    });
  });
}

// sendTestPushEffect 请求后端同步向当前设备发送一条测试通知。
export function sendTestPushEffect(
  token: string,
  endpoint: string,
): Effect.Effect<void, AuthError | HttpApiError | NetworkError, ApiClient> {
  return Effect.gen(function* () {
    const api = yield* ApiClient;
    yield* api.requestVoid('/api/push/test', token, {
      method: 'POST',
      body: HttpBody.jsonUnsafe({ endpoint }),
      fallbackError: '发送测试通知失败，请稍后重试',
    });
  });
}

// subscribeAndSaveEffect 在浏览器已授予通知权限的前提下确保 Service Worker 与推送订阅匹配当前公钥并同步至后端。
function subscribeAndSaveEffect(
  token: string,
  vapidPublicKey: string,
): Effect.Effect<
  PushSubscription,
  AuthError | HttpApiError | NetworkError | PushOperationError,
  ApiClient
> {
  return Effect.gen(function* () {
    const expectedKey = urlBase64ToUint8Array(vapidPublicKey);
    const { subscription, createdNew } = yield* Effect.tryPromise({
      try: async () => {
        const registration = await ensureRegistration();
        let current = await registration.pushManager.getSubscription();
        if (current && !subscriptionMatchesKey(current, expectedKey)) {
          await current.unsubscribe();
          current = null;
        }
        if (current) {
          return { subscription: current, createdNew: false };
        }
        const created = await registration.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: expectedKey,
        });
        return { subscription: created, createdNew: true };
      },
      catch: (err) =>
        new PushOperationError(
          err instanceof Error && err.message
            ? `无法在当前设备开启推送订阅：${err.message}`
            : '无法在当前设备开启推送订阅，请检查当前网络环境后重试',
        ),
    });

    const saveResult = yield* savePushSubscriptionEffect(token, subscription).pipe(Effect.result);
    if (saveResult._tag === 'Failure') {
      if (createdNew) {
        yield* Effect.tryPromise({
          try: () => subscription.unsubscribe(),
          catch: () => undefined,
        }).pipe(Effect.ignore);
      }
      return yield* Effect.fail(saveResult.failure);
    }

    return subscription;
  });
}

// inspectDevicePushEffect 检查后端配置、当前浏览环境、通知权限与现有订阅，返回弹窗初始状态。
export function inspectDevicePushEffect(
  token: string,
): Effect.Effect<DevicePushState, ApiError | PushOperationError, ApiClient> {
  return Effect.gen(function* () {
    const config = yield* fetchPushConfigEffect(token);
    if (!config.enabled || !config.vapid_public_key) {
      cachedVapidPublicKey = null;
      return { kind: 'unconfigured' } as const;
    }
    cachedVapidPublicKey = config.vapid_public_key;
    const env = detectPushEnvironment();
    if (env === 'ios_browser') {
      return { kind: 'ios_browser_guide' } as const;
    }
    if (env === 'unsupported') {
      return { kind: 'unsupported' } as const;
    }
    if (Notification.permission === 'denied') {
      return { kind: 'denied' } as const;
    }
    const existing = yield* Effect.tryPromise({
      try: async () => {
        const registration = await getExistingRegistration();
        return registration ? registration.pushManager.getSubscription() : null;
      },
      catch: () => new PushOperationError('无法读取当前设备的通知订阅状态'),
    });
    if (existing && Notification.permission === 'granted') {
      const expectedKey = urlBase64ToUint8Array(config.vapid_public_key);
      if (subscriptionMatchesKey(existing, expectedKey)) {
        // 打开设置弹窗且本地已订阅时顺手同步一次，确保后端存在最新记录。
        yield* savePushSubscriptionEffect(token, existing);
        return {
          kind: 'enabled',
          vapidPublicKey: config.vapid_public_key,
          endpoint: existing.endpoint,
        } as const;
      }
    }
    return { kind: 'disabled', vapidPublicKey: config.vapid_public_key } as const;
  });
}

// enableDevicePushEffect 在用户点击后申请权限、注册 Service Worker、建立推送订阅并同步到后端。
export function enableDevicePushEffect(
  token: string,
  vapidPublicKey: string,
): Effect.Effect<DevicePushState, ApiError | PushOperationError, ApiClient> {
  return Effect.gen(function* () {
    const permission = yield* Effect.tryPromise({
      try: async () =>
        Notification.permission === 'granted' ? 'granted' : await Notification.requestPermission(),
      catch: () => new PushOperationError('请求系统通知权限失败，请稍后重试'),
    });
    if (permission !== 'granted') {
      if (permission === 'denied') {
        return { kind: 'denied' } as const;
      }
      return { kind: 'disabled', vapidPublicKey } as const;
    }

    const subscription = yield* subscribeAndSaveEffect(token, vapidPublicKey);
    cachedVapidPublicKey = vapidPublicKey;
    writePushFlag(pushOptOutKey, false);
    writePushFlag(pushPromptedKey, false);

    return {
      kind: 'enabled',
      vapidPublicKey,
      endpoint: subscription.endpoint,
    } as const;
  });
}

// disableDevicePushEffect 删除后端订阅并解除浏览器本地推送订阅，同时记住本机手动关闭偏好避免再次自动开启。
export function disableDevicePushEffect(
  token: string,
  vapidPublicKey: string,
): Effect.Effect<
  DevicePushState,
  AuthError | HttpApiError | NetworkError | PushOperationError,
  ApiClient
> {
  return Effect.gen(function* () {
    const subscription = yield* Effect.tryPromise({
      try: async () => {
        const registration = await getExistingRegistration();
        return registration ? registration.pushManager.getSubscription() : null;
      },
      catch: () => new PushOperationError('无法读取当前设备订阅'),
    });
    if (subscription) {
      yield* deletePushSubscriptionEffect(token, subscription.endpoint);
      yield* Effect.tryPromise({
        try: () => subscription.unsubscribe(),
        catch: () => new PushOperationError('取消浏览器本地订阅失败'),
      });
    }
    writePushFlag(pushOptOutKey, true);
    return { kind: 'disabled', vapidPublicKey } as const;
  });
}

// testDevicePushEffect 向当前设备发测试通知；若上游回报订阅已过期则同步清理本地订阅并返回 disabled 状态。
export function testDevicePushEffect(
  token: string,
  vapidPublicKey: string,
  endpoint: string,
): Effect.Effect<
  'sent' | 'expired',
  AuthError | HttpApiError | NetworkError | PushOperationError,
  ApiClient
> {
  return Effect.gen(function* () {
    const result = yield* sendTestPushEffect(token, endpoint).pipe(Effect.result);
    if (result._tag === 'Success') {
      return 'sent' as const;
    }
    if (
      result.failure instanceof HttpApiError &&
      (result.failure.status === 404 || result.failure.status === 410)
    ) {
      // 后端已确认订阅不存在或失效，顺手清理本地残余订阅以便用户直接重开。
      yield* Effect.tryPromise({
        try: async () => {
          const registration = await getExistingRegistration();
          const current = await registration?.pushManager.getSubscription();
          if (current && current.endpoint === endpoint) {
            await current.unsubscribe();
          }
        },
        catch: () => undefined,
      }).pipe(Effect.ignore);
      if (vapidPublicKey) return 'expired' as const;
    }
    return yield* Effect.fail(result.failure);
  });
}

// requestDefaultPushPermission 在首次发消息的同步用户手势内触发系统原生通知授权框，满足 Safari/Firefox 手势要求且不阻塞发消息。
export function requestDefaultPushPermission(): {
  readonly vapidPublicKey: string;
  readonly permission: Promise<NotificationPermission>;
} | null {
  if (
    gesturePromptInFlight ||
    !cachedVapidPublicKey ||
    detectPushEnvironment() !== 'supported' ||
    Notification.permission !== 'default' ||
    readPushFlag(pushOptOutKey) ||
    readPushFlag(pushPromptedKey)
  ) {
    return null;
  }
  gesturePromptInFlight = true;
  writePushFlag(pushPromptedKey, true);
  try {
    return {
      vapidPublicKey: cachedVapidPublicKey,
      permission: Notification.requestPermission(),
    };
  } catch {
    gesturePromptInFlight = false;
    return null;
  }
}

// completeDefaultPushEffect 等待用户在系统授权框中的选择；若允许则静默完成订阅并绑定后端，失败不打断聊天流程。
export function completeDefaultPushEffect(
  token: string,
  vapidPublicKey: string,
  permissionPromise: Promise<NotificationPermission>,
): Effect.Effect<void, never, ApiClient> {
  return Effect.gen(function* () {
    const permission = yield* Effect.tryPromise({
      try: () => permissionPromise,
      catch: () => 'default' as NotificationPermission,
    });
    if (permission !== 'granted') return;
    yield* subscribeAndSaveEffect(token, vapidPublicKey).pipe(Effect.ignore);
  }).pipe(
    Effect.ensuring(
      Effect.sync(() => {
        gesturePromptInFlight = false;
      }),
    ),
    Effect.ignore,
  );
}

// syncExistingPushSubscriptionEffect 在登录态恢复后缓存服务端 VAPID 公钥；若系统已授权且本机未手动关闭，则自动确保订阅生效并同步后端。
export function syncExistingPushSubscriptionEffect(
  token: string,
): Effect.Effect<void, never, ApiClient> {
  return Effect.gen(function* () {
    if (detectPushEnvironment() !== 'supported') {
      cachedVapidPublicKey = null;
      return;
    }
    const config = yield* fetchPushConfigEffect(token).pipe(Effect.option);
    if (config._tag === 'None' || !config.value.enabled || !config.value.vapid_public_key) {
      cachedVapidPublicKey = null;
      return;
    }
    const vapidPublicKey = config.value.vapid_public_key;
    cachedVapidPublicKey = vapidPublicKey;
    if (readPushFlag(pushOptOutKey) || Notification.permission !== 'granted') {
      return;
    }
    yield* subscribeAndSaveEffect(token, vapidPublicKey).pipe(Effect.ignore);
  }).pipe(Effect.ignore);
}

// cleanupPushSubscriptionOnLogoutEffect 在退出登录或会话失效时解绑当前设备通知，防止同设备换人登录后串收通知。
export function cleanupPushSubscriptionOnLogoutEffect(
  token: string | null,
): Effect.Effect<void, never, ApiClient> {
  return Effect.gen(function* () {
    cachedVapidPublicKey = null;
    const existing = yield* Effect.tryPromise({
      try: async () => {
        const registration = await getExistingRegistration();
        return registration ? registration.pushManager.getSubscription() : null;
      },
      catch: () => null,
    });
    if (!existing) return;
    if (token) {
      yield* deletePushSubscriptionEffect(token, existing.endpoint).pipe(Effect.ignore);
    }
    yield* Effect.tryPromise({
      try: () => existing.unsubscribe(),
      catch: () => undefined,
    }).pipe(Effect.ignore);
  }).pipe(Effect.ignore);
}
