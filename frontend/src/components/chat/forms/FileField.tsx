// 本文件让每个文件字段选用一个最近的对话附件，或通过聊天同一条私有上传通道新增文件。
import { useContext, useRef, useState } from 'react';
import { useAtomRefresh, useAtomValue } from '@effect/atom-react';
import { AsyncResult } from 'effect/reactivity';
import { isFormAttachment } from '../../../lib/forms.js';
import {
  attachmentInfo,
  formatFileSize,
  validateAttachmentFile,
  type AttachmentPart,
} from '../../../lib/messageAttachments.js';
import type { PendingFormField } from '../../../lib/serverEvents.js';
import { InteractionContext, type FormSession } from './context.js';

// 按最近使用顺序显示双方的附件，同一引用只出现一次。预览地址不作为文件标识。
function RecentFiles({
  files,
  choose,
}: {
  files: FormSession['recentFiles'];
  choose: (part: AttachmentPart) => void;
}) {
  const result = useAtomValue(files);
  const refresh = useAtomRefresh(files);
  if (AsyncResult.isFailure(result)) {
    return (
      <button type="button" className="ui-link" onClick={refresh}>
        附件加载失败，重试
      </button>
    );
  }
  if (!AsyncResult.isSuccess(result)) return <p className="ui-help">正在读取最近附件…</p>;
  if (!result.value.files.length) return <p className="ui-help">最近对话里没有可选附件。</p>;
  const seen = new Set<string>();
  return (
    <div className="mt-1.5 max-h-48 overflow-y-auto scrollbar-thin-line">
      {result.value.files.map(({ kind, name, size, mime_type, storage_url, url, download_url }) => {
        if (seen.has(storage_url)) return null;
        seen.add(storage_url);
        const info = {
          name,
          size,
          mime_type,
          storage_url,
          url: kind === 'image' ? url : download_url,
        };
        return (
          <button
            key={storage_url}
            type="button"
            className="flex w-full items-center gap-3 rounded-sm px-2.5 py-2 text-left text-sm leading-[21px] hover:bg-surface-muted"
            onClick={() =>
              choose(
                kind === 'image' ? { type: 'image', image: info } : { type: 'file', file: info },
              )
            }
          >
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{name}</span>
            <span className="shrink-0 text-[13px] text-ink-muted">{formatFileSize(size)}</span>
          </button>
        );
      })}
    </div>
  );
}

// 每个字段只存当前选择。失败文件可重试或移除，其他字段正在上传的文件也要计入整张表的额度。
export function FileField({ form, field }: { form: FormSession; field: PendingFormField }) {
  const { sandboxAvailable } = useContext(InteractionContext)!;
  const picker = useRef<HTMLInputElement>(null);
  const [recent, setRecent] = useState(false);
  const [error, setError] = useState('');
  const value = form.values[field.name];
  const selection = isFormAttachment(value) ? value : null;
  const info = selection?.status === 'ready' ? attachmentInfo(selection.part) : selection?.file;

  // 只接受用户主动选中的文件。已有附件无需重新上传，仍由提交接口核验归属。
  function choose(input: File | AttachmentPart) {
    const quota = { imageCount: 0, fileCount: 0, totalBytes: 0 };
    for (const [name, item] of Object.entries(form.values)) {
      if (name === field.name || !isFormAttachment(item) || item.status === 'failed') continue;
      const kind = item.status === 'ready' ? item.part.type : item.kind;
      if (kind === 'image') quota.imageCount++;
      else quota.fileCount++;
      quota.totalBytes += item.status === 'ready' ? attachmentInfo(item.part).size : item.file.size;
    }
    const verdict = validateAttachmentFile(input, quota, sandboxAvailable);
    if (!verdict.ok) {
      if (input instanceof File) {
        setError('');
        setRecent(false);
        form.update(field.name, { status: 'failed', file: input, error: verdict.error });
      } else setError(verdict.error);
      return;
    }
    setError('');
    setRecent(false);
    form.update(
      field.name,
      input instanceof File
        ? { status: 'uploading', file: input, kind: verdict.kind }
        : { status: 'ready', part: input },
    );
  }

  return (
    <div className="ui-wide" data-form-field={field.name} role="group" aria-label={field.label}>
      <span className="ui-label">
        {field.label}
        {!field.required && <small>选填</small>}
      </span>
      <input
        type="file"
        hidden
        ref={picker}
        onChange={(event) => {
          const file = event.currentTarget.files?.[0];
          if (file) choose(file);
          event.currentTarget.value = '';
        }}
      />
      <div className="ui-note py-1 pr-1">
        {info && selection ? (
          <>
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
              {info.name}
              <span className="ui-help" aria-live="polite">
                {selection.status === 'uploading' ? '上传中…' : formatFileSize(info.size)}
              </span>
            </span>
            {selection.status === 'failed' && (
              <button type="button" className="ui-link" onClick={() => choose(selection.file)}>
                重试
              </button>
            )}
            <button
              type="button"
              className="ui-link"
              onClick={() => {
                setError('');
                form.update(field.name, '');
              }}
            >
              移除
            </button>
          </>
        ) : (
          <>
            <span className="ui-help mr-auto">{field.placeholder || '选择一个附件'}</span>
            <button
              type="button"
              className="ui-link"
              aria-expanded={recent}
              onClick={() => setRecent(!recent)}
            >
              最近对话
            </button>
            <button type="button" className="ui-link" onClick={() => picker.current?.click()}>
              本机上传
            </button>
          </>
        )}
      </div>
      {recent && <RecentFiles files={form.recentFiles} choose={choose} />}
      {(error || selection?.status === 'failed') && (
        <div className="ui-note ui-error mt-1.5" role="alert">
          {error || (selection?.status === 'failed' && selection.error)}
        </div>
      )}
      {field.description && <p className="ui-help">{field.description}</p>}
    </div>
  );
}
