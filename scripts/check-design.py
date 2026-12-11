#!/usr/bin/env python3
# 本脚本校验 DESIGN.md 与前端/管理看板样式实现的一致性：拦截未在 token.css 定义的幽灵颜色令牌、TSX/TS 中的硬编码色值与原始调色板类，以及禁止的 font-bold 字重。

from pathlib import Path
import re
import sys

# 顶层抽象语义键在各端映射为专属变量（如 --primary-action-bg / --forest），不要求同名 CSS 变量。
ABSTRACT_COLOR_KEYS = {"primary", "on-primary"}

ALLOW_MARKER = "design-guard-allow:"
CSS_VAR_DEF_RE = re.compile(r"^\s*--([a-z0-9-]+)\s*:", re.MULTILINE)
HEX_COLOR_RE = re.compile(r"(?<![&\w])#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})\b")
RAW_PALETTE_CLASS_RE = re.compile(
    r"\b(?:bg|text|border|ring|outline|fill|stroke|from|via|to)-"
    r"(?:red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|zinc|neutral|stone)"
    r"-\d{2,3}\b"
)
FONT_BOLD_RE = re.compile(r"\bfont-bold\b")


# extract_design_color_keys 从 DESIGN.md 的第一个 colors YAML 代码块中解析 light/dark 下的颜色键名。
def extract_design_color_keys(design_md: Path) -> list[tuple[str, str]]:
    text = design_md.read_text(encoding="utf-8")
    in_yaml = False
    in_colors = False
    mode: str | None = None
    keys: list[tuple[str, str]] = []
    for raw_line in text.splitlines():
        stripped = raw_line.strip()
        if stripped == "```yaml":
            in_yaml = True
            in_colors = False
            mode = None
            continue
        if stripped == "```":
            if in_colors:
                break
            in_yaml = False
            mode = None
            continue
        if not in_yaml:
            continue
        if raw_line.startswith("colors:"):
            in_colors = True
            mode = None
            continue
        if not in_colors:
            continue
        if raw_line and not raw_line.startswith(" "):
            break
        if re.match(r"^  (light|dark):\s*$", raw_line):
            mode = stripped[:-1]
            continue
        if mode and raw_line.startswith("    "):
            match = re.match(r"^    ([a-z0-9-]+)\s*:", raw_line)
            if match:
                keys.append((mode, match.group(1)))
    return keys


# collect_css_vars 汇总多个 token.css 文件中实际声明的全部 CSS 自定义属性名。
def collect_css_vars(token_files: list[Path]) -> set[str]:
    defined: set[str] = set()
    for path in token_files:
        if not path.is_file():
            continue
        defined.update(CSS_VAR_DEF_RE.findall(path.read_text(encoding="utf-8")))
    return defined


# check_design_tokens 确保 DESIGN.md light/dark 颜色键都在实际 token.css 中存在对应变量，杜绝幽灵令牌。
def check_design_tokens(repo_root: Path) -> list[str]:
    design_md = repo_root / "DESIGN.md"
    if not design_md.is_file():
        return [f"DESIGN.md not found: {design_md}"]
    token_files = [
        repo_root / "frontend/src/styles/token.css",
        repo_root / "admin/src/styles/token.css",
    ]
    missing_files = [str(p) for p in token_files if not p.is_file()]
    if missing_files:
        return [f"token.css not found: {p}" for p in missing_files]

    defined_vars = collect_css_vars(token_files)
    design_keys = extract_design_color_keys(design_md)
    if not design_keys:
        return ["DESIGN.md: failed to parse colors.light/dark YAML block"]

    errors: list[str] = []
    for mode, key in design_keys:
        if key in ABSTRACT_COLOR_KEYS:
            continue
        if key not in defined_vars:
            errors.append(
                f"DESIGN.md: colors.{mode}.{key} has no matching '--{key}' in frontend/admin token.css"
            )
    return errors


# is_comment_line 判断一行源码是否为纯注释行，避免注释里的示例色值触发误报。
def is_comment_line(line: str) -> bool:
    stripped = line.strip()
    return stripped.startswith("//") or stripped.startswith("/*") or stripped.startswith("*") or stripped.startswith("{/*")


# has_allow_marker 检查当前行或紧邻上一行是否带有显式豁免标记。
def has_allow_marker(lines: list[str], index: int) -> bool:
    if ALLOW_MARKER in lines[index]:
        return True
    if index > 0 and ALLOW_MARKER in lines[index - 1]:
        return True
    return False


# check_source_dir 扫描前端或管理看板的 TS/TSX 源文件，拦截硬编码色值、Tailwind 原始调色板类与 font-bold。
def check_source_dir(repo_root: Path, src_dir: Path) -> list[str]:
    if not src_dir.is_dir():
        return [f"source directory not found: {src_dir}"]
    errors: list[str] = []
    for path in sorted(src_dir.rglob("*")):
        if not path.is_file() or path.suffix not in (".ts", ".tsx"):
            continue
        if path.name == "routeTree.gen.ts":
            continue
        rel = path.relative_to(repo_root)
        lines = path.read_text(encoding="utf-8").splitlines()
        for idx, line in enumerate(lines):
            if is_comment_line(line) or has_allow_marker(lines, idx):
                continue
            code_part = line.split("//", 1)[0]
            line_no = idx + 1
            hex_match = HEX_COLOR_RE.search(code_part)
            if hex_match:
                errors.append(
                    f"{rel}:{line_no}: hardcoded hex color '{hex_match.group(0)}' "
                    "(use semantic token from token.css or add 'design-guard-allow: <reason>')"
                )
            palette_match = RAW_PALETTE_CLASS_RE.search(code_part)
            if palette_match:
                errors.append(
                    f"{rel}:{line_no}: raw Tailwind palette class '{palette_match.group(0)}' "
                    "(use semantic token from token.css or add 'design-guard-allow: <reason>')"
                )
            if FONT_BOLD_RE.search(code_part):
                errors.append(
                    f"{rel}:{line_no}: forbidden 'font-bold' (DESIGN.md limits weights to 400/500/600; "
                    "use font-semibold or add 'design-guard-allow: <reason>')"
                )
    return errors


def main() -> int:
    repo_root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else Path.cwd()
    errors: list[str] = []
    errors.extend(check_design_tokens(repo_root))
    errors.extend(check_source_dir(repo_root, repo_root / "frontend/src"))
    errors.extend(check_source_dir(repo_root, repo_root / "admin/src"))
    if errors:
        for err in errors:
            print(err, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
