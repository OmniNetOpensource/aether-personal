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
  const linkClassName = isSource
    ? className
      ? `${className} markdown-source`
      : 'markdown-source'
    : className;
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
    <a href={url} target="_blank" rel="noopener noreferrer">
      {label}
    </a>
  ) : (
    <span className="muted-note">{label}</span>
  );
}

// MarkdownTable 为宽表格包一层横向滚动容器，避免撑宽横向并列的步骤卡片。
function MarkdownTable({
  children,
  node: _node,
  ...props
}: ComponentProps<'table'> & { node?: unknown }) {
  return (
    <div className="markdown-table" tabIndex={0} role="region" aria-label="表格">
      <table {...props}>{children}</table>
    </div>
  );
}

// buildComponents 生成单次渲染所需的自定义元素映射，将复制提示回调注入围栏代码块头部。
function buildComponents(notify: (message: string) => void): Partial<Components> {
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
      <section className="markdown-code">
        <header className="markdown-code-header">
          <span>{language || 'text'}</span>
          <CopyButton
            label="复制"
            value={code}
            notify={notify}
            title="复制代码"
            ariaLabel="复制代码"
          />
        </header>
        <pre tabIndex={0}>
          <code>{code}</code>
        </pre>
      </section>
    );
  }

  return {
    a: MarkdownLink,
    img: MarkdownImage,
    table: MarkdownTable,
    pre: MarkdownPre,
  };
}

// Markdown 渲染单条助手回答的 Markdown 正文；以 memo 包裹配合 LRU 缓存减少轮询开销。
export const Markdown = memo(function Markdown({
  text,
  notify,
}: {
  text: string;
  notify: (message: string) => void;
}) {
  const tree = parseMarkdownTree(text);
  const components = useMemo(() => buildComponents(notify), [notify]);

  return (
    <div className="markdown">
      {toJsxRuntime(tree, { Fragment, jsx, jsxs, components, passNode: true })}
    </div>
  );
});
