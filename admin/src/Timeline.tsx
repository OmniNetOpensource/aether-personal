// 本文件是管理看板的轮次降序 Trace 阅读流：轮次之间最新在上并穿插生产重新发布标记，单轮内多步模型输出横向并列，默认直展、仅超长内容截断展开。

import {
  formatCacheRate,
  formatCompact,
  formatFileSize,
  formatMoney,
  formatNumber,
  formatTime,
  shortModel,
  type Timeline,
  type TimelineDeployment,
  type TimelineFile,
  type TimelineItem,
  type TimelineUsage,
} from './api.js';
import { Markdown } from './Markdown.js';
import { Clampable, CopyButton, Empty } from './ui.js';

// 卡片骨架、头部排版与代码区共用样式常量，统一轮次锚点卡与横向步骤卡的纸面层次与响应式约束。
const traceCardBaseClass =
  'rounded-[14px] px-5 py-4 max-[640px]:rounded-md max-[640px]:px-[15px] max-[640px]:py-[14px]';
const stepCardSurfaceClass = `${traceCardBaseClass} min-w-0 border border-card-border bg-surface shadow-card`;
const stepCardMultiClass = `${stepCardSurfaceClass} flex-[1_0_360px] max-w-[560px] max-[640px]:flex-[0_0_86vw] max-[640px]:max-w-none max-[640px]:snap-start`;
const stepCardSingleClass = `${stepCardSurfaceClass} w-full flex-[0_1_780px] max-w-[780px] max-[640px]:flex-[1_1_100%] max-[640px]:max-w-none max-[640px]:snap-start`;
const itemHeaderClass = 'mb-3 flex flex-wrap items-baseline justify-between gap-3';
const itemWhoClass = 'inline-flex items-baseline gap-[10px]';
const itemRoleBaseClass = 'text-[13px] font-semibold tracking-[-0.01em]';
const itemTimeBaseClass = 'font-mono text-[11.5px] tabular-nums';
const blockLabelClass =
  'mb-[6px] flex items-center justify-between gap-2 text-[11.5px] font-medium text-ink-muted';
const toolActionsClass = 'inline-flex flex-wrap items-center gap-2';
const toolIoClass = 'flex flex-col gap-2';
const codeWellClass =
  'rounded-[10px] border border-line-subtle bg-code-surface px-[14px] py-[10px]';
const codeTextClass =
  'm-0 whitespace-pre-wrap font-mono text-[12.5px] leading-[1.6] text-ink [overflow-wrap:anywhere]';
const bashFieldsClass = `${codeTextClass} flex flex-col gap-[2px]`;
const fileNameClass = 'block truncate text-[13px] font-medium leading-[1.4] text-ink';
const mutedNoteClass = 'my-[6px] text-[12.5px] text-ink-muted';

// 后端 formatBashResult 按此顺序输出非空段，各段前有一个空行和独占一行的标签。
const bashSectionNames = ['stdout', 'stderr', 'display'];
const bashSectionSeparator = new RegExp(`\n\n\\[(${bashSectionNames.join('|')})\\]\n`);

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

// formatArguments 单独取出 Bash 脚本以保留真实换行和缩进，其他工具仍显示缩进 JSON。
function formatArguments(name: string, text: string) {
  try {
    const parsed: unknown = JSON.parse(text);
    if (
      name === 'bash' &&
      typeof parsed === 'object' &&
      parsed !== null &&
      'command' in parsed &&
      typeof parsed.command === 'string'
    ) {
      const { command, ...fields } = parsed;
      return { command, fields };
    }
    return JSON.stringify(parsed, null, 2);
  } catch {
    // 时间线首屏可能只返回参数的前一段，加载完整内容前保留原文。
    return text;
  }
}

// formatBashOutput 只缩进完整的 JSON 对象和数组，普通日志、混合输出和截断片段保持原样。
function formatBashOutput(text: string): string {
  const first = text.trimStart()[0];
  if (first !== '{' && first !== '[') return text;
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

// BashTextField 用相同的缩进展示命令、输出流和截图说明，保留文本自身的换行。
function BashTextField({ label, text }: { label: string; text: string }) {
  return (
    <div>
      <span className="text-ink-muted">{label}</span>
      <pre className="mb-1 ml-3 border-l border-line-strong pl-[10px] whitespace-pre-wrap">
        {text}
      </pre>
    </div>
  );
}

// StepUsage 以单行等宽排版展示单步模型名、Token、缓存命中率与费用。
function StepUsage({ usage, className }: { usage: TimelineUsage; className?: string }) {
  const cacheRate = formatCacheRate(usage);
  const inputTitle =
    usage.input_tokens != null
      ? usage.cached_input_tokens != null
        ? `输入 ${formatNumber(usage.input_tokens)}（缓存 ${formatNumber(usage.cached_input_tokens)}）`
        : `输入 ${formatNumber(usage.input_tokens)}`
      : undefined;

  return (
    <div
      className={`inline-flex flex-wrap items-baseline gap-[7px] font-mono text-[12px] tabular-nums text-ink-muted${className ? ` ${className}` : ''}`}
    >
      <span className="font-medium text-ink-secondary">{shortModel(usage.model)}</span>
      {usage.input_tokens != null ? (
        <>
          <span className="opacity-45" aria-hidden="true">
            ·
          </span>
          <span title={inputTitle}>
            {`${formatCompact(usage.input_tokens)} in`}
            {cacheRate ? (
              <span className="ml-1.5 inline-flex items-center rounded-full bg-gold-soft px-1.5 py-[1px] font-sans text-[10.5px] font-medium text-gold-fg">
                {cacheRate}
              </span>
            ) : null}
          </span>
        </>
      ) : null}
      {usage.output_tokens != null ? (
        <>
          <span className="opacity-45" aria-hidden="true">
            ·
          </span>
          <span title={`输出 ${formatNumber(usage.output_tokens)}`}>
            {`${formatCompact(usage.output_tokens)} out`}
          </span>
        </>
      ) : null}
      {usage.cost != null ? (
        <>
          <span className="opacity-45" aria-hidden="true">
            ·
          </span>
          <span className="font-semibold text-ink">{formatMoney(usage.cost)}</span>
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

// TimelineBlock 表示按轮次切分后的顶层展示单元：一轮对话（锚点输入与横向步骤）、独立压缩摘要，或穿插在轮次间的连续重新发布标记。
type TimelineBlock =
  | { readonly kind: 'summary'; readonly key: string; readonly item: TimelineItem }
  | {
      readonly kind: 'turn';
      readonly key: string;
      readonly anchor: TimelineItem | null;
      readonly steps: TurnStep[];
    }
  | {
      readonly kind: 'deployments';
      readonly key: string;
      readonly items: readonly TimelineDeployment[];
    };

// blockAnchorMillis 返回对话轮次或摘要块的锚定时间戳，用于将重新发布标记按时间插入对应位置。
function blockAnchorMillis(
  block: Exclude<TimelineBlock, { readonly kind: 'deployments' }>,
): number {
  const at =
    block.kind === 'summary' ? block.item.at : (block.anchor?.at ?? block.steps[0]?.item.at);
  return at ? Date.parse(at) : 0;
}

// weaveDeployments 将同时间段内的生产发布记录按降序时间织入轮次列表，相邻发布合并为紧凑分组。
function weaveDeployments(
  blocks: readonly Exclude<TimelineBlock, { readonly kind: 'deployments' }>[],
  deployments: readonly TimelineDeployment[] | undefined,
): TimelineBlock[] {
  if (!blocks.length || !deployments?.length) return [...blocks];
  const sorted = [...deployments].sort((left, right) => {
    const diff = Date.parse(right.deployed_at) - Date.parse(left.deployed_at);
    return diff !== 0 ? diff : right.id.localeCompare(left.id);
  });

  const merged: TimelineBlock[] = [];
  let cursor = 0;

  for (const block of blocks) {
    const blockTime = blockAnchorMillis(block);
    const pending: TimelineDeployment[] = [];
    while (cursor < sorted.length && Date.parse(sorted[cursor]!.deployed_at) >= blockTime) {
      pending.push(sorted[cursor]!);
      cursor += 1;
    }
    if (pending.length) {
      merged.push({
        kind: 'deployments',
        key: `deployments:${pending[0]!.id}`,
        items: pending,
      });
    }
    merged.push(block);
  }

  if (cursor < sorted.length) {
    const trailing = sorted.slice(cursor);
    merged.push({
      kind: 'deployments',
      key: `deployments:${trailing[0]!.id}`,
      items: trailing,
    });
  }

  return merged;
}

// groupTurns 在原始时间升序列表上按输入锚点切分轮次，摘要独立成块，最终倒序输出使最新轮次在上、轮内步骤从左到右。
function groupTurns(
  items: readonly TimelineItem[],
  paired: ReadonlySet<string>,
): Exclude<TimelineBlock, { readonly kind: 'deployments' }>[] {
  const blocks: Exclude<TimelineBlock, { readonly kind: 'deployments' }>[] = [];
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
    return (
      <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
        正在读取运行过程…
      </div>
    );
  }

  const { results, paired } = pairToolResults(timeline.items);
  const blocks = weaveDeployments(groupTurns(timeline.items, paired), timeline.deployments);

  return (
    <section className="flex flex-col gap-6" aria-label="运行过程">
      {blocks.map((block) => {
        if (block.kind === 'deployments') {
          return (
            <DeploymentMarkerGroup
              key={block.key}
              deployments={block.items}
              notify={props.notify}
            />
          );
        }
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
        <div className="flex justify-center pt-2 pb-1">
          <button
            type="button"
            className="h-[34px] rounded-[10px] border border-card-border bg-surface px-[16px] text-[12.5px] font-medium text-ink-secondary shadow-card transition-[background-color,color,border-color] duration-[140ms] hover:border-line-strong hover:bg-surface-muted hover:text-ink motion-reduce:transition-none"
            onClick={(event) => props.onLoadEarlier(event.currentTarget)}
          >
            加载更早的记录
          </button>
        </div>
      ) : null}
    </section>
  );
}

// DeploymentMarkerGroup 在轮次之间以轻量横向分割线展示一次或连续多次生产重新发布，窄屏自动切为两行紧凑卡片。
function DeploymentMarkerGroup({
  deployments,
  notify,
}: {
  deployments: readonly TimelineDeployment[];
  notify: (message: string) => void;
}) {
  return (
    <div className="flex w-full max-w-[780px] flex-col gap-2">
      {deployments.map((deployment) => {
        const shortSha = deployment.revision.slice(0, 7);
        const summary = deployment.summary?.trim() ?? '';
        return (
          <div
            key={deployment.id}
            className="flex w-full max-w-[780px] items-center gap-[10px]"
            role="separator"
            aria-label="重新发布"
          >
            <span className="h-px w-4 flex-none bg-line max-[640px]:hidden" aria-hidden="true" />
            <div className="inline-flex min-w-0 max-w-[calc(100%-52px)] items-center gap-2 rounded-full border border-card-border bg-surface px-3 py-[5px] shadow-card max-[640px]:flex max-[640px]:w-full max-[640px]:max-w-full max-[640px]:flex-col max-[640px]:items-start max-[640px]:gap-1 max-[640px]:rounded-[10px] max-[640px]:px-3 max-[640px]:py-2">
              <div className="inline-flex flex-none items-center gap-2 max-[640px]:gap-[6px]">
                <span className="size-[6px] flex-none rounded-full bg-gold" aria-hidden="true" />
                <span className="flex-none whitespace-nowrap text-[12px] font-medium leading-[1.4] text-ink">
                  重新发布
                </span>
                <span
                  className="flex-none select-none text-[12px] leading-[1.4] text-ink-muted opacity-45"
                  aria-hidden="true"
                >
                  ·
                </span>
                <time className="flex-none whitespace-nowrap font-mono text-[11.5px] leading-[1.4] tabular-nums text-ink-muted">
                  {formatTime(deployment.deployed_at)}
                </time>
                <span
                  className="flex-none select-none text-[12px] leading-[1.4] text-ink-muted opacity-45"
                  aria-hidden="true"
                >
                  ·
                </span>
                <CopyButton
                  label={shortSha}
                  value={deployment.revision}
                  title={`点击复制完整提交 ${deployment.revision}`}
                  ariaLabel={`复制提交 ${shortSha}`}
                  notify={notify}
                  className="flex-none whitespace-nowrap rounded-[5px] bg-source-chip-bg px-[6px] py-[1px] font-mono text-[11.5px] leading-[1.4] text-source-chip-fg transition-[background-color,color] duration-[120ms] hover:bg-source-chip-hover-bg hover:text-source-chip-hover-fg motion-reduce:transition-none"
                />
              </div>
              {summary ? (
                <span
                  className="min-w-0 truncate text-[12px] leading-[1.4] text-ink-secondary max-[640px]:w-full max-[640px]:pl-3"
                  title={summary}
                >
                  {summary}
                </span>
              ) : null}
            </div>
            <span className="h-px min-w-4 flex-1 bg-line max-[640px]:hidden" aria-hidden="true" />
          </div>
        );
      })}
    </div>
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
  const isSingle = steps.length === 1;

  return (
    <section className="flex flex-col gap-3">
      {anchor ? <InputNode item={anchor} turnSummary={summary} {...props} /> : null}
      {steps.length ? (
        <div className="scrollbar-steps flex items-start gap-3 overflow-x-auto px-[2px] pt-[2px] pb-[10px] max-[640px]:snap-x max-[640px]:snap-proximity">
          {steps.map(({ item, stepNumber }, index) => {
            if (item.role === 'assistant' && stepNumber != null) {
              return (
                <AssistantNode
                  key={item.id ?? index}
                  item={item}
                  stepNumber={stepNumber}
                  isSingle={isSingle}
                  results={results}
                  {...props}
                />
              );
            }
            return (
              <ToolResultNode key={item.id ?? index} item={item} isSingle={isSingle} {...props} />
            );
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
      className="mt-2 inline-flex items-center bg-transparent py-[2px] text-[12.5px] font-medium text-accent-text hover:underline"
      onClick={(event) => props.onLoadFull(item.id!, event.currentTarget)}
    >
      {item.image_count ? '加载全文与截图' : '加载完整内容'}
    </button>
  );
}

// TimelineFiles 在消息原位置展示用户上传或沙箱分享的文件与图片链接；图片附缩略图预览，链接缺失时降级提示。
function TimelineFiles({ item, isUser = false }: { item: TimelineItem; isUser?: boolean }) {
  if (!item.files?.length) return null;
  return (
    <ul className="mt-2 flex list-none flex-col gap-2 p-0 first:mt-0" aria-label="附件列表">
      {item.files.map((file, index) => (
        <TimelineFileRow
          key={`${file.kind}:${file.name}:${file.size}:${index}`}
          file={file}
          isUser={isUser}
        />
      ))}
    </ul>
  );
}

// TimelineFileRow 渲染单条附件卡片：文件提供原文件名下载链接，图片同时提供新标签预览与下载。
function TimelineFileRow({ file, isUser }: { file: TimelineFile; isUser: boolean }) {
  const isImage = file.kind === 'image';
  const displayName = file.name || (isImage ? '未命名图片' : '未命名文件');
  const sizeLabel = file.size > 0 ? formatFileSize(file.size) : '';

  return (
    <li
      className={`flex min-w-0 items-center gap-[10px] rounded-sm border bg-surface px-[10px] py-2 ${isUser ? 'border-user-card-border' : 'border-line'}`}
    >
      {isImage && file.url ? (
        <a
          className="block size-[38px] flex-none overflow-hidden rounded-control border border-line bg-code-surface"
          href={file.url}
          target="_blank"
          rel="noopener noreferrer"
          title={`查看原图：${displayName}`}
          aria-label={`查看原图：${displayName}`}
        >
          <img
            className="block size-full object-cover"
            src={file.url}
            alt={displayName}
            loading="lazy"
          />
        </a>
      ) : (
        <span
          className="grid size-[38px] flex-none place-items-center overflow-hidden rounded-control border border-line bg-code-surface text-ink-secondary"
          aria-hidden="true"
        >
          {isImage ? (
            <svg
              className="size-[18px] stroke-current stroke-[1.7]"
              viewBox="0 0 24 24"
              fill="none"
              strokeLinecap="round"
              strokeLinejoin="round"
            >
              <rect x="3.5" y="4.5" width="17" height="15" rx="2.2" />
              <circle cx="9" cy="10" r="1.5" />
              <path d="m4.5 16.5 4.8-4.5 3.4 3.2 2.5-2.3 4.3 3.6" />
            </svg>
          ) : (
            <svg
              className="size-[18px] stroke-current stroke-[1.7]"
              viewBox="0 0 24 24"
              fill="none"
              strokeLinecap="round"
              strokeLinejoin="round"
            >
              <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Z" />
              <path d="M14 3v5h5" />
            </svg>
          )}
        </span>
      )}

      <div className="min-w-0 flex-1">
        {file.download_url ? (
          <a
            className={`${fileNameClass} hover:text-accent-text hover:underline hover:underline-offset-[0.16em]`}
            href={file.download_url}
            target="_blank"
            rel="noopener noreferrer"
            download={displayName}
            title={displayName}
          >
            {displayName}
          </a>
        ) : (
          <span className={fileNameClass} title={displayName}>
            {displayName}
          </span>
        )}
        <div className="mt-[2px] flex flex-wrap items-center gap-2 font-mono text-[11.5px] tabular-nums text-ink-muted">
          {sizeLabel ? <span>{sizeLabel}</span> : null}
          {!file.download_url && !file.url ? (
            <span className="text-error">链接暂不可用</span>
          ) : null}
        </div>
      </div>

      {file.download_url ? (
        <a
          className="flex-none whitespace-nowrap rounded-control border border-line bg-code-surface px-[10px] py-[5px] text-[12px] font-medium leading-[1.3] text-accent-text transition-[background-color,border-color] duration-[140ms] hover:border-line-strong hover:bg-surface-muted motion-reduce:transition-none"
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
    <div className="mt-2 flex flex-wrap gap-[10px]">
      {item.images.map((url) => (
        <img
          key={url}
          className="max-w-[min(100%,520px)] rounded-sm border border-line"
          src={url}
          alt="截图"
        />
      ))}
    </div>
  ) : item.image_count ? (
    <p className={mutedNoteClass}>{`包含 ${item.image_count} 张截图`}</p>
  ) : null;
}

// triggerTitles 区分落库的定时触发、外部消息汇总，以及历史保留的触发节点名称。
const triggerTitles: Record<string, string> = {
  subagent_event: 'Subagent 回报',
  schedule_event: '定时任务触发',
  collector_digest: '外部消息汇总触发',
  credential_event: '账号凭据回应',
  form_event: '表单填写回应',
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

  const cardClass = isUser
    ? `${traceCardBaseClass} w-full max-w-[780px] border border-user-card-border bg-user-card text-user-text shadow-card`
    : `${traceCardBaseClass} w-full max-w-[780px] border border-dashed border-line-strong bg-code-surface shadow-none`;
  const metaToneClass = isUser ? 'text-ink-secondary' : 'text-ink-muted';
  const copyTarget = item.is_summary
    ? item.step_id
      ? { label: '步骤 ID', value: item.step_id }
      : null
    : item.id
      ? { label: '消息 ID', value: item.id }
      : null;

  return (
    <article className={cardClass}>
      <header className={itemHeaderClass}>
        <div className={itemWhoClass}>
          <span
            className={`${itemRoleBaseClass} ${isUser ? 'text-user-text' : 'text-ink-secondary'}`}
          >
            {title}
          </span>
          <time className={`${itemTimeBaseClass} ${metaToneClass}`}>{formatTime(item.at)}</time>
        </div>
        {(item.is_summary && item.usage) || turnSummary || copyTarget ? (
          <div className={toolActionsClass}>
            {item.is_summary && item.usage ? (
              <StepUsage usage={item.usage} />
            ) : turnSummary ? (
              <span className={`${itemTimeBaseClass} ${metaToneClass}`}>{turnSummary}</span>
            ) : null}
            {copyTarget ? (
              <CopyButton label={copyTarget.label} value={copyTarget.value} notify={props.notify} />
            ) : null}
          </div>
        ) : null}
      </header>
      <div className="flex flex-col gap-[14px]">
        {view.text ? (
          <div>
            <Clampable
              storageKey={`${item.id ?? item.at}:text`}
              variant="prose"
              openState={props.openState}
            >
              <div
                className={`whitespace-pre-wrap text-[14.5px] leading-[1.68] [overflow-wrap:anywhere] ${isUser ? 'text-user-text' : 'text-ink'}`}
              >
                {view.text}
              </div>
            </Clampable>
          </div>
        ) : null}
        <TimelineFiles item={view} isUser={isUser} />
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
  isSingle,
  results,
  ...props
}: {
  item: TimelineItem;
  stepNumber: number;
  isSingle: boolean;
  results: Map<string | undefined, TimelineItem>;
} & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const hasReasoning = view.reasoning?.state === 'text' && Boolean(view.reasoning.text?.trim());

  return (
    <article className={isSingle ? stepCardSingleClass : stepCardMultiClass}>
      <header className="mb-[6px] flex flex-wrap items-baseline justify-between gap-3">
        <div className={itemWhoClass}>
          <span className={`${itemRoleBaseClass} text-accent-text`}>{`第 ${stepNumber} 步`}</span>
          <time className={`${itemTimeBaseClass} text-ink-muted`}>{formatTime(item.at)}</time>
        </div>
        {item.step_id ? (
          <div className={toolActionsClass}>
            <CopyButton label="步骤 ID" value={item.step_id} notify={props.notify} />
          </div>
        ) : null}
      </header>
      {item.usage ? <StepUsage usage={item.usage} className="mb-3" /> : null}
      <div className="flex flex-col gap-[14px]">
        {hasReasoning ? (
          <div className="rounded-[10px] border border-line-subtle bg-code-surface px-[14px] py-[11px]">
            <div className={blockLabelClass}>推理</div>
            <Clampable
              storageKey={`${item.id ?? item.at}:reasoning`}
              variant="prose"
              openState={props.openState}
            >
              <div className="whitespace-pre-wrap text-[13.5px] leading-[1.65] text-ink-secondary [overflow-wrap:anywhere]">
                {view.reasoning?.text ?? ''}
              </div>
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
  const finishedAt = result?.at;
  const formattedArgs = formatArguments(name, args);

  return (
    <div className="border-t border-line-subtle pt-[14px] first:border-t-0 first:pt-0">
      <div className="mb-[10px] flex flex-wrap items-center justify-between gap-[10px]">
        <div className="flex flex-wrap items-center gap-[9px]">
          <span className="font-mono text-[13px] font-semibold text-accent-text">{name}</span>
          {!result ? (
            <span className="inline-flex items-center gap-[5px] text-[12px] font-medium text-warning">
              <span
                className="size-[6px] rounded-full bg-current animate-admin-pulse motion-reduce:animate-none"
                aria-hidden="true"
              />
              等待返回
            </span>
          ) : null}
          {finishedAt ? (
            <time className={`${itemTimeBaseClass} text-ink-muted`}>{formatTime(finishedAt)}</time>
          ) : null}
        </div>
        <div className={toolActionsClass}>
          {toolCallId ? (
            <CopyButton label="调用 ID" value={toolCallId} notify={props.notify} />
          ) : null}
        </div>
      </div>

      <div className={toolIoClass}>
        {args.trim() ? (
          <div className={codeWellClass}>
            <div className={blockLabelClass}>
              <span>参数</span>
              {typeof formattedArgs !== 'string' ? (
                <CopyButton
                  label="复制 JSON"
                  value={args}
                  notify={props.notify}
                  title="复制原始参数 JSON"
                  ariaLabel="复制原始参数 JSON"
                />
              ) : null}
            </div>
            <Clampable storageKey={`${toolCallId}:args`} variant="code" openState={props.openState}>
              {typeof formattedArgs === 'string' ? (
                <pre className={codeTextClass}>{formattedArgs}</pre>
              ) : (
                <div className={bashFieldsClass}>
                  <BashTextField label="command" text={formattedArgs.command} />
                  {Object.entries(formattedArgs.fields).map(([key, value]) => (
                    <div key={key}>
                      <span className="text-ink-muted">{key}: </span>
                      {typeof value === 'string' ? value : JSON.stringify(value)}
                    </div>
                  ))}
                </div>
              )}
            </Clampable>
          </div>
        ) : null}

        {result ? (
          <ToolResultBlock
            item={result}
            name={name}
            storageKey={`${toolCallId}:result`}
            {...props}
          />
        ) : null}
      </div>
    </div>
  );
}

// ToolResultBlock 统一展示配对和独立的工具结果，只对明确属于 Bash 的回执做分段和原文复制。
function ToolResultBlock({
  item,
  name,
  storageKey,
  ...props
}: { item: TimelineItem; name?: string; storageKey: string } & TimelineViewProps) {
  const view = fullView(item, props.fullItems);
  const text = view.text ?? '';
  const lines = text.split('\n').length;
  const isBash = name === 'bash';

  // split 的捕获组让标签和正文交替出现。标签重复或乱序意味着日志里也含有分隔符，直接保留原文。
  const [status, ...sections] = isBash ? text.split(bashSectionSeparator) : [];
  const labels = sections.filter((_, index) => index % 2 === 0);
  const inOrder = labels.every(
    (label, index) =>
      index === 0 || bashSectionNames.indexOf(label) > bashSectionNames.indexOf(labels[index - 1]),
  );
  const exitCode = status?.match(/^exit_code: (-?\d+)$/)?.[1];
  const hasSections =
    inOrder && (exitCode !== undefined || status?.startsWith('Command timed out '));

  return (
    <div className={codeWellClass}>
      <div className={blockLabelClass}>
        <span>结果</span>
        {isBash && text && !view.truncated ? (
          <div className={toolActionsClass}>
            {lines > 1 ? <span>{`原文 ${lines} 行`}</span> : null}
            <CopyButton
              label="复制"
              value={text}
              notify={props.notify}
              title="复制结果原文"
              ariaLabel="复制结果原文"
            />
          </div>
        ) : lines > 1 ? (
          <span>{`${lines} 行`}</span>
        ) : null}
      </div>
      {text ? (
        <Clampable storageKey={storageKey} variant="code" openState={props.openState}>
          {hasSections ? (
            <div className={bashFieldsClass}>
              {exitCode !== undefined ? (
                <div>
                  <span className="text-ink-muted">exit_code: </span>
                  {exitCode}
                </div>
              ) : (
                <div>{status}</div>
              )}
              {labels.map((label, index) => {
                const output = sections[index * 2 + 1];
                return (
                  <BashTextField
                    key={label}
                    label={label}
                    text={label === 'display' ? output : formatBashOutput(output)}
                  />
                );
              })}
            </div>
          ) : (
            <pre className={codeTextClass}>{isBash ? formatBashOutput(text) : text}</pre>
          )}
        </Clampable>
      ) : null}
      <TimelineFiles item={view} />
      <TimelineImages item={view} />
      <LoadFullButton item={item} {...props} />
    </div>
  );
}

// ToolResultNode 是找不到对应调用卡片时单独出现的工具结果。
function ToolResultNode({
  item,
  isSingle,
  ...props
}: { item: TimelineItem; isSingle: boolean } & TimelineViewProps) {
  return (
    <article className={isSingle ? stepCardSingleClass : stepCardMultiClass}>
      <header className={itemHeaderClass}>
        <div className={itemWhoClass}>
          <span className={`${itemRoleBaseClass} text-accent-text`}>工具结果</span>
          <time className={`${itemTimeBaseClass} text-ink-muted`}>{formatTime(item.at)}</time>
        </div>
        <div className={toolActionsClass}>
          <span className={mutedNoteClass}>对应调用在更早记录中</span>
          {item.tool_call_id ? (
            <CopyButton label="调用 ID" value={item.tool_call_id} notify={props.notify} />
          ) : null}
        </div>
      </header>
      <div className={toolIoClass}>
        <ToolResultBlock
          item={item}
          name={item.name}
          storageKey={`${item.id ?? item.at}:text`}
          {...props}
        />
      </div>
    </article>
  );
}
