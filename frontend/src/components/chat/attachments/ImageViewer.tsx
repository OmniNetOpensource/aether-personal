// 本文件处理大图的缩放、平移、旋转和原图下载。手势只作用于当前弹窗，保留浏览器的图片菜单。

import { useEffect, useEffectEvent, useRef, useState, type PointerEvent } from 'react';

// 指针位置和位移均用视口的 CSS 像素表示。
type Point = { x: number; y: number };

// 每次打开、切图和还原都从完整显示开始，倍率相对当前可用空间计算。
const initialView = { zoom: 1, x: 0, y: 0, rotation: 0 };

// 拖动到边缘时仍让图片覆盖可用区域，较短的一边始终居中。
function clampOffset(offset: number, imageSize: number, available: number) {
  const limit = Math.max(0, (imageSize - available) / 2);
  return Math.max(-limit, Math.min(limit, offset));
}

// 点击和捏合共用两点距离，不依赖设备像素密度。
function distance(a: Point, b: Point) {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

// 由父级按原图地址挂载。切图时旧请求、手势和变换状态一起离开，不影响下一张。
export function ImageViewer({
  url,
  name,
  downloadURL,
  onMove,
  onClose,
}: {
  url: string;
  name: string;
  downloadURL: string;
  onMove: (step: number) => void;
  onClose: () => void;
}) {
  const stage = useRef<HTMLDivElement>(null);
  const frame = useRef<HTMLDivElement>(null);
  const [bounds, setBounds] = useState<DOMRect | null>(null);
  const [size, setSize] = useState<{ width: number; height: number } | 'error' | null>(null);
  const [view, setView] = useState(initialView);

  // 手势起点只用于区分滑动、拖动和短按。双指操作一开始就取消单指切图。
  const pointers = useRef(new Map<number, Point>());
  const start = useRef<(Point & { time: number; image: boolean; swipe: boolean }) | null>(null);
  const lastTap = useRef<(Point & { time: number }) | null>(null);

  // 旋转 90° 后交换宽高再计算适应比例。小图默认显示原始尺寸。
  const original = size === 'error' ? null : size;
  const dimensions =
    original && view.rotation % 180 !== 0
      ? { width: original.height, height: original.width }
      : original;
  const ready = dimensions !== null && bounds !== null;
  const fit = ready
    ? Math.min(1, bounds.width / dimensions.width, bounds.height / dimensions.height)
    : 1;
  const scale = fit * view.zoom;
  const originalZoom = 1 / fit;
  const atOriginal = view.zoom === originalZoom;
  // 既能放大较小的图片，也能把高分辨率截图放到原始尺寸的三倍。
  const maxZoom = Math.max(5, 3 / fit);

  // 沿着指针或双指中心缩放。双指中心的位移和单指拖动复用同一组边界。
  function transform(factor: number, anchor?: Point, dx = 0, dy = 0) {
    if (!ready) return;
    const x = anchor ? anchor.x - bounds.left - bounds.width / 2 : 0;
    const y = anchor ? anchor.y - bounds.top - bounds.height / 2 : 0;
    setView((previous) => {
      const zoom = Math.max(1, Math.min(maxZoom, previous.zoom * factor));
      const ratio = zoom / previous.zoom;
      return {
        ...previous,
        zoom,
        x: clampOffset(
          x + (previous.x - x) * ratio + dx,
          dimensions.width * fit * zoom,
          bounds.width,
        ),
        y: clampOffset(
          y + (previous.y - y) * ratio + dy,
          dimensions.height * fit * zoom,
          bounds.height,
        ),
      };
    });
  }

  // React 的委托滚轮事件是被动监听，只在图片表面阻止默认滚动和页面缩放。
  const wheel = useEffectEvent((event: WheelEvent) => {
    event.preventDefault();
    event.stopPropagation();
    const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY;
    transform(Math.exp(-Math.max(-130, Math.min(130, delta)) * 0.003), {
      x: event.clientX,
      y: event.clientY,
    });
  });

  // 可用区域已经扣除安全区和工具栏。视口变化时保留方向并重新适应大小。
  useEffect(() => {
    const surface = stage.current!;
    const area = frame.current!;
    const observer = new ResizeObserver(() => {
      setBounds(area.getBoundingClientRect());
      setView(({ rotation }) => ({ ...initialView, rotation }));
      pointers.current.clear();
      start.current = lastTap.current = null;
    });
    observer.observe(area);
    surface.addEventListener('wheel', wheel, { passive: false });
    return () => {
      observer.disconnect();
      surface.removeEventListener('wheel', wheel);
    };
  }, []);

  // 只接管主键。指针捕获让手指滑出图片边缘后仍能完成这次操作。
  function press(event: PointerEvent<HTMLDivElement>) {
    const points = pointers.current;
    if (event.button !== 0 || points.size >= 2) return;
    const point = { x: event.clientX, y: event.clientY };
    points.set(event.pointerId, point);
    const image = event.target instanceof HTMLImageElement ? event.target : null;
    (image ?? event.currentTarget).setPointerCapture(event.pointerId);
    if (points.size === 2) {
      start.current = lastTap.current = null;
    } else {
      start.current = {
        ...point,
        time: event.timeStamp,
        image: image !== null,
        swipe: view.zoom === 1,
      };
    }
  }

  // 单指拖动已放大的图片，双指按前后距离比缩放并跟随中心移动。
  function drag(event: PointerEvent<HTMLDivElement>) {
    const points = pointers.current;
    const previous = points.get(event.pointerId);
    if (!previous) return;
    const point = { x: event.clientX, y: event.clientY };
    const dx = point.x - previous.x;
    const dy = point.y - previous.y;
    points.set(event.pointerId, point);
    if (points.size === 2) {
      const [a, b] = points.values();
      const other = point === a ? b : a;
      const center = { x: (previous.x + other.x) / 2, y: (previous.y + other.y) / 2 };
      transform(
        distance(point, other) / Math.max(1, distance(previous, other)),
        center,
        dx / 2,
        dy / 2,
      );
    } else if (view.zoom > 1) {
      if (start.current && distance(point, start.current) > 7) start.current = null;
      transform(1, undefined, dx, dy);
    }
  }

  // 取消或丢失捕获时不触发切图、关闭或双击。正常抬手后自动释放捕获，不清除第一次短按。
  function cancel(event: PointerEvent<HTMLDivElement>) {
    if (pointers.current.delete(event.pointerId)) start.current = lastTap.current = null;
  }

  // 只在完整显示时横滑切图。轻点空白关闭，双击或双触图片切换放大与适应。
  function release(event: PointerEvent<HTMLDivElement>) {
    if (!pointers.current.delete(event.pointerId) || !start.current) return;
    const origin = start.current;
    start.current = null;
    const point = { x: event.clientX, y: event.clientY };
    const dx = point.x - origin.x;
    const dy = point.y - origin.y;
    if (origin.swipe && view.zoom === 1 && Math.abs(dx) > 45 && Math.abs(dx) > 1.5 * Math.abs(dy)) {
      onMove(dx < 0 ? 1 : -1);
      return;
    }
    if (distance(point, origin) > 7 || event.timeStamp - origin.time > 400) return;
    if (!origin.image) {
      onClose();
      return;
    }
    const last = lastTap.current;
    if (last && event.timeStamp - last.time < 310 && distance(point, last) < 32) {
      lastTap.current = null;
      transform(view.zoom > 1 ? 1 / view.zoom : Math.max(2, originalZoom), point);
    } else {
      lastTap.current = { ...point, time: event.timeStamp };
    }
  }

  // 操作栏与手势区域平级。点击工具或重试按钮不会被识别为背景短按。
  return (
    <>
      <div
        ref={stage}
        className="absolute inset-0 touch-none overflow-hidden pt-[calc(56px+env(safe-area-inset-top))] pr-[max(12px,env(safe-area-inset-right))] pb-[calc(60px+env(safe-area-inset-bottom))] pl-[max(12px,env(safe-area-inset-left))]"
        onPointerDown={press}
        onTouchStart={(event) => event.stopPropagation()}
        onPointerMove={drag}
        onPointerUp={release}
        onPointerCancel={cancel}
        onLostPointerCapture={cancel}
      >
        <div ref={frame} className="relative flex size-full items-center justify-center">
          {size !== 'error' && (
            <img
              className={`block max-w-none shrink-0 ${view.zoom > 1 ? 'cursor-grab active:cursor-grabbing' : 'cursor-zoom-in'}`}
              style={{
                visibility: ready ? 'visible' : 'hidden',
                transform: `translate(${view.x}px,${view.y}px) rotate(${view.rotation}deg) scale(${scale})`,
              }}
              draggable={false}
              src={url}
              alt={name}
              onLoad={({ currentTarget }) =>
                setSize({ width: currentTarget.naturalWidth, height: currentTarget.naturalHeight })
              }
              onError={() => setSize('error')}
            />
          )}
          {!size && (
            <span role="status" className="pointer-events-none absolute text-sm text-on-scrim">
              正在加载图片…
            </span>
          )}
        </div>
      </div>
      {size === 'error' && (
        <button
          type="button"
          className="absolute top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2 rounded-full bg-tray-close-bg px-4 py-2 text-sm text-on-scrim hover:bg-tray-close-bg-hover"
          onClick={() => setSize(null)}
        >
          重试图片
        </button>
      )}
      {ready && (
        <div
          role="group"
          aria-label="图片操作"
          className="absolute bottom-[calc(10px+env(safe-area-inset-bottom))] left-1/2 flex -translate-x-1/2 touch-manipulation items-center gap-px rounded-full bg-tray-close-bg p-1 text-on-scrim backdrop-blur-[12px] [&_svg]:size-[17px] [&_svg]:fill-none [&_svg]:stroke-current [&_svg]:stroke-[1.75] [&_svg]:[stroke-linecap:round] [&_svg]:[stroke-linejoin:round]"
        >
          <button
            type="button"
            className={toolClass}
            disabled={view.zoom === 1}
            aria-label="缩小"
            title="缩小"
            onClick={() => transform(1 / 1.4)}
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M5 12h14" />
            </svg>
          </button>
          <button
            type="button"
            className="h-[34px] min-w-[52px] rounded-full text-[13px] leading-[18px] font-medium tabular-nums hover:bg-on-scrim/15"
            title={atOriginal ? '适应窗口' : '原始尺寸'}
            aria-label={atOriginal ? '适应窗口' : '原始尺寸'}
            onClick={() =>
              setView({
                ...initialView,
                rotation: view.rotation,
                zoom: atOriginal ? 1 : originalZoom,
              })
            }
          >
            {Math.round(scale * 100)}%
          </button>
          <button
            type="button"
            className={toolClass}
            disabled={view.zoom === maxZoom}
            aria-label="放大"
            title="放大"
            onClick={() => transform(1.4)}
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M5 12h14M12 5v14" />
            </svg>
          </button>
          <span className="mx-1 h-[15px] w-px bg-on-scrim/25" />
          <button
            type="button"
            className={toolClass}
            aria-label="还原视图"
            title="还原视图"
            onClick={() => setView(initialView)}
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M9 4H4v5M15 4h5v5M4 15v5h5m6 0h5v-5" />
            </svg>
          </button>
          <button
            type="button"
            className={toolClass}
            aria-label="顺时针旋转 90 度"
            title="顺时针旋转 90 度"
            onClick={() => setView({ ...initialView, rotation: (view.rotation + 90) % 360 })}
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M20 10a8 8 0 1 0-.9 6M20 4v6h-6" />
            </svg>
          </button>
          {downloadURL && (
            <>
              <span className="mx-1 h-[15px] w-px bg-on-scrim/25" />
              <a
                className={toolClass}
                href={downloadURL}
                download
                aria-label="保存原图"
                title="保存原图"
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M12 3v12m-4.5-4.5L12 15l4.5-4.5M4 15.5v3A1.5 1.5 0 0 0 5.5 20h13a1.5 1.5 0 0 0 1.5-1.5v-3" />
                </svg>
              </a>
            </>
          )}
        </div>
      )}
    </>
  );
}

// 预览操作沿用固定深色遮罩下的文字和按钮颜色，触屏加大点击范围。
const toolClass =
  'grid size-[34px] place-items-center rounded-full text-on-scrim no-underline hover:enabled:bg-on-scrim/15 [&:is(a)]:hover:bg-on-scrim/15 disabled:opacity-40 pointer-coarse:size-10 max-[310px]:size-7';
