// 本文件是管理看板的轮次降序 Trace 阅读流：轮次之间最新在上，单轮内多步模型输出横向并列，默认直展、仅超长内容截断展开。

import {
  formatCacheRate,
  formatCompact,
  formatFileSize,
  formatMoney,
  formatNumber,
  formatTime,
  shortModel,
  type Timeline,
  type TimelineFile,
  type TimelineItem,
  type TimelineUsage,
} from './api.js';
import { Markdown } from './Markdown.js';
import { Clampable, CopyButton, Empty } from './ui.js';

// TimelineViewProps 承载降序 Trace 渲染所需的外部状态与按需加载回调，自动刷新重绘后展开状态与全文不丢失。
export interface TimelineViewProps {
  user: string;
  timeline: (Timeline & { key: string }) | null;
  openState: Map<string, boolean>;
  fullItems: ReadonlyMap<string, TimelineItem>;
  onLoadFull: (id: string, button: HTMLButtonElement) => void;
  onLoadEarlier: (button: HTMLButtonElement) => void;
  notify: (message: string) => void;
}

// pairToolResults 将一条时间线里的 tool 回执按 tool_call_id 索引，并标记已被对应调用认领的回执。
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

// prettyArguments 尝试把工具参数格式化成缩进 JSON，失败时原样返回。
function prettyArguments(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

// countLines 返回非空文本的行数，用于在较长工具输出右上角给出轻量尺度提示。
function countLines(text: string): number {
  if (!text) return 0;
  return text.split('\n').length;
}

// StepUsage 以单行等宽排版展示单步模型名、Token、缓存命中率与费用。
function StepUsage({ usage }: { usage: TimelineUsage }) {
  const cacheRate = formatCacheRate(usage);
  const inputTitle =
    usage.input_tokens != null
      ? usage.cached_input_tokens != null
        ? `输入 ${formatNumber(usage.input_tokens)}（缓存 ${formatNumber(usage.cached_input_tokens)}）`
        : `输入 ${formatNumber(usage.input_tokens)}`
      : undefined;

  return (
    <div className="item-usage">
      <span className="u-model">{shortModel(usage.model)}</span>
      {usage.input_tokens != null ? (
        <>
          <span className="u-sep" aria-hidden="true">
            ·
          </span>
          <span title={inputTitle}>
            {`${formatCompact(usage.input_tokens)} in`}
            {cacheRate ? <span className="u-cache">{` (${cacheRate})`}</span> : null}
          </span>
        </>
      ) : null}
      {usage.output_tokens != null ? (
        <>
          <span className="u-sep" aria-hidden="true">
            ·
          </span>
          <span title={`输出 ${formatNumber(usage.output_tokens)}`}>
            {`${formatCompact(usage.output_tokens)} out`}
          </span>
        </>
      ) : null}
      {usage.cost != null ? (
        <>
          <span className="u-sep" aria-hidden="true">
            ·
          </span>
          <span className="u-cost">{formatMoney(usage.cost)}</span>
        </>
      ) : null}
    </div>
  );
}

// TurnStep 是单轮横向列表中的一项：模型回复带从 1 开始的步号，孤立工具结果不编号。
interface TurnStep {
  readonly item: TimelineItem;
  readonly stepNumber: number | null;
}

// TimelineBlock 表示按轮次切分后的顶层展示单元：一轮对话（锚点输入与横向步骤）或独立压缩摘要。
type TimelineBlock =
  | { readonly kind: 'summary'; readonly key: string; readonly item: TimelineItem }
  | {
      readonly kind: 'turn';
      readonly key: string;
      readonly anchor: TimelineItem | null;
      readonly steps: TurnStep[];
    };

// groupTurns 在原始时间升序列表上按输入锚点切分轮次，摘要独立成块，最终倒序输出使最新轮次在上、轮内步骤从左到右。
function groupTurns(items: readonly TimelineItem[], paired: ReadonlySet<string>): TimelineBlock[] {
  const blocks: TimelineBlock[] = [];
  let currentTurn: Extract<TimelineBlock, { kind: 'turn' }> | null = null;
  let assistantStepNumber = 0;

  const ensureTurn = (fallbackKey: string) => {
    if (!currentTurn) {
      currentTurn = { kind: 'turn', key: fallbackKey, anchor: null, steps: [] };
      assistantStepNumber = 0;
      blocks.push(currentTurn);
    }
    return currentTurn;
  };

  for (let index = 0; index < items.length; index++) {
    const item = items[index]!;
    if (item.role === 'tool') {
      if (item.tool_call_id && paired.has(item.tool_call_id)) continue;
      ensureTurn(item.id ?? `orphan-tool:${item.at}:${index}`).steps.push({
        item,
        stepNumber: null,
      });
      continue;
    }
    if (item.role === 'assistant') {
      const turn = ensureTurn(item.id ?? `orphan-step:${item.at}:${index}`);
      assistantStepNumber += 1;
      turn.steps.push({ item, stepNumber: assistantStepNumber });
      continue;
    }
    if (item.is_summary) {
      currentTurn = null;
      assistantStepNumber = 0;
      blocks.push({ kind: 'summary', key: item.id ?? `summary:${item.at}:${index}`, item });
      continue;
    }
    currentTurn = {
      kind: 'turn',
      key: item.id ?? `turn:${item.at}:${index}`,
      anchor: item,
      steps: [],
    };
    assistantStepNumber = 0;
    blocks.push(currentTurn);
  }

  return blocks.reverse();
}

// formatTurnSummary 汇总单轮的模型步数与累计费用，供锚点卡片右上角轻量展示。
function formatTurnSummary(steps: readonly TurnStep[]): string | null {
  let assistantSteps = 0;
  let totalCost = 0;
  let hasCost = false;
  for (const { item } of steps) {
    if (item.role !== 'assistant') continue;
    assistantSteps += 1;
    if (item.usage?.cost != null) {
      const value = Number(item.usage.cost);
      if (Number.isFinite(value)) {
        totalCost += value;
        hasCost = true;
      }
    }
  }
  if (assistantSteps === 0) return null;
  return hasCost
    ? `${assistantSteps} 步 · ${formatMoney(totalCost, true)}`
    : `${assistantSteps} 步`;
}

// TimelinePage 按轮次降序渲染单个用户的运行过程：最新轮次在上，单轮内多步模型输出从左到右横向并列。
export function TimelinePage(props: TimelineViewProps) {
  const { user, timeline } = props;
  if (!user) {
    return (
      <Empty title="选择一个账号" description="在上方选择用户账号，按时间降序查看运行过程。" />
    );
  }
  if (!timeline || timeline.key !== user) {
    return <div className="loading-card">正在读取运行过程…</div>;
  }

  const { results, paired } = pairToolResults(timeline.items);
  const blocks = groupTurns(timeline.items, paired);

  return (
    <section className="stream" aria-label="运行过程">
      {blocks.map((block) => {
        if (block.kind === 'summary') {
          return <InputNode key={block.key} item={block.item} {...props} />;
        }
        return (
          <TurnSection
            key={block.key}
            anchor={block.anchor}
            steps={block.steps}
            results={results}
            {...props}
          />
        );
      })}
      {!blocks.length ? (
        <Empty title="暂无运行记录" description="该账号在最近 30 天内没有可展示的 Trace。" />
      ) : null}
      {timeline.next_cursor ? (
        <div className="stream-more">
          <button
            type="button"
            className="load-more-btn"
            onClick={(event) => props.onLoadEarlier(event.currentTarget)}
          >
            加载更早的记录
          </button>
        </div>
      ) : null}
    </section>
  );
}

// TurnSection 将单轮触发输入与本轮按执行顺序横排的步骤卡片组合为一个清晰区块。
function TurnSection({
  anchor,
  steps,
  results,
  ...props
}: {
  anchor: TimelineItem | null;
  steps: readonly TurnStep[];
  results: Map<string | undefined, TimelineItem>;
} & TimelineViewProps) {
  const summary = formatTurnSummary(steps);

  return (
    <section className="turn">
      {anchor ? <InputNode item={anchor} turnSummary={summary} {...props} /> : null}
      {steps.length ? (
        <div className={steps.length === 1 ? 'steps-row is-single' : 'steps-row'}>
          {steps.map(({ item, stepNumber }, index) => {
            if (item.role === 'assistant' && stepNumber != null) {
              return (
                <AssistantNode
                  key={item.id ?? index}
                  item={item}
                  stepNumber={stepNumber}
                  results={results}
                  {...props}
                />
              );
            }
            return <ToolResultNode key={item.id ?? index} item={item} {...props} />;
          })}
        </div>
      ) : null}
    </section>
  );
}

// fullView 优先使用已按需加载的全文版本。
function fullView(item: TimelineItem, fullItems: ReadonlyMap<string, TimelineItem>): TimelineItem {
  return (item.id ? fullItems.get(item.id) : undefined) ?? item;
}

// LoadFullButton 在后端返回截断内容或未附签名图片时提供按条加载全文与截图的入口。
function LoadFullButton({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  if (!item.truncated || !item.id || props.fullItems.has(item.id)) return null;
  return (
    <button
      type="button"
      className="expand-link load-full-link"
      onClick={(event) => props.onLoadFull(item.id!, event.currentTarget)}
    >
      {item.image_count ? '加载全文与截图' : '加载完整内容'}
    </button>
  );
}

// TimelineFiles 在消息原位置展示用户上传或沙箱分享的文件与图片链接；图片附缩略图预览，链接缺失时降级提示。
function TimelineFiles({ item }: { item: TimelineItem }) {
  if (!item.files?.length) return null;
  return (
    <ul className="timeline-files" aria-label="附件列表">
      {item.files.map((file, index) => (
        <TimelineFileRow key={`${file.kind}:${file.name}:${file.size}:${index}`} file={file} />
      ))}
    </ul>
  );
}

// TimelineFileRow 渲染单条附件卡片：文件提供原文件名下载链接，图片同时提供新标签预览与下载。
function TimelineFileRow({ file }: { file: TimelineFile }) {
  const isImage = file.kind === 'image';
  const displayName = file.name || (isImage ? '未命名图片' : '未命名文件');
  const sizeLabel = file.size > 0 ? formatFileSize(file.size) : '';

  return (
    <li className="timeline-file">
      {isImage && file.url ? (
        <a
          className="timeline-file-thumb"
          href={file.url}
          target="_blank"
          rel="noopener noreferrer"
          title={`查看原图：${displayName}`}
          aria-label={`查看原图：${displayName}`}
        >
          <img src={file.url} alt={displayName} loading="lazy" />
        </a>
      ) : (
        <span className="timeline-file-icon" aria-hidden="true">
          {isImage ? (
            <svg viewBox="0 0 24 24" fill="none">
              <rect x="3.5" y="4.5" width="17" height="15" rx="2.2" />
              <circle cx="9" cy="10" r="1.5" />
              <path d="m4.5 16.5 4.8-4.5 3.4 3.2 2.5-2.3 4.3 3.6" />
            </svg>
          ) : (
            <svg viewBox="0 0 24 24" fill="none">
              <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Z" />
              <path d="M14 3v5h5" />
            </svg>
          )}
        </span>
      )}

      <div className="timeline-file-body">
        {file.download_url ? (
          <a
            className="timeline-file-name is-link"
            href={file.download_url}
            target="_blank"
            rel="noopener noreferrer"
            download={displayName}
            title={displayName}
          >
            {displayName}
          </a>
        ) : (
          <span className="timeline-file-name" title={displayName}>
            {displayName}
          </span>
        )}
        <div className="timeline-file-meta">
          {sizeLabel ? <span>{sizeLabel}</span> : null}
          {!file.download_url && !file.url ? (
            <span className="timeline-file-unavailable">链接暂不可用</span>
          ) : null}
        </div>
      </div>

      {file.download_url ? (
        <a
          className="timeline-file-action"
          href={file.download_url}
          target="_blank"
          rel="noopener noreferrer"
          download={displayName}
          aria-label={`下载 ${displayName}`}
        >
          下载
        </a>
      ) : null}
    </li>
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
    <p className="muted-note">{`包含 ${item.image_count} 张截图`}</p>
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

// InputNode 是用户输入、定时/外部触发与上下文压缩摘要节点的平权卡片渲染。
function InputNode({
  item,
  turnSummary,
  ...props
}: { item: TimelineItem; turnSummary?: string | null } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const triggerTitle = item.name ? triggerTitles[item.name] : undefined;
  const isUser =
    !item.is_summary && !triggerTitle && (item.sender === 'user' || item.sender === 'main');
  const title = item.is_summary
    ? item.usage?.purpose === 'hot_compact'
      ? '热压缩摘要'
      : '上下文压缩摘要'
    : triggerTitle
      ? triggerTitle
      : item.sender === 'user'
        ? '用户输入'
        : item.sender === 'main'
          ? '来自 Main'
          : item.sender === 'system'
            ? '系统通知'
            : '运行时提示';

  const cardClass = `trace-item turn-anchor${isUser ? ' is-user' : ' is-summary'}`;

  return (
    <article className={cardClass}>
      <header className="item-header">
        <div className="item-who">
          <span className="item-role">{title}</span>
          <time className="item-time">{formatTime(item.at)}</time>
        </div>
        {item.is_summary && item.usage ? (
          <StepUsage usage={item.usage} />
        ) : turnSummary ? (
          <span className="turn-meta">{turnSummary}</span>
        ) : null}
      </header>
      <div className="item-blocks">
        {view.text ? (
          <div>
            <Clampable
              storageKey={`${item.id ?? item.at}:text`}
              variant="prose"
              openState={props.openState}
            >
              <div className="prose">{view.text}</div>
            </Clampable>
          </div>
        ) : null}
        <TimelineFiles item={view} />
        <TimelineImages item={view} />
        <LoadFullButton item={item} {...props} />
      </div>
    </article>
  );
}

// AssistantNode 渲染单轮内的一步模型回复卡片：有推理则展示推理，正文与工具调用平权直展，不输出空推理噪音。
function AssistantNode({
  item,
  stepNumber,
  results,
  ...props
}: {
  item: TimelineItem;
  stepNumber: number;
  results: Map<string | undefined, TimelineItem>;
} & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const hasReasoning = view.reasoning?.state === 'text' && Boolean(view.reasoning.text?.trim());

  return (
    <article className="trace-item step-card">
      <header className="item-header step-header">
        <div className="item-who">
          <span className="item-role">{`第 ${stepNumber} 步`}</span>
          <time className="item-time">{formatTime(item.at)}</time>
        </div>
      </header>
      {item.usage ? <StepUsage usage={item.usage} /> : null}
      <div className="item-blocks">
        {hasReasoning ? (
          <div className="reasoning-block">
            <div className="block-label">推理</div>
            <Clampable
              storageKey={`${item.id ?? item.at}:reasoning`}
              variant="prose"
              openState={props.openState}
            >
              <div className="prose">{view.reasoning?.text ?? ''}</div>
            </Clampable>
          </div>
        ) : null}
        {view.text ? (
          <div>
            <Clampable
              storageKey={`${item.id ?? item.at}:text`}
              variant="prose"
              openState={props.openState}
            >
              <Markdown text={view.text} notify={props.notify} />
            </Clampable>
          </div>
        ) : null}
        {(view.tool_calls ?? []).map((toolCall) => (
          <ToolCallBlock
            key={toolCall.id}
            toolCallId={toolCall.id}
            name={toolCall.name}
            args={toolCall.arguments}
            result={results.get(toolCall.id)}
            {...props}
          />
        ))}
        <LoadFullButton item={item} {...props} />
      </div>
    </article>
  );
}

// ToolCallBlock 在模型回复卡片内以细分隔线自然衔接一次工具调用与它的参数及结果。
function ToolCallBlock({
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
  const finishedAt = result?.at;
  const formattedArgs = prettyArguments(args);
  const resultText = view?.text ?? '';
  const resultLines = countLines(resultText);

  return (
    <div className="tool-call">
      <div className="tool-header">
        <div className="tool-title-group">
          <span className="tool-name">{name}</span>
          {!result ? <span className="status-dot running">等待返回</span> : null}
          {finishedAt ? <time className="item-time">{formatTime(finishedAt)}</time> : null}
        </div>
        <div className="tool-actions">
          {toolCallId ? (
            <CopyButton label="调用 ID" value={toolCallId} notify={props.notify} />
          ) : null}
        </div>
      </div>

      <div className="tool-io">
        {formattedArgs.trim() ? (
          <div className="code-well">
            <div className="block-label">参数</div>
            <Clampable storageKey={`${toolCallId}:args`} variant="code" openState={props.openState}>
              <pre className="code-text">{formattedArgs}</pre>
            </Clampable>
          </div>
        ) : null}

        {result && view ? (
          <div className="code-well">
            <div className="block-label">
              <span>结果</span>
              {resultLines > 1 ? <span>{`${resultLines} 行`}</span> : null}
            </div>
            {resultText ? (
              <Clampable
                storageKey={`${toolCallId}:result`}
                variant="code"
                openState={props.openState}
              >
                <pre className="code-text">{resultText}</pre>
              </Clampable>
            ) : null}
            <TimelineFiles item={view} />
            <TimelineImages item={view} />
            <LoadFullButton item={result} {...props} />
          </div>
        ) : null}
      </div>
    </div>
  );
}

// ToolResultNode 是找不到对应调用卡片时单独出现的工具结果。
function ToolResultNode({ item, ...props }: { item: TimelineItem } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const resultText = view.text ?? '';
  const resultLines = countLines(resultText);

  return (
    <article className="trace-item step-card">
      <header className="item-header">
        <div className="item-who">
          <span className="item-role">工具结果</span>
          <time className="item-time">{formatTime(item.at)}</time>
        </div>
        <div className="tool-actions">
          <span className="muted-note">对应调用在更早记录中</span>
          {item.tool_call_id ? (
            <CopyButton label="调用 ID" value={item.tool_call_id} notify={props.notify} />
          ) : null}
        </div>
      </header>
      <div className="tool-io">
        <div className="code-well">
          <div className="block-label">
            <span>结果</span>
            {resultLines > 1 ? <span>{`${resultLines} 行`}</span> : null}
          </div>
          {resultText ? (
            <Clampable
              storageKey={`${item.id ?? item.at}:text`}
              variant="code"
              openState={props.openState}
            >
              <pre className="code-text">{resultText}</pre>
            </Clampable>
          ) : null}
          <TimelineFiles item={view} />
          <TimelineImages item={view} />
          <LoadFullButton item={item} {...props} />
        </div>
      </div>
    </article>
  );
}
