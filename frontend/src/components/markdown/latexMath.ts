// 本文件提供零依赖 remark/micromark 扩展，原生解析标准 LaTeX 定界符 \[...\] 与 \(...\)，供 KaTeX 渲染块级与行内公式。

import type { Element as HastElement } from 'hast';
import type { Processor } from 'unified';

// micromark 内部字符码常量：92='\'、91='['、93=']'、40='('、41=')'、32=' '。
const BACKSLASH = 92;
const LEFT_BRACKET = 91;
const RIGHT_BRACKET = 93;
const LEFT_PAREN = 40;
const RIGHT_PAREN = 41;

type Code = number | null;
type State = (code: Code) => State | undefined;

interface Token {
  type: string;
}

interface Effects {
  enter: (type: string) => Token;
  exit: (type: string) => Token;
  consume: (code: Code) => void;
  attempt: (construct: Construct, ok: State, nok: State) => State;
  check: (construct: Construct, ok: State, nok: State) => State;
}

interface TokenizeContext {
  events: Array<
    ['enter' | 'exit', Token, { sliceSerialize: (token: Token, expandTabs?: boolean) => string }]
  >;
  interrupt?: boolean;
  now: () => { line: number };
  parser: { lazy: Record<number, boolean> };
}

type Tokenizer = (this: TokenizeContext, effects: Effects, ok: State, nok: State) => State;

interface Construct {
  name?: string;
  concrete?: boolean;
  partial?: boolean;
  tokenize: Tokenizer;
}

interface FromMarkdownCompileContext {
  enter: (node: Record<string, unknown>, token: Token) => void;
  exit: (token: Token) => void;
  buffer: () => void;
  resume: () => string;
  config: {
    enter: { data: (this: FromMarkdownCompileContext, token: Token) => void };
    exit: { data: (this: FromMarkdownCompileContext, token: Token) => void };
  };
  stack: Array<Record<string, unknown>>;
}

// isLineEnding 按 micromark 约定判断换行符（\r\n=-5、\n=-4、\r=-3）。
function isLineEnding(code: Code): boolean {
  return code !== null && code < -2;
}

// isHorizontalSpace 按 micromark 约定判断水平空白（\t=-2、虚拟空格=-1、空格=32）。
function isHorizontalSpace(code: Code): boolean {
  return code === -2 || code === -1 || code === 32;
}

// consumeHorizontalSpaces 消费连续水平空白（可选上限），供缩进前缀与行尾空白复用。
function consumeHorizontalSpaces(effects: Effects, next: State, type: string, max?: number): State {
  let count = 0;

  return function start(code: Code): State | undefined {
    if (isHorizontalSpace(code) && (max === undefined || count < max)) {
      effects.enter(type);
      return more(code);
    }
    return next(code);
  };

  function more(code: Code): State | undefined {
    if (isHorizontalSpace(code) && (max === undefined || count < max)) {
      effects.consume(code);
      count++;
      return more;
    }
    effects.exit(type);
    return next(code);
  }
}

// makeEscapeDelimiterCheck 构造双字符闭合定界符前瞻（如 \] 或 \)），仅用于 check 判断不消费正文。
function makeEscapeDelimiterCheck(closeCode: number): Construct {
  return {
    partial: true,
    tokenize(effects, ok, nok) {
      return function atBackslash(code: Code): State | undefined {
        if (code !== BACKSLASH) return nok(code);
        effects.consume(code);
        return atClose;
      };

      function atClose(code: Code): State | undefined {
        if (code !== closeCode) return nok(code);
        effects.consume(code);
        return ok(code);
      }
    },
  };
}

const closeBracketLookahead = makeEscapeDelimiterCheck(RIGHT_BRACKET);
const closeParenLookahead = makeEscapeDelimiterCheck(RIGHT_PAREN);

// blankLineLookahead 检测当前位置起至行尾是否为空白行，避免未闭合 \[ 跨段落吞并正文。
const blankLineLookahead: Construct = {
  partial: true,
  tokenize(effects, ok, nok) {
    return consumeHorizontalSpaces(effects, afterSpaces, 'whitespace');

    function afterSpaces(code: Code): State | undefined {
      return code === null || isLineEnding(code) ? ok(code) : nok(code);
    }
  },
};

// nonLazyContinuation 在块级公式内跨行推进，拒绝 EOF 与脱离引用/列表容器的惰性续行。
const nonLazyContinuation: Construct = {
  partial: true,
  tokenize(effects, ok, nok) {
    const start: State = (code) => {
      if (code === null) return nok(code);
      effects.enter('lineEnding');
      effects.consume(code);
      effects.exit('lineEnding');
      return lineStart;
    };

    const lineStart: State = (code) => {
      if (code === null || this.parser.lazy[this.now().line]) {
        return nok(code);
      }
      return ok(code);
    };

    return start;
  },
};

// latexMathFlow 解析块级 \[...\]（单行独占或跨多行），直接产出 mdast-util-math 的 mathFlow token 以保护公式内行首 Markdown 符号。
const latexMathFlow: Construct = {
  name: 'latexMathFlow',
  concrete: true,
  tokenize(effects, ok, nok) {
    const tail = this.events[this.events.length - 1];
    const initialSize =
      tail && tail[1].type === 'linePrefix' ? tail[2].sliceSerialize(tail[1], true).length : 0;
    let hasContent = false;

    const start: State = (code) => {
      effects.enter('mathFlow');
      effects.enter('mathFlowFence');
      effects.consume(code);
      return openBracket;
    };

    const openBracket: State = (code) => {
      if (code !== LEFT_BRACKET) return nok(code);
      effects.consume(code);
      effects.exit('mathFlowFence');
      return consumeHorizontalSpaces(effects, afterOpen, 'whitespace');
    };

    // 首行 \[ 后若仅空白与换行则作为纯起行（支持打断上一段），否则继续扫描首行内容。
    const afterOpen: State = (code) => {
      if (code === null) return nok(code);
      if (isLineEnding(code)) {
        if (this.interrupt) {
          effects.exit('mathFlow');
          return ok(code);
        }
        return effects.attempt(nonLazyContinuation, lineStart, nok)(code);
      }
      return scanSegment(true)(code);
    };

    const lineStart: State = (code) => {
      const afterPrefix: State = (nextCode) =>
        effects.check(blankLineLookahead, nok, scanSegment(false))(nextCode);
      return initialSize > 0
        ? consumeHorizontalSpaces(effects, afterPrefix, 'linePrefix', initialSize)(code)
        : afterPrefix(code);
    };

    // scanSegment 扫描单行公式正文；遇到 \] 校验行尾仅余空白后闭合，其余反斜杠成对消费以防 \\] 误闭合。
    const scanSegment = (isOpenLine: boolean): State => {
      const beforeValue: State = (code) => {
        if (code === null) return nok(code);
        if (isLineEnding(code)) {
          if (isOpenLine && this.interrupt) return nok(code);
          return effects.attempt(nonLazyContinuation, lineStart, nok)(code);
        }
        if (code === BACKSLASH) {
          return effects.check(closeBracketLookahead, handleClose, enterEscaped)(code);
        }
        effects.enter('mathFlowValue');
        return inValue(code);
      };

      const inValue: State = (code) => {
        if (code === null || isLineEnding(code) || code === BACKSLASH) {
          effects.exit('mathFlowValue');
          return beforeValue(code);
        }
        if (!isHorizontalSpace(code)) hasContent = true;
        effects.consume(code);
        return inValue;
      };

      const enterEscaped: State = (code) => {
        effects.enter('mathFlowValue');
        hasContent = true;
        effects.consume(code);
        return afterBackslash;
      };

      const afterBackslash: State = (code) => {
        if (code === null || isLineEnding(code)) {
          effects.exit('mathFlowValue');
          return beforeValue(code);
        }
        effects.consume(code);
        return inValue;
      };

      return beforeValue;
    };

    const handleClose: State = (code) => {
      if (!hasContent) return nok(code);
      effects.enter('mathFlowFence');
      effects.consume(code);
      return consumeCloseBracket;
    };

    const consumeCloseBracket: State = (code) => {
      effects.consume(code);
      effects.exit('mathFlowFence');
      return consumeHorizontalSpaces(effects, afterCloseSpaces, 'whitespace');
    };

    const afterCloseSpaces: State = (code) => {
      if (code === null || isLineEnding(code)) {
        effects.exit('mathFlow');
        return ok(code);
      }
      return nok(code);
    };

    return start;
  },
};

// makeLatexMathText 构造行内公式词法器：\( ... \) 复用 mathText，段落内 \[ ... \] 走展示模式并避开转义链接 \[text\](url)。
function makeLatexMathText(config: {
  name: string;
  openCode: number;
  closeLookahead: Construct;
  outerType: string;
  sequenceType: string;
  dataType: string;
  rejectFollowingLeftParen: boolean;
}): Construct {
  return {
    name: config.name,
    tokenize(effects, ok, nok) {
      let hasContent = false;

      return start;

      function start(code: Code): State | undefined {
        effects.enter(config.outerType);
        effects.enter(config.sequenceType);
        effects.consume(code);
        return openBracket;
      }

      function openBracket(code: Code): State | undefined {
        if (code !== config.openCode) return nok(code);
        effects.consume(code);
        effects.exit(config.sequenceType);
        return between;
      }

      function between(code: Code): State | undefined {
        if (code === null) return nok(code);
        if (isLineEnding(code)) {
          effects.enter('lineEnding');
          effects.consume(code);
          effects.exit('lineEnding');
          return between;
        }
        if (code === BACKSLASH) {
          return effects.check(config.closeLookahead, handleClose, enterEscaped)(code);
        }
        effects.enter(config.dataType);
        return inData(code);
      }

      function inData(code: Code): State | undefined {
        if (code === null || isLineEnding(code) || code === BACKSLASH) {
          effects.exit(config.dataType);
          return between(code);
        }
        if (!isHorizontalSpace(code)) hasContent = true;
        effects.consume(code);
        return inData;
      }

      function enterEscaped(code: Code): State | undefined {
        effects.enter(config.dataType);
        hasContent = true;
        effects.consume(code);
        return afterBackslash;
      }

      function afterBackslash(code: Code): State | undefined {
        if (code === null || isLineEnding(code)) {
          effects.exit(config.dataType);
          return between(code);
        }
        effects.consume(code);
        return inData;
      }

      function handleClose(code: Code): State | undefined {
        if (!hasContent) return nok(code);
        effects.enter(config.sequenceType);
        effects.consume(code);
        return consumeCloseChar;
      }

      function consumeCloseChar(code: Code): State | undefined {
        effects.consume(code);
        effects.exit(config.sequenceType);
        return afterClose;
      }

      function afterClose(code: Code): State | undefined {
        if (config.rejectFollowingLeftParen && code === LEFT_PAREN) {
          return nok(code);
        }
        effects.exit(config.outerType);
        return ok(code);
      }
    },
  };
}

const latexInlineMathText = makeLatexMathText({
  name: 'latexInlineMathText',
  openCode: LEFT_PAREN,
  closeLookahead: closeParenLookahead,
  outerType: 'mathText',
  sequenceType: 'mathTextSequence',
  dataType: 'mathTextData',
  rejectFollowingLeftParen: false,
});

const latexDisplayMathText = makeLatexMathText({
  name: 'latexDisplayMathText',
  openCode: LEFT_BRACKET,
  closeLookahead: closeBracketLookahead,
  outerType: 'latexDisplayMathText',
  sequenceType: 'latexDisplayMathTextSequence',
  dataType: 'latexDisplayMathTextData',
  rejectFollowingLeftParen: true,
});

// latexMathFromMarkdown 把段落中部的 \[...\] token 映射为带 math-display 类名的 code 节点，交给 rehype-katex 按展示模式渲染。
function latexMathFromMarkdown() {
  return {
    enter: {
      latexDisplayMathText(this: FromMarkdownCompileContext, token: Token) {
        this.enter(
          {
            type: 'inlineMath',
            value: '',
            data: {
              hName: 'code',
              hProperties: { className: ['language-math', 'math-display'] },
              hChildren: [],
            },
          },
          token,
        );
        this.buffer();
      },
    },
    exit: {
      latexDisplayMathText(this: FromMarkdownCompileContext, token: Token) {
        const value = this.resume().trim();
        const node = this.stack[this.stack.length - 1] as {
          value: string;
          data: { hChildren: HastElement['children'] };
        };
        this.exit(token);
        node.value = value;
        node.data.hChildren.push({ type: 'text', value });
      },
      latexDisplayMathTextData(this: FromMarkdownCompileContext, token: Token) {
        this.config.enter.data.call(this, token);
        this.config.exit.data.call(this, token);
      },
    },
  };
}

// remarkLatexMath 将 \[...\] 与 \(...\) 词法与 AST 扩展挂载到 remark-parse，需紧跟 remarkMath 使用。
export function remarkLatexMath(this: Processor): void {
  const data = this.data() as {
    micromarkExtensions?: unknown[];
    fromMarkdownExtensions?: unknown[];
  };
  data.micromarkExtensions ??= [];
  data.fromMarkdownExtensions ??= [];
  data.micromarkExtensions.push({
    flow: { [BACKSLASH]: latexMathFlow },
    text: { [BACKSLASH]: [latexInlineMathText, latexDisplayMathText] },
  });
  data.fromMarkdownExtensions.push(latexMathFromMarkdown());
}
