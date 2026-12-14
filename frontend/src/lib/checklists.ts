// 本文件管理同一登录会话内清单的共享快照、乐观勾选与按条目串行保存。

import { Effect, Result, Schema } from 'effect';
import { HttpBody } from 'effect/http';
import { Atom } from 'effect/reactivity';
import { ApiClient } from './api.js';
import { appRuntime, chatStateAtom } from './runtime.js';

// 读取和写入都返回整张卡片，用版本号排除并行请求中迟到的旧快照。
const snapshotSchema = Schema.Struct({
  id: Schema.String,
  title: Schema.String,
  version: Schema.Number,
  items: Schema.Array(
    Schema.Struct({ id: Schema.String, content: Schema.String, checked: Schema.Boolean }),
  ),
});
export type ChecklistSnapshot = typeof snapshotSchema.Type;

// 保存失败保留用户的最后一次意图，重试仍发送明确的目标状态。
export type Edit = { checked: boolean; failed: boolean };
type Change = { itemId: string; checked: boolean };

// 普通聊天更新不触发重新加载，只有清单版本改变时才刷新挂载中的卡片。
const versionAtom = Atom.map(chatStateAtom, (state) => state.checklistVersion);

// 相同清单的多处引用共享请求和写入队列，按登录令牌隔离。
export const checklistAtoms = Atom.family((token: string) =>
  Atom.family((id: string) => {
    const path = `/api/checklists/${id}`;
    const remote = appRuntime.atom((get) => {
      get(versionAtom);
      return Effect.gen(function* () {
        const api = yield* ApiClient;
        return yield* api.requestJson(path, token, snapshotSchema, {
          fallbackError: '无法读取清单',
        });
      });
    });
    const saved = Atom.make<ChecklistSnapshot | null>(null);
    const edits = Atom.make<ReadonlyMap<string, Edit>>(new Map());
    // 同一条目已有请求时只更新目标值，等待原请求结束再提交最新值。不同条目可并行。
    const change = appRuntime
      .fn<Change>()(
        ({ itemId, checked }, { registry }) =>
          Effect.gen(function* () {
            const current = registry.get(edits).get(itemId);
            registry.set(
              edits,
              new Map(registry.get(edits)).set(itemId, { checked, failed: false }),
            );
            if (current && !current.failed) return;
            // 虚拟列表滚出屏幕会卸载卡片，在最后一次写入结束前保留尚未提交的目标值。
            const release = registry.mount(edits);
            try {
              const api = yield* ApiClient;
              let target = checked;
              while (true) {
                const result = yield* Effect.result(
                  api.requestJson(`${path}/items/${itemId}`, token, snapshotSchema, {
                    method: 'PATCH',
                    body: HttpBody.jsonUnsafe({ checked: target }),
                    fallbackError: '清单未保存',
                  }),
                );
                const next = new Map(registry.get(edits));
                const latest = next.get(itemId);
                if (!latest) return;
                if (Result.isSuccess(result)) {
                  if (result.success.version > (registry.get(saved)?.version ?? 0))
                    registry.set(saved, result.success);
                }
                if (latest.checked !== target) {
                  target = latest.checked;
                  continue;
                }
                // 失败可能发生在服务端提交之后，重新拉取一次以消除超时造成的不确定状态。
                if (Result.isFailure(result)) {
                  next.set(itemId, { checked: target, failed: true });
                  registry.refresh(remote);
                } else next.delete(itemId);
                registry.set(edits, next);
                return;
              }
            } finally {
              release();
            }
          }),
        { concurrent: true },
      )
      // 单次 HTTP 默认超时 15 秒，留出首次写入和紧随其后的更正时间。
      .pipe(Atom.setIdleTTL('35 seconds'));
    return { remote, saved, edits, change };
  }),
);
