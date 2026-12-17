// 本文件使用 remark/rehype 管线安全渲染看板 Trace 中的助手回答 Markdown，支持 GFM、中文排版、可滚动表格与可复制代码块。

import { memo, useMemo, type ComponentProps } from 'react';
import { Fragment, jsx, jsxs } from 'react/jsx-runtime';
import { toJsxRuntime, type Components } from 'hast-util-to-jsx-runtime';
import type { Element, Root } from 'hast';
import rehypeSanitize from 'rehype-sanitize';
import remarkCjkFriendly from 'remark-cjk-friendly';
import remarkGfmStrikethroughCjkFriendly from 'remark-cjk-friendly-gfm-strikethrough';
import remarkGfm from 'remark-gfm';
import remarkParse from 'remark-parse';
import remarkRehype from 'remark-rehype';
import { unified } from 'unified';
import { CopyButton } from './ui.js';

// 整条回复一次解析并经 rehype-sanitize 清洗，保留跨段落列表、表格与中文标点加粗/删除线，同时兼容严苛 CSP。
const markdownProcessor = unified()
  .use(remarkParse)
  .use(remarkCjkFriendly)
  .use(remarkGfm)
  .use(remarkGfmStrikethroughCjkFriendly)
  .use(remarkRehype)
  .use(rehypeSanitize);

// 缓存最近解析过的 HAST 语法树，避免 15 秒自动刷新重绘时重复同步解析未变动的回复。
const maxCachedTrees = 120;
const markdownTreeCache = new Map<string, Root>();

function parseMarkdownTree(text: string): Root {
  const cached = markdownTreeCache.get(text);
  if (cached) {
    markdownTreeCache.delete(text);
    markdownTreeCache.set(text, cached);
    return cached;
  }
  const tree = markdownProcessor.runSync(markdownProcessor.parse(text));
  if (markdownTreeCache.size >= maxCachedTrees) {
    const oldestKey = markdownTreeCache.keys().next().value;
    if (oldestKey !== undefined) markdownTreeCache.delete(oldestKey);
  }
  markdownTreeCache.set(text, tree);
  return tree;
}

// safeLink 只放行不带账号密码的 HTTP(S) 地址，拒绝可执行协议与异常 URL。
function safeLink(value: string): string | undefined {
  try {
    const url = new URL(value);
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password) {
      return url.href;
    }
  } catch {
    // Markdown 正文中可能出现不完整、相对路径或非法地址。
  }
}

// 正文链接、行内来源短签与标题共用样式常量，保持卡片排版紧凑且深浅色语义一致。
const markdownLinkClass = 'text-accent-text underline underline-offset-[0.18em]';
const markdownSourceChipClass =
  'inline-block max-w-[11em] overflow-clip text-ellipsis whitespace-nowrap align-[0.08em] rounded-full bg-source-chip-bg text-source-chip-fg hover:bg-source-chip-hover-bg hover:text-source-chip-hover-fg mr-[3px] px-[6px] text-[0.85em] font-medium leading-[1.5] no-underline transition-[background-color,color] duration-[140ms] motion-reduce:transition-none';
const markdownHeadingBaseClass =
  'mt-[1em] mb-[0.45em] font-semibold leading-[1.35] tracking-[-0.01em]';
const markdownListBaseClass = 'my-[0.6em] [&_ol]:my-[0.2em] [&_ul]:my-[0.2em]';
const markdownCellBaseClass =
  'border-r border-b border-line-subtle px-[10px] py-[6px] text-left align-top last:border-r-0';

function mergeClass(base: string, extra?: string): string {
  return extra ? `${base} ${extra}` : base;
}

// MarkdownLink 将合法外链在新标签页打开，不安全链接降级为纯文本；带 "source" title 的链接渲染为行内来源短签。
function MarkdownLink({
  children,
  className,
  href,
  node: _node,
  title,
  ...props
}: ComponentProps<'a'> & { node?: unknown }) {
  const url = href && safeLink(href);
  if (!url) return <span>{children}</span>;
  const isSource = title?.trim().toLowerCase() === 'source';
  const linkClassName = mergeClass(
    isSource ? markdownSourceChipClass : markdownLinkClass,
    className,
  );
  const linkTitle = isSource ? new URL(url).hostname.replace(/^www\./, '') : title;
  return (
    <a
      {...props}
      className={linkClassName}
      href={url}
      title={linkTitle}
      target="_blank"
      rel="noopener noreferrer"
    >
      {children}
    </a>
  );
}

// MarkdownImage 在严格 img-src CSP 下不自动拉取第三方图片，改为可点击外链以避免裂图与多余外发请求。
function MarkdownImage({ src, alt }: ComponentProps<'img'>) {
  const label = alt?.trim() ? `[图片：${alt.trim()}]` : '[图片链接]';
  const url = typeof src === 'string' && safeLink(src);
  return url ? (
    <a className={markdownLinkClass} href={url} target="_blank" rel="noopener noreferrer">
      {label}
    </a>
  ) : (
    <span className="my-[6px] text-[12.5px] text-ink-muted">{label}</span>
  );
}

// MarkdownTable 为宽表格包一层横向滚动容器，避免撑宽横向并列的步骤卡片。
function MarkdownTable({
  children,
  className,
  node: _node,
  ...props
}: ComponentProps<'table'> & { node?: unknown }) {
  return (
    <div
      className="my-[0.75em] max-w-full overflow-x-auto rounded-sm border border-line"
      tabIndex={0}
      role="region"
      aria-label="表格"
    >
      <table
        {...props}
        className={mergeClass(
          'w-full border-collapse text-[13px] leading-[1.5] [&_tr:last-child>td]:border-b-0',
          className,
        )}
      >
        {children}
      </table>
    </div>
  );
}

// buildComponents 生成单次渲染所需的自定义元素映射，将 Tailwind 排版类与复制提示回调注入各 Markdown 节点；可选拦截 /wiki/ 内链用于 Wiki 看板跳转。
function buildComponents(
  notify: (message: string) => void,
  onOpenWikiPath?: (path: string) => void,
): Partial<Components> {
  function MarkdownPre({ node, children }: ComponentProps<'pre'> & { node?: Element }) {
    const codeNode = node?.children[0];
    if (codeNode?.type !== 'element' || codeNode.tagName !== 'code') return <pre>{children}</pre>;
    const classes = codeNode.properties?.className;
    const languageClass = Array.isArray(classes)
      ? classes.find(
          (name): name is string => typeof name === 'string' && name.startsWith('language-'),
        )
      : undefined;
    const language = languageClass ? languageClass.slice('language-'.length) : '';
    const code = codeNode.children
      .map((child) => (child.type === 'text' ? child.value : ''))
      .join('')
      .replace(/\n$/, '');

    return (
      <section className="my-[0.75em] min-w-0 max-w-full overflow-hidden rounded-[9px] border border-line bg-code-surface">
        <header className="flex items-center justify-between gap-2 border-b border-line-subtle bg-surface-muted px-[10px] py-1 font-mono text-[11.5px] text-ink-muted">
          <span>{language || 'text'}</span>
          <CopyButton
            label="复制"
            value={code}
            notify={notify}
            title="复制代码"
            ariaLabel="复制代码"
          />
        </header>
        <pre
          className="m-0 overflow-x-auto px-3 py-[10px] font-mono text-[12.5px] leading-[1.6] text-ink [tab-size:2]"
          tabIndex={0}
        >
          <code className="font-[inherit]">{code}</code>
        </pre>
      </section>
    );
  }

  return {
    p: ({ node: _node, className, ...props }) => (
      <p {...props} className={mergeClass('mt-0 mb-[0.65em]', className)} />
    ),
    h1: ({ node: _node, className, ...props }) => (
      <h1
        {...props}
        className={mergeClass(`${markdownHeadingBaseClass} text-[1.28em]`, className)}
      />
    ),
    h2: ({ node: _node, className, ...props }) => (
      <h2
        {...props}
        className={mergeClass(`${markdownHeadingBaseClass} text-[1.16em]`, className)}
      />
    ),
    h3: ({ node: _node, className, ...props }) => (
      <h3
        {...props}
        className={mergeClass(`${markdownHeadingBaseClass} text-[1.06em]`, className)}
      />
    ),
    h4: ({ node: _node, className, ...props }) => (
      <h4 {...props} className={mergeClass(`${markdownHeadingBaseClass} text-[1em]`, className)} />
    ),
    h5: ({ node: _node, className, ...props }) => (
      <h5 {...props} className={mergeClass(`${markdownHeadingBaseClass} text-[1em]`, className)} />
    ),
    h6: ({ node: _node, className, ...props }) => (
      <h6 {...props} className={mergeClass(`${markdownHeadingBaseClass} text-[1em]`, className)} />
    ),
    strong: ({ node: _node, className, ...props }) => (
      <strong {...props} className={mergeClass('font-semibold', className)} />
    ),
    ul: ({ node: _node, className, ...props }) => {
      const isTaskList = className?.includes('contains-task-list');
      const cleanedClass = className?.replace(/\bcontains-task-list\b/g, '').trim() || undefined;
      return (
        <ul
          {...props}
          className={mergeClass(
            isTaskList
              ? `${markdownListBaseClass} list-none pl-[0.2em]`
              : `${markdownListBaseClass} list-disc pl-[1.5em]`,
            cleanedClass,
          )}
        />
      );
    },
    ol: ({ node: _node, className, ...props }) => (
      <ol
        {...props}
        className={mergeClass(`${markdownListBaseClass} list-decimal pl-[1.5em]`, className)}
      />
    ),
    li: ({ node: _node, className, ...props }) => {
      const cleanedClass = className?.replace(/\btask-list-item\b/g, '').trim() || undefined;
      return <li {...props} className={mergeClass('my-[0.2em] [&>p]:my-[0.35em]', cleanedClass)} />;
    },
    input: ({ node: _node, className, ...props }) => (
      <input
        {...props}
        className={mergeClass(
          'm-0 mr-[0.45em] min-h-0 rounded-none border-0 bg-transparent p-0 align-middle accent-accent-text',
          className,
        )}
      />
    ),
    blockquote: ({ node: _node, className, ...props }) => (
      <blockquote
        {...props}
        className={mergeClass(
          'my-[0.75em] border-l-[3px] border-line-strong pl-[0.85em] text-ink-secondary [&>:first-child]:mt-0 [&>:last-child]:mb-0',
          className,
        )}
      />
    ),
    a: (props) => {
      if (onOpenWikiPath && props.href?.startsWith('/wiki/')) {
        const rawPath = props.href.split(/[?#]/, 1)[0];
        let targetPath = rawPath;
        try {
          targetPath = decodeURIComponent(rawPath);
        } catch {
          targetPath = rawPath;
        }
        return (
          <button
            type="button"
            className={mergeClass(
              `${markdownLinkClass} cursor-pointer border-0 bg-transparent p-0 text-left [font:inherit]`,
              props.className,
            )}
            onClick={() => onOpenWikiPath(targetPath)}
          >
            {props.children}
          </button>
        );
      }
      return <MarkdownLink {...props} />;
    },
    img: MarkdownImage,
    table: MarkdownTable,
    th: ({ node: _node, className, ...props }) => (
      <th
        {...props}
        className={mergeClass(
          `${markdownCellBaseClass} bg-surface-muted font-medium whitespace-nowrap text-ink-secondary`,
          className,
        )}
      />
    ),
    td: ({ node: _node, className, ...props }) => (
      <td {...props} className={mergeClass(markdownCellBaseClass, className)} />
    ),
    code: ({ node: _node, className, ...props }) => (
      <code
        {...props}
        className={mergeClass(
          'rounded-[5px] border border-line bg-code-surface px-[0.34em] py-[0.08em] font-mono text-[0.86em]',
          className,
        )}
      />
    ),
    pre: MarkdownPre,
    hr: ({ node: _node, className, ...props }) => (
      <hr {...props} className={mergeClass('my-[1em] border-0 border-t border-line', className)} />
    ),
  };
}

// Markdown 渲染单条助手回答或 Wiki 页面的 Markdown 正文；以 memo 包裹配合 LRU 缓存减少轮询开销。
export const Markdown = memo(function Markdown({
  text,
  notify,
  onOpenWikiPath,
}: {
  text: string;
  notify: (message: string) => void;
  onOpenWikiPath?: (path: string) => void;
}) {
  const tree = parseMarkdownTree(text);
  const components = useMemo(
    () => buildComponents(notify, onOpenWikiPath),
    [notify, onOpenWikiPath],
  );

  return (
    <div className="min-w-0 max-w-full text-[14.5px] leading-[1.68] text-ink [overflow-wrap:anywhere] [&>:first-child]:mt-0 [&>:last-child]:mb-0">
      {toJsxRuntime(tree, { Fragment, jsx, jsxs, components, passNode: true })}
    </div>
  );
});
