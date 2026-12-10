// 本文件是统一的消息底部时间组件：按今天/昨天/同年/跨年格式化消息时间，并提供同日判断供消息分组复用。

// MessageTimestamp 渲染位于用户或助手消息底部的统一 12px 时间标签，悬停展示完整日期时间。
export function MessageTimestamp({ createdAt }: { createdAt: Date }) {
  return (
    <time
      dateTime={createdAt.toISOString()}
      title={formatFullTimestamp(createdAt)}
      className="inline-block text-[12px] leading-4 font-normal whitespace-nowrap text-ink-muted tabular-nums select-none"
    >
      {formatMessageTimestamp(createdAt)}
    </time>
  );
}

// sameDay 判断两个时间是否属于本地日历的同一天。
export function sameDay(a: Date, b: Date) {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

// timeLabel 将小时与分钟格式化为固定两位 24 小时制（HH:mm）。
function timeLabel(date: Date) {
  return `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`;
}

// formatFullTimestamp 生成用于原生 title 提示的完整中文日期与时间。
function formatFullTimestamp(date: Date) {
  return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日 ${timeLabel(date)}`;
}

// formatMessageTimestamp 按与今天的距离输出紧凑且无歧义的时间文案：今天仅显时刻，其余自包含日期。
function formatMessageTimestamp(date: Date) {
  const today = new Date();
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (sameDay(date, today)) return timeLabel(date);
  if (sameDay(date, yesterday)) return `昨天 ${timeLabel(date)}`;
  if (date.getFullYear() === today.getFullYear()) {
    return `${date.getMonth() + 1}月${date.getDate()}日 ${timeLabel(date)}`;
  }
  return formatFullTimestamp(date);
}
