// 本文件提供用户名与密码登录/注册页面，生产提交前统一完成 Turnstile 安全验证；dev 保留一键登录，全部命令走 Effect Atom。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError } from '../../lib/errors.js';
import { chatStateAtom, devSignInAtom, loginAtom, registerAtom } from '../../lib/runtime.js';
import { PasswordInput } from '../PasswordInput.js';

// Turnstile 由 Cloudflare 官方脚本提供，页面只持有公开 site key 与一次性令牌。
interface TurnstileAPI {
  render(
    container: HTMLElement,
    options: {
      sitekey: string;
      action: string;
      theme: 'auto';
      size: 'flexible';
      callback: (token: string) => void;
      'expired-callback': () => void;
      'error-callback': () => void;
    },
  ): string;
  remove(widgetID: string): void;
}

declare global {
  interface Window {
    turnstile?: TurnstileAPI;
  }
}

type AuthMode = 'login' | 'register';
type ChallengeStatus = 'idle' | 'loading' | 'ready' | 'error';

// LoginPage 管理登录/注册表单与 Turnstile 安全验证生命周期；令牌由 Effect SessionStorage 统一管理。
export function LoginPage() {
  const initialUsername = useAtomValue(chatStateAtom, (state) => state.username);
  const iconURL = useAtomValue(chatStateAtom, (state) => state.iconURL);
  const devLogin = useAtomValue(chatStateAtom, (state) => state.devLoginAvailable);
  const siteKey = useAtomValue(chatStateAtom, (state) => state.turnstileSiteKey);
  const sessionError = useAtomValue(chatStateAtom, (state) => state.error);
  const login = useAtomSet(loginAtom, { mode: 'promiseExit' });
  const register = useAtomSet(registerAtom, { mode: 'promiseExit' });
  const devSignIn = useAtomSet(devSignInAtom, { mode: 'promiseExit' });

  const [mode, setMode] = useState<AuthMode>('login');
  const [username, setUsername] = useState(initialUsername);
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submitting = useRef(false);
  const challengeContainer = useRef<HTMLDivElement>(null);
  const [challengeVersion, setChallengeVersion] = useState(0);
  const challengeKey = `${mode}:${siteKey}:${challengeVersion}`;
  const [challengeState, setChallengeState] = useState<{
    readonly key: string;
    readonly token: string;
    readonly status: ChallengeStatus;
  }>({ key: '', token: '', status: 'idle' });

  const challengeActive = !devLogin && Boolean(siteKey);
  const challengeMatched = challengeState.key === challengeKey;
  const challengeToken = challengeActive && challengeMatched ? challengeState.token : '';
  const challengeStatus: ChallengeStatus = !challengeActive
    ? 'idle'
    : challengeMatched
      ? challengeState.status
      : 'loading';

  // 显式渲染 Turnstile 以适配 React 生命周期；切换模式或提交失败后重建组件，避免复用已消费令牌。
  useEffect(() => {
    if (!challengeActive) return;
    let disposed = false;
    let widgetID: string | undefined;
    let script = document.querySelector<HTMLScriptElement>('script[data-aether-turnstile]');

    const failed = () => {
      if (disposed) return;
      setChallengeState({ key: challengeKey, token: '', status: 'error' });
    };
    const render = () => {
      if (disposed || !window.turnstile || !challengeContainer.current) return;
      widgetID = window.turnstile.render(challengeContainer.current, {
        sitekey: siteKey,
        action: mode,
        theme: 'auto',
        size: 'flexible',
        callback: (token) => {
          if (disposed) return;
          setChallengeState({ key: challengeKey, token, status: 'ready' });
        },
        'expired-callback': () => {
          if (disposed) return;
          setChallengeState({ key: challengeKey, token: '', status: 'loading' });
        },
        'error-callback': failed,
      });
    };

    if (!script) {
      script = document.createElement('script');
      script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
      script.async = true;
      script.defer = true;
      script.dataset.aetherTurnstile = '';
      document.head.append(script);
    }
    script.addEventListener('load', render);
    script.addEventListener('error', failed);
    if (window.turnstile) render();
    return () => {
      disposed = true;
      script.removeEventListener('load', render);
      script.removeEventListener('error', failed);
      if (widgetID !== undefined) window.turnstile?.remove(widgetID);
    };
  }, [challengeActive, challengeKey, mode, siteKey]);

  // switchMode 在登录与注册间切换，保留已输入的用户名并清空旧密码和错误提示。
  const switchMode = (nextMode: AuthMode) => {
    if (nextMode === mode || busy) return;
    setMode(nextMode);
    setPassword('');
    setError('');
  };

  const buttonLabel = devLogin ? '开发测试登录' : mode === 'register' ? '注册并开始' : '登录';

  const submit = async () => {
    if (submitting.current) return;
    const trimmedUsername = username.trim();
    if (!devLogin) {
      if (trimmedUsername.length < 2 || trimmedUsername.length > 64 || /\s/.test(trimmedUsername)) {
        setError('用户名需为 2 到 64 个字符，且不能包含空格');
        return;
      }
      if (mode === 'register' && (password.length < 8 || password.length > 128)) {
        setError('密码长度需为 8 到 128 位');
        return;
      }
      if (mode === 'login' && !password) {
        setError('请输入密码');
        return;
      }
      if (!challengeToken) {
        setError(siteKey ? '请先完成安全验证' : '登录服务暂不可用，请稍后再试');
        return;
      }
    }

    submitting.current = true;
    setBusy(true);
    setError('');
    try {
      if (devLogin) {
        const exit = await devSignIn(undefined);
        if (Exit.isFailure(exit)) {
          setError(formatCauseError(exit.cause, '连接失败，请检查网络后重试'));
        }
        return;
      }

      const token = challengeToken;
      const exit =
        mode === 'register'
          ? await register({ username: trimmedUsername, password, turnstileToken: token })
          : await login({ username: trimmedUsername, password, turnstileToken: token });
      if (Exit.isFailure(exit)) {
        setChallengeVersion((version) => version + 1);
        setError(formatCauseError(exit.cause, '连接失败，请检查网络后重试'));
      }
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  };

  return (
    <main className="flex-1 min-h-0 overflow-y-auto w-full h-full bg-forest bg-forest-glow">
      <div className="min-h-full flex items-center justify-center p-[24px] max-[699px]:p-[18px]">
        <form
          className="w-[420px] max-w-full px-[32px] py-[34px] max-[699px]:px-[24px] max-[699px]:py-[26px] border border-bubble-border rounded-xl bg-surface shadow-dialog flex flex-col"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <img
            className="size-[52px] rounded-[14px] overflow-hidden shadow-[0_4px_12px_rgb(12_36_23/22%)]"
            src={iconURL}
            alt="aether"
            width="56"
            height="56"
          />
          <h1 className="mt-[22px] text-[28px] leading-[38px] font-[650] tracking-[-0.02em]">
            和 aether 聊聊
          </h1>
          <p className="mt-[8px] mb-[24px] text-[16px] leading-[25px] text-ink-muted">
            {devLogin
              ? '本地开发环境，一键进入测试对话。'
              : mode === 'register'
                ? '起个用户名和密码，马上开始对话。'
                : '用用户名和密码登录，继续你的对话。'}
          </p>

          {!devLogin && (
            <div
              className="mb-4 grid grid-cols-2 gap-1 rounded-xl border border-line bg-surface-muted p-1"
              role="tablist"
              aria-label="登录或注册"
            >
              <button
                type="button"
                role="tab"
                aria-selected={mode === 'login'}
                className={`min-h-9 rounded-lg text-[14.5px] font-semibold transition-colors duration-150 motion-reduce:transition-none ${
                  mode === 'login'
                    ? 'bg-surface text-ink shadow-row'
                    : 'bg-transparent text-ink-muted hover:text-ink'
                }`}
                disabled={busy}
                onClick={() => switchMode('login')}
              >
                登录
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={mode === 'register'}
                className={`min-h-9 rounded-lg text-[14.5px] font-semibold transition-colors duration-150 motion-reduce:transition-none ${
                  mode === 'register'
                    ? 'bg-surface text-ink shadow-row'
                    : 'bg-transparent text-ink-muted hover:text-ink'
                }`}
                disabled={busy}
                onClick={() => switchMode('register')}
              >
                注册
              </button>
            </div>
          )}

          {!devLogin && (
            <>
              <input
                id="username"
                className="w-full h-[50px] mb-[14px] px-[16px] rounded-md border border-line-strong bg-canvas text-[16px] placeholder:text-ink-muted transition-[border-color,box-shadow] duration-140 ease-in-out focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none motion-reduce:transition-none"
                type="text"
                placeholder={mode === 'register' ? '用户名（手机号或昵称）' : '用户名'}
                aria-label="用户名"
                autoComplete="username"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                value={username}
                maxLength={64}
                required
                disabled={busy}
                onChange={(event) => setUsername(event.target.value)}
              />
              <PasswordInput
                id="password"
                className="mb-3.5 h-[50px] text-base"
                placeholder={mode === 'register' ? '设置密码（至少 8 位）' : '密码'}
                ariaLabel="密码"
                autoComplete={mode === 'register' ? 'new-password' : 'current-password'}
                value={password}
                required
                disabled={busy}
                onChange={setPassword}
              />
            </>
          )}

          {!devLogin && siteKey && (
            <div className="mb-3.5 flex flex-col gap-2">
              <div ref={challengeContainer} />
              {challengeStatus === 'loading' && (
                <p className="m-0 text-[13px] leading-5 text-ink-muted">正在加载安全验证…</p>
              )}
              {challengeStatus === 'error' && (
                <div
                  className="flex items-center justify-between gap-2 rounded-lg bg-error-soft px-3 py-2 text-[13.5px] text-error"
                  role="alert"
                >
                  <span>安全验证加载失败</span>
                  <button
                    type="button"
                    className="bg-transparent text-accent-text underline shrink-0 font-semibold"
                    disabled={busy}
                    onClick={() => setChallengeVersion((version) => version + 1)}
                  >
                    重试安全验证
                  </button>
                </div>
              )}
            </div>
          )}

          {!devLogin && !siteKey && (
            <p className="mb-[14px] text-[15px] text-error" role="alert">
              登录服务暂不可用，请稍后再试
            </p>
          )}

          {(error || sessionError) && (
            <p className="mb-[14px] text-[15px] text-error" role="alert">
              {error || sessionError}
            </p>
          )}

          <button
            className="mt-[6px] flex h-[48px] w-full items-center justify-center rounded-md bg-primary-action text-[16px] font-semibold text-primary-action-fg transition-[background-color,transform] duration-140 ease-in-out hover:enabled:bg-primary-action-hover active:enabled:scale-[0.98] motion-reduce:transition-none"
            type="submit"
            disabled={busy || (!devLogin && !challengeToken)}
          >
            {busy ? '请稍候…' : buttonLabel}
          </button>
        </form>
      </div>
    </main>
  );
}
