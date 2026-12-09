// 本文件实现由 Agent 启动时悬浮在输入框上方的迷你实时画中画抽屉及无框悬浮岛展开模态：点击整卡展开 16:10 只读画面，无缝复用 H.264 视频流，支持凭据/表单抽屉自动让位。

import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Deferred, Effect, Fiber, FiberHandle, Result, Schema } from 'effect';
import { trackEvent } from '../../../lib/analytics.js';
import { ModalDialog } from '../../ModalDialog.js';
import { H264DesktopPlayer } from './H264DesktopPlayer.js';

// 观察状态来自后端边界；运行中的连接在 ready 后切换为只读 H.264 视频帧流，不与聊天消息混用。
const DesktopStateSchema = Schema.Literals([
  'unconfigured',
  'unallocated',
  'paused',
  'missing',
  'needs_update',
  'killing',
  'killed',
]);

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

// DesktopViewer 仅在 Agent 启动云电脑后挂载于输入框上方：默认迷你实时画中画，点击整卡无缝展开无框只读模态。
export function DesktopViewer({
  token,
  agentThinking = false,
  hasStackedDrawer = false,
}: {
  token: string;
  agentThinking?: boolean;
  hasStackedDrawer?: boolean;
}) {
  const [previewNode, setPreviewNode] = useState<HTMLDivElement | null>(null);
  const [expandedNode, setExpandedNode] = useState<HTMLDivElement | null>(null);
  const activeScreen = useRef<HTMLDivElement | null>(null);
  const playerRef = useRef<H264DesktopPlayer | null>(null);

  const [collapsed, setCollapsed] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [state, setState] = useState<ViewerState>({ kind: 'connecting' });
  const [attempt, setAttempt] = useState(0);

  // 凭据或通用表单抽屉出现时电脑抽屉自动折叠让位，处理完毕后自动恢复；展开模态不受影响。
  const effectiveCollapsed = collapsed || hasStackedDrawer;
  const shouldStream = expanded || !effectiveCollapsed;
  // 展开态在 Portal 完成挂载前暂留已有预览槽，避免切换瞬间触发断流重连；Portal 就绪后再无缝迁移画布。
  const activeNode = expanded
    ? (expandedNode ?? previewNode)
    : effectiveCollapsed
      ? null
      : previewNode;
  const hasActiveScreen = activeNode !== null;

  // 在渲染提交前同步当前画布挂载槽：抽屉展开态与全屏只读模态切换时直接迁移同一块 canvas，避免断流黑屏。
  useLayoutEffect(() => {
    activeScreen.current = activeNode;
    if (activeNode && playerRef.current) {
      playerRef.current.attach(activeNode);
    }
  }, [activeNode]);

  useEffect(() => {
    if (!shouldStream || !hasActiveScreen) return;
    const program = Effect.scoped(
      Effect.gen(function* () {
        const connectionHandle = yield* FiberHandle.make<void, never>();

        // 单次连接循环：建立只读认证 WebSocket，收到 ready 后交由 WebCodecs H.264 播放器硬解上屏。
        const runSessionLoop: Effect.Effect<void> = Effect.gen(function* () {
          while (!document.hidden) {
            if (!navigator.onLine) {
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
                      ws.close(1000, 'desktop viewer closed');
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
                    channel.send(JSON.stringify({ type: 'hello', token }));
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
                    // 云端实例已停止或失效：后端已同步清除活跃态，停止重试并收起模态。
                    keepStatus = true;
                    retryable = false;
                    setExpanded(false);
                    setState({ kind: 'stopped' });
                    return;
                  }
                  const target = activeScreen.current;
                  if (!target) {
                    channel.close(1000, 'desktop container hidden');
                    return;
                  }
                  const instance = new H264DesktopPlayer({
                    container: target,
                    channel,
                    width: decoded.success.width,
                    height: decoded.success.height,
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
                    },
                    onFrame: () => {
                      lastFrameAt = Date.now();
                    },
                    onUnsupported: () => {
                      keepStatus = true;
                      retryable = false;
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
                  setState({ kind: 'error', message: '登录已失效，请重新登录后查看电脑。' });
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

        // 仅在页面可见且在线时保持连接，切后台或断网时主动断开释放流量。
        yield* Effect.acquireRelease(
          Effect.sync(() => {
            const onVisibility = () => {
              if (document.hidden) {
                stop({ kind: 'hidden' });
              } else {
                start();
              }
            };
            const onOffline = () => {
              stop({ kind: 'error', message: '网络已断开，恢复网络后会重新连接。' });
            };
            const onPageHide = () => {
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
  }, [token, attempt, shouldStream, hasActiveScreen]);

  const openExpanded = () => {
    setExpanded(true);
    trackEvent('open_desktop_viewer');
  };

  const closeExpanded = () => {
    setExpanded(false);
  };

  const effectiveState: ViewerState = shouldStream ? state : { kind: 'connecting' };
  const drawerStatusLabel = agentThinking ? 'Agent 正在操作' : '空闲待命中';
  const drawerHint =
    effectiveState.kind === 'error' ? effectiveState.message : '点击画面展开查看实时桌面';

  const islandStatusLabel = (() => {
    if (effectiveState.kind === 'live') {
      return agentThinking ? 'Agent 操作中' : '云电脑';
    }
    if (effectiveState.kind === 'error') return '连接断开';
    if (effectiveState.kind === 'hidden') return '已暂停';
    if (effectiveState.kind === 'stopped') return '已停止';
    return '连接中…';
  })();

  // 复用的视频画布槽与图标按钮样式，约束 H264DesktopPlayer 挂载进容器的 canvas。
  const screenSlotClass =
    'flex items-center justify-center size-full min-h-0 overflow-hidden [&_canvas]:block [&_canvas]:size-full [&_canvas]:max-w-full [&_canvas]:max-h-full [&_canvas]:aspect-[16/10] [&_canvas]:object-contain [&_canvas]:select-none [&_canvas]:touch-none';
  const drawerIconBtnClass =
    'appearance-none border-0 bg-transparent text-ink-muted size-[30px] rounded-full grid place-items-center cursor-pointer shrink-0 transition-[background-color,color] duration-140 ease-in-out hover:bg-surface-muted hover:text-ink focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2 motion-reduce:transition-none [&_svg]:size-4 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-2 [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]';
  const drawerShellClass = hasStackedDrawer
    ? 'z-0 mx-[28px] -mb-3 max-[600px]:mx-[18px] pt-1.5 px-3 pb-[18px] rounded-t-[14px] bg-surface-muted'
    : effectiveCollapsed
      ? 'z-[1] mx-3.5 max-[600px]:mx-2 px-3 pb-[18px] max-[600px]:px-2.5 rounded-t-[18px] bg-drawer-surface'
      : 'z-[1] mx-3.5 max-[600px]:mx-2 px-3 pb-5 max-[600px]:px-2.5 max-[600px]:pb-[18px] rounded-t-[18px] bg-drawer-surface';

  return (
    <>
      <section
        className={`relative pointer-events-auto border border-bubble-border border-b-0 shadow-drawer flex flex-col text-ink transition-[padding,margin,background-color] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] motion-reduce:transition-none ${drawerShellClass}`}
        aria-label="运行中的云电脑"
      >
        {!hasStackedDrawer && (
          <button
            type="button"
            className="group appearance-none border-0 bg-transparent w-full flex justify-center pt-[7px] pb-[3px] cursor-pointer focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2"
            aria-label={effectiveCollapsed ? '展开电脑预览' : '收起电脑预览'}
            title={effectiveCollapsed ? '展开电脑预览' : '收起电脑预览'}
            onClick={() => setCollapsed((prev) => !prev)}
          >
            <span
              className="w-[34px] h-[3.5px] rounded-full bg-drawer-handle transition-[background-color,width] duration-140 ease-in-out group-hover:bg-drawer-handle-hover group-hover:w-[44px] motion-reduce:transition-none"
              aria-hidden="true"
            />
          </button>
        )}

        {effectiveCollapsed ? (
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="appearance-none border-0 bg-transparent text-inherit flex-1 min-w-0 flex items-center gap-2 py-1 px-1.5 rounded-[10px] cursor-pointer text-left transition-colors duration-140 ease-in-out hover:bg-canvas focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2 motion-reduce:transition-none"
              onClick={openExpanded}
              title="点击展开查看云电脑"
            >
              <span
                className="size-[7px] rounded-full bg-ft-sheet-fg ring-[3px] ring-ft-sheet-bg shrink-0"
                aria-hidden="true"
              />
              <span className="text-[13.5px] font-[650] text-ink leading-[1.3]">电脑运行中</span>
              <span className="text-xs text-ink-muted truncate">
                {hasStackedDrawer ? '· 已自动折叠，点击展开' : `· ${drawerStatusLabel} · 点击展开`}
              </span>
            </button>
            {!hasStackedDrawer && (
              <button
                type="button"
                className={drawerIconBtnClass}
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
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="appearance-none border-0 bg-transparent text-inherit text-left flex-1 min-w-0 flex items-center gap-3 py-1 px-1.5 rounded-md cursor-pointer transition-colors duration-140 ease-in-out hover:bg-surface-muted focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2 motion-reduce:transition-none"
              onClick={openExpanded}
              title="点击展开查看云电脑"
            >
              {/* 缩略画中画采用单格 grid 叠层呈现视频画布、加载占位与右下角全屏角标。 */}
              <span className="grid w-[112px] h-[70px] max-[600px]:w-[96px] max-[600px]:h-[60px] rounded-[9px] overflow-hidden bg-desktop-canvas border border-line shrink-0 [&>*]:col-start-1 [&>*]:row-start-1">
                <div ref={setPreviewNode} className={screenSlotClass} aria-hidden="true" />
                {!expanded && effectiveState.kind !== 'live' && (
                  <span className="grid place-items-center bg-desktop-canvas" aria-hidden="true">
                    {effectiveState.kind === 'connecting' && (
                      <span className="size-4 rounded-full border-2 border-dock-border border-t-gold animate-spin motion-reduce:animate-none" />
                    )}
                  </span>
                )}
                <span
                  className="self-end justify-self-end mr-[5px] mb-[5px] size-5 rounded-[6px] bg-dock-bg text-on-forest border border-dock-border grid place-items-center pointer-events-none [&_svg]:size-[11px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[2.2] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
                  aria-hidden="true"
                >
                  <svg viewBox="0 0 24 24">
                    <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
                  </svg>
                </span>
              </span>

              <span className="flex-1 min-w-0 flex flex-col gap-1">
                <span className="flex items-center gap-[7px] flex-wrap">
                  <span
                    className="size-[7px] rounded-full bg-ft-sheet-fg ring-[3px] ring-ft-sheet-bg shrink-0"
                    aria-hidden="true"
                  />
                  <span className="text-[13.5px] font-[650] text-ink leading-[1.3]">
                    电脑运行中
                  </span>
                  <span className="text-[11px] font-[550] py-px px-2 rounded-full bg-surface-muted text-ink-secondary leading-[1.5]">
                    {drawerStatusLabel}
                  </span>
                </span>
                <span className="text-xs text-ink-muted leading-[1.45] truncate">{drawerHint}</span>
              </span>
            </button>

            <button
              type="button"
              className={drawerIconBtnClass}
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

      {expanded && (
        <ModalDialog
          closeOnBackdrop={false}
          className="fixed top-0 inset-x-0 bottom-auto w-full h-app-screen max-w-none max-h-none m-0 p-0 overflow-hidden border-0 rounded-none bg-transparent text-on-forest"
          backdropClassName="bg-forest-deep/60 dark:bg-canvas/75 backdrop-blur-[8px]"
          ariaLabel="aether 云电脑"
          onClose={closeExpanded}
        >
          {/* 透明铺满舞台承接暗幕点击：点画面与胶囊外任意暗幕即可收起。 */}
          <div
            className="size-full pt-[max(20px,env(safe-area-inset-top))] px-6 pb-[max(20px,env(safe-area-inset-bottom))] max-[600px]:pt-[max(12px,env(safe-area-inset-top))] max-[600px]:px-2.5 max-[600px]:pb-[max(14px,env(safe-area-inset-bottom))] flex flex-col items-center justify-center gap-3.5 max-[600px]:gap-3"
            onClick={(event) => {
              if (event.target === event.currentTarget) {
                closeExpanded();
              }
            }}
          >
            {/* 16:10 无框只读画布容器；单格 grid 叠层承载视频与状态页。 */}
            <div className="grid w-[min(1440px,100%,calc((100dvh-104px)*16/10))] max-h-[calc(100%-54px)] max-[600px]:w-[min(1440px,100%,calc((100dvh-86px)*16/10))] max-[600px]:max-h-[calc(100%-52px)] aspect-[16/10] rounded-[18px] max-[600px]:rounded-[14px] overflow-hidden bg-desktop-canvas ring-1 ring-dock-border shadow-dialog [&>*]:col-start-1 [&>*]:row-start-1">
              <div
                ref={setExpandedNode}
                className={screenSlotClass}
                aria-label="Agent 的只读桌面画面"
              />
              {effectiveState.kind !== 'live' && (
                <div
                  className="flex flex-col items-center justify-center gap-3.5 p-6 text-on-forest bg-desktop-canvas text-center text-sm"
                  role="status"
                >
                  {effectiveState.kind === 'connecting' && (
                    <span
                      className="size-[26px] rounded-full border-[2.5px] border-dock-border border-t-gold animate-spin motion-reduce:animate-none"
                      aria-hidden="true"
                    />
                  )}
                  <p className="max-w-[30em] m-0 leading-[1.6]">
                    {effectiveState.kind === 'error'
                      ? effectiveState.message
                      : effectiveState.kind === 'hidden'
                        ? '页面回到前台后恢复查看。'
                        : effectiveState.kind === 'stopped'
                          ? '电脑已停止运行。'
                          : '正在连接电脑画面…'}
                  </p>
                  {effectiveState.kind === 'error' && (
                    <button
                      type="button"
                      className="appearance-none h-[34px] px-4 border border-dock-border rounded-full bg-on-forest/15 text-on-forest text-[13px] font-semibold cursor-pointer transition-[background-color,transform] duration-140 ease-in-out hover:bg-on-forest/22 active:scale-[0.97] focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2 motion-reduce:transition-none"
                      onClick={() => setAttempt((value) => value + 1)}
                    >
                      重新连接
                    </button>
                  )}
                </div>
              )}
            </div>

            {/* 底部外置磨砂胶囊岛：复用深松绿工具坞材质，容纳运行状态与关闭按钮。 */}
            <div
              className="inline-flex items-center gap-1 h-10 max-w-full py-1 pr-[5px] pl-3 rounded-full bg-forest-deep/85 border border-dock-border shadow-dock backdrop-blur-lg text-on-forest flex-none"
              role="toolbar"
              aria-label="云电脑状态条"
            >
              <span
                className="inline-flex items-center gap-[7px] pr-1.5 text-[12.5px] font-medium leading-none whitespace-nowrap text-on-forest"
                role="status"
                aria-live="polite"
              >
                <span
                  className="size-[7px] rounded-full flex-none bg-ft-sheet-fg ring-[3px] ring-ft-sheet-fg/20"
                  aria-hidden="true"
                />
                <span>{islandStatusLabel}</span>
              </span>
              <span className="w-px h-4 bg-dock-border mx-0.5 flex-none" aria-hidden="true" />
              <button
                type="button"
                className="appearance-none border-0 size-[30px] rounded-full bg-transparent text-on-forest-muted grid place-items-center cursor-pointer flex-none transition-[background-color,color,transform] duration-140 ease-in-out hover:bg-on-forest/15 hover:text-on-forest active:scale-95 focus-visible:outline-2 focus-visible:outline-gold focus-visible:outline-offset-2 motion-reduce:transition-none [&_svg]:size-3.5 [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-2 [&_svg]:[stroke-linecap:round]"
                onClick={closeExpanded}
                aria-label="收起云电脑"
                title="收起回聊天"
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M18 6 6 18M6 6l12 12" />
                </svg>
              </button>
            </div>
          </div>
        </ModalDialog>
      )}
    </>
  );
}
