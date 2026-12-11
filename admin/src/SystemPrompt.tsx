// 本文件实现管理看板「系统提示词」只读观测视图：展示当前视角下的提示词体量与开关概览、可筛选的分区导航，以及支持渲染/源码切换的只读阅读器。

import { useMemo, useState } from 'react';
import {
  formatCompact,
  formatFileSize,
  formatNumber,
  type AdminPromptSection,
  type AdminSystemPrompt,
} from './api.js';
import { Markdown } from './Markdown.js';
import { CopyButton } from './ui.js';

type ReaderMode = 'rendered' | 'source';

// NavEntry 统一表示左侧导航中的“完整生效正文”、单个 Main 分区或运行时辅助提示词。
interface NavEntry {
  readonly id: string;
  readonly group: 'main' | 'aux';
  readonly key: string;
  readonly title: string;
  readonly description: string;
  readonly meta: string;
  readonly active: boolean;
  readonly pill: string;
  readonly text: string;
  readonly chars: number;
  readonly bytes: number;
  readonly lines: number;
}

const fullEntryID = '__full__';

// formatShortChars 将分区字符数格式化为紧凑的 2.1k / 388 文本，便于左侧导航扫视。
function formatShortChars(chars: number): string {
  if (chars < 1000) return String(chars);
  return `${(chars / 1000).toFixed(1)}k`;
}

// formatMarkdownPreview 在渲染模式下把裸 <available_skills> 转为行内代码，避免被 rehype-sanitize 当未知标签剥除；源码与复制始终保持原字节。
function formatMarkdownPreview(text: string): string {
  return text.replaceAll('<available_skills>', '`<available_skills>`');
}

// PromptBody 按分区类型选择合适渲染方式：XML 索引块原样走等宽代码区，其余自然语言与 OpenUI 规则走 Markdown 渲染。
function PromptBody({
  sectionKey,
  text,
  notify,
}: {
  sectionKey: string;
  text: string;
  notify: (message: string) => void;
}) {
  if (!text) {
    return (
      <div className="py-8 text-center text-[12.5px] text-ink-muted">
        当前视角下该分区内容为空。
      </div>
    );
  }
  if (sectionKey === 'available_skills') {
    return (
      <pre className="m-0 overflow-x-auto rounded-[10px] border border-line bg-code-surface px-3.5 py-2.5 font-mono text-[12px] leading-[1.6] whitespace-pre-wrap text-ink [overflow-wrap:anywhere]">
        {text}
      </pre>
    );
  }
  return <Markdown text={formatMarkdownPreview(text)} notify={notify} />;
}

// SystemPromptPage 渲染系统提示词只读观测面板：4 格顶部概览 + 左右双栏（窄屏自动切单栏）。
export function SystemPromptPage({
  data,
  notify,
}: {
  data: AdminSystemPrompt;
  notify: (message: string) => void;
}) {
  const [selectedID, setSelectedID] = useState(fullEntryID);
  const [query, setQuery] = useState('');
  const [readerMode, setReaderMode] = useState<ReaderMode>('rendered');
  const [mobileShowReader, setMobileShowReader] = useState(false);

  const totalSkills = data.builtin_skills_count + data.personal_skills_count;
  const activeConditionCount = (data.has_collector ? 1 : 0) + (data.has_archived_history ? 1 : 0);
  const activeSectionCount = useMemo(
    () => data.sections.filter((item) => item.active).length,
    [data.sections],
  );

  // 将“完整生效正文”、各 Main 分区与运行时辅助提示词组装为统一的导航条目列表。
  const entries = useMemo<readonly NavEntry[]>(() => {
    const fullEntry: NavEntry = {
      id: fullEntryID,
      group: 'main',
      key: 'system_instructions',
      title: '完整生效正文',
      description: '真实写入模型 system 槽位的完整前缀文本',
      meta: `${activeSectionCount} 个分区已拼装`,
      active: true,
      pill: formatShortChars(data.full_chars),
      text: data.full_text,
      chars: data.full_chars,
      bytes: data.full_bytes,
      lines: data.full_lines,
    };
    const toEntry = (item: AdminPromptSection): NavEntry => ({
      id: `${item.group}:${item.key}`,
      group: item.group,
      key: item.key,
      title: item.title,
      description: item.description,
      meta: item.meta,
      active: item.active,
      pill: item.key === 'available_skills' ? `${totalSkills} 项` : formatShortChars(item.chars),
      text: item.text,
      chars: item.chars,
      bytes: item.bytes,
      lines: item.lines,
    });
    return [fullEntry, ...data.sections.map(toEntry), ...data.auxiliary.map(toEntry)];
  }, [activeSectionCount, data, totalSkills]);

  const filteredEntries = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return entries;
    return entries.filter(
      (item) =>
        item.title.toLowerCase().includes(needle) ||
        item.key.toLowerCase().includes(needle) ||
        item.meta.toLowerCase().includes(needle),
    );
  }, [entries, query]);

  const mainEntries = useMemo(
    () => filteredEntries.filter((item) => item.group === 'main'),
    [filteredEntries],
  );
  const auxEntries = useMemo(
    () => filteredEntries.filter((item) => item.group === 'aux'),
    [filteredEntries],
  );

  const activeEntry = entries.find((item) => item.id === selectedID) ?? entries[0];
  const sourceLines = useMemo(
    () => (activeEntry.text ? activeEntry.text.split('\n') : []),
    [activeEntry.text],
  );
  const activeSections = useMemo(
    () => data.sections.filter((section) => section.active),
    [data.sections],
  );

  function handlePickEntry(id: string) {
    setSelectedID(id);
    setMobileShowReader(true);
  }

  // renderNavItem 渲染左侧导航栏单条按钮，当前选中项左侧以琥珀色竖条标示，未生效条件分区柔和降透明度。
  function renderNavItem(item: NavEntry) {
    const selected = item.id === activeEntry.id;
    return (
      <button
        key={item.id}
        type="button"
        onClick={() => handlePickEntry(item.id)}
        className={`relative flex w-full items-center justify-between gap-2 rounded-[8px] px-2.5 py-[7px] text-left transition-[background-color,color] duration-[120ms] motion-reduce:transition-none ${
          selected
            ? 'bg-surface-muted text-ink'
            : 'bg-transparent text-ink-secondary hover:bg-surface-muted/70 hover:text-ink'
        } ${!item.active ? 'opacity-65' : ''}`}
      >
        {selected ? (
          <span
            aria-hidden="true"
            className="absolute top-[7px] bottom-[7px] left-[2px] w-[2.5px] rounded-full bg-gold"
          />
        ) : null}
        <span className="min-w-0 flex-1">
          <span
            className={`block truncate text-[12.5px] leading-[1.35] ${
              selected ? 'font-medium text-ink' : 'font-normal'
            }`}
            title={item.title}
          >
            {item.title}
          </span>
          <span className="mt-[1px] block truncate font-mono text-[11px] text-ink-muted">
            {item.meta}
          </span>
        </span>
        <span
          className={`shrink-0 rounded-[5px] px-[6px] py-[1px] font-mono text-[11px] font-medium ${
            selected
              ? 'border border-card-border bg-surface text-ink'
              : item.id === fullEntryID
                ? 'bg-gold-soft text-gold-fg'
                : 'bg-surface-muted text-ink-muted'
          }`}
        >
          {item.pill}
        </span>
      </button>
    );
  }

  const fullPerspectiveNotice = data.user_id
    ? `当前为账号 ${data.username} 的实时生效前缀：外部采集${data.has_collector ? '已注入' : '未注入'}，归档历史检索${data.has_archived_history ? '已注入' : '未注入'}，末尾包含 ${formatNumber(totalSkills)} 项启用中的 Skills 索引。`
    : '当前为默认基础版：未选定账号时不含个人采集开关、归档历史分区与个人 Skills；从顶栏选择账号可查看该账号真实生效全文。';

  return (
    <div className="space-y-3">
      {/* 4 格顶部概览指标卡 */}
      <section className="grid grid-cols-4 gap-2.5 max-[820px]:grid-cols-2">
        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">提示词总长</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {`${formatCompact(data.full_chars)} 字`}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`${formatFileSize(data.full_bytes)} · ${formatNumber(data.full_lines)} 行`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">当前视角</div>
          <div
            className="mt-1 truncate text-[20px] font-semibold tracking-[-0.02em] text-ink"
            title={data.username || '默认基础版'}
          >
            {data.username || '默认基础版'}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {data.user_id ? '账号实时生效版' : '不含个人开关与个人 Skills'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">条件分区</div>
          <div
            className={`mt-1 text-[20px] font-semibold tracking-[-0.02em] tabular-nums ${
              activeConditionCount > 0 ? 'text-gold-fg' : 'text-ink'
            }`}
          >
            {`${activeConditionCount} / 2 已注入`}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`外部采集 ${data.has_collector ? '开' : '关'} · 归档历史 ${data.has_archived_history ? '开' : '关'}`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">生效 Skills</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {`${formatNumber(totalSkills)} 项`}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {data.user_id
              ? `内置 ${data.builtin_skills_count} · 个人 ${data.personal_skills_count}`
              : '仅含内置默认启用项'}
          </div>
        </div>
      </section>

      {/* 主从双栏阅读工作区：窄屏下按 mobileShowReader 在分区目录与正文间切换 */}
      <section className="grid grid-cols-[276px_minmax(0,1fr)] items-start gap-3 max-[768px]:grid-cols-1">
        {/* 左侧分区与辅助提示词目录 */}
        <aside
          className={`overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
          aria-label="系统提示词分区"
        >
          <div className="border-b border-line-subtle p-2.5">
            <div className="relative flex items-center">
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
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                placeholder="筛选分区或提示词…"
                aria-label="筛选系统提示词分区"
                className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
              />
            </div>
          </div>

          <div className="max-h-[calc(100vh-260px)] space-y-0.5 overflow-y-auto p-1.5 max-[768px]:max-h-none">
            {filteredEntries.length === 0 ? (
              <div className="px-3 py-8 text-center text-[12.5px] text-ink-muted">
                没有匹配的分区
              </div>
            ) : (
              <>
                {mainEntries.length > 0 ? (
                  <>
                    <div className="flex items-center justify-between px-2 pt-1 pb-1 text-[11.5px] font-medium text-ink-muted">
                      <span>Main 系统提示词</span>
                      <span className="font-mono text-[11px]">{mainEntries.length}</span>
                    </div>
                    {mainEntries.map(renderNavItem)}
                  </>
                ) : null}

                {auxEntries.length > 0 ? (
                  <>
                    {mainEntries.length > 0 ? (
                      <div className="mx-1 my-1.5 border-t border-line-subtle" />
                    ) : null}
                    <div className="flex items-center justify-between px-2 pt-1 pb-1 text-[11.5px] font-medium text-ink-muted">
                      <span>运行时辅助提示词</span>
                      <span className="font-mono text-[11px]">{auxEntries.length}</span>
                    </div>
                    {auxEntries.map(renderNavItem)}
                  </>
                ) : null}
              </>
            )}
          </div>
        </aside>

        {/* 右侧只读文档阅读器 */}
        <article
          className={`min-w-0 overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            !mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
          aria-label="提示词详情"
        >
          <div className="space-y-2 border-b border-line-subtle px-4 py-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => setMobileShowReader(false)}
                  className="hidden h-[26px] items-center gap-1 rounded-[6px] border border-card-border px-2 text-[12px] font-medium text-ink-secondary hover:bg-surface-muted hover:text-ink max-[768px]:inline-flex"
                >
                  ← 列表
                </button>
                <span className="min-w-0 truncate text-[14px] font-semibold text-ink">
                  {activeEntry.title}
                </span>
                <span
                  className={`rounded-[5px] px-[6px] py-[1px] text-[11px] font-medium ${
                    activeEntry.active
                      ? 'bg-gold-soft text-gold-fg'
                      : 'bg-surface-muted text-ink-muted'
                  }`}
                >
                  {activeEntry.active ? '已注入' : '当前未注入'}
                </span>
              </div>

              <div className="inline-flex shrink-0 items-center gap-1.5">
                <div
                  className="inline-flex h-[28px] items-center gap-[2px] rounded-[8px] border border-card-border bg-tab-track p-[2px]"
                  role="group"
                  aria-label="阅读模式"
                >
                  <button
                    type="button"
                    aria-pressed={readerMode === 'rendered'}
                    onClick={() => setReaderMode('rendered')}
                    className={`h-[22px] rounded-[6px] px-2 text-[11.5px] font-medium transition-colors duration-[120ms] ${
                      readerMode === 'rendered'
                        ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                        : 'text-ink-muted hover:text-ink'
                    }`}
                  >
                    渲染
                  </button>
                  <button
                    type="button"
                    aria-pressed={readerMode === 'source'}
                    onClick={() => setReaderMode('source')}
                    className={`h-[22px] rounded-[6px] px-2 text-[11.5px] font-medium transition-colors duration-[120ms] ${
                      readerMode === 'source'
                        ? 'bg-tab-active-bg text-tab-active-fg shadow-tab-active'
                        : 'text-ink-muted hover:text-ink'
                    }`}
                  >
                    源码
                  </button>
                </div>

                {activeEntry.text ? (
                  <CopyButton
                    label="正文"
                    value={activeEntry.text}
                    notify={notify}
                    ariaLabel="复制提示词正文"
                  />
                ) : null}
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-ink-muted">
              <span className="min-w-0">
                <code className="font-mono text-[11.5px] text-ink-secondary">
                  {activeEntry.key}
                </code>
                {` · ${activeEntry.description}`}
              </span>
              <span className="shrink-0 font-mono text-[11.5px] tabular-nums">
                {`${formatNumber(activeEntry.chars)} 字 · ${formatNumber(activeEntry.lines)} 行`}
              </span>
            </div>
          </div>

          <div className="space-y-4 px-5 py-4">
            {readerMode === 'source' ? (
              sourceLines.length === 0 ? (
                <div className="py-12 text-center text-[13px] text-ink-muted">
                  当前视角下该分区内容为空。
                </div>
              ) : (
                <div className="overflow-x-auto rounded-[10px] border border-line bg-code-surface py-2.5 font-mono text-[12.5px] leading-[1.6] text-ink">
                  <table className="w-full border-collapse">
                    <tbody>
                      {sourceLines.map((line, index) => (
                        <tr key={index}>
                          <td className="w-[1%] border-r border-line-subtle px-3 text-right align-top text-[11.5px] text-ink-muted select-none tabular-nums">
                            {index + 1}
                          </td>
                          <td className="px-3.5 whitespace-pre-wrap [overflow-wrap:anywhere]">
                            {line || ' '}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )
            ) : activeEntry.id === fullEntryID ? (
              <>
                <div className="rounded-[10px] bg-surface-muted px-3.5 py-2.5 text-[12.5px] leading-[1.6] text-ink-secondary">
                  {fullPerspectiveNotice}
                </div>
                <div className="divide-y divide-line-subtle">
                  {activeSections.map((section) => (
                    <section key={section.key} className="py-4 first:pt-0 last:pb-0">
                      <div className="mb-2 flex items-center justify-between gap-2">
                        <div className="inline-flex items-baseline gap-2">
                          <span className="text-[12.5px] font-semibold text-ink">
                            {section.title}
                          </span>
                          <span className="font-mono text-[11.5px] text-ink-muted">
                            {section.key}
                          </span>
                        </div>
                        <span className="font-mono text-[11.5px] text-ink-muted tabular-nums">
                          {section.key === 'available_skills'
                            ? `${totalSkills} 项`
                            : `${formatNumber(section.chars)} 字`}
                        </span>
                      </div>
                      <PromptBody sectionKey={section.key} text={section.text} notify={notify} />
                    </section>
                  ))}
                </div>
              </>
            ) : (
              <>
                {!activeEntry.active ? (
                  <div className="rounded-[10px] bg-surface-muted px-3.5 py-2.5 text-[12.5px] leading-[1.6] text-ink-secondary">
                    该条件分区当前尚未对所选视角注入，下方为原文以供查阅。
                  </div>
                ) : null}
                <PromptBody sectionKey={activeEntry.key} text={activeEntry.text} notify={notify} />
              </>
            )}
          </div>
        </article>
      </section>
    </div>
  );
}
