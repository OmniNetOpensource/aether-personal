// 本文件实现由 Agent 启动时悬浮在输入框上方的迷你实时画中画抽屉（方案 A）及全屏接管视图：整卡点击全屏、无缝复用 H.264 视频流，支持接管控制与凭据抽屉自动让位。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Deferred, Effect, Fiber, FiberHandle, Result, Schema } from 'effect';
import { ModalDialog } from '../../ModalDialog.js';
import { H264DesktopPlayer } from './H264DesktopPlayer.js';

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
type DesktopMode = 'view' | 'control';

const desktopControlTakenCloseCode = 4003;
const desktopStreamStalledCloseCode = 4004;
// 沙箱 ffmpeg 持续 30 FPS 推流；前台可见时连续 12 秒无任何解码帧上屏则判定画面卡死，主动断开触发重连。
const desktopStreamStallTimeoutMs = 12_000;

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

type ViewerState =
  | { readonly kind: 'connecting' }
  | { readonly kind: 'live' }
  | { readonly kind: 'hidden' }
  | { readonly kind: 'stopped' }
  | { readonly kind: 'error'; readonly message: string };

// DesktopViewer 仅在 Agent 启动云电脑后挂载于输入框上方：默认迷你实时画中画，点击整卡无缝进入全屏并支持接管控制。
export function DesktopViewer({
  token,
  agentThinking = false,
  hasCredentialDrawer = false,
}: {
  token: string;
  agentThinking?: boolean;
  hasCredentialDrawer?: boolean;
}) {
  const previewScreen = useRef<HTMLDivElement>(null);
  const fullscreenScreen = useRef<HTMLDivElement>(null);
  const activeScreen = useRef<HTMLDivElement | null>(null);
  const playerRef = useRef<H264DesktopPlayer | null>(null);

  const [collapsed, setCollapsed] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const [mode, setMode] = useState<DesktopMode>('view');
  const [state, setState] = useState<ViewerState>({ kind: 'connecting' });
  const [notice, setNotice] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);

  // 凭据抽屉出现时电脑抽屉自动折叠让位，凭据处理完毕后自动恢复；全屏态不受影响。
  const effectiveCollapsed = collapsed || hasCredentialDrawer;
  const shouldStream = fullscreen || !effectiveCollapsed;
  const isControlling = fullscreen && mode === 'control';

  // 在渲染提交前同步当前画布挂载槽：抽屉展开态与全屏只读态切换时直接迁移同一块 canvas，避免断流黑屏。
  useLayoutEffect(() => {
    const target = fullscreen
      ? fullscreenScreen.current
      : effectiveCollapsed
        ? null
        : previewScreen.current;
    activeScreen.current = target;
    if (target && playerRef.current) {
      playerRef.current.attach(target);
      if (isControlling) {
        playerRef.current.focus();
      }
    }
  }, [fullscreen, effectiveCollapsed, isControlling]);

  useEffect(() => {
    if (!shouldStream) return;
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
            setState({ kind: 'connecting' });

            if (!activeScreen.current || document.hidden) return;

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
                let lastFrameAt = 0;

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
                      if (playerRef.current === player) {
                        playerRef.current = null;
                      }
                      player?.dispose();
                      player = null;
                      ws.close();
                    }),
                );

                yield* FiberHandle.run(
                  handshakeHandle,
                  Effect.sleep('40 seconds').pipe(
                    Effect.andThen(
                      Effect.gen(function* () {
                        channel.close();
                        // 半开连接下浏览器可能延迟派发 close 事件，直接完成 closed 触发作用域释放与重连。
                        yield* Deferred.succeed(closed, {
                          code: 1006,
                          keepStatus,
                          retryable,
                        });
                      }),
                    ),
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
                    // 云端实例已停止或失效：后端已同步清除活跃态，停止重试并收起全屏。
                    keepStatus = true;
                    retryable = false;
                    if (controlling) setMode('view');
                    setFullscreen(false);
                    setState({ kind: 'stopped' });
                    return;
                  }
                  const target = activeScreen.current;
                  if (!target) {
                    channel.close(1000, 'desktop container hidden');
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
                      lastFrameAt = Date.now();
                      // 收到首帧后把超时协程切换为轻量级周期巡检，热路径只更新时间戳，避免 30 FPS 频繁重建 Fiber。
                      Effect.runFork(
                        FiberHandle.run(
                          handshakeHandle,
                          Effect.gen(function* () {
                            while (channel.readyState === WebSocket.OPEN) {
                              yield* Effect.sleep('3 seconds');
                              if (
                                !document.hidden &&
                                channel.readyState === WebSocket.OPEN &&
                                Date.now() - lastFrameAt >= desktopStreamStallTimeoutMs
                              ) {
                                channel.close(
                                  desktopStreamStalledCloseCode,
                                  'desktop stream stalled',
                                );
                                yield* Deferred.succeed(closed, {
                                  code: desktopStreamStalledCloseCode,
                                  keepStatus,
                                  retryable,
                                });
                                return;
                              }
                            }
                          }),
                        ),
                      );
                      setState({ kind: 'live' });
                      if (controlling) {
                        instance.focus();
                      }
                    },
                    onFrame: () => {
                      lastFrameAt = Date.now();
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
                  playerRef.current = instance;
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
  }, [token, mode, attempt, shouldStream]);

  const enterFullscreen = () => {
    setNotice(null);
    setFullscreen(true);
  };

  const exitFullscreen = () => {
    setNotice(null);
    setMode('view');
    setFullscreen(false);
  };

  const toggleControl = () => {
    setNotice(null);
    setMode((current) => (current === 'control' ? 'view' : 'control'));
  };

  const effectiveState: ViewerState = shouldStream ? state : { kind: 'connecting' };
  const drawerStatusLabel = agentThinking ? 'Agent 正在操作' : '空闲待命中';
  const drawerHint =
    effectiveState.kind === 'error'
      ? effectiveState.message
      : '点击画面全屏查看，可随时接管控制';

  const fullscreenSubtitle = (() => {
    if (isControlling) {
      return effectiveState.kind === 'live' ? '控制中 · Agent 电脑操作已暂停' : '正在接管控制…';
    }
    if (effectiveState.kind === 'live') {
      return agentThinking ? '仅查看 · 实时画面 · Agent 正在操作' : '仅查看 · 实时画面';
    }
    return agentThinking ? '仅查看 · 正在连接 · Agent 正在操作' : '仅查看 · 正在连接';
  })();

  return (
    <>
      <section
        className={`desktop-drawer${effectiveCollapsed ? ' is-collapsed' : ''}${hasCredentialDrawer ? ' is-under-cred' : ''}`}
        aria-label="运行中的云电脑"
      >
        {!hasCredentialDrawer && (
          <button
            type="button"
            className="desktop-drawer-handle-row"
            aria-label={effectiveCollapsed ? '展开电脑预览' : '收起电脑预览'}
            title={effectiveCollapsed ? '展开电脑预览' : '收起电脑预览'}
            onClick={() => setCollapsed((prev) => !prev)}
          >
            <span className="desktop-drawer-handle-bar" aria-hidden="true" />
          </button>
        )}

        {effectiveCollapsed ? (
          <div className="desktop-drawer-compact">
            <button
              type="button"
              className="desktop-drawer-compact-trigger"
              onClick={enterFullscreen}
              title="点击全屏查看并接管电脑"
            >
              <span className="desktop-live-dot" aria-hidden="true" />
              <span className="desktop-drawer-title">电脑运行中</span>
              <span className="desktop-drawer-compact-hint">
                {hasCredentialDrawer ? '· 已自动折叠，点击全屏' : `· ${drawerStatusLabel} · 点击全屏`}
              </span>
            </button>
            {!hasCredentialDrawer && (
              <button
                type="button"
                className="desktop-drawer-icon-btn"
                aria-label="展开电脑预览"
                title="展开电脑预览"
                onClick={() => setCollapsed(false)}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="m18 15-6-6-6 6" />
                </svg>
              </button>
            )}
          </div>
        ) : (
          <div className="desktop-drawer-row">
            <button
              type="button"
              className="desktop-drawer-trigger"
              onClick={enterFullscreen}
              title="点击全屏查看并接管电脑"
            >
              <span className="desktop-drawer-thumb">
                <div
                  ref={previewScreen}
                  className="desktop-screen desktop-drawer-screen"
                  aria-hidden="true"
                />
                {!fullscreen && effectiveState.kind !== 'live' && (
                  <span className="desktop-drawer-thumb-placeholder" aria-hidden="true">
                    {effectiveState.kind === 'connecting' && <span className="desktop-spinner-sm" />}
                  </span>
                )}
                <span className="desktop-drawer-expand-glyph" aria-hidden="true">
                  <svg viewBox="0 0 24 24">
                    <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
                  </svg>
                </span>
              </span>

              <span className="desktop-drawer-meta">
                <span className="desktop-drawer-meta-top">
                  <span className="desktop-live-dot" aria-hidden="true" />
                  <span className="desktop-drawer-title">电脑运行中</span>
                  <span className="desktop-drawer-pill">{drawerStatusLabel}</span>
                </span>
                <span className="desktop-drawer-hint">{drawerHint}</span>
              </span>
            </button>

            <button
              type="button"
              className="desktop-drawer-icon-btn"
              aria-label="收起电脑预览"
              title="收起电脑预览"
              onClick={() => setCollapsed(true)}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="m6 9 6 6 6-6" />
              </svg>
            </button>
          </div>
        )}
      </section>

      {fullscreen && (
        <ModalDialog
          closeOnBackdrop={false}
          closeOnEscape={!isControlling}
          className={`desktop-dialog${isControlling ? ' desktop-dialog-controlling' : ''}`}
          ariaLabelledBy="desktop-viewer-title"
          onClose={exitFullscreen}
        >
          <header className="desktop-viewer-header">
            <div className="desktop-viewer-heading">
              <span
                className={`desktop-live-dot${isControlling ? ' is-controlling' : ''}`}
                aria-hidden="true"
              />
              <div>
                <h2 id="desktop-viewer-title">aether 电脑</h2>
                <span className={isControlling ? 'desktop-status-controlling' : undefined}>
                  {fullscreenSubtitle}
                </span>
              </div>
            </div>
            {(effectiveState.kind === 'live' || isControlling) && (
              <button
                type="button"
                className={
                  isControlling
                    ? 'desktop-control-btn desktop-control-btn-release'
                    : 'desktop-control-btn desktop-control-btn-takeover'
                }
                onClick={toggleControl}
              >
                {isControlling ? '交还给 Agent' : '接管控制'}
              </button>
            )}
            <button type="button" onClick={exitFullscreen} aria-label="收起电脑画面回到聊天">
              收起回聊天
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
              ref={fullscreenScreen}
              className="desktop-screen"
              aria-label={isControlling ? '可操作的云电脑桌面画面' : 'Agent 的只读桌面画面'}
            />
            {effectiveState.kind !== 'live' && (
              <div className="desktop-viewer-status" role="status">
                {effectiveState.kind === 'connecting' && (
                  <span className="desktop-spinner" aria-hidden="true" />
                )}
                <p>
                  {effectiveState.kind === 'error'
                    ? effectiveState.message
                    : effectiveState.kind === 'hidden'
                      ? '页面回到前台后恢复查看。'
                      : effectiveState.kind === 'stopped'
                        ? '电脑已停止运行。'
                        : isControlling
                          ? '正在切换为控制模式…'
                          : '正在连接电脑画面…'}
                </p>
                {effectiveState.kind === 'error' && (
                  <button type="button" onClick={() => setAttempt((value) => value + 1)}>
                    重新连接
                  </button>
                )}
              </div>
            )}
          </div>

          <footer className="desktop-viewer-footer">
            {isControlling
              ? '你正在控制电脑（按 Esc 会传给电脑，不会关闭全屏）；完成后点击「交还给 Agent」恢复空闲自动释放。'
              : '只读观看不会打断 Agent 运行；点击「接管控制」可操作键鼠并暂时暂停 Agent 使用电脑。'}
          </footer>
        </ModalDialog>
      )}
    </>
  );
}
