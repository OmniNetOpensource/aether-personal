// 本文件呈现只读的方案对比、排名、目录、流程、计算过程、营养和配色数据。

import { z } from 'zod/v4';
import { display, Panel, Segments, LegendLabel, seriesColors } from './display.js';

// 中间共享维度，两侧数值按同一行对齐，首行突出关键差异。
export const Comparison = display(
  'Comparison',
  'Two alternatives with aligned attributes.',
  z.object({
    title: z.string(),
    left: z.string(),
    right: z.string(),
    rows: z.array(z.object({ label: z.string(), left: z.string(), right: z.string() })).min(1),
    badge: z.string().optional(),
  }),
  ({ title, left, right, rows, badge }) => (
    <Panel title={title} badge={badge}>
      <div className="grid grid-cols-[minmax(0,1fr)_minmax(54px,22%)_minmax(0,1fr)] gap-x-1">
        <div className="text-[15px] leading-[22px] font-medium">{left}</div>
        <div className="col-start-3 text-right text-[15px] leading-[22px] font-medium">{right}</div>
        {rows.map((row, i) => (
          <div
            key={i}
            className={`col-span-full grid grid-cols-subgrid items-center pb-[11px] last:pb-0 ${i === 0 ? 'pt-1 text-2xl font-semibold' : 'border-t border-line pt-2.5 text-[14px] leading-[21px] text-ink-secondary'}`}
          >
            <span>{row.left}</span>
            <span className="text-center text-[13px] leading-5 font-normal text-ink-muted">
              {row.label}
            </span>
            <span className="text-right">{row.right}</span>
          </div>
        ))}
      </div>
    </Panel>
  ),
);

// 优缺点采用等宽分栏，保持中性文字层级。
export const ProsCons = display(
  'ProsCons',
  'Benefits and tradeoffs.',
  z.object({
    title: z.string(),
    pros: z.array(z.string()).min(1),
    cons: z.array(z.string()).min(1),
  }),
  ({ title, pros, cons }) => (
    <Panel title={title}>
      <div className="grid grid-cols-2 divide-x divide-line">
        {[pros, cons].map((items, i) => (
          <div key={i} className="px-4 first:pl-0 last:pr-0 max-[540px]:px-3">
            <h4 className="mb-1.5 text-[15px] leading-[22px] font-medium">{i ? '代价' : '好处'}</h4>
            <ul className="space-y-2 text-[14px] leading-[21px] text-ink-secondary">
              {items.map((text, j) => (
                <li key={j}>{text}</li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </Panel>
  ),
);

// 保持给定名次，支持耗时等越小越靠前的指标。条长相对最大值计算。
export const Ranking = display(
  'Ranking',
  'Ordered ranking with numeric bars.',
  z.object({
    title: z.string(),
    items: z
      .array(
        z.object({
          label: z.string(),
          value: z.number().nonnegative(),
          display: z.string().optional(),
        }),
      )
      .min(1),
    badge: z.string().optional(),
  }),
  ({ title, items, badge }) => {
    const max = Math.max(...items.map((item) => item.value));
    return (
      <Panel title={title} badge={badge}>
        <ol className="grid grid-cols-[auto_minmax(0,1fr)_fit-content(35%)] items-center gap-x-2.5 gap-y-[14px]">
          {items.map((item, i) => (
            <li key={i} className="col-span-full grid grid-cols-subgrid items-center">
              <span className={`text-[15px] font-medium ${i ? 'text-ink-muted' : 'text-gold'}`}>
                {String(i + 1).padStart(2, '0')}
              </span>
              <div className="text-[14px] leading-[21px] text-ink-secondary">
                {item.label}
                <div
                  className={`mt-1.5 h-1 rounded-full ${i ? 'bg-line-strong' : 'bg-gold'}`}
                  style={{ width: (max ? (100 * item.value) / max : 0) + '%' }}
                />
              </div>
              <span className="text-right text-[15px] leading-[22px] font-medium">
                {item.display ?? item.value}
              </span>
            </li>
          ))}
        </ol>
      </Panel>
    );
  },
);

// 用先序的层级数字表达树，避免让模型生成递归组件。保留每个节点实际存在的祖先连线。
export const Tree = display(
  'Tree',
  'Preorder hierarchy with zero-based depth.',
  z.object({
    title: z.string(),
    nodes: z.array(z.object({ label: z.string(), depth: z.number().int().min(0).max(8) })).min(1),
    badge: z.string().optional(),
  }),
  ({ title, nodes, badge }) => {
    if (nodes.some((node, i) => node.depth > (i ? nodes[i - 1].depth + 1 : 0))) return null;
    // 在每层渲染直接子项，子树在遇到同级或更浅的节点时结束。
    let cursor = 0;
    function branch(depth: number) {
      const rows = [];
      while (cursor < nodes.length && nodes[cursor].depth === depth) {
        const index = cursor++;
        const children = nodes[cursor]?.depth > depth;
        rows.push(
          <li
            key={index}
            className={
              depth
                ? 'relative pt-[5px] pl-[18px] before:absolute before:top-4 before:left-0 before:w-3 before:border-t before:border-line-strong'
                : 'pt-1 first:pt-0'
            }
          >
            <span className={children ? 'text-ink' : 'text-ink-muted'}>{nodes[index].label}</span>
            {children && branch(depth + 1)}
          </li>,
        );
      }
      return (
        <ul
          className={
            depth
              ? 'mt-1 mb-[5px] ml-[7px] border-l border-line-strong'
              : 'text-[14px] leading-[21px]'
          }
        >
          {rows}
        </ul>
      );
    }
    return (
      <Panel title={title} badge={badge}>
        {branch(0)}
      </Panel>
    );
  },
);

// 每个阶段可有一个或两个并行节点，连接线表达分支和汇合。
export const Flow = display(
  'Flow',
  'Sequential stages with optional parallel branches.',
  z.object({
    title: z.string(),
    stages: z.array(z.array(z.string()).min(1).max(2)).min(2),
  }),
  ({ title, stages }) => (
    <Panel title={title}>
      <ol className="mx-auto max-w-[400px] text-center text-[14px] leading-[21px]">
        {stages.map((stage, i) => {
          const next = stages[i + 1];
          const parallel = stage.length === 2;
          return (
            <li key={i}>
              <div className="flex gap-3">
                {stage.map((label, j) => (
                  <div
                    key={j}
                    className={`min-w-0 flex-1 rounded-[9px] p-[9px] ${!next ? 'bg-primary-action text-primary-action-fg' : parallel ? 'border border-line-strong' : 'bg-surface-muted'}`}
                  >
                    {label}
                  </div>
                ))}
              </div>
              {next && (
                <svg
                  aria-hidden="true"
                  viewBox="0 0 300 27"
                  className="block w-full"
                  fill="none"
                  stroke="var(--text-muted)"
                  strokeWidth="1.2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                >
                  <path d={parallel ? 'M73 0V13H227V0' : 'M150 0V13'} />
                  <path
                    d={
                      next.length === 2
                        ? 'M73 26V13H227V26M69 22l4 4 4-4M223 22l4 4 4-4'
                        : 'M150 13V26m-4-4 4 4 4-4'
                    }
                  />
                </svg>
              )}
            </li>
          );
        })}
      </ol>
    </Panel>
  ),
);

// 公式仅按普通文本显示，不执行输入中的表达式。
export const Formula = display(
  'Formula',
  'Text calculation steps and final result.',
  z.object({
    title: z.string(),
    steps: z.array(z.string()).min(1),
    result: z.string(),
    note: z.string().optional(),
  }),
  ({ title, steps, result, note }) => (
    <Panel title={title} note={note}>
      <div className="space-y-2 py-2.5 text-center">
        {steps.map((line, i) => (
          <div className="text-[14px] leading-[21px] text-ink-secondary" key={i}>
            {line}
          </div>
        ))}
        <div className="text-2xl font-semibold">{result}</div>
      </div>
    </Panel>
  ),
);

// 用每克供能系数计算能量与占比，三项的总量和图例来自同一组数据。
export const Nutrition = display(
  'Nutrition',
  'Estimated energy from grams of carbohydrate, protein and fat.',
  z.object({
    title: z.string(),
    carbs: z.number().nonnegative(),
    protein: z.number().nonnegative(),
    fat: z.number().nonnegative(),
    serving: z.string().optional(),
  }),
  ({ title, carbs, protein, fat, serving }) => {
    const grams = [carbs, protein, fat];
    const energy = [carbs * 4, protein * 4, fat * 9];
    const total = energy.reduce((sum, n) => sum + n, 0);
    const colors = [seriesColors[0], seriesColors[1], seriesColors[3]];
    return (
      <Panel title={title} badge={serving ?? '每份估算'}>
        <div className="mb-[14px] flex items-center justify-between gap-2">
          <span className="text-2xl font-semibold">{Math.round(total)} 千卡</span>
          <span className="text-[13px] text-ink-muted">供能占比</span>
        </div>
        <Segments values={energy} colors={colors} />
        <dl className="mt-1 divide-y divide-line">
          {['碳水化合物', '蛋白质', '脂肪'].map((label, i) => (
            <div
              className="flex items-center gap-3 py-2.5 text-[14px] leading-[21px] last:pb-0"
              key={label}
            >
              <dt className="flex-1">
                <LegendLabel color={colors[i]} label={label} />
              </dt>
              <dd>{grams[i]} 克</dd>
              <dd className="w-12 text-right text-ink-muted">
                {total ? Math.round((energy[i] / total) * 100) + '%' : '—'}
              </dd>
            </div>
          ))}
        </dl>
      </Panel>
    );
  },
);

// 颜色是用户内容，只允许六位十六进制色值进入色样，文字和背景沿用主题。
export const ColorPalette = display(
  'ColorPalette',
  'Hex color swatches with suggested uses.',
  z.object({
    title: z.string(),
    colors: z
      .array(
        z.object({
          name: z.string(),
          hex: z.string().regex(/^#[\da-f]{6}$/i),
          usage: z.string(),
          weight: z.number().positive().optional(),
        }),
      )
      .min(1),
  }),
  ({ title, colors }) => (
    <Panel title={title} badge={colors.length + ' 色'}>
      <div className="flex h-20 overflow-hidden rounded-[11px]" aria-hidden="true">
        {colors.map(({ hex, weight }, i) => (
          <div key={i} style={{ backgroundColor: hex, flex: weight ?? 1 }} />
        ))}
      </div>
      <ul className="mt-1.5 divide-y divide-line">
        {colors.map(({ name, hex, usage }, i) => (
          <li
            key={i}
            className="grid grid-cols-[1.3fr_1fr_auto] items-center gap-1 py-2.5 text-[14px] leading-[21px] last:pb-0"
          >
            <span className="flex items-center gap-2.5">
              <i
                className="size-3.5 shrink-0 rounded-[4px] border border-line"
                style={{ backgroundColor: hex }}
              />
              {name}
            </span>
            <span className="text-[13px] leading-5 text-ink-muted">{usage}</span>
            <span className="font-mono text-[13px]">{hex}</span>
          </li>
        ))}
      </ul>
    </Panel>
  ),
);
