// 本文件组合聊天列表、输入框、共享文件、历史搜索、实时桌面、模型设置与账号入口；状态通过 Effect Atom 细粒度订阅。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Link } from '@tanstack/react-router';
import { chatStateAtom, signOutAtom, speechPlayerStateAtom } from '../../lib/runtime.js';
import type { MessageComposerHandle } from './composer/MessageComposer.js';
import { ChatMessageList } from './messages/ChatMessageList.js';
import { MessageComposer } from './composer/MessageComposer.js';
import { ChatSharedFiles } from './files/ChatSharedFiles.js';
import { ChatHistorySearch } from './history/ChatHistorySearch.js';
import { DesktopViewer } from './desktop/DesktopViewer.js';
import { ChatCollectorTokens } from './collector/ChatCollectorTokens.js';
import { ChatModelSettings } from './models/ChatModelSettings.js';

// ChatPage 承载登录后的全屏对话界面与右上角悬浮操作入口。
export function ChatPage() {
  const desktopAvailable = useAtomValue(chatStateAtom, (state) => state.desktopAvailable);
  const mainThinking = useAtomValue(chatStateAtom, (state) => state.mainThinking);
  const email = useAtomValue(chatStateAtom, (state) => state.email);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const speechStatus = useAtomValue(speechPlayerStateAtom, (state) => state.status);
  const signOut = useAtomSet(signOutAtom, { mode: 'promiseExit' });

  const composer = useRef<MessageComposerHandle | null>(null);
  const accountWrap = useRef<HTMLDivElement>(null);
  const [filesOpen, setFilesOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [desktopOpen, setDesktopOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [modelsOpen, setModelsOpen] = useState(false);
  const [collectorOpen, setCollectorOpen] = useState(false);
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
        <div className="chat-account-wrap" ref={accountWrap}>
          <button
            type="button"
            className="chat-action-btn"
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
          {accountOpen && (
            <div className="chat-account-popover" role="dialog" aria-label="当前账号">
              <p className="chat-account-email" title={email}>
                {email || '已登录账号'}
              </p>
              <button
                type="button"
                className="chat-account-models"
                onClick={() => {
                  setAccountOpen(false);
                  setModelsOpen(true);
                }}
              >
                模型设置
              </button>
              <Link
                to="/memories"
                className="chat-account-models"
                onClick={() => setAccountOpen(false)}
              >
                查看记忆
              </Link>
              <button
                type="button"
                className="chat-account-models"
                onClick={() => {
                  setAccountOpen(false);
                  setCollectorOpen(true);
                }}
              >
                消息采集
              </button>
              <button
                type="button"
                className="chat-account-logout"
                disabled={signingOut}
                onClick={async () => {
                  setSigningOut(true);
                  await signOut(undefined);
                }}
              >
                {signingOut ? '正在退出…' : '退出登录'}
              </button>
            </div>
          )}
        </div>
      </div>
      {modelsOpen && token && (
        <ChatModelSettings
          token={token}
          onClose={() => {
            setModelsOpen(false);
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
