// 本文件使用 SVG 和原生布局呈现七种只读图表，文字与图形共享数值来源。

import { z } from 'zod/v4';
import { display, Panel, Segments, LegendLabel, seriesColors } from './display.js';

// 迷你趋势按等距样本绘制，常量序列居中，末项使用实心标记。
export const Sparkline = display(
  'Sparkline',
  'Compact trend with the latest reading.',
  z.object({
    title: z.string(),
    values: z.array(z.number()).min(2),
    unit: z.string().optional(),
    change: z.string().optional(),
    period: z.string().optional(),
  }),
  ({ title, values, unit, change, period }) => {
    const low = Math.min(...values),
      high = Math.max(...values);
    const y = (v: number) => (high === low ? 33 : 60 - (54 * (v - low)) / (high - low));
    const last = values[values.length - 1];
    const points = values
      .map((v, i) => [4 + (162 * i) / (values.length - 1), y(v)].join(','))
      .join(' ');
    return (
      <Panel title={title} badge={period}>
        <div className="flex items-center justify-between gap-2.5">
          <div className="min-w-0">
            <div className="text-2xl font-semibold tracking-[-0.03em]">
              {last}
              {unit && ' ' + unit}
            </div>
            {change && <div className="mt-1 text-[13px] leading-5 text-ink-muted">{change}</div>}
          </div>
          <svg
            className="w-[49%] max-w-[220px] shrink-0"
            viewBox="0 0 170 66"
            role="img"
            aria-label={values.join('、')}
          >
            <polygon points={`4,63 ${points} 166,63`} fill="var(--gold-soft)" />
            <polyline
              points={points}
              fill="none"
              stroke="var(--gold)"
              strokeWidth="2.4"
              strokeLinejoin="round"
              strokeLinecap="round"
            />
            <circle cx="166" cy={y(last)} r="4" fill="var(--gold)" />
          </svg>
        </div>
      </Panel>
    );
  },
);

// 日历以周为列，两个边界分出三档正值，零值与缺失日期分别显示。
export const Heatmap = display(
  'Heatmap',
  'Weekly heatmap starting on Monday.',
  z.object({
    title: z.string(),
    weeks: z.array(z.array(z.number().nonnegative().nullable()).length(7)).min(1),
    low: z.number().positive(),
    high: z.number().positive(),
    unit: z.string().optional(),
  }),
  ({ title, weeks, low, high, unit = '' }) => {
    if (high <= low) return null;
    const colors = [
      'var(--surface-muted)',
      ...[30, 60, 100].map(
        (percent) => `color-mix(in srgb, var(--gold) ${percent}%, var(--surface-muted))`,
      ),
    ];
    const labels = ['0', `(0, ${low}]`, `(${low}, ${high}]`, '> ' + high];
    return (
      <Panel title={title} badge="每列一周">
        <div className="overflow-x-auto">
          <div
            className="mx-auto grid items-center gap-1 text-[13px] leading-[14px] text-ink-muted"
            style={{
              gridTemplateColumns: `32px repeat(${weeks.length},minmax(14px,1fr))`,
              maxWidth: 36 + weeks.length * 33,
            }}
          >
            {Array.from('一二三四五六日', (day, index) => (
              <div className="contents" key={day}>
                <span>{[0, 3, 6].includes(index) ? '周' + day : ''}</span>
                {weeks.map((week, i) => {
                  const n = week[index];
                  const label = `第 ${i + 1} 周，周${day}，` + (n === null ? '无数据' : n + unit);
                  return (
                    <span
                      key={i}
                      role="img"
                      aria-label={label}
                      title={label}
                      className="aspect-square rounded-[4px]"
                      style={{
                        backgroundColor:
                          n === null
                            ? 'transparent'
                            : colors[n === 0 ? 0 : n <= low ? 1 : n <= high ? 2 : 3],
                      }}
                    />
                  );
                })}
              </div>
            ))}
          </div>
        </div>
        <div className="mt-[14px] flex flex-wrap gap-x-[14px] gap-y-1 text-[13px] leading-5 text-ink-secondary">
          {labels.map((label, i) => (
            <LegendLabel key={label} label={label + unit} color={colors[i]} />
          ))}
        </div>
      </Panel>
    );
  },
);

// 逐行归一化，右侧百分比始终沿用图例顺序。
export const StackedBarChart = display(
  'StackedBarChart',
  'Compare category shares across groups.',
  z.object({
    title: z.string(),
    categories: z.array(z.string()).min(2).max(4),
    groups: z
      .array(z.object({ label: z.string(), values: z.array(z.number().nonnegative()) }))
      .min(1),
    period: z.string().optional(),
  }),
  ({ title, categories, groups, period }) => {
    if (groups.some((group) => group.values.length !== categories.length)) return null;
    return (
      <Panel title={title} badge={period}>
        <div className="flex flex-wrap gap-x-[14px] gap-y-1 text-[13px] leading-5 text-ink-secondary">
          {categories.map((label, i) => (
            <LegendLabel key={i} label={label} color={seriesColors[i]} />
          ))}
        </div>
        {groups.map(({ label, values }, i) => {
          const total = values.reduce((sum, value) => sum + value, 0);
          return (
            <div key={i} className="mt-[13px]">
              <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                <span className="text-[15px] leading-[22px] font-medium">{label}</span>
                <span className="text-[13px] leading-5 text-ink-muted">
                  {total
                    ? values.map((v) => +((v * 100) / total).toFixed(1) + '%').join('　')
                    : '暂无数据'}
                </span>
              </div>
              <Segments values={values} />
            </div>
          );
        })}
      </Panel>
    );
  },
);

// 雷达图共享同一满分，各维度名称与分数同时提供文本列表。
export const RadarChart = display(
  'RadarChart',
  'Scores on three to eight axes.',
  z.object({
    title: z.string(),
    max: z.number().positive(),
    items: z
      .array(z.object({ label: z.string(), value: z.number().nonnegative() }))
      .min(3)
      .max(8),
  }),
  ({ title, max, items }) => {
    if (items.some((item) => item.value > max)) return null;
    // 从正上方开始顺时针排列，长标签改用序号，在旁边查阅全称。
    const point = (i: number, r: number) => {
      const angle = (2 * Math.PI * i) / items.length;
      return [120 + r * Math.sin(angle), 110 - r * Math.cos(angle)];
    };
    const polygon = (scale?: number) =>
      items.map(({ value }, i) => point(i, 76 * (scale ?? value / max)).join(',')).join(' ');
    const numbered = items.some((item) => item.label.length > 3);
    return (
      <Panel title={title} badge={`满分 ${max} 分`}>
        <div className="flex flex-wrap items-center justify-evenly gap-4">
          <svg
            viewBox="0 0 240 220"
            className="w-[220px] max-w-full"
            fill="none"
            aria-hidden="true"
          >
            {[0.25, 0.5, 0.75, 1].map((r) => (
              <polygon key={r} points={polygon(r)} stroke="var(--line-strong)" />
            ))}
            {items.map(({ label }, i) => {
              const [x, y] = point(i, 96);
              return (
                <g key={i}>
                  <path d={'M120 110L' + point(i, 76).join(' ')} stroke="var(--line-strong)" />
                  <text x={x} y={y + 4} textAnchor="middle" fontSize="13" fill="var(--text-muted)">
                    {numbered ? i + 1 : label}
                  </text>
                </g>
              );
            })}
            <polygon
              points={polygon()}
              stroke="var(--gold)"
              strokeWidth="2"
              fill="var(--gold-soft)"
            />
            {items.map(({ value }, i) => {
              const [x, y] = point(i, (76 * value) / max);
              return <circle key={i} cx={x} cy={y} r="3" fill="var(--gold)" />;
            })}
          </svg>
          <dl className="flex min-w-0 flex-1 basis-[160px] flex-col gap-1.5 text-[14px] leading-[21px] text-ink-secondary">
            {items.map(({ label, value }, i) => (
              <div key={i} className="flex justify-between gap-3">
                <dt>
                  {numbered && i + 1 + ' · '}
                  {label}
                </dt>
                <dd className="shrink-0 font-semibold">{value} 分</dd>
              </div>
            ))}
          </dl>
        </div>
      </Panel>
    );
  },
);

// 各阶段宽度相对入口人数绘制，整体转化率由首尾直接计算。
export const FunnelChart = display(
  'FunnelChart',
  'Ordered conversion stages.',
  z.object({
    title: z.string(),
    stages: z.array(z.object({ label: z.string(), value: z.number().nonnegative() })).min(2),
    note: z.string().optional(),
  }),
  ({ title, stages, note }) => {
    const first = stages[0].value;
    if (!first || stages.some((stage, i) => i > 0 && stage.value > stages[i - 1].value))
      return null;
    const rate = stages[stages.length - 1].value / first;
    return (
      <Panel title={title} badge={`整体 ${+(rate * 100).toFixed(2)}%`} note={note}>
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,3fr)_auto] items-center gap-x-2 gap-y-2.5 text-[14px] leading-[21px] text-ink-secondary">
          {stages.map(({ label, value }, i) => (
            <div key={i} className="contents">
              <span>{label}</span>
              <div
                className="mx-auto h-[21px] rounded-[4px]"
                style={{
                  width: (value / first) * 100 + '%',
                  backgroundColor:
                    i === stages.length - 1
                      ? 'var(--gold)'
                      : `color-mix(in oklch, var(--text) ${25 + (75 * i) / (stages.length - 1)}%, var(--surface))`,
                }}
              />
              <span className="text-right">{value.toLocaleString('zh-CN')}</span>
            </div>
          ))}
        </div>
      </Panel>
    );
  },
);

// 半圆弧长映射到目标值，零分时隐藏圆帽，避免误读为非零。
export const Gauge = display(
  'Gauge',
  'A score and its maximum.',
  z.object({
    title: z.string(),
    value: z.number().nonnegative(),
    max: z.number().positive(),
    detail: z.string().optional(),
    badge: z.string().optional(),
  }),
  ({ title, value, max, detail, badge }) => {
    if (value > max) return null;
    const arc = 'M9 82a74 74 0 0 1 148 0';
    return (
      <Panel title={title} badge={badge}>
        <div className="flex flex-wrap items-center justify-evenly gap-4">
          <div className="relative w-[166px] max-w-full">
            <svg
              viewBox="0 0 166 92"
              strokeLinecap="round"
              strokeWidth="12"
              fill="none"
              aria-hidden="true"
            >
              <path d={arc} stroke="var(--surface-muted)" />
              {value > 0 && (
                <path
                  d={arc}
                  stroke="var(--gold)"
                  pathLength="100"
                  strokeDasharray={`${(100 * value) / max} 100`}
                />
              )}
            </svg>
            <div className="absolute inset-x-0 bottom-0 text-center">
              <div className="text-[27px] leading-8 font-semibold">{value}</div>
              <div className="text-[13px] leading-5 text-ink-muted">满分 {max}</div>
            </div>
          </div>
          {detail && (
            <div className="min-w-0 flex-1 basis-[150px] text-[14px] leading-[21px] text-ink-secondary">
              {detail}
            </div>
          )}
        </div>
      </Panel>
    );
  },
);

// 参考带与当前值共用线性坐标；明确显示两端和参考带数值。
export const RangeBar = display(
  'RangeBar',
  'Value within a range and reference band.',
  z.object({
    title: z.string(),
    min: z.number(),
    max: z.number(),
    value: z.number(),
    low: z.number(),
    high: z.number(),
    unit: z.string().optional(),
    prefix: z.string().optional(),
  }),
  ({ title, min, max, value, low, high, unit = '', prefix = '' }) => {
    if (max <= min || low < min || high > max || low > high || value < min || value > max)
      return null;
    const format = (n: number) =>
      prefix + n.toLocaleString('zh-CN', { maximumFractionDigits: 10 }) + unit;
    const position = (n: number) => ((n - min) / (max - min)) * 100;
    return (
      <Panel title={title} badge={'当前 ' + format(value)}>
        <div className="relative mx-1.5 h-[7px] rounded-full bg-surface-muted">
          <span
            className="absolute h-full rounded-full bg-line-strong"
            style={{ left: position(low) + '%', width: position(high) - position(low) + '%' }}
          />
          <span
            className="absolute -top-1 size-[15px] -translate-x-1/2 rounded-full border-2 border-surface bg-gold"
            style={{ left: position(value) + '%' }}
          />
        </div>
        <div className="mt-1.5 flex justify-between gap-2 text-[13px] leading-5 text-ink-muted">
          <span>{format(min)}</span>
          <span>{format(max)}</span>
        </div>
        <div className="mt-1 text-[13px] leading-5 text-ink-muted">
          参考区间 {format(low)}–{format(high)}
        </div>
      </Panel>
    );
  },
);
