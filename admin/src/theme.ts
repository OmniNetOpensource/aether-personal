// 本文件管理管理看板浅色/深色外观切换：默认跟随系统偏好，用户手动切换后持久化到 localStorage 并与主端共用 aether_theme 键。

import { useSyncExternalStore } from 'react';

export type ThemeMode = 'light' | 'dark';

const STORAGE_KEY = 'aether_theme';
const listeners = new Set<() => void>();

// 同步读取本地持久化主题并在首帧渲染前写入 html[data-theme]，避免内联脚本以符合严苛 CSP。
export function initTheme(): void {
  if (typeof document === 'undefined') return;
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved === 'light' || saved === 'dark') {
      document.documentElement.dataset.theme = saved;
    }
  } catch {
    /* 隐私模式下忽略本地存储读取异常，回退跟随系统外观。 */
  }
}

initTheme();

// 读取当前生效的外观主题：优先采用用户手动选择的 data-theme，否则跟随系统媒体查询。
function resolveTheme(): ThemeMode {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.dataset.theme;
    if (attr === 'light' || attr === 'dark') return attr;
  }
  if (typeof window !== 'undefined' && window.matchMedia('(prefers-color-scheme: dark)').matches) {
    return 'dark';
  }
  return 'light';
}

// 写入主题并通知所有订阅组件刷新图标与标签。
export function setThemeMode(next: ThemeMode): void {
  document.documentElement.dataset.theme = next;
  try {
    localStorage.setItem(STORAGE_KEY, next);
  } catch {
    /* 隐私模式下忽略本地持久化失败，当前会话仍立即生效。 */
  }
  for (const listener of listeners) listener();
}

// 在浅色与深色之间切换当前主题。
export function toggleThemeMode(): void {
  setThemeMode(resolveTheme() === 'dark' ? 'light' : 'dark');
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const onMediaChange = () => {
    if (!document.documentElement.dataset.theme) listener();
  };
  media.addEventListener('change', onMediaChange);
  return () => {
    listeners.delete(listener);
    media.removeEventListener('change', onMediaChange);
  };
}

// useTheme 返回当前生效的主题以及切换函数，供看板顶栏主题开关订阅。
export function useTheme(): { readonly theme: ThemeMode; readonly toggle: () => void } {
  const theme = useSyncExternalStore<ThemeMode>(subscribe, resolveTheme, () => 'light');
  return { theme, toggle: toggleThemeMode };
}
