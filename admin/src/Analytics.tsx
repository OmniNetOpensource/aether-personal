// 本文件实现管理看板「使用统计」视图：按 Neutral Zinc 令牌展示核心活跃概览、模型与费用汇总、模型分布、功能排行、可切换每日趋势、24 小时时段与全站账号活跃度及消耗。

import { useState } from 'react';
import {
  formatCompact,
  formatMoney,
  formatNumber,
  formatRelativeTime,
  shortModel,
  type AnalyticsReport,
} from './api.js';
import type { AnalyticsRange } from './state.js';

// featureCatalog 登记前端全部 17 个埋点功能的中英文映射，用于渲染排行并补全 0 次使用的功能。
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

type DailyTrendMetric = 'events' | 'tokens' | 'cost';

const dailyMetricOptions: readonly { readonly value: DailyTrendMetric; readonly label: string }[] =
  [
    { value: 'events', label: '操作' },
    { value: 'tokens', label: 'Token' },
    { value: 'cost', label: '费用' },
  ];

// formatFeatureLabel 将埋点事件名转为中文功能名，未知键回退原名。
function formatFeatureLabel(eventName: string): string {
  return featureLabels.get(eventName) ?? eventName;
}

// formatShortMoney 为每日趋势柱顶格式化紧凑美元标签，避免细柱上方溢出。
function formatShortMoney(amount: number): string {
  if (amount <= 0) return '$0';
  if (amount < 0.01) return `$${amount.toFixed(3)}`;
  if (amount < 10) return `$${amount.toFixed(2)}`;
  return `$${amount.toFixed(1)}`;
}

// formatCachePct 计算汇总或单模型的 Prompt Cache 命中率百分比，无缓存统计基数时返回 null。
function formatCachePct(cached: number, measuredInput: number): string | null {
  if (measuredInput <= 0) return null;
  return `${Math.round((cached / measuredInput) * 100)}%`;
}

// buildDailySeries 合并窗口内每日埋点与模型消耗，补全连续本地日期序列（YYYY-MM-DD）以便趋势图切换指标时日期对齐。
function buildDailySeries(
  report: AnalyticsReport,
  range: AnalyticsRange,
): readonly {
  readonly day: string;
  readonly label: string;
  readonly events: number;
  readonly users: number;
  readonly steps: number;
  readonly inputTokens: number;
  readonly outputTokens: number;
  readonly totalTokens: number;
  readonly costValue: number;
  readonly costRaw: string | null;
  readonly costSteps: number;
}[] {
  const eventsByDay = new Map(report.daily.map((item) => [item.day, item]));
  const usageByDay = new Map(report.usage_daily.map((item) => [item.day, item]));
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
  for (const key of eventsByDay.keys()) {
    if (!days.includes(key)) days.push(key);
  }
  for (const key of usageByDay.keys()) {
    if (!days.includes(key)) days.push(key);
  }
  days.sort();

  return days.map((day) => {
    const eventHit = eventsByDay.get(day);
    const usageHit = usageByDay.get(day);
    const inputTokens = usageHit?.input_tokens ?? 0;
    const outputTokens = usageHit?.output_tokens ?? 0;
    const costRaw = usageHit?.cost ?? null;
    const parsedCost = costRaw != null ? Number(costRaw) : 0;
    return {
      day,
      label: day.slice(5).replace('-', '/'),
      events: eventHit?.events_count ?? 0,
      users: eventHit?.users_count ?? 0,
      steps: usageHit?.steps_count ?? 0,
      inputTokens,
      outputTokens,
      totalTokens: inputTokens + outputTokens,
      costValue: Number.isFinite(parsedCost) ? parsedCost : 0,
      costRaw,
      costSteps: usageHit?.cost_steps ?? 0,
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

const kpiCardClass =
  'rounded-[14px] border border-card-border bg-surface px-4 py-[15px] shadow-card';
const panelClass = 'rounded-[16px] border border-card-border bg-surface p-[18px] shadow-card';
const sectionLabelClass = 'px-[2px] text-[12px] font-medium text-ink-muted';
const kpiLabelClass = 'mb-2 text-[12px] font-medium text-ink-muted';
const kpiValueClass =
  'font-mono text-[22px] font-semibold leading-[1.2] tracking-[-0.02em] tabular-nums text-ink';
const kpiSubClass = 'mt-2 text-[11.5px] leading-[1.4] text-ink-muted';
const cardHeadClass = 'mb-3.5 flex flex-wrap items-center justify-between gap-[6px]';
const cardTitleClass = 'm-0 text-[13.5px] font-semibold tracking-[-0.01em] text-ink';
const cardMetaClass = 'text-[11.5px] tabular-nums text-ink-muted';

// AnalyticsPage 渲染「使用统计」全页：产品活跃 KPI、模型与费用 KPI、模型分布、功能排行、每日趋势（操作/Token/费用）、24 小时分布与全站账号表。
export function AnalyticsPage({
  report,
  range,
  selectedUserID,
  selectedUsername,
  onSelectUser,
}: AnalyticsViewProps) {
  const [hoveredHour, setHoveredHour] = useState<number | null>(null);
  const [dailyMetric, setDailyMetric] = useState<DailyTrendMetric>('tokens');

  const isSingleUser = selectedUserID !== '';
  const { summary, usage } = report;
  const isEventsEmpty = summary.total_events === 0;
  const isUsageEmpty = usage.steps_count === 0;
  const totalTokens = usage.input_tokens + usage.output_tokens;
  const cacheHitPct = formatCachePct(usage.cached_input_tokens, usage.cached_measured_input_tokens);
  const unbilledSteps = Math.max(0, usage.steps_count - usage.cost_steps);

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

  // 模型分布行条形比例按总 Token（无 Token 时回退步数）归一化。
  const maxModelVolume = Math.max(
    1,
    ...report.usage_models.map(
      (item) => item.input_tokens + item.output_tokens || item.steps_count,
    ),
  );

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
  const dailyValues = dailySeries.map((item) =>
    dailyMetric === 'events'
      ? item.events
      : dailyMetric === 'tokens'
        ? item.totalTokens
        : item.costValue,
  );
  const maxDailyValue = Math.max(0, ...dailyValues);
  const denseDaily = dailySeries.length > 10;

  return (
    <div className="flex flex-col gap-3.5">
      {isEventsEmpty ? (
        <div className="rounded-[10px] border border-card-border bg-surface-muted px-[14px] py-[11px] text-[12.5px] text-ink-secondary">
          {isUsageEmpty
            ? `当前时间范围（${rangeLabels[range]}）内尚无埋点与模型调用记录，下方列出全部 ${featureCatalog.length} 个已接入埋点的功能。`
            : `当前时间范围（${rangeLabels[range]}）内尚无前端交互埋点记录，下方仍完整展示模型用量与费用。`}
        </div>
      ) : null}

      {/* 顶部 4 联产品活跃概览卡片 */}
      <div className={`-mb-1.5 ${sectionLabelClass}`}>{`产品活跃概览 · ${rangeLabels[range]}`}</div>
      <section className="grid grid-cols-4 gap-3 max-[700px]:grid-cols-2" aria-label="产品活跃概览">
        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>总操作次数</div>
          <div className={kpiValueClass}>{formatNumber(summary.total_events)}</div>
          <div className={kpiSubClass}>
            {isEventsEmpty
              ? '暂无记录'
              : avgEventsPerDay !== null
                ? `日均 ${formatNumber(avgEventsPerDay)} 次`
                : '最近 24 小时'}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>活跃账号</div>
          <div className={kpiValueClass}>
            {isSingleUser ? (
              '单账号'
            ) : (
              <>
                {formatNumber(summary.active_users)}
                <span className="font-sans text-[14px] font-normal text-ink-muted">
                  {` / ${formatNumber(summary.total_users)}`}
                </span>
              </>
            )}
          </div>
          <div className={`truncate ${kpiSubClass}`}>
            {isSingleUser
              ? selectedUsername || '已筛选账号'
              : isEventsEmpty
                ? '无活跃账号'
                : `${rangeLabels[range]}有使用`}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>活跃会话</div>
          <div className={kpiValueClass}>{formatNumber(summary.active_sessions)}</div>
          <div className={kpiSubClass}>
            {isEventsEmpty
              ? '—'
              : sessionsPerUser
                ? `人均 ${sessionsPerUser} 次打开`
                : `${rangeLabels[range]}打开 ${formatNumber(summary.active_sessions)} 次`}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>访问入口</div>
          <div className={kpiValueClass}>
            {`${pwaPct}% `}
            <span className="font-sans text-[12.5px] font-medium text-ink-muted">PWA</span>
          </div>
          <div
            className="mt-2.5 flex h-[5px] overflow-hidden rounded-full bg-chart-track"
            aria-hidden="true"
          >
            <div className="bg-chart-bar" style={{ width: `${pwaPct}%` }} />
            <div
              className="bg-chart-peak"
              style={{ width: `${isEventsEmpty ? 0 : 100 - pwaPct}%` }}
            />
          </div>
          <div className={kpiSubClass}>
            {isEventsEmpty ? '暂无设备分布' : `移动 ${mobilePct}% · 桌面 ${100 - mobilePct}%`}
          </div>
        </div>
      </section>

      {/* 模型与费用 4 联概览卡片 */}
      <div className={`-mb-1.5 mt-0.5 ${sectionLabelClass}`}>模型与费用</div>
      <section
        className="grid grid-cols-4 gap-3 max-[700px]:grid-cols-2"
        aria-label="模型与费用概览"
      >
        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>模型费用</div>
          <div
            className={kpiValueClass}
            title={usage.cost != null ? formatMoney(usage.cost) : undefined}
          >
            {usage.cost != null ? formatMoney(usage.cost, true) : '—'}
          </div>
          <div className={`truncate ${kpiSubClass}`}>
            {isUsageEmpty ? (
              '暂无调用记录'
            ) : usage.cost_steps === 0 ? (
              '暂无计费数据'
            ) : unbilledSteps > 0 ? (
              <>
                {'已计费 '}
                <span className="font-medium text-warning tabular-nums">
                  {`${formatNumber(usage.cost_steps)} / ${formatNumber(usage.steps_count)} 步`}
                </span>
              </>
            ) : (
              `覆盖全部 ${formatNumber(usage.steps_count)} 步`
            )}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>总 Token</div>
          <div
            className={kpiValueClass}
            title={
              isUsageEmpty
                ? undefined
                : `总计 ${formatNumber(totalTokens)}（输入 ${formatNumber(usage.input_tokens)} · 输出 ${formatNumber(usage.output_tokens)}）`
            }
          >
            {isUsageEmpty ? '0' : formatCompact(totalTokens)}
          </div>
          <div className={`truncate tabular-nums ${kpiSubClass}`}>
            {isUsageEmpty
              ? '—'
              : `输入 ${formatCompact(usage.input_tokens)} · 输出 ${formatCompact(usage.output_tokens)}`}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>缓存命中</div>
          <div className={kpiValueClass}>{cacheHitPct ?? '—'}</div>
          <div
            className={`truncate tabular-nums ${kpiSubClass}`}
            title={
              cacheHitPct
                ? `命中 ${formatNumber(usage.cached_input_tokens)} / 统计输入 ${formatNumber(usage.cached_measured_input_tokens)}（覆盖 ${formatNumber(usage.cached_steps)} 步）`
                : undefined
            }
          >
            {cacheHitPct ? (
              <>
                {'命中 '}
                <span className="font-medium text-ink">
                  {formatCompact(usage.cached_input_tokens)}
                </span>
                {` / 统计 ${formatCompact(usage.cached_measured_input_tokens)}`}
              </>
            ) : (
              '暂无缓存统计'
            )}
          </div>
        </div>

        <div className={kpiCardClass}>
          <div className={kpiLabelClass}>调用步数</div>
          <div className={kpiValueClass}>{formatNumber(usage.steps_count)}</div>
          <div className={`truncate tabular-nums ${kpiSubClass}`}>
            {isUsageEmpty ? (
              '暂无调用'
            ) : (
              <>
                {`压缩 ${formatNumber(usage.compact_steps)} · `}
                <span className={usage.failed_steps > 0 ? 'font-medium text-error' : undefined}>
                  {`失败 ${formatNumber(usage.failed_steps)}`}
                </span>
              </>
            )}
          </div>
        </div>
      </section>

      {/* 按模型分布表 */}
      <section className={panelClass} aria-label="模型分布">
        <div className={cardHeadClass}>
          <h2 className={cardTitleClass}>模型分布</h2>
          <span className={cardMetaClass}>
            {report.usage_models.length > 0
              ? `共 ${report.usage_models.length} 个模型 · ${formatNumber(usage.steps_count)} 步`
              : rangeLabels[range]}
          </span>
        </div>

        {report.usage_models.length > 0 ? (
          <>
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-[12.5px]">
                <thead>
                  <tr className="bg-surface-muted/70">
                    <th className="rounded-l-[8px] px-2.5 py-2 text-left text-[11.5px] font-medium text-ink-muted">
                      模型
                    </th>
                    <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                      步数
                    </th>
                    <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                      输入（缓存率）
                    </th>
                    <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                      输出
                    </th>
                    <th className="rounded-r-[8px] px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                      费用
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {report.usage_models.map((item, modelIndex) => {
                    const isPrimary = modelIndex === 0;
                    const volume = item.input_tokens + item.output_tokens || item.steps_count;
                    const barPct = Math.max(4, Math.round((volume / maxModelVolume) * 100));
                    const modelCachePct = formatCachePct(
                      item.cached_input_tokens,
                      item.cached_measured_input_tokens,
                    );
                    const inputTitle =
                      modelCachePct != null
                        ? `输入 ${formatNumber(item.input_tokens)}（缓存命中 ${formatNumber(item.cached_input_tokens)} / 统计 ${formatNumber(item.cached_measured_input_tokens)}）`
                        : `输入 ${formatNumber(item.input_tokens)}`;
                    const costTitle =
                      item.cost != null
                        ? item.cost_steps < item.steps_count
                          ? `${formatMoney(item.cost)}（已计费 ${formatNumber(item.cost_steps)} / ${formatNumber(item.steps_count)} 步）`
                          : formatMoney(item.cost)
                        : '暂无计费数据';
                    return (
                      <tr key={item.model} className="[&:last-child>td]:border-b-0">
                        <td className="border-b border-line-subtle px-2.5 py-[11px]">
                          <div className="flex min-w-[140px] flex-col gap-[6px]">
                            <span
                              className="truncate font-mono text-[12px] font-medium text-ink"
                              title={item.model}
                            >
                              {shortModel(item.model)}
                            </span>
                            <div
                              className="h-[4px] w-[112px] overflow-hidden rounded-full bg-chart-track"
                              aria-hidden="true"
                            >
                              <div
                                className={`h-full rounded-full ${isPrimary ? 'bg-chart-peak' : 'bg-chart-bar'}`}
                                style={{ width: `${barPct}%` }}
                              />
                            </div>
                          </div>
                        </td>
                        <td
                          className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary"
                          title={
                            item.failed_steps > 0
                              ? `共 ${formatNumber(item.steps_count)} 步，其中失败 ${formatNumber(item.failed_steps)} 步`
                              : undefined
                          }
                        >
                          {formatNumber(item.steps_count)}
                          {item.failed_steps > 0 ? (
                            <span className="ml-1 text-[11px] text-error">
                              {`(${item.failed_steps} 失败)`}
                            </span>
                          ) : null}
                        </td>
                        <td
                          className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary"
                          title={inputTitle}
                        >
                          {formatCompact(item.input_tokens)}
                          {modelCachePct ? (
                            <span
                              className={`ml-1.5 inline-flex items-center rounded-full px-1.5 py-[1px] font-sans text-[10.5px] font-medium ${
                                isPrimary
                                  ? 'bg-gold-soft text-gold-fg'
                                  : 'bg-surface-muted text-ink-secondary'
                              }`}
                            >
                              {modelCachePct}
                            </span>
                          ) : null}
                        </td>
                        <td
                          className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary"
                          title={`输出 ${formatNumber(item.output_tokens)}`}
                        >
                          {formatCompact(item.output_tokens)}
                        </td>
                        <td
                          className={`border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap ${
                            item.cost != null ? 'font-semibold text-ink' : 'text-ink-muted'
                          }`}
                          title={costTitle}
                        >
                          {item.cost != null ? formatMoney(item.cost, true) : '—'}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {unbilledSteps > 0 ? (
              <div className="mt-2.5 border-t border-dashed border-line pt-2.5 text-[11.5px] text-ink-muted">
                {`其中 ${formatNumber(unbilledSteps)} 步无报价记录（如订阅调用或失败步骤），未计入费用合计。`}
              </div>
            ) : null}
          </>
        ) : (
          <div className="py-5 text-center text-[12.5px] text-ink-muted">
            当前时间范围内暂无模型调用记录
          </div>
        )}
      </section>

      {/* 功能使用排行 + 每日趋势 & 24 小时活跃时段 */}
      <section className="grid grid-cols-[minmax(0,1.05fr)_minmax(0,1fr)] gap-3.5 max-[900px]:grid-cols-1">
        <div className={panelClass}>
          <div className={cardHeadClass}>
            <h2 className={cardTitleClass}>功能使用排行</h2>
            <span className={cardMetaClass}>
              {`已使用 ${usedFeatures.length} / ${featureCatalog.length} 项 · 未使用 ${unusedFeatures.length} 项`}
            </span>
          </div>

          {usedFeatures.length > 0 ? (
            <div className="flex flex-col gap-2.5">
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
                    <span
                      className="truncate text-[12.5px] font-medium text-ink"
                      title={item.label}
                    >
                      {item.label}
                    </span>
                    <div className="h-[6px] overflow-hidden rounded-full bg-chart-track">
                      <div
                        className="h-full rounded-full bg-chart-bar"
                        style={{ width: `${widthPct}%` }}
                      />
                    </div>
                    <span className="text-right font-mono text-[12px] font-semibold tabular-nums whitespace-nowrap text-ink">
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
                usedFeatures.length > 0 ? 'mt-4 border-t border-dashed border-line pt-3.5' : ''
              }
            >
              <div className="mb-2 text-[11.5px] font-medium text-ink-muted">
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

        <div className="flex flex-col gap-3.5">
          {/* 每日趋势（支持操作 / Token / 费用切换） */}
          <div className={panelClass}>
            <div className={cardHeadClass}>
              <h2 className={cardTitleClass}>每日趋势</h2>
              <div
                className="inline-flex items-center gap-[2px] rounded-[9px] border border-card-border bg-tab-track p-[2px]"
                role="group"
                aria-label="每日趋势指标"
              >
                {dailyMetricOptions.map((option) => {
                  const pressed = dailyMetric === option.value;
                  return (
                    <button
                      key={option.value}
                      type="button"
                      aria-pressed={pressed}
                      className={`rounded-[7px] px-2.5 py-[3px] text-[11.5px] font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[120ms] motion-reduce:transition-none ${
                        pressed
                          ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                          : 'bg-transparent text-ink-muted hover:text-ink'
                      }`}
                      onClick={() => setDailyMetric(option.value)}
                    >
                      {option.label}
                    </button>
                  );
                })}
              </div>
            </div>
            <div
              className={`grid auto-cols-fr grid-flow-col items-end px-1 pt-2 ${
                denseDaily ? 'h-[112px] gap-[3px] border-b border-line-subtle' : 'h-[132px] gap-2.5'
              }`}
            >
              {dailySeries.map((item, index) => {
                const value = dailyValues[index] ?? 0;
                const fillPct =
                  value <= 0 || maxDailyValue <= 0
                    ? 0
                    : Math.max(10, Math.round((value / maxDailyValue) * 100));
                const denseHeightPx =
                  value <= 0 || maxDailyValue <= 0
                    ? 3
                    : Math.max(8, Math.round((value / maxDailyValue) * 86));
                const isPeak = value > 0 && value === maxDailyValue;
                const barLabel =
                  dailyMetric === 'events'
                    ? String(item.events)
                    : dailyMetric === 'tokens'
                      ? item.totalTokens > 0
                        ? formatCompact(item.totalTokens)
                        : '0'
                      : item.costRaw != null
                        ? formatShortMoney(item.costValue)
                        : '—';
                const tooltip =
                  dailyMetric === 'events'
                    ? `${item.day} · ${formatNumber(item.events)} 次操作 · ${item.users} 人`
                    : dailyMetric === 'tokens'
                      ? `${item.day} · 总计 ${formatNumber(item.totalTokens)} Token（输入 ${formatNumber(item.inputTokens)} · 输出 ${formatNumber(item.outputTokens)}）· ${formatNumber(item.steps)} 步`
                      : item.costRaw != null
                        ? `${item.day} · ${formatMoney(item.costRaw)}（已计费 ${formatNumber(item.costSteps)} / ${formatNumber(item.steps)} 步）`
                        : `${item.day} · 无计费数据（${formatNumber(item.steps)} 步）`;
                return (
                  <div
                    key={item.day}
                    className="flex h-full flex-col items-center justify-end gap-1.5"
                    title={tooltip}
                  >
                    {!denseDaily ? (
                      <>
                        <span className="font-mono text-[10.5px] tabular-nums whitespace-nowrap text-ink-muted">
                          {barLabel}
                        </span>
                        <div className="flex w-full max-w-[28px] flex-1 items-end overflow-hidden rounded-[7px] bg-chart-track">
                          {fillPct > 0 ? (
                            <div
                              className={`w-full rounded-[6px] transition-[height] duration-[180ms] motion-reduce:transition-none ${
                                isPeak ? 'bg-chart-peak' : 'bg-chart-bar'
                              }`}
                              style={{ height: `${fillPct}%` }}
                            />
                          ) : null}
                        </div>
                      </>
                    ) : (
                      <div
                        className={`w-full max-w-[14px] rounded-t-[4px] ${
                          value <= 0 ? 'bg-chart-track' : isPeak ? 'bg-chart-peak' : 'bg-chart-bar'
                        }`}
                        style={{ height: `${denseHeightPx}px` }}
                      />
                    )}
                  </div>
                );
              })}
            </div>
            <div
              className={`mt-2 grid auto-cols-fr grid-flow-col text-center font-mono text-[11px] tabular-nums text-ink-muted ${
                denseDaily ? 'gap-[3px]' : 'gap-2.5'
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

          {/* 24 小时活跃时段 */}
          <div className={panelClass}>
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
            <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-ink-muted">
              <span className="inline-flex items-center gap-[5px] font-medium text-ink-secondary">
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
        </div>
      </section>

      {/* 全站视角：账号活跃度与模型消耗表 */}
      {!isSingleUser ? (
        <section className={panelClass} aria-label="账号活跃度与消耗">
          <div className={cardHeadClass}>
            <h2 className={cardTitleClass}>账号活跃度与消耗</h2>
            <span className={cardMetaClass}>点击账号行可下钻查看单人统计</span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-[12.5px]">
              <thead>
                <tr className="bg-surface-muted/70">
                  <th className="rounded-l-[8px] px-2.5 py-2 text-left text-[11.5px] font-medium text-ink-muted">
                    账号
                  </th>
                  <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    操作
                  </th>
                  <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    活跃
                  </th>
                  <th className="pr-2.5 py-2 pl-4 text-left text-[11.5px] font-medium text-ink-muted">
                    最常用功能
                  </th>
                  <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    步数
                  </th>
                  <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    Token
                  </th>
                  <th className="px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    费用
                  </th>
                  <th className="rounded-r-[8px] px-2.5 py-2 text-right text-[11.5px] font-medium text-ink-muted">
                    最近活跃
                  </th>
                </tr>
              </thead>
              <tbody>
                {report.users.length > 0 ? (
                  report.users.map((user) => {
                    const userTokens = user.input_tokens + user.output_tokens;
                    const tokenTitle =
                      user.steps_count > 0
                        ? `输入 ${formatNumber(user.input_tokens)}（缓存 ${formatNumber(user.cached_input_tokens)}）· 输出 ${formatNumber(user.output_tokens)}`
                        : undefined;
                    const costTitle =
                      user.cost != null
                        ? user.cost_steps < user.steps_count
                          ? `${formatMoney(user.cost)}（已计费 ${formatNumber(user.cost_steps)} / ${formatNumber(user.steps_count)} 步）`
                          : formatMoney(user.cost)
                        : user.steps_count > 0
                          ? '暂无计费数据'
                          : undefined;
                    return (
                      <tr
                        key={user.user_id}
                        className="cursor-pointer transition-colors duration-[120ms] hover:bg-code-surface [&:last-child>td]:border-b-0"
                        onClick={() => onSelectUser(user.user_id)}
                      >
                        <td className="border-b border-line-subtle px-2.5 py-[11px] font-medium whitespace-nowrap text-ink">
                          {user.username}
                        </td>
                        <td className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary">
                          {formatNumber(user.events_count)}
                        </td>
                        <td className="border-b border-line-subtle px-2.5 py-[11px] text-right tabular-nums whitespace-nowrap text-ink-secondary">
                          {`${user.active_days} 天`}
                        </td>
                        <td className="border-b border-line-subtle pr-2.5 py-[11px] pl-4 whitespace-nowrap text-ink-secondary">
                          {user.top_event_name ? (
                            <span className="inline-block rounded-full bg-surface-muted px-2 py-[2px] text-[11.5px] text-ink-secondary">
                              {formatFeatureLabel(user.top_event_name)}
                            </span>
                          ) : (
                            <span className="text-ink-muted">—</span>
                          )}
                        </td>
                        <td className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary">
                          {formatNumber(user.steps_count)}
                        </td>
                        <td
                          className="border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap text-ink-secondary"
                          title={tokenTitle}
                        >
                          {user.steps_count > 0 ? formatCompact(userTokens) : '—'}
                        </td>
                        <td
                          className={`border-b border-line-subtle px-2.5 py-[11px] text-right font-mono tabular-nums whitespace-nowrap ${
                            user.cost != null ? 'font-semibold text-ink' : 'text-ink-muted'
                          }`}
                          title={costTitle}
                        >
                          {user.cost != null ? formatMoney(user.cost, true) : '—'}
                        </td>
                        <td className="border-b border-line-subtle px-2.5 py-[11px] text-right tabular-nums whitespace-nowrap text-ink-muted">
                          {formatRelativeTime(user.last_occurred_at)}
                        </td>
                      </tr>
                    );
                  })
                ) : (
                  <tr>
                    <td colSpan={8} className="py-[18px] text-center text-ink-muted">
                      暂无账号活跃与消耗记录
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
