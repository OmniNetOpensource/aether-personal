// 本文件实现管理看板「Collector」只读观测视图：展示待处理队列与 24 小时吞吐概览、采集令牌活跃度、多条件筛选事件流及单条事件的决策模型审计详情。

import { useEffect, useMemo, useState } from 'react';
import {
  formatNumber,
  formatRelativeTime,
  formatTime,
  type AdminCollectorReport,
  type CollectorEvent,
} from './api.js';
import type { CollectorStatusFilter } from './state.js';
import { CopyButton, Empty } from './ui.js';

const categoryLabels: Readonly<Record<string, string>> = {
  direct_request: '直接请求 / 催促',
  deadline_or_schedule: '日程 / 截止时间',
  watched_topic: '关注话题',
  system_alert: '系统 / 告警',
  routine: '日常 / 普通消息',
};

const deliveryReasonLabels: Readonly<Record<string, string>> = {
  urgent: '紧急唤醒',
  max_wait: '达到最长等待上限',
  max_runes: '达到累计字数上限',
  max_count: '达到累计条数上限',
};

const decisionLabels: Readonly<Record<string, string>> = {
  wake: '立即唤醒',
  defer: '暂缓累积',
  fallback: '降级兜底',
};

// formatCategoryLabel 将决策分类键映射为中文标签，未知类别保留原值。
function formatCategoryLabel(category: string | null): string {
  if (!category) return '未分类';
  return categoryLabels[category] ?? category;
}

// formatDeliveryReason 将投递原因映射为易读中文说明。
function formatDeliveryReason(reason: string | null): string {
  if (!reason) return '已投递';
  return deliveryReasonLabels[reason] ?? reason;
}

// formatWaitHours 将秒数上限格式化为紧凑小时文本（如 4h）。
function formatWaitHours(seconds: number): string {
  const hours = seconds / 3600;
  return Number.isInteger(hours) ? `${hours}h` : `${hours.toFixed(1)}h`;
}

// formatProbability 将 0~1 的概率或置信度格式化为整数百分比文本。
function formatProbability(value: number | null): string {
  if (value == null) return '—';
  return `${Math.round(value * 100)}%`;
}

// eventStateBadge 根据采集事件的队列与决策状态返回紧凑的文案和语义样式。
function eventStateBadge(event: CollectorEvent): {
  readonly label: string;
  readonly className: string;
} {
  if (event.status === 'delivered') {
    if (event.delivery_reason === 'urgent') {
      return {
        label: '紧急唤醒',
        className: 'bg-gold-soft text-gold-fg',
      };
    }
    return {
      label: '已投递',
      className: 'bg-surface-muted text-ink-secondary',
    };
  }
  if (event.triaged_at == null) {
    if (event.triage_attempts > 0) {
      return {
        label: `重试中 (${event.triage_attempts})`,
        className: 'bg-error-soft text-error',
      };
    }
    return {
      label: '待决策',
      className: 'bg-gold-soft text-gold-fg',
    };
  }
  if (event.triage_decision === 'fallback') {
    return {
      label: '已降级',
      className: 'bg-error-soft text-error',
    };
  }
  return {
    label: '已暂缓',
    className: 'border border-card-border bg-surface text-ink-secondary',
  };
}

// eventPrimaryTitle 优先取频道名，其次应用名与来源名，保证每条事件都有清晰的标题。
function eventPrimaryTitle(event: CollectorEvent): string {
  return event.channel || event.app || event.source;
}

// CollectorPage 渲染「Collector」只读观测面板：顶部 4 格概览卡 + 采集令牌活跃条 + 左右双栏事件明细工作区。
export function CollectorPage({
  report,
  selectedUserID,
  statusFilter,
  sourceFilter,
  searchQuery,
  selectedEventID,
  onChangeStatus,
  onChangeSource,
  onChangeQuery,
  onSelectEvent,
  onLoadEarlier,
  notify,
}: {
  report: AdminCollectorReport;
  selectedUserID: string;
  statusFilter: CollectorStatusFilter;
  sourceFilter: string;
  searchQuery: string;
  selectedEventID: string;
  onChangeStatus: (status: CollectorStatusFilter) => void;
  onChangeSource: (source: string) => void;
  onChangeQuery: (query: string) => void;
  onSelectEvent: (id: string) => void;
  onLoadEarlier: (button: HTMLButtonElement) => void;
  notify: (message: string) => void;
}) {
  const [draftQuery, setDraftQuery] = useState(searchQuery);
  const [mobileShowDetail, setMobileShowDetail] = useState(false);

  // 输入停顿 300ms 后自动提交关键词筛选，减少逐字查询开销。
  useEffect(() => {
    if (draftQuery === searchQuery) return;
    const timer = setTimeout(() => {
      onChangeQuery(draftQuery);
    }, 300);
    return () => clearTimeout(timer);
  }, [draftQuery, searchQuery, onChangeQuery]);

  const { policy, summary, sources, tokens, items, next_cursor: nextCursor } = report;
  const showUserBadge = selectedUserID === '';

  const activeEvent = useMemo(
    () => items.find((item) => item.id === selectedEventID) ?? items[0] ?? null,
    [items, selectedEventID],
  );

  const latestTokenUsedAt = useMemo(() => {
    let latest: string | null = null;
    for (const token of tokens) {
      if (!token.last_used_at) continue;
      if (!latest || token.last_used_at > latest) {
        latest = token.last_used_at;
      }
    }
    return latest;
  }, [tokens]);

  const metadataText = useMemo(() => {
    if (!activeEvent) return '';
    const keys = Object.keys(activeEvent.metadata);
    if (keys.length === 0) return '';
    return JSON.stringify(activeEvent.metadata, null, 2);
  }, [activeEvent]);

  const statusTabs: readonly { readonly id: CollectorStatusFilter; readonly label: string }[] = [
    { id: 'all', label: '全部' },
    { id: 'untriaged', label: `待决策 ${formatNumber(summary.untriaged_count)}` },
    { id: 'deferred', label: `已暂缓 ${formatNumber(summary.deferred_count)}` },
    { id: 'delivered', label: '已投递' },
  ];

  function handlePickEvent(id: string) {
    onSelectEvent(id);
    setMobileShowDetail(true);
  }

  const thresholdPct = Math.round(policy.triage_threshold * 100);

  return (
    <div className="space-y-3">
      {/* 顶部 4 格核心状态概览卡 */}
      <section className="grid grid-cols-4 gap-2.5 max-[860px]:grid-cols-2">
        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">待处理队列</div>
          <div
            className={`mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] tabular-nums ${
              summary.retrying_count > 0
                ? 'text-error'
                : summary.pending_count > 0
                  ? 'text-gold-fg'
                  : 'text-ink'
            }`}
          >
            {formatNumber(summary.pending_count)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {summary.pending_count > 0
              ? `未决策 ${formatNumber(summary.untriaged_count)} · 已暂缓 ${formatNumber(summary.deferred_count)} · ${formatNumber(summary.pending_runes)} 字${
                  summary.retrying_count > 0
                    ? ` · 重试 ${formatNumber(summary.retrying_count)}`
                    : ''
                }`
              : '当前队列已清空'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">近 24 小时采集</div>
          <div className="mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(summary.events_24h)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`已投递 ${formatNumber(summary.delivered_24h)} · 紧急唤醒 ${formatNumber(summary.urgent_24h)}${
              summary.fallback_24h > 0 ? ` · 降级 ${formatNumber(summary.fallback_24h)}` : ''
            }`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">采集令牌</div>
          <div className="mt-1 font-mono text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(tokens.length)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {latestTokenUsedAt
              ? `最近上报 ${formatRelativeTime(latestTokenUsedAt)}`
              : tokens.length > 0
                ? '尚未收到采集上报'
                : '暂未配置采集令牌'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">决策模型</div>
          <div
            className="mt-1.5 truncate font-mono text-[14.5px] font-semibold tracking-[-0.01em] text-ink"
            title={policy.decision_model}
          >
            {policy.decision_model}
          </div>
          <div className="mt-1 truncate text-[11.5px] text-ink-muted">
            {`唤醒 ≥ ${thresholdPct}% · 累积 ${formatWaitHours(policy.max_wait_seconds)} / ${formatNumber(policy.max_pending_runes)} 字 / ${formatNumber(policy.max_pending_count)} 条`}
          </div>
        </div>
      </section>

      {/* 采集令牌只读活跃条 */}
      {tokens.length > 0 ? (
        <section
          className="flex flex-wrap items-center gap-2 rounded-[12px] border border-card-border bg-surface px-3.5 py-2.5 shadow-card"
          aria-label="采集令牌状态"
        >
          <span className="text-[12px] font-medium text-ink-muted">令牌活跃度</span>
          <div className="flex flex-wrap items-center gap-1.5">
            {tokens.map((token) => (
              <span
                key={token.id}
                className="inline-flex items-center gap-1.5 rounded-[7px] border border-line bg-surface-muted/70 px-2.5 py-[3px] text-[11.5px] text-ink-secondary"
                title={
                  token.last_used_at
                    ? `最近上报：${formatTime(token.last_used_at)}`
                    : `创建于 ${formatTime(token.created_at)}，尚未使用`
                }
              >
                <span className="font-medium text-ink">{token.name}</span>
                {showUserBadge ? (
                  <span className="text-ink-muted">{`@${token.username}`}</span>
                ) : null}
                <span className="font-mono text-[11px] text-ink-muted tabular-nums">
                  {token.last_used_at ? formatRelativeTime(token.last_used_at) : '未使用'}
                </span>
              </span>
            ))}
          </div>
        </section>
      ) : null}

      {/* 主从双栏事件工作区：窄屏按 mobileShowDetail 在列表与详情间切换 */}
      <section className="grid grid-cols-[360px_minmax(0,1fr)] items-start gap-3 max-[860px]:grid-cols-1">
        {/* 左侧筛选栏与采集事件流 */}
        <aside
          className={`overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            mobileShowDetail ? 'max-[860px]:hidden' : ''
          }`}
          aria-label="采集事件列表"
        >
          <div className="space-y-2 border-b border-line-subtle p-2.5">
            <form
              className="relative flex items-center"
              onSubmit={(event) => {
                event.preventDefault();
                onChangeQuery(draftQuery);
              }}
            >
              <svg
                className="pointer-events-none absolute left-2.5 size-3.5 text-ink-muted"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                <circle cx="11" cy="11" r="8" />
                <path d="m21 21-4.3-4.3" />
              </svg>
              <input
                type="search"
                value={draftQuery}
                onChange={(event) => setDraftQuery(event.target.value)}
                placeholder="搜索应用、频道、发送人、正文…"
                aria-label="搜索采集事件"
                className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
              />
            </form>

            <div className="flex flex-wrap items-center gap-1" role="group" aria-label="按状态筛选">
              {statusTabs.map((tab) => {
                const active = statusFilter === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => onChangeStatus(tab.id)}
                    className={`rounded-[6px] px-2 py-[3px] text-[11.5px] font-medium transition-colors duration-[120ms] ${
                      active ? 'bg-surface-muted text-ink' : 'text-ink-muted hover:text-ink'
                    }`}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>

            {sources.length > 0 ? (
              <div
                className="flex flex-wrap items-center gap-1 border-t border-line-subtle pt-2"
                role="group"
                aria-label="按来源筛选"
              >
                <button
                  type="button"
                  aria-pressed={sourceFilter === ''}
                  onClick={() => onChangeSource('')}
                  className={`rounded-[6px] px-2 py-[2px] text-[11px] font-medium transition-colors duration-[120ms] ${
                    sourceFilter === ''
                      ? 'bg-gold-soft text-gold-fg'
                      : 'bg-source-chip-bg text-source-chip-fg hover:text-ink'
                  }`}
                >
                  全部来源
                </button>
                {sources.map((src) => {
                  const active = sourceFilter === src.source;
                  return (
                    <button
                      key={src.source}
                      type="button"
                      aria-pressed={active}
                      onClick={() => onChangeSource(active ? '' : src.source)}
                      className={`rounded-[6px] px-2 py-[2px] font-mono text-[11px] font-medium transition-colors duration-[120ms] ${
                        active
                          ? 'bg-gold-soft text-gold-fg'
                          : 'bg-source-chip-bg text-source-chip-fg hover:text-ink'
                      }`}
                    >
                      {`${src.source} · ${formatNumber(src.total_count)}`}
                    </button>
                  );
                })}
              </div>
            ) : null}
          </div>

          <div className="max-h-[calc(100vh-310px)] space-y-0.5 overflow-y-auto p-1.5 max-[860px]:max-h-none">
            {items.length === 0 ? (
              <div className="px-3 py-10 text-center text-[12.5px] text-ink-muted">
                当前筛选条件下没有采集事件
              </div>
            ) : (
              <>
                {items.map((item) => {
                  const selected = activeEvent?.id === item.id;
                  const badge = eventStateBadge(item);
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => handlePickEvent(item.id)}
                      className={`relative block w-full rounded-[8px] px-2.5 py-2 text-left transition-[background-color,color] duration-[120ms] motion-reduce:transition-none ${
                        selected
                          ? 'bg-surface-muted text-ink'
                          : 'bg-transparent text-ink-secondary hover:bg-surface-muted/70 hover:text-ink'
                      }`}
                    >
                      {selected ? (
                        <span
                          aria-hidden="true"
                          className="absolute top-[7px] bottom-[7px] left-[2px] w-[2.5px] rounded-full bg-gold"
                        />
                      ) : null}

                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1.5">
                          <span
                            className={`shrink-0 rounded-[5px] px-[6px] py-[1px] text-[10.5px] font-medium ${badge.className}`}
                          >
                            {badge.label}
                          </span>
                          <span className="truncate text-[12.5px] font-medium text-ink">
                            {eventPrimaryTitle(item)}
                          </span>
                        </div>
                        <span className="shrink-0 font-mono text-[11px] text-ink-muted tabular-nums">
                          {formatRelativeTime(item.occurred_at)}
                        </span>
                      </div>

                      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-ink-muted">
                        <span className="font-mono">{item.source}</span>
                        {showUserBadge ? <span>{`@${item.username}`}</span> : null}
                        {item.sender ? <span className="truncate">{item.sender}</span> : null}
                        {item.triage_score != null ? (
                          <span
                            className={`ml-auto font-mono tabular-nums ${
                              item.triage_score >= policy.triage_threshold
                                ? 'font-medium text-gold-fg'
                                : 'text-ink-muted'
                            }`}
                          >
                            {`分流 ${formatProbability(item.triage_score)}`}
                          </span>
                        ) : null}
                      </div>

                      {item.body ? (
                        <p className="mt-1 line-clamp-2 text-[12px] leading-[1.45] text-ink-secondary">
                          {item.body}
                        </p>
                      ) : null}
                    </button>
                  );
                })}

                {nextCursor ? (
                  <div className="pt-1.5 pb-0.5 text-center">
                    <button
                      type="button"
                      onClick={(event) => onLoadEarlier(event.currentTarget)}
                      className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface text-[12px] font-medium text-ink-secondary transition-colors duration-[120ms] hover:border-line-strong hover:bg-surface-muted hover:text-ink"
                    >
                      加载更早事件
                    </button>
                  </div>
                ) : null}
              </>
            )}
          </div>
        </aside>

        {/* 右侧单条采集事件与决策审计详情 */}
        <article
          className={`min-w-0 overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            !mobileShowDetail ? 'max-[860px]:hidden' : ''
          }`}
          aria-label="采集事件详情"
        >
          {!activeEvent ? (
            <div className="p-6">
              <Empty
                title="暂无选中的采集事件"
                description="采集端上报外部通知或服务端错误事件后，这里会展示正文、决策概率与投递轨迹。"
              />
            </div>
          ) : (
            <>
              {/* 详情顶栏 */}
              <div className="space-y-2 border-b border-line-subtle px-4 py-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => setMobileShowDetail(false)}
                      className="hidden h-[26px] items-center gap-1 rounded-[6px] border border-card-border px-2 text-[12px] font-medium text-ink-secondary hover:bg-surface-muted hover:text-ink max-[860px]:inline-flex"
                    >
                      ← 列表
                    </button>
                    <span
                      className={`rounded-[5px] px-[7px] py-[2px] text-[11px] font-medium ${eventStateBadge(activeEvent).className}`}
                    >
                      {eventStateBadge(activeEvent).label}
                    </span>
                    <span className="min-w-0 truncate text-[14px] font-semibold text-ink">
                      {eventPrimaryTitle(activeEvent)}
                    </span>
                    <span className="rounded-[5px] bg-source-chip-bg px-[6px] py-[1px] font-mono text-[11px] text-source-chip-fg">
                      {activeEvent.source}
                    </span>
                    <span className="text-[12px] text-ink-muted">{`@${activeEvent.username}`}</span>
                  </div>

                  <div className="inline-flex shrink-0 items-center gap-1">
                    <CopyButton
                      label="ID"
                      value={activeEvent.id}
                      notify={notify}
                      ariaLabel="复制事件 ID"
                    />
                    {activeEvent.body ? (
                      <CopyButton
                        label="正文"
                        value={activeEvent.body}
                        notify={notify}
                        ariaLabel="复制事件正文"
                      />
                    ) : null}
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-ink-muted tabular-nums">
                  <span>{`发生于 ${formatTime(activeEvent.occurred_at)}`}</span>
                  <span>{`入库于 ${formatTime(activeEvent.received_at)}`}</span>
                  {activeEvent.delivered_at ? (
                    <span>{`投递于 ${formatTime(activeEvent.delivered_at)}`}</span>
                  ) : null}
                </div>
              </div>

              <div className="space-y-4 px-5 py-4">
                {/* 决策模型评估与投递结论卡片 */}
                <section className="rounded-[10px] border border-line bg-surface-muted/60 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="text-[12px] font-semibold text-ink">决策模型分流与投递</div>
                    <span className="font-mono text-[11.5px] text-ink-muted">
                      {activeEvent.triage_model ?? policy.decision_model}
                    </span>
                  </div>

                  <div className="mt-3 grid grid-cols-3 gap-2.5 max-[640px]:grid-cols-1">
                    <div className="rounded-[8px] border border-card-border bg-surface px-3 py-2">
                      <div className="text-[11px] text-ink-muted">分流判定</div>
                      <div className="mt-1 text-[13px] font-medium text-ink">
                        {activeEvent.triage_decision
                          ? (decisionLabels[activeEvent.triage_decision] ??
                            activeEvent.triage_decision)
                          : activeEvent.status === 'delivered'
                            ? '累积直接投递'
                            : activeEvent.triage_attempts > 0
                              ? '临时故障待重试'
                              : '等待 1 分钟决策窗口'}
                      </div>
                      <div className="mt-0.5 text-[11px] text-ink-muted">
                        {activeEvent.triage_category
                          ? formatCategoryLabel(activeEvent.triage_category)
                          : activeEvent.triaged_at
                            ? `评估于 ${formatTime(activeEvent.triaged_at)}`
                            : activeEvent.triage_retry_at
                              ? `下次重试 ${formatTime(activeEvent.triage_retry_at)}`
                              : '尚未执行决策评估'}
                      </div>
                    </div>

                    <div className="rounded-[8px] border border-card-border bg-surface px-3 py-2">
                      <div className="flex items-center justify-between text-[11px] text-ink-muted">
                        <span>紧急概率</span>
                        <span className="font-mono tabular-nums">{`门槛 ${thresholdPct}%`}</span>
                      </div>
                      <div
                        className={`mt-1 font-mono text-[15px] font-semibold tabular-nums ${
                          activeEvent.triage_score != null &&
                          activeEvent.triage_score >= policy.triage_threshold
                            ? 'text-gold-fg'
                            : 'text-ink'
                        }`}
                      >
                        {formatProbability(activeEvent.triage_score)}
                      </div>
                      {activeEvent.triage_score != null ? (
                        <div className="relative mt-1.5 h-[5px] overflow-hidden rounded-full bg-chart-track">
                          <div
                            className={`h-full rounded-full ${
                              activeEvent.triage_score >= policy.triage_threshold
                                ? 'bg-chart-peak'
                                : 'bg-chart-bar'
                            }`}
                            style={{
                              width: `${Math.min(100, Math.max(2, activeEvent.triage_score * 100))}%`,
                            }}
                          />
                        </div>
                      ) : (
                        <div className="mt-0.5 text-[11px] text-ink-muted">
                          {activeEvent.triage_confidence != null
                            ? `置信度 ${formatProbability(activeEvent.triage_confidence)}`
                            : '无概率打分'}
                        </div>
                      )}
                      {activeEvent.triage_score != null && activeEvent.triage_confidence != null ? (
                        <div className="mt-1 font-mono text-[11px] text-ink-muted tabular-nums">
                          {`置信度 ${formatProbability(activeEvent.triage_confidence)}`}
                        </div>
                      ) : null}
                    </div>

                    <div className="rounded-[8px] border border-card-border bg-surface px-3 py-2">
                      <div className="text-[11px] text-ink-muted">投递状态</div>
                      <div className="mt-1 text-[13px] font-medium text-ink">
                        {activeEvent.status === 'delivered'
                          ? formatDeliveryReason(activeEvent.delivery_reason)
                          : '队列暂存中'}
                      </div>
                      <div className="mt-0.5 font-mono text-[11px] text-ink-muted tabular-nums">
                        {activeEvent.trigger_sequence != null
                          ? `触发消息 #${formatNumber(activeEvent.trigger_sequence)}`
                          : activeEvent.triage_attempts > 0
                            ? `失败重试次数 ${activeEvent.triage_attempts}`
                            : '等待紧急唤醒或累积打包'}
                      </div>
                    </div>
                  </div>
                </section>

                {/* 事件正文 */}
                <section className="space-y-1.5">
                  <div className="text-[12px] font-medium text-ink-muted">事件正文</div>
                  {activeEvent.body ? (
                    <div className="rounded-[10px] border border-line bg-surface-muted/40 px-3.5 py-3 text-[13.5px] leading-[1.65] whitespace-pre-wrap break-words text-ink">
                      {activeEvent.body}
                    </div>
                  ) : (
                    <div className="rounded-[10px] border border-line bg-surface-muted/40 px-3.5 py-3 text-[12.5px] text-ink-muted">
                      （无正文内容）
                    </div>
                  )}
                </section>

                {/* 结构化属性列表 */}
                <section className="space-y-1.5">
                  <div className="text-[12px] font-medium text-ink-muted">事件属性</div>
                  <dl className="m-0 grid grid-cols-2 gap-x-4 gap-y-2 rounded-[10px] border border-line bg-surface px-3.5 py-3 text-[12px] max-[640px]:grid-cols-1">
                    <div className="min-w-0">
                      <dt className="text-[11px] text-ink-muted">应用（app）</dt>
                      <dd className="m-0 mt-0.5 truncate font-mono text-ink">
                        {activeEvent.app || '—'}
                      </dd>
                    </div>
                    <div className="min-w-0">
                      <dt className="text-[11px] text-ink-muted">频道（channel）</dt>
                      <dd className="m-0 mt-0.5 truncate text-ink">{activeEvent.channel || '—'}</dd>
                    </div>
                    <div className="min-w-0">
                      <dt className="text-[11px] text-ink-muted">发送人（sender）</dt>
                      <dd className="m-0 mt-0.5 truncate text-ink">{activeEvent.sender || '—'}</dd>
                    </div>
                    <div className="min-w-0">
                      <dt className="text-[11px] text-ink-muted">外部幂等键（external_id）</dt>
                      <dd
                        className="m-0 mt-0.5 truncate font-mono text-ink"
                        title={activeEvent.external_id}
                      >
                        {activeEvent.external_id}
                      </dd>
                    </div>
                  </dl>
                </section>

                {/* 原始 Metadata JSON */}
                {metadataText ? (
                  <section className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="text-[12px] font-medium text-ink-muted">原始 Metadata</span>
                      <CopyButton
                        label="JSON"
                        value={metadataText}
                        notify={notify}
                        ariaLabel="复制原始 Metadata JSON"
                      />
                    </div>
                    <pre className="m-0 overflow-x-auto rounded-[10px] border border-line bg-code-surface px-3.5 py-2.5 font-mono text-[12px] leading-[1.55] text-ink">
                      {metadataText}
                    </pre>
                  </section>
                ) : null}
              </div>
            </>
          )}
        </article>
      </section>
    </div>
  );
}
