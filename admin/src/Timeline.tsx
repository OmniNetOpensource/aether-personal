// 本文件是管理看板的运行过程页：顶部汇总筛选窗口内的步骤 Token、缓存命中率与费用，下方按时间从新到旧渲染 Main 或指定后台 Subagent 的输入、推理、工具调用与单步消耗。

import type { ReactNode } from 'react';
import {
  formatCompact,
  formatMoney,
  formatNumber,
  formatTime,
  stepUsageMeta,
  type Snapshot,
  type SnapshotUsage,
  type Timeline,
  type TimelineItem,
} from './api.js';
import { CopyChip, Empty, Foldable, Panel, Pill } from './ui.js';

// TimelineViewProps 承载时间线渲染所需的外部状态与跳转回调，自动刷新重绘后展开与全文不丢失。
export interface TimelineViewProps {
  user: string;
  subagent: string;
  snapshot: Snapshot;
  timeline: (Timeline & { key: string }) | null;
  openState: Map<string, boolean>;
  fullItems: ReadonlyMap<string, TimelineItem>;
  onSelectSubagent: (subagentID: string) => void;
  onLoadFull: (id: string, button: HTMLButtonElement) => void;
  onLoadEarlier: (button: HTMLButtonElement) => void;
  notify: (message: string) => void;
}

const uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// extractSubagentID 从调研工具回执、历史派发/转发/取消参数或 subagent_event 文本中提取关联的 Subagent UUID，供一键跳转查看内部轨迹。
function extractSubagentID(raw: string | undefined): string | null {
  if (!raw) return null;
  const match = /"subagent_id"\s*:\s*"([0-9a-f-]{36})"/i.exec(raw);
  const candidate = match?.[1] ?? '';
  return uuidPattern.test(candidate) ? candidate : null;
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

// TimelinePage 按时间降序渲染 Main 或指定 Subagent 的时间线：最新在上，工具结果并入对应的工具调用卡片。
export function TimelinePage(props: TimelineViewProps) {
  const { user, subagent, snapshot, timeline } = props;
  if (!user)
    return (
      <>
        <UsageSummary usage={snapshot.usage} />
        <Empty
          title="选择一个用户"
          description="在上方选择用户并点击查询，查看该用户 Main 与只读调研子助手的运行过程。"
        />
      </>
    );
  const expectedKey = `${user}:${subagent}`;
  if (!timeline || timeline.key !== expectedKey)
    return (
      <>
        <UsageSummary usage={snapshot.usage} />
        <div className="loading-card">正在读取运行过程…</div>
      </>
    );

  const summary = snapshot.agents.items[0];
  const email = snapshot.users.items.find((item) => item.id === user)?.email ?? user;
  const activeSubagent =
    timeline.subagent ?? snapshot.subagents?.items.find((item) => item.id === subagent);
  const results = new Map(
    timeline.items.filter((item) => item.role === 'tool').map((item) => [item.tool_call_id, item]),
  );
  const paired = new Set(
    timeline.items
      .flatMap((item) => (item.tool_calls ?? []).map((call) => call.id))
      .filter((id) => results.has(id)),
  );

  const panelTitle = subagent
    ? `Subagent · ${activeSubagent?.title || subagent.slice(0, 8)} (${email})`
    : `Main · ${email}`;
  const panelDescription = subagent
    ? `独立只读调研轨迹（ID: ${subagent}）；最新在上，完成后将答案直接返给 Main。`
    : '最新在上；按时间范围显示消息、推理与工具调用，点击 delegate_research 或历史 Subagent 卡片可深入查看子助手轨迹。';

  return (
    <>
      <UsageSummary usage={snapshot.usage} />
      <Panel
        title={panelTitle}
        description={panelDescription}
        right={
          subagent ? (
            <div className="refresh-group">
              {activeSubagent ? <Pill status={activeSubagent.status} /> : null}
              <button type="button" className="button" onClick={() => props.onSelectSubagent('')}>
                ← 返回 Main
              </button>
            </div>
          ) : summary ? (
            <Pill status={summary.status} />
          ) : null
        }
      >
        <ol className="timeline">
          {timeline.system_prompt ? (
            <TimelineNode
              kind="runtime"
              title={subagent ? 'Subagent 不可见指令' : '不可见指令'}
              at={null}
            >
              <span className="timeline-meta">每次请求的第一条 user 消息，不落库，随部署生效</span>
              <Foldable
                storageKey={`${subagent || 'main'}:instructions`}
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

// triggerTitles 区分落库的定时触发、Subagent 完成回报，以及已移除功能遗留的历史闲置反思消息。
const triggerTitles: Record<string, string> = {
  subagent_event: 'Subagent 回报',
  schedule_event: '定时任务触发',
  collector_digest: '外部消息汇总触发',
  reflection: '闲置后台反思',
  memory_update: '闲置记忆整理',
  recent_followup: '闲置近期跟进',
  unknown_unknowns: '闲置未知探索',
};

// InputNode 是用户输入、Subagent 指派/回报、定时触发、历史后台触发与压缩摘要节点的渲染。
function InputNode({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const senders: Record<string, [string, string]> = {
    user: ['input', '用户输入'],
    main: ['input', props.subagent ? '来自 Main 的指派任务' : '来自 Main'],
    system: ['runtime', '系统通知'],
  };
  const triggerTitle = item.name ? triggerTitles[item.name] : undefined;
  const [kind, title] = item.is_summary
    ? ['summary', item.usage?.purpose === 'hot_compact' ? '热压缩摘要' : '上下文压缩摘要']
    : triggerTitle
      ? ['runtime', triggerTitle]
      : (senders[item.sender ?? ''] ?? ['runtime', '运行时提示']);
  const linkedSubagentID =
    !props.subagent && item.name === 'subagent_event' ? extractSubagentID(view.text) : null;
  const summaryUsage = item.is_summary ? item.usage : undefined;

  return (
    <TimelineNode
      kind={kind}
      title={title}
      at={item.at}
      extras={
        summaryUsage || linkedSubagentID ? (
          <>
            {summaryUsage ? (
              <span className="timeline-meta">{stepUsageMeta(summaryUsage)}</span>
            ) : null}
            {linkedSubagentID ? (
              <button
                type="button"
                className="text-button"
                onClick={() => props.onSelectSubagent(linkedSubagentID)}
              >
                查看 Subagent 轨迹 →
              </button>
            ) : null}
          </>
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

// AssistantNode 是一次模型回复：推理、正文与它提出的工具调用卡片。
function AssistantNode({
  item,
  results,
  ...props
}: { item: TimelineItem; results: Map<string | undefined, TimelineItem> } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const textLabel = props.subagent ? '正文（最终产出交回 Main）' : '正文（直接发给用户）';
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

// ToolCard 把一次工具调用与它的结果放在一起，并在 Subagent 相关工具上提供一键查看轨迹入口。
function ToolCard({
  toolCallId,
  name,
  args,
  result,
  ...props
}: {
  toolCallId: string;
  name: string;
  args: string;
  result?: TimelineItem;
} & TimelineViewProps) {
  const view = result ? fullView(result, props.fullItems) : null;
  const linkedSubagentID =
    !props.subagent &&
    (name === 'delegate_research' ||
      name === 'spawn_subagent' ||
      name === 'forward_subagent' ||
      name === 'cancel_subagent')
      ? (extractSubagentID(view?.text) ?? extractSubagentID(args))
      : null;

  return (
    <div className="tool-card">
      <div className="tool-card-head">
        <strong>{name}</strong>
        <div className="refresh-group">
          {linkedSubagentID ? (
            <button
              type="button"
              className="text-button"
              onClick={() => props.onSelectSubagent(linkedSubagentID)}
            >
              查看 Subagent 轨迹 →
            </button>
          ) : null}
          {result ? (
            <span className="timeline-meta">{formatTime(result.at)}</span>
          ) : (
            <span className="timeline-meta pending">尚未返回结果</span>
          )}
        </div>
      </div>
      {toolCallId ? (
        <CopyChip label="工具调用 ID" value={toolCallId} notify={props.notify} />
      ) : null}
      <Foldable
        storageKey={`${toolCallId}:args`}
        label="参数"
        text={prettyArguments(args)}
        openState={props.openState}
      />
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
