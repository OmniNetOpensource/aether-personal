// 本文件定义 aether 的 OpenUI 生成式界面组件库：使用 Zod 校验 props 并基于 DESIGN.md Neutral Zinc 令牌渲染结构化与交互组件。

import { useState } from 'react';
import { createLibrary, defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';

const TextBlock = defineComponent({
  name: 'TextBlock',
  description: 'A short text paragraph or caption inside a structured UI block.',
  props: z.object({
    text: z.string(),
    variant: z.enum(['body', 'muted', 'lead']).optional(),
  }),
  component: ({ props }) => {
    const toneClass =
      props.variant === 'muted'
        ? 'text-[14px] leading-[21px] text-ink-muted'
        : props.variant === 'lead'
          ? 'text-[16px] leading-[25px] font-medium text-ink'
          : 'text-[15px] leading-[23px] text-ink-secondary';
    return <p className={`m-0 whitespace-pre-wrap ${toneClass}`}>{props.text}</p>;
  },
});

const Badge = defineComponent({
  name: 'Badge',
  description: 'Compact status or category pill.',
  props: z.object({
    label: z.string(),
    tone: z.enum(['neutral', 'accent', 'positive', 'warning', 'error']).optional(),
  }),
  component: ({ props }) => {
    const toneClass =
      props.tone === 'accent'
        ? 'bg-gold-soft text-gold'
        : props.tone === 'positive'
          ? 'bg-ft-sheet-bg text-ft-sheet-fg'
          : props.tone === 'warning'
            ? 'bg-gold-soft text-warning'
            : props.tone === 'error'
              ? 'bg-error-soft text-error'
              : 'bg-surface-muted text-ink-secondary';
    return (
      <span
        className={`inline-flex items-center rounded-full px-2 py-[2px] text-[12px] leading-4 font-medium whitespace-nowrap ${toneClass}`}
      >
        {props.label}
      </span>
    );
  },
});

const Callout = defineComponent({
  name: 'Callout',
  description: 'Highlighted summary, tip, warning, or takeaway box.',
  props: z.object({
    title: z.string(),
    body: z.string(),
    tone: z.enum(['neutral', 'accent', 'warning', 'error']).optional(),
  }),
  component: ({ props }) => {
    const boxClass =
      props.tone === 'error'
        ? 'border-error/25 bg-error-soft/70 text-ink'
        : props.tone === 'warning'
          ? 'border-warning/30 bg-gold-soft/70 text-ink'
          : props.tone === 'accent'
            ? 'border-gold/30 bg-gold-soft/60 text-ink'
            : 'border-line bg-surface-muted/70 text-ink';
    const titleClass =
      props.tone === 'error'
        ? 'text-error'
        : props.tone === 'warning'
          ? 'text-warning'
          : props.tone === 'accent'
            ? 'text-gold'
            : 'text-ink';
    return (
      <div className={`rounded-[12px] border px-3.5 py-3 ${boxClass}`}>
        <div className={`text-[14.5px] leading-[20px] font-semibold ${titleClass}`}>
          {props.title}
        </div>
        <p className="mt-1 mb-0 text-[14.5px] leading-[22px] text-ink-secondary whitespace-pre-wrap">
          {props.body}
        </p>
      </div>
    );
  },
});

const Metric = defineComponent({
  name: 'Metric',
  description: 'Single KPI metric tile displaying a label, value, and optional delta or note.',
  props: z.object({
    label: z.string(),
    value: z.string(),
    delta: z.string().optional(),
    tone: z.enum(['neutral', 'positive', 'negative', 'accent']).optional(),
  }),
  component: ({ props }) => {
    const deltaClass =
      props.tone === 'positive'
        ? 'text-ft-sheet-fg'
        : props.tone === 'negative'
          ? 'text-error'
          : props.tone === 'accent'
            ? 'text-gold'
            : 'text-ink-muted';
    return (
      <div className="min-w-0 rounded-[12px] border border-line bg-surface px-3.5 py-3 shadow-bubble">
        <div className="truncate text-[13px] leading-[18px] font-medium text-ink-muted">
          {props.label}
        </div>
        <div className="mt-1.5 font-mono text-[21px] leading-[26px] font-semibold tracking-[-0.02em] tabular-nums text-ink">
          {props.value}
        </div>
        {props.delta ? (
          <div className={`mt-1 truncate text-[13px] leading-[18px] font-medium ${deltaClass}`}>
            {props.delta}
          </div>
        ) : null}
      </div>
    );
  },
});

const MetricGrid = defineComponent({
  name: 'MetricGrid',
  description: 'Responsive 2-to-4 column grid of Metric KPI tiles.',
  props: z.object({
    items: z.array(Metric.ref),
  }),
  component: ({ props, renderNode }) => {
    const items = props.items ?? [];
    const colsClass =
      items.length <= 2
        ? 'grid-cols-2 max-[480px]:grid-cols-1'
        : items.length === 3
          ? 'grid-cols-3 max-[560px]:grid-cols-1'
          : 'grid-cols-2 sm:grid-cols-4';
    return <div className={`grid gap-2.5 ${colsClass}`}>{renderNode(items)}</div>;
  },
});

const BarItemSchema = z.object({
  label: z.string(),
  value: z.number(),
  display: z.string().optional(),
  highlight: z.boolean().optional(),
});

const BarChart = defineComponent({
  name: 'BarChart',
  description: 'Clean horizontal bar chart comparing numeric values across labeled items.',
  props: z.object({
    title: z.string().optional(),
    items: z.array(BarItemSchema),
  }),
  component: ({ props }) => {
    const items = props.items ?? [];
    const maxVal = Math.max(
      1,
      ...items.map((item) => (Number.isFinite(item.value) ? item.value : 0)),
    );
    return (
      <div className="rounded-[12px] border border-line bg-surface px-3.5 py-3 shadow-bubble">
        {props.title ? (
          <div className="mb-2.5 text-[14.5px] leading-[20px] font-semibold text-ink">
            {props.title}
          </div>
        ) : null}
        <div className="flex flex-col gap-2">
          {items.map((item, index) => {
            const safeVal = Number.isFinite(item.value) ? Math.max(0, item.value) : 0;
            const pct = Math.max(4, Math.round((safeVal / maxVal) * 100));
            return (
              <div key={`${item.label}:${index}`} className="flex flex-col gap-1">
                <div className="flex items-baseline justify-between gap-2 text-[13.5px] leading-5">
                  <span className="truncate font-medium text-ink">{item.label}</span>
                  <span className="shrink-0 font-mono text-[13px] font-medium tabular-nums text-ink-secondary">
                    {item.display ?? String(item.value)}
                  </span>
                </div>
                <div className="h-[6px] w-full overflow-hidden rounded-full bg-surface-muted">
                  <div
                    className={`h-full rounded-full transition-[width] duration-[180ms] motion-reduce:transition-none ${
                      item.highlight ? 'bg-gold' : 'bg-primary-action-bg'
                    }`}
                    style={{ width: `${pct}%` }}
                  />
                </div>
              </div>
            );
          })}
        </div>
      </div>
    );
  },
});

const Table = defineComponent({
  name: 'Table',
  description: 'Structured comparison or data table with header columns and string rows.',
  props: z.object({
    columns: z.array(z.string()),
    rows: z.array(z.array(z.string())),
    caption: z.string().optional(),
  }),
  component: ({ props }) => {
    const columns = props.columns ?? [];
    const rows = props.rows ?? [];
    return (
      <div className="max-w-full overflow-x-auto rounded-[12px] border border-line bg-surface shadow-bubble">
        {props.caption ? (
          <div className="border-b border-line px-3 py-2 text-[13.5px] font-medium text-ink-muted">
            {props.caption}
          </div>
        ) : null}
        <table className="w-full border-collapse text-[14px] leading-5">
          <thead>
            <tr className="bg-surface-muted/70">
              {columns.map((col, idx) => (
                <th
                  key={`${col}:${idx}`}
                  className="border-b border-line px-3 py-2 text-left text-[13px] font-medium whitespace-nowrap text-ink-muted"
                >
                  {col}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row, rowIdx) => (
              <tr key={rowIdx} className="[&:last-child>td]:border-b-0">
                {row.map((cell, cellIdx) => (
                  <td
                    key={cellIdx}
                    className={`border-b border-line px-3 py-2 align-top text-ink-secondary ${
                      cellIdx === 0 ? 'font-medium text-ink' : 'tabular-nums'
                    }`}
                  >
                    {cell}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  },
});

const KeyValueItem = defineComponent({
  name: 'KeyValueItem',
  description: 'Single label-value row inside KeyValueList.',
  props: z.object({
    label: z.string(),
    value: z.string(),
    note: z.string().optional(),
  }),
  component: ({ props }) => (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 border-b border-line py-2 last:border-b-0 first:pt-0 last:pb-0">
      <span className="text-[14px] font-medium text-ink-muted">{props.label}</span>
      <div className="text-right">
        <span className="text-[14.5px] font-medium tabular-nums text-ink">{props.value}</span>
        {props.note ? (
          <span className="ml-1.5 text-[13px] text-ink-muted">{props.note}</span>
        ) : null}
      </div>
    </div>
  ),
});

const KeyValueList = defineComponent({
  name: 'KeyValueList',
  description: 'Clean key-value specification or summary list.',
  props: z.object({
    items: z.array(KeyValueItem.ref),
  }),
  component: ({ props, renderNode }) => (
    <div className="rounded-[12px] border border-line bg-surface px-3.5 py-2.5 shadow-bubble">
      {renderNode(props.items ?? [])}
    </div>
  ),
});

const StepItem = defineComponent({
  name: 'StepItem',
  description: 'Single step in a timeline, plan, or itinerary.',
  props: z.object({
    title: z.string(),
    detail: z.string().optional(),
    status: z.enum(['done', 'active', 'pending']).optional(),
  }),
  component: ({ props }) => {
    const dotClass =
      props.status === 'active'
        ? 'bg-gold ring-4 ring-gold-soft'
        : props.status === 'done'
          ? 'bg-primary-action-bg'
          : 'bg-line-strong';
    return (
      <div className="relative flex gap-3 pb-3 last:pb-0">
        <span className="relative mt-[6px] flex size-2 shrink-0 items-center justify-center">
          <span className={`size-2 rounded-full ${dotClass}`} />
        </span>
        <div className="min-w-0 flex-1">
          <div className="text-[14.5px] leading-[21px] font-medium text-ink">{props.title}</div>
          {props.detail ? (
            <div className="mt-0.5 text-[14px] leading-[20px] text-ink-muted whitespace-pre-wrap">
              {props.detail}
            </div>
          ) : null}
        </div>
      </div>
    );
  },
});

const Steps = defineComponent({
  name: 'Steps',
  description: 'Ordered sequence of steps, milestones, or itinerary items.',
  props: z.object({
    items: z.array(StepItem.ref),
  }),
  component: ({ props, renderNode }) => (
    <div className="rounded-[12px] border border-line bg-surface px-3.5 py-3 shadow-bubble">
      {renderNode(props.items ?? [])}
    </div>
  ),
});

// 预声明顶层容器之间允许嵌套的联合引用集合，保持 OpenUI 组合灵活而有边界。
const LeafUnion = z.union([
  TextBlock.ref,
  Badge.ref,
  Callout.ref,
  MetricGrid.ref,
  BarChart.ref,
  Table.ref,
  KeyValueList.ref,
  Steps.ref,
]);

const Card = defineComponent({
  name: 'Card',
  description: 'Elevated Neutral Zinc card with title, optional subtitle, and structured children.',
  props: z.object({
    title: z.string(),
    subtitle: z.string().optional(),
    children: z.array(LeafUnion),
  }),
  component: ({ props, renderNode }) => (
    <section className="rounded-[14px] border border-line bg-surface p-4 shadow-bubble">
      <header className="mb-3">
        <h3 className="m-0 text-[16px] leading-[22px] font-semibold tracking-[-0.01em] text-ink">
          {props.title}
        </h3>
        {props.subtitle ? (
          <p className="mt-0.5 mb-0 text-[13.5px] leading-5 text-ink-muted">{props.subtitle}</p>
        ) : null}
      </header>
      <div className="flex flex-col gap-2.5">{renderNode(props.children ?? [])}</div>
    </section>
  ),
});

const TabItem = defineComponent({
  name: 'TabItem',
  description: 'Single tab panel with label and child blocks inside Tabs.',
  props: z.object({
    label: z.string(),
    children: z.array(z.union([Card.ref, LeafUnion])),
  }),
  component: ({ props, renderNode }) => (
    <div className="flex flex-col gap-2.5">{renderNode(props.children ?? [])}</div>
  ),
});

// InteractiveTabs 使用同心圆角分段轨道（10px 外框 + 3px 内边距 + 7px 激活态）实现客户端零刷新切换。
function InteractiveTabs({
  items,
  renderNode,
}: {
  items: readonly unknown[];
  renderNode: (value: unknown) => React.ReactNode;
}) {
  const [activeIndex, setActiveIndex] = useState(0);
  const safeIndex = items.length > 0 ? Math.min(activeIndex, items.length - 1) : 0;
  const activeItem = items[safeIndex];

  return (
    <div className="flex flex-col gap-2.5">
      <div
        className="inline-flex w-fit max-w-full flex-wrap items-center gap-0.5 rounded-[10px] border border-line bg-surface-muted p-[3px]"
        role="tablist"
      >
        {items.map((item, index) => {
          const propsObj =
            typeof item === 'object' && item !== null && 'props' in item
              ? (item as { props?: { label?: unknown } }).props
              : undefined;
          const label =
            typeof propsObj?.label === 'string' && propsObj.label.trim()
              ? propsObj.label
              : `选项 ${index + 1}`;
          const selected = index === safeIndex;
          return (
            <button
              key={`${label}:${index}`}
              type="button"
              role="tab"
              aria-selected={selected}
              className={`h-[28px] rounded-[7px] px-2.5 text-[13.5px] font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] motion-reduce:transition-none ${
                selected
                  ? 'bg-surface text-ink shadow-bubble'
                  : 'bg-transparent text-ink-muted hover:text-ink'
              }`}
              onClick={() => setActiveIndex(index)}
            >
              {label}
            </button>
          );
        })}
      </div>
      {activeItem !== undefined ? <div>{renderNode(activeItem)}</div> : null}
    </div>
  );
}

const Tabs = defineComponent({
  name: 'Tabs',
  description: 'Interactive segmented tabs switching between multiple TabItem panels.',
  props: z.object({
    items: z.array(TabItem.ref),
  }),
  component: ({ props, renderNode }) => (
    <InteractiveTabs items={props.items ?? []} renderNode={renderNode} />
  ),
});

const Stack = defineComponent({
  name: 'Stack',
  description: 'Root layout container arranging structured UI blocks vertically or horizontally.',
  props: z.object({
    children: z.array(z.union([Card.ref, Tabs.ref, LeafUnion])),
    direction: z.enum(['vertical', 'horizontal']).optional(),
    gap: z.enum(['sm', 'md', 'lg']).optional(),
  }),
  component: ({ props, renderNode }) => {
    const dirClass =
      props.direction === 'horizontal'
        ? 'flex-row flex-wrap items-stretch [&>*]:min-w-[200px] [&>*]:flex-1'
        : 'flex-col';
    const gapClass = props.gap === 'sm' ? 'gap-2' : props.gap === 'lg' ? 'gap-4' : 'gap-2.5';
    return <div className={`flex ${dirClass} ${gapClass}`}>{renderNode(props.children ?? [])}</div>;
  },
});

// aetherOpenUILibrary 注册全部可供模型流式编排的 Neutral Zinc 组件，以 Stack 作为默认根容器。
export const aetherOpenUILibrary = createLibrary({
  root: 'Stack',
  components: [
    Stack,
    Card,
    Tabs,
    TabItem,
    MetricGrid,
    Metric,
    BarChart,
    Table,
    KeyValueList,
    KeyValueItem,
    Steps,
    StepItem,
    Callout,
    Badge,
    TextBlock,
  ],
});
