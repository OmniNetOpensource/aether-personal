// 本文件提供手机号验证码与用户名密码登录/注册页面，生产发码及密码提交前统一完成 Turnstile 安全验证；dev 保留一键登录，全部命令走 Effect Atom。

import { useEffect, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { normalizeChinaPhone } from '../../lib/chatApi.js';
import { formatCauseError } from '../../lib/errors.js';
import {
  chatStateAtom,
  devSignInAtom,
  loginAtom,
  loginWithSmsAtom,
  registerAtom,
  sendLoginSmsCodeAtom,
} from '../../lib/runtime.js';
import { useTheme } from '../../lib/theme.js';
import { AetherBrandIcon, ThemeModeIcon } from '../AetherBrandIcon.js';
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

type AuthMode = 'sms' | 'login' | 'register';
type ChallengeStatus = 'idle' | 'loading' | 'ready' | 'error';

const smsResendCooldownSeconds = 60;

// LoginPage 管理手机号验证码与用户名密码登录/注册表单及 Turnstile 安全验证生命周期；令牌由 Effect SessionStorage 统一管理。
export function LoginPage() {
  const initialUsername = useAtomValue(chatStateAtom, (state) => state.username);
  const devLogin = useAtomValue(chatStateAtom, (state) => state.devLoginAvailable);
  const smsLogin = useAtomValue(chatStateAtom, (state) => state.smsLoginAvailable);
  const siteKey = useAtomValue(chatStateAtom, (state) => state.turnstileSiteKey);
  const sessionError = useAtomValue(chatStateAtom, (state) => state.error);
  const login = useAtomSet(loginAtom, { mode: 'promiseExit' });
  const register = useAtomSet(registerAtom, { mode: 'promiseExit' });
  const sendLoginSmsCode = useAtomSet(sendLoginSmsCodeAtom, { mode: 'promiseExit' });
  const loginWithSms = useAtomSet(loginWithSmsAtom, { mode: 'promiseExit' });
  const devSignIn = useAtomSet(devSignInAtom, { mode: 'promiseExit' });
  const { theme, toggle: toggleTheme } = useTheme();

  const [selectedMode, setSelectedMode] = useState<AuthMode | null>(null);
  const mode: AuthMode = selectedMode ?? (smsLogin ? 'sms' : 'login');
  const effectiveMode: AuthMode = !smsLogin && mode === 'sms' ? 'login' : mode;

  const [username, setUsername] = useState(initialUsername);
  const [password, setPassword] = useState('');
  const [phone, setPhone] = useState('');
  const [smsCode, setSmsCode] = useState('');
  const [smsNotice, setSmsNotice] = useState('');
  const [smsSentOnce, setSmsSentOnce] = useState(false);
  const [smsCooldown, setSmsCooldown] = useState(0);
  const [sendingSms, setSendingSms] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submitting = useRef(false);
  const challengeContainer = useRef<HTMLDivElement>(null);
  const [challengeVersion, setChallengeVersion] = useState(0);

  const turnstileAction = effectiveMode === 'sms' ? 'sms_send' : effectiveMode;
  const challengeKey = `${turnstileAction}:${siteKey}:${challengeVersion}`;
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

  // 短信发送冷却倒计时，每秒递减直至归零。
  useEffect(() => {
    if (smsCooldown <= 0) return;
    const timer = window.setInterval(() => {
      setSmsCooldown((current) => (current <= 1 ? 0 : current - 1));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [smsCooldown]);

  // 显式渲染 Turnstile 以适配 React 生命周期；切换模式或消费令牌后重建组件，避免复用一次性令牌。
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
        action: turnstileAction,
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
  }, [challengeActive, challengeKey, siteKey, turnstileAction]);

  // switchMode 在验证码登录、密码登录与用户名注册间切换，清空旧密码和错误提示。
  const switchMode = (nextMode: AuthMode) => {
    if (nextMode === effectiveMode || busy || sendingSms) return;
    setSelectedMode(nextMode);
    setPassword('');
    setError('');
  };

  // handleSendSmsCode 校验中国大陆手机号与安全验证后请求发送短信验证码，成功后启动 60 秒冷却。
  const handleSendSmsCode = async () => {
    if (sendingSms || busy || smsCooldown > 0) return;
    const normalizedPhone = normalizeChinaPhone(phone);
    if (!normalizedPhone) {
      setError('请输入正确的 11 位中国大陆手机号');
      return;
    }
    if (!devLogin && !challengeToken) {
      setError(siteKey ? '请先完成安全验证' : '登录服务暂不可用，请稍后再试');
      return;
    }

    setSendingSms(true);
    setError('');
    setSmsNotice('');
    try {
      const exit = await sendLoginSmsCode({ phone: normalizedPhone, turnstileToken: challengeToken });
      setChallengeVersion((version) => version + 1);
      if (Exit.isFailure(exit)) {
        setError(formatCauseError(exit.cause, '发送验证码失败，请稍后重试'));
        return;
      }
      setSmsSentOnce(true);
      setSmsCooldown(smsResendCooldownSeconds);
      setSmsNotice('验证码已发送，5 分钟内有效。');
    } finally {
      setSendingSms(false);
    }
  };

  const buttonLabel = devLogin
    ? '开发测试登录'
    : effectiveMode === 'sms'
      ? '登录 / 注册'
      : effectiveMode === 'register'
        ? '注册并开始'
        : '登录';

  const subtitle = devLogin
    ? '本地开发环境，一键进入测试对话。'
    : effectiveMode === 'sms'
      ? '输入中国大陆手机号，未注册自动建号。'
      : effectiveMode === 'register'
        ? '起个用户名和密码，马上开始对话。'
        : '私人常驻 Agent · 继续你的长期主对话。';

  const submit = async () => {
    if (submitting.current || sendingSms) return;

    if (devLogin) {
      submitting.current = true;
      setBusy(true);
      setError('');
      try {
        const exit = await devSignIn(undefined);
        if (Exit.isFailure(exit)) {
          setError(formatCauseError(exit.cause, '连接失败，请检查网络后重试'));
        }
      } finally {
        submitting.current = false;
        setBusy(false);
      }
      return;
    }

    if (effectiveMode === 'sms') {
      const normalizedPhone = normalizeChinaPhone(phone);
      const trimmedCode = smsCode.trim();
      if (!normalizedPhone) {
        setError('请输入正确的 11 位中国大陆手机号');
        return;
      }
      if (!/^\d{6}$/.test(trimmedCode)) {
        setError('请输入 6 位数字验证码');
        return;
      }

      submitting.current = true;
      setBusy(true);
      setError('');
      try {
        const exit = await loginWithSms({ phone: normalizedPhone, code: trimmedCode });
        if (Exit.isFailure(exit)) {
          setError(formatCauseError(exit.cause, '验证码错误或已过期'));
        }
      } finally {
        submitting.current = false;
        setBusy(false);
      }
      return;
    }

    const trimmedUsername = username.trim();
    if (trimmedUsername.length < 2 || trimmedUsername.length > 64 || /\s/.test(trimmedUsername)) {
      setError('用户名需为 2 到 64 个字符，且不能包含空格');
      return;
    }
    if (effectiveMode === 'register' && (password.length < 8 || password.length > 128)) {
      setError('密码长度需为 8 到 128 位');
      return;
    }
    if (effectiveMode === 'login' && !password) {
      setError('请输入密码');
      return;
    }
    if (!challengeToken) {
      setError(siteKey ? '请先完成安全验证' : '登录服务暂不可用，请稍后再试');
      return;
    }

    submitting.current = true;
    setBusy(true);
    setError('');
    try {
      const token = challengeToken;
      const exit =
        effectiveMode === 'register'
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

  const primaryDisabled =
    busy ||
    sendingSms ||
    (!devLogin && effectiveMode !== 'sms' && !challengeToken) ||
    (!devLogin && effectiveMode === 'sms' && !siteKey);

  return (
    <main className="relative flex-1 min-h-0 overflow-y-auto w-full h-full bg-forest">
      <button
        type="button"
        className="absolute top-[max(16px,env(safe-area-inset-top))] right-[max(16px,env(safe-area-inset-right))] z-10 grid size-[34px] place-items-center rounded-full border border-dock-border bg-dock-bg text-ink-muted shadow-dock backdrop-blur-[12px] transition-[background-color,color,scale] duration-150 ease-out hover:bg-dock-hover hover:text-ink active:scale-[0.94] motion-reduce:transition-none [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.6] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]" // enter-guard-allow: floating top-right theme toggle on login viewport
        aria-label={theme === 'dark' ? '切换浅色外观' : '切换深色外观'}
        title={theme === 'dark' ? '切换浅色外观' : '切换深色外观'}
        onClick={toggleTheme}
      >
        <ThemeModeIcon theme={theme} />
      </button>
      <div className="min-h-full flex items-center justify-center p-6 max-[699px]:p-4">
        <form
          className="w-[380px] max-w-full px-6 py-7 border border-line-strong rounded-[20px] bg-surface shadow-dialog flex flex-col"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <div className="flex flex-col items-center text-center">
            <AetherBrandIcon className="size-[56px] rounded-[16px]" />
            <h1 className="mt-4 text-[22px] leading-[28px] font-semibold tracking-[-0.02em] text-ink">
              欢迎回到 aether
            </h1>
            <p className="mt-1.5 mb-5 text-[14.5px] leading-[21px] text-ink-muted">{subtitle}</p>
          </div>

          {!devLogin && smsLogin && (
            <div
              className="mb-4 grid grid-cols-2 gap-[2px] rounded-[10px] bg-surface-muted p-[3px]"
              role="tablist"
              aria-label="登录方式"
            >
              <button
                type="button"
                role="tab"
                aria-selected={effectiveMode === 'sms'}
                className={`h-8 rounded-[7px] text-[14.5px] font-medium transition-colors duration-150 motion-reduce:transition-none ${
                  effectiveMode === 'sms'
                    ? 'bg-surface text-ink shadow-row'
                    : 'bg-transparent text-ink-muted hover:text-ink'
                }`}
                disabled={busy || sendingSms}
                onClick={() => switchMode('sms')}
              >
                验证码登录
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={effectiveMode !== 'sms'}
                className={`h-8 rounded-[7px] text-[14.5px] font-medium transition-colors duration-150 motion-reduce:transition-none ${
                  effectiveMode !== 'sms'
                    ? 'bg-surface text-ink shadow-row'
                    : 'bg-transparent text-ink-muted hover:text-ink'
                }`}
                disabled={busy || sendingSms}
                onClick={() => switchMode('login')}
              >
                密码登录
              </button>
            </div>
          )}

          {!devLogin && !smsLogin && (
            <div
              className="mb-4 grid grid-cols-2 gap-[2px] rounded-[10px] bg-surface-muted p-[3px]"
              role="tablist"
              aria-label="登录或注册"
            >
              <button
                type="button"
                role="tab"
                aria-selected={effectiveMode === 'login'}
                className={`h-8 rounded-[7px] text-[14.5px] font-medium transition-colors duration-150 motion-reduce:transition-none ${
                  effectiveMode === 'login'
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
                aria-selected={effectiveMode === 'register'}
                className={`h-8 rounded-[7px] text-[14.5px] font-medium transition-colors duration-150 motion-reduce:transition-none ${
                  effectiveMode === 'register'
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

          {!devLogin && effectiveMode === 'sms' && (
            <>
              <div className="mb-3 flex h-10 w-full items-center rounded-[8px] border border-line-strong bg-surface transition-[border-color,box-shadow] duration-150 ease-out focus-within:border-forest-border focus-within:shadow-focus-ring motion-reduce:transition-none">
                <span className="inline-flex h-full shrink-0 select-none items-center border-r border-line pr-2.5 pl-3 text-[15px] font-medium tabular-nums text-ink-secondary">
                  +86
                </span>
                <input
                  id="sms-phone"
                  className="h-full min-w-0 flex-1 border-0 bg-transparent px-3 text-[16px] tabular-nums text-ink placeholder:text-ink-muted focus:outline-none disabled:opacity-60"
                  type="tel"
                  inputMode="numeric"
                  autoComplete="tel-national"
                  placeholder="手机号"
                  aria-label="中国大陆手机号"
                  value={phone}
                  maxLength={14}
                  required
                  disabled={busy || sendingSms}
                  onChange={(event) => {
                    setPhone(event.target.value);
                    setError('');
                  }}
                />
              </div>

              <div className="mb-3 flex items-stretch gap-2">
                <input
                  id="sms-code"
                  className="h-10 min-w-0 flex-1 rounded-[8px] border border-line-strong bg-surface px-3 text-[16px] tabular-nums tracking-[0.08em] text-ink placeholder:tracking-normal placeholder:text-ink-muted transition-[border-color,box-shadow] duration-150 ease-out focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none disabled:opacity-60 motion-reduce:transition-none"
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  placeholder="6 位验证码"
                  aria-label="短信验证码"
                  value={smsCode}
                  maxLength={6}
                  required
                  disabled={busy}
                  onChange={(event) => {
                    setSmsCode(event.target.value.replace(/\D/g, '').slice(0, 6));
                    setError('');
                  }}
                />
                <button
                  type="button"
                  className="h-10 min-w-[108px] shrink-0 rounded-[8px] border border-line-strong bg-surface px-3 text-[14px] font-medium tabular-nums text-ink whitespace-nowrap transition-[background-color,border-color,color] duration-150 ease-out hover:enabled:bg-surface-muted disabled:cursor-not-allowed disabled:text-ink-muted motion-reduce:transition-none"
                  disabled={busy || sendingSms || smsCooldown > 0 || !challengeToken}
                  onClick={() => void handleSendSmsCode()}
                >
                  {sendingSms
                    ? '发送中…'
                    : smsCooldown > 0
                      ? `${smsCooldown}s 后重发`
                      : smsSentOnce
                        ? '重新获取'
                        : '获取验证码'}
                </button>
              </div>

              {smsNotice && (
                <p className="mb-3 rounded-[8px] bg-surface-muted px-3 py-2 text-[13.5px] leading-5 text-ink-secondary">
                  {smsNotice}
                </p>
              )}
            </>
          )}

          {!devLogin && effectiveMode !== 'sms' && (
            <>
              <input
                id="username"
                className="w-full h-10 mb-3 px-3 rounded-[8px] border border-line-strong bg-surface text-[16px] placeholder:text-ink-muted transition-[border-color,box-shadow] duration-150 ease-out focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none motion-reduce:transition-none"
                type="text"
                placeholder={effectiveMode === 'register' ? '用户名（2 到 64 个字符）' : '用户名'}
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
                className="mb-3 h-10 text-base"
                placeholder={effectiveMode === 'register' ? '设置密码（至少 8 位）' : '密码'}
                ariaLabel="密码"
                autoComplete={effectiveMode === 'register' ? 'new-password' : 'current-password'}
                value={password}
                required
                disabled={busy}
                onChange={setPassword}
              />
            </>
          )}

          {!devLogin && siteKey && (
            <div className="mb-3 flex flex-col gap-2">
              <div ref={challengeContainer} />
              {challengeStatus === 'loading' && (
                <p className="m-0 text-xs leading-4 text-ink-muted">正在加载安全验证…</p>
              )}
              {challengeStatus === 'error' && (
                <div
                  className="flex items-center justify-between gap-2 rounded-[8px] bg-error-soft px-3 py-2 text-xs text-error"
                  role="alert"
                >
                  <span>安全验证加载失败</span>
                  <button
                    type="button"
                    className="bg-transparent text-accent-text underline shrink-0 font-medium"
                    disabled={busy || sendingSms}
                    onClick={() => setChallengeVersion((version) => version + 1)}
                  >
                    重试安全验证
                  </button>
                </div>
              )}
            </div>
          )}

          {!devLogin && !siteKey && (
            <p className="mb-3 text-sm text-error" role="alert">
              登录服务暂不可用，请稍后再试
            </p>
          )}

          {(error || sessionError) && (
            <p className="mb-3 text-sm text-error" role="alert">
              {error || sessionError}
            </p>
          )}

          <button
            className="mt-1 flex h-10 w-full items-center justify-center rounded-[8px] bg-primary-action text-[15px] font-medium text-primary-action-fg transition-[background-color,transform] duration-150 ease-out hover:enabled:bg-primary-action-hover active:enabled:scale-[0.98] disabled:opacity-50 motion-reduce:transition-none"
            type="submit"
            disabled={primaryDisabled}
          >
            {busy ? '请稍候…' : buttonLabel}
          </button>

          {!devLogin && smsLogin && effectiveMode !== 'sms' && (
            <p className="mt-3.5 mb-0 text-center text-[13.5px] leading-5 text-ink-muted">
              {effectiveMode === 'register' ? '已有账号？' : '没有账号？'}
              <button
                type="button"
                className="ml-1 border-0 bg-transparent p-0 text-[13.5px] font-medium text-accent-text underline underline-offset-[3px]"
                disabled={busy}
                onClick={() => switchMode(effectiveMode === 'register' ? 'login' : 'register')}
              >
                {effectiveMode === 'register' ? '返回密码登录' : '用用户名注册'}
              </button>
            </p>
          )}
        </form>
      </div>
    </main>
  );
}
