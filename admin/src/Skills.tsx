// 本文件实现管理看板「Skills」只读观测视图：按所选账号展示内置与个人 Skills 统计概览、可筛选搜索列表，以及支持渲染/源码切换的详情阅读器。

import { useMemo, useState } from 'react';
import {
  formatNumber,
  formatRelativeTime,
  formatTime,
  type AdminSkillList,
  type SkillDetail,
  type SkillSummary,
} from './api.js';
import { Markdown } from './Markdown.js';
import { CopyButton, Empty } from './ui.js';

type FilterKind = 'all' | 'personal' | 'builtin' | 'disabled';
type ReaderMode = 'rendered' | 'source';

// SkillsPage 渲染单用户视角的只读 Skills 观测面板：4 格顶部概览 + 左右双栏（窄屏自动切单栏）。
export function SkillsPage({
  userID,
  list,
  selectedSlug,
  detail,
  detailLoading,
  detailError,
  onSelectSkill,
  notify,
}: {
  userID: string;
  list: AdminSkillList | null;
  selectedSlug: string;
  detail: SkillDetail | null;
  detailLoading: boolean;
  detailError: string;
  onSelectSkill: (slug: string) => void;
  notify: (message: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [readerMode, setReaderMode] = useState<ReaderMode>('rendered');
  const [mobileShowReader, setMobileShowReader] = useState(false);

  const stats = useMemo(() => {
    const items = list?.skills ?? [];
    let enabledCount = 0;
    let personalCount = 0;
    let builtinCount = 0;
    let disabledCount = 0;
    for (const item of items) {
      if (item.enabled) enabledCount++;
      else disabledCount++;
      if (item.source === 'personal') personalCount++;
      else builtinCount++;
    }
    return {
      totalCount: items.length,
      enabledCount,
      personalCount,
      builtinCount,
      disabledCount,
    };
  }, [list]);

  const filteredSkills = useMemo(() => {
    const items = list?.skills ?? [];
    const needle = query.trim().toLowerCase();
    return items.filter((item) => {
      if (filterKind === 'personal' && item.source !== 'personal') return false;
      if (filterKind === 'builtin' && item.source !== 'builtin') return false;
      if (filterKind === 'disabled' && item.enabled) return false;
      if (!needle) return true;
      return (
        item.slug.toLowerCase().includes(needle) ||
        item.name.toLowerCase().includes(needle) ||
        item.description.toLowerCase().includes(needle)
      );
    });
  }, [list, filterKind, query]);

  if (!userID) {
    return (
      <Empty
        title="选择一个账号查看 Skills"
        description="从顶栏下拉框选择目标账号，即可只读查看该账号当前生效的内置与个人 Skills 规范。"
      />
    );
  }

  if (!list) {
    return (
      <div className="grid min-h-[180px] place-items-center rounded-[14px] border border-card-border bg-surface text-[13.5px] text-ink-muted shadow-card">
        正在读取 Skills…
      </div>
    );
  }

  if (list.skills.length === 0) {
    return (
      <Empty
        title="该账号暂无可用 Skill"
        description="当前没有可见的内置或个人 Skill 记录。"
      />
    );
  }

  const activeSummary: SkillSummary | null =
    list.skills.find((item) => item.slug === selectedSlug) ?? null;
  const activeDetail = detail && detail.slug === selectedSlug ? detail : null;
  const sourceLines = activeDetail ? activeDetail.content.split('\n') : [];

  function handlePickSkill(slug: string) {
    onSelectSkill(slug);
    setMobileShowReader(true);
  }

  const filterTabs: readonly { readonly id: FilterKind; readonly label: string }[] = [
    { id: 'all', label: `全部 ${stats.totalCount}` },
    { id: 'personal', label: `个人 ${stats.personalCount}` },
    { id: 'builtin', label: `内置 ${stats.builtinCount}` },
    { id: 'disabled', label: `停用 ${stats.disabledCount}` },
  ];

  return (
    <div className="space-y-3">
      {/* 4 格顶部概览指标卡 */}
      <section className="grid grid-cols-4 gap-2.5 max-[820px]:grid-cols-2">
        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">生效中</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.enabledCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {`共 ${formatNumber(stats.totalCount)} 项 · 写入 <available_skills>`}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">个人 Skill</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.personalCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {stats.personalCount > 0 ? '保存在数据库 user_skills' : '该账号尚未创建个人 Skill'}
          </div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">内置 Skill</div>
          <div className="mt-1 text-[20px] font-semibold tracking-[-0.02em] text-ink tabular-nums">
            {formatNumber(stats.builtinCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">随后端二进制内置</div>
        </div>

        <div className="rounded-[12px] border border-card-border bg-surface px-3.5 py-3 shadow-card">
          <div className="text-[12px] font-medium text-ink-muted">已停用</div>
          <div
            className={`mt-1 text-[20px] font-semibold tracking-[-0.02em] tabular-nums ${
              stats.disabledCount > 0 ? 'text-gold-fg' : 'text-ink'
            }`}
          >
            {formatNumber(stats.disabledCount)}
          </div>
          <div className="mt-0.5 truncate text-[11.5px] text-ink-muted">
            {stats.disabledCount > 0 ? '停用项不会注入系统提示词' : '全部 Skill 当前均处于启用态'}
          </div>
        </div>
      </section>

      {/* 主从双栏阅读工作区：窄屏下按 mobileShowReader 在列表与正文间切换 */}
      <section className="grid grid-cols-[276px_minmax(0,1fr)] items-start gap-3 max-[768px]:grid-cols-1">
        {/* 左侧 Skills 清单 */}
        <aside
          className={`overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
          aria-label="Skills 列表"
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
                placeholder="筛选名称、slug 或说明…"
                aria-label="筛选 Skills"
                className="h-[32px] w-full rounded-[8px] border border-card-border bg-surface-muted pr-2.5 pl-8 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-line-strong focus:outline-none"
              />
            </div>

            <div className="flex flex-wrap items-center gap-1" role="group" aria-label="按来源筛选">
              {filterTabs.map((tab) => {
                const active = filterKind === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setFilterKind(tab.id)}
                    className={`rounded-[6px] px-2 py-[3px] text-[11.5px] font-medium transition-colors duration-[120ms] ${
                      active
                        ? 'bg-surface-muted text-ink'
                        : 'text-ink-muted hover:text-ink'
                    }`}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="max-h-[calc(100vh-290px)] space-y-0.5 overflow-y-auto p-1.5 max-[768px]:max-h-none">
            {filteredSkills.length === 0 ? (
              <div className="px-3 py-8 text-center text-[12.5px] text-ink-muted">
                没有匹配的 Skill
              </div>
            ) : (
              filteredSkills.map((item) => {
                const selected = item.slug === selectedSlug;
                return (
                  <button
                    key={item.slug}
                    type="button"
                    onClick={() => handlePickSkill(item.slug)}
                    className={`relative flex w-full items-start justify-between gap-2 rounded-[8px] px-2.5 py-[8px] text-left transition-[background-color,color] duration-[120ms] motion-reduce:transition-none ${
                      selected
                        ? 'bg-surface-muted text-ink'
                        : 'bg-transparent text-ink-secondary hover:bg-surface-muted/70 hover:text-ink'
                    } ${!item.enabled ? 'opacity-65' : ''}`}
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
                        title={item.name}
                      >
                        {item.name}
                      </span>
                      <span className="mt-[2px] block truncate font-mono text-[11px] text-ink-muted">
                        {item.slug}
                      </span>
                    </span>
                    <span className="flex shrink-0 flex-col items-end gap-1">
                      <span
                        className={`rounded-[5px] px-[6px] py-[1px] text-[11px] font-medium ${
                          item.source === 'builtin'
                            ? 'bg-gold-soft text-gold-fg'
                            : 'border border-card-border bg-surface text-ink-secondary'
                        }`}
                      >
                        {item.source === 'builtin' ? '内置' : '个人'}
                      </span>
                      {!item.enabled ? (
                        <span className="text-[10.5px] text-ink-muted">已停用</span>
                      ) : null}
                    </span>
                  </button>
                );
              })
            )}
          </div>
        </aside>

        {/* 右侧只读详情区 */}
        <article
          className={`min-w-0 overflow-hidden rounded-[14px] border border-card-border bg-surface shadow-card ${
            !mobileShowReader ? 'max-[768px]:hidden' : ''
          }`}
          aria-label="Skill 详情"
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
                  {activeSummary?.name ?? (selectedSlug || '未选择 Skill')}
                </span>
                {activeSummary ? (
                  <>
                    <span className="font-mono text-[12px] text-ink-muted">
                      {activeSummary.slug}
                    </span>
                    <span
                      className={`rounded-[5px] px-[6px] py-[1px] text-[11px] font-medium ${
                        activeSummary.source === 'builtin'
                          ? 'bg-gold-soft text-gold-fg'
                          : 'bg-surface-muted text-ink-secondary'
                      }`}
                    >
                      {activeSummary.source === 'builtin' ? '内置' : '个人'}
                    </span>
                    {!activeSummary.enabled ? (
                      <span className="rounded-[5px] bg-surface-muted px-[6px] py-[1px] text-[11px] font-medium text-ink-muted">
                        已停用
                      </span>
                    ) : null}
                  </>
                ) : null}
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

                {selectedSlug ? (
                  <CopyButton
                    label="slug"
                    value={selectedSlug}
                    notify={notify}
                    ariaLabel="复制 Skill slug"
                  />
                ) : null}
                {activeDetail ? (
                  <CopyButton
                    label="正文"
                    value={activeDetail.content}
                    notify={notify}
                    ariaLabel="复制 Skill 正文"
                  />
                ) : null}
              </div>
            </div>

            {activeSummary ? (
              <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-ink-muted">
                <span>
                  {activeSummary.updated_at
                    ? `更新于 ${formatTime(activeSummary.updated_at)}（${formatRelativeTime(activeSummary.updated_at)}）`
                    : '随后端内置，只读不可编辑（可在对话中停用/启用）'}
                </span>
                {activeDetail ? (
                  <span className="font-mono text-[11.5px]">
                    {`${formatNumber(Array.from(activeDetail.content).length)} 字`}
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>

          <div className="space-y-4 px-5 py-4">
            {activeSummary ? (
              <div className="rounded-[10px] border border-line bg-surface-muted/60 px-3.5 py-2.5 text-[12.5px] leading-[1.6] text-ink-secondary">
                <div className="mb-1 text-[11px] font-medium text-ink-muted">触发说明</div>
                <p className="m-0 break-words">{activeSummary.description}</p>
              </div>
            ) : null}

            {detailError ? (
              <div className="rounded-[10px] bg-error-soft px-3.5 py-2.5 text-[13px] text-error">
                {detailError}
              </div>
            ) : detailLoading && !activeDetail ? (
              <div className="py-12 text-center text-[13px] text-ink-muted">
                正在读取 Skill 正文…
              </div>
            ) : !activeDetail ? (
              <div className="py-12 text-center text-[13px] text-ink-muted">
                从左侧选择任意 Skill 查看只读内容。
              </div>
            ) : readerMode === 'rendered' ? (
              <Markdown text={activeDetail.content} notify={notify} />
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
