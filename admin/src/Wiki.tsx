// 本文件实现管理看板「Wiki」只读观测视图：展示账号级容量概览、可筛选排序的 /wiki 目录树，以及支持渲染/源码切换的只读页面阅读器。

import { useMemo, useState } from 'react';
import {
  formatCompact,
  formatFileSize,
  formatNumber,
  formatRelativeTime,
  formatTime,
  type WikiList,
  type WikiPage as WikiPageDetail,
  type WikiPageSummary,
} from './api.js';
import { Markdown } from './Markdown.js';
import { CopyButton, Empty } from './ui.js';

type SortMode = 'path' | 'updated';
type ReaderMode = 'rendered' | 'source';

interface FolderGroup {
  readonly key: string;
  readonly label: string;
  readonly pages: readonly WikiPageSummary[];
}

const wikiIndexPath = '/wiki/index.md';

// splitPathParts 提取路径相对于 /wiki/ 的目录名与文件名，供目录分组和短标签渲染复用。
function splitPathParts(fullPath: string): { readonly dir: string; readonly name: string } {
  const relative = fullPath.startsWith('/wiki/') ? fullPath.slice('/wiki/'.length) : fullPath;
  const slash = relative.lastIndexOf('/');
  if (slash < 0) {
    return { dir: '', name: relative };
  }
  return { dir: relative.slice(0, slash + 1), name: relative.slice(slash + 1) };
}

// formatShortChars 将单页字符数格式化为紧凑的 2.2k / 831 文本，便于目录树右侧扫视。
function formatShortChars(chars: number): string {
  if (chars < 1000) return String(chars);
  return `${(chars / 1000).toFixed(1)}k`;
}

// buildFolderGroups 按目录归组非总索引 Wiki 页面；按更新时间排序时改为平铺列表，避免分组打乱时间顺序。
function buildFolderGroups(pages: readonly WikiPageSummary[]): readonly FolderGroup[] {
  const groups = new Map<string, WikiPageSummary[]>();
  for (const page of pages) {
    if (page.path === wikiIndexPath) continue;
    const { dir } = splitPathParts(page.path);
    const key = dir || '(root)';
    const bucket = groups.get(key);
    if (bucket) {
      bucket.push(page);
    } else {
      groups.set(key, [page]);
    }
  }
  return [...groups.entries()].map(([key, bucket]) => ({
    key,
    label: key === '(root)' ? '/wiki/' : key,
    pages: bucket,
  }));
}

// WikiPage 渲染单用户只读个人 Wiki 观测面板：4 格顶部概览 + 左右分栏（窄屏自动切单栏）。
export function WikiPage({
  userID,
  list,
  selectedPath,
  page,
  pageLoading,
  pageError,
  onSelectPage,
  notify,
}: {
  userID: string;
  list: WikiList | null;
  selectedPath: string;
  page: WikiPageDetail | null;
  pageLoading: boolean;
  pageError: string;
  onSelectPage: (path: string) => void;
  notify: (message: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [sortMode, setSortMode] = useState<SortMode>('path');
  const [readerMode, setReaderMode] = useState<ReaderMode>('rendered');
  const [collapsedDirs, setCollapsedDirs] = useState<ReadonlySet<string>>(() => new Set());
  const [mobileShowReader, setMobileShowReader] = useState(false);

  const activeList = list && list.user_id === userID ? list : null;
  const maxChars = activeList?.max_page_chars ?? 12000;
  const warnChars = activeList?.warn_page_chars ?? 9600;

  const stats = useMemo(() => {
    const pages = activeList?.pages ?? [];
    let totalChars = 0;
    let totalBytes = 0;
    let topicCount = 0;
    let indexCount = 0;
    const warningPages: WikiPageSummary[] = [];
    let latest: WikiPageSummary | null = null;
    for (const item of pages) {
      totalChars += item.chars;
      totalBytes += item.bytes;
      if (item.path === wikiIndexPath) {
        indexCount++;
      } else {
        topicCount++;
      }
      if (item.chars >= warnChars) {
        warningPages.push(item);
      }
      if (!latest || item.updated_at > latest.updated_at) {
        latest = item;
      }
    }
    warningPages.sort((a, b) => b.chars - a.chars);
    return {
      totalCount: pages.length,
      indexCount,
      topicCount,
      totalChars,
      totalBytes,
      warningPages,
      latest,
    };
  }, [activeList, warnChars]);

  const filteredPages = useMemo(() => {
    const pages = activeList?.pages ?? [];
    const needle = query.trim().toLowerCase();
    const matched = needle
      ? pages.filter((item) => item.path.toLowerCase().includes(needle))
      : [...pages];
    if (sortMode === 'updated') {
      matched.sort((a, b) => b.updated_at.localeCompare(a.updated_at));
    } else {
      matched.sort((a, b) => {
        if (a.path === wikiIndexPath) return -1;
        if (b.path === wikiIndexPath) return 1;
        return a.path.localeCompare(b.path);
      });
    }
    return matched;
  }, [activeList, query, sortMode]);

  const indexEntry = useMemo(
    () => filteredPages.find((item) => item.path === wikiIndexPath) ?? null,
    [filteredPages],
  );
  const folderGroups = useMemo(
    () => (sortMode === 'path' ? buildFolderGroups(filteredPages) : []),
    [filteredPages, sortMode],
  );

  if (!userID) {
    return (
      <Empty
        title="选择一个账号查看个人 Wiki"
        description="从顶栏下拉框选择目标账号，即可只读浏览其 /wiki 目录结构、容量占用与最新正文。"
      />
    );
  }

  if (!activeList) {
    return (
      <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
        正在读取 Wiki 页面…
      </div>
    );
  }

  if (activeList.pages.length === 0) {
    return (
      <Empty
        title="该账号暂无 Wiki 页面"
        description="当主代理在对话中追加或本机 Dreaming 写入 /wiki 后，这里会自动展示目录树、字符占用与完整内容。"
      />
    );
  }

  function handlePickPage(path: string) {
    onSelectPage(path);
    setMobileShowReader(true);
  }

  function toggleDir(dirKey: string) {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(dirKey)) {
        next.delete(dirKey);
      } else {
        next.add(dirKey);
      }
      return next;
    });
  }

  // renderPageRow 渲染左侧树中的单条页面按钮，容量达到预警线时以琥珀色百分比提示。
  function renderPageRow(item: WikiPageSummary, indent = false) {
    const selected = item.path === selectedPath;
    const { name } = splitPathParts(item.path);
    const isIndex = item.path === wikiIndexPath;
    const isWarn = item.chars >= warnChars;
    const pct = Math.round((item.chars / maxChars) * 100);
    return (
      <button
        key={item.path}
        type="button"
        onClick={() => handlePickPage(item.path)}
        className={`relative flex w-full items-center justify-between gap-2 rounded-[8px] px-2.5 py-[7px] text-left transition-[background-color,color] duration-[120ms] motion-reduce:transition-none ${
          indent ? 'pl-4' : ''
        } ${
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
        <span className="min-w-0 flex-1">
          <span
            className={`block truncate text-[12.5px] leading-[1.35] ${selected ? 'font-medium text-ink' : 'font-normal'}`}
            title={item.path}
          >
            {name}
          </span>
          <span className="mt-[1px] block truncate font-mono text-[11px] text-ink-muted">
            {isIndex ? `总索引 · ${formatRelativeTime(item.updated_at)}` : formatRelativeTime(item.updated_at)}
          </span>
        </span>
        <span
          className={`shrink-0 rounded-[5px] px-[6px] py-[1px] font-mono text-[11px] font-medium ${
            isWarn
              ? 'bg-gold-soft text-gold-fg'
              : selected
                ? 'border border-card-border bg-surface text-ink'
                : 'bg-surface-muted text-ink-muted'
          }`}
          title={`${formatNumber(item.chars)} / ${formatNumber(maxChars)} 字（${pct}%）`}
        >
          {isWarn ? `${pct}%` : formatShortChars(item.chars)}
        </span>
      </button>
    );
  }

  const activePage = page && page.user_id === userID && page.path === selectedPath ? page : null;
  const activePercent = activePage ? Math.min(100, Math.round((activePage.chars / maxChars) * 100)) : 0;
  const activeWarn = activePage ? activePage.chars >= warnChars : false;
  const sourceLines = activePage ? activePage.content.split('\n') : [];

  return (
    <div className="space-y-3">
      {/* 4 格顶部概览指标卡 */}
      <section className="grid grid-cols-4 gap-2.5 max-[820px]:grid-cols-2">
        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">Wiki 页面</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.totalCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`总索引 ${stats.indexCount} · 主题 ${stats.topicCount}`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">总字符量</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatCompact(stats.totalChars)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`${formatFileSize(stats.totalBytes)} · 单页上限 ${formatCompact(maxChars)}`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">接近上限</div>
          <div
            className={`mt-1 text-[20px] font-semibold tracking-[-0.02em] tabular-nums ${
              stats.warningPages.length > 0 ? 'text-gold-fg' : 'text-ink'
            }`}
          >
            {`${stats.warningPages.length} 个`}
          </div>
          <div
            className="mt-0.5 truncate text-[11.5px] text-ink-muted"
            title={stats.warningPages[0]?.path}
          >
            {stats.warningPages.length > 0
              ? `≥ 80%：${splitPathParts(stats.warningPages[0].path).name}`
              : '全部页面均在安全容量内'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">最近更新</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatRelativeTime(stats.latest?.updated_at)}
          </div>
          <div
            className="mt-0.5 truncate text-[11.5px] text-ink-muted"
            title={stats.latest?.path}
          >
            {stats.latest ? splitPathParts(stats.latest.path).name : '—'}
          </div>
        </div>
      </section>

      {/* 主从双栏阅读工作区：窄屏下按 mobileShowReader 在页面树与正文间切换 */}
      <section className="grid grid-cols-[276px_minmax(0,1fr)] items-start gap-3 max-[768px]:grid-cols-1">
        {/* 左侧页面树 */}
        <aside
          className={`overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
        >
          <div className="space-y-2 border-b border-line-subtle p-2.5">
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
                placeholder="筛选路径或页面名…"
                aria-label="筛选 Wiki 页面路径"
                className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
              />
            </div>
            <div className="flex items-center justify-between px-1 text-[11.5px] text-ink-muted">
              <span className="font-mono">/wiki</span>
              <div className="inline-flex items-center gap-1" role="group" aria-label="排序方式">
                <button
                  type="button"
                  onClick={() => setSortMode('path')}
                  className={`rounded-[5px] px-1.5 py-[2px] text-[11.5px] font-medium transition-colors duration-[120ms] ${
                    sortMode === 'path'
                      ? 'bg-surface-muted text-ink'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  路径
                </button>
                <button
                  type="button"
                  onClick={() => setSortMode('updated')}
                  className={`rounded-[5px] px-1.5 py-[2px] text-[11.5px] font-medium transition-colors duration-[120ms] ${
                    sortMode === 'updated'
                      ? 'bg-surface-muted text-ink'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  最近
                </button>
              </div>
            </div>
          </div>

          <div className="max-h-[calc(100vh-290px)] space-y-0.5 overflow-y-auto p-1.5 max-[768px]:max-h-none">
            {filteredPages.length === 0 ? (
              <div className="px-3 py-8 text-center text-[12.5px] text-ink-muted">
                没有匹配的路径
              </div>
            ) : sortMode === 'updated' ? (
              filteredPages.map((item) => renderPageRow(item, false))
            ) : (
              <>
                {indexEntry ? renderPageRow(indexEntry, false) : null}
                {folderGroups.map((group) => {
                  const collapsed = collapsedDirs.has(group.key);
                  return (
                    <div key={group.key} className="pt-1">
                      <button
                        type="button"
                        onClick={() => toggleDir(group.key)}
                        aria-expanded={!collapsed}
                        className="flex w-full items-center justify-between rounded-[6px] px-2 py-1 font-mono text-[11.5px] font-medium text-ink-muted hover:bg-surface-muted/60 hover:text-ink"
                      >
                        <span className="inline-flex min-w-0 items-center gap-1 truncate">
                          <span aria-hidden="true" className="text-[10px]">
                            {collapsed ? '▸' : '▾'}
                          </span>
                          <span className="truncate">{group.label}</span>
                        </span>
                        <span className="shrink-0 pl-2 text-[11px]">{group.pages.length}</span>
                      </button>
                      {!collapsed ? (
                        <div className="mt-0.5 space-y-0.5">
                          {group.pages.map((item) => renderPageRow(item, true))}
                        </div>
                      ) : null}
                    </div>
                  );
                })}
              </>
            )}
          </div>
        </aside>

        {/* 右侧只读文档区 */}
        <article
          className={`min-w-0 overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            !mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
        >
          <div className="space-y-2 border-b border-line-subtle px-4 py-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <button
                  type="button"
                  onClick={() => setMobileShowReader(false)}
                  className="hidden h-[26px] items-center gap-1 rounded-[6px] border border-card-border px-2 text-[12px] font-medium text-ink-secondary hover:bg-surface-muted hover:text-ink max-[768px]:inline-flex"
                >
                  ← 列表
                </button>
                <span
                  className="min-w-0 truncate font-mono text-[12.5px] font-medium text-ink"
                  title={selectedPath}
                >
                  {selectedPath || '未选择页面'}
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

                {selectedPath ? (
                  <CopyButton
                    label="路径"
                    value={selectedPath}
                    notify={notify}
                    ariaLabel="复制 Wiki 页面路径"
                  />
                ) : null}
                {activePage ? (
                  <CopyButton
                    label="正文"
                    value={activePage.content}
                    notify={notify}
                    ariaLabel="复制 Wiki 页面正文"
                  />
                ) : null}
              </div>
            </div>

            {activePage ? (
              <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-ink-muted">
                <span>
                  {`更新于 ${formatTime(activePage.updated_at)}（${formatFileSize(activePage.bytes)}）`}
                </span>
                <div className="inline-flex items-center gap-2 font-mono text-[11.5px]">
                  <div className="h-[5px] w-[84px] overflow-hidden rounded-full bg-chart-track">
                    <div
                      className={`h-full rounded-full ${activeWarn ? 'bg-gold' : 'bg-chart-bar'}`}
                      style={{ width: `${activePercent}%` }}
                    />
                  </div>
                  <span className={activeWarn ? 'font-medium text-gold-fg' : ''}>
                    {`${formatNumber(activePage.chars)} / ${formatNumber(maxChars)} 字`}
                  </span>
                </div>
              </div>
            ) : null}
          </div>

          <div className="px-5 py-4">
            {pageError ? (
              <div className="rounded-[10px] bg-error-soft px-3.5 py-2.5 text-[13px] text-error">
                {pageError}
              </div>
            ) : pageLoading && !activePage ? (
              <div className="py-12 text-center text-[13px] text-ink-muted">正在读取页面内容…</div>
            ) : !activePage ? (
              <div className="py-12 text-center text-[13px] text-ink-muted">
                从左侧选择任意 Wiki 页面查看只读内容。
              </div>
            ) : readerMode === 'rendered' ? (
              <Markdown
                text={activePage.content}
                notify={notify}
                onOpenWikiPath={(target) => {
                  if (activeList.pages.some((item) => item.path === target)) {
                    handlePickPage(target);
                  } else {
                    notify(`未找到对应 Wiki 页面：${target}`);
                  }
                }}
              />
            ) : (
              <div className="overflow-x-auto rounded-[10px] border border-line bg-code-surface py-2.5 font-mono text-[12.5px] leading-[1.6] text-ink">
                <table className="w-full border-collapse">
                  <tbody>
                    {sourceLines.map((line, index) => (
                      <tr key={index}>
                        <td className="w-[1%] border-r border-line-subtle px-3 text-right align-top text-[11.5px] text-ink-muted select-none">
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
            )}
          </div>
        </article>
      </section>
    </div>
  );
}
