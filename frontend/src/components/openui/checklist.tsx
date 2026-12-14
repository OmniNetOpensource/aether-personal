// 本文件把持久清单渲染为可在对话中直接勾选的 OpenUI 面板。

import { useMemo } from 'react';
import { useAtomValue, useAtomSet, useAtomRefresh } from '@effect/atom-react';
import { Option } from 'effect';
import { AsyncResult } from 'effect/reactivity';
import { defineComponent } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { chatStateAtom } from '../../lib/runtime.js';
import { checklistAtoms, type ChecklistSnapshot, type Edit } from '../../lib/checklists.js';

// 进度和条目从同一份视图计算，保存失败时回到最近一次确认的状态。
function ChecklistPanel({
  snapshot,
  edits,
  change,
}: {
  snapshot: ChecklistSnapshot;
  edits: ReadonlyMap<string, Edit>;
  change: (input: { itemId: string; checked: boolean }) => void;
}) {
  const rows = snapshot.items.map((item) => {
    const edit = edits.get(item.id);
    return { ...item, edit, checked: edit && !edit.failed ? edit.checked : item.checked };
  });
  const completed = rows.filter((row) => row.checked).length;
  return (
    <div className="openui-panel">
      <div className="flex items-start justify-between gap-3">
        <h3 className="min-w-0 text-[17px] leading-6 font-semibold">{snapshot.title}</h3>
        <span
          className="shrink-0 rounded-full bg-surface-muted px-2.5 py-0.5 text-[13px] leading-5 text-ink-secondary tabular-nums"
          aria-live="polite"
        >
          {completed} / {rows.length}
        </span>
      </div>
      {rows.length === 0 ? (
        <p className="mt-3 text-[14px] text-ink-muted">暂无条目</p>
      ) : (
        <>
          <div className="mt-3 mb-1.5 h-1 overflow-hidden rounded-full bg-surface-muted">
            <div
              className="h-full rounded-full bg-gold"
              style={{ width: `${(100 * completed) / rows.length}%` }}
            />
          </div>
          <div className="divide-y divide-line">
            {rows.map(({ id, content, checked, edit }) => (
              <div key={id} className="flex items-center gap-3">
                <label className="flex min-h-11 min-w-0 flex-1 cursor-pointer items-start gap-3 py-[11px] text-[15px] leading-[22px]">
                  <input
                    type="checkbox"
                    className="mt-[3px] size-4 shrink-0 cursor-pointer accent-primary-action"
                    checked={checked}
                    onChange={(event) =>
                      change({ itemId: id, checked: event.currentTarget.checked })
                    }
                  />
                  <span className={checked ? 'text-ink-muted line-through' : 'text-ink'}>
                    {content}
                  </span>
                  {!edit?.failed && (
                    <span className="ml-auto shrink-0 text-[13px] text-ink-muted">
                      {edit ? '保存中' : checked ? '已完成' : '待完成'}
                    </span>
                  )}
                </label>
                {edit?.failed && (
                  <button
                    type="button"
                    className="shrink-0 text-[13px] text-error"
                    onClick={() => change({ itemId: id, checked: edit.checked })}
                  >
                    保存失败，重试
                  </button>
                )}
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}

// 保持会话索引的强引用，让历史消息和新回复在挂载期间共用清单。
function LiveChecklist({ id, token }: { id: string; token: string }) {
  const lists = useMemo(() => checklistAtoms(token), [token]);
  const atoms = useMemo(() => lists(id), [lists, id]);
  const remote = useAtomValue(atoms.remote);
  const saved = useAtomValue(atoms.saved);
  const edits = useAtomValue(atoms.edits);
  const change = useAtomSet(atoms.change);
  const refresh = useAtomRefresh(atoms.remote);
  // 离线时保留上次快照与失败条目的重试入口，迟到的读取不能覆盖新回执。
  const fetched = Option.getOrNull(AsyncResult.value(remote));
  const snapshot = saved && (!fetched || saved.version > fetched.version) ? saved : fetched;
  if (!snapshot && !AsyncResult.isFailure(remote))
    return <div className="openui-panel text-[14px] text-ink-muted">正在读取清单…</div>;
  return (
    <>
      {snapshot && <ChecklistPanel snapshot={snapshot} edits={edits} change={change} />}
      {AsyncResult.isFailure(remote) && (
        <button type="button" className="text-[14px] text-error" onClick={refresh}>
          {snapshot ? '清单刷新失败，重试' : '清单加载失败，重试'}
        </button>
      )}
    </>
  );
}

// 流式生成的引用完整后再发起读取，禁止把任意文本拼进路径。
export const Checklist = defineComponent({
  name: 'Checklist',
  description: 'Interactive saved checklist by ID.',
  props: z.object({ id: z.string() }),
  component: function ChecklistReference({ props }) {
    const token = useAtomValue(chatStateAtom, (state) => state.token);
    if (!token || !z.uuid().safeParse(props.id).success) return null;
    return <LiveChecklist token={token} id={props.id.toLowerCase()} />;
  },
});
