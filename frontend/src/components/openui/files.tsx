// 本文件为助手正文提供文件下载卡片，并为文件和交互演示批量读取当前用户的工作区上传记录。

import { useMemo, type ReactNode } from 'react';
import { useAtomRefresh, useAtomValue } from '@effect/atom-react';
import { AsyncResult } from 'effect/reactivity';
import { defineComponent, useIsStreaming } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { chatStateAtom, fileMetadataAtom } from '../../lib/runtime.js';
import type { MessageFile } from '../../lib/messageAttachments.js';
import { FileAttachmentCard } from '../chat/attachments/FileAttachmentCard.js';

// 文件名、类型、大小和站内下载地址只取自服务端，OpenUI 只能指定引用。
type WorkspaceFilesProps = {
  sources: string[];
  children: (files: ReadonlyMap<string, MessageFile>) => ReactNode;
};

// 请求以登录会话和有序引用为键，同一组文件共用加载与重试状态。
function ResolvedFiles({ token, sources, children }: WorkspaceFilesProps & { token: string }) {
  const groups = useMemo(() => fileMetadataAtom(token), [token]);
  const atom = groups(sources.join('\n'));
  const result = useAtomValue(atom);
  const refresh = useAtomRefresh(atom);
  if (AsyncResult.isFailure(result))
    return (
      <button type="button" className="text-[14px] text-error" onClick={refresh}>
        文件加载失败，重试
      </button>
    );
  if (!AsyncResult.isSuccess(result))
    return <span className="text-[14px] text-ink-muted">正在读取文件…</span>;
  return children(new Map(result.value.map((file) => [file.storage_url, file])));
}

// 等待流式数组结束再批量请求，避免每新增一个文件都重取前面的文件。
export function WorkspaceFiles({ sources, children }: WorkspaceFilesProps) {
  const token = useAtomValue(chatStateAtom, (state) => state.token);
  const streaming = useIsStreaming();
  if (streaming) return <span className="text-[14px] text-ink-muted">正在整理文件…</span>;
  if (
    !token ||
    !sources?.length ||
    sources.some(
      (source) => !/^oss:\/\/[a-z0-9-]+\/aether-chat\/[a-f0-9-]+\/files\/[a-f0-9-]+$/.test(source),
    )
  )
    return <span className="text-[14px] text-ink-muted">文件引用不可用</span>;
  return (
    <ResolvedFiles token={token} sources={sources}>
      {children}
    </ResolvedFiles>
  );
}

// 缺失的引用只影响对应行，其他文件仍然可以单独下载。
function InlineFiles({ sources }: { sources: string[] }) {
  const unique = [...new Set(sources)];
  return (
    <WorkspaceFiles sources={unique}>
      {(files) => (
        <div className="openui-files min-w-0 divide-y divide-line">
          {unique.map((source) => {
            const file = files.get(source);
            return file ? (
              <FileAttachmentCard key={source} variant="inline" file={file} />
            ) : (
              <div key={source} className="py-[13px] text-[14px] text-ink-muted">
                文件暂不可用
              </div>
            );
          })}
        </div>
      )}
    </WorkspaceFiles>
  );
}

// 单个成品可以放在正文的任意两个段落之间。
export const File = defineComponent({
  name: 'File',
  description: 'One private file returned by upload_file.',
  props: z.object({ source: z.string() }),
  component: ({ props }) => <InlineFiles sources={[props.source]} />,
});

// 多个成品共用一张卡片，按模型给定顺序展示。
export const FileList = defineComponent({
  name: 'FileList',
  description: 'An ordered group of private file references.',
  props: z.object({ sources: z.array(z.string()) }),
  component: ({ props }) => <InlineFiles sources={props.sources} />,
});
