// 本文件是管理看板的运行过程页：顶部汇总筛选窗口内的步骤 Token、缓存命中率与费用，下方按时间从新到旧渲染 Main 的输入、推理、工具调用，并在 delegate_research 卡片内直接展示调研子助手的具体过程。

import { useEffect, useRef, useState, type ReactNode } from 'react';
import {
  formatCompact,
  formatMoney,
  formatNumber,
  formatTime,
  stepUsageMeta,
  subagentSummaryMeta,
  type Snapshot,
  type SnapshotUsage,
  type Timeline,
  type TimelineItem,
  type TimelineSubagent,
} from './api.js';
import type { SubagentTraceState } from './state.js';
import { CopyChip, Empty, Foldable, Panel, Pill } from './ui.js';

// TimelineViewProps 承载时间线渲染所需的外部状态与按需加载回调，自动刷新重绘后展开状态、全文与内嵌子过程不丢失。
export interface TimelineViewProps {
  user: string;
  snapshot: Snapshot;
  timeline: (Timeline & { key: string }) | null;
  openState: Map<string, boolean>;
  fullItems: ReadonlyMap<string, TimelineItem>;
  subagentTraces: ReadonlyMap<string, SubagentTraceState>;
  onLoadSubagentTrace: (subagentID: string) => void;
  onLoadFull: (id: string, button: HTMLButtonElement) => void;
  onLoadEarlier: (button: HTMLButtonElement) => void;
  notify: (message: string) => void;
}

// pairToolResults 将一条时间线里的 tool 回执按 tool_call_id 索引，并标记已被对应调用卡片认领的回执。
function pairToolResults(items: readonly TimelineItem[]) {
  const results = new Map(
    items.filter((item) => item.role === 'tool').map((item) => [item.tool_call_id, item]),
  );
  const paired = new Set(
    items
      .flatMap((item) => (item.tool_calls ?? []).map((call) => call.id))
      .filter((id) => results.has(id)),
  );
  return { results, paired };
}

// pickEffectiveSubagent 在 Main 快照摘要与内嵌子轨迹返回的最新摘要之间取更新的一份。
function pickEffectiveSubagent(
  fromMain: TimelineSubagent,
  fromTrace: TimelineSubagent | undefined,
): TimelineSubagent {
  if (!fromTrace) return fromMain;
  if (fromMain.status !== 'running' && fromTrace.status === 'running') return fromMain;
  if (fromMain.steps_count > fromTrace.steps_count) return fromMain;
  return fromTrace;
}

// UsageSummary 展示当前筛选范围的步骤数、输入 Token、缓存命中率、输出 Token 与总费用。
function UsageSummary({ usage }: { usage?: SnapshotUsage }) {
  if (!usage) return null;
  const hitRate =
    usage.cached_steps > 0 && usage.cached_measured_input_tokens > 0
      ? `${((usage.cached_input_tokens / usage.cached_measured_input_tokens) * 100).toFixed(1)}%`
      : '—';
  const cacheNote =
    usage.cached_steps > 0
      ? `已缓存 ${formatCompact(usage.cached_input_tokens)} · 覆盖 ${formatNumber(usage.cached_steps)} 步`
      : '暂无缓存统计';

  return (
    <section className="metrics" aria-label="用量汇总">
      <div className="metric-card">
        <span className="metric-label">步骤数</span>
        <strong className="metric-value">{formatNumber(usage.steps_count)}</strong>
        <span className="metric-note">{`含压缩 ${formatNumber(usage.compact_steps)} · 失败 ${formatNumber(usage.failed_steps)}`}</span>
      </div>
      <div className="metric-card">
        <span className="metric-label">输入 Token</span>
        <strong className="metric-value">{formatCompact(usage.input_tokens)}</strong>
        <span className="metric-note">{`${formatNumber(usage.input_tokens)} Token`}</span>
      </div>
      <div className="metric-card">
        <span className="metric-label">缓存命中率</span>
        <strong className="metric-value">{hitRate}</strong>
        <span className="metric-note">{cacheNote}</span>
      </div>
      <div className="metric-card">
        <span className="metric-label">输出 Token</span>
        <strong className="metric-value">{formatCompact(usage.output_tokens)}</strong>
        <span className="metric-note">{`${formatNumber(usage.output_tokens)} Token`}</span>
      </div>
      <div className="metric-card cost-card">
        <span className="metric-label">费用</span>
        <strong className="metric-value">{formatMoney(usage.cost, true)}</strong>
        <span className="metric-note">{`已计费 ${formatNumber(usage.cost_steps)} / ${formatNumber(usage.steps_count)} 步`}</span>
      </div>
    </section>
  );
}

// TimelinePage 按时间降序渲染 Main 的运行时间线：最新在上，工具结果并入调用卡片，delegate_research 直接在卡片内嵌调研过程。
export function TimelinePage(props: TimelineViewProps) {
  const { user, snapshot, timeline } = props;
  if (!user)
    return (
      <>
        <UsageSummary usage={snapshot.usage} />
        <Empty
          title="选择一个用户"
          description="在上方选择用户并点击查询，查看该用户的运行过程与 delegate_research 调研细节。"
        />
      </>
    );
  if (!timeline || timeline.key !== user)
    return (
      <>
        <UsageSummary usage={snapshot.usage} />
        <div className="loading-card">正在读取运行过程…</div>
      </>
    );

  const summary = snapshot.agents.items[0];
  const email = snapshot.users.items.find((item) => item.id === user)?.email ?? user;
  const { results, paired } = pairToolResults(timeline.items);

  return (
    <>
      <UsageSummary usage={snapshot.usage} />
      <Panel
        title={`Main · ${email}`}
        description="最新在上；按时间范围显示消息、推理与工具调用，delegate_research 卡片内可直接查看完整调研过程。"
        right={summary ? <Pill status={summary.status} /> : null}
      >
        <ol className="timeline">
          {timeline.system_prompt ? (
            <TimelineNode kind="runtime" title="不可见指令" at={null}>
              <span className="timeline-meta">每次请求的系统指令，不落库，随部署生效</span>
              <Foldable
                storageKey="main:instructions"
                label="展开查看"
                text={timeline.system_prompt.text}
                openState={props.openState}
              />
            </TimelineNode>
          ) : null}
          {[...timeline.items].reverse().map((item, index) => {
            if (item.role === 'assistant')
              return (
                <AssistantNode key={item.id ?? index} item={item} results={results} {...props} />
              );
            if (item.role === 'tool') {
              if (item.tool_call_id && paired.has(item.tool_call_id)) return null;
              return <ToolResultNode key={item.id ?? index} item={item} {...props} />;
            }
            return <InputNode key={item.id ?? index} item={item} {...props} />;
          })}
          {!timeline.items.length ? (
            <li className="timeline-empty">没有符合查询条件的运行记录。</li>
          ) : null}
          {timeline.next_cursor ? (
            <li className="timeline-more">
              <button
                type="button"
                className="button"
                onClick={(event) => props.onLoadEarlier(event.currentTarget)}
              >
                加载更早的记录
              </button>
            </li>
          ) : null}
        </ol>
      </Panel>
    </>
  );
}

// TimelineNode 是时间线上一个节点的外框：标题行显示名称、时间与附加信息。
function TimelineNode({
  kind,
  title,
  at,
  extras,
  children,
}: {
  kind: string;
  title: string;
  at: string | null;
  extras?: ReactNode;
  children: ReactNode;
}) {
  return (
    <li className={`timeline-node ${kind}`}>
      <div className="timeline-head">
        <span className="timeline-title">{title}</span>
        <time className="timeline-time">{formatTime(at)}</time>
        {extras}
      </div>
      {children}
    </li>
  );
}

// fullView 优先使用已加载的全文版本。
function fullView(item: TimelineItem, fullItems: ReadonlyMap<string, TimelineItem>): TimelineItem {
  return (item.id ? fullItems.get(item.id) : undefined) ?? item;
}

// LoadFullButton 在节点仍被截断时提供按条加载全文（与截图）的入口。
function LoadFullButton({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  if (!item.truncated || !item.id || props.fullItems.has(item.id)) return null;
  return (
    <button
      type="button"
      className="text-button timeline-load"
      onClick={(event) => props.onLoadFull(item.id!, event.currentTarget)}
    >
      {item.image_count ? '加载全文与截图' : '加载全文'}
    </button>
  );
}

// TimelineImages 统一展示输入与工具结果中的图片；尚未加载预览链接时先显示数量。
function TimelineImages({ item }: { item: TimelineItem }) {
  return item.images?.length ? (
    <div className="timeline-images">
      {item.images.map((url) => (
        <img key={url} src={url} alt="截图" />
      ))}
    </div>
  ) : item.image_count ? (
    <p className="timeline-muted">{`包含 ${item.image_count} 张截图`}</p>
  ) : null;
}

// triggerTitles 区分落库的定时触发、外部消息汇总，以及历史保留的触发节点名称。
const triggerTitles: Record<string, string> = {
  subagent_event: 'Subagent 回报',
  schedule_event: '定时任务触发',
  collector_digest: '外部消息汇总触发',
  credential_event: '账号凭据回应',
  reflection: '闲置后台反思',
  memory_update: '闲置记忆整理',
  recent_followup: '闲置近期跟进',
  unknown_unknowns: '闲置未知探索',
};

// InputNode 是用户输入、定时触发、外部事件汇总与压缩摘要节点的渲染。
function InputNode({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const senders: Record<string, [string, string]> = {
    user: ['input', '用户输入'],
    main: ['input', '来自 Main'],
    system: ['runtime', '系统通知'],
  };
  const triggerTitle = item.name ? triggerTitles[item.name] : undefined;
  const [kind, title] = item.is_summary
    ? ['summary', item.usage?.purpose === 'hot_compact' ? '热压缩摘要' : '上下文压缩摘要']
    : triggerTitle
      ? ['runtime', triggerTitle]
      : (senders[item.sender ?? ''] ?? ['runtime', '运行时提示']);
  const summaryUsage = item.is_summary ? item.usage : undefined;

  return (
    <TimelineNode
      kind={kind}
      title={title}
      at={item.at}
      extras={
        summaryUsage ? (
          <span className="timeline-meta">{stepUsageMeta(summaryUsage)}</span>
        ) : undefined
      }
    >
      {item.is_summary || item.name === 'subagent_event' ? (
        <Foldable
          storageKey={`${item.id}:text`}
          label={item.is_summary ? '摘要内容' : '回报详情'}
          text={view.text ?? ''}
          openState={props.openState}
        />
      ) : view.text ? (
        <div className="timeline-bubble">{view.text}</div>
      ) : null}
      <TimelineImages item={view} />
      <LoadFullButton item={item} {...props} />
    </TimelineNode>
  );
}

// AssistantNode 是一次模型回复：推理、正文与它提出的工具调用卡片；嵌套在调研过程内时显示对应正文标签。
function AssistantNode({
  item,
  results,
  nested = false,
  ...props
}: {
  item: TimelineItem;
  results: Map<string | undefined, TimelineItem>;
  nested?: boolean;
} & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const textLabel = nested ? '正文（调研产出）' : '正文（直接发给用户）';
  return (
    <TimelineNode
      kind="assistant"
      title="模型回复"
      at={item.at}
      extras={
        item.usage ? <span className="timeline-meta">{stepUsageMeta(item.usage)}</span> : undefined
      }
    >
      {view.reasoning?.state === 'text' ? (
        <Foldable
          storageKey={`${item.id}:reasoning`}
          label="推理过程"
          text={view.reasoning.text ?? ''}
          className="reasoning"
          openState={props.openState}
        />
      ) : (
        <p className="timeline-muted">
          {view.reasoning?.state === 'encrypted'
            ? '推理已加密，供应商未返回原文'
            : '模型未返回推理'}
        </p>
      )}
      {view.text ? (
        <Foldable
          storageKey={`${item.id}:text`}
          label={textLabel}
          text={view.text}
          openState={props.openState}
        />
      ) : null}
      {(view.tool_calls ?? []).map((toolCall) => (
        <ToolCard
          key={toolCall.id}
          toolCallId={toolCall.id}
          name={toolCall.name}
          args={toolCall.arguments}
          subagent={nested ? undefined : toolCall.subagent}
          result={results.get(toolCall.id)}
          {...props}
        />
      ))}
      <LoadFullButton item={item} {...props} />
    </TimelineNode>
  );
}

// prettyArguments 尝试把工具参数格式化成缩进 JSON，失败时原样返回。
function prettyArguments(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

// DelegateResearchProcess 在 delegate_research 卡片内按时间正序渲染调研子助手的每轮推理与工具调用，运行中默认展开并随主时间线自动刷新。
function DelegateResearchProcess({
  subagent,
  ...props
}: {
  subagent: TimelineSubagent;
} & TimelineViewProps) {
  const { openState, onLoadSubagentTrace } = props;
  const storageKey = `subagent:${subagent.id}:process`;
  const trace = props.subagentTraces.get(subagent.id);
  const effectiveSubagent = pickEffectiveSubagent(subagent, trace?.data?.subagent);
  const [isOpen, setIsOpen] = useState(
    () => openState.get(storageKey) ?? subagent.status === 'running',
  );
  const lastRefreshToken = useRef<string | null>(null);
  const refreshToken = props.snapshot.generated_at;

  useEffect(() => {
    if (!isOpen) return;
    if (openState.get(storageKey) === undefined) {
      openState.set(storageKey, true);
    }
    const refreshChanged = lastRefreshToken.current !== refreshToken;
    lastRefreshToken.current = refreshToken;

    if (trace?.status === 'loading' || trace?.status === 'refreshing') return;
    if (!trace) {
      onLoadSubagentTrace(subagent.id);
      return;
    }
    if (!refreshChanged) return;
    const needsRefresh =
      subagent.status === 'running' ||
      trace.data?.subagent?.status === 'running' ||
      (trace.data?.subagent != null && trace.data.subagent.steps_count !== subagent.steps_count);
    if (needsRefresh) {
      onLoadSubagentTrace(subagent.id);
    }
  }, [
    isOpen,
    refreshToken,
    openState,
    onLoadSubagentTrace,
    storageKey,
    subagent.id,
    subagent.status,
    subagent.steps_count,
    trace,
  ]);

  const handleToggle = (event: React.SyntheticEvent<HTMLDetailsElement>) => {
    const nextOpen = event.currentTarget.open;
    if (nextOpen === isOpen) return;
    props.openState.set(storageKey, nextOpen);
    setIsOpen(nextOpen);
    if (nextOpen) {
      const shouldFetch =
        !trace ||
        trace.status === 'error' ||
        subagent.status === 'running' ||
        trace.data?.subagent?.status === 'running' ||
        (trace.data?.subagent != null && trace.data.subagent.steps_count !== subagent.steps_count);
      if (shouldFetch && trace?.status !== 'loading' && trace?.status !== 'refreshing') {
        props.onLoadSubagentTrace(subagent.id);
      }
    }
  };

  const traceItems = trace?.data?.items ?? [];
  const { results, paired } = pairToolResults(traceItems);
  // 首条 sender='main' 的指派消息与上方工具参数完全一致，内嵌过程跳过重复展示。
  const processItems = traceItems.filter(
    (item, index) => !(index === 0 && item.role === 'user' && item.sender === 'main'),
  );
  const lastAssistant = [...processItems].reverse().find((item) => item.role === 'assistant');
  const hasPendingToolCall = Boolean(
    lastAssistant?.tool_calls?.some((call) => !results.has(call.id)),
  );
  const isWaitingForModel =
    effectiveSubagent.status === 'running' && processItems.length > 0 && !hasPendingToolCall;

  return (
    <details className="timeline-fold research-process" open={isOpen} onToggle={handleToggle}>
      <summary>
        <span className="fold-label">调研过程</span>
        <span className="research-summary-meta">{subagentSummaryMeta(effectiveSubagent)}</span>
        {trace?.status === 'refreshing' ? (
          <span className="research-summary-status">更新中…</span>
        ) : null}
      </summary>
      <div className="research-process-body">
        {!trace || (trace.status === 'loading' && !trace.data) ? (
          <p className="timeline-muted">正在加载调研过程…</p>
        ) : trace.status === 'error' && !trace.data ? (
          <div className="research-inline-status" role="alert">
            <span>{`加载调研过程失败：${trace.error}`}</span>
            <button
              type="button"
              className="text-button"
              onClick={() => props.onLoadSubagentTrace(subagent.id)}
            >
              重试
            </button>
          </div>
        ) : (
          <>
            {trace.status === 'error' ? (
              <div className="research-inline-status" role="alert">
                <span>{`刷新失败：${trace.error}（当前保留上次数据）`}</span>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => props.onLoadSubagentTrace(subagent.id)}
                >
                  重试
                </button>
              </div>
            ) : null}
            <ol className="timeline subagent-timeline">
              {processItems.map((item, index) => {
                if (item.role === 'assistant')
                  return (
                    <AssistantNode
                      key={item.id ?? index}
                      item={item}
                      results={results}
                      nested
                      {...props}
                    />
                  );
                if (item.role === 'tool') {
                  if (item.tool_call_id && paired.has(item.tool_call_id)) return null;
                  return <ToolResultNode key={item.id ?? index} item={item} {...props} />;
                }
                return <InputNode key={item.id ?? index} item={item} {...props} />;
              })}
              {!processItems.length ? (
                <li className="timeline-empty">
                  {effectiveSubagent.status === 'running'
                    ? '调研子助手运行中，正在等待首个模型步骤返回…'
                    : '没有记录到中间步骤。'}
                </li>
              ) : null}
              {isWaitingForModel ? (
                <li className="timeline-node call in_flight">
                  <div className="timeline-head">
                    <span className="timeline-meta pending">子助手正在思考下一步…</span>
                  </div>
                </li>
              ) : null}
            </ol>
          </>
        )}
        {effectiveSubagent.status === 'failed' && effectiveSubagent.error ? (
          <div className="research-error" role="alert">
            {`调研失败：${effectiveSubagent.error}`}
          </div>
        ) : null}
      </div>
    </details>
  );
}

// ToolCard 把一次工具调用与它的结果放在一起；delegate_research 关联到子助手时直接在卡片内嵌完整调研过程。
function ToolCard({
  toolCallId,
  name,
  args,
  subagent,
  result,
  ...props
}: {
  toolCallId: string;
  name: string;
  args: string;
  subagent?: TimelineSubagent;
  result?: TimelineItem;
} & TimelineViewProps) {
  const view = result ? fullView(result, props.fullItems) : null;
  const trace = subagent ? props.subagentTraces.get(subagent.id) : undefined;
  const effectiveSubagent = subagent
    ? pickEffectiveSubagent(subagent, trace?.data?.subagent)
    : undefined;
  const finishedAt = result?.at ?? effectiveSubagent?.finished_at;

  return (
    <div className="tool-card">
      <div className="tool-card-head">
        <strong>{name}</strong>
        <div className="refresh-group">
          {effectiveSubagent ? <Pill status={effectiveSubagent.status} /> : null}
          {finishedAt ? (
            <span className="timeline-meta">{formatTime(finishedAt)}</span>
          ) : !effectiveSubagent ? (
            <span className="timeline-meta pending">尚未返回结果</span>
          ) : null}
        </div>
      </div>
      {toolCallId || effectiveSubagent ? (
        <div className="tool-card-chips">
          {toolCallId ? (
            <CopyChip label="工具调用 ID" value={toolCallId} notify={props.notify} />
          ) : null}
          {effectiveSubagent ? (
            <CopyChip label="子助手 ID" value={effectiveSubagent.id} notify={props.notify} />
          ) : null}
        </div>
      ) : null}
      <Foldable
        storageKey={`${toolCallId}:args`}
        label="参数"
        text={prettyArguments(args)}
        openState={props.openState}
      />
      {subagent ? <DelegateResearchProcess subagent={subagent} {...props} /> : null}
      {result && view ? (
        <>
          <Foldable
            storageKey={`${toolCallId}:result`}
            label="结果"
            text={view.text ?? ''}
            openState={props.openState}
          />
          <TimelineImages item={view} />
          <LoadFullButton item={result} {...props} />
        </>
      ) : null}
    </div>
  );
}

// ToolResultNode 是找不到对应调用卡片时单独出现的工具结果。
function ToolResultNode({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  return (
    <TimelineNode
      kind="tool"
      title="工具结果"
      at={item.at}
      extras={<span className="timeline-meta">对应的调用在更早的记录中</span>}
    >
      {item.tool_call_id ? (
        <CopyChip label="工具调用 ID" value={item.tool_call_id} notify={props.notify} />
      ) : null}
      <Foldable
        storageKey={`${item.id}:text`}
        label="结果"
        text={view.text ?? ''}
        openState={props.openState}
      />
      <TimelineImages item={view} />
      <LoadFullButton item={item} {...props} />
    </TimelineNode>
  );
}
