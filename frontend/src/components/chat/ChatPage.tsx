// 本文件组合聊天列表、输入框、共享文件、历史搜索、只读定时安排、只读 Skills 与账号入口；状态通过 Effect Atom 细粒度订阅。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { bindAnalyticsSession, trackEvent } from '../../lib/analytics.js';
import { chatStateAtom, signOutAtom, speechPlayerStateAtom } from '../../lib/runtime.js';
import { useTheme } from '../../lib/theme.js';
import { AetherBrandIcon, ThemeModeIcon } from '../AetherBrandIcon.js';
import type { MessageComposerHandle } from './composer/MessageComposer.js';
import { ChatMessageList } from './messages/ChatMessageList.js';
import { MessageComposer } from './composer/MessageComposer.js';
import { ChatSharedFiles } from './files/ChatSharedFiles.js';
import { ChatHistorySearch } from './history/ChatHistorySearch.js';
import { ChatAccountSettings } from './account/ChatAccountSettings.js';
import { ChatCollectorTokens } from './collector/ChatCollectorTokens.js';
import { ChatSavedCredentials } from './credentials/ChatSavedCredentials.js';
import { ChatNotifications } from './notifications/ChatNotifications.js';
import { ChatSchedules } from './schedules/ChatSchedules.js';
import { ChatSkills } from './skills/ChatSkills.js';

// ChatPage 承载登录后的全屏对话界面与右上角悬浮操作入口。
export function ChatPage() {
  const username = useAtomValue(chatStateAtom, (state) => state.username);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const speechStatus = useAtomValue(speechPlayerStateAtom, (state) => state.status);
  const signOut = useAtomSet(signOutAtom, { mode: 'promiseExit' });
  const { theme, toggle: toggleTheme } = useTheme();

  const composer = useRef<MessageComposerHandle | null>(null);
  const accountWrap = useRef<HTMLDivElement>(null);
  const [filesOpen, setFilesOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [schedulesOpen, setSchedulesOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [accountSettingsOpen, setAccountSettingsOpen] = useState(false);
  const [skillsOpen, setSkillsOpen] = useState(false);
  const [collectorOpen, setCollectorOpen] = useState(false);
  const [credentialsOpen, setCredentialsOpen] = useState(false);
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const accountButton = useRef<HTMLButtonElement>(null);
  const [signingOut, setSigningOut] = useState(false);
  const [latestRequest, setLatestRequest] = useState(0);
  const [speechOffscreen, setSpeechOffscreen] = useState(false);
  const [focusSpeechRequest, setFocusSpeechRequest] = useState(0);

  // 登录后挂载埋点会话与前后台生命周期，退出或卸载时自动刷完缓冲队列。
  useEffect(() => bindAnalyticsSession(token), [token]);

  // 点击账号浮层外部或按下 Escape 时收起菜单，避免遮挡消息阅读。
  useEffect(() => {
    if (!accountOpen) return;
    const closeOnOutside = (event: PointerEvent) => {
      if (event.target instanceof Node && !accountWrap.current?.contains(event.target)) {
        setAccountOpen(false);
      }
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setAccountOpen(false);
    };
    document.addEventListener('pointerdown', closeOnOutside);
    document.addEventListener('keydown', closeOnEscape);
    return () => {
      document.removeEventListener('pointerdown', closeOnOutside);
      document.removeEventListener('keydown', closeOnEscape);
    };
  }, [accountOpen]);

  // 右上角磨砂工具坞按钮与分层账号菜单项复用基元类，遵守 design.md 的 30px/32px 控件与 1.6/1.8 线宽规范。
  const actionButtonBaseClass =
    'grid size-[32px] place-items-center rounded-full border-0 p-0 transition-[background-color,color,scale] duration-[150ms] ease-out hover:bg-dock-hover hover:text-ink active:scale-[0.93] motion-reduce:transition-none [&_svg]:size-[16px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.8] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
  const accountItemBaseClass =
    'flex h-9 w-full items-center gap-2 rounded-[6px] border-0 bg-transparent px-2 py-1.5 text-left text-[14.5px] leading-[22px] font-normal no-underline transition-colors duration-[140ms] ease-out focus-visible:outline-2 focus-visible:outline-forest-border focus-visible:-outline-offset-2 motion-reduce:transition-none [&_svg]:size-4 [&_svg]:flex-none [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
  const accountItemClass = `${accountItemBaseClass} text-ink hover:bg-surface-muted [&_svg]:stroke-ink-muted`;

  return (
    <main className="relative flex min-h-0 w-full flex-1 flex-col bg-forest p-[5px] max-[699px]:p-0">
      <div className="relative flex min-h-0 w-full flex-1 flex-col overflow-hidden rounded-[20px] border border-line bg-island max-[699px]:rounded-none max-[699px]:border-0">
        <div
          className="pointer-events-none absolute inset-x-0 top-0 z-[2] h-edge-top bg-fade-top" // enter-guard-allow: floating top scroll edge fade over message feed
          aria-hidden="true"
        />
        <div
          className="pointer-events-none absolute inset-x-0 bottom-0 z-[2] h-edge-bottom bg-fade-bottom" // enter-guard-allow: floating bottom scroll edge fade over message feed
          aria-hidden="true"
        />
        <div
          className="pointer-events-none absolute top-[max(12px,env(safe-area-inset-top))] left-[max(16px,env(safe-area-inset-left))] z-[4] flex items-center gap-2" // enter-guard-allow: floating top-left brand lockup over message feed
        >
          <AetherBrandIcon className="size-6 rounded-[7px]" />
          <span className="text-[17px] leading-6 font-semibold tracking-[-0.02em] text-ink">
            aether
          </span>
        </div>
        <ChatMessageList
          latestRequest={latestRequest}
          focusSpeechRequest={focusSpeechRequest}
          onSpeechOffscreenChange={setSpeechOffscreen}
          onQuote={(quote) => {
            trackEvent('quote_message');
            composer.current?.insertQuote(quote);
          }}
        />
        <MessageComposer composerRef={composer} />
        <div
          className="absolute top-[max(10px,env(safe-area-inset-top))] right-[max(14px,env(safe-area-inset-right))] z-[4] flex items-center gap-2" // enter-guard-allow: floating top-right utility dock over message feed
        >
          {speechOffscreen &&
            (speechStatus === 'loading' ||
              speechStatus === 'playing' ||
              speechStatus === 'paused') && (
              <button
                type="button"
                className="inline-flex h-[38px] items-center gap-[6px] rounded-full border border-dock-border bg-dock-bg pr-[12px] pl-[11px] text-[13.5px] font-medium text-ink shadow-dock backdrop-blur-[12px] transition-[background-color,scale] duration-[150ms] ease-out hover:bg-dock-hover active:scale-[0.96] motion-reduce:transition-none"
                aria-label="回到正在朗读的消息"
                title="回到正在朗读的消息"
                onClick={() => {
                  setAccountOpen(false);
                  setFocusSpeechRequest((value) => value + 1);
                }}
              >
                <span
                  className="inline-flex h-[12px] items-end gap-[2px] text-gold"
                  aria-hidden="true"
                >
                  <span
                    className={`h-[5px] w-[2px] rounded-[2px] bg-current${
                      speechStatus === 'playing'
                        ? ' animate-speech-eq motion-reduce:animate-none'
                        : ''
                    }`}
                  />
                  <span
                    className={`h-[11px] w-[2px] rounded-[2px] bg-current${
                      speechStatus === 'playing'
                        ? ' animate-speech-eq [animation-delay:0.2s] motion-reduce:animate-none'
                        : ''
                    }`}
                  />
                  <span
                    className={`h-[7px] w-[2px] rounded-[2px] bg-current${
                      speechStatus === 'playing'
                        ? ' animate-speech-eq [animation-delay:0.4s] motion-reduce:animate-none'
                        : ''
                    }`}
                  />
                </span>
                <span>
                  {speechStatus === 'loading'
                    ? '生成中'
                    : speechStatus === 'paused'
                      ? '已暂停'
                      : '朗读中'}
                </span>
              </button>
            )}
          <div className="relative" ref={accountWrap}>
            <div
              className="inline-flex items-center gap-[2px] rounded-full border border-dock-border bg-dock-bg p-[3px] shadow-dock backdrop-blur-[12px]"
              role="toolbar"
              aria-label="快捷工具"
            >
              <button
                type="button"
                className={`${actionButtonBaseClass} bg-transparent text-ink-muted`}
                aria-label="共享文件"
                title="共享文件"
                onClick={() => {
                  setAccountOpen(false);
                  setFilesOpen(true);
                  trackEvent('open_shared_files');
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M3.5 7.5A2 2 0 0 1 5.5 5.5h4l2 2h7a2 2 0 0 1 2 2v7.5a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2v-9.5Z" />
                </svg>
              </button>
              <button
                type="button"
                className={`${actionButtonBaseClass} bg-transparent text-ink-muted`}
                aria-label="搜索历史聊天"
                title="搜索历史聊天"
                onClick={() => {
                  setAccountOpen(false);
                  setSearchOpen(true);
                  trackEvent('open_history_search');
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <circle cx="10.5" cy="10.5" r="6.5" />
                  <path d="m16 16 4 4" />
                </svg>
              </button>
              <button
                type="button"
                className={`${actionButtonBaseClass} bg-transparent text-ink-muted`}
                aria-label="定时安排"
                title="定时安排"
                onClick={() => {
                  setAccountOpen(false);
                  setSchedulesOpen(true);
                  trackEvent('open_schedules');
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <circle cx="12" cy="12" r="8.5" />
                  <path d="M12 7.5V12l3 2" />
                </svg>
              </button>
              <button
                type="button"
                className={`${actionButtonBaseClass} bg-transparent text-ink-muted`}
                aria-label={theme === 'dark' ? '切换浅色外观' : '切换深色外观'}
                title={theme === 'dark' ? '切换浅色外观' : '切换深色外观'}
                onClick={toggleTheme}
              >
                <ThemeModeIcon theme={theme} />
              </button>
              <span className="mx-[2px] h-[14px] w-px bg-dock-border" aria-hidden="true" />
              <button
                type="button"
                className={`${actionButtonBaseClass} ${
                  accountOpen ? 'bg-dock-hover text-ink' : 'bg-transparent text-ink-muted'
                }`}
                ref={accountButton}
                aria-label="账号"
                aria-expanded={accountOpen}
                title="账号"
                onClick={() => setAccountOpen((open) => !open)}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <circle cx="12" cy="8.5" r="3.5" />
                  <path d="M5.5 19.5a6.5 6.5 0 0 1 13 0" />
                </svg>
              </button>
            </div>
            {accountOpen && (
              <div
                className="absolute top-[calc(100%+8px)] right-0 flex w-[min(228px,calc(100vw-32px))] flex-col gap-[2px] rounded-[12px] border border-line-strong bg-surface p-1 text-ink shadow-popover animate-surface-pop motion-reduce:animate-none" // enter-guard-allow: floating account dropdown popover anchored to top dock
                role="dialog"
                aria-label="当前账号"
              >
                <div className="mb-1 border-b border-line px-2 pt-2 pb-2">
                  <p className="mb-[2px] text-[12px] leading-[16px] font-medium text-ink-muted">
                    当前账号
                  </p>
                  <p
                    className="truncate text-[15px] leading-[20px] font-semibold text-ink"
                    title={username}
                  >
                    {username || '已登录账号'}
                  </p>
                </div>
                <button
                  type="button"
                  className={accountItemClass}
                  onClick={() => {
                    setAccountOpen(false);
                    setAccountSettingsOpen(true);
                    trackEvent('open_account_settings');
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <circle cx="12" cy="8.5" r="3.5" />
                    <path d="M5.5 19.5a6.5 6.5 0 0 1 13 0" />
                  </svg>
                  <span>账号与密码</span>
                </button>
                <button
                  type="button"
                  className={accountItemClass}
                  onClick={() => {
                    setAccountOpen(false);
                    setSkillsOpen(true);
                    trackEvent('open_skills');
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M12 3 4.5 7.5 12 12l7.5-4.5L12 3Z" />
                    <path d="M4.5 12.5 12 17l7.5-4.5" />
                    <path d="M4.5 17 12 21l7.5-4" />
                  </svg>
                  <span>Skills</span>
                </button>
                <button
                  type="button"
                  className={accountItemClass}
                  onClick={() => {
                    setAccountOpen(false);
                    setCollectorOpen(true);
                    trackEvent('open_collector');
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <circle cx="12" cy="12" r="8" />
                    <path d="M12 8v4l2.5 2.5" />
                  </svg>
                  <span>消息采集</span>
                </button>
                <button
                  type="button"
                  className={accountItemClass}
                  onClick={() => {
                    setAccountOpen(false);
                    setCredentialsOpen(true);
                    trackEvent('open_credentials');
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <rect x="4" y="11" width="16" height="10" rx="2.5" />
                    <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
                  </svg>
                  <span>已保存账号</span>
                </button>
                <button
                  type="button"
                  className={accountItemClass}
                  onClick={() => {
                    setAccountOpen(false);
                    setNotificationsOpen(true);
                    trackEvent('open_notifications');
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M18 8a6 6 0 1 0-12 0c0 7-3 8.5-3 8.5h18s-3-1.5-3-8.5" />
                    <path d="M10.3 20.5a2 2 0 0 0 3.4 0" />
                  </svg>
                  <span>消息通知</span>
                </button>
                <button type="button" className={accountItemClass} onClick={toggleTheme}>
                  <ThemeModeIcon theme={theme} />
                  <span>{theme === 'dark' ? '切换浅色外观' : '切换深色外观'}</span>
                </button>
                <div className="mx-1 my-1 h-px bg-line" aria-hidden="true" />
                <button
                  type="button"
                  className={`${accountItemBaseClass} text-error hover:bg-error-soft [&_svg]:stroke-error`}
                  disabled={signingOut}
                  onClick={async () => {
                    setSigningOut(true);
                    await signOut(undefined);
                  }}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M10 17l5-5-5-5M15 12H3M15 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4" />
                  </svg>
                  <span>{signingOut ? '正在退出…' : '退出登录'}</span>
                </button>
              </div>
            )}
          </div>
        </div>
      </div>
      {accountSettingsOpen && token && (
        <ChatAccountSettings
          onClose={() => {
            setAccountSettingsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {skillsOpen && token && (
        <ChatSkills
          token={token}
          onClose={() => {
            setSkillsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {collectorOpen && token && (
        <ChatCollectorTokens
          token={token}
          onClose={() => {
            setCollectorOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {credentialsOpen && token && (
        <ChatSavedCredentials
          token={token}
          onClose={() => {
            setCredentialsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {notificationsOpen && token && (
        <ChatNotifications
          token={token}
          onClose={() => {
            setNotificationsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {filesOpen && (
        <ChatSharedFiles
          onClose={() => setFilesOpen(false)}
          onLatest={() => {
            setFilesOpen(false);
            setLatestRequest((value) => value + 1);
          }}
        />
      )}
      {searchOpen && (
        <ChatHistorySearch
          onClose={() => setSearchOpen(false)}
          onLatest={() => {
            setSearchOpen(false);
            setLatestRequest((value) => value + 1);
          }}
        />
      )}
      {schedulesOpen && token && (
        <ChatSchedules token={token} onClose={() => setSchedulesOpen(false)} />
      )}
    </main>
  );
}
