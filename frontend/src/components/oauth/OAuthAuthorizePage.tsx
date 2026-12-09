// 本文件实现 /oauth/authorize 路由的第三方记忆授权页：由 Effect Atom 核验授权上下文、内嵌登录并提交授权决策。

import { useEffect, useMemo, useState } from 'react';
import { useAtomMount, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Link } from '@tanstack/react-router';
import { Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError, isAuthFailure } from '../../lib/errors.js';
import { readOAuthAuthorizeParams } from '../../lib/oauth.js';
import {
  browserSessionAtom,
  chatSessionAtom,
  chatStateAtom,
  clearBrowserSessionAtom,
  oauthAuthorizeContextAtom,
  submitOAuthDecisionAtom,
} from '../../lib/runtime.js';
import { LoadingScreen } from '../LoadingScreen.js';
import { LoginPage } from '../login/LoginPage.js';

// 授权确认页与错误卡片共用的森林书房纸面布局与按钮样式常量。
const OAUTH_PAGE_CLASS =
  'flex flex-1 min-h-0 overflow-auto items-center justify-center px-[16px] py-[24px] bg-forest bg-forest-glow text-ink text-[14.5px] leading-[22px]';
const OAUTH_CARD_CLASS =
  'w-[min(460px,100%)] px-[28px] py-[30px] border border-bubble-border rounded-xl bg-surface shadow-dialog flex flex-col gap-[16px]';
const OAUTH_BADGE_CLASS =
  'self-start px-[11px] py-[3px] rounded-full bg-gold-soft text-warning text-[12px] font-semibold';
const OAUTH_TITLE_CLASS = 'text-[21px] leading-[29px] font-[650] tracking-[-0.015em]';
const OAUTH_BTN_BASE_CLASS =
  'inline-flex items-center justify-center min-h-[42px] px-[18px] py-[8px] rounded-md text-[14px] font-semibold no-underline transition-[background-color,transform] duration-140 ease-in-out active:not-disabled:scale-[0.98] motion-reduce:transition-none';
const OAUTH_BTN_PRIMARY_CLASS = `${OAUTH_BTN_BASE_CLASS} border-0 bg-primary-action text-primary-action-fg hover:not-disabled:bg-primary-action-hover`;
const OAUTH_BTN_SECONDARY_CLASS = `${OAUTH_BTN_BASE_CLASS} border border-line-strong bg-surface-muted text-ink hover:not-disabled:bg-canvas`;

// OAuthAuthorizePage 负责远程记忆 MCP 的 OAuth 2.1 授权交互，不依赖 Cookie 而是复用本地会话令牌。
export function OAuthAuthorizePage() {
  const search = window.location.search;
  const params = useMemo(() => readOAuthAuthorizeParams(search), [search]);
  const contextResult = useAtomValue(oauthAuthorizeContextAtom(search));
  const sessionResult = useAtomValue(browserSessionAtom);
  const clearSession = useAtomSet(clearBrowserSessionAtom, { mode: 'promiseExit' });
  const submitDecision = useAtomSet(submitOAuthDecisionAtom, { mode: 'promiseExit' });

  const [overrideSession, setOverrideSession] = useState<{
    readonly token: string | null;
    readonly username: string;
  } | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState('');

  // 服务端返回直接错误回调地址时立刻跳回外部客户端。
  useEffect(() => {
    if (AsyncResult.isSuccess(contextResult) && contextResult.value.redirect_to) {
      window.location.replace(contextResult.value.redirect_to);
    }
  }, [contextResult]);

  if (AsyncResult.isInitial(contextResult) || AsyncResult.isInitial(sessionResult)) {
    return <LoadingScreen />;
  }

  if (
    AsyncResult.isFailure(contextResult) ||
    contextResult.value.redirect_to ||
    contextResult.value.error
  ) {
    if (AsyncResult.isSuccess(contextResult) && contextResult.value.redirect_to) {
      return <LoadingScreen />;
    }
    const contextError = AsyncResult.isFailure(contextResult)
      ? formatCauseError(contextResult.cause, '无法加载授权信息')
      : contextResult.value.error || '授权请求无效';
    return (
      <main className={OAUTH_PAGE_CLASS}>
        <section className={OAUTH_CARD_CLASS} role="alert">
          <div className="flex flex-col gap-[6px]">
            <span className={OAUTH_BADGE_CLASS}>aether Memory MCP</span>
            <h1 className={OAUTH_TITLE_CLASS}>无法完成授权</h1>
            <p className="text-ink-muted">{contextError}</p>
          </div>
          <div className="mt-[4px] flex justify-end gap-[10px]">
            <Link to="/" className={OAUTH_BTN_PRIMARY_CLASS}>
              返回 aether
            </Link>
          </div>
        </section>
      </main>
    );
  }

  const authContext = contextResult.value;
  const baseSession = AsyncResult.isSuccess(sessionResult) ? sessionResult.value : null;
  const sessionToken = overrideSession ? overrideSession.token : (baseSession?.token ?? null);
  const sessionUsername = overrideSession
    ? overrideSession.username
    : (baseSession?.username ?? '');

  // 未登录或旧会话失效时在当前页内嵌现有账号登录流程，登录完成后自动回到授权确认卡片。
  if (!sessionToken) {
    return (
      <EmbeddedAuthorizeLogin
        onAuthenticated={(token, username) => {
          setOverrideSession({ token, username });
          setSubmitError('');
        }}
      />
    );
  }

  const handleDecision = async (approve: boolean) => {
    if (submitting) return;
    setSubmitting(true);
    setSubmitError('');
    try {
      const exit = await submitDecision({ token: sessionToken, params, approve });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          await clearSession(undefined);
          setOverrideSession({ token: null, username: '' });
          setSubmitting(false);
          return;
        }
        setSubmitError(formatCauseError(exit.cause, '提交授权失败，请重试'));
        setSubmitting(false);
        return;
      }
      window.location.replace(exit.value);
    } catch {
      setSubmitting(false);
    }
  };

  return (
    <main className={OAUTH_PAGE_CLASS}>
      <section className={OAUTH_CARD_CLASS} aria-labelledby="oauth-authorize-title">
        <div className="flex flex-col gap-[6px]">
          <span className={OAUTH_BADGE_CLASS}>aether Memory MCP</span>
          <h1 id="oauth-authorize-title" className={OAUTH_TITLE_CLASS}>
            授权访问你的个人记忆
          </h1>
          <p className="text-ink-muted">确认后，该外部应用将与 aether 实时共享你的长期记忆文件。</p>
        </div>

        <div className="px-[14px] py-[12px] border border-line rounded-md bg-canvas flex flex-col gap-[4px]">
          <span className="text-[15px] font-semibold text-ink [overflow-wrap:anywhere]">
            {authContext.client_name || '外部应用'}
          </span>
          {authContext.redirect_host && (
            <span className="font-mono text-[12px] text-ink-muted [overflow-wrap:anywhere]">
              回调域名：{authContext.redirect_host}
            </span>
          )}
        </div>

        <ul className="m-0 pl-[18px] list-disc flex flex-col gap-[6px] text-ink-secondary">
          <li>允许查看、创建、编辑、重命名和删除 /memories 下的记忆文件。</li>
          <li>无法访问你的聊天历史或沙箱电脑。</li>
          <li>你随时可以在账号菜单的「查看记忆 → MCP 接入」中撤销此授权。</li>
        </ul>

        {sessionUsername && (
          <p className="text-[13px] text-ink-muted">
            当前登录账号：<strong className="font-semibold text-ink">{sessionUsername}</strong>
          </p>
        )}

        {submitError && (
          <p
            className="px-[12px] py-[10px] rounded-sm bg-error-soft text-error text-[13.5px]"
            role="alert"
          >
            {submitError}
          </p>
        )}

        <div className="mt-[4px] flex justify-end gap-[10px]">
          <button
            type="button"
            className={OAUTH_BTN_SECONDARY_CLASS}
            disabled={submitting}
            onClick={() => void handleDecision(false)}
          >
            拒绝
          </button>
          <button
            type="button"
            className={OAUTH_BTN_PRIMARY_CLASS}
            disabled={submitting}
            onClick={() => void handleDecision(true)}
          >
            {submitting ? '正在跳转…' : '允许授权'}
          </button>
        </div>
      </section>
    </main>
  );
}

// EmbeddedAuthorizeLogin 复用现有账号登录流程（未登录时仅走 HTTP，不建聊天 WS），登录成功后回传令牌并卸载释放 Scope。
function EmbeddedAuthorizeLogin({
  onAuthenticated,
}: {
  onAuthenticated: (token: string, username: string) => void;
}) {
  useAtomMount(chatSessionAtom);
  const initializing = useAtomValue(chatStateAtom, (state) => state.initializing);
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const username = useAtomValue(chatStateAtom, (state) => state.username);

  useEffect(() => {
    if (token) {
      onAuthenticated(token, username);
    }
  }, [token, username, onAuthenticated]);

  if (initializing) {
    return <LoadingScreen />;
  }
  return <LoginPage />;
}
