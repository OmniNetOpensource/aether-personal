// 本文件实现助手气泡底部的内联语音朗读入口与细微声波播放器：待机时作为操作栏按钮展示，播放时原地展开可拖动声波胶囊。

import { memo, useRef } from 'react';
import type { PointerEvent as ReactPointerEvent, KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import {
  chatStateAtom,
  cycleSpeechSpeedAtom,
  playMessageSpeechAtom,
  seekMessageSpeechAtom,
  speechPlayerStateAtom,
  stopMessageSpeechAtom,
  toggleMessageSpeechAtom,
} from '../../../lib/runtime.js';
import { initialSpeechPlayerState, unlockSpeechAudio } from '../../../lib/speechPlayer.js';

// 56 根有机声波高度，桌面端全部铺满、窄屏端由 CSS 隔根隐藏以保持均匀呼吸感。
const waveformHeights = [
  5, 7, 11, 15, 10, 6, 12, 18, 21, 15, 9, 13, 19, 14, 8, 6, 11, 16, 22, 17, 12, 8, 14, 19, 15, 10,
  7, 13, 18, 21, 16, 11, 7, 12, 17, 20, 14, 9, 6, 11, 16, 19, 13, 8, 12, 17, 14, 9, 7, 11, 15, 12,
  8, 6, 8, 5,
] as const;

// formatClock 将秒数格式化为 m:ss，音频时长尚未就绪时显示占位。
function formatClock(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '0:00';
  const totalSeconds = Math.floor(seconds);
  const minutes = Math.floor(totalSeconds / 60);
  const remainder = String(totalSeconds % 60).padStart(2, '0');
  return `${minutes}:${remainder}`;
}

// InlineSpeechPlayer 按 messageID 细粒度订阅全局播放器，仅当前朗读消息随进度重渲染，其余气泡保持静止。
export const InlineSpeechPlayer = memo(function InlineSpeechPlayer({
  messageID,
}: {
  messageID: string;
}) {
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const speech = useAtomValue(speechPlayerStateAtom, (state) =>
    state.messageID === messageID ? state : initialSpeechPlayerState,
  );
  const playSpeech = useAtomSet(playMessageSpeechAtom);
  const toggleSpeech = useAtomSet(toggleMessageSpeechAtom);
  const stopSpeech = useAtomSet(stopMessageSpeechAtom);
  const seekSpeech = useAtomSet(seekMessageSpeechAtom);
  const cycleSpeed = useAtomSet(cycleSpeechSpeedAtom);

  const waveRef = useRef<HTMLDivElement>(null);
  const draggingRef = useRef(false);

  if (!token) return null;

  const startReadAloud = () => {
    unlockSpeechAudio();
    playSpeech({ token, messageID });
  };

  // 内联朗读胶囊各状态共用布局与按钮基元，保证加载、播放与出错态无缝切换。
  const dockBaseClass =
    'flex min-w-[min(360px,100%)] flex-[1_0_100%] items-center gap-[10px] border max-[699px]:min-w-[min(260px,100%)] max-[699px]:gap-[8px]';
  const normalDockClass = `${dockBaseClass} rounded-full border-speech-border bg-speech-surface py-[5px] pr-[7px] pl-[5px]`;
  const playButtonClass =
    'grid size-[30px] shrink-0 place-items-center rounded-full border-0 bg-speech-play-bg p-0 text-speech-play-fg transition-[scale] duration-[120ms] ease-in-out active:scale-[0.94] motion-reduce:transition-none [&_svg]:size-[12px] [&_svg]:fill-current';
  const dismissButtonBaseClass =
    'grid size-[22px] place-items-center rounded-full border-0 bg-transparent p-0 hover:bg-speech-surface-hover hover:text-ink [&_svg]:size-[12px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-2 [&_svg]:[stroke-linecap:round]';

  if (speech.status === 'idle') {
    return (
      <button
        type="button"
        className="inline-flex h-[28px] shrink-0 items-center gap-[5px] rounded-full border-0 bg-transparent pr-[10px] pl-[7px] text-[13px] font-medium whitespace-nowrap text-ink-muted transition-[background-color,color] duration-[140ms] ease-in-out first:-ml-[7px] hover:bg-speech-surface hover:text-accent-text pointer-coarse:min-h-[36px] motion-reduce:transition-none [&_svg]:size-[15px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.9] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
        aria-label="朗读这条消息"
        onClick={startReadAloud}
      >
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M11 5 6 9H3v6h3l5 4V5Z" />
          <path d="M15.5 8.5a5 5 0 0 1 0 7" />
          <path d="M18.5 6a8.5 8.5 0 0 1 0 12" />
        </svg>
        <span>朗读</span>
      </button>
    );
  }

  if (speech.status === 'loading') {
    return (
      <div data-speech-dock className={normalDockClass} role="status" aria-live="polite">
        <button
          type="button"
          className={playButtonClass}
          aria-label="取消生成语音"
          title="取消"
          onClick={() => stopSpeech(undefined)}
        >
          <span
            className="size-[13px] rounded-full border-2 border-current border-r-transparent animate-spin [animation-duration:750ms] motion-reduce:animate-none"
            aria-hidden="true"
          />
        </button>
        <div className="flex min-w-0 flex-1 flex-col gap-[5px] pr-[4px]">
          <span className="text-[12.5px] leading-[1.2] text-ink-muted">正在生成语音…</span>
          <div
            className="h-[3px] w-full overflow-hidden rounded-full bg-speech-wave-idle"
            aria-hidden="true"
          >
            <div className="h-full w-[36%] rounded-full bg-speech-wave-played animate-speech-loading motion-reduce:animate-none" />
          </div>
        </div>
        <button
          type="button"
          className={`${dismissButtonBaseClass} text-ink-muted`}
          aria-label="取消朗读"
          title="取消"
          onClick={() => stopSpeech(undefined)}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </div>
    );
  }

  if (speech.status === 'error') {
    return (
      <div
        data-speech-dock
        className={`${dockBaseClass} rounded-md border-error/22 bg-error-soft px-[10px] py-[7px] text-error`}
        role="alert"
      >
        <span className="min-w-0 flex-1 text-[12.5px] leading-[1.4]">
          {speech.error || '朗读语音生成失败，请重试'}
        </span>
        <button
          type="button"
          className="h-[24px] shrink-0 rounded-full border-0 bg-error px-[10px] text-[12px] font-semibold text-surface"
          onClick={startReadAloud}
        >
          重试
        </button>
        <button
          type="button"
          className={`${dismissButtonBaseClass} text-inherit`}
          aria-label="关闭朗读错误提示"
          title="关闭"
          onClick={() => stopSpeech(undefined)}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </div>
    );
  }

  const isPlaying = speech.status === 'playing';
  const duration = speech.duration > 0 ? speech.duration : 0;
  const ratio = duration > 0 ? Math.max(0, Math.min(1, speech.currentTime / duration)) : 0;
  const playedBars = Math.round(ratio * waveformHeights.length);

  const seekByClientX = (clientX: number) => {
    const el = waveRef.current;
    if (!el || duration <= 0) return;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0) return;
    const nextRatio = Math.max(0, Math.min(1, (clientX - rect.left) / rect.width));
    seekSpeech(nextRatio * duration);
  };

  const handleWavePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (duration <= 0) return;
    draggingRef.current = true;
    event.currentTarget.setPointerCapture(event.pointerId);
    seekByClientX(event.clientX);
  };

  const handleWavePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!draggingRef.current) return;
    seekByClientX(event.clientX);
  };

  const handleWavePointerUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!draggingRef.current) return;
    draggingRef.current = false;
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
  };

  const handleWaveKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (duration <= 0) return;
    if (event.key === 'ArrowRight') {
      event.preventDefault();
      seekSpeech(speech.currentTime + 5);
    } else if (event.key === 'ArrowLeft') {
      event.preventDefault();
      seekSpeech(speech.currentTime - 5);
    }
  };

  return (
    <div data-speech-dock className={normalDockClass} aria-label="语音朗读播放器">
      <button
        type="button"
        className={playButtonClass}
        aria-label={isPlaying ? '暂停朗读' : '继续朗读'}
        title={isPlaying ? '暂停' : '继续'}
        onClick={() => toggleSpeech(undefined)}
      >
        {isPlaying ? (
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <rect x="6.5" y="5" width="3.8" height="14" rx="1.2" />
            <rect x="13.7" y="5" width="3.8" height="14" rx="1.2" />
          </svg>
        ) : (
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M8.5 5.5v13l10-6.5-10-6.5Z" />
          </svg>
        )}
      </button>

      <div
        ref={waveRef}
        className="flex h-[24px] min-w-[96px] flex-1 cursor-pointer touch-none items-center justify-between gap-[2px] px-[2px] select-none max-[699px]:[&>span:nth-child(even)]:hidden"
        role="slider"
        tabIndex={0}
        aria-label="朗读进度"
        aria-valuemin={0}
        aria-valuemax={Math.round(duration)}
        aria-valuenow={Math.round(speech.currentTime)}
        onPointerDown={handleWavePointerDown}
        onPointerMove={handleWavePointerMove}
        onPointerUp={handleWavePointerUp}
        onPointerCancel={handleWavePointerUp}
        onKeyDown={handleWaveKeyDown}
      >
        {waveformHeights.map((height, index) => {
          const isPlayed = index < playedBars;
          const isLive = isPlaying && index === playedBars - 1;
          return (
            <span
              key={index}
              className={`w-[2.5px] rounded-full transition-[background-color,transform] duration-[120ms] ease-in-out motion-reduce:transition-none ${
                isLive
                  ? 'bg-speech-wave-played animate-speech-bar motion-reduce:animate-none'
                  : isPlayed
                    ? 'bg-speech-wave-played'
                    : 'bg-speech-wave-idle'
              }`}
              style={{ height: `${height}px` }}
            />
          );
        })}
      </div>

      <div className="inline-flex shrink-0 items-center gap-[6px]">
        <span className="text-[11.5px] tracking-[-0.01em] text-ink-muted tabular-nums">
          {formatClock(speech.currentTime)}
          {duration > 0 ? ` / ${formatClock(duration)}` : ''}
        </span>
        <button
          type="button"
          className="h-[22px] rounded-full border-0 bg-surface px-[7px] text-[11.5px] font-semibold text-ink tabular-nums shadow-xs hover:bg-speech-surface-hover"
          aria-label={`当前倍速 ${speech.playbackRate} 倍，点击切换`}
          title="切换朗读倍速"
          onClick={() => cycleSpeed(undefined)}
        >
          {speech.playbackRate}×
        </button>
        <button
          type="button"
          className={`${dismissButtonBaseClass} text-ink-muted`}
          aria-label="停止朗读并收起"
          title="停止"
          onClick={() => stopSpeech(undefined)}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      </div>
    </div>
  );
});
