// 本文件提供 aether 专属品牌图标与浅/深色切换线稿图标，供顶栏、登录页与首屏加载共用。

import type { ThemeMode } from '../lib/theme.js';

// AetherBrandIcon 引用 public/app-icon.png 原版品牌图标，确保在顶栏、登录页与首屏加载保持一致视觉识别。
export function AetherBrandIcon({
  className = 'size-6 rounded-[7px]',
  src = '/app-icon.png',
}: {
  className?: string;
  src?: string;
}) {
  return (
    <img
      className={`block shrink-0 object-cover select-none shadow-row ring-1 ring-line-strong ${className}`}
      src={src}
      alt="aether"
    />
  );
}

// ThemeModeIcon 渲染 24x24 对称安全区的月亮（浅色态）或太阳（深色态）图标，与工具坞 1.6/1.8 线宽保持一致。
export function ThemeModeIcon({ theme }: { theme: ThemeMode }) {
  return theme === 'dark' ? (
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2.5v2M12 19.5v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2.5 12h2M19.5 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
    </svg>
  ) : (
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z" />
    </svg>
  );
}
