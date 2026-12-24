// 本文件提供文件类型识别图标与消息气泡文件下载卡片：按扩展名与 MIME 自动配色标示文件类别，供托盘与气泡共用。

import { formatFileSize } from '../../../lib/messageAttachments.js';
import type { MessageFile } from '../../../lib/messageAttachments.js';

type FileCategory = 'pdf' | 'sheet' | 'doc' | 'code' | 'zip' | 'media' | 'default';

const sheetExtensions = new Set(['csv', 'tsv', 'xls', 'xlsx', 'ods', 'parquet']);
const docExtensions = new Set([
  'md',
  'markdown',
  'txt',
  'doc',
  'docx',
  'rtf',
  'odt',
  'ppt',
  'pptx',
  'key',
]);
const codeExtensions = new Set([
  'ts',
  'tsx',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'go',
  'py',
  'rs',
  'java',
  'c',
  'cc',
  'cpp',
  'h',
  'cs',
  'rb',
  'php',
  'swift',
  'kt',
  'json',
  'yaml',
  'yml',
  'toml',
  'xml',
  'sql',
  'sh',
  'bash',
  'zsh',
  'html',
  'css',
  'scss',
  'log',
]);
const zipExtensions = new Set(['zip', 'tar', 'gz', 'tgz', 'bz2', 'xz', '7z', 'rar']);
const mediaExtensions = new Set([
  'mp4',
  'mov',
  'webm',
  'mkv',
  'avi',
  'mp3',
  'wav',
  'm4a',
  'ogg',
  'flac',
  'aac',
  'svg',
  'heic',
  'avif',
  'bmp',
  'ico',
]);

// classifyFile 根据文件名扩展名与 MIME 类型归纳视觉分类和最多 4 字符的短标签。
function classifyFile(
  name: string,
  mimeType?: string,
): {
  readonly category: FileCategory;
  readonly label: string;
} {
  const dot = name.lastIndexOf('.');
  const ext = dot > 0 && dot < name.length - 1 ? name.slice(dot + 1).toLowerCase() : '';
  const mime = (mimeType ?? '').toLowerCase();
  const shortExt = /^[a-z0-9]{1,4}$/.test(ext) ? ext.toUpperCase() : '';

  if (ext === 'pdf' || mime === 'application/pdf') {
    return { category: 'pdf', label: 'PDF' };
  }
  if (sheetExtensions.has(ext) || mime === 'text/csv' || mime.includes('spreadsheet')) {
    return { category: 'sheet', label: shortExt || 'XLS' };
  }
  if (docExtensions.has(ext) || mime === 'text/plain' || mime === 'text/markdown') {
    return { category: 'doc', label: ext === 'markdown' ? 'MD' : shortExt || 'DOC' };
  }
  if (codeExtensions.has(ext) || mime === 'application/json' || mime.endsWith('+json')) {
    return { category: 'code', label: shortExt || 'CODE' };
  }
  if (
    zipExtensions.has(ext) ||
    mime.includes('zip') ||
    mime.includes('tar') ||
    mime.includes('gzip')
  ) {
    return { category: 'zip', label: shortExt || 'ZIP' };
  }
  if (
    mediaExtensions.has(ext) ||
    mime.startsWith('video/') ||
    mime.startsWith('audio/') ||
    mime.startsWith('image/')
  ) {
    return { category: 'media', label: shortExt || (mime.startsWith('image/') ? 'IMG' : 'AV') };
  }
  return { category: 'default', label: shortExt || 'FILE' };
}

const categoryClasses: Record<FileCategory, string> = {
  pdf: 'bg-ft-pdf-bg text-ft-pdf-fg',
  sheet: 'bg-ft-sheet-bg text-ft-sheet-fg',
  doc: 'bg-ft-doc-bg text-ft-doc-fg',
  code: 'bg-ft-code-bg text-ft-code-fg',
  zip: 'bg-ft-zip-bg text-ft-zip-fg',
  media: 'bg-ft-media-bg text-ft-media-fg',
  default: 'bg-ft-default-bg text-ft-default-fg',
};

type FileBadgeSize = 'sm' | 'md' | 'lg';

// FileTypeBadgeView 渲染带类别图形与扩展名短标的文件类型图标，支持标准 34px、文件列表 40px 与用户气泡 44px 三种尺寸。
function FileTypeBadgeView({
  name,
  mimeType,
  uploading = false,
  size = 'sm',
}: {
  name: string;
  mimeType?: string;
  uploading?: boolean;
  size?: FileBadgeSize;
}) {
  const { category, label } = classifyFile(name, mimeType);
  const boxClass =
    size === 'lg'
      ? 'size-11 rounded-[10px]'
      : size === 'md'
        ? 'size-10 rounded-[10px]'
        : 'size-[34px] rounded-sm';
  const iconClass =
    size === 'lg'
      ? 'size-[18px] shrink-0'
      : size === 'md'
        ? 'size-[15px] shrink-0'
        : 'size-3.5 shrink-0';
  const labelClass = size === 'lg' ? 'text-[9px]' : size === 'md' ? 'text-[8.5px]' : 'text-[8px]';
  return (
    <span
      className={`grid shrink-0 overflow-hidden ${boxClass} ${categoryClasses[category]}`}
      aria-hidden="true"
    >
      <span
        className={`col-start-1 row-start-1 flex flex-col items-center justify-center ${size === 'lg' ? 'gap-0.5' : 'gap-[1px]'}`}
      >
        {category === 'sheet' ? (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.9"
          >
            <rect x="3" y="4" width="18" height="16" rx="2" strokeLinejoin="round" />
            <path d="M3 10h18M9 10v10" strokeLinejoin="round" />
          </svg>
        ) : category === 'doc' ? (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.9"
          >
            <path d="M6 6h12M6 11h12M6 16h8" strokeLinecap="round" />
          </svg>
        ) : category === 'code' ? (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
          >
            <path
              d="m8 9-4 3 4 3m8-6 4 3-4 3m-5 2 2-10"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        ) : category === 'zip' ? (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.9"
          >
            <path
              d="M4 7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7Z"
              strokeLinejoin="round"
            />
            <path d="M10 5v3h4V5m-2 6v4" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        ) : category === 'media' ? (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.9"
          >
            <rect x="3" y="5" width="18" height="14" rx="2" strokeLinejoin="round" />
            <path d="m10 9 5 3-5 3V9Z" fill="currentColor" stroke="none" />
          </svg>
        ) : (
          <svg
            className={iconClass}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.9"
          >
            <path
              d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Z"
              strokeLinejoin="round"
            />
            <path d="M14 3v5h5" strokeLinejoin="round" />
          </svg>
        )}
        <span
          // design-guard-allow: 8px/9px uppercase file-extension micro-badge requires 700 weight for legibility
          className={`font-mono font-bold leading-none tracking-[0.03em] uppercase ${labelClass}`}
        >
          {label}
        </span>
      </span>
      {uploading && (
        <span className="col-start-1 row-start-1 grid place-items-center bg-tray-scrim">
          <span className="size-4 rounded-full border-2 border-on-scrim/32 border-t-on-scrim animate-spin [animation-duration:750ms] motion-reduce:animate-none" />
        </span>
      )}
    </span>
  );
}

// FileTypeBadge 渲染带类别图形与扩展名短标的文件类型图标；上传中时在图标位叠加轻量转圈。
export function FileTypeBadge({
  name,
  mimeType,
  uploading = false,
  size = 'sm',
}: {
  name: string;
  mimeType?: string;
  uploading?: boolean;
  size?: FileBadgeSize;
}) {
  return <FileTypeBadgeView name={name} mimeType={mimeType} uploading={uploading} size={size} />;
}

// FileAttachmentCard 渲染消息气泡中的文件下载卡片，支持历史消息、用户托盘与 OpenUI 行内文件。
export function FileAttachmentCard({
  file,
  variant = 'default',
}: {
  file: MessageFile;
  variant?: 'default' | 'tray' | 'inline';
}) {
  const inline = variant === 'inline';
  const isTray = variant === 'tray';
  const badge = (
    <FileTypeBadgeView name={file.name} mimeType={file.mime_type} size={isTray ? 'lg' : 'sm'} />
  );
  const baseClass = inline
    ? 'flex items-center min-w-0 gap-3 py-[13px] text-ink no-underline hover:text-accent-text'
    : isTray
      ? 'inline-flex items-center gap-2.5 h-16 pl-[9px] pr-3.5 min-w-[172px] max-w-[248px] border border-user-file-border rounded-md bg-user-file-surface text-user-text no-underline overflow-hidden shrink-0 transition-[background-color,border-color] duration-120 ease-in-out hover:bg-user-file-surface-hover motion-reduce:transition-none'
      : 'inline-flex items-center gap-2.5 min-w-[210px] max-w-[min(360px,100%)] px-3 py-2.5 border border-line rounded-[13px] bg-file-surface text-ink no-underline transition-[border-color,background-color] duration-140 ease-in-out hover:border-line-strong motion-reduce:transition-none';
  const metaClass = isTray
    ? 'flex flex-col min-w-0 flex-1 gap-0.5 overflow-hidden'
    : 'flex flex-col min-w-0 flex-1';
  const nameClass = inline
    ? 'text-[15px] leading-[22px] font-medium truncate'
    : isTray
      ? 'text-sm leading-[1.3] font-medium truncate'
      : 'text-[16px] leading-[24px] font-medium truncate';
  const sizeClass = inline
    ? 'text-[13px] leading-5 text-ink-muted'
    : isTray
      ? 'text-xs leading-[1.25] text-user-file-muted truncate'
      : 'text-[14px] leading-[20px] text-ink-muted';
  const title = `${file.name} (${formatFileSize(file.size)})`;

  if (!file.url) {
    return (
      <div className={`${baseClass} opacity-72`} title={title} aria-label={`文件 ${file.name}`}>
        {badge}
        <div className={metaClass}>
          <span className={nameClass}>{file.name}</span>
          <span className={sizeClass}>{formatFileSize(file.size)} · 链接暂不可用</span>
        </div>
      </div>
    );
  }

  return (
    <a
      className={baseClass}
      href={file.url}
      target="_blank"
      rel="noopener noreferrer"
      download={file.name}
      title={title}
      aria-label={`下载 ${file.name}（${formatFileSize(file.size)}）`}
    >
      {badge}
      <div className={metaClass}>
        <span className={nameClass}>{file.name}</span>
        <span className={sizeClass}>{formatFileSize(file.size)}</span>
      </div>
      {!isTray && (
        <svg
          className={
            inline ? 'size-5 shrink-0 text-ink-secondary' : 'size-5 shrink-0 text-accent-text'
          }
          viewBox="0 0 24 24"
          fill="none"
          aria-hidden="true"
        >
          <path
            d="M12 4v11m0 0-4-4m4 4 4-4M5 19h14"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      )}
    </a>
  );
}
