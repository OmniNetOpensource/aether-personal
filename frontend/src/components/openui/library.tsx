// 本文件定义 aether 的 OpenUI 生成式界面组件库：使用 Zod 校验 props 并基于 DESIGN.md Neutral Zinc 令牌渲染结构化与交互组件。

import { Fragment, useContext, useState } from 'react';
import { createLibrary, defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { OpenUIBlockMeta, QuestionPosition } from '../chat/forms/context.js';
import { isQuestionComponent } from './QuestionCard.js';
import { interactionComponents } from './interactions.js';
import { Weather, WeatherForecast, Route, Ticket, Schedule, Receipt } from './daily.js';
import {
  Sparkline,
  Heatmap,
  StackedBarChart,
  RadarChart,
  FunnelChart,
  Gauge,
  RangeBar,
} from './dataCharts.js';
import {
  Comparison,
  ProsCons,
  Ranking,
  Tree,
  Flow,
  Formula,
  Nutrition,
  ColorPalette,
} from './structured.js';
import { LineChart, AreaChart, PieChart, Progress } from './charts.js';
import { Artifact } from './Artifact.js';
import { File, FileList } from './files.js';
import { Image, ImageGallery, EntityList, Carousel, VisualCard, LinkCard } from './media.js';
import { Video } from './Video.js';

// 给卡片中的引导语、正文与备注提供不同阅读层级。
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

// 状态标签可独立使用，也可放在卡片标题旁。
const Badge = defineComponent({
  name: 'Badge',
  description: 'Compact status or category pill.',
  props: z.object({
    label: z.string(),
    tone: z.enum(['neutral', 'accent', 'positive', 'warning', 'error']).optional(),
  }),
  component: ({ props }) => {
    // 状态只改变文字颜色，保持标签底色中性。
    const color = {
      neutral: 'text-ink-secondary',
      accent: 'text-ink',
      positive: 'text-status-success',
      warning: 'text-warning',
      error: 'text-error',
    }[props.tone ?? 'neutral'];
    return (
      <span
        className={`inline-flex max-w-full self-start rounded-full bg-surface-muted px-[9px] py-[3px] text-[12px] leading-[18px] font-medium ${color}`}
      >
        {props.label}
      </span>
    );
  },
});

// 提示条沿用聊天流的中性底色，只有错误使用专用错误色。
const Callout = defineComponent({
  name: 'Callout',
  description: 'Short inline note or error.',
  props: z.object({
    title: z.string(),
    body: z.string(),
    tone: z.enum(['neutral', 'accent', 'warning', 'error']).optional(),
  }),
  component: ({ props }) => (
    <div
      className={`rounded-md px-3 py-2.5 text-[14px] leading-5 whitespace-pre-wrap ${props.tone === 'error' ? 'bg-error-soft text-error' : 'bg-surface-muted text-ink-secondary'}`}
    >
      <span className="mr-2.5 font-medium">{props.title}</span>
      {props.body}
    </div>
  ),
});

// 单项指标只负责数值层级，分栏和外框交给指标组。
const Metric = defineComponent({
  name: 'Metric',
  description: 'Label and value with an optional change.',
  props: z.object({
    label: z.string(),
    value: z.string(),
    delta: z.string().optional(),
    tone: z.enum(['neutral', 'positive', 'negative', 'accent']).optional(),
  }),
  component: ({ props }) => {
    const color = {
      neutral: 'text-ink-muted',
      positive: 'text-status-success',
      negative: 'text-error',
      accent: 'text-ink',
    }[props.tone ?? 'neutral'];
    return (
      <div className="min-w-0">
        <div className="text-[13px] leading-5 text-ink-muted">{props.label}</div>
        <div className="mt-[3px] text-[clamp(19px,4cqi,24px)] leading-8 font-semibold tracking-[-0.03em] tabular-nums">
          {props.value}
        </div>
        {props.delta && <div className={`text-[13px] leading-5 ${color}`}>{props.delta}</div>}
      </div>
    );
  },
});

// 按实际可用宽度排布，长数值可以换行。
const MetricGrid = defineComponent({
  name: 'MetricGrid',
  description: 'A shared row of metrics.',
  props: z.object({ items: z.array(Metric.ref) }),
  component: ({ props, renderNode }) => (
    <div className="openui-panel @container">
      <div className="openui-metrics">{renderNode(props.items ?? [])}</div>
    </div>
  ),
});

// 图表保留原始数值计算比例，显示值可以另带单位。
const BarItemSchema = z.object({
  label: z.string(),
  value: z.number(),
  display: z.string().optional(),
  highlight: z.boolean().optional(),
});

// 类目、柱条与数值按列对齐。
const BarChart = defineComponent({
  name: 'BarChart',
  description: 'Clean horizontal bar chart comparing numeric values across labeled items.',
  props: z.object({
    items: z.array(BarItemSchema),
    title: z.string().optional(),
  }),
  component: ({ props }) => {
    const items = props.items ?? [];
    // 统一比例尺，零值不绘制虚假的最小柱长。
    const max = items.reduce((largest, item) => (item.value > largest ? item.value : largest), 0);
    return (
      <div className="openui-panel">
        {props.title && (
          <h3 className="mb-4 text-[15px] leading-[22px] font-semibold">{props.title}</h3>
        )}
        <div className="grid grid-cols-[fit-content(30%)_minmax(0,1fr)_fit-content(32%)] items-center gap-x-3.5 gap-y-3 text-[14px] leading-[21px]">
          {items.map((item, index) => (
            <div className="contents" key={index}>
              <span>{item.label}</span>
              <div className="h-[7px] overflow-hidden rounded-full bg-surface-muted">
                <div
                  className={`h-full rounded-full motion-safe:transition-[width] ${item.highlight ? 'bg-gold' : 'bg-primary-action'}`}
                  style={{ width: max && item.value > 0 ? `${(item.value / max) * 100}%` : '0%' }}
                />
              </div>
              <span className="text-right font-mono text-[13px] text-ink-secondary tabular-nums">
                {item.display ?? item.value}
              </span>
            </div>
          ))}
        </div>
      </div>
    );
  },
});

// 表格仅在自身区域滚动；推荐行用首列旁的小圆点标识。
const Table = defineComponent({
  name: 'Table',
  description: 'Comparison table with an optional one-based highlighted row.',
  props: z.object({
    columns: z.array(z.string()),
    rows: z.array(z.array(z.string())),
    caption: z.string().optional(),
    highlightRow: z.number().int().positive().optional(),
  }),
  component: ({ props }) => (
    <div className="openui-panel">
      {props.caption && (
        <h3 className="text-[15px] leading-[22px] font-semibold">{props.caption}</h3>
      )}
      <div className="overflow-x-auto rounded-md">
        <table className="w-full border-collapse text-right text-[14px] leading-5 text-ink-secondary tabular-nums">
          <thead>
            <tr>
              {(props.columns ?? []).map((column, index) => (
                <th
                  key={index}
                  className="px-1.5 py-3 text-[13px] font-normal whitespace-nowrap text-ink-muted first:pl-3.5 first:text-left last:pr-0"
                >
                  {column}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {(props.rows ?? []).map((row, index) => (
              <tr key={index} className="border-t border-line">
                {row.map((cell, col) => (
                  <td
                    key={col}
                    className="relative px-1.5 py-3 align-top [overflow-wrap:normal] first:pl-3.5 first:text-left first:font-medium first:text-ink last:pr-0"
                  >
                    {col === 0 && props.highlightRow === index + 1 && (
                      <span
                        role="img"
                        aria-label="重点行"
                        className="absolute top-[19px] left-0 size-1.5 rounded-full bg-gold"
                      />
                    )}
                    {cell}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  ),
});

// 同一组属性在窄容器内允许标签与值换行。
const KeyValueItem = defineComponent({
  name: 'KeyValueItem',
  description: 'Label, value and optional note.',
  props: z.object({ label: z.string(), value: z.string(), note: z.string().optional() }),
  component: ({ props }) => (
    <div className="openui-fact">
      <dt className="text-[13px] leading-5 text-ink-muted">{props.label}</dt>
      <dd>
        {props.value}
        {props.note && (
          <span className="ml-1.5 text-[13px] font-normal text-ink-muted">{props.note}</span>
        )}
      </dd>
    </div>
  ),
});

// 详细参数逐行排版，短属性可以横向并排。
const KeyValueList = defineComponent({
  name: 'KeyValueList',
  description: 'Vertical specifications or horizontal short facts.',
  props: z.object({
    items: z.array(KeyValueItem.ref),
    direction: z.enum(['vertical', 'horizontal']).optional(),
    connector: z.string().optional(),
  }),
  component: ({ props, renderNode }) => {
    const items = props.items ?? [];
    // 两端有关系说明时，将说明放在两个属性之间，例如行程时长。
    if (props.direction === 'horizontal' && props.connector && items.length === 2) {
      return (
        <div className="openui-panel openui-pair">
          <dl>{renderNode(items[0])}</dl>
          <span className="text-center text-[13px] leading-5 text-ink-muted">
            {props.connector}
          </span>
          <dl>{renderNode(items[1])}</dl>
        </div>
      );
    }
    return (
      <dl
        className={`openui-panel ${props.direction === 'horizontal' ? 'openui-facts flex flex-wrap justify-between gap-3' : 'divide-y divide-line [&>div]:py-2 [&>div:first-child]:pt-0 [&>div:last-child]:pb-0'}`}
      >
        {renderNode(items)}
      </dl>
    );
  },
});

// 可选时间独立成列，状态点与标题首行对齐。
const StepItem = defineComponent({
  name: 'StepItem',
  description: 'Timeline entry with an optional time.',
  props: z.object({
    title: z.string(),
    detail: z.string().optional(),
    status: z.enum(['done', 'active', 'pending']).optional(),
    time: z.string().optional(),
  }),
  component: ({ props }) => {
    const dot = {
      active: 'bg-gold ring-4 ring-gold-soft',
      done: 'bg-primary-action',
      pending: 'border border-line-strong',
    }[props.status ?? 'pending'];
    return (
      <li className="openui-step">
        {props.time && (
          <span className="font-mono text-[14px] leading-[22px] text-ink-secondary tabular-nums">
            {props.time}
          </span>
        )}
        <span className="relative flex justify-center pt-[7px]">
          <span className={`size-2 rounded-full ${dot}`} />
        </span>
        <div className="min-w-0">
          <div className="text-[15px] leading-[22px] font-medium">{props.title}</div>
          {props.detail && (
            <div className="mt-[3px] text-[14px] leading-[21px] whitespace-pre-wrap text-ink-muted">
              {props.detail}
            </div>
          )}
        </div>
      </li>
    );
  },
});

// 关联步骤共用一条时间轴，不带时间的旧消息省去时间列。
const Steps = defineComponent({
  name: 'Steps',
  description: 'Ordered timeline.',
  props: z.object({ items: z.array(StepItem.ref) }),
  component: ({ props, renderNode }) => (
    <ol className="openui-panel openui-steps">{renderNode(props.items ?? [])}</ol>
  ),
});

// 原生折叠区域将展开状态保留在各条目中，流式更新无需同步额外状态。
const Accordion = defineComponent({
  name: 'Accordion',
  description: 'Independently expandable explanations.',
  props: z.object({ items: z.array(z.object({ title: z.string(), body: z.string() })) }),
  component: ({ props }) => (
    <div className="openui-panel divide-y divide-line">
      {(props.items ?? []).map((item, i) => (
        <details key={i} className="group py-3 first:pt-0 last:pb-0">
          <summary className="flex cursor-pointer list-none items-center justify-between gap-2 text-[15px] leading-[22px] font-medium [&::-webkit-details-marker]:hidden">
            {item.title}
            <svg
              className="size-4 shrink-0 fill-none stroke-current stroke-[1.6] group-open:rotate-180"
              viewBox="0 0 16 16"
            >
              <path d="m3 6 5 5 5-5" />
            </svg>
          </summary>
          <p className="mt-2 pr-5 text-[14px] leading-[21px] whitespace-pre-wrap text-ink-secondary">
            {item.body}
          </p>
        </details>
      ))}
    </div>
  ),
});

// 将来自前文的原话与当前判断分开，方便用户核对推荐依据。
const ContextCard = defineComponent({
  name: 'ContextCard',
  description: 'A prior quote and the current reasoning.',
  props: z.object({
    title: z.string(),
    quote: z.string(),
    explanation: z.string(),
    source: z.string().optional(),
  }),
  component: ({ props }) => (
    <div className="openui-panel flex flex-col gap-[18px]">
      <h3 className="text-[17px] leading-6 font-semibold">{props.title}</h3>
      <blockquote className="border-l-2 border-gold pl-3 text-[14px] leading-[21px] text-ink-secondary">
        {props.source && (
          <p className="mb-1 text-[13px] leading-5 text-ink-muted">{props.source}</p>
        )}
        {props.quote}
      </blockquote>
      <p className="border-t border-line pt-3 text-[14px] leading-[21px] text-ink-secondary">
        {props.explanation}
      </p>
    </div>
  ),
});

// 新增的只读组件在所有容器中使用相同的注册表。
const displayComponents = [
  Weather,
  WeatherForecast,
  Route,
  Ticket,
  Schedule,
  Receipt,
  Sparkline,
  Heatmap,
  StackedBarChart,
  RadarChart,
  FunnelChart,
  Gauge,
  RangeBar,
  Comparison,
  ProsCons,
  Ranking,
  Tree,
  Flow,
  Formula,
  Nutrition,
  ColorPalette,
] as const;

// 预声明顶层容器之间允许嵌套的联合引用集合，保持 OpenUI 组合灵活而有边界。
const LeafUnion = z.union([
  ...displayComponents.map((component) => component.ref),
  LineChart.ref,
  AreaChart.ref,
  PieChart.ref,
  Progress.ref,
  File.ref,
  FileList.ref,
  Artifact.ref,
  Video.ref,
  Image.ref,
  ImageGallery.ref,
  Carousel.ref,
  Accordion.ref,
  EntityList.ref,
  VisualCard.ref,
  LinkCard.ref,
  ContextCard.ref,
  TextBlock.ref,
  Badge.ref,
  Callout.ref,
  MetricGrid.ref,
  BarChart.ref,
  Table.ref,
  KeyValueList.ref,
  Steps.ref,
]);

// 标题区与内容区分开，单卡片标签页可将切换器放在标题旁。
const Card = defineComponent({
  name: 'Card',
  description: 'One surface for a title and related content.',
  props: z.object({
    title: z.string(),
    children: z.array(LeafUnion),
    subtitle: z.string().optional(),
    badge: z.optional(Badge.ref),
  }),
  component: ({ props, renderNode }) => (
    <section className="openui-panel openui-card">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-[17px] leading-6 font-semibold tracking-[-0.02em]">{props.title}</h3>
          {props.subtitle && (
            <p className="mt-1 text-[13px] leading-5 text-ink-muted">{props.subtitle}</p>
          )}
        </div>
        {props.badge && renderNode(props.badge)}
      </header>
      <div className="openui-body flex min-w-0 flex-col items-stretch gap-[18px]">
        {renderNode(props.children ?? [])}
      </div>
    </section>
  ),
});

// 一个标签页也可承载多个独立内容块。
const TabItem = defineComponent({
  name: 'TabItem',
  description: 'One tab panel.',
  props: z.object({ label: z.string(), children: z.array(z.union([Card.ref, LeafUnion])) }),
  component: ({ props, renderNode }) => (
    <div className="openui-tab">{renderNode(props.children ?? [])}</div>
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
    <div className="openui-tabs">
      <div
        className="inline-flex w-fit max-w-full flex-wrap items-center rounded-[10px] bg-surface-muted p-[3px]"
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
              className={`h-[28px] rounded-[7px] px-3 text-[13px] leading-5 font-medium transition-[background-color,color,box-shadow] duration-[140ms] motion-reduce:transition-none ${
                selected
                  ? 'bg-surface text-ink shadow-card'
                  : 'bg-transparent text-ink-muted hover:text-ink'
              }`}
              onClick={() => setActiveIndex(index)}
            >
              {label}
            </button>
          );
        })}
      </div>
      {activeItem !== undefined ? renderNode(activeItem) : null}
    </div>
  );
}

// 标签组承载可切换的面板。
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

// 根容器安排独立内容块，横排空间不足时换行。
const Stack = defineComponent({
  name: 'Stack',
  description: 'Root layout container arranging structured UI blocks vertically or horizontally.',
  props: z.object({
    // 交互只作为独立根块，避免把提交控件隐藏在标签页或嵌套卡片中。
    children: z.array(
      z.union([Card.ref, Tabs.ref, LeafUnion, ...interactionComponents.map((item) => item.ref)]),
    ),
    direction: z.enum(['vertical', 'horizontal']).optional(),
    gap: z.enum(['sm', 'md', 'lg']).optional(),
  }),
  component: function StackView({ props, renderNode }) {
    const { questionOffset } = useContext(OpenUIBlockMeta);
    const dirClass =
      props.direction === 'horizontal'
        ? 'flex-row flex-wrap items-stretch [&>*]:min-w-[min(200px,100%)] [&>*]:flex-1'
        : 'flex-col';
    const gapClass = props.gap === 'sm' ? 'gap-2' : props.gap === 'lg' ? 'gap-5' : 'gap-3';
    const children = props.children ?? [];
    let nextQuestionPosition = questionOffset;
    return (
      <div className={`flex min-w-0 tabular-nums ${dirClass} ${gapClass}`}>
        {children.map((child, index) => {
          const isQuestion =
            typeof child === 'object' &&
            child !== null &&
            'typeName' in child &&
            isQuestionComponent(child.typeName);
          if (!isQuestion) return <Fragment key={index}>{renderNode(child)}</Fragment>;
          const position = questionOffset < 0 ? -1 : nextQuestionPosition++;
          return (
            <QuestionPosition key={index} value={position}>
              {renderNode(child)}
            </QuestionPosition>
          );
        })}
      </div>
    );
  },
});

// aetherOpenUILibrary 注册全部可供模型流式编排的 Neutral Zinc 组件，以 Stack 作为默认根容器。
export const aetherOpenUILibrary = createLibrary({
  root: 'Stack',
  components: [
    Stack,
    ...interactionComponents,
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
    ...displayComponents,
    LineChart,
    AreaChart,
    PieChart,
    Progress,
    File,
    FileList,
    Artifact,
    Video,
    Image,
    ImageGallery,
    Carousel,
    Accordion,
    EntityList,
    VisualCard,
    LinkCard,
    ContextCard,
    TextBlock,
  ],
});
