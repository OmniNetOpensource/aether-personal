// 本文件实现聊天页内的定时安排（schedule）看板弹窗：支持筛选与搜索安排、查看触发规则与上下文，以及完整的新建、编辑、暂停/恢复与删除。

import { useEffect, useMemo, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAtomRefresh, useAtomSet, useAtomValue } from '@effect/atom-react';
import { Cause, Exit, Option } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { HttpApiError, formatCauseError, isAuthFailure } from '../../../lib/errors.js';
import type {
  CreateScheduleInput,
  ScheduleItem,
  UpdateScheduleInput,
} from '../../../lib/schedules.js';
import {
  createScheduleAtom,
  deleteScheduleAtom,
  schedulesAtom,
  updateScheduleAtom,
} from '../../../lib/runtime.js';
import { ModalDialog } from '../../ModalDialog.js';

type FilterKind = 'all' | 'recurring' | 'once' | 'paused';
type TriggerKind = 'once' | 'recurring';
type PanelMode =
  | { readonly kind: 'view' }
  | { readonly kind: 'create' }
  | { readonly kind: 'edit'; readonly scheduleID: string; readonly resumeOnSave?: boolean };

interface ScheduleFormDraft {
  readonly title: string;
  readonly context: string;
  readonly triggerKind: TriggerKind;
  readonly atLocal: string;
  readonly cron: string;
  readonly timezone: string;
  // 记录编辑初始触发字段，仅改标题或上下文时可省略时间字段以避免精度或临期误报。
  readonly initialTriggerKind: TriggerKind | null;
  readonly initialAtLocal: string;
  readonly initialCron: string;
  readonly initialTimezone: string;
}

const emptySchedules: readonly ScheduleItem[] = [];

const cronPresets = [
  { label: '每天 09:00', value: '0 9 * * *' },
  { label: '工作日 09:00', value: '0 9 * * 1-5' },
  { label: '每周一 09:00', value: '0 9 * * 1' },
  { label: '每月 1 日 09:00', value: '0 9 1 * *' },
  { label: '每小时整点', value: '0 * * * *' },
] as const;

const commonTimezones = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Singapore',
  'UTC',
  'America/Los_Angeles',
  'America/New_York',
  'Europe/London',
  'Europe/Berlin',
] as const;

// detectBrowserTimezone 读取本机 IANA 时区作为周期安排默认值，无法识别时回退 Asia/Shanghai。
function detectBrowserTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (tz && tz.includes('/')) return tz;
  } catch {
    // 浏览器不支持时区探测时回退默认值。
  }
  return 'Asia/Shanghai';
}

// padTwo 将单个数字补齐为两位，用于构造 datetime-local 与 RFC3339 字符串。
function padTwo(value: number): string {
  return String(value).padStart(2, '0');
}

// dateToLocalInput 将 Date 转为 <input type="datetime-local"> 所需的本地 YYYY-MM-DDTHH:mm 格式。
function dateToLocalInput(date: Date): string {
  return `${date.getFullYear()}-${padTwo(date.getMonth() + 1)}-${padTwo(date.getDate())}T${padTwo(date.getHours())}:${padTwo(date.getMinutes())}`;
}

// isoToLocalInput 将服务端 ISO 时间转为本地 datetime-local 值。
function isoToLocalInput(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  return dateToLocalInput(date);
}

// localInputToRFC3339 将本地 datetime-local 值转为带显式时区偏移的 RFC3339 时间戳。
function localInputToRFC3339(localValue: string): string | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(localValue.trim());
  if (!match) return null;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const date = new Date(year, month - 1, day, hour, minute, 0, 0);
  if (Number.isNaN(date.getTime())) return null;
  const offsetMinutes = -date.getTimezoneOffset();
  const sign = offsetMinutes >= 0 ? '+' : '-';
  const absMinutes = Math.abs(offsetMinutes);
  const offsetHour = padTwo(Math.floor(absMinutes / 60));
  const offsetMinute = padTwo(absMinutes % 60);
  return `${match[1]}-${match[2]}-${match[3]}T${match[4]}:${match[5]}:00${sign}${offsetHour}:${offsetMinute}`;
}

// makeDefaultCreateDraft 构造新建表单初始草稿：默认一小时后的一次性安排，周期默认本机时区。
function makeDefaultCreateDraft(): ScheduleFormDraft {
  const oneHourLater = new Date(Date.now() + 60 * 60 * 1000);
  oneHourLater.setSeconds(0, 0);
  const defaultTZ = detectBrowserTimezone();
  return {
    title: '',
    context: '',
    triggerKind: 'once',
    atLocal: dateToLocalInput(oneHourLater),
    cron: '0 9 * * *',
    timezone: defaultTZ,
    initialTriggerKind: null,
    initialAtLocal: '',
    initialCron: '',
    initialTimezone: '',
  };
}

// makeEditDraft 从已有定时安排构造编辑表单草稿；若因过期一次性安排恢复进入编辑，默认预填一小时后的未来时间。
function makeEditDraft(item: ScheduleItem, resetExpiredOnceAt = false): ScheduleFormDraft {
  const isRecurring = item.cron !== null;
  let atLocal = isRecurring ? '' : isoToLocalInput(item.next_run_at);
  if (!isRecurring && resetExpiredOnceAt) {
    const oneHourLater = new Date(Date.now() + 60 * 60 * 1000);
    oneHourLater.setSeconds(0, 0);
    atLocal = dateToLocalInput(oneHourLater);
  }
  const cron = item.cron ?? '0 9 * * *';
  const timezone = item.timezone ?? detectBrowserTimezone();
  return {
    title: item.title,
    context: item.context,
    triggerKind: isRecurring ? 'recurring' : 'once',
    atLocal,
    cron,
    timezone,
    initialTriggerKind: isRecurring ? 'recurring' : 'once',
    initialAtLocal: isRecurring ? '' : isoToLocalInput(item.next_run_at),
    initialCron: item.cron ?? '',
    initialTimezone: item.timezone ?? '',
  };
}

// isExpiredPausedOneTime 判断一条已暂停的一次性安排是否已经过了原定触发时间。
function isExpiredPausedOneTime(item: ScheduleItem, nowMs: number): boolean {
  if (!item.paused || item.cron !== null) return false;
  const targetMs = new Date(item.next_run_at).getTime();
  return !Number.isNaN(targetMs) && targetMs <= nowMs;
}

// formatDateTime 将服务端 ISO 时间格式化为本地清晰中文时间。
function formatDateTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

// formatShortDateTime 用于左侧卡片紧凑展示下次触发时间。
function formatShortDateTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  return date.toLocaleString('zh-CN', {
    year: sameYear ? undefined : 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

// formatRelativeCountdown 计算下次触发时间相对于当前时刻的可读倒计时。
function formatRelativeCountdown(iso: string, nowMs: number): string {
  const targetMs = new Date(iso).getTime();
  if (Number.isNaN(targetMs)) return '';
  const diffSeconds = Math.round((targetMs - nowMs) / 1000);
  if (diffSeconds <= 30) return '即将触发';
  if (diffSeconds < 3600) return `${Math.ceil(diffSeconds / 60)} 分钟后`;
  const hours = Math.floor(diffSeconds / 3600);
  const minutes = Math.floor((diffSeconds % 3600) / 60);
  if (hours < 24) {
    return minutes > 0 ? `${hours} 小时 ${minutes} 分钟后` : `${hours} 小时后`;
  }
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours > 0 ? `${days} 天 ${remHours} 小时后` : `${days} 天后`;
}

// isNotFoundCause 判断失败是否由 404（安排已触发完成或已删除）导致。
function isNotFoundCause(cause: Cause.Cause<unknown>): boolean {
  const failure = Cause.findErrorOption(cause);
  return (
    Option.isSome(failure) &&
    failure.value instanceof HttpApiError &&
    failure.value.status === 404
  );
}

// ChatSchedules 在聊天页内以双栏模态框展示当前账号的全部定时安排，支持筛选、详情阅读与完整增删改查。
export function ChatSchedules({ token, onClose }: { token: string; onClose: () => void }) {
  const listAtom = schedulesAtom(token);
  const schedulesResult = useAtomValue(listAtom);
  const refreshSchedules = useAtomRefresh(listAtom);
  const createSchedule = useAtomSet(createScheduleAtom, { mode: 'promiseExit' });
  const updateSchedule = useAtomSet(updateScheduleAtom, { mode: 'promiseExit' });
  const deleteSchedule = useAtomSet(deleteScheduleAtom, { mode: 'promiseExit' });

  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [filterKind, setFilterKind] = useState<FilterKind>('all');
  const [searchText, setSearchText] = useState('');
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [mode, setMode] = useState<PanelMode>({ kind: 'view' });
  const [draft, setDraft] = useState<ScheduleFormDraft>(makeDefaultCreateDraft);
  const [confirmDeleteID, setConfirmDeleteID] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [actionError, setActionError] = useState('');
  const [notice, setNotice] = useState('');
  const [subAuthExpired, setSubAuthExpired] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [copiedContextID, setCopiedContextID] = useState<string | null>(null);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // 每 30 秒推进一次倒计时显示，确保打开看板期间“还有多久触发”持续准确。
  useEffect(() => {
    const timer = setInterval(() => setNowMs(Date.now()), 30000);
    return () => {
      clearInterval(timer);
      clearTimeout(copyTimer.current);
    };
  }, []);

  const authExpired =
    subAuthExpired ||
    (AsyncResult.isFailure(schedulesResult) && isAuthFailure(schedulesResult.cause));

  const schedules = AsyncResult.isSuccess(schedulesResult)
    ? schedulesResult.value.schedules
    : emptySchedules;

  const pausedCount = useMemo(
    () => schedules.filter((item) => item.paused).length,
    [schedules],
  );
  const activeCount = schedules.length - pausedCount;
  const recurringCount = useMemo(
    () => schedules.filter((item) => item.cron !== null).length,
    [schedules],
  );
  const onceCount = schedules.length - recurringCount;

  const filteredSchedules = useMemo(() => {
    const query = searchText.trim().toLowerCase();
    return schedules.filter((item) => {
      if (filterKind === 'recurring' && item.cron === null) return false;
      if (filterKind === 'once' && item.cron !== null) return false;
      if (filterKind === 'paused' && !item.paused) return false;
      if (!query) return true;
      return (
        item.title.toLowerCase().includes(query) ||
        item.context.toLowerCase().includes(query) ||
        (item.cron?.toLowerCase().includes(query) ?? false) ||
        (item.timezone?.toLowerCase().includes(query) ?? false)
      );
    });
  }, [schedules, filterKind, searchText]);

  // 列表更新后优先停留在当前选中的安排，否则回落到筛选后第一项或全部第一项。
  const activeSchedule = useMemo(() => {
    if (selectedID) {
      const matched = schedules.find((item) => item.id === selectedID);
      if (matched) return matched;
    }
    return filteredSchedules[0] ?? schedules[0] ?? null;
  }, [schedules, filteredSchedules, selectedID]);

  const timezoneOptions = useMemo(() => {
    const set = new Set<string>(commonTimezones);
    set.add(detectBrowserTimezone());
    if (draft.timezone.trim()) set.add(draft.timezone.trim());
    return [...set];
  }, [draft.timezone]);

  const openCreate = () => {
    if (submitting) return;
    setActionError('');
    setNotice('');
    setConfirmDeleteID(null);
    setDraft(makeDefaultCreateDraft());
    setMode({ kind: 'create' });
    setMobileListOpen(false);
  };

  const openEdit = (item: ScheduleItem, resumeOnSave = false) => {
    if (submitting) return;
    setActionError('');
    setNotice('');
    setConfirmDeleteID(null);
    setDraft(makeEditDraft(item, resumeOnSave));
    setMode({ kind: 'edit', scheduleID: item.id, resumeOnSave });
    setMobileListOpen(false);
  };

  const cancelEditor = () => {
    if (submitting) return;
    setActionError('');
    setMode({ kind: 'view' });
  };

  const handleRefresh = () => {
    setNotice('');
    setNowMs(Date.now());
    refreshSchedules();
  };

  const handleCopyContext = async (item: ScheduleItem) => {
    await navigator.clipboard.writeText(item.context);
    setCopiedContextID(item.id);
    clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedContextID(null), 1800);
  };

  // handleSave 统一校验表单草稿并调用新建或更新接口，成功后刷新列表并定位到目标安排。
  const handleSave = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;

    const title = draft.title.trim();
    const context = draft.context.trim();
    if (!title) {
      setActionError('请填写安排标题');
      return;
    }
    if (!context) {
      setActionError('请填写触发时交给 aether 的执行上下文');
      return;
    }

    setSubmitting(true);
    setActionError('');
    setNotice('');

    try {
      if (mode.kind === 'create') {
        let input: CreateScheduleInput;
        if (draft.triggerKind === 'once') {
          const at = localInputToRFC3339(draft.atLocal);
          if (!at) {
            setActionError('请选择有效的一次性触发时间');
            return;
          }
          input = { title, context, at };
        } else {
          const cron = draft.cron.trim();
          const timezone = draft.timezone.trim();
          if (!cron) {
            setActionError('请填写五段 Cron 表达式（分 时 日 月 周）');
            return;
          }
          if (!timezone) {
            setActionError('请填写有效的 IANA 时区（如 Asia/Shanghai）');
            return;
          }
          input = { title, context, cron, timezone };
        }

        const exit = await createSchedule({ token, input });
        if (Exit.isFailure(exit)) {
          if (isAuthFailure(exit.cause)) {
            setSubAuthExpired(true);
            return;
          }
          setActionError(formatCauseError(exit.cause, '新建定时安排失败，请稍后重试'));
          return;
        }
        setSelectedID(exit.value.id);
        setMode({ kind: 'view' });
        setNowMs(Date.now());
        refreshSchedules();
        return;
      }

      if (mode.kind === 'edit') {
        let input: UpdateScheduleInput;
        const resumePatch = mode.resumeOnSave ? { paused: false } : {};
        const timingChanged =
          Boolean(mode.resumeOnSave) ||
          draft.triggerKind !== draft.initialTriggerKind ||
          (draft.triggerKind === 'once'
            ? draft.atLocal !== draft.initialAtLocal
            : draft.cron.trim() !== draft.initialCron ||
              draft.timezone.trim() !== draft.initialTimezone);

        if (!timingChanged) {
          input = { title, context, ...resumePatch };
        } else if (draft.triggerKind === 'once') {
          const at = localInputToRFC3339(draft.atLocal);
          if (!at) {
            setActionError('请选择有效的一次性触发时间');
            return;
          }
          input = { title, context, at, ...resumePatch };
        } else {
          const cron = draft.cron.trim();
          const timezone = draft.timezone.trim();
          if (!cron) {
            setActionError('请填写五段 Cron 表达式（分 时 日 月 周）');
            return;
          }
          if (!timezone) {
            setActionError('请填写有效的 IANA 时区（如 Asia/Shanghai）');
            return;
          }
          input = { title, context, cron, timezone, ...resumePatch };
        }

        const exit = await updateSchedule({ token, scheduleID: mode.scheduleID, input });
        if (Exit.isFailure(exit)) {
          if (isAuthFailure(exit.cause)) {
            setSubAuthExpired(true);
            return;
          }
          if (isNotFoundCause(exit.cause)) {
            setMode({ kind: 'view' });
            setNotice('该定时安排已触发完成或已被删除，已为你刷新最新列表。');
            refreshSchedules();
            return;
          }
          setActionError(formatCauseError(exit.cause, '保存修改失败，请稍后重试'));
          return;
        }
        setSelectedID(exit.value.id);
        setMode({ kind: 'view' });
        setNowMs(Date.now());
        refreshSchedules();
      }
    } finally {
      setSubmitting(false);
    }
  };

  // handleTogglePaused 暂停或恢复当前定时安排；已过期的暂停一次性安排直接引导进入重设时间并恢复的编辑态。
  const handleTogglePaused = async (item: ScheduleItem) => {
    if (submitting) return;
    if (isExpiredPausedOneTime(item, Date.now())) {
      openEdit(item, true);
      return;
    }
    setSubmitting(true);
    setActionError('');
    setNotice('');
    setConfirmDeleteID(null);
    try {
      const exit = await updateSchedule({
        token,
        scheduleID: item.id,
        input: { paused: !item.paused },
      });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          setSubAuthExpired(true);
          return;
        }
        if (isNotFoundCause(exit.cause)) {
          setNotice('该定时安排已触发完成或已被删除，已为你刷新最新列表。');
          refreshSchedules();
          return;
        }
        // 服务端判定一次性安排原定时间已过时，直接切入重设时间并恢复。
        const failure = Cause.findErrorOption(exit.cause);
        if (
          item.paused &&
          item.cron === null &&
          Option.isSome(failure) &&
          failure.value instanceof HttpApiError &&
          failure.value.status === 400
        ) {
          setDraft(makeEditDraft(item, true));
          setMode({ kind: 'edit', scheduleID: item.id, resumeOnSave: true });
          setMobileListOpen(false);
          return;
        }
        setActionError(
          formatCauseError(exit.cause, item.paused ? '恢复定时安排失败，请稍后重试' : '暂停定时安排失败，请稍后重试'),
        );
        return;
      }
      setSelectedID(exit.value.id);
      setNowMs(Date.now());
      refreshSchedules();
    } finally {
      setSubmitting(false);
    }
  };

  // handleDelete 删除当前确认中的定时安排，并在成功后切换到相邻安排或空态。
  const handleDelete = async (scheduleID: string) => {
    if (submitting) return;
    setSubmitting(true);
    setActionError('');
    setNotice('');
    try {
      const exit = await deleteSchedule({ token, scheduleID });
      if (Exit.isFailure(exit)) {
        if (isAuthFailure(exit.cause)) {
          setSubAuthExpired(true);
          return;
        }
        if (isNotFoundCause(exit.cause)) {
          setConfirmDeleteID(null);
          setNotice('该定时安排已触发完成或已被删除，已为你刷新最新列表。');
          refreshSchedules();
          return;
        }
        setActionError(formatCauseError(exit.cause, '删除定时安排失败，请稍后重试'));
        return;
      }
      setConfirmDeleteID(null);
      if (selectedID === scheduleID) {
        const nextItem = schedules.find((item) => item.id !== scheduleID);
        setSelectedID(nextItem?.id ?? null);
      }
      setNowMs(Date.now());
      refreshSchedules();
    } finally {
      setSubmitting(false);
    }
  };

  const applyQuickOnceTime = (targetDate: Date) => {
    targetDate.setSeconds(0, 0);
    setDraft((prev) => ({ ...prev, triggerKind: 'once', atLocal: dateToLocalInput(targetDate) }));
    setActionError('');
  };

  const hasLoaded = AsyncResult.isSuccess(schedulesResult);
  const showWorkspace = hasLoaded && (schedules.length > 0 || mode.kind !== 'view');

  return (
    <ModalDialog
      open
      canClose={!submitting}
      closeOnBackdrop={!submitting}
      className="aether-dialog open:flex flex-col w-[min(1040px,calc(100vw-48px))] h-app-dialog max-w-none max-h-none text-sm leading-5 max-md:w-full max-md:h-app-screen max-md:m-0 max-md:border-0 max-md:rounded-none"
      ariaLabelledBy="chat-schedules-title"
      onClose={onClose}
    >
      <header className="flex-none flex items-center justify-between gap-3 px-5 pt-4 pb-3.5 border-b border-line bg-surface max-md:px-3.5 max-md:pt-safe max-md:pb-3">
        <div className="flex items-center gap-2 min-w-0">
          {!authExpired && showWorkspace && mode.kind === 'view' && schedules.length > 0 && (
            <button
              type="button"
              className="aether-btn-secondary hidden max-md:inline-flex min-h-[34px] px-3 py-1 text-[13px]"
              aria-label={mobileListOpen ? '返回详情' : '展开安排列表'}
              aria-expanded={mobileListOpen}
              onClick={() => setMobileListOpen((open) => !open)}
            >
              {mobileListOpen ? '详情' : '列表'}
            </button>
          )}
          <div className="min-w-0">
            <h2
              id="chat-schedules-title"
              className="m-0 text-lg leading-6 font-semibold tracking-tight"
            >
              定时安排
            </h2>
            <p className="mt-0.5 text-[12.5px] leading-[18px] text-ink-muted truncate max-md:hidden">
              {hasLoaded
                ? schedules.length > 0
                  ? pausedCount > 0
                    ? `生效中 ${activeCount} 项 · 已暂停 ${pausedCount} 项 · ${recurringCount} 项周期 · ${onceCount} 项一次性`
                    : `当前生效 ${activeCount} 项 · ${recurringCount} 项周期 · ${onceCount} 项一次性`
                  : '管理 aether 的一次性与周期定时安排'
                : '管理 aether 的一次性与周期定时安排'}
            </p>
          </div>
        </div>

        <div className="flex-none flex items-center gap-2">
          {!authExpired && hasLoaded && (
            <>
              <button
                type="button"
                className="aether-btn-primary min-h-[34px] px-3 py-1 text-[13px]"
                disabled={submitting}
                onClick={openCreate}
              >
                新建安排
              </button>
              <button
                type="button"
                className="aether-btn-secondary min-h-[34px] px-3 py-1 text-[13px]"
                disabled={schedulesResult.waiting || submitting}
                onClick={handleRefresh}
              >
                刷新
              </button>
            </>
          )}
          <button
            type="button"
            className="aether-dialog-close"
            aria-label="关闭"
            disabled={submitting}
            onClick={onClose}
          >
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
              当前会话已过期，请刷新页面或重新登录后管理定时安排。
            </p>
            <button type="button" className="aether-btn-primary" onClick={onClose}>
              关闭
            </button>
          </section>
        </div>
      ) : AsyncResult.isInitial(schedulesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="status"
        >
          <p>正在读取定时安排…</p>
        </div>
      ) : AsyncResult.isFailure(schedulesResult) ? (
        <div
          className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted"
          role="alert"
        >
          <section className="w-[400px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-2.5">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">无法读取定时安排</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              {formatCauseError(schedulesResult.cause, '定时安排加载失败，请稍后重试')}
            </p>
            <button type="button" className="aether-btn-primary" onClick={handleRefresh}>
              重新加载
            </button>
          </section>
        </div>
      ) : !showWorkspace ? (
        <div className="flex-1 min-h-0 flex items-center justify-center p-7 bg-canvas text-center text-ink-muted">
          <section className="w-[420px] max-w-full px-6 py-7 border border-line rounded-lg bg-surface text-ink shadow-card flex flex-col items-center gap-3">
            <h3 className="m-0 text-[17px] leading-6 font-semibold">还没有定时安排</h3>
            <p className="m-0 text-sm leading-[22px] text-ink-muted">
              到期时 aether 会自动收到你保存的上下文并执行提醒、巡检或周期总结；你也可以直接在这里新建。
            </p>
            {notice && (
              <p className="m-0 px-3 py-2 rounded-sm bg-gold-soft text-xs text-warning">{notice}</p>
            )}
            <button type="button" className="aether-btn-primary" onClick={openCreate}>
              新建定时安排
            </button>
          </section>
        </div>
      ) : (
        <div className="flex-1 min-h-0 flex bg-canvas">
          <aside
            className={`flex-none w-[310px] flex flex-col min-h-0 bg-surface-muted border-r border-line ${
              mobileListOpen ? 'max-md:w-full max-md:border-r-0' : 'max-md:hidden'
            }`}
            aria-label="定时安排列表"
          >
            <div className="flex-none px-3 pt-3 pb-2.5 border-b border-line flex flex-col gap-2.5">
              <div
                className="grid grid-cols-4 gap-1 p-1 rounded-md bg-canvas border border-line"
                role="tablist"
                aria-label="按触发类型与状态筛选"
              >
                {(
                  [
                    { key: 'all', label: `全部 ${schedules.length}` },
                    { key: 'recurring', label: `周期 ${recurringCount}` },
                    { key: 'once', label: `单次 ${onceCount}` },
                    { key: 'paused', label: `暂停 ${pausedCount}` },
                  ] as const
                ).map((tab) => {
                  const active = filterKind === tab.key;
                  return (
                    <button
                      key={tab.key}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      className={`h-7 px-1.5 rounded-sm text-xs font-medium whitespace-nowrap transition-colors ${
                        active
                          ? 'bg-surface text-ink font-semibold shadow-row'
                          : 'bg-transparent text-ink-muted hover:text-ink'
                      }`}
                      onClick={() => setFilterKind(tab.key)}
                    >
                      {tab.label}
                    </button>
                  );
                })}
              </div>
              <input
                type="search"
                className="w-full h-9 px-2.5 py-1.5 border border-line-strong rounded-md bg-canvas text-ink text-[13px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                aria-label="搜索定时安排"
                placeholder="搜索标题、上下文或 Cron…"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
              />
            </div>

            <div
              className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2.5 pt-2.5 pb-4.5 max-md:pb-safe flex flex-col gap-1.5"
              role="listbox"
              aria-label="全部定时安排"
            >
              {schedules.length === 0 ? (
                <p className="px-3.5 py-5 text-[13px] text-ink-muted text-center">
                  暂无已保存的安排，在右侧填写即可创建。
                </p>
              ) : filteredSchedules.length === 0 ? (
                <p className="px-3.5 py-5 text-[13px] text-ink-muted text-center">
                  没有符合当前筛选条件的定时安排
                </p>
              ) : (
                filteredSchedules.map((item) => {
                  const isActive = mode.kind === 'view' && activeSchedule?.id === item.id;
                  const isEditingThis = mode.kind === 'edit' && mode.scheduleID === item.id;
                  const isRecurring = item.cron !== null;
                  const expiredPaused = isExpiredPausedOneTime(item, nowMs);
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="option"
                      aria-selected={isActive || isEditingThis}
                      disabled={submitting}
                      className={`w-full flex flex-col gap-1.5 px-3 py-2.5 border rounded-md text-left transition-colors ${
                        isActive || isEditingThis
                          ? 'bg-surface border-line text-ink shadow-row'
                          : 'bg-transparent border-transparent text-ink-secondary hover:bg-quote-surface hover:text-ink'
                      } ${item.paused && !isActive && !isEditingThis ? 'opacity-75' : ''}`}
                      onClick={() => {
                        setSelectedID(item.id);
                        setConfirmDeleteID(null);
                        setActionError('');
                        setNotice('');
                        setMode({ kind: 'view' });
                        setMobileListOpen(false);
                      }}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <span className="flex-1 min-w-0 text-[13.5px] leading-5 font-semibold text-ink break-words line-clamp-2">
                          {item.title}
                        </span>
                        <div className="flex-none flex items-center gap-1">
                          {item.paused && (
                            <span className="px-1.5 py-0.5 rounded-xs border border-line bg-canvas text-ink-muted text-[11px] font-semibold leading-4 whitespace-nowrap">
                              已暂停
                            </span>
                          )}
                          <span
                            className={`px-1.5 py-0.5 rounded-xs text-[11px] font-semibold leading-4 whitespace-nowrap ${
                              isRecurring
                                ? 'bg-surface-muted text-accent-text'
                                : 'bg-gold-soft text-warning'
                            }`}
                          >
                            {isRecurring ? '周期' : '单次'}
                          </span>
                        </div>
                      </div>
                      <div className="flex items-center justify-between gap-2 text-xs text-ink-muted">
                        <span
                          className={`truncate ${item.paused ? 'text-ink-muted' : 'font-medium text-ink-secondary'}`}
                        >
                          {item.paused
                            ? expiredPaused
                              ? '已暂停 · 原定时间已过'
                              : '已暂停'
                            : formatRelativeCountdown(item.next_run_at, nowMs)}
                        </span>
                        <span
                          className={`flex-none text-[11.5px] ${
                            item.paused && isRecurring ? '' : 'font-mono tabular-nums'
                          }`}
                        >
                          {item.paused && isRecurring
                            ? '恢复后重算'
                            : formatShortDateTime(item.next_run_at)}
                        </span>
                      </div>
                      {isRecurring && (
                        <div className="font-mono text-[11.5px] text-ink-muted truncate">
                          {item.cron} · {item.timezone}
                        </div>
                      )}
                    </button>
                  );
                })
              )}
            </div>
          </aside>

          <section
            className={`flex-1 min-w-0 min-h-0 flex flex-col bg-canvas ${
              mobileListOpen ? 'max-md:hidden' : ''
            }`}
            aria-label={mode.kind === 'view' ? '定时安排详情' : '编辑定时安排'}
          >
            {mode.kind !== 'view' ? (
              <form
                className="flex-1 min-h-0 flex flex-col"
                onSubmit={(event) => void handleSave(event)}
              >
                <div className="flex-none flex items-center justify-between gap-3 px-5 py-2.5 max-md:px-3.5 bg-surface border-b border-line">
                  <span className="text-sm font-semibold text-ink">
                    {mode.kind === 'create'
                      ? '新建定时安排'
                      : mode.resumeOnSave
                        ? '重设时间并恢复'
                        : '编辑定时安排'}
                  </span>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      className="aether-btn-secondary min-h-[34px] px-3 py-1 text-[13px]"
                      disabled={submitting}
                      onClick={cancelEditor}
                    >
                      取消
                    </button>
                    <button
                      type="submit"
                      className="aether-btn-primary min-h-[34px] px-3.5 py-1 text-[13px]"
                      disabled={submitting}
                    >
                      {submitting
                        ? '保存中…'
                        : mode.kind === 'create'
                          ? '创建安排'
                          : mode.resumeOnSave
                            ? '保存并恢复'
                            : '保存修改'}
                    </button>
                  </div>
                </div>

                <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3.5 max-md:pt-4 max-md:pb-safe">
                  <div className="max-w-[760px] mx-auto px-6 py-5 max-md:px-4 max-md:py-4 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card flex flex-col gap-5">
                    {mode.kind === 'edit' && mode.resumeOnSave && (
                      <p className="m-0 px-3.5 py-2.5 rounded-sm bg-gold-soft text-[13px] text-warning">
                        该一次性安排的原定触发时间已过，请重新选择未来时间（或改为周期安排）后保存以恢复。
                      </p>
                    )}
                    {actionError && (
                      <p
                        className="m-0 px-3.5 py-2.5 rounded-sm bg-error-soft text-[13px] text-error"
                        role="alert"
                      >
                        {actionError}
                      </p>
                    )}

                    <label className="flex flex-col gap-1.5">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[13px] font-semibold text-ink">标题</span>
                        <span className="font-mono text-[11.5px] text-ink-muted tabular-nums">
                          {Array.from(draft.title).length} / 160
                        </span>
                      </div>
                      <input
                        type="text"
                        maxLength={160}
                        required
                        disabled={submitting}
                        placeholder="例如：每天早上汇总今日待办"
                        value={draft.title}
                        className="w-full h-10 px-3 border border-line-strong rounded-md bg-canvas text-ink text-sm transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                        onChange={(event) => {
                          setDraft((prev) => ({ ...prev, title: event.currentTarget.value }));
                          setActionError('');
                        }}
                      />
                    </label>

                    <div className="flex flex-col gap-2.5">
                      <span className="text-[13px] font-semibold text-ink">触发方式</span>
                      <div
                        className="inline-grid grid-cols-2 gap-1 p-1 rounded-md bg-canvas border border-line self-start"
                        role="radiogroup"
                        aria-label="选择触发方式"
                      >
                        <button
                          type="button"
                          role="radio"
                          aria-checked={draft.triggerKind === 'once'}
                          disabled={submitting}
                          className={`h-8 px-3.5 rounded-sm text-[13px] font-medium transition-colors ${
                            draft.triggerKind === 'once'
                              ? 'bg-surface text-ink font-semibold shadow-row'
                              : 'bg-transparent text-ink-muted hover:text-ink'
                          }`}
                          onClick={() => {
                            const fallbackAt =
                              draft.atLocal ||
                              dateToLocalInput(new Date(Date.now() + 60 * 60 * 1000));
                            setDraft((prev) => ({
                              ...prev,
                              triggerKind: 'once',
                              atLocal: fallbackAt,
                            }));
                            setActionError('');
                          }}
                        >
                          一次性
                        </button>
                        <button
                          type="button"
                          role="radio"
                          aria-checked={draft.triggerKind === 'recurring'}
                          disabled={submitting}
                          className={`h-8 px-3.5 rounded-sm text-[13px] font-medium transition-colors ${
                            draft.triggerKind === 'recurring'
                              ? 'bg-surface text-ink font-semibold shadow-row'
                              : 'bg-transparent text-ink-muted hover:text-ink'
                          }`}
                          onClick={() => {
                            setDraft((prev) => ({
                              ...prev,
                              triggerKind: 'recurring',
                              cron: prev.cron || '0 9 * * *',
                              timezone: prev.timezone || detectBrowserTimezone(),
                            }));
                            setActionError('');
                          }}
                        >
                          周期（Cron）
                        </button>
                      </div>

                      {draft.triggerKind === 'once' ? (
                        <div className="flex flex-col gap-2.5 p-3.5 rounded-md bg-canvas border border-line">
                          <label className="flex flex-col gap-1.5">
                            <span className="text-xs font-semibold text-ink-secondary">
                              触发时间（按当前设备时区）
                            </span>
                            <input
                              type="datetime-local"
                              required
                              disabled={submitting}
                              value={draft.atLocal}
                              className="w-full h-10 px-3 border border-line-strong rounded-md bg-surface text-ink font-mono text-[13.5px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                              onChange={(event) => {
                                setDraft((prev) => ({
                                  ...prev,
                                  atLocal: event.currentTarget.value,
                                }));
                                setActionError('');
                              }}
                            />
                          </label>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <button
                              type="button"
                              disabled={submitting}
                              className="h-7 px-2.5 rounded-full border border-line-strong bg-surface text-xs text-ink-secondary hover:bg-surface-muted hover:text-ink transition-colors"
                              onClick={() => applyQuickOnceTime(new Date(Date.now() + 30 * 60000))}
                            >
                              30 分钟后
                            </button>
                            <button
                              type="button"
                              disabled={submitting}
                              className="h-7 px-2.5 rounded-full border border-line-strong bg-surface text-xs text-ink-secondary hover:bg-surface-muted hover:text-ink transition-colors"
                              onClick={() => applyQuickOnceTime(new Date(Date.now() + 60 * 60000))}
                            >
                              1 小时后
                            </button>
                            <button
                              type="button"
                              disabled={submitting}
                              className="h-7 px-2.5 rounded-full border border-line-strong bg-surface text-xs text-ink-secondary hover:bg-surface-muted hover:text-ink transition-colors"
                              onClick={() => {
                                const tomorrow = new Date();
                                tomorrow.setDate(tomorrow.getDate() + 1);
                                tomorrow.setHours(9, 0, 0, 0);
                                applyQuickOnceTime(tomorrow);
                              }}
                            >
                              明天 09:00
                            </button>
                          </div>
                          <p className="m-0 text-xs text-ink-muted">
                            一次性安排在到期投递给 aether 后会自动从列表中移除。
                          </p>
                        </div>
                      ) : (
                        <div className="flex flex-col gap-3 p-3.5 rounded-md bg-canvas border border-line">
                          <div className="grid grid-cols-2 max-sm:grid-cols-1 gap-3">
                            <label className="flex flex-col gap-1.5">
                              <span className="text-xs font-semibold text-ink-secondary">
                                Cron 表达式（分 时 日 月 周）
                              </span>
                              <input
                                type="text"
                                required
                                disabled={submitting}
                                placeholder="0 9 * * 1-5"
                                value={draft.cron}
                                className="w-full h-10 px-3 border border-line-strong rounded-md bg-surface text-ink font-mono text-[13.5px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                                onChange={(event) => {
                                  setDraft((prev) => ({
                                    ...prev,
                                    cron: event.currentTarget.value,
                                  }));
                                  setActionError('');
                                }}
                              />
                            </label>
                            <label className="flex flex-col gap-1.5">
                              <span className="text-xs font-semibold text-ink-secondary">
                                时区（IANA）
                              </span>
                              <input
                                type="text"
                                list="schedule-timezone-options"
                                required
                                disabled={submitting}
                                placeholder="Asia/Shanghai"
                                value={draft.timezone}
                                className="w-full h-10 px-3 border border-line-strong rounded-md bg-surface text-ink font-mono text-[13.5px] transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                                onChange={(event) => {
                                  setDraft((prev) => ({
                                    ...prev,
                                    timezone: event.currentTarget.value,
                                  }));
                                  setActionError('');
                                }}
                              />
                              <datalist id="schedule-timezone-options">
                                {timezoneOptions.map((tz) => (
                                  <option key={tz} value={tz} />
                                ))}
                              </datalist>
                            </label>
                          </div>

                          <div className="flex flex-wrap items-center gap-1.5">
                            {cronPresets.map((preset) => (
                              <button
                                key={preset.value}
                                type="button"
                                disabled={submitting}
                                className="h-7 px-2.5 rounded-full border border-line-strong bg-surface text-xs text-ink-secondary hover:bg-surface-muted hover:text-ink transition-colors"
                                onClick={() => {
                                  setDraft((prev) => ({ ...prev, cron: preset.value }));
                                  setActionError('');
                                }}
                              >
                                {preset.label}
                              </button>
                            ))}
                          </div>

                          <p className="m-0 text-xs text-ink-muted">
                            标准五段 Cron（例如 <code className="font-mono">0 9 * * 1-5</code>{' '}
                            代表工作日 09:00）；保存后由后端自动推算下一次触发时刻。
                          </p>
                        </div>
                      )}
                    </div>

                    <label className="flex flex-col gap-1.5">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[13px] font-semibold text-ink">执行上下文</span>
                        <span className="font-mono text-[11.5px] text-ink-muted tabular-nums">
                          {Array.from(draft.context).length} / 24000
                        </span>
                      </div>
                      <textarea
                        rows={8}
                        maxLength={24000}
                        required
                        disabled={submitting}
                        placeholder="写清到期后希望 aether 做什么、需要哪些背景信息，以及希望怎样回复你…"
                        value={draft.context}
                        className="w-full min-h-[168px] px-3 py-2.5 border border-line-strong rounded-md bg-canvas text-ink text-sm leading-6 resize-y transition-[border-color,box-shadow] focus:border-forest-border focus:shadow-focus-ring focus-visible:outline-none"
                        onChange={(event) => {
                          setDraft((prev) => ({ ...prev, context: event.currentTarget.value }));
                          setActionError('');
                        }}
                      />
                    </label>
                  </div>
                </div>
              </form>
            ) : !activeSchedule ? (
              <div className="flex-1 min-h-0 flex items-center justify-center p-7 text-center text-ink-muted">
                <p>从左侧选择一条定时安排查看详情</p>
              </div>
            ) : (
              <>
                <div className="flex-none flex items-center justify-between gap-3 px-5 py-2.5 max-md:px-3.5 bg-surface border-b border-line">
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`flex-none px-2 py-0.5 rounded-xs text-xs font-semibold whitespace-nowrap ${
                        activeSchedule.cron !== null
                          ? 'bg-surface-muted text-accent-text'
                          : 'bg-gold-soft text-warning'
                      }`}
                    >
                      {activeSchedule.cron !== null ? '周期安排' : '一次性安排'}
                    </span>
                    {activeSchedule.paused && (
                      <span className="flex-none px-2 py-0.5 rounded-xs border border-line bg-canvas text-ink-muted text-xs font-semibold whitespace-nowrap">
                        已暂停
                      </span>
                    )}
                    <span className="text-xs text-ink-muted truncate">
                      {activeSchedule.paused
                        ? '已暂停，不会触发'
                        : formatRelativeCountdown(activeSchedule.next_run_at, nowMs)}
                    </span>
                  </div>

                  <div className="flex-none flex items-center gap-2">
                    {confirmDeleteID === activeSchedule.id ? (
                      <>
                        <span className="text-xs text-error max-sm:hidden">确认删除？</span>
                        <button
                          type="button"
                          className="h-8 px-3 border border-error rounded-[10px] bg-error-soft text-error text-[13px] font-semibold transition-colors"
                          disabled={submitting}
                          onClick={() => void handleDelete(activeSchedule.id)}
                        >
                          {submitting ? '删除中…' : '确认删除'}
                        </button>
                        <button
                          type="button"
                          className="aether-btn-secondary min-h-[32px] px-2.5 py-1 text-[13px]"
                          disabled={submitting}
                          onClick={() => setConfirmDeleteID(null)}
                        >
                          取消
                        </button>
                      </>
                    ) : (
                      <>
                        <button
                          type="button"
                          className={
                            activeSchedule.paused
                              ? 'aether-btn-primary min-h-[34px] px-3 py-1 text-[13px]'
                              : 'aether-btn-secondary min-h-[34px] px-3 py-1 text-[13px]'
                          }
                          disabled={submitting}
                          onClick={() => void handleTogglePaused(activeSchedule)}
                        >
                          {activeSchedule.paused ? '恢复' : '暂停'}
                        </button>
                        <button
                          type="button"
                          className="aether-btn-secondary min-h-[34px] px-3 py-1 text-[13px]"
                          disabled={submitting}
                          onClick={() => openEdit(activeSchedule)}
                        >
                          编辑
                        </button>
                        <button
                          type="button"
                          className="h-[34px] px-3 border border-line-strong rounded-[10px] bg-surface text-error text-[13px] font-medium transition-colors hover:enabled:bg-error-soft"
                          disabled={submitting}
                          onClick={() => {
                            setActionError('');
                            setConfirmDeleteID(activeSchedule.id);
                          }}
                        >
                          删除
                        </button>
                      </>
                    )}
                  </div>
                </div>

                <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-6 pt-5 pb-9 max-md:px-3.5 max-md:pt-4 max-md:pb-safe">
                  <article className="max-w-[780px] mx-auto px-7 pt-6 pb-7 max-md:px-4.5 max-md:pt-5 max-md:pb-6 border border-line rounded-lg max-md:rounded-md bg-surface shadow-card flex flex-col gap-5">
                    {notice && (
                      <p className="m-0 px-3.5 py-2.5 rounded-sm bg-gold-soft text-[13px] text-warning">
                        {notice}
                      </p>
                    )}
                    {actionError && (
                      <p
                        className="m-0 px-3.5 py-2.5 rounded-sm bg-error-soft text-[13px] text-error"
                        role="alert"
                      >
                        {actionError}
                      </p>
                    )}

                    <h3 className="m-0 text-xl leading-7 font-semibold text-ink break-words">
                      {activeSchedule.title}
                    </h3>

                    <dl className="m-0 grid grid-cols-2 max-sm:grid-cols-1 gap-3 p-4 rounded-md bg-canvas border border-line">
                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">下次触发</dt>
                        <dd className="m-0 font-mono text-[13.5px] font-semibold text-ink tabular-nums">
                          {activeSchedule.paused ? (
                            <span className="font-sans font-medium text-ink-secondary">
                              {activeSchedule.cron !== null
                                ? '已暂停（恢复后按 Cron 重算）'
                                : isExpiredPausedOneTime(activeSchedule, nowMs)
                                  ? `已暂停（原定 ${formatDateTime(activeSchedule.next_run_at)} 已过，恢复需重设时间）`
                                  : `已暂停（原定 ${formatDateTime(activeSchedule.next_run_at)}）`}
                            </span>
                          ) : (
                            formatDateTime(activeSchedule.next_run_at)
                          )}
                        </dd>
                      </div>

                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">触发规则</dt>
                        <dd className="m-0 text-[13.5px] text-ink">
                          {activeSchedule.cron !== null ? (
                            <code className="font-mono font-semibold">{activeSchedule.cron}</code>
                          ) : (
                            '一次性（投递后自动移除）'
                          )}
                        </dd>
                      </div>

                      {activeSchedule.timezone !== null && (
                        <div className="flex flex-col gap-0.5">
                          <dt className="text-xs font-medium text-ink-muted">执行时区</dt>
                          <dd className="m-0 font-mono text-[13.5px] text-ink">
                            {activeSchedule.timezone}
                          </dd>
                        </div>
                      )}

                      <div className="flex flex-col gap-0.5">
                        <dt className="text-xs font-medium text-ink-muted">创建与更新</dt>
                        <dd className="m-0 text-xs leading-5 text-ink-secondary tabular-nums">
                          创建于 {formatDateTime(activeSchedule.created_at)}
                          {activeSchedule.updated_at !== activeSchedule.created_at &&
                            ` · 更新于 ${formatDateTime(activeSchedule.updated_at)}`}
                        </dd>
                      </div>
                    </dl>

                    <section className="flex flex-col gap-2">
                      <div className="flex items-center justify-between gap-2">
                        <h4 className="m-0 text-[13px] font-semibold text-ink-secondary">
                          执行上下文
                        </h4>
                        <button
                          type="button"
                          className="aether-btn-secondary min-h-[30px] px-2.5 py-0.5 text-xs"
                          onClick={() => void handleCopyContext(activeSchedule)}
                        >
                          {copiedContextID === activeSchedule.id ? '已复制' : '复制内容'}
                        </button>
                      </div>
                      <div className="px-4 py-3.5 rounded-md border border-line bg-canvas text-[14.5px] leading-6 text-ink whitespace-pre-wrap break-words">
                        {activeSchedule.context}
                      </div>
                    </section>
                  </article>
                </div>
              </>
            )}
          </section>
        </div>
      )}
    </ModalDialog>
  );
}
