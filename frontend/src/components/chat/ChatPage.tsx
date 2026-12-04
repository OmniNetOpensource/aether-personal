// 本文件组合聊天列表、输入框、共享文件、历史搜索、实时桌面、模型设置、只读记忆与账号入口；状态通过 Effect Atom 细粒度订阅。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { chatStateAtom, signOutAtom, speechPlayerStateAtom } from '../../lib/runtime.js';
import type { MessageComposerHandle } from './composer/MessageComposer.js';
import { ChatMessageList } from './messages/ChatMessageList.js';
import { MessageComposer } from './composer/MessageComposer.js';
import { ChatSharedFiles } from './files/ChatSharedFiles.js';
import { ChatHistorySearch } from './history/ChatHistorySearch.js';
import { DesktopViewer } from './desktop/DesktopViewer.js';
import { ChatAccountSettings } from './account/ChatAccountSettings.js';
import { ChatCollectorTokens } from './collector/ChatCollectorTokens.js';
import { ChatSavedCredentials } from './credentials/ChatSavedCredentials.js';
import { ChatMemories } from './memories/ChatMemories.js';
import { ChatModelSettings } from './models/ChatModelSettings.js';

// ChatPage 承载登录后的全屏对话界面与右上角悬浮操作入口。
export function ChatPage() {
  const desktopAvailable = useAtomValue(chatStateAtom, (state) => state.desktopAvailable);
  const mainThinking = useAtomValue(chatStateAtom, (state) => state.mainThinking);
  const username = useAtomValue(chatStateAtom, (state) => state.username);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const speechStatus = useAtomValue(speechPlayerStateAtom, (state) => state.status);
  const signOut = useAtomSet(signOutAtom, { mode: 'promiseExit' });

  const composer = useRef<MessageComposerHandle | null>(null);
  const accountWrap = useRef<HTMLDivElement>(null);
  const [filesOpen, setFilesOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [desktopOpen, setDesktopOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [accountSettingsOpen, setAccountSettingsOpen] = useState(false);
  const [modelsOpen, setModelsOpen] = useState(false);
  const [memoriesOpen, setMemoriesOpen] = useState(false);
  const [collectorOpen, setCollectorOpen] = useState(false);
  const [credentialsOpen, setCredentialsOpen] = useState(false);
  const accountButton = useRef<HTMLButtonElement>(null);
  const [signingOut, setSigningOut] = useState(false);
  const [latestRequest, setLatestRequest] = useState(0);
  const [speechOffscreen, setSpeechOffscreen] = useState(false);
  const [focusSpeechRequest, setFocusSpeechRequest] = useState(0);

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

  return (
    <main className="chat-page">
      <div className="chat-edge-top" aria-hidden="true" />
      <div className="chat-edge-bottom" aria-hidden="true" />
      <ChatMessageList
        latestRequest={latestRequest}
        focusSpeechRequest={focusSpeechRequest}
        onSpeechOffscreenChange={setSpeechOffscreen}
        onQuote={(quote) => {
          composer.current?.insertQuote(quote);
        }}
      />
      <MessageComposer composerRef={composer} />
      <div className="chat-floating-actions">
        {speechOffscreen &&
          (speechStatus === 'loading' ||
            speechStatus === 'playing' ||
            speechStatus === 'paused') && (
            <button
              type="button"
              className={`chat-speech-jump-btn ${speechStatus === 'playing' ? 'is-playing' : ''}`}
              aria-label="回到正在朗读的消息"
              title="回到正在朗读的消息"
              onClick={() => {
                setAccountOpen(false);
                setFocusSpeechRequest((value) => value + 1);
              }}
            >
              <span className="speech-eq-mini" aria-hidden="true">
                <span />
                <span />
                <span />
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
        <div className="chat-account-wrap" ref={accountWrap}>
          <div className="chat-action-dock" role="toolbar" aria-label="快捷工具">
            {desktopAvailable && (
              <button
                type="button"
                className="chat-action-btn"
                aria-label="查看电脑"
                title="查看电脑"
                onClick={() => {
                  setAccountOpen(false);
                  setDesktopOpen(true);
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <rect x="3" y="4" width="18" height="13" rx="2" />
                  <path d="M8 21h8m-4-4v4" />
                </svg>
              </button>
            )}
            <button
              type="button"
              className="chat-action-btn"
              aria-label="共享文件"
              title="共享文件"
              onClick={() => {
                setAccountOpen(false);
                setFilesOpen(true);
              }}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M3.5 7.5A2 2 0 0 1 5.5 5.5h4l2 2h7a2 2 0 0 1 2 2v7.5a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2v-9.5Z" />
              </svg>
            </button>
            <button
              type="button"
              className="chat-action-btn"
              aria-label="搜索历史聊天"
              title="搜索历史聊天"
              onClick={() => {
                setAccountOpen(false);
                setSearchOpen(true);
              }}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <circle cx="10.5" cy="10.5" r="6.5" />
                <path d="m16 16 4 4" />
              </svg>
            </button>
            <span className="chat-dock-sep" aria-hidden="true" />
            <button
              type="button"
              className={`chat-action-btn${accountOpen ? ' is-active' : ''}`}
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
            <div className="chat-account-popover" role="dialog" aria-label="当前账号">
              <div className="chat-account-head">
                <p className="chat-account-label">当前账号</p>
                <p className="chat-account-username" title={username}>
                  {username || '已登录账号'}
                </p>
              </div>
              <button
                type="button"
                className="chat-account-item"
                onClick={() => {
                  setAccountOpen(false);
                  setAccountSettingsOpen(true);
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
                className="chat-account-item"
                onClick={() => {
                  setAccountOpen(false);
                  setModelsOpen(true);
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M12 3v3m0 12v3M4.9 4.9l2.1 2.1m10 10 2.1 2.1M3 12h3m12 0h3M4.9 19.1 7 17m10-10 2.1-2.1" />
                  <circle cx="12" cy="12" r="3.5" />
                </svg>
                <span>模型设置</span>
              </button>
              <button
                type="button"
                className="chat-account-item"
                onClick={() => {
                  setAccountOpen(false);
                  setMemoriesOpen(true);
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v18H6.5A2.5 2.5 0 0 1 4 18.5v-13Z" />
                  <path d="M8 7h8M8 11h6" />
                </svg>
                <span>查看记忆</span>
              </button>
              <button
                type="button"
                className="chat-account-item"
                onClick={() => {
                  setAccountOpen(false);
                  setCollectorOpen(true);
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
                className="chat-account-item"
                onClick={() => {
                  setAccountOpen(false);
                  setCredentialsOpen(true);
                }}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <rect x="4" y="11" width="16" height="10" rx="2.5" />
                  <path d="M8 11V7.5a4 4 0 0 1 8 0V11" />
                </svg>
                <span>已保存账号</span>
              </button>
              <div className="chat-account-divider" aria-hidden="true" />
              <button
                type="button"
                className="chat-account-item chat-account-logout"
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
      {accountSettingsOpen && token && (
        <ChatAccountSettings
          onClose={() => {
            setAccountSettingsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {modelsOpen && token && (
        <ChatModelSettings
          token={token}
          onClose={() => {
            setModelsOpen(false);
            requestAnimationFrame(() => accountButton.current?.focus({ preventScroll: true }));
          }}
        />
      )}
      {memoriesOpen && token && (
        <ChatMemories
          token={token}
          onClose={() => {
            setMemoriesOpen(false);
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
      {desktopOpen && token && (
        <DesktopViewer
          token={token}
          agentThinking={mainThinking}
          onClose={() => setDesktopOpen(false)}
        />
      )}
    </main>
  );
}
