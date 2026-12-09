// 本文件实现管理看板「使用统计」视图：按 Forest Study 令牌展示核心概览、功能使用排行与未使用功能、24 小时活跃时段、每日趋势与账号活跃度。

import { useState } from 'react';
import { formatNumber, formatRelativeTime, type AnalyticsReport } from './api.js';
import type { AnalyticsRange } from './state.js';

// featureCatalog 登记前端全部 18 个埋点功能的中英文映射，用于渲染排行并补全 0 次使用的功能。
const featureCatalog: readonly (readonly [string, string])[] = [
  ['send_message', '发送消息'],
  ['app_open', '打开应用'],
  ['add_attachment', '添加图片/文件'],
  ['play_speech', '语音朗读'],
  ['copy_message', '复制回复'],
  ['quote_message', '划词引用'],
  ['open_shared_files', '共享文件'],
  ['open_history_search', '搜索历史聊天'],
  ['open_schedules', '定时安排'],
  ['open_memories', '查看记忆'],
  ['open_skills', 'Skills'],
  ['open_collector', '消息采集'],
  ['open_credentials', '已保存账号'],
  ['open_notifications', '消息通知'],
  ['open_account_settings', '账号与密码'],
  ['open_desktop_viewer', '查看云桌面'],
  ['resolve_form_request', '表单交互'],
  ['resolve_credential_request', '凭据交互'],
];

const featureLabels = new Map<string, string>(featureCatalog);

const rangeLabels: Readonly<Record<AnalyticsRange, string>> = {
  '24h': '近 24 小时',
  '7d': '近 7 天',
  '30d': '近 30 天',
};

const rangeDaysCount: Readonly<Record<AnalyticsRange, number>> = {
  '24h': 2,
  '7d': 7,
  '30d': 30,
};

// formatFeatureLabel 将埋点事件名转为中文功能名，未知键回退原名。
function formatFeatureLabel(eventName: string): string {
  return featureLabels.get(eventName) ?? eventName;
}

// buildDailySeries 补全筛选窗口内连续本地日期序列（YYYY-MM-DD），保证 0 次的日期也在趋势图中占位。
function buildDailySeries(
  report: AnalyticsReport,
  range: AnalyticsRange,
): readonly {
  readonly day: string;
  readonly label: string;
  readonly count: number;
  readonly users: number;
}[] {
  const byDay = new Map(report.daily.map((item) => [item.day, item]));
  const totalDays = rangeDaysCount[range];
  const endDate = new Date(report.to);
  const formatter = new Intl.DateTimeFormat('en-CA', {
    timeZone: report.tz,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  });

  const days: string[] = [];
  for (let offset = totalDays - 1; offset >= 0; offset--) {
    const point = new Date(endDate.getTime() - offset * 86_400_000);
    const key = formatter.format(point);
    if (!days.includes(key)) days.push(key);
  }
  for (const key of byDay.keys()) {
    if (!days.includes(key)) days.push(key);
  }
  days.sort();

  return days.map((day) => {
    const hit = byDay.get(day);
    return {
      day,
      label: day.slice(5).replace('-', '/'),
      count: hit?.events_count ?? 0,
      users: hit?.users_count ?? 0,
    };
  });
}

// AnalyticsViewProps 接收后端聚合报告、当前筛选条件与单账号下钻回调。
export interface AnalyticsViewProps {
  report: AnalyticsReport;
  range: AnalyticsRange;
  selectedUserID: string;
  selectedUsername: string;
  onSelectUser: (userID: string) => void;
}

const cardClass = 'rounded-[12px] border border-card-border bg-surface px-4 py-[14px] shadow-card';
const cardHeadClass = 'mb-3 flex flex-wrap items-baseline justify-between gap-[6px]';
const cardTitleClass = 'm-0 text-[13.5px] font-[650] text-ink';
const cardMetaClass = 'text-[11.5px] tabular-nums text-ink-muted';

// AnalyticsPage 渲染「使用统计」全页：概览 KPI、功能排行与未使用功能、24 小时分布、每日趋势与账号活跃度。
export function AnalyticsPage({
  report,
  range,
  selectedUserID,
  selectedUsername,
  onSelectUser,
}: AnalyticsViewProps) {
  const [hoveredHour, setHoveredHour] = useState<number | null>(null);

  const isSingleUser = selectedUserID !== '';
  const { summary } = report;
  const isEmpty = summary.total_events === 0;
  const pwaPct =
    summary.total_events > 0 ? Math.round((summary.pwa_events / summary.total_events) * 100) : 0;
  const mobilePct =
    summary.total_events > 0 ? Math.round((summary.mobile_events / summary.total_events) * 100) : 0;

  const avgEventsPerDay =
    range === '24h'
      ? null
      : Math.max(1, Math.round(summary.total_events / (range === '30d' ? 30 : 7)));
  const sessionsPerUser =
    !isSingleUser && summary.active_users > 0
      ? (summary.active_sessions / summary.active_users).toFixed(1)
      : null;

  // 合并服务端功能计数与前端完整字典，拆出已使用排行与 0 次未使用功能。
  const featureHits = new Map(report.features.map((item) => [item.event_name, item]));
  const usedFeatures: {
    readonly key: string;
    readonly label: string;
    readonly count: number;
    readonly users: number;
    readonly last: string;
  }[] = [];
  const unusedFeatures: { readonly key: string; readonly label: string }[] = [];

  for (const [key, label] of featureCatalog) {
    const hit = featureHits.get(key);
    if (hit && hit.events_count > 0) {
      usedFeatures.push({
        key,
        label,
        count: hit.events_count,
        users: hit.users_count,
        last: formatRelativeTime(hit.last_occurred_at),
      });
    } else {
      unusedFeatures.push({ key, label });
    }
  }
  usedFeatures.sort((a, b) => b.count - a.count);
  const maxFeatureCount = usedFeatures[0]?.count ?? 1;

  // 补齐 0..23 全部小时槽位并找出峰值小时。
  const hourHits = new Map(report.hourly.map((item) => [item.hour, item]));
  const hourlySlots = Array.from({ length: 24 }, (_, hour) => {
    const hit = hourHits.get(hour);
    return {
      hour,
      count: hit?.events_count ?? 0,
      users: hit?.users_count ?? 0,
    };
  });
  const maxHourCount = Math.max(0, ...hourlySlots.map((slot) => slot.count));
  const peakSlot =
    maxHourCount > 0 ? (hourlySlots.find((slot) => slot.count === maxHourCount) ?? null) : null;
  const activeHourSlot = hoveredHour !== null ? (hourlySlots[hoveredHour] ?? null) : null;

  const dailySeries = buildDailySeries(report, range);
  const maxDayCount = Math.max(1, ...dailySeries.map((item) => item.count));
  const denseDaily = dailySeries.length > 10;

  return (
    <div className="flex flex-col gap-3">
      {isEmpty ? (
        <div className="rounded-[10px] bg-surface-muted px-[14px] py-[11px] text-[12.5px] text-ink-secondary">
          {`当前时间范围（${rangeLabels[range]}）内尚无埋点记录，下方列出全部 ${featureCatalog.length} 个已接入埋点的功能。`}
        </div>
      ) : null}

      {/* 顶部 4 联概览卡片 */}
      <section
        className="grid grid-cols-4 gap-[10px] max-[700px]:grid-cols-2"
        aria-label="核心概览"
      >
        <div className={cardClass}>
          <div className="mb-[6px] text-[11.5px] font-semibold text-ink-muted">总操作次数</div>
          <div className="font-mono text-[22px] font-[650] leading-[1.2] tabular-nums text-ink">
            {formatNumber(summary.total_events)}
          </div>
          <div className="mt-[6px] text-[11.5px] leading-[1.4] text-ink-secondary">
            {isEmpty
              ? '暂无记录'
              : avgEventsPerDay !== null
                ? `日均 ${formatNumber(avgEventsPerDay)} 次`
                : '最近 24 小时'}
          </div>
        </div>

        <div className={cardClass}>
          <div className="mb-[6px] text-[11.5px] font-semibold text-ink-muted">活跃账号</div>
          <div className="font-mono text-[22px] font-[650] leading-[1.2] tabular-nums text-ink">
            {isSingleUser
              ? '单账号'
              : `${formatNumber(summary.active_users)} / ${formatNumber(summary.total_users)}`}
          </div>
          <div className="mt-[6px] truncate text-[11.5px] leading-[1.4] text-ink-secondary">
            {isSingleUser
              ? selectedUsername || '已筛选账号'
              : isEmpty
                ? '无活跃账号'
                : `${rangeLabels[range]}有使用`}
          </div>
        </div>

        <div className={cardClass}>
          <div className="mb-[6px] text-[11.5px] font-semibold text-ink-muted">活跃会话</div>
          <div className="font-mono text-[22px] font-[650] leading-[1.2] tabular-nums text-ink">
            {formatNumber(summary.active_sessions)}
          </div>
          <div className="mt-[6px] text-[11.5px] leading-[1.4] text-ink-secondary">
            {isEmpty
              ? '—'
              : sessionsPerUser
                ? `人均 ${sessionsPerUser} 次打开`
                : `${rangeLabels[range]}打开 ${formatNumber(summary.active_sessions)} 次`}
          </div>
        </div>

        <div className={cardClass}>
          <div className="mb-[6px] text-[11.5px] font-semibold text-ink-muted">访问入口</div>
          <div className="font-mono text-[22px] font-[650] leading-[1.2] tabular-nums text-ink">
            {`${pwaPct}% `}
            <span className="font-sans text-[13px] font-medium text-ink-muted">PWA</span>
          </div>
          <div
            className="mt-[9px] flex h-[6px] overflow-hidden rounded-full bg-chart-track"
            aria-hidden="true"
          >
            <div className="bg-chart-bar" style={{ width: `${pwaPct}%` }} />
            <div className="bg-chart-peak" style={{ width: `${isEmpty ? 0 : 100 - pwaPct}%` }} />
          </div>
          <div className="mt-[6px] text-[11.5px] leading-[1.4] text-ink-secondary">
            {isEmpty ? '暂无设备分布' : `移动端 ${mobilePct}% · 桌面 ${100 - mobilePct}%`}
          </div>
        </div>
      </section>

      {/* 功能使用排行 + 24 小时时段 & 每日趋势 */}
      <section className="grid grid-cols-[minmax(0,1.05fr)_minmax(0,1fr)] gap-3 max-[900px]:grid-cols-1">
        <div className={cardClass}>
          <div className={cardHeadClass}>
            <h2 className={cardTitleClass}>功能使用排行</h2>
            <span className={cardMetaClass}>
              {`已使用 ${usedFeatures.length} / ${featureCatalog.length} 项 · 未使用 ${unusedFeatures.length} 项`}
            </span>
          </div>

          {usedFeatures.length > 0 ? (
            <div className="flex flex-col gap-[9px]">
              {usedFeatures.map((item) => {
                const widthPct = Math.max(4, Math.round((item.count / maxFeatureCount) * 100));
                return (
                  <div
                    key={item.key}
                    className={`grid items-center gap-[10px] ${
                      isSingleUser
                        ? 'grid-cols-[96px_minmax(0,1fr)_44px_66px]'
                        : 'grid-cols-[96px_minmax(0,1fr)_44px_38px_66px]'
                    }`}
                  >
                    <span className="truncate text-[12.5px] font-[550] text-ink" title={item.label}>
                      {item.label}
                    </span>
                    <div className="h-[8px] overflow-hidden rounded-full bg-chart-track">
                      <div
                        className="h-full rounded-full bg-chart-bar"
                        style={{ width: `${widthPct}%` }}
                      />
                    </div>
                    <span className="text-right font-mono text-[12px] font-[650] tabular-nums whitespace-nowrap text-ink">
                      {formatNumber(item.count)}
                    </span>
                    {isSingleUser ? null : (
                      <span className="text-right text-[11.5px] tabular-nums whitespace-nowrap text-ink-muted">
                        {`${item.users}人`}
                      </span>
                    )}
                    <span className="text-right text-[11.5px] tabular-nums whitespace-nowrap text-ink-muted">
                      {item.last}
                    </span>
                  </div>
                );
              })}
            </div>
          ) : null}

          {unusedFeatures.length > 0 ? (
            <div
              className={
                usedFeatures.length > 0 ? 'mt-[14px] border-t border-dashed border-line pt-3' : ''
              }
            >
              <div className="mb-2 text-[11.5px] font-semibold text-ink-muted">
                {`近期未使用（${unusedFeatures.length} 项，均为 0 次）`}
              </div>
              <div className="flex flex-wrap gap-[6px]">
                {unusedFeatures.map((item) => (
                  <span
                    key={item.key}
                    className="inline-flex items-center rounded-[7px] bg-surface-muted px-[9px] py-1 text-[11.5px] text-ink-muted"
                  >
                    {item.label}
                  </span>
                ))}
              </div>
            </div>
          ) : null}
        </div>

        <div className="flex flex-col gap-3">
          {/* 24 小时活跃时段 */}
          <div className={cardClass}>
            <div className={cardHeadClass}>
              <h2 className={cardTitleClass}>24 小时活跃时段</h2>
              <span className={cardMetaClass}>{report.tz}</span>
            </div>
            <div className="grid h-[116px] grid-cols-24 items-end gap-[3px] border-b border-line-subtle px-[2px] pt-2">
              {hourlySlots.map((slot) => {
                const pct =
                  slot.count === 0 || maxHourCount === 0
                    ? 2
                    : Math.max(6, Math.round((slot.count / maxHourCount) * 100));
                const toneClass =
                  slot.count === 0
                    ? 'bg-chart-track'
                    : slot.count === maxHourCount
                      ? 'bg-chart-peak'
                      : pct >= 45
                        ? 'bg-chart-bar'
                        : 'bg-chart-bar-soft';
                const hh = String(slot.hour).padStart(2, '0');
                return (
                  <div
                    key={slot.hour}
                    className="flex h-full flex-col items-center justify-end"
                    title={`${hh}:00–${hh}:59 · ${slot.count} 次 · ${slot.users} 人`}
                    onMouseEnter={() => setHoveredHour(slot.hour)}
                    onMouseLeave={() => setHoveredHour(null)}
                  >
                    <div
                      className={`w-full min-h-[2px] rounded-t-[3px] transition-opacity duration-[120ms] ${toneClass}`}
                      style={{ height: `${pct}%` }}
                    />
                  </div>
                );
              })}
            </div>
            <div className="mt-[6px] flex justify-between font-mono text-[11px] tabular-nums text-ink-muted">
              <span>00</span>
              <span>06</span>
              <span>12</span>
              <span>18</span>
              <span>23</span>
            </div>
            <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-ink-muted">
              <span className="inline-flex items-center gap-[5px] font-[550] text-ink-secondary">
                {peakSlot ? (
                  <>
                    <span className="size-2 rounded-[2px] bg-chart-peak" aria-hidden="true" />
                    {`峰值 ${String(peakSlot.hour).padStart(2, '0')}:00–${String((peakSlot.hour + 1) % 24).padStart(2, '0')}:00（${formatNumber(peakSlot.count)} 次）`}
                  </>
                ) : (
                  '暂无活跃峰值'
                )}
              </span>
              <span className="tabular-nums">
                {activeHourSlot
                  ? `${String(activeHourSlot.hour).padStart(2, '0')}:00–${String(activeHourSlot.hour).padStart(2, '0')}:59 · ${formatNumber(activeHourSlot.count)} 次 · ${activeHourSlot.users} 人`
                  : '悬停柱条查看明细'}
              </span>
            </div>
          </div>

          {/* 每日操作趋势 */}
          <div className={cardClass}>
            <div className={cardHeadClass}>
              <h2 className={cardTitleClass}>每日操作趋势</h2>
              <span className={cardMetaClass}>{rangeLabels[range]}</span>
            </div>
            <div
              className={`grid h-[92px] auto-cols-fr grid-flow-col items-end border-b border-line-subtle px-1 pt-[10px] ${
                denseDaily ? 'gap-[3px]' : 'gap-2'
              }`}
            >
              {dailySeries.map((item) => {
                const heightPx =
                  item.count === 0 ? 3 : Math.max(8, Math.round((item.count / maxDayCount) * 64));
                return (
                  <div
                    key={item.day}
                    className="flex h-full flex-col items-center justify-end gap-1"
                    title={`${item.day} · ${item.count} 次 · ${item.users} 人`}
                  >
                    {!denseDaily ? (
                      <span className="font-mono text-[10.5px] tabular-nums text-ink-muted">
                        {item.count}
                      </span>
                    ) : null}
                    <div
                      className={`w-full rounded-t-[4px] ${
                        item.count === 0 ? 'bg-chart-track' : 'bg-chart-bar'
                      } ${denseDaily ? 'max-w-[14px]' : 'max-w-[34px]'}`}
                      style={{ height: `${heightPx}px` }}
                    />
                  </div>
                );
              })}
            </div>
            <div
              className={`mt-[6px] grid auto-cols-fr grid-flow-col text-center font-mono text-[11px] tabular-nums text-ink-muted ${
                denseDaily ? 'gap-[3px]' : 'gap-2'
              }`}
            >
              {dailySeries.map((item, index) => {
                const showLabel =
                  !denseDaily || index === 0 || index === dailySeries.length - 1 || index % 6 === 0;
                return (
                  <span key={item.day} className="truncate">
                    {showLabel ? item.label : ''}
                  </span>
                );
              })}
            </div>
          </div>
        </div>
      </section>

      {/* 账号活跃度表（全站视角展示） */}
      {!isSingleUser ? (
        <section className={cardClass} aria-label="账号活跃度">
          <div className={cardHeadClass}>
            <h2 className={cardTitleClass}>账号活跃度</h2>
            <span className={cardMetaClass}>点击账号行可下钻查看单人统计</span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-[12.5px]">
              <thead>
                <tr>
                  <th className="border-b border-line-subtle px-2 pb-2 text-left text-[11.5px] font-semibold text-ink-muted">
                    账号
                  </th>
                  <th className="border-b border-line-subtle px-2 pb-2 text-right text-[11.5px] font-semibold text-ink-muted">
                    操作次数
                  </th>
                  <th className="border-b border-line-subtle px-2 pb-2 text-right text-[11.5px] font-semibold text-ink-muted">
                    活跃天数
                  </th>
                  <th className="border-b border-line-subtle pr-2 pb-2 pl-5 text-left text-[11.5px] font-semibold text-ink-muted">
                    最常用功能
                  </th>
                  <th className="border-b border-line-subtle px-2 pb-2 text-right text-[11.5px] font-semibold text-ink-muted">
                    最近活跃
                  </th>
                </tr>
              </thead>
              <tbody>
                {report.users.length > 0 ? (
                  report.users.map((user) => (
                    <tr
                      key={user.user_id}
                      className="cursor-pointer transition-colors duration-[120ms] hover:bg-code-surface [&:last-child>td]:border-b-0"
                      onClick={() => onSelectUser(user.user_id)}
                    >
                      <td className="border-b border-line-subtle px-2 py-[9px] font-semibold text-ink">
                        {user.username}
                      </td>
                      <td className="border-b border-line-subtle px-2 py-[9px] text-right font-mono tabular-nums text-ink-secondary">
                        {formatNumber(user.events_count)}
                      </td>
                      <td className="border-b border-line-subtle px-2 py-[9px] text-right tabular-nums text-ink-secondary">
                        {`${user.active_days} 天`}
                      </td>
                      <td className="border-b border-line-subtle pr-2 py-[9px] pl-5 text-ink-secondary">
                        <span className="inline-block rounded-full bg-surface-muted px-2 py-[2px] text-[11.5px] text-ink-secondary">
                          {formatFeatureLabel(user.top_event_name)}
                        </span>
                      </td>
                      <td className="border-b border-line-subtle px-2 py-[9px] text-right tabular-nums text-ink-secondary">
                        {formatRelativeTime(user.last_occurred_at)}
                      </td>
                    </tr>
                  ))
                ) : (
                  <tr>
                    <td colSpan={5} className="py-[18px] text-center text-ink-muted">
                      暂无账号活跃记录
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}
    </div>
  );
}
