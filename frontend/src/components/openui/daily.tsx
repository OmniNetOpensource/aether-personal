// 本文件呈现天气、出行、日程和账单，日期、路线与票据信息全部来自当前回复。

import { z } from 'zod/v4';
import { display, Panel, fact, Facts, Segments } from './display.js';

// 当前气温与天气现象优先，附加事实按需显示。
export const Weather = display(
  'Weather',
  'Current weather and short facts.',
  z.object({
    location: z.string(),
    temperature: z.string(),
    condition: z.string(),
    range: z.string().optional(),
    facts: z.array(fact).max(3).optional(),
    time: z.string().optional(),
  }),
  ({ location, temperature, condition, range, facts, time }) => (
    <Panel title={location} badge={time}>
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex items-center gap-2.5">
          <span className="text-[38px] leading-[46px] font-medium tracking-[-0.05em]">
            {temperature}
          </span>
          <span className="text-[15px] leading-[22px] font-medium">{condition}</span>
        </div>
        {range && <span className="text-[13px] leading-5 text-ink-muted">{range}</span>}
      </div>
      {!!facts?.length && (
        <div className="mt-[14px]">
          <Facts items={facts} />
        </div>
      )}
    </Panel>
  ),
);

// 所有日期共用温标，等温时使用中点标记。
export const WeatherForecast = display(
  'WeatherForecast',
  'Daily low and high temperatures in Celsius.',
  z.object({
    title: z.string(),
    days: z
      .array(
        z.object({
          day: z.string(),
          condition: z.string(),
          low: z.number(),
          high: z.number(),
          highlight: z.boolean().optional(),
        }),
      )
      .min(1),
  }),
  ({ title, days }) => {
    if (days.some((day) => day.high < day.low)) return null;
    const min = Math.min(...days.map((day) => day.low)),
      max = Math.max(...days.map((day) => day.high));
    const position = (n: number) => (max === min ? 50 : (100 * (n - min)) / (max - min));
    return (
      <Panel title={title} badge="摄氏度">
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto_minmax(36px,3fr)_auto] items-center gap-x-2 gap-y-2.5 text-[14px] leading-[22px]">
          {days.map(({ day, condition, low, high, highlight }, i) => (
            <div key={i} className="contents">
              <span>{day}</span>
              <span className="text-ink-muted">{condition}</span>
              <span className="text-right">{low}°</span>
              <div className="relative h-[5px] overflow-hidden rounded-full bg-surface-muted">
                <div
                  className={`absolute h-full min-w-[4px] rounded-full ${highlight ? 'bg-gold' : 'bg-line-strong'}`}
                  style={{
                    left: `min(${position(low)}%, 100% - 4px)`,
                    width: position(high) - position(low) + '%',
                  }}
                />
              </div>
              <span>{high}°</span>
            </div>
          ))}
        </div>
      </Panel>
    );
  },
);

// 分段时长同时生成路线比例条和总时长。
export const Route = display(
  'Route',
  'Travel segments in minutes.',
  z.object({
    title: z.string(),
    start: z.string(),
    end: z.string(),
    legs: z.array(z.object({ label: z.string(), minutes: z.number().positive() })).min(1),
  }),
  ({ title, start, end, legs }) => {
    const minutes = legs.map((leg) => leg.minutes);
    return (
      <Panel title={title} badge={`约 ${minutes.reduce((sum, n) => sum + n, 0)} 分钟`}>
        <Segments
          values={minutes}
          colors={legs.map((_, i) => (i % 2 ? 'var(--primary-action-bg)' : 'var(--line-strong)'))}
        />
        <div className="mt-2 mb-1 flex justify-between gap-3 text-[13px] leading-5 text-ink-muted">
          <span>{start}</span>
          <span className="text-right">{end}</span>
        </div>
        <dl className="divide-y divide-line">
          {legs.map((leg, i) => (
            <div
              key={i}
              className="flex justify-between gap-3 py-2.5 text-[14px] leading-[21px] last:pb-0"
            >
              <dt>{leg.label}</dt>
              <dd className="shrink-0">{leg.minutes} 分钟</dd>
            </div>
          ))}
        </dl>
      </Panel>
    );
  },
);

// 两侧对齐起止时间和地点，酒店也可填写入住与离店信息。
export const Ticket = display(
  'Ticket',
  'Booking with paired endpoints and optional facts.',
  z.object({
    title: z.string(),
    from: fact,
    to: fact,
    service: z.string(),
    duration: z.string(),
    facts: z.array(fact).max(3).optional(),
    badge: z.string().optional(),
  }),
  ({ title, from, to, service, duration, facts, badge }) => (
    <Panel title={title} badge={badge}>
      <div className="grid grid-cols-[1fr_1.2fr_1fr] items-center gap-3">
        <div>
          <div className="text-2xl font-semibold">{from.value}</div>
          {from.label}
        </div>
        <div className="text-center text-[14px] leading-[21px] text-ink-secondary">
          {service}
          <div className="relative my-1.5 h-px bg-line-strong after:absolute after:right-0 after:bottom-0 after:w-2 after:origin-right after:rotate-[35deg] after:border-b after:border-line-strong" />
          <span className="text-[13px] text-ink-muted">{duration}</span>
        </div>
        <div className="text-right">
          <div className="text-2xl font-semibold">{to.value}</div>
          {to.label}
        </div>
      </div>
      {!!facts?.length && (
        <div className="mt-[17px] border-t border-dashed border-line-strong pt-3">
          <Facts items={facts} />
        </div>
      )}
    </Panel>
  ),
);

// 复用 Steps 的列对齐和连接线，不创建定时任务。
export const Schedule = display(
  'Schedule',
  'Read-only timed agenda.',
  z.object({
    title: z.string(),
    items: z
      .array(
        z.object({
          time: z.string(),
          title: z.string(),
          detail: z.string().optional(),
          highlight: z.boolean().optional(),
        }),
      )
      .min(1),
  }),
  ({ title, items }) => (
    <Panel title={title} badge={items.length + ' 个安排'}>
      <ol className="openui-steps">
        {items.map((item, i) => (
          <li key={i} className="openui-step">
            <span className="text-[14px] leading-[22px] text-ink-secondary">{item.time}</span>
            <span className="relative flex justify-center pt-[7px]">
              <span
                className={`size-2 rounded-full ${item.highlight ? 'bg-gold' : 'bg-line-strong'}`}
              />
            </span>
            <div className="min-w-0">
              <div className="text-[15px] leading-[22px] font-medium">{item.title}</div>
              {item.detail && (
                <div className="mt-1 text-[13px] leading-5 text-ink-muted">{item.detail}</div>
              )}
            </div>
          </li>
        ))}
      </ol>
    </Panel>
  ),
);

// 金额保留原始货币格式，实付合计允许包含折扣与税费。
export const Receipt = display(
  'Receipt',
  'Itemized bill with an explicit total.',
  z.object({
    title: z.string(),
    items: z.array(fact.extend({ note: z.string().optional() })).min(1),
    total: z.string(),
    badge: z.string().optional(),
  }),
  ({ title, items, total, badge }) => (
    <Panel title={title} badge={badge}>
      <dl className="divide-y divide-line">
        {items.map(({ label, note, value }, i) => (
          <div
            key={i}
            className="flex justify-between gap-3 py-2.5 text-[14px] leading-[21px] last:pb-0"
          >
            <dt>
              {label}
              {note && <span className="ml-3 text-[13px] text-ink-muted">{note}</span>}
            </dt>
            <dd className="text-right">{value}</dd>
          </div>
        ))}
      </dl>
      <div className="mt-[14px] flex items-center justify-between gap-3 border-t border-dashed border-line-strong pt-[14px] font-semibold">
        <span>合计</span>
        <span className="text-2xl">{total}</span>
      </div>
    </Panel>
  ),
);
