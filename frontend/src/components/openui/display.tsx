// 本文件为只读 OpenUI 组件统一处理流式参数、面板标题和重复出现的数据布局。

import type { ReactNode } from 'react';
import { defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';

// Renderer 直接传递尚在生成的 props。等输入满足对应组件的契约，再计算坐标和比例。
export function display<T extends z.ZodObject>(
  name: string,
  description: string,
  props: T,
  render: (data: z.infer<T>) => ReactNode,
) {
  return defineComponent({
    name,
    description,
    props,
    component: ({ props: input }) => {
      const parsed = props.safeParse(input);
      return parsed.success ? <>{render(parsed.data)}</> : null;
    },
  });
}

// 独立面板和 Card 内的子项共用同一结构，外框由现有 openui-panel 的父级选择器决定。
export function Panel({
  title,
  badge,
  children,
  note,
}: {
  title: string;
  badge?: string;
  children: ReactNode;
  note?: string;
}) {
  return (
    <section className="openui-panel tabular-nums">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="min-w-0 text-[17px] leading-6 font-semibold tracking-[-0.02em]">{title}</h3>
        {badge && (
          <span className="rounded-full bg-surface-muted px-[9px] py-0.5 text-xs leading-5 text-ink-secondary">
            {badge}
          </span>
        )}
      </div>
      <div className="mt-[15px]">{children}</div>
      {note && (
        <div className="mt-[15px] border-t border-line pt-3 text-[13px] leading-5 text-ink-muted">
          {note}
        </div>
      )}
    </section>
  );
}

// 标签和值保持为文本，允许时间、金额与单位使用原始格式。
export const fact = z.object({ label: z.string(), value: z.string() });

// 天气、票务下方的短属性共用三列分隔线。
export function Facts({ items }: { items: z.infer<typeof fact>[] }) {
  return (
    <dl className="flex divide-x divide-line">
      {items.map(({ label, value }, i) => (
        <div key={i} className="min-w-0 flex-1 px-4 first:pl-0 last:pr-0 max-[540px]:px-2">
          <dt className="text-[13px] leading-5 text-ink-muted">{label}</dt>
          <dd className="text-[17px] leading-6 font-semibold">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

// 分段条和图例按相同顺序取色，突出第一项，其余使用中性色阶。
export const seriesColors = [
  'var(--gold)',
  'var(--primary-action-bg)',
  'var(--text-muted)',
  'var(--line-strong)',
];

// 每段的宽度按真实数值分配，零值不占用分隔线。
export function Segments({
  values,
  colors = seriesColors,
}: {
  values: number[];
  colors?: string[];
}) {
  return (
    <div
      aria-hidden="true"
      className="flex h-[13px] gap-0.5 overflow-hidden rounded-md bg-surface-muted"
    >
      {values.map(
        (value, i) =>
          value > 0 && <span key={i} style={{ flex: value, backgroundColor: colors[i] }} />,
      )}
    </div>
  );
}

// 小色块仅用于数据关联，标签可独立阅读。
export function LegendLabel({ color, label }: { color: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <i
        aria-hidden="true"
        className="size-2 shrink-0 rounded-[3px]"
        style={{ backgroundColor: color }}
      />
      {label}
    </span>
  );
}
