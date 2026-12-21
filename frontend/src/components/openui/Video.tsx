// 本文件为助手回复提供 OpenUI 行内视频播放器：复用同源只读 Cookie 与字节范围传输，支持互斥播放、离屏自动暂停、失败降级与分享图静态占位。

import { useContext, useEffect, useId, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Atom } from 'effect/reactivity';
import { defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import type { MessageFile } from '../../lib/messageAttachments.js';
import { FileAttachmentCard } from '../chat/attachments/FileAttachmentCard.js';
import { ArtifactMessage, type ArtifactMessageState } from './Artifact.js';
import { WorkspaceFiles } from './files.js';

// 同一时刻只允许一个对话流视频播放，切到新视频时自动暂停旧实例。
const activeVideo = Atom.make<string | null>(null);

// 与后端 storage.PlayableVideoMIME 保持一致，避免为不支持内联播放的容器挂载 video。
const PLAYABLE_VIDEO_MIMES = new Set(['video/mp4', 'video/webm', 'video/quicktime']);

// 同源视频地址只能用于 video 元素，由服务端与边缘校验归属与字节范围。
function videoURL(source: string): string {
  return '/api/media/video?source=' + encodeURIComponent(source);
}

// formatDuration 将秒数格式化为 m:ss 或 h:mm:ss，用于静止封面的时长微胶囊。
function formatDuration(seconds: number): string | null {
  if (!Number.isFinite(seconds) || seconds <= 0) return null;
  const total = Math.round(seconds);
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const secs = total % 60;
  const paddedSecs = String(secs).padStart(2, '0');
  if (hours > 0) {
    return `${hours}:${String(minutes).padStart(2, '0')}:${paddedSecs}`;
  }
  return `${minutes}:${paddedSecs}`;
}

// VideoPlayer 负责单个可播视频的封面交互、原生控件切换、互斥播放、离屏暂停与错误降级。
function VideoPlayer({
  file,
  caption,
  message,
}: {
  file: MessageFile;
  caption?: string;
  message: ArtifactMessageState;
}) {
  const id = useId();
  const active = useAtomValue(activeVideo);
  const setActive = useAtomSet(activeVideo);
  const videoRef = useRef<HTMLVideoElement>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const [started, setStarted] = useState(false);
  const [playing, setPlaying] = useState(false);
  const [metadataReady, setMetadataReady] = useState(false);
  const [duration, setDuration] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);

  // 另一视频开始播放或当前消息被收起时，主动暂停当前视频。
  useEffect(() => {
    if ((active !== null && active !== id) || !message.expanded) {
      videoRef.current?.pause();
    }
  }, [active, id, message.expanded]);

  // 播放期间监听视口可见性与标签页切换，滚出可视区域或切后台时自动暂停。
  useEffect(() => {
    if (!playing) return;
    const pause = () => videoRef.current?.pause();
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) pause();
    });
    const node = containerRef.current;
    if (node) observer.observe(node);
    const onVisibilityChange = () => {
      if (document.hidden) pause();
    };
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      observer.disconnect();
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [playing]);

  // 卸载时释放全局活跃视频槽位，不干扰已接管的新实例。
  useEffect(() => {
    return () => {
      setActive((current) => (current === id ? null : current));
    };
  }, [id, setActive]);

  // 点击封面层展开所在消息与原生控件并起播；若浏览器拦截自动播放，原生控件仍可继续操作。
  function startPlayback() {
    message.onExpandedChange(true);
    setStarted(true);
    setActive(id);
    const element = videoRef.current;
    if (!element) return;
    void element.play().catch(() => {
      // 保留 controls 供用户再次点击触发播放。
    });
  }

  if (failed) {
    return (
      <div
        role="alert"
        className="flex max-w-[min(468px,100%)] items-center justify-between gap-3 rounded-md bg-error-soft px-3 py-2.5 text-[14px] leading-5 text-error"
      >
        <span>视频暂时无法播放</span>
        <span className="inline-flex shrink-0 items-center gap-3">
          <button
            type="button"
            className="font-medium"
            onClick={() => {
              setFailed(false);
              setStarted(false);
              setPlaying(false);
              setMetadataReady(false);
              setDuration(null);
              setAttempt((value) => value + 1);
            }}
          >
            重试
          </button>
          <a
            className="font-medium text-error no-underline hover:underline"
            href={file.url}
            download={file.name}
          >
            下载原文件
          </a>
        </span>
      </div>
    );
  }

  const label = caption || file.name;
  return (
    <figure className="openui-video m-0 w-fit min-w-[min(174px,100%)] max-w-[min(468px,100%)]">
      <div
        ref={containerRef}
        className="openui-video-surface group relative overflow-hidden rounded-lg bg-surface-muted outline-1 -outline-offset-1 outline-line"
      >
        <video
          key={attempt}
          ref={videoRef}
          className={`block max-h-[312px] max-w-full bg-surface-muted ${metadataReady ? 'h-auto w-auto' : 'min-h-[180px] w-[min(320px,100%)]'}`}
          src={videoURL(file.storage_url)}
          preload="metadata"
          playsInline
          controls={started}
          aria-label={label}
          onLoadedMetadata={({ currentTarget }) => {
            setMetadataReady(true);
            setDuration(formatDuration(currentTarget.duration));
          }}
          onPlay={() => {
            setStarted(true);
            setPlaying(true);
            setActive(id);
          }}
          onPause={() => {
            setPlaying(false);
            setActive((current) => (current === id ? null : current));
          }}
          onEnded={() => {
            setPlaying(false);
            setActive((current) => (current === id ? null : current));
          }}
          onError={() => {
            setPlaying(false);
            setActive((current) => (current === id ? null : current));
            setFailed(true);
          }}
        />
        {!started && (
          <>
            <button
              type="button"
              className="absolute inset-0 z-[1] grid place-items-center bg-transparent p-0 focus-visible:outline-gold focus-visible:-outline-offset-2"
              aria-label={`播放视频：${label}`}
              onClick={startPlayback}
            >
              <span className="grid size-11 place-items-center rounded-full bg-tray-close-bg text-on-scrim backdrop-blur-[12px] transition-[background-color,transform] duration-[160ms] group-hover:bg-tray-close-bg-hover group-active:scale-[0.96] motion-reduce:transition-none">
                <svg
                  viewBox="0 0 16 16"
                  className="ml-0.5 size-4 fill-current"
                  aria-hidden="true"
                >
                  <path d="M4.5 2.8 13.2 8 4.5 13.2V2.8Z" />
                </svg>
              </span>
            </button>
            {duration && (
              <span className="pointer-events-none absolute bottom-2.5 left-2.5 z-[1] h-[22px] rounded-full bg-tray-close-bg px-2 font-mono text-[12px] leading-[22px] font-medium text-on-scrim tabular-nums backdrop-blur-[12px]">
                {duration}
              </span>
            )}
          </>
        )}
        <a
          className={`absolute top-2.5 right-2.5 z-[2] grid size-8 place-items-center rounded-full bg-tray-close-bg text-on-scrim backdrop-blur-[12px] transition-[opacity,background-color] duration-[160ms] hover:bg-tray-close-bg-hover focus-visible:outline-on-scrim motion-reduce:transition-none ${
            started
              ? 'pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 pointer-fine:focus-visible:opacity-100'
              : ''
          }`}
          href={file.url}
          download={file.name}
          title="下载视频"
          aria-label={`下载视频：${file.name}`}
        >
          <svg
            viewBox="0 0 24 24"
            className="size-4 fill-none stroke-current stroke-[1.6] [stroke-linecap:round] [stroke-linejoin:round]"
            aria-hidden="true"
          >
            <path d="M12 4v11m0 0-4-4m4 4 4-4M5 19h14" />
          </svg>
        </a>
      </div>
      {caption && (
        <figcaption className="mt-1 text-center text-[13px] leading-5 text-ink-muted [contain:inline-size]">
          {caption}
        </figcaption>
      )}
    </figure>
  );
}

// Video 在助手正文中内联播放私有工作区视频；分享截图模式下渲染简洁静态条，非可播格式退回文件下载卡片。
export const Video = defineComponent({
  name: 'Video',
  description: 'Inline playable video from a private workspace upload.',
  props: z.object({
    source: z.string(),
    caption: z.string().optional(),
  }),
  component: function VideoView({ props }) {
    const message = useContext(ArtifactMessage);
    const caption = props.caption?.trim();
    if (!message) {
      return (
        <div className="max-w-[min(468px,100%)] rounded-md bg-surface-muted px-3 py-2.5 text-[14px] leading-5 text-ink-secondary">
          {caption ? <span className="mr-2 font-medium text-ink">{caption}</span> : null}
          视频附件，请在对话中播放
        </div>
      );
    }
    return (
      <WorkspaceFiles sources={[props.source]}>
        {(files) => {
          const file = files.get(props.source);
          if (!file) {
            return <span className="text-[14px] text-ink-muted">视频暂不可用</span>;
          }
          if (!PLAYABLE_VIDEO_MIMES.has(file.mime_type)) {
            return (
              <div className="openui-files min-w-0">
                <FileAttachmentCard variant="inline" file={file} />
              </div>
            );
          }
          return <VideoPlayer key={props.source} file={file} caption={caption} message={message} />;
        }}
      </WorkspaceFiles>
    );
  },
});
