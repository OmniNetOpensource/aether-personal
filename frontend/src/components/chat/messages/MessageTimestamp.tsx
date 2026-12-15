// 本文件统一聊天和历史搜索的本地日期分组、时刻与完整时间提示。

// MessageTimestamp 在有日期分组的列表内只显示时刻，悬停仍可查看完整日期时间。
export function MessageTimestamp({
  createdAt,
  timeOnly = false,
}: {
  createdAt: Date;
  timeOnly?: boolean;
}) {
  const day = timeOnly ? null : messageDayLabel(createdAt);
  return (
    <time
      dateTime={createdAt.toISOString()}
      title={formatFullTimestamp(createdAt)}
      className="inline-block text-[12px] leading-4 font-normal whitespace-nowrap text-ink-muted tabular-nums select-none"
    >
      {day && day !== '今天' ? `${day} ` : null}
      {timeLabel(createdAt)}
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

// messageDayLabel 使用本地日历划分今天、昨天及更早的消息，跨年时补齐年份。
export function messageDayLabel(date: Date) {
  const today = new Date();
  if (sameDay(date, today)) return '今天';
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (sameDay(date, yesterday)) return '昨天';
  const year = date.getFullYear() === today.getFullYear() ? '' : `${date.getFullYear()}年`;
  return `${year}${date.getMonth() + 1}月${date.getDate()}日`;
}
