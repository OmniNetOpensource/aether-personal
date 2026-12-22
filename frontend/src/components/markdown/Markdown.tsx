// 本文件使用 remark 渲染助手 Markdown，区分聊天、流式草稿和分享预览，只有正文末尾的独立围栏可以承载交互。

import { createContext, memo, useContext, type ComponentProps } from 'react';
import { Fragment, jsx, jsxs } from 'react/jsx-runtime';
import { PreviewCard } from '@base-ui/react/preview-card';
import { toJsxRuntime, type Components } from 'hast-util-to-jsx-runtime';
import type { Element, Root } from 'hast';
import rehypeKatex from 'rehype-katex';
import rehypeSanitize, { defaultSchema } from 'rehype-sanitize';
import remarkCjkFriendly from 'remark-cjk-friendly';
import remarkGfmStrikethroughCjkFriendly from 'remark-cjk-friendly-gfm-strikethrough';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import remarkParse from 'remark-parse';
import remarkRehype from 'remark-rehype';
import { unified } from 'unified';
import { createLruCache } from './cache.js';
import { remarkLatexMath } from './latexMath.js';
import { MarkdownCodeBlock } from './MarkdownCodeBlock.js';
import type { SourceLink } from './SourcePreviews.js';
import { OpenUIBlockMeta } from '../chat/forms/context.js';
import { OpenUIBlock } from '../openui/OpenUIBlock.js';
import { countOpenUIQuestions } from '../openui/QuestionCard.js';
import { safeLink } from '../../lib/platform.js';
import 'katex/dist/katex.min.css';

// 同一套渲染映射供流式回复、完整消息和分享图片共用，避免分享预览也发出网页请求。
type MarkdownMode = 'streaming' | 'message' | 'share';
const MarkdownContext = createContext<{
  mode: MarkdownMode;
  lastBlock?: Root['children'][number];
  questionOffsets: WeakMap<Element, number>;
}>({ mode: 'message', questionOffsets: new WeakMap() });

// extractOpenUICode 从 HAST <pre> 节点读取 openui/openui-lang 源码，非 OpenUI 代码块返回 null。
function extractOpenUICode(node: Root['children'][number] | undefined): string | null {
  if (!node || node.type !== 'element' || node.tagName !== 'pre') return null;
  const codeNode = node.children[0];
  if (codeNode?.type !== 'element' || codeNode.tagName !== 'code') return null;
  const classes = codeNode.properties.className;
  const languageClass = Array.isArray(classes)
    ? classes.find((name) => typeof name === 'string' && name.startsWith('language-'))
    : undefined;
  const language = typeof languageClass === 'string' ? languageClass.slice('language-'.length) : '';
  const normalizedLang = language.trim().toLowerCase();
  if (normalizedLang !== 'openui' && normalizedLang !== 'openui-lang') return null;
  return codeNode.children
    .map((child) => (child.type === 'text' ? child.value : ''))
    .join('')
    .replace(/\n$/, '');
}

// buildQuestionOffsets 按顶层出现顺序预计算每个 openui 块的 Question 起始序号，确保多块多题与后端 position 精确对齐。
function buildQuestionOffsets(tree: Root): WeakMap<Element, number> {
  const offsets = new WeakMap<Element, number>();
  let offset = 0;
  for (const child of tree.children) {
    const code = extractOpenUICode(child);
    if (code === null || child.type !== 'element') continue;
    offsets.set(child, offset);
    offset += countOpenUIQuestions(code);
  }
  return offsets;
}

// 在 rehype-sanitize 默认白名单基础上放行 math-inline/math-display 类名，供 rehype-katex 区分行内与段落内展示公式。
const markdownSanitizeSchema: Parameters<typeof rehypeSanitize>[0] = {
  ...defaultSchema,
  attributes: {
    ...defaultSchema.attributes,
    code: [['className', /^language-./, 'math-inline', 'math-display']],
  },
};

// 整条消息一次解析，保留跨段落的列表、引用和引用式链接；清洗先于 KaTeX 生成可信公式节点。
const markdownProcessor = unified()
  .use(remarkParse)
  .use(remarkCjkFriendly)
  .use(remarkGfm)
  .use(remarkGfmStrikethroughCjkFriendly)
  .use(remarkMath, { singleDollarTextMath: true })
  .use(remarkLatexMath)
  .use(remarkRehype)
  .use(rehypeSanitize, markdownSanitizeSchema)
  .use(rehypeKatex);

// 含行内或单行公式的文本块在气泡内局部横向滚动，保留 .katex 原生基线与自然折行，同时避免直接对 li 裁切列表标记。
const KATEX_SCROLL_CLASS =
  '[&:has(.katex)]:max-w-full [&:has(.katex)]:overflow-x-auto [&:has(.katex)]:overflow-y-hidden [&:has(.katex)]:py-[0.1em]';
const HEADING_BASE_CLASS = `font-semibold text-ink tracking-[-0.01em] ${KATEX_SCROLL_CLASS}`;
const TABLE_CELL_CLASS = 'min-w-[100px] px-3 py-2 border-b border-line align-top text-sm';

// 行内信息来源采用无框轻雾短签，紧跟引用句末而不撑高正文行距，悬停时再强化对比；align-middle 避免 WebKit 将 overflow:clip 的 inline-block 基线退化到底边导致上移。
const SOURCE_CHIP_CLASS =
  'inline-block max-w-[11em] m-0 ml-1 px-[6px] py-[1px] rounded-[5px] bg-source-chip-bg text-source-chip-fg text-[12px] font-medium leading-[18px] no-underline align-middle whitespace-nowrap overflow-clip text-ellipsis transition-[background-color,color] duration-140 ease-out hover:bg-source-chip-hover-bg hover:text-source-chip-hover-fg motion-reduce:transition-none';
const MARKDOWN_ROOT_CLASS =
  'min-w-0 max-w-full font-sans text-[16px] leading-[26px] font-normal text-ink [overflow-wrap:anywhere] [&>*:first-child]:mt-0 [&>*:first-child]:pt-0 [&>*:last-child]:mb-0 [&_.katex-display]:max-w-full [&_.katex-display]:overflow-x-auto [&_.katex-display]:overflow-y-hidden [&_.katex-display]:py-[0.25em] [&_.katex]:text-[1.05em] [&>ul:has(.katex)]:max-w-full [&>ul:has(.katex)]:overflow-x-auto [&>ul:has(.katex)]:overflow-y-hidden [&>ul:has(.katex)]:py-[0.1em] [&>ol:has(.katex)]:max-w-full [&>ol:has(.katex)]:overflow-x-auto [&>ol:has(.katex)]:overflow-y-hidden [&>ol:has(.katex)]:py-[0.1em]';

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
  const { mode } = useContext(MarkdownContext);
  const url = href && safeLink(href);
  if (!url) return <span>{children}</span>;
  const isSource = title?.trim().toLowerCase() === 'source';
  // Trigger 自身就是原生链接，保留新标签打开与触屏点击，不再叠加浏览器的域名提示。
  if (isSource && mode !== 'share') {
    return (
      <PreviewCard.Trigger<SourceLink>
        {...props}
        href={url}
        target="_blank"
        rel="noopener noreferrer"
        className={joinClassNames(
          className,
          SOURCE_CHIP_CLASS,
          'data-[popup-open]:bg-source-chip-hover-bg data-[popup-open]:text-source-chip-hover-fg',
        )}
        payload={{ href: url, label: children }}
        delay={300}
        closeDelay={160}
      >
        {children}
      </PreviewCard.Trigger>
    );
  }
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
    <div
      className="max-w-full overflow-x-auto my-3 rounded-[10px] border border-line"
      tabIndex={0}
      role="region"
      aria-label="表格"
    >
      <table {...props} className={joinClassNames('w-full border-collapse', className)}>
        {children}
      </table>
    </div>
  );
}

// HAST 来自上方的解析管线，直接按其已确定的节点类型读取围栏语言和原始代码；openui 围栏交给 OpenUI 流式渲染器。
function MarkdownPre({ node, children }: ComponentProps<'pre'> & { node?: Element }) {
  const { mode, lastBlock, questionOffsets } = useContext(MarkdownContext);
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
  const normalizedLang = language.trim().toLowerCase();
  if (normalizedLang === 'openui' || normalizedLang === 'openui-lang') {
    // 单槽交互仍限定在回复末尾的独立块；独立 Question 通过预计算的偏移量支持单条消息多块多题。
    const questionOffset = node ? (questionOffsets.get(node) ?? -1) : -1;
    return (
      <OpenUIBlockMeta value={{ questionOffset, allowSingleInteraction: node === lastBlock }}>
        <OpenUIBlock code={code} isStreaming={mode === 'streaming'} />
      </OpenUIBlockMeta>
    );
  }
  return <MarkdownCodeBlock code={code} language={language} />;
}

// 统一映射 Markdown 语义元素到 design.md 排版律：标题上松下紧、400/500/600 三档字重与 16px/26px 正文节奏。
const markdownComponents = {
  p: ({ className, node: _node, ...props }: ComponentProps<'p'> & { node?: unknown }) => (
    <p {...props} className={joinClassNames(`my-2 ${KATEX_SCROLL_CLASS}`, className)} />
  ),
  h1: ({ className, node: _node, ...props }: ComponentProps<'h1'> & { node?: unknown }) => (
    <h1
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-7 pb-1 text-[24px] leading-[32px] tracking-[-0.02em]`,
        className,
      )}
    />
  ),
  h2: ({ className, node: _node, ...props }: ComponentProps<'h2'> & { node?: unknown }) => (
    <h2
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-6 pb-1 text-[20px] leading-[28px]`,
        className,
      )}
    />
  ),
  h3: ({ className, node: _node, ...props }: ComponentProps<'h3'> & { node?: unknown }) => (
    <h3
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-4 pb-1 text-[17px] leading-[25px]`,
        className,
      )}
    />
  ),
  h4: ({ className, node: _node, ...props }: ComponentProps<'h4'> & { node?: unknown }) => (
    <h4
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-4 pb-1 text-[16px] leading-[25px]`,
        className,
      )}
    />
  ),
  h5: ({ className, node: _node, ...props }: ComponentProps<'h5'> & { node?: unknown }) => (
    <h5
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-4 pb-1 text-[16px] leading-[25px]`,
        className,
      )}
    />
  ),
  h6: ({ className, node: _node, ...props }: ComponentProps<'h6'> & { node?: unknown }) => (
    <h6
      {...props}
      className={joinClassNames(
        `${HEADING_BASE_CLASS} pt-4 pb-1 text-[16px] leading-[25px]`,
        className,
      )}
    />
  ),
  strong: ({ className, node: _node, ...props }: ComponentProps<'strong'> & { node?: unknown }) => (
    <strong {...props} className={joinClassNames('font-medium text-ink', className)} />
  ),
  ul: ({ className, node: _node, ...props }: ComponentProps<'ul'> & { node?: unknown }) => {
    const isTaskList = className?.split(/\s+/).includes('contains-task-list') ?? false;
    return (
      <ul
        {...props}
        className={joinClassNames(
          `my-2 flex flex-col gap-2 ${isTaskList ? 'list-none pl-1' : 'list-disc pl-5 marker:text-ink-muted'} [&_ul]:my-1 [&_ol]:my-1`,
          className,
        )}
      />
    );
  },
  ol: ({ className, node: _node, ...props }: ComponentProps<'ol'> & { node?: unknown }) => (
    <ol
      {...props}
      className={joinClassNames(
        'my-2 flex flex-col gap-2 pl-5 list-decimal marker:text-ink-muted [&_ul]:my-1 [&_ol]:my-1',
        className,
      )}
    />
  ),
  li: ({ className, node: _node, ...props }: ComponentProps<'li'> & { node?: unknown }) => (
    <li {...props} className={joinClassNames('[&>p]:my-1 [&>p:first-child]:mt-0', className)} />
  ),
  blockquote: ({
    className,
    node: _node,
    ...props
  }: ComponentProps<'blockquote'> & { node?: unknown }) => (
    <blockquote
      {...props}
      className={joinClassNames(
        'my-2 pl-[14px] border-l-2 border-line-strong text-ink-muted flex flex-col gap-2 [&>*:first-child]:mt-0 [&>*:last-child]:mb-0 [&>ul:has(.katex)]:max-w-full [&>ul:has(.katex)]:overflow-x-auto [&>ul:has(.katex)]:overflow-y-hidden [&>ul:has(.katex)]:py-[0.1em] [&>ol:has(.katex)]:max-w-full [&>ol:has(.katex)]:overflow-x-auto [&>ol:has(.katex)]:overflow-y-hidden [&>ol:has(.katex)]:py-[0.1em]',
        className,
      )}
    />
  ),
  a: MarkdownLink,
  img: MarkdownImage,
  hr: ({ className, node: _node, ...props }: ComponentProps<'hr'> & { node?: unknown }) => (
    <hr
      {...props}
      className={joinClassNames('my-6 border-0 border-t border-line opacity-60', className)}
    />
  ),
  table: MarkdownTable,
  th: ({ className, node: _node, ...props }: ComponentProps<'th'> & { node?: unknown }) => (
    <th
      {...props}
      className={joinClassNames(
        'min-w-[100px] px-3 py-2.5 border-b border-line bg-surface-muted text-left text-sm font-semibold text-ink align-top',
        className,
      )}
    />
  ),
  td: ({ className, node: _node, ...props }: ComponentProps<'td'> & { node?: unknown }) => (
    <td {...props} className={joinClassNames(TABLE_CELL_CLASS, className)} />
  ),
  code: ({ className, node: _node, ...props }: ComponentProps<'code'> & { node?: unknown }) => (
    <code
      {...props}
      className={joinClassNames(
        'px-1 py-[1px] border border-line rounded-[4px] bg-code-surface font-mono text-[14px] leading-[21px]',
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

function parseMarkdownTree(text: string, isStreaming: boolean): Root {
  if (!isStreaming) {
    const cached = markdownTreeCache.get(text);
    if (cached) return cached;
  }
  const tree = markdownProcessor.runSync(markdownProcessor.parse(text));
  if (!isStreaming) {
    markdownTreeCache.set(text, tree);
  }
  return tree;
}

// Markdown 渲染助手正文：支持流式增量解析（跳过 LRU 缓存污染）并在遇到 ```openui 围栏时无缝切换 OpenUI 渲染。
export const Markdown = memo(function Markdown({
  text,
  className,
  mode,
}: {
  text: string;
  className?: string;
  mode: MarkdownMode;
}) {
  const tree = parseMarkdownTree(text, mode === 'streaming');
  const questionOffsets = buildQuestionOffsets(tree);
  return (
    <MarkdownContext value={{ mode, lastBlock: tree.children.at(-1), questionOffsets }}>
      <div className={joinClassNames(MARKDOWN_ROOT_CLASS, className)}>
        {toJsxRuntime(tree, {
          Fragment,
          jsx,
          jsxs,
          components: markdownComponents,
          passNode: true,
        })}
      </div>
    </MarkdownContext>
  );
});
