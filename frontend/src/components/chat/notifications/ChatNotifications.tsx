// 本文件提供聊天账号菜单内的「消息通知」弹窗：管理当前设备的 Web Push 订阅开关、测试通知与 iOS 主屏幕引导。

import { useEffect, useState } from 'react';
import { useAtomSet } from '@effect/atom-react';
import { Exit } from 'effect';
import { formatCauseError } from '../../../lib/errors.js';
import type { DevicePushState } from '../../../lib/push.js';
import {
  disableDevicePushAtom,
  enableDevicePushAtom,
  inspectDevicePushAtom,
  testDevicePushAtom,
} from '../../../lib/runtime.js';
import {
  BTN_PRIMARY_CLASS,
  BTN_SECONDARY_CLASS,
  DIALOG_CLOSE_CLASS,
  DIALOG_SURFACE_CLASS,
  ModalDialog,
} from '../../ModalDialog.js';

type BusyAction = 'idle' | 'loading' | 'enabling' | 'disabling' | 'testing';

// ChatNotifications 管理当前浏览器/PWA 设备的系统通知订阅，严格区分单台设备的可用态、iOS 引导态与拒绝态。
export function ChatNotifications({ token, onClose }: { token: string; onClose: () => void }) {
  const inspectPush = useAtomSet(inspectDevicePushAtom, { mode: 'promiseExit' });
  const enablePush = useAtomSet(enableDevicePushAtom, { mode: 'promiseExit' });
  const disablePush = useAtomSet(disableDevicePushAtom, { mode: 'promiseExit' });
  const testPush = useAtomSet(testDevicePushAtom, { mode: 'promiseExit' });

  const [deviceState, setDeviceState] = useState<DevicePushState | null>(null);
  const [busyAction, setBusyAction] = useState<BusyAction>('loading');
  const [errorMessage, setErrorMessage] = useState('');
  const [noticeMessage, setNoticeMessage] = useState('');

  const busy = busyAction !== 'idle';

  // 首次打开弹窗或切换会话令牌时异步探测后端 VAPID 配置、浏览器权限与本地订阅，卸载时忽略迟到回调。
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const exit = await inspectPush(token);
        if (cancelled) return;
        if (Exit.isFailure(exit)) {
          setDeviceState(null);
          setErrorMessage(formatCauseError(exit.cause, '暂时无法读取通知状态，请稍后重试'));
          return;
        }
        setDeviceState(exit.value);
      } finally {
        if (!cancelled) setBusyAction('idle');
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [token, inspectPush]);

  // refreshStatus 在用户手动点击「重新检查」或「重试」时重新探测当前设备状态。
  async function refreshStatus() {
    if (busy) return;
    setBusyAction('loading');
    setErrorMessage('');
    setNoticeMessage('');
    try {
      const exit = await inspectPush(token);
      if (Exit.isFailure(exit)) {
        setDeviceState(null);
        setErrorMessage(formatCauseError(exit.cause, '暂时无法读取通知状态，请稍后重试'));
        return;
      }
      setDeviceState(exit.value);
    } finally {
      setBusyAction('idle');
    }
  }

  // handleEnable 申请通知权限并把当前设备注册到后端推送列表。
  async function handleEnable() {
    if (busy || deviceState?.kind !== 'disabled') return;
    setBusyAction('enabling');
    setErrorMessage('');
    setNoticeMessage('');
    try {
      const exit = await enablePush({ token, vapidPublicKey: deviceState.vapidPublicKey });
      if (Exit.isFailure(exit)) {
        setErrorMessage(formatCauseError(exit.cause, '开启此设备通知失败，请稍后重试'));
        return;
      }
      setDeviceState(exit.value);
      if (exit.value.kind === 'enabled') {
        setNoticeMessage('此设备通知已开启');
      } else if (exit.value.kind === 'disabled') {
        setNoticeMessage('未授予通知权限，可随时再次点击开启');
      }
    } finally {
      setBusyAction('idle');
    }
  }

  // handleDisable 关闭当前设备的系统通知并从后端移除对应订阅。
  async function handleDisable() {
    if (busy || deviceState?.kind !== 'enabled') return;
    setBusyAction('disabling');
    setErrorMessage('');
    setNoticeMessage('');
    try {
      const exit = await disablePush({ token, vapidPublicKey: deviceState.vapidPublicKey });
      if (Exit.isFailure(exit)) {
        setErrorMessage(formatCauseError(exit.cause, '关闭此设备通知失败，请稍后重试'));
        return;
      }
      setDeviceState(exit.value);
      setNoticeMessage('已关闭此设备通知');
    } finally {
      setBusyAction('idle');
    }
  }

  // handleTest 立即向当前设备发一条测试通知，验证系统通知栏与推送通道是否畅通。
  async function handleTest() {
    if (busy || deviceState?.kind !== 'enabled') return;
    setBusyAction('testing');
    setErrorMessage('');
    setNoticeMessage('');
    try {
      const exit = await testPush({
        token,
        vapidPublicKey: deviceState.vapidPublicKey,
        endpoint: deviceState.endpoint,
      });
      if (Exit.isFailure(exit)) {
        setErrorMessage(formatCauseError(exit.cause, '发送测试通知失败，请稍后重试'));
        return;
      }
      if (exit.value === 'expired') {
        setDeviceState({ kind: 'disabled', vapidPublicKey: deviceState.vapidPublicKey });
        setErrorMessage('当前设备的通知订阅已失效，请重新开启');
        return;
      }
      setNoticeMessage('测试通知已发出，请查看设备通知栏');
    } finally {
      setBusyAction('idle');
    }
  }

  return (
    <ModalDialog
      canClose={!busy}
      closeOnBackdrop={!busy}
      className={`${DIALOG_SURFACE_CLASS} w-[min(460px,calc(100vw-32px))] max-h-app-dialog overflow-auto!`}
      ariaLabelledBy="chat-notifications-title"
      onClose={onClose}
    >
      <header className="flex items-center justify-between gap-3 border-b border-line px-5 pt-4 pb-3.5">
        <div className="min-w-0">
          <h2
            id="chat-notifications-title"
            className="m-0 text-lg leading-6 font-semibold tracking-tight"
          >
            消息通知
          </h2>
          <p className="mt-0.5 text-[14px] leading-[20px] text-ink-muted">
            离开页面后，在最终回复与等待填写凭据时提醒这台设备
          </p>
        </div>
        <button
          type="button"
          className={DIALOG_CLOSE_CLASS}
          aria-label="关闭"
          disabled={busy}
          onClick={onClose}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </header>

      <div className="flex flex-col gap-4 px-5 pt-4.5 pb-5.5">
        {busyAction === 'loading' && !deviceState && (
          <p className="m-0 text-[16px] leading-6 text-ink-muted">正在检查当前设备通知状态…</p>
        )}

        {deviceState?.kind === 'unconfigured' && (
          <div className="rounded-xl border border-line bg-canvas px-4 py-3.5 text-[15.5px] leading-6 text-ink-secondary">
            当前部署尚未配置设备推送密钥（VAPID），暂时无法开启系统通知。
          </div>
        )}

        {deviceState?.kind === 'ios_browser_guide' && (
          <div className="flex flex-col gap-2.5 rounded-xl bg-gold-soft px-4 py-3.5 text-[15.5px] leading-6 text-warning">
            <p className="m-0 font-semibold">iPhone / iPad 需先添加到主屏幕才能开启通知</p>
            <ol className="m-0 flex flex-col gap-1.5 pl-5">
              <li>点击浏览器底部的「分享」按钮，选择「添加到主屏幕」。</li>
              <li>从主屏幕点击 aether 图标打开，再回到这里开启通知。</li>
            </ol>
          </div>
        )}

        {deviceState?.kind === 'unsupported' && (
          <div className="rounded-xl border border-line bg-canvas px-4 py-3.5 text-[15.5px] leading-6 text-ink-secondary">
            当前浏览器环境不支持 Web Push 系统通知。建议使用最新版 Safari（iOS 需添加到主屏幕）、
            Edge、Chrome 或 Firefox，并确保通过 HTTPS 访问。
          </div>
        )}

        {deviceState?.kind === 'denied' && (
          <div className="flex flex-col gap-3">
            <div className="rounded-xl bg-gold-soft px-4 py-3.5 text-[15.5px] leading-6 text-warning">
              通知权限已被浏览器或系统关闭。请到浏览器站点设置或手机系统「通知」中允许 aether
              发送通知，然后点击下方重新检查。
            </div>
            <div className="flex justify-end">
              <button
                type="button"
                className={BTN_SECONDARY_CLASS}
                disabled={busy}
                onClick={() => void refreshStatus()}
              >
                重新检查
              </button>
            </div>
          </div>
        )}

        {deviceState?.kind === 'disabled' && (
          <div className="flex flex-col gap-3.5">
            <div className="rounded-xl border border-line bg-canvas px-4 py-3.5 text-[15.5px] leading-6 text-ink-secondary">
              <p className="m-0 font-semibold text-ink">此设备尚未开启通知</p>
              <p className="mt-1 mb-0 text-[14.5px] text-ink-muted">
                仅在页面处于后台或关闭状态时推送；每台常用设备需分别开启，退出登录时会自动解绑。
              </p>
            </div>
            <div className="flex justify-end">
              <button
                type="button"
                className={BTN_PRIMARY_CLASS}
                disabled={busy}
                onClick={() => void handleEnable()}
              >
                {busyAction === 'enabling' ? '正在开启…' : '开启此设备通知'}
              </button>
            </div>
          </div>
        )}

        {deviceState?.kind === 'enabled' && (
          <div className="flex flex-col gap-3.5">
            <div className="rounded-xl border border-line bg-canvas px-4 py-3.5 text-[15.5px] leading-6 text-ink-secondary">
              <p className="m-0 font-semibold text-accent-text">此设备已开启通知</p>
              <p className="mt-1 mb-0 text-[14.5px] text-ink-muted">
                当你切到后台或关闭页面时，最终回复与凭据填写提醒会发送到这台设备的系统通知栏。
              </p>
            </div>
            <div className="flex flex-wrap items-center justify-end gap-2.5">
              <button
                type="button"
                className={BTN_SECONDARY_CLASS}
                disabled={busy}
                onClick={() => void handleDisable()}
              >
                {busyAction === 'disabling' ? '正在关闭…' : '关闭此设备通知'}
              </button>
              <button
                type="button"
                className={BTN_PRIMARY_CLASS}
                disabled={busy}
                onClick={() => void handleTest()}
              >
                {busyAction === 'testing' ? '发送中…' : '发送测试通知'}
              </button>
            </div>
          </div>
        )}

        {errorMessage && (
          <div className="flex flex-col gap-2.5">
            <p
              className="m-0 rounded-lg bg-error-soft px-3 py-2 text-[14.5px] text-error"
              role="alert"
            >
              {errorMessage}
            </p>
            {!deviceState && (
              <div className="flex justify-end">
                <button
                  type="button"
                  className={BTN_SECONDARY_CLASS}
                  disabled={busy}
                  onClick={() => void refreshStatus()}
                >
                  重试
                </button>
              </div>
            )}
          </div>
        )}

        {noticeMessage && (
          <p className="m-0 text-[14.5px] text-accent-text" role="status">
            {noticeMessage}
          </p>
        )}
      </div>
    </ModalDialog>
  );
}
