// 本文件用原生 SVG 呈现可点选的序列、占比和进度，图形与文字共用同一份数据。

import { useState } from 'react';
import { defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';

// 图例与序列点沿用 BarChart 的标签、数值和可选显示值。
const point = z.object({ label: z.string(), value: z.number(), display: z.string().optional() });
const series = z.object({
  items: z.array(point),
  title: z.string().optional(),
  subtitle: z.string().optional(),
});

// 折线和面积图共享坐标与选中态；首屏突出峰值，点选后跟随用户选择。
function Trend({ data, area = false }: { data: z.infer<typeof series>; area?: boolean }) {
  const [choice, select] = useState<number>();
  const items = (data.items ?? []).filter((item) => Number.isFinite(item.value));
  if (!items.length) return null;

  // 面积图以零为基线，折线图留出峰谷上下的阅读空间。
  const values = items.map((item) => item.value);
  const max = Math.max(...values);
  const high = area ? Math.max(0, max) : max;
  const low = area ? Math.min(0, ...values) : Math.min(...values);
  const y = (v: number) => (high === low ? 50 : 90 - ((v - low) / (high - low)) * 80);
  const selected = Math.min(choice ?? values.indexOf(max), items.length - 1);
  const current = items[selected];
  const points = items.map((item, i) => ({
    x: items.length === 1 ? 50 : (i * 100) / (items.length - 1),
    y: y(item.value),
  }));
  const path = points.map((p) => p.x + ',' + p.y).join(' ');
  return (
    <div className="openui-panel">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-[17px] leading-6 font-semibold">{data.title}</h3>
          {data.subtitle && (
            <p className="mt-1 text-[13px] leading-5 text-ink-muted">{data.subtitle}</p>
          )}
        </div>
        <span className="rounded-full bg-surface-muted px-2.5 py-0.5 text-xs">{current.label}</span>
      </div>
      <div className="mt-2.5 text-2xl font-semibold tabular-nums" aria-live="polite">
        {current.display ?? current.value}
      </div>
      <div className="mx-1 mt-4 overflow-x-auto">
        <div className="px-3 py-1" style={{ minWidth: items.length * 28 }}>
          <div className="relative h-[130px]">
            <svg
              aria-hidden="true"
              viewBox="0 0 100 100"
              preserveAspectRatio="none"
              className="size-full overflow-visible"
            >
              {[10, 50, 90].map((v) => (
                <path
                  key={v}
                  d={`M0 ${v}H100`}
                  stroke="var(--line)"
                  strokeDasharray="3 3"
                  vectorEffect="non-scaling-stroke"
                />
              ))}
              {area && items.length > 1 && (
                <polygon points={`0,${y(0)} ${path} 100,${y(0)}`} fill="var(--gold-soft)" />
              )}
              <polyline
                points={path}
                stroke={area ? 'var(--gold)' : 'var(--text)'}
                fill="none"
                strokeWidth="2"
                strokeLinejoin="round"
                vectorEffect="non-scaling-stroke"
              />
            </svg>
            {points.map((p, i) => (
              <button
                key={i}
                type="button"
                aria-label={items[i].label + ' ' + (items[i].display ?? items[i].value)}
                aria-pressed={selected === i}
                onClick={() => select(i)}
                className="absolute grid size-6 -translate-x-1/2 -translate-y-1/2 place-items-center"
                style={{ left: p.x + '%', top: p.y + '%' }}
              >
                <span
                  className={
                    selected === i
                      ? 'size-2.5 rounded-full border-2 border-surface bg-gold ring-4 ring-gold-soft'
                      : 'size-1.5 rounded-full border border-ink bg-surface'
                  }
                />
              </button>
            ))}
          </div>
          <div className="flex justify-between gap-2 text-xs text-ink-muted">
            {items.map((item, i) =>
              i === 0 ||
              i === items.length - 1 ||
              (items.length <= 7 && item.label?.length <= 4) ? (
                <span key={i}>{item.label}</span>
              ) : null,
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

// 序列中的横坐标按输入顺序等距排列。
export const LineChart = defineComponent({
  name: 'LineChart',
  description: 'Selectable line series.',
  props: series,
  component: ({ props }) => <Trend data={props} />,
});

// 使用独立的对象 schema，让 SDK 分别记录两个组件引用的名称。
export const AreaChart = defineComponent({
  name: 'AreaChart',
  description: 'Selectable filled series.',
  props: z.object(series.shape),
  component: ({ props }) => <Trend data={props} area />,
});

// 环形图只绘制正值，图例同时给出原始值与可选择的百分比。
export const PieChart = defineComponent({
  name: 'PieChart',
  description: 'Donut chart with selectable categories.',
  props: z.object(series.shape),
  component: function Pie({ props }) {
    const [choice, select] = useState(0);
    const items = (props.items ?? []).filter((item) => item.value > 0);
    if (!items.length) return null;
    const total = items.reduce((sum, item) => sum + item.value, 0);
    const index = Math.min(choice, items.length - 1);
    const shades = ['var(--primary-action-bg)', 'var(--text-muted)', 'var(--line-strong)'];
    // 每个扇区从前一项的末端开始，当前项和图例使用一致的强调色。
    let offset = 0;
    const slices = items.map((item, i) => {
      const length = (item.value / total) * 100;
      const start = offset;
      offset += length;
      return {
        ...item,
        start,
        length,
        color: i === index ? 'var(--gold)' : shades[i % shades.length],
      };
    });
    return (
      <div className="openui-panel">
        {props.title && <h3 className="text-[17px] leading-6 font-semibold">{props.title}</h3>}
        {props.subtitle && (
          <p className="mt-1 text-[13px] leading-5 text-ink-muted">{props.subtitle}</p>
        )}
        <div className="mt-4 flex flex-wrap items-center gap-4">
          <div className="relative w-[min(126px,42%)]">
            <svg viewBox="0 0 128 128" aria-hidden="true">
              {slices.map((s, i) => (
                <circle
                  key={i}
                  cx="64"
                  cy="64"
                  r="54"
                  pathLength="100"
                  fill="none"
                  stroke={s.color}
                  strokeWidth="13"
                  strokeDasharray={s.length + ' ' + (100 - s.length)}
                  strokeDashoffset={-s.start}
                  transform="rotate(-90 64 64)"
                />
              ))}
            </svg>
            <div
              className="absolute inset-0 grid place-content-center text-center"
              aria-live="polite"
            >
              <span className="max-w-[10ch] truncate text-xs text-ink-muted">
                {items[index].label}
              </span>
              <span className="text-xl font-semibold">
                {Number(slices[index].length.toFixed(1))}%
              </span>
            </div>
          </div>
          <div className="min-w-[110px] flex-1">
            {slices.map((s, i) => (
              <button
                key={i}
                type="button"
                aria-pressed={index === i}
                onClick={() => select(i)}
                className="flex w-full items-center gap-2 py-1.5 text-left text-[13px] leading-5 aria-pressed:font-semibold"
              >
                <span className="size-2 shrink-0 rounded-full" style={{ background: s.color }} />
                {s.label}
                <span className="ml-auto">{s.display ?? s.value}</span>
              </button>
            ))}
          </div>
        </div>
      </div>
    );
  },
});

// 进度直接表达实际完成量，文字保留超出目标的数值。
export const Progress = defineComponent({
  name: 'Progress',
  description: 'Completed amount and target.',
  props: z.object({
    label: z.string(),
    value: z.number(),
    total: z.number().positive(),
    unit: z.string().optional(),
  }),
  component: ({ props }) => {
    if (!(props.total > 0) || !Number.isFinite(props.value)) return null;
    const percent = Math.round((props.value / props.total) * 100);
    return (
      <div className="openui-panel">
        <h3 className="text-[15px] leading-[22px] font-medium">{props.label}</h3>
        <div className="mt-2 mb-2.5 flex items-baseline justify-between gap-3">
          <span className="text-[14px] text-ink-muted">
            <strong className="text-2xl font-semibold text-ink">{props.value}</strong> /{' '}
            {props.total} {props.unit}
          </span>
          <span className="text-[14px] font-medium">{percent}%</span>
        </div>
        <div className="h-[7px] overflow-hidden rounded-full bg-surface-muted">
          <div
            className="h-full rounded-full bg-gold"
            style={{ width: Math.min(100, Math.max(0, percent)) + '%' }}
          />
        </div>
      </div>
    );
  },
});
