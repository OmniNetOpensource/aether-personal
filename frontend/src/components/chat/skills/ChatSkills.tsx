// 本文件实现聊天页内的 Skills 管理弹窗：支持浏览内置与个人 Skill、筛选搜索、启停切换、复制内置为个人版本以及个人 Skill 的新建、编辑与删除。

import { useEffect, useMemo, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomRefresh, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Exit } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { formatCauseError, isAuthFailure } from '../../../lib/errors.js';
import type { SkillDetail, SkillSummary } from '../../../lib/skills.js';
import {
  createSkillAtom,
  deleteSkillAtom,
  skillDetailAtom,
  skillsAtom,
  updateSkillAtom,
} from '../../../lib/runtime.js';
import { ModalDialog } from '../../ModalDialog.js';
import { Markdown } from '../../markdown/Markdown.js';

type FilterKind = 'all' | 'personal' | 'builtin' | 'disabled';
type PanelMode =
  | { readonly kind: 'view' }
  | { readonly kind: 'create' }
  | { readonly kind: 'edit'; readonly slug: string };

interface SkillFormDraft {
  readonly slug: string;
  readonly name: string;
  readonly description: string;
  readonly content: string;
  readonly enabled: boolean;
}

const emptySkills: readonly SkillSummary[] = [];
const slugRegex = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const maxNameChars = 80;
const maxDescriptionChars = 300;
const maxContentChars = 16000;

// makeEmptyDraft 构造新建个人 Skill 的初始草稿。
function makeEmptyDraft(): SkillFormDraft {
  return {
    slug: '',
    name: '',
    description: '',
    content: '',
    enabled: true,
  };
}

// formatUpdatedAt 以简洁本地时间格式展示个人 Skill 的最近更新时间。
function formatUpdatedAt(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return new Intl.DateTimeFormat('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(date);
}

// suggestPersonalSlug 基于内置 Skill 标识生成不冲突的个人副本建议标识。
function suggestPersonalSlug(baseSlug: string, existing: readonly SkillSummary[]): string {
  const taken = new Set(existing.map((item) => item.slug));
  const candidate = `${baseSlug}-custom`;
  if (!taken.has(candidate) && candidate.length <= 64) return candidate;
  for (let index = 2; index < 100; index++) {
    const next = `${baseSlug}-custom-${index}`;
    if (!taken.has(next) && next.length <= 64) return next;
  }
  return '';
}

// ChatSkills 在聊天页内提供内置与个人 Skills 的双栏管理模态框，遵循 DESIGN.md 的森林书房深浅双色体系。
export function ChatSkills({ token, onClose }: { token: string; onClose: () => void }) {
  const listAtom = skillsAtom(token);
  const listResult = useAtomValue(listAtom);
  const refreshList = useAtomRefresh(listAtom);
  const createSkill = useAtomSet(createSkillAtom, { mode: 'promiseExit' });
  const updateSkill = useAtomSet(updateSkillAtom, { mode: 'promiseExit' });
  const deleteSkill = useAtomSet(deleteSkillAtom, { mode: 'promiseExit' });

  const [selectedSlug, setSelectedSlug] = useState<string | null>(null);
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [searchText, setSearchText] = useState('');
  const [mode, setMode] = useState<PanelMode>({ kind: 'view' });
  const [draft, setDraft] = useState<SkillFormDraft>(makeEmptyDraft);
  const [previewMarkdown, setPreviewMarkdown] = useState(false);
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [togglingSlug, setTogglingSlug] = useState<string | null>(null);
  const [confirmDeleteSlug, setConfirmDeleteSlug] = useState<string | null>(null);
  const [deletingSlug, setDeletingSlug] = useState<string | null>(null);
  const [actionError, setActionError] = useState('');
  const [subAuthExpired, setSubAuthExpired] = useState(false);
  const [refreshSignal, setRefreshSignal] = useState(0);

  const authExpired =
    subAuthExpired || (AsyncResult.isFailure(listResult) && isAuthFailure(listResult.cause));

  const skills = AsyncResult.isSuccess(listResult) ? listResult.value : emptySkills;

  const personalCount = useMemo(
    () => skills.filter((item) => item.source === 'personal').length,
    [skills],
  );
  const builtinCount = skills.length - personalCount;
  const disabledCount = useMemo(() => skills.filter((item) => !item.enabled).length, [skills]);

  const filteredSkills = useMemo(() => {
    const query = searchText.trim().toLowerCase();
    return skills.filter((item) => {
      if (filterKind === 'personal' && item.source !== 'personal') return false;
      if (filterKind === 'builtin' && item.source !== 'builtin') return false;
      if (filterKind === 'disabled' && item.enabled) return false;
      if (!query) return true;
      return (
        item.slug.toLowerCase().includes(query) ||
        item.name.toLowerCase().includes(query) ||
        item.description.toLowerCase().includes(query)
      );
    });
  }, [skills, filterKind, searchText]);

  // 列表刷新后尽量停留在上次选中的 Skill，否则回落到筛选结果或全量列表第一项。
  const activeSummary = useMemo(() => {
    if (selectedSlug) {
      const matched = skills.find((item) => item.slug === selectedSlug);
      if (matched) return matched;
    }
    return filteredSkills[0] ?? skills[0] ?? null;
  }, [skills, filteredSkills, selectedSlug]);

  const isBusy = submitting || togglingSlug !== null || deletingSlug !== null;

  const handleRefresh = () => {
    setActionError('');
    refreshList();
    setRefreshSignal((value) => value + 1);
  };

  const openCreate = () => {
    if (isBusy) return;
    setActionError('');
    setConfirmDeleteSlug(null);
    setDraft(makeEmptyDraft());
    setPreviewMarkdown(false);
    setMode({ kind: 'create' });
    setMobileListOpen(false);
  };

  const openCopyFromBuiltin = (detail: SkillDetail) => {
    if (isBusy) return;
    setActionError('');
    setConfirmDeleteSlug(null);
    setDraft({
      slug: suggestPersonalSlug(detail.slug, skills),
      name: `${detail.name}（个人版）`.slice(0, maxNameChars),
      description: detail.description,
      content: detail.content,
      enabled: true,
    });
    setPreviewMarkdown(false);
    setMode({ kind: 'create' });
    setMobileListOpen(false);
  };

  const openEdit = (detail: SkillDetail) => {
    if (isBusy || detail.source !== 'personal') return;
    setActionError('');
    setConfirmDeleteSlug(null);
    setDraft({
      slug: detail.slug,
      name: detail.name,
      description: detail.description,
      content: detail.content,
      enabled: detail.enabled,
    });
    setPreviewMarkdown(false);
    setMode({ kind: 'edit', slug: detail.slug });
    setMobileListOpen(false);
  };

  const cancelEditor = () => {
    if (submitting) return;
    setActionError('');
    setPreviewMarkdown(false);
    setMode({ kind: 'view' });
  };

  // handleToggleEnabled 切换任意内置或个人 Skill 的启停状态，请求中禁用按钮防重复提交。
  const handleToggleEnabled = async (item: SkillSummary) => {
    if (isBusy) return;
    setTogglingSlug(item.slug);
    setActionError('');
    setConfirmDeleteSlug(null);
    try {
      const exit = await updateSkill({
        token,
        slug: item.slug,
        input: { enabled: !item.enabled },
      });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          setSubAuthExpired(true);
          return;
        }
        setActionError(formatCauseError(exit.cause, '切换 Skill 状态失败，请稍后重试'));
        return;
      }
      refreshList();
      setRefreshSignal((value) => value + 1);
    } finally {
      setTogglingSlug(null);
    }
  };

  // handleDeleteConfirmed 删除已二次确认的个人 Skill，并自动定位到剩余列表中的相邻项。
  const handleDeleteConfirmed = async (slug: string) => {
    if (isBusy) return;
    setDeletingSlug(slug);
    setActionError('');
    try {
      const exit = await deleteSkill({ token, slug });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          setSubAuthExpired(true);
          return;
        }
        setActionError(formatCauseError(exit.cause, '删除 Skill 失败，请稍后重试'));
        return;
      }
      setConfirmDeleteSlug(null);
      if (selectedSlug === slug) {
        const remaining = skills.filter((item) => item.slug !== slug);
        setSelectedSlug(remaining[0]?.slug ?? null);
      }
      refreshList();
    } finally {
      setDeletingSlug(null);
    }
  };

  // handleSave 校验草稿并提交新建或编辑请求；失败时保留当前草稿并原位展示错误。
  const handleSave = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (isBusy) return;

    const slug = draft.slug.trim().toLowerCase();
    const name = draft.name.trim();
    const description = draft.description.trim();
    const content = draft.content.trim();

    if (mode.kind === 'create') {
      if (!slug || slug.length > 64 || !slugRegex.test(slug)) {
        setActionError('标识仅支持小写字母、数字和短横线（例如 weekly-report），长度不超过 64 字符');
        return;
      }
    }
    if (!name || Array.from(name).length > maxNameChars) {
      setActionError(`请填写 Skill 名称（1–${maxNameChars} 字）`);
      return;
    }
    if (!description || Array.from(description).length > maxDescriptionChars) {
      setActionError(`请填写触发说明（1–${maxDescriptionChars} 字）`);
      return;
    }
    if (!content || Array.from(content).length > maxContentChars) {
      setActionError(`请填写 Skill 正文（1–${maxContentChars} 字）`);
      return;
    }

    setSubmitting(true);
    setActionError('');
    try {
      if (mode.kind === 'create') {
        const exit = await createSkill({
          token,
          input: { slug, name, description, content, enabled: draft.enabled },
        });
        if (Exit.isFailure(exit)) {
          if (isAuthFailure(exit.cause)) {
            setSubAuthExpired(true);
            return;
          }
          setActionError(formatCauseError(exit.cause, '新建 Skill 失败，请检查内容后重试'));
          return;
        }
        setSelectedSlug(exit.value.slug);
        setMode({ kind: 'view' });
        setPreviewMarkdown(false);
        refreshList();
        setRefreshSignal((value) => value + 1);
        return;
      }

      if (mode.kind === 'edit') {
        const exit = await updateSkill({
          token,
          slug: mode.slug,
          input: { name, description, content, enabled: draft.enabled },
        });
        if (Exit.isFailure(exit)) {
          if (isAuthFailure(exit.cause)) {
            setSubAuthExpired(true);
            return;
          }
          setActionError(formatCauseError(exit.cause, '保存 Skill 失败，请检查内容后重试'));
          return;
        }
        setSelectedSlug(exit.value.slug);
        setMode({ kind: 'view' });
        setPreviewMarkdown(false);
        refreshList();
        setRefreshSignal((value) => value + 1);
      }
    } finally {
      setSubmitting(false);
    }
  };

  const hasList = AsyncResult.isSuccess(listResult);

  return (
    <ModalDialog
      open
      className="aether-dialog open:flex flex-col w-[min(1040px,calc(100vw-48px))] h-app-dialog max-w-none max-h-none text-sm leading-5 max-md:w-full max-md:h-app-screen max-md:m-0 max-md:border-0 max-md:rounded-none"
      ariaLabelledBy="chat-skills-title"
      onClose={onClose}
    >
      <header className="flex-none flex items-center justify-between gap-3 px-5 pt-4 pb-3.5 border-b border-line bg-surface max-md:px-3.5 max-md:pt-safe max-md:pb-3">
        <div className="flex items-center gap-2 min-w-0">
          {!authExpired && hasList && mode.kind === 'view' && (
            <button
              type="button"
              className="aether-btn-secondary hidden max-md:inline-flex min-h-[34px] px-3 py-1 text-[13px]"
              aria-label={mobileListOpen ? '返回正文' : '展开 Skill 列表'}
              aria-expanded={mobileListOpen}
              onClick={() => setMobileListOpen((open) => !open)}
            >
              {mobileListOpen ? '正文' : '列表'}
            </button>
          )}
          <div className="min-w-0">
            <h2
              id="chat-skills-title"
              className="m-0 text-lg leading-6 font-semibold tracking-tight"
            >
              Skills
            </h2>
            <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted truncate max-md:hidden">
              内置与个人工作流规范，启用后 aether 按需自动加载
            </p>
          </div>
        </div>
        <div className="flex-none flex items-center gap-2">
          {!authExpired && hasList && (
            <>
              <button
                type="button"
                className="aether-btn-primary min-h-[34px] px-3.5 py-1 text-[13px]"
                disabled={isBusy}
                onClick={openCreate}
              >
                新建 Skill
              </button>
              <button
                type="button"
                className="aether-btn-secondary min-h-[34px] px-3 py-1 text-[13px]"
                disabled={listResult.waiting || isBusy}
                onClick={handleRefresh}
              >
                刷新
              </button>
            </>
          )}
          <button type="button" className="aether-dialog-close" aria-label="关闭" onClick={onClose}>
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M6 6l12 12M18 6 6 18" />
            </svg>
          </button>
        </div>
      </header>

      {authExpired ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">登录已失效</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              当前会话已过期，请刷新页面或重新登录后管理 Skills。
            </p>
            <button type="button" className="aether-btn-primary" onClick={onClose}>
              关闭
            </button>
          </section>
        </div>
      ) : AsyncResult.isInitial(listResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="status"
        >
          <p>正在读取 Skills…</p>
        </div>
      ) : AsyncResult.isFailure(listResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">无法读取 Skills</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              {formatCauseError(listResult.cause, 'Skills 列表加载失败，请稍后重试')}
            </p>
            <button type="button" className="aether-btn-primary" onClick={handleRefresh}>
              重新加载
            </button>
          </section>
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex bg-canvas">
          <aside
            className={`flex-none w-[290px] flex flex-col min-h-0 bg-surface-muted border-r border-line ${
              mobileListOpen && mode.kind === 'view'
                ? 'max-md:w-full max-md:border-r-0'
                : 'max-md:hidden'
            }`}
            aria-label="Skills 列表"
          >
            <div className="flex-none px-3 pt-3 pb-2 flex flex-wrap gap-1.5">
              {(
                [
                  { id: 'all', label: `全部 ${skills.length}` },
                  { id: 'personal', label: `个人 ${personalCount}` },
                  { id: 'builtin', label: `内置 ${builtinCount}` },
                  { id: 'disabled', label: `已停用 ${disabledCount}` },
                ] as const
              ).map((tab) => {
                const active = filterKind === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    className={`px-2.5 py-1 rounded-full text-xs font-semibold transition-colors ${
                      active
                        ? 'bg-primary-action text-primary-action-fg'
                        : 'bg-surface border border-line text-ink-secondary hover:text-ink'
                    }`}
                    onClick={() => setFilterKind(tab.id)}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
            <div className="flex-none px-3 pb-3 border-b border-line">
              <input
                type="search"
                className="w-full h-9 px-2.5 py-1.5 border border-line-strong rounded-md bg-canvas text-ink text-[13px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                aria-label="搜索 Skills"
                placeholder="搜索名称、标识或触发说明…"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
              />
            </div>
            <div
              className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2 pt-2.5 pb-4.5 max-md:pb-safe flex flex-col gap-1"
              role="listbox"
              aria-label="Skills"
            >
              {filteredSkills.length === 0 ? (
                <div className="px-3.5 py-5 text-[13px] text-ink-muted text-center flex flex-col items-center gap-2">
                  <p>
                    {searchText.trim()
                      ? `没有匹配“${searchText.trim()}”的 Skill`
                      : filterKind === 'personal'
                        ? '还没有个人 Skill'
                        : filterKind === 'disabled'
                          ? '没有已停用的 Skill'
                          : '暂无可用 Skill'}
                  </p>
                  {filterKind === 'personal' && !searchText.trim() && (
                    <button
                      type="button"
                      className="aether-btn-secondary min-h-[32px] px-3 py-1 text-xs"
                      onClick={openCreate}
                    >
                      新建第一个个人 Skill
                    </button>
                  )}
                </div>
              ) : (
                filteredSkills.map((item) => {
                  const isActive = mode.kind === 'view' && activeSummary?.slug === item.slug;
                  return (
                    <button
                      key={item.slug}
                      type="button"
                      role="option"
                      aria-selected={isActive}
                      className={`w-full flex flex-col gap-1 px-2.5 py-2 border rounded-[10px] text-left transition-colors ${
                        isActive
                          ? 'bg-surface border-line text-ink shadow-row'
                          : 'bg-transparent border-transparent text-ink-secondary hover:bg-quote-surface hover:text-ink'
                      } ${!item.enabled ? 'opacity-65' : ''}`}
                      onClick={() => {
                        if (submitting) return;
                        setActionError('');
                        setConfirmDeleteSlug(null);
                        setMode({ kind: 'view' });
                        setSelectedSlug(item.slug);
                        setMobileListOpen(false);
                      }}
                    >
                      <div className="flex items-center justify-between gap-2 min-w-0">
                        <span className="flex-1 min-w-0 truncate text-[13.5px] font-semibold">
                          {item.name}
                        </span>
                        <span
                          className={`flex-none px-1.5 py-0.5 rounded-full text-[11px] font-semibold ${
                            item.source === 'builtin'
                              ? 'bg-gold-soft text-warning'
                              : 'bg-surface border border-line text-ink-secondary'
                          }`}
                        >
                          {item.source === 'builtin' ? '内置' : '个人'}
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-2 min-w-0">
                        <span className="flex-1 min-w-0 truncate font-mono text-[11.5px] text-ink-muted">
                          {item.slug}
                        </span>
                        {!item.enabled && (
                          <span className="flex-none text-[11px] font-semibold text-ink-muted">
                            已停用
                          </span>
                        )}
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          </aside>

          <section
            className={`flex-1 min-w-0 min-h-0 flex flex-col bg-canvas ${
              mobileListOpen && mode.kind === 'view' ? 'max-md:hidden' : ''
            }`}
            aria-label="Skill 详情与编辑"
          >
            {mode.kind !== 'view' ? (
              <SkillEditorForm
                mode={mode}
                draft={draft}
                previewMarkdown={previewMarkdown}
                submitting={submitting}
                error={actionError}
                onChange={setDraft}
                onTogglePreview={() => setPreviewMarkdown((value) => !value)}
                onSubmit={handleSave}
                onCancel={cancelEditor}
              />
            ) : !activeSummary ? (
              <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
                <section className="w-[420px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-3">
                  <h3 className="m-0 text-[17px] leading-6 font-semibold">还没有可用 Skill</h3>
                  <p className="m-0 text-sm leading-[22px] text-ink-muted">
                    点击右上角「新建 Skill」，或直接在聊天里让 aether 帮你把常用流程整理为个人 Skill。
                  </p>
                  <button type="button" className="aether-btn-primary" onClick={openCreate}>
                    新建 Skill
                  </button>
                </section>
              </div>
            ) : (
              <SkillDetailView
                token={token}
                summary={activeSummary}
                refreshSignal={refreshSignal}
                toggling={togglingSlug === activeSummary.slug}
                confirmingDelete={confirmDeleteSlug === activeSummary.slug}
                deleting={deletingSlug === activeSummary.slug}
                busy={isBusy}
                actionError={actionError}
                onDismissError={() => setActionError('')}
                onToggleEnabled={() => void handleToggleEnabled(activeSummary)}
                onEdit={openEdit}
                onCopyAsPersonal={openCopyFromBuiltin}
                onRequestDelete={() => {
                  setActionError('');
                  setConfirmDeleteSlug(activeSummary.slug);
                }}
                onCancelDelete={() => setConfirmDeleteSlug(null)}
                onConfirmDelete={() => void handleDeleteConfirmed(activeSummary.slug)}
                onAuthExpired={() => setSubAuthExpired(true)}
              />
            )}
          </section>
        </div>
      )}
    </ModalDialog>
  );
}

// SkillDetailView 按 slug 订阅详情 Atom，展示触发说明、启停操作、个人编辑/删除或内置复制入口，并用 Markdown 渲染完整正文。
function SkillDetailView({
  token,
  summary,
  refreshSignal,
  toggling,
  confirmingDelete,
  deleting,
  busy,
  actionError,
  onDismissError,
  onToggleEnabled,
  onEdit,
  onCopyAsPersonal,
  onRequestDelete,
  onCancelDelete,
  onConfirmDelete,
  onAuthExpired,
}: {
  token: string;
  summary: SkillSummary;
  refreshSignal: number;
  toggling: boolean;
  confirmingDelete: boolean;
  deleting: boolean;
  busy: boolean;
  actionError: string;
  onDismissError: () => void;
  onToggleEnabled: () => void;
  onEdit: (detail: SkillDetail) => void;
  onCopyAsPersonal: (detail: SkillDetail) => void;
  onRequestDelete: () => void;
  onCancelDelete: () => void;
  onConfirmDelete: () => void;
  onAuthExpired: () => void;
}) {
  const detailAtom = skillDetailAtom(`${token}\0${summary.slug}`);
  const detailResult = useAtomValue(detailAtom);
  const refreshDetail = useAtomRefresh(detailAtom);
  const appliedRefresh = useRef(refreshSignal);
  const [copiedSlug, setCopiedSlug] = useState<string | null>(null);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(copyTimer.current), []);

  useEffect(() => {
    if (refreshSignal === appliedRefresh.current) return;
    appliedRefresh.current = refreshSignal;
    refreshDetail();
  }, [refreshSignal, refreshDetail]);

  useEffect(() => {
    if (AsyncResult.isFailure(detailResult) && isAuthFailure(detailResult.cause)) {
      onAuthExpired();
    }
  }, [detailResult, onAuthExpired]);

  const detail = AsyncResult.isSuccess(detailResult) ? detailResult.value : undefined;
  const copied = copiedSlug === summary.slug;

  const copyContent = async () => {
    if (!detail) return;
    await navigator.clipboard.writeText(detail.content);
    setCopiedSlug(summary.slug);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedSlug(null), 1800);
  };

  return (
    <>
      <div className="flex-none flex flex-wrap items-center justify-between gap-2.5 px-5 py-3 max-md:px-3.5 bg-surface border-b border-line">
        <div className="flex flex-col gap-0.5 min-w-0">
          <div className="flex items-center flex-wrap gap-2 min-w-0">
            <h3 className="m-0 text-[15px] leading-5 font-semibold text-ink break-words">
              {summary.name}
            </h3>
            <span className="font-mono text-xs text-ink-muted">{summary.slug}</span>
            <span
              className={`px-2 py-0.5 rounded-full text-[11px] font-semibold ${
                summary.source === 'builtin'
                  ? 'bg-gold-soft text-warning'
                  : 'bg-surface-muted text-ink-secondary'
              }`}
            >
              {summary.source === 'builtin' ? '内置' : '个人'}
            </span>
            {!summary.enabled && (
              <span className="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-surface-muted text-ink-muted">
                已停用
              </span>
            )}
          </div>
          {summary.updated_at && (
            <span className="text-xs text-ink-muted">
              更新于 {formatUpdatedAt(summary.updated_at)}
            </span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px]"
            disabled={busy}
            onClick={onToggleEnabled}
          >
            {toggling ? '处理中…' : summary.enabled ? '停用' : '启用'}
          </button>
          {summary.source === 'personal' ? (
            <>
              <button
                type="button"
                className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px]"
                disabled={!detail || busy}
                onClick={() => detail && onEdit(detail)}
              >
                编辑
              </button>
              <button
                type="button"
                className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px] text-error"
                disabled={busy}
                onClick={onRequestDelete}
              >
                删除
              </button>
            </>
          ) : (
            <button
              type="button"
              className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px]"
              disabled={!detail || busy}
              onClick={() => detail && onCopyAsPersonal(detail)}
            >
              复制为个人 Skill
            </button>
          )}
          <button
            type="button"
            className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px]"
            disabled={!detail}
            onClick={() => void copyContent()}
          >
            {copied ? '已复制' : '复制正文'}
          </button>
        </div>
      </div>

      {actionError && (
        <div
          className="flex-none flex items-center justify-between gap-3 px-5 py-2.5 bg-error-soft text-error text-[13px] border-b border-line"
          role="alert"
        >
          <span>{actionError}</span>
          <button
            type="button"
            className="text-xs font-semibold underline"
            onClick={onDismissError}
          >
            知道了
          </button>
        </div>
      )}

      {confirmingDelete && summary.source === 'personal' && (
        <div
          className="flex-none flex flex-wrap items-center justify-between gap-3 px-5 py-2.5 bg-error-soft text-error text-[13px] border-b border-line"
          role="alert"
        >
          <span>确认删除个人 Skill「{summary.name}」？删除后无法恢复。</span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="aether-btn-secondary min-h-[30px] px-2.5 py-0.5 text-xs"
              disabled={deleting}
              onClick={onCancelDelete}
            >
              取消
            </button>
            <button
              type="button"
              className="min-h-[30px] px-3 py-0.5 rounded-full bg-error text-surface text-xs font-semibold disabled:opacity-60"
              disabled={deleting}
              onClick={onConfirmDelete}
            >
              {deleting ? '正在删除…' : '确认删除'}
            </button>
          </div>
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3 max-md:pt-3.5 max-md:pb-safe">
        <div className="max-w-[780px] mx-auto flex flex-col gap-4">
          <div className="px-4 py-3 border border-line rounded-md bg-surface text-sm leading-6 text-ink-secondary">
            <div className="text-xs font-semibold text-ink-muted mb-1">触发说明</div>
            <p className="m-0 break-words">{summary.description}</p>
          </div>

          {AsyncResult.isInitial(detailResult) ? (
            <div
              className="py-12 flex items-center justify-center text-center text-ink-muted"
              role="status"
            >
              <p>正在读取 Skill 正文…</p>
            </div>
          ) : AsyncResult.isFailure(detailResult) ? (
            <div
              className="py-10 flex items-center justify-center text-center text-ink-muted"
              role="alert"
            >
              <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
                <h3 className="m-0 text-[17px] leading-6 font-semibold">读取失败</h3>
                <p className="m-0 text-sm leading-[22px] text-ink-muted">
                  {formatCauseError(detailResult.cause, '无法读取该 Skill 正文')}
                </p>
                <button type="button" className="aether-btn-primary" onClick={refreshDetail}>
                  重试
                </button>
              </section>
            </div>
          ) : (
            <article className="px-7 pt-6 pb-8 max-md:px-4.5 max-md:pt-5 max-md:pb-6.5 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card text-[19px] leading-[1.75]">
              <Markdown text={detailResult.value.content} />
            </article>
          )}
        </div>
      </div>
    </>
  );
}

// SkillEditorForm 负责个人 Skill 的新建与编辑表单，支持 Markdown 即时预览并在提交失败时保留输入草稿。
function SkillEditorForm({
  mode,
  draft,
  previewMarkdown,
  submitting,
  error,
  onChange,
  onTogglePreview,
  onSubmit,
  onCancel,
}: {
  mode: Extract<PanelMode, { readonly kind: 'create' | 'edit' }>;
  draft: SkillFormDraft;
  previewMarkdown: boolean;
  submitting: boolean;
  error: string;
  onChange: (next: SkillFormDraft) => void;
  onTogglePreview: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onCancel: () => void;
}) {
  const isCreate = mode.kind === 'create';
  const descLen = Array.from(draft.description).length;
  const contentLen = Array.from(draft.content).length;

  return (
    <form className="flex-1 min-h-0 flex flex-col" onSubmit={onSubmit}>
      <div className="flex-none flex items-center justify-between gap-3 px-5 py-3 max-md:px-3.5 bg-surface border-b border-line">
        <div className="min-w-0">
          <h3 className="m-0 text-[15px] leading-5 font-semibold text-ink">
            {isCreate ? '新建个人 Skill' : `编辑 ${mode.slug}`}
          </h3>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            className="aether-btn-secondary min-h-[32px] px-3 py-1 text-[13px]"
            disabled={submitting}
            onClick={onCancel}
          >
            取消
          </button>
          <button
            type="submit"
            className="aether-btn-primary min-h-[32px] px-4 py-1 text-[13px]"
            disabled={submitting}
          >
            {submitting ? '保存中…' : isCreate ? '创建 Skill' : '保存修改'}
          </button>
        </div>
      </div>

      {error && (
        <div
          className="flex-none px-5 py-2.5 bg-error-soft text-error text-[13px] border-b border-line"
          role="alert"
        >
          {error}
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-auto overscroll-contain px-6 py-5 max-md:px-3.5 max-md:pb-safe">
        <div className="max-w-[780px] mx-auto flex flex-col gap-4">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
            <label className="flex flex-col gap-1.5">
              <span className="text-xs font-semibold text-ink-secondary">名称</span>
              <input
                type="text"
                required
                maxLength={maxNameChars}
                disabled={submitting}
                placeholder="例如：周报整理规范"
                className="h-10 px-3 border border-line-strong rounded-md bg-surface text-ink text-sm transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                value={draft.name}
                onChange={(event) => onChange({ ...draft, name: event.target.value })}
              />
            </label>
            <label className="flex flex-col gap-1.5">
              <span className="text-xs font-semibold text-ink-secondary">
                唯一标识（slug）
              </span>
              <input
                type="text"
                required
                maxLength={64}
                disabled={submitting || !isCreate}
                placeholder="例如：weekly-report"
                className="h-10 px-3 border border-line-strong rounded-md bg-surface text-ink font-mono text-[13px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none disabled:opacity-65 disabled:bg-surface-muted"
                value={draft.slug}
                onChange={(event) => onChange({ ...draft, slug: event.target.value })}
              />
            </label>
          </div>

          <label className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-semibold text-ink-secondary">
                触发说明（aether 据此判断何时自动加载）
              </span>
              <span
                className={`text-xs font-mono tabular-nums ${
                  descLen > maxDescriptionChars ? 'text-error' : 'text-ink-muted'
                }`}
              >
                {descLen}/{maxDescriptionChars}
              </span>
            </div>
            <textarea
              required
              rows={2}
              disabled={submitting}
              placeholder="简明描述适用场景，例如：当用户要求撰写或润色每周工作汇报时使用，按固定结构和语气输出。"
              className="px-3 py-2 border border-line-strong rounded-md bg-surface text-ink text-sm leading-6 resize-y transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
              value={draft.description}
              onChange={(event) => onChange({ ...draft, description: event.target.value })}
            />
          </label>

          <label className="inline-flex items-center gap-2 text-sm text-ink-secondary self-start cursor-pointer">
            <input
              type="checkbox"
              disabled={submitting}
              checked={draft.enabled}
              onChange={(event) => onChange({ ...draft, enabled: event.target.checked })}
            />
            <span>启用该 Skill（启用后会出现在 aether 的可用清单中）</span>
          </label>

          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-semibold text-ink-secondary">
                Skill 正文（Markdown）
              </span>
              <div className="flex items-center gap-3">
                <span
                  className={`text-xs font-mono tabular-nums ${
                    contentLen > maxContentChars ? 'text-error' : 'text-ink-muted'
                  }`}
                >
                  {contentLen}/{maxContentChars}
                </span>
                <button
                  type="button"
                  className="aether-btn-secondary min-h-[28px] px-2.5 py-0.5 text-xs"
                  onClick={onTogglePreview}
                >
                  {previewMarkdown ? '返回编辑' : '预览 Markdown'}
                </button>
              </div>
            </div>
            {previewMarkdown ? (
              <article className="min-h-[300px] px-6 py-5 border border-line rounded-md bg-surface shadow-card text-[19px] leading-[1.75]">
                {draft.content.trim() === '' ? (
                  <p className="text-ink-muted italic text-sm">（尚未填写正文）</p>
                ) : (
                  <Markdown text={draft.content} />
                )}
              </article>
            ) : (
              <textarea
                required
                rows={14}
                disabled={submitting}
                placeholder={'# 工作流标题\n\n1. 先确认……\n2. 按以下模板输出……'}
                className="px-3.5 py-2.5 border border-line-strong rounded-md bg-surface text-ink font-mono text-[13.5px] leading-6 resize-y transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                value={draft.content}
                onChange={(event) => onChange({ ...draft, content: event.target.value })}
              />
            )}
          </div>
        </div>
      </div>
    </form>
  );
}
