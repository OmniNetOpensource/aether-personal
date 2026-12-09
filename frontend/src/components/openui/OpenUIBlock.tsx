// 本文件承载 Markdown 中 ```openui 围栏块的流式渲染：实时交给 @openuidev/react-lang Renderer，异常或语法损坏时优雅降级为代码块。

import { Component, memo, useCallback, useState, type ReactNode } from 'react';
import { Renderer, type OpenUIError, type ParseResult } from '@openuidev/react-lang';
import { MarkdownCodeBlock } from '../markdown/MarkdownCodeBlock.js';
import { aetherOpenUILibrary } from './library.js';

// OpenUIErrorBoundary 隔离单个生成式 UI 块内的运行时异常，防止损坏整条消息或聊天列表。
class OpenUIErrorBoundary extends Component<
  { readonly fallback: ReactNode; readonly children: ReactNode },
  { readonly failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (this.state.failed) return this.props.fallback;
    return this.props.children;
  }
}

// OpenUIBlock 在流式输出期间逐行渲染结构化 UI；流结束后若解析无有效根节点则自动降级展示源码，避免空白块。
export const OpenUIBlock = memo(function OpenUIBlock({
  code,
  isStreaming = false,
}: {
  code: string;
  isStreaming?: boolean;
}) {
  const [hasRoot, setHasRoot] = useState(true);
  const [hasFatalError, setHasFatalError] = useState(false);

  const handleParseResult = useCallback((result: ParseResult | null) => {
    setHasRoot(Boolean(result?.root));
  }, []);

  const handleError = useCallback((errors: OpenUIError[]) => {
    setHasFatalError(errors.some((item) => item.severity !== 'warning'));
  }, []);

  const trimmed = code.trim();
  if (!trimmed) {
    return isStreaming ? (
      <div className="my-2.5 rounded-[12px] border border-line bg-surface-muted/60 px-3.5 py-2.5 text-[13.5px] text-ink-muted">
        正在生成视图…
      </div>
    ) : null;
  }

  if (!isStreaming && !hasRoot && hasFatalError) {
    return <MarkdownCodeBlock code={code} language="openui" />;
  }

  return (
    <OpenUIErrorBoundary fallback={<MarkdownCodeBlock code={code} language="openui" />}>
      <div className="my-2.5" data-openui-block>
        <Renderer
          response={code}
          library={aetherOpenUILibrary}
          isStreaming={isStreaming}
          onParseResult={handleParseResult}
          onError={handleError}
        />
        {isStreaming && !hasRoot ? (
          <div className="rounded-[12px] border border-line bg-surface-muted/60 px-3.5 py-2.5 text-[13.5px] text-ink-muted">
            正在生成视图…
          </div>
        ) : null}
      </div>
    </OpenUIErrorBoundary>
  );
});
