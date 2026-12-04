// 本文件显示当前用户的实时桌面：默认只读观察不唤醒电脑，支持用户主动开机与「接管控制 / 退出控制」切换。

import { useEffect, useRef, useState } from 'react';
import { Deferred, Effect, Fiber, FiberHandle, Result, Schema } from 'effect';
import { ModalDialog } from '../../ModalDialog.js';
import { H264DesktopPlayer } from './H264DesktopPlayer.js';
import './desktopViewer.css';

// 观察状态来自后端边界；运行中的连接在 ready 后切换为 H.264 视频帧与控制指令流，不与聊天消息混用。
const DesktopStateSchema = Schema.Literals([
  'unconfigured',
  'unallocated',
  'paused',
  'missing',
  'needs_update',
  'killing',
  'killed',
]);
type DesktopState = typeof DesktopStateSchema.Type;
type DesktopMode = 'view' | 'control';

const desktopControlTakenCloseCode = 4003;

const DesktopFrameFromJsonSchema = Schema.fromJsonString(
  Schema.Union([
    Schema.Struct({
      type: Schema.Literal('ready'),
      protocol: Schema.Literal('h264v1'),
      width: Schema.Number,
      height: Schema.Number,
    }),
    Schema.Struct({ type: Schema.Literal('state'), state: DesktopStateSchema }),
  ]),
);
const decodeDesktopFrame = Schema.decodeUnknownResult(DesktopFrameFromJsonSchema);

const desktopStateLabels: Record<DesktopState, string> = {
  unconfigured: '电脑尚未配置，请联系维护者配置长期工作区。',
  unallocated: '电脑尚未启动，可等待 Agent 使用或手动启动。',
  paused: '电脑已休眠，可等待 Agent 使用或手动启动。',
  missing: '电脑当前未运行，手动启动或由 Agent 使用时会自动新建并接回原文件。',
  needs_update: '电脑环境需要更新，维护者更新后即可查看实时画面。',
  killing: '电脑正在释放，请稍候再启动或等待 Agent 下次使用。',
  killed: '电脑当前未运行，手动启动或由 Agent 使用时会自动新建并接回原文件。',
};

// 仅在实例确实处于未运行且可安全拉起的状态时展示「启动电脑」按钮。
function canStartDesktop(state: DesktopState): boolean {
  return state === 'unallocated' || state === 'paused' || state === 'missing' || state === 'killed';
}

type ViewerState =
  | { readonly kind: 'connecting' }
  | { readonly kind: 'starting' }
  | { readonly kind: 'live' }
  | { readonly kind: 'hidden' }
  | { readonly kind: 'waiting'; readonly state: DesktopState }
  | { readonly kind: 'error'; readonly message: string };

// DesktopViewer 独立持有桌面连接：只读模式不唤醒不续期，控制模式由后端持锁并自动续期，意外断开一律退回只读。
export function DesktopViewer({
  token,
  agentThinking = false,
  onClose,
}: {
  token: string;
  agentThinking?: boolean;
  onClose: () => void;
}) {
  const screen = useRef<HTMLDivElement>(null);
  const startAbort = useRef<AbortController | null>(null);
  const [mode, setMode] = useState<DesktopMode>('view');
  const [state, setState] = useState<ViewerState>({ kind: 'connecting' });
  const [notice, setNotice] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [starting, setStarting] = useState(false);

  // 组件卸载时中止尚未返回的手动启动请求，避免卸载后写入状态。
  useEffect(() => {
    return () => {
      startAbort.current?.abort();
    };
  }, []);

  // 手动启动电脑：显式发起 POST 请求拉起或重建云电脑，绝不放入自动重连循环。
  const handleStartDesktop = async () => {
    if (starting) return;
    startAbort.current?.abort();
    const controller = new AbortController();
    startAbort.current = controller;
    setNotice(null);
    setStarting(true);
    setState({ kind: 'starting' });
    try {
      const response = await fetch('/api/sandbox/desktop/start', {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}` },
        signal: controller.signal,
      });
      if (response.status === 401) {
        setState({ kind: 'error', message: '登录已失效，请重新登录后再启动电脑。' });
        return;
      }
      if (!response.ok) {
        setState({ kind: 'error', message: '启动电脑失败，请稍后重试。' });
        return;
      }
      setState({ kind: 'connecting' });
      setAttempt((value) => value + 1);
    } catch (error) {
      if (controller.signal.aborted) return;
      const message = error instanceof Error ? error.message : '启动电脑失败，请检查网络后重试。';
      setState({ kind: 'error', message: message || '启动电脑失败，请稍后重试。' });
    } finally {
      if (startAbort.current === controller) {
        startAbort.current = null;
        setStarting(false);
      }
    }
  };

  useEffect(() => {
    if (starting) return;
    const controlling = mode === 'control';
    const program = Effect.scoped(
      Effect.gen(function* () {
        const connectionHandle = yield* FiberHandle.make<void, never>();

        // 单次连接循环：建立带 mode 的认证 WebSocket，收到 ready 后交由 WebCodecs H.264 播放器渲染与交互。
        const runSessionLoop: Effect.Effect<void> = Effect.gen(function* () {
          while (!document.hidden) {
            if (!navigator.onLine) {
              if (controlling) {
                setNotice('网络已断开，已退出控制模式。');
                setMode('view');
                return;
              }
              setState({ kind: 'error', message: '网络已断开，恢复网络后会重新连接。' });
              return;
            }
            setState((current) =>
              current.kind === 'waiting' && !controlling ? current : { kind: 'connecting' },
            );

            const target = screen.current;
            if (!target || document.hidden) return;

            const shouldRetry = yield* Effect.scoped(
              Effect.gen(function* () {
                const closed = yield* Deferred.make<{
                  readonly code: number;
                  readonly keepStatus: boolean;
                  readonly retryable: boolean;
                }>();
                const handshakeHandle = yield* FiberHandle.make<void, never>();
                let player: H264DesktopPlayer | null = null;
                let keepStatus = false;
                let retryable = true;

                const channel = yield* Effect.acquireRelease(
                  Effect.sync(() => {
                    const url = new URL('/api/sandbox/desktop', location.origin);
                    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
                    const ws = new WebSocket(url);
                    ws.binaryType = 'arraybuffer';
                    return ws;
                  }),
                  (ws) =>
                    Effect.sync(() => {
                      ws.onmessage = null;
                      player?.dispose();
                      player = null;
                      ws.close();
                    }),
                );

                yield* FiberHandle.run(
                  handshakeHandle,
                  Effect.sleep('40 seconds').pipe(
                    Effect.andThen(Effect.sync(() => channel.close())),
                  ),
                );

                channel.addEventListener('open', () => {
                  try {
                    channel.send(JSON.stringify({ type: 'hello', token, mode }));
                  } catch {
                    channel.close();
                  }
                });

                channel.addEventListener('close', (event) => {
                  Effect.runFork(
                    Deferred.succeed(closed, {
                      code: event.code,
                      keepStatus,
                      retryable,
                    }),
                  );
                });

                channel.onmessage = (event: MessageEvent<unknown>) => {
                  if (typeof event.data !== 'string') {
                    keepStatus = true;
                    retryable = false;
                    setState({ kind: 'error', message: '无法读取桌面画面，请重新连接。' });
                    channel.close(4002, 'invalid desktop response');
                    return;
                  }
                  const decoded = decodeDesktopFrame(event.data);
                  if (Result.isFailure(decoded)) {
                    keepStatus = true;
                    retryable = false;
                    setState({ kind: 'error', message: '无法读取桌面画面，请重新连接。' });
                    channel.close(4002, 'invalid desktop response');
                    return;
                  }
                  if (decoded.success.type === 'state') {
                    keepStatus = true;
                    if (controlling) setMode('view');
                    setState({ kind: 'waiting', state: decoded.success.state });
                    return;
                  }
                  // 后端与前端双重执行模式隔离：只读不绑定键鼠，接管时自动聚焦画布并启用中文输入与剪贴板。
                  const instance = new H264DesktopPlayer({
                    container: target,
                    channel,
                    width: decoded.success.width,
                    height: decoded.success.height,
                    controlling,
                    onFirstFrame: () => {
                      Effect.runFork(FiberHandle.clear(handshakeHandle));
                      setState({ kind: 'live' });
                      if (controlling) {
                        instance.focus();
                      }
                    },
                    onClipboard: (text) => {
                      if (navigator.clipboard?.writeText) {
                        void navigator.clipboard.writeText(text).catch(() => {});
                      }
                    },
                    onUnsupported: () => {
                      keepStatus = true;
                      retryable = false;
                      if (controlling) setMode('view');
                      setState({
                        kind: 'error',
                        message:
                          '当前浏览器不支持硬件视频解码，请使用最新版 Chrome、Safari 或 Edge 查看电脑。',
                      });
                      channel.close(4001, 'webcodecs unsupported');
                    },
                  });
                  player = instance;
                };

                const outcome = yield* Deferred.await(closed);
                yield* FiberHandle.clear(handshakeHandle);
                if (outcome.code === 1008) {
                  if (controlling) setMode('view');
                  setState({ kind: 'error', message: '登录已失效，请重新登录后查看电脑。' });
                  return false;
                }
                // 控制连接任何非主动切换的断开都自动退回只读并给出原因，绝不在后台静默重抢控制锁。
                if (controlling) {
                  if (outcome.code === desktopControlTakenCloseCode) {
                    setNotice('已在其他窗口接管控制，当前已切回只读。');
                  } else if (!outcome.keepStatus) {
                    setNotice('控制连接已断开，已切回只读。');
                  }
                  setMode('view');
                  return false;
                }
                if (!outcome.keepStatus) {
                  setState({ kind: 'error', message: '画面连接已断开，正在重新连接…' });
                }
                return outcome.retryable;
              }),
            );

            if (!shouldRetry || document.hidden) return;
            yield* Effect.sleep('5 seconds');
          }
        });

        const start = () => {
          Effect.runFork(
            FiberHandle.run(connectionHandle, runSessionLoop, { onlyIfMissing: true }),
          );
        };
        const stop = (nextState: ViewerState) => {
          Effect.runFork(FiberHandle.clear(connectionHandle));
          setState(nextState);
        };

        // 仅在页面可见时保持连接；页面隐藏或断网时立即释放控制权并退回只读。
        yield* Effect.acquireRelease(
          Effect.sync(() => {
            const onVisibility = () => {
              if (document.hidden) {
                if (controlling) {
                  setNotice('页面切到后台，已自动退出控制。');
                  setMode('view');
                }
                stop({ kind: 'hidden' });
              } else {
                start();
              }
            };
            const onOffline = () => {
              if (controlling) {
                setNotice('网络已断开，已退出控制模式。');
                setMode('view');
              }
              stop({ kind: 'error', message: '网络已断开，恢复网络后会重新连接。' });
            };
            const onPageHide = () => {
              if (controlling) setMode('view');
              stop({ kind: 'hidden' });
            };

            document.addEventListener('visibilitychange', onVisibility);
            window.addEventListener('offline', onOffline);
            window.addEventListener('online', start);
            window.addEventListener('pagehide', onPageHide);
            window.addEventListener('pageshow', start);
            start();

            return () => {
              document.removeEventListener('visibilitychange', onVisibility);
              window.removeEventListener('offline', onOffline);
              window.removeEventListener('online', start);
              window.removeEventListener('pagehide', onPageHide);
              window.removeEventListener('pageshow', start);
            };
          }),
          (cleanup) => Effect.sync(cleanup),
        );

        yield* Effect.never;
      }),
    );

    const fiber = Effect.runFork(program);
    return () => {
      Effect.runFork(Fiber.interrupt(fiber));
    };
  }, [token, mode, attempt, starting]);

  const isControlling = mode === 'control';
  const statusSubtitle = (() => {
    if (isControlling) {
      return state.kind === 'live' ? '控制中 · Agent 电脑操作已暂停' : '正在接管控制…';
    }
    if (state.kind === 'starting') return '正在启动电脑…';
    if (state.kind === 'live') {
      return agentThinking ? '仅查看 · 实时画面 · Agent 处理中' : '仅查看 · 实时画面';
    }
    return agentThinking ? '仅查看 · 等待连接 · Agent 处理中' : '仅查看 · 等待连接';
  })();

  const toggleControl = () => {
    setNotice(null);
    setMode((current) => (current === 'control' ? 'view' : 'control'));
  };

  return (
    <ModalDialog
      closeOnBackdrop={false}
      closeOnEscape={!isControlling}
      className={`desktop-dialog${expanded ? ' desktop-dialog-expanded' : ''}${isControlling ? ' desktop-dialog-controlling' : ''}`}
      ariaLabelledBy="desktop-viewer-title"
      onClose={onClose}
    >
      <header className="desktop-viewer-header">
        <div>
          <h2 id="desktop-viewer-title">电脑</h2>
          <span className={isControlling ? 'desktop-status-controlling' : undefined}>
            {statusSubtitle}
          </span>
        </div>
        {(state.kind === 'live' || isControlling) && (
          <button
            type="button"
            className={
              isControlling
                ? 'desktop-control-btn desktop-control-btn-active'
                : 'desktop-control-btn'
            }
            onClick={toggleControl}
          >
            {isControlling ? '退出控制' : '接管控制'}
          </button>
        )}
        <button
          type="button"
          className="desktop-expand-btn"
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded ? '还原窗口' : '全屏查看'}
        </button>
        <button type="button" onClick={onClose} aria-label="关闭电脑画面">
          关闭
        </button>
      </header>
      {notice && (
        <div className="desktop-viewer-notice" role="status">
          <span>{notice}</span>
          <button type="button" onClick={() => setNotice(null)} aria-label="关闭提示">
            知道了
          </button>
        </div>
      )}
      <div className="desktop-viewer-content">
        <div
          ref={screen}
          className="desktop-screen"
          aria-label={isControlling ? '可操作的云电脑桌面画面' : 'Agent 的只读桌面画面'}
        />
        {state.kind !== 'live' && (
          <div className="desktop-viewer-status" role="status">
            {(state.kind === 'connecting' || state.kind === 'starting') && (
              <span className="desktop-spinner" aria-hidden="true" />
            )}
            <p>
              {state.kind === 'starting'
                ? '正在启动电脑，通常需要 15–30 秒…'
                : state.kind === 'waiting'
                  ? desktopStateLabels[state.state]
                  : state.kind === 'error'
                    ? state.message
                    : state.kind === 'hidden'
                      ? '页面回到前台后恢复查看。'
                      : isControlling
                        ? '正在切换为控制模式…'
                        : '正在连接电脑画面…'}
            </p>
            {state.kind === 'waiting' && canStartDesktop(state.state) && (
              <button
                type="button"
                className="desktop-primary-btn"
                onClick={() => void handleStartDesktop()}
              >
                启动电脑
              </button>
            )}
            {state.kind === 'error' && (
              <button type="button" onClick={() => setAttempt((value) => value + 1)}>
                重新连接
              </button>
            )}
          </div>
        )}
      </div>
      <footer className="desktop-viewer-footer">
        {isControlling
          ? '你正在控制电脑（按 Esc 会传给电脑，不会关闭窗口）。退出控制或关闭窗口后恢复空闲自动释放。'
          : '只读观看不会唤醒电脑或延长运行时间；点击「接管控制」可操作键鼠并暂时暂停 Agent 使用电脑。'}
      </footer>
    </ModalDialog>
  );
}
