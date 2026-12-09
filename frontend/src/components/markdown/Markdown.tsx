// 本文件使用 Aether Start 同款 remark 管线渲染助手 Markdown，支持中文、公式、表格和可复制的高亮代码块。

import { memo, type ComponentProps } from 'react';
import { Fragment, jsx, jsxs } from 'react/jsx-runtime';
import { toJsxRuntime, type Components } from 'hast-util-to-jsx-runtime';
import type { Element, Root } from 'hast';
import rehypeKatex from 'rehype-katex';
import rehypeSanitize from 'rehype-sanitize';
import remarkCjkFriendly from 'remark-cjk-friendly';
import remarkGfmStrikethroughCjkFriendly from 'remark-cjk-friendly-gfm-strikethrough';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import remarkParse from 'remark-parse';
import remarkRehype from 'remark-rehype';
import { unified } from 'unified';
import { createLruCache } from './cache.js';
import { MarkdownCodeBlock } from './MarkdownCodeBlock.js';
import { safeLink } from '../../lib/platform.js';
import 'katex/dist/katex.min.css';

// 整条消息一次解析，保留跨段落的列表、引用和引用式链接；清洗先于 KaTeX 生成可信公式节点。
const markdownProcessor = unified()
  .use(remarkParse)
  .use(remarkCjkFriendly)
  .use(remarkGfm)
  .use(remarkGfmStrikethroughCjkFriendly)
  .use(remarkMath, { singleDollarTextMath: true })
  .use(remarkRehype)
  .use(rehypeSanitize)
  .use(rehypeKatex);

// 含行内或单行公式的文本块在气泡内局部横向滚动，保留 .katex 原生基线与自然折行，同时避免直接对 li 裁切列表标记。
const KATEX_SCROLL_CLASS =
  '[&:has(.katex)]:max-w-full [&:has(.katex)]:overflow-x-auto [&:has(.katex)]:overflow-y-hidden [&:has(.katex)]:py-[0.1em]';
const HEADING_BASE_CLASS = `mt-[1.15em] mb-[0.5em] font-semibold leading-[1.35] tracking-[-0.01em] ${KATEX_SCROLL_CLASS}`;
const TABLE_CELL_CLASS = 'min-w-[100px] px-3 py-2 border border-line-strong align-top';

// 行内信息来源采用无框轻雾短签，紧跟引用句末而不撑高正文行距，悬停时再强化对比。
const SOURCE_CHIP_CLASS =
  'inline-block max-w-[11em] m-0 mr-[4px] px-[7px] py-[1px] rounded-full bg-source-chip-bg text-source-chip-fg text-[0.68em] font-medium leading-[1.45] no-underline align-[0.08em] whitespace-nowrap overflow-clip text-ellipsis transition-[background-color,color] duration-140 ease-in-out hover:bg-source-chip-hover-bg hover:text-source-chip-hover-fg motion-reduce:transition-none';
const MARKDOWN_ROOT_CLASS =
  'min-w-0 max-w-full font-serif leading-[1.75] tracking-[0.005em] [overflow-wrap:anywhere] [&>*:first-child]:mt-0 [&>*:last-child]:mb-0 [&_.katex-display]:max-w-full [&_.katex-display]:overflow-x-auto [&_.katex-display]:overflow-y-hidden [&_.katex-display]:py-[0.25em] [&_.katex]:text-[1.1em] [&>ul:has(.katex)]:max-w-full [&>ul:has(.katex)]:overflow-x-auto [&>ul:has(.katex)]:overflow-y-hidden [&>ul:has(.katex)]:py-[0.1em] [&>ol:has(.katex)]:max-w-full [&>ol:has(.katex)]:overflow-x-auto [&>ol:has(.katex)]:overflow-y-hidden [&>ol:has(.katex)]:py-[0.1em]';

// 合并组件预设样式与 HAST 透传类名，避免覆写插件生成的语义标记。
function joinClassNames(...classes: Array<string | undefined>): string {
  return classes.filter(Boolean).join(' ');
}

// 链接沿用当前应用的 HTTP(S) 边界，拒绝带账号密码或可执行协议的地址；带 "source" title 的链接渲染为行内来源短签。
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
  const linkClassName = joinClassNames(
    className,
    isSource ? SOURCE_CHIP_CLASS : 'text-accent-text underline underline-offset-[0.18em]',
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

// 图片与 Start 一样直接展示，限定 HTTP(S)，并避免向远端发送页面来源。
function MarkdownImage({
  src,
  alt,
  title,
  className,
  node: _node,
}: ComponentProps<'img'> & { node?: unknown }) {
  const url = typeof src === 'string' && safeLink(src);
  return url ? (
    <img
      className={joinClassNames('block max-w-full h-auto my-[1em] rounded-sm', className)}
      src={url}
      alt={alt ?? ''}
      title={title}
      loading="lazy"
      referrerPolicy="no-referrer"
    />
  ) : (
    <span className="text-ink-muted">{alt || '图片链接'}</span>
  );
}

// 表格只在自己的容器内横向滚动，避免长单元格撑宽移动端消息。
function MarkdownTable({
  children,
  className,
  node: _node,
  ...props
}: ComponentProps<'table'> & { node?: unknown }) {
  return (
    <div className="max-w-full overflow-x-auto my-4" tabIndex={0} role="region" aria-label="表格">
      <table {...props} className={joinClassNames('w-full border-collapse', className)}>
        {children}
      </table>
    </div>
  );
}

// HAST 来自上方的解析管线，直接按其已确定的节点类型读取围栏语言和原始代码。
function MarkdownPre({ node, children }: ComponentProps<'pre'> & { node?: Element }) {
  const codeNode = node?.children[0];
  if (codeNode?.type !== 'element' || codeNode.tagName !== 'code') return <pre>{children}</pre>;
  const classes = codeNode.properties.className;
  const languageClass = Array.isArray(classes)
    ? classes.find((name) => typeof name === 'string' && name.startsWith('language-'))
    : undefined;
  const language = typeof languageClass === 'string' ? languageClass.slice('language-'.length) : '';
  const code = codeNode.children
    .map((child) => (child.type === 'text' ? child.value : ''))
    .join('')
    .replace(/\n$/, '');
  return <MarkdownCodeBlock code={code} language={language} />;
}

// 统一映射 Markdown 语义元素到森林书房 Tailwind 排版类，并剥离 hast-util 注入的 node 属性避免透传到 DOM。
const markdownComponents = {
  p: ({ className, node: _node, ...props }: ComponentProps<'p'> & { node?: unknown }) => (
    <p {...props} className={joinClassNames(`mt-0 mb-[0.75em] ${KATEX_SCROLL_CLASS}`, className)} />
  ),
  h1: ({ className, node: _node, ...props }: ComponentProps<'h1'> & { node?: unknown }) => (
    <h1 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1.45em]`, className)} />
  ),
  h2: ({ className, node: _node, ...props }: ComponentProps<'h2'> & { node?: unknown }) => (
    <h2 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1.28em]`, className)} />
  ),
  h3: ({ className, node: _node, ...props }: ComponentProps<'h3'> & { node?: unknown }) => (
    <h3 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1.12em]`, className)} />
  ),
  h4: ({ className, node: _node, ...props }: ComponentProps<'h4'> & { node?: unknown }) => (
    <h4 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1em]`, className)} />
  ),
  h5: ({ className, node: _node, ...props }: ComponentProps<'h5'> & { node?: unknown }) => (
    <h5 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1em]`, className)} />
  ),
  h6: ({ className, node: _node, ...props }: ComponentProps<'h6'> & { node?: unknown }) => (
    <h6 {...props} className={joinClassNames(`${HEADING_BASE_CLASS} text-[1em]`, className)} />
  ),
  strong: ({ className, node: _node, ...props }: ComponentProps<'strong'> & { node?: unknown }) => (
    <strong {...props} className={joinClassNames('font-semibold', className)} />
  ),
  ul: ({ className, node: _node, ...props }: ComponentProps<'ul'> & { node?: unknown }) => {
    const isTaskList = className?.split(/\s+/).includes('contains-task-list') ?? false;
    return (
      <ul
        {...props}
        className={joinClassNames(
          `my-[0.75em] ${isTaskList ? 'list-none pl-[0.25em]' : 'list-disc pl-[1.75em]'} [&_ul]:my-[0.25em] [&_ol]:my-[0.25em]`,
          className,
        )}
      />
    );
  },
  ol: ({ className, node: _node, ...props }: ComponentProps<'ol'> & { node?: unknown }) => (
    <ol
      {...props}
      className={joinClassNames(
        'my-[0.75em] pl-[1.75em] list-decimal [&_ul]:my-[0.25em] [&_ol]:my-[0.25em]',
        className,
      )}
    />
  ),
  li: ({ className, node: _node, ...props }: ComponentProps<'li'> & { node?: unknown }) => (
    <li {...props} className={joinClassNames('my-[0.25em] [&>p]:my-[0.5em]', className)} />
  ),
  blockquote: ({
    className,
    node: _node,
    ...props
  }: ComponentProps<'blockquote'> & { node?: unknown }) => (
    <blockquote
      {...props}
      className={joinClassNames(
        'my-[1em] pl-[1em] border-l-4 border-line-strong text-ink-muted [&>*:first-child]:mt-0 [&>*:last-child]:mb-0 [&>ul:has(.katex)]:max-w-full [&>ul:has(.katex)]:overflow-x-auto [&>ul:has(.katex)]:overflow-y-hidden [&>ul:has(.katex)]:py-[0.1em] [&>ol:has(.katex)]:max-w-full [&>ol:has(.katex)]:overflow-x-auto [&>ol:has(.katex)]:overflow-y-hidden [&>ol:has(.katex)]:py-[0.1em]',
        className,
      )}
    />
  ),
  a: MarkdownLink,
  img: MarkdownImage,
  hr: ({ className, node: _node, ...props }: ComponentProps<'hr'> & { node?: unknown }) => (
    <hr
      {...props}
      className={joinClassNames('my-[1.5em] border-0 border-t border-line-strong', className)}
    />
  ),
  table: MarkdownTable,
  th: ({ className, node: _node, ...props }: ComponentProps<'th'> & { node?: unknown }) => (
    <th
      {...props}
      className={joinClassNames(`${TABLE_CELL_CLASS} bg-surface-muted font-semibold`, className)}
    />
  ),
  td: ({ className, node: _node, ...props }: ComponentProps<'td'> & { node?: unknown }) => (
    <td {...props} className={joinClassNames(TABLE_CELL_CLASS, className)} />
  ),
  code: ({ className, node: _node, ...props }: ComponentProps<'code'> & { node?: unknown }) => (
    <code
      {...props}
      className={joinClassNames(
        'px-[0.36em] py-[0.08em] border border-line rounded-[6px] bg-code-surface font-mono text-[0.82em]',
        className,
      )}
    />
  ),
  input: ({ className, node: _node, ...props }: ComponentProps<'input'> & { node?: unknown }) => (
    <input {...props} className={joinClassNames('mr-[0.5em] accent-accent-text', className)} />
  ),
  pre: MarkdownPre,
} satisfies Partial<Components>;

// 缓存最近解析过的 HAST 树，虚拟列表滚动卸载后再挂载时直接跳过 remark 与 KaTeX 同步解析。
const markdownTreeCache = createLruCache<Root>(120);

function parseMarkdownTree(text: string): Root {
  const cached = markdownTreeCache.get(text);
  if (cached) return cached;
  const tree = markdownProcessor.runSync(markdownProcessor.parse(text));
  markdownTreeCache.set(text, tree);
  return tree;
}

// 当前后端整条推送回复，直接使用最终 React 渲染，无需流式 DOM 动画或未闭合语法修补。
export const Markdown = memo(function Markdown({
  text,
  className,
}: {
  text: string;
  className?: string;
}) {
  const tree = parseMarkdownTree(text);
  return (
    <div className={joinClassNames(MARKDOWN_ROOT_CLASS, className)}>
      {toJsxRuntime(tree, { Fragment, jsx, jsxs, components: markdownComponents, passNode: true })}
    </div>
  );
});
