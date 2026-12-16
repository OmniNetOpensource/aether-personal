// 本文件实现表单内的单日月历。计算始终使用用户当地的日历日，提交的值固定为 YYYY-MM-DD。
import { useRef, useState, type KeyboardEvent } from 'react';
import type { PendingFormField } from '../../../lib/serverEvents.js';

// 使用当地中午避开夏令时切换和 UTC 日期偏移。
function atNoon(day: string) {
  return new Date(day + 'T12:00:00');
}

// 按本地日期生成可直接和字段边界比较的字符串。
function dayKey(day: Date) {
  return [
    String(day.getFullYear()).padStart(4, '0'),
    String(day.getMonth() + 1).padStart(2, '0'),
    String(day.getDate()).padStart(2, '0'),
  ].join('-');
}

// 月份切换固定从一号开始，避免月末跳到下下个月。
function moveMonth(first: string, delta: number) {
  const date = atNoon(first);
  date.setMonth(date.getMonth() + delta);
  return dayKey(date);
}

// 显示周几，跨年时同时带上年份。
function dayLabel(value: string, today: string) {
  if (!value) return '选择日期';
  const day = atNoon(value);
  const year = value.slice(0, 4) === today.slice(0, 4) ? '' : day.getFullYear() + '年';
  return (
    year + (day.getMonth() + 1) + '月' + day.getDate() + '日 周' + '日一二三四五六'[day.getDay()]
  );
}

// 日期、分组与搜索选择共用同一条单线方向标记。
export function Chevron({ direction }: { direction: 'down' | 'left' | 'right' }) {
  return (
    <svg
      aria-hidden="true"
      className="size-4 shrink-0 fill-none stroke-current stroke-[1.7] [stroke-linecap:round] [stroke-linejoin:round]"
      viewBox="0 0 24 24"
    >
      <path d={{ down: 'm6 9 6 6 6-6', left: 'm15 6-6 6 6 6', right: 'm9 6 6 6-6 6' }[direction]} />
    </svg>
  );
}

// CalendarField 以周一为首列，可用方向键跨日和跨月。小屏选中后收起，给剩余字段留出空间。
export function CalendarField({
  field,
  value,
  onChange,
  initiallyOpen = false,
}: {
  field: PendingFormField;
  value: string;
  onChange: (day: string) => void;
  initiallyOpen?: boolean;
}) {
  const [today, setToday] = useState(() => dayKey(new Date()));
  const min = field.min_date ?? '0001-01-01';
  const max = field.max_date ?? '9999-12-31';
  const start = value || (today < min ? min : today > max ? max : today);
  const [open, setOpen] = useState(initiallyOpen);
  const [cursor, setCursor] = useState(start);
  const toggle = useRef<HTMLButtonElement>(null);
  const moveFocus = useRef(false);

  // 生成本月的日期、首日偏移和相邻月份的可选范围。
  const month = cursor.slice(0, 7);
  const first = month + '-01';
  const date = atNoon(first);
  const offset = (date.getDay() + 6) % 7;
  const last = atNoon(first);
  last.setMonth(last.getMonth() + 1, 0);
  const previous = moveMonth(first, -1);
  const next = moveMonth(first, 1);
  const days = Array.from(
    { length: last.getDate() },
    (_, i) => month + '-' + String(i + 1).padStart(2, '0'),
  );
  const available = (day: string) => day >= min && day <= max;

  // 快捷项只展示实际可选且不重复的日期；通用表单也可以选过去的日期。
  const saturday = 5 - ((atNoon(today).getDay() + 6) % 7);
  const shortcuts = new Map<string, string>();
  for (const [label, delta] of [
    ['今天', 0],
    ['明天', 1],
    ['本周六', saturday],
    ['本周日', saturday + 1],
  ] as const) {
    const d = atNoon(today);
    d.setDate(d.getDate() + delta);
    const key = dayKey(d);
    if (delta >= 0 && available(key) && !shortcuts.has(key)) shortcuts.set(key, label);
  }

  // 收起时把焦点还给日期摘要，避免焦点落到已卸载的格子上。
  function close() {
    setOpen(false);
    toggle.current?.focus({ preventScroll: true });
  }

  function choose(day: string) {
    onChange(day);
    if (day) setCursor(day);
    if (!day || window.matchMedia('(max-width: 650px)').matches) close();
  }

  // 只在用户按方向键时移动焦点，默认展开月历不会抢走聊天输入框的焦点。
  function navigate(event: KeyboardEvent<HTMLButtonElement>, day: string) {
    const delta: Record<string, number> = {
      ArrowLeft: -1,
      ArrowRight: 1,
      ArrowUp: -7,
      ArrowDown: 7,
    };
    const step = delta[event.key];
    if (!step) return;
    event.preventDefault();
    const d = atNoon(day);
    d.setDate(d.getDate() + step);
    const key = dayKey(d);
    if (d.getFullYear() < 1 || d.getFullYear() > 9999 || !available(key)) return;
    moveFocus.current = true;
    setCursor(key);
  }

  return (
    <div
      className="ui-day"
      data-form-field={field.name}
      data-open={open}
      onKeyDown={(event) => {
        if (open && event.key === 'Escape') {
          event.preventDefault();
          close();
        }
      }}
    >
      <div className="ui-day-head">
        <span className="ui-label">
          {field.label}
          {!field.required && <small>选填</small>}
        </span>
        <button
          ref={toggle}
          type="button"
          className="ui-date-toggle"
          aria-expanded={open}
          aria-label={field.label + '，' + dayLabel(value, today)}
          onClick={() => {
            setToday(dayKey(new Date()));
            setCursor(start);
            setOpen(!open);
          }}
        >
          <span>{dayLabel(value, today)}</span>
          <Chevron direction="down" />
        </button>
      </div>
      {open && (
        <div className="ui-month" role="group" aria-label={field.label}>
          <div className="ui-month-head">
            <button
              type="button"
              aria-label="上个月"
              disabled={month <= min.slice(0, 7)}
              onClick={() => setCursor(previous < min ? min : previous)}
            >
              <Chevron direction="left" />
            </button>
            <span aria-live="polite">
              {date.getFullYear()} 年 {date.getMonth() + 1} 月
            </span>
            <button
              type="button"
              aria-label="下个月"
              disabled={month >= max.slice(0, 7)}
              onClick={() => setCursor(next)}
            >
              <Chevron direction="right" />
            </button>
          </div>
          <div className="ui-week" aria-hidden="true">
            {Array.from('一二三四五六日', (day) => (
              <span key={day}>{day}</span>
            ))}
          </div>
          <div className="ui-days">
            {days.map((key, i) => (
              <button
                type="button"
                key={key}
                style={i === 0 ? { gridColumnStart: offset + 1 } : undefined}
                disabled={!available(key)}
                ref={
                  key === cursor
                    ? (node) => {
                        if (node && moveFocus.current) {
                          moveFocus.current = false;
                          node.focus({ preventScroll: true });
                        }
                      }
                    : undefined
                }
                tabIndex={key === cursor ? 0 : -1}
                aria-pressed={key === value}
                aria-current={key === today ? 'date' : undefined}
                aria-label={dayLabel(key, today)}
                onKeyDown={(e) => navigate(e, key)}
                onClick={() => choose(key)}
              >
                <span>{i + 1}</span>
              </button>
            ))}
          </div>
          {(shortcuts.size > 0 || (!field.required && value)) && (
            <div className="ui-shortcuts">
              {[...shortcuts].map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  title={dayLabel(key, today)}
                  onClick={() => choose(key)}
                >
                  {label}
                </button>
              ))}
              {!field.required && value && (
                <button type="button" onClick={() => choose('')}>
                  清空
                </button>
              )}
            </div>
          )}
        </div>
      )}
      {field.description && <p className="ui-help">{field.description}</p>}
    </div>
  );
}
