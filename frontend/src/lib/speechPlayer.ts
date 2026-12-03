// 本文件实现纯 Effect 全局单例朗读播放器：复用单一音频元素兼容 iOS PWA 自动播放、管理本地预签名缓存、进度拖动、倍速与锁屏控制。

import { Effect, FiberHandle, Scope, SubscriptionRef } from 'effect';
import { ApiClient } from './api.js';
import { fetchMessageSpeechEffect } from './chatApi.js';
import { formatUserError } from './errors.js';

export type SpeechStatus = 'idle' | 'loading' | 'playing' | 'paused' | 'error';

export interface SpeechPlayerState {
  readonly status: SpeechStatus;
  readonly messageID: string | null;
  readonly currentTime: number;
  readonly duration: number;
  readonly playbackRate: number;
  readonly error: string;
}

export const speechSpeedOptions = [1, 1.25, 1.5, 2] as const;

export const initialSpeechPlayerState: SpeechPlayerState = {
  status: 'idle',
  messageID: null,
  currentTime: 0,
  duration: 0,
  playbackRate: 1,
  error: '',
};

// 极短静音 WAV（1 采样点），供点击事件同步解锁 iOS Safari / PWA 的复用音频元素。
const silentWavDataURL =
  'data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA';

// 本地缓存 20 小时（短于后端 24 小时 R2 预签名有效期），同页重播无需重复请求后端。
const localCacheTTLMs = 20 * 60 * 60 * 1000;

interface CachedSpeechURL {
  readonly url: string;
  readonly cachedAt: number;
}

export interface SpeechPlayer {
  readonly stateRef: SubscriptionRef.SubscriptionRef<SpeechPlayerState>;
  readonly play: (token: string, messageID: string) => Effect.Effect<void>;
  readonly togglePause: Effect.Effect<void>;
  readonly stop: Effect.Effect<void>;
  readonly seek: (seconds: number) => Effect.Effect<void>;
  readonly cycleSpeed: Effect.Effect<void>;
}

// 单例音频元素在模块级共享，确保按钮 onClick 同步调用栈可直接解锁同一个播放实例。
let sharedAudioElement: HTMLAudioElement | null = null;
let sharedAudioUnlocked = false;

function getSharedAudio(): HTMLAudioElement | null {
  if (typeof Audio === 'undefined') return null;
  if (!sharedAudioElement) {
    sharedAudioElement = new Audio();
    sharedAudioElement.preload = 'auto';
  }
  return sharedAudioElement;
}

// unlockSpeechAudio 必须在用户点击按钮的同步调用栈内调用，解除 iOS Safari / PWA 对异步回调中 play() 的拦截。
export function unlockSpeechAudio(): void {
  if (sharedAudioUnlocked) return;
  const audio = getSharedAudio();
  if (!audio) return;
  if (!audio.paused && audio.src && audio.src !== silentWavDataURL) {
    sharedAudioUnlocked = true;
    return;
  }
  audio.src = silentWavDataURL;
  audio.muted = true;
  const result = audio.play();
  if (result && typeof result.then === 'function') {
    void result
      .then(() => {
        if (audio.src === silentWavDataURL) {
          audio.pause();
          audio.currentTime = 0;
        }
        audio.muted = false;
        sharedAudioUnlocked = true;
      })
      .catch(() => {
        audio.muted = false;
      });
  } else {
    audio.muted = false;
    sharedAudioUnlocked = true;
  }
}

// makeSpeechPlayer 创建受 Effect Scope 托管的单例朗读播放器，离开聊天页或退出登录时自动停止播放并解绑事件。
export const makeSpeechPlayer: Effect.Effect<SpeechPlayer, never, ApiClient | Scope.Scope> =
  Effect.gen(function* () {
    const api = yield* ApiClient;
    const provideApi = <A, E>(effect: Effect.Effect<A, E, ApiClient>) =>
      Effect.provideService(effect, ApiClient, api);
    const stateRef = yield* SubscriptionRef.make<SpeechPlayerState>(initialSpeechPlayerState);
    const requestHandle = yield* FiberHandle.make<void, never>();
    const urlCache = new Map<string, CachedSpeechURL>();

    let generation = 0;
    let currentRate = 1;
    let currentMessageID: string | null = null;

    const audio = getSharedAudio();

    const updateState = (updater: (current: SpeechPlayerState) => SpeechPlayerState) => {
      Effect.runSync(SubscriptionRef.update(stateRef, updater));
    };

    const syncMediaSession = (status: SpeechStatus) => {
      if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
      if (status === 'playing' || status === 'paused') {
        navigator.mediaSession.playbackState = status;
        if (typeof MediaMetadata !== 'undefined') {
          navigator.mediaSession.metadata = new MediaMetadata({
            title: 'aether 语音朗读',
            artist: 'aether',
          });
        }
      } else {
        navigator.mediaSession.playbackState = 'none';
      }
    };

    const clearAudioSource = () => {
      if (!audio) return;
      audio.pause();
      audio.removeAttribute('src');
      audio.load();
    };

    const stop: Effect.Effect<void> = Effect.gen(function* () {
      generation += 1;
      currentMessageID = null;
      yield* FiberHandle.clear(requestHandle);
      clearAudioSource();
      syncMediaSession('idle');
      yield* SubscriptionRef.set(stateRef, {
        ...initialSpeechPlayerState,
        playbackRate: currentRate,
      });
    });

    const togglePause: Effect.Effect<void> = Effect.sync(() => {
      if (!audio || !currentMessageID) return;
      const state = Effect.runSync(SubscriptionRef.get(stateRef));
      if (state.status === 'playing') {
        audio.pause();
      } else if (state.status === 'paused') {
        audio.playbackRate = currentRate;
        void audio.play().catch(() => {
          updateState((current) =>
            current.messageID === currentMessageID
              ? { ...current, status: 'error', error: '无法恢复播放，请重新点击朗读' }
              : current,
          );
        });
      }
    });

    const seek = (seconds: number): Effect.Effect<void> =>
      Effect.sync(() => {
        if (!audio || !currentMessageID) return;
        const duration = Number.isFinite(audio.duration) ? audio.duration : 0;
        if (duration <= 0) return;
        const clamped = Math.max(0, Math.min(duration, seconds));
        audio.currentTime = clamped;
        updateState((current) =>
          current.messageID === currentMessageID ? { ...current, currentTime: clamped } : current,
        );
      });

    const cycleSpeed: Effect.Effect<void> = Effect.sync(() => {
      const currentIndex = speechSpeedOptions.indexOf(
        currentRate as (typeof speechSpeedOptions)[number],
      );
      const nextRate = speechSpeedOptions[(currentIndex + 1) % speechSpeedOptions.length];
      currentRate = nextRate;
      if (audio) audio.playbackRate = nextRate;
      updateState((current) => ({ ...current, playbackRate: nextRate }));
    });

    const startPlayback = (messageID: string, url: string, expectedGen: number) => {
      if (expectedGen !== generation || !audio) return;
      audio.muted = false;
      audio.src = url;
      audio.playbackRate = currentRate;
      audio.currentTime = 0;
      void audio.play().catch((err: unknown) => {
        if (expectedGen !== generation) return;
        urlCache.delete(messageID);
        const detail =
          err instanceof Error && err.name === 'NotAllowedError'
            ? '浏览器阻止了自动播放，请再次点击播放'
            : '音频播放失败，请点击重试';
        syncMediaSession('error');
        updateState((current) =>
          current.messageID === messageID
            ? { ...current, status: 'error', error: detail }
            : current,
        );
      });
    };

    const play = (token: string, messageID: string): Effect.Effect<void> =>
      Effect.gen(function* () {
        const myGen = ++generation;
        currentMessageID = messageID;
        yield* FiberHandle.clear(requestHandle);

        if (audio) {
          audio.pause();
        }

        const cached = urlCache.get(messageID);
        if (cached && Date.now() - cached.cachedAt < localCacheTTLMs) {
          yield* SubscriptionRef.set(stateRef, {
            status: 'loading',
            messageID,
            currentTime: 0,
            duration: 0,
            playbackRate: currentRate,
            error: '',
          });
          startPlayback(messageID, cached.url, myGen);
          return;
        }

        yield* SubscriptionRef.set(stateRef, {
          status: 'loading',
          messageID,
          currentTime: 0,
          duration: 0,
          playbackRate: currentRate,
          error: '',
        });

        const task = provideApi(fetchMessageSpeechEffect(token, messageID)).pipe(
          Effect.match({
            onSuccess: (result) => {
              if (myGen !== generation) return;
              urlCache.set(messageID, { url: result.url, cachedAt: Date.now() });
              startPlayback(messageID, result.url, myGen);
            },
            onFailure: (error) => {
              if (myGen !== generation) return;
              syncMediaSession('error');
              updateState((current) =>
                current.messageID === messageID
                  ? {
                      ...current,
                      status: 'error',
                      error: formatUserError(error, '朗读语音生成失败，请重试'),
                    }
                  : current,
              );
            },
          }),
        );

        yield* FiberHandle.run(requestHandle, task);
      });

    // 绑定浏览器音频与 Media Session 事件，在 Scope 释放时完整清理。
    yield* Effect.acquireRelease(
      Effect.sync(() => {
        if (!audio) return () => {};

        const isRealSource = () =>
          Boolean(currentMessageID && audio.src && audio.src !== silentWavDataURL);

        const onDuration = () => {
          if (!isRealSource()) return;
          const duration = Number.isFinite(audio.duration) ? audio.duration : 0;
          updateState((current) =>
            current.messageID === currentMessageID ? { ...current, duration } : current,
          );
        };

        const onTimeUpdate = () => {
          if (!isRealSource()) return;
          const duration = Number.isFinite(audio.duration) ? audio.duration : 0;
          updateState((current) =>
            current.messageID === currentMessageID
              ? {
                  ...current,
                  currentTime: audio.currentTime,
                  duration: duration > 0 ? duration : current.duration,
                }
              : current,
          );
        };

        const onPlay = () => {
          if (!isRealSource()) return;
          audio.playbackRate = currentRate;
          syncMediaSession('playing');
          updateState((current) =>
            current.messageID === currentMessageID
              ? { ...current, status: 'playing', error: '' }
              : current,
          );
        };

        const onPause = () => {
          if (!isRealSource() || audio.ended) return;
          syncMediaSession('paused');
          updateState((current) =>
            current.messageID === currentMessageID && current.status === 'playing'
              ? { ...current, status: 'paused' }
              : current,
          );
        };

        const onEnded = () => {
          if (!isRealSource()) return;
          currentMessageID = null;
          syncMediaSession('idle');
          updateState((current) => ({
            ...initialSpeechPlayerState,
            playbackRate: current.playbackRate,
          }));
        };

        const onError = () => {
          if (!isRealSource()) return;
          if (currentMessageID) urlCache.delete(currentMessageID);
          syncMediaSession('error');
          updateState((current) =>
            current.messageID === currentMessageID
              ? { ...current, status: 'error', error: '音频加载失败，请点击重试' }
              : current,
          );
        };

        audio.addEventListener('loadedmetadata', onDuration);
        audio.addEventListener('durationchange', onDuration);
        audio.addEventListener('timeupdate', onTimeUpdate);
        audio.addEventListener('play', onPlay);
        audio.addEventListener('pause', onPause);
        audio.addEventListener('ended', onEnded);
        audio.addEventListener('error', onError);

        if (typeof navigator !== 'undefined' && 'mediaSession' in navigator) {
          try {
            navigator.mediaSession.setActionHandler('play', () => {
              Effect.runSync(togglePause);
            });
            navigator.mediaSession.setActionHandler('pause', () => {
              Effect.runSync(togglePause);
            });
            navigator.mediaSession.setActionHandler('stop', () => {
              Effect.runFork(stop);
            });
          } catch {
            // 部分浏览器不支持特定 MediaSession 动作，忽略即可。
          }
        }

        return () => {
          audio.removeEventListener('loadedmetadata', onDuration);
          audio.removeEventListener('durationchange', onDuration);
          audio.removeEventListener('timeupdate', onTimeUpdate);
          audio.removeEventListener('play', onPlay);
          audio.removeEventListener('pause', onPause);
          audio.removeEventListener('ended', onEnded);
          audio.removeEventListener('error', onError);
          clearAudioSource();
          syncMediaSession('idle');
        };
      }),
      (cleanup) => Effect.sync(cleanup),
    );

    return {
      stateRef,
      play,
      togglePause,
      stop,
      seek,
      cycleSpeed,
    };
  });
