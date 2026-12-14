// 本文件为助手正文提供单文件及文件组，文件名、大小、类型和下载地址均从服务端批量读取。

import { useMemo } from 'react';
import { useAtomRefresh, useAtomValue } from '@effect/atom-react';
import { AsyncResult } from 'effect/reactivity';
import { defineComponent, useIsStreaming } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { chatStateAtom, fileMetadataAtom } from '../../lib/runtime.js';
import { FileAttachmentCard } from '../chat/attachments/FileAttachmentCard.js';

// 缺失的引用只影响对应行，其他文件仍然可以单独下载。
function FileRows({ token, sources }: { token: string; sources: string[] }) {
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
  const files = new Map(result.value.map((file) => [file.storage_url, file]));
  return (
    <div className="openui-files min-w-0 divide-y divide-line">
      {sources.map((source) => {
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
  );
}

// 等待流式数组结束再批量请求，避免每新增一个文件都重取前面的文件。
function InlineFiles({ sources }: { sources: string[] }) {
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
  return <FileRows token={token} sources={[...new Set(sources)]} />;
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
