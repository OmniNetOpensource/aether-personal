// 本文件在助手消息中按需播放私有 HTML 演示，隔离生成的脚本，并在收起、切换或离屏时释放画面。

import { createContext, useContext, useEffect, useId, useRef, useState } from 'react';
import { useAtomSet, useAtomValue } from '@effect/atom-react';
import { Atom } from 'effect/reactivity';
import { defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { formatFileSize, type MessageFile } from '../../lib/messageAttachments.js';
import { BTN_PRIMARY_CLASS, DIALOG_CLOSE_CLASS } from '../ModalDialog.js';
import { WorkspaceFiles } from './files.js';

// 只有真实消息正文提供展开能力。分享图片单独渲染 Markdown，只展示标题。
type ArtifactMessageState = {
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
};
export const ArtifactMessage = createContext<ArtifactMessageState | null>(null);

// 同一文件可能同时出现在聊天和历史弹窗里，按卡片实例互斥。正文和运行状态只留在当前播放器。
const activeArtifact = Atom.make<string | null>(null);
// srcDoc 需要在浏览器内同时持有源文本和解析后的文档，限制移动端预览体积，原件仍可下载。
const maxArtifactBytes = 4 * 1024 * 1024;

// 外层只装载 srcdoc，限制内层自行导航。内层继承这份策略，不改变登录页的验证框或其他站内请求。
const framePolicy =
  "default-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'";

// 在生成代码执行前保存聊天窗口，避免演示用同名变量覆盖 parent 后无法报告启动结果。
const documentPrefix = `<!doctype html><meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<style>:root { color-scheme: light dark } body { margin: 0 }</style>
<script>
{
  const chatWindow = window.parent.parent;
  const reportFailure = () => chatWindow.postMessage('artifact:error', '*');
  addEventListener('error', reportFailure);
  addEventListener('unhandledrejection', reportFailure);
  addEventListener('securitypolicyviolation', reportFailure);
  addEventListener('load', () => chatWindow.postMessage('artifact:ready', '*'));
}
</script>`;

// 下载完成后还要等演示自身发来就绪消息，外层 iframe 的 load 事件不能说明脚本正常运行。
type FrameState =
  | { status: 'loading' }
  | { status: 'starting' | 'ready'; srcDoc: string }
  | { status: 'failed'; error: string };

// 每次播放或重试单独读取文件。下载地址只在父页面使用，不能直接当作可执行的网页打开。
function ArtifactFrame({ url, title }: { url: string; title: string }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const [state, setState] = useState<FrameState>({ status: 'loading' });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const timeout = window.setTimeout(() => fail('演示加载超时'), 15000);

    // 失败时一并停止请求和消息监听，不能让迟到的就绪回执覆盖错误。
    function fail(error: string) {
      if (signal.aborted) return;
      controller.abort();
      window.clearTimeout(timeout);
      setState({ status: 'failed', error });
    }

    // 沙箱没有同源权限，只接收当前窗口的状态信号，不执行消息携带的任何操作。
    window.addEventListener(
      'message',
      (event) => {
        if (event.origin !== 'null' || event.source !== frame.current?.contentWindow?.[0]) return;
        if (event.data === 'artifact:error') fail('演示运行出错');
        if (event.data === 'artifact:ready') {
          window.clearTimeout(timeout);
          setState((current) =>
            current.status === 'starting' ? { ...current, status: 'ready' } : current,
          );
        }
      },
      { signal },
    );

    // 复用站内附件只读 Cookie。关闭或换片后即使下载已完成也不再挂载。
    async function load() {
      const response = await fetch(url, { signal, mode: 'same-origin', redirect: 'error' });
      if (!response.ok) {
        fail(response.status === 401 ? '登录已过期，请重新登录' : '演示加载失败');
        return;
      }
      const html = await response.text();
      if (signal.aborted) return;

      // 整份文档只作为双引号属性值传入，不能让生成的标记进入外层文档。
      const escapedHTML = (documentPrefix + html)
        .replaceAll('&', '&amp;')
        .replaceAll('"', '&quot;');
      const srcDoc = `<!doctype html><meta http-equiv="Content-Security-Policy" content="${framePolicy}">
<style>:root { color-scheme: light dark } body { margin: 0 } iframe { position: fixed; inset: 0; border: 0; width: 100%; height: 100% }</style>
<iframe title="交互演示" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${escapedHTML}"></iframe>`;
      setState({ status: 'starting', srcDoc });
    }
    void load().catch(() => fail('演示加载失败'));
    return () => {
      controller.abort();
      window.clearTimeout(timeout);
    };
  }, [url, attempt]);

  if (state.status === 'failed') {
    return (
      <div
        role="alert"
        className="my-auto flex items-center justify-between gap-2 rounded-md bg-error-soft px-3 py-2.5 text-sm leading-5 text-error"
      >
        {state.error}
        <button
          type="button"
          className="shrink-0 font-medium"
          onClick={() => {
            setState({ status: 'loading' });
            setAttempt((value) => value + 1);
          }}
        >
          重试
        </button>
      </div>
    );
  }

  return (
    <div className="grid min-h-0 flex-1 grid-cols-1 grid-rows-1">
      {state.status !== 'ready' && (
        <span className="place-self-center text-sm text-ink-muted [grid-area:1/1]" role="status">
          正在加载演示…
        </span>
      )}
      {state.status !== 'loading' && (
        <iframe
          ref={frame}
          className="size-full min-h-0 min-w-0 rounded-md border-0 [grid-area:1/1]"
          inert={state.status !== 'ready'}
          style={{ opacity: state.status === 'ready' ? 1 : 0 }}
          title={title}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          srcDoc={state.srcDoc}
        />
      )}
    </div>
  );
}

// 用同一个原生 dialog 在行内和顶层之间切换，避免移动 iframe 导致动画重启、用户调节的参数丢失。
function ArtifactCard({
  title,
  file,
  message,
}: {
  title: string;
  file: MessageFile;
  message: ArtifactMessageState;
}) {
  const id = useId();
  const selected = useAtomValue(activeArtifact, (current) => current === id);
  const select = useAtomSet(activeArtifact);
  const playable = file.mime_type === 'text/html' && file.size <= maxArtifactBytes;
  const playing = playable && selected && message.expanded;
  const dialog = useRef<HTMLDialogElement>(null);
  const [fullscreen, setFullscreen] = useState(false);

  // 虚拟列表保留屏幕外的行，不能只依靠卸载停止脚本。旧画面清理时不干扰刚选中的另一张卡。
  useEffect(() => {
    if (!playing) return;
    const stop = () => select((current) => (current === id ? null : current));
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) stop();
    });
    // 列表展开时保留原行位置。等虚拟列表量完新高度后，把刚打开的画面移出底部输入框的遮挡区。
    const element = dialog.current!;
    const frame = requestAnimationFrame(() => element.scrollIntoView({ block: 'center' }));
    observer.observe(element);
    const onVisibilityChange = () => {
      if (document.hidden) stop();
    };
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      document.removeEventListener('visibilitychange', onVisibilityChange);
      stop();
    };
  }, [playing, id, select]);

  // 已打开的非模态 dialog 必须先关闭才能进入顶层。保留原位高度，防止聊天列表在全屏期间跳动。
  function toggleFullscreen() {
    const element = dialog.current!;
    element.close();
    if (fullscreen) element.show();
    else element.showModal();
    setFullscreen(!fullscreen);
  }

  // 下载始终指向原始附件；类型或大小不适合播放时保留下载入口。
  const controls = (
    <div className="flex items-center gap-2">
      <div className="min-w-0 flex-1">
        <h3
          className="truncate text-[17px] leading-6 font-semibold tracking-[-0.02em]"
          title={title}
        >
          {title}
        </h3>
        <p className="truncate text-[13px] leading-5 text-ink-muted">
          {playable ? '交互演示' : '仅供下载'} · {formatFileSize(file.size)}
        </p>
      </div>
      {playable && !playing && (
        <button
          type="button"
          className={BTN_PRIMARY_CLASS}
          onClick={() => {
            message.onExpandedChange(true);
            setFullscreen(false);
            select(id);
          }}
        >
          播放
        </button>
      )}
      {playing && (
        <button
          type="button"
          className="shrink-0 text-sm font-medium text-ink-secondary hover:text-ink"
          onClick={toggleFullscreen}
        >
          {fullscreen ? '退出全屏' : '全屏'}
        </button>
      )}
      <a
        className={`${DIALOG_CLOSE_CLASS} hover:bg-surface-muted hover:text-ink`}
        href={file.url}
        download={file.name}
        title="下载演示"
        aria-label={`下载 ${file.name}`}
      >
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M12 4v11m0 0-4-4m4 4 4-4M5 19h14" />
        </svg>
      </a>
      {playing && (
        <button
          type="button"
          className={DIALOG_CLOSE_CLASS}
          title="关闭演示"
          aria-label="关闭演示"
          onClick={() => select(null)}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M6 6l12 12M18 6 6 18" />
          </svg>
        </button>
      )}
    </div>
  );

  // 停止时连同顶层 dialog 一起卸载，避免全屏关闭后仍挡住聊天操作。
  if (!playing) return <section className="openui-panel">{controls}</section>;
  return (
    <section className="openui-panel h-[clamp(420px,62dvh,620px)] has-[dialog.static>[role=alert]]:h-auto">
      <dialog
        open
        ref={dialog}
        aria-label={title}
        className={`m-0 flex w-full max-w-none max-h-none flex-col gap-3 border-0 text-ink ${
          fullscreen
            ? 'fixed inset-x-0 top-[var(--app-top,0px)] h-app-screen bg-surface pt-safe pb-composer-safe pl-[max(16px,env(safe-area-inset-left))] pr-[max(16px,env(safe-area-inset-right))]'
            : 'static h-full bg-transparent p-0'
        }`}
        onKeyDown={(event) => {
          // 保留原生 cancel，只阻止历史搜索和共享文件弹窗同时响应这次退出。
          if (fullscreen && event.key === 'Escape') event.stopPropagation();
        }}
        onCancel={(event) => {
          event.preventDefault();
          toggleFullscreen();
        }}
      >
        {controls}
        <ArtifactFrame url={file.url} title={title} />
      </dialog>
    </section>
  );
}

// 只有显式声明的 Artifact 能打开演示，普通 File 和 FileList 保留下载行为。
export const Artifact = defineComponent({
  name: 'Artifact',
  description: 'Interactive single-file HTML demonstration from a private workspace upload.',
  props: z.object({ source: z.string(), title: z.string() }),
  component: function ArtifactView({ props }) {
    const message = useContext(ArtifactMessage);
    if (!message) return <div className="openui-panel text-[15px] font-medium">{props.title}</div>;
    return (
      <WorkspaceFiles sources={[props.source]}>
        {(files) => {
          const file = files.get(props.source);
          return file ? (
            <ArtifactCard key={props.source} file={file} title={props.title} message={message} />
          ) : (
            <span className="text-sm text-ink-muted">演示暂不可用</span>
          );
        }}
      </WorkspaceFiles>
    );
  },
});
