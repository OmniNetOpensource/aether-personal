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

// FileTypeBadge 渲染带类别图形与扩展名短标的文件类型图标；上传中时在图标位叠加轻量转圈。
export function FileTypeBadge({
  name,
  mimeType,
  uploading = false,
}: {
  name: string;
  mimeType?: string;
  uploading?: boolean;
}) {
  const { category, label } = classifyFile(name, mimeType);
  return (
    <span className={`file-type-badge file-type-badge--${category}`} aria-hidden="true">
      {category === 'sheet' ? (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9">
          <rect x="3" y="4" width="18" height="16" rx="2" strokeLinejoin="round" />
          <path d="M3 10h18M9 10v10" strokeLinejoin="round" />
        </svg>
      ) : category === 'doc' ? (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9">
          <path d="M6 6h12M6 11h12M6 16h8" strokeLinecap="round" />
        </svg>
      ) : category === 'code' ? (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
          <path
            d="m8 9-4 3 4 3m8-6 4 3-4 3m-5 2 2-10"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      ) : category === 'zip' ? (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9">
          <path
            d="M4 7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7Z"
            strokeLinejoin="round"
          />
          <path d="M10 5v3h4V5m-2 6v4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      ) : category === 'media' ? (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9">
          <rect x="3" y="5" width="18" height="14" rx="2" strokeLinejoin="round" />
          <path d="m10 9 5 3-5 3V9Z" fill="currentColor" stroke="none" />
        </svg>
      ) : (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9">
          <path
            d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Z"
            strokeLinejoin="round"
          />
          <path d="M14 3v5h5" strokeLinejoin="round" />
        </svg>
      )}
      <span className="file-type-ext">{label}</span>
      {uploading && (
        <span className="file-type-badge-uploading">
          <span className="attachment-spinner" />
        </span>
      )}
    </span>
  );
}

// FileAttachmentCard 渲染消息气泡中的文件下载卡片，支持助手默认样式与用户气泡大号托盘样式。
export function FileAttachmentCard({
  file,
  variant = 'default',
}: {
  file: MessageFile;
  variant?: 'default' | 'tray';
}) {
  const badge = <FileTypeBadge name={file.name} mimeType={file.mime_type} />;
  const baseClass =
    variant === 'tray' ? 'user-attachment-card user-attachment-card--file' : 'file-card';
  const title = `${file.name} (${formatFileSize(file.size)})`;

  if (!file.url) {
    return (
      <div className={`${baseClass} is-unavailable`} title={title} aria-label={`文件 ${file.name}`}>
        {badge}
        <div className="file-card-meta">
          <span className="file-card-name">{file.name}</span>
          <span className="file-card-size">{formatFileSize(file.size)} · 链接暂不可用</span>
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
      <div className="file-card-meta">
        <span className="file-card-name">{file.name}</span>
        <span className="file-card-size">{formatFileSize(file.size)}</span>
      </div>
      {variant === 'default' && (
        <svg className="file-card-download" viewBox="0 0 24 24" fill="none" aria-hidden="true">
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
