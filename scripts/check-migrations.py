#!/usr/bin/env python3
# 本脚本校验全部数据库迁移文件编号唯一（防止 goose 重复版本 panic），并对 00097 及之后的迁移在剥离注释与单引号字面量后禁止 TRUNCATE 以及除 DROP CONSTRAINT（不含 CASCADE）外的任何 DROP 语句，作为 CI 与部署前的硬护栏。

import argparse
from pathlib import Path
import re
import sys

MIGRATION_NAME_RE = re.compile(r"^(\d+)_.*\.sql$")
FORBIDDEN_KEYWORD_RE = re.compile(r"\b(DROP|TRUNCATE)\b", re.IGNORECASE)
ALLOWED_DROP_CONSTRAINT_RE = re.compile(
    r"^DROP\s+CONSTRAINT\b(?:\s+IF\s+EXISTS\b)?\s+(?:[a-zA-Z_][a-zA-Z0-9_$]*(?![a-zA-Z0-9_$])|\"[^\"]+\")(?!\s+CASCADE\b)",
    re.IGNORECASE,
)


# strip_comments_and_single_quoted 剥离 SQL 行/块注释与单引号字面量，但保留美元引号代码块以防 DO $$ DROP ... $$ 绕过。
def strip_comments_and_single_quoted(sql: str) -> str:
    out: list[str] = []
    i = 0
    n = len(sql)
    block_depth = 0
    while i < n:
        ch = sql[i]
        nxt = sql[i + 1] if i + 1 < n else ""
        if block_depth > 0:
            if ch == "/" and nxt == "*":
                block_depth += 1
                i += 2
            elif ch == "*" and nxt == "/":
                block_depth -= 1
                i += 2
            else:
                if ch == "\n":
                    out.append("\n")
                i += 1
            continue
        if ch == "-" and nxt == "-":
            i += 2
            while i < n and sql[i] != "\n":
                i += 1
            continue
        if ch == "/" and nxt == "*":
            block_depth = 1
            i += 2
            continue
        if ch in ("E", "e") and nxt == "'":
            out.append("''")
            i += 2
            while i < n:
                if sql[i] == "\\" and i + 1 < n:
                    i += 2
                elif sql[i] == "'":
                    if i + 1 < n and sql[i + 1] == "'":
                        i += 2
                    else:
                        i += 1
                        break
                else:
                    if sql[i] == "\n":
                        out.append("\n")
                    i += 1
            continue
        if ch == "'":
            out.append("''")
            i += 1
            while i < n:
                if sql[i] == "'":
                    if i + 1 < n and sql[i + 1] == "'":
                        i += 2
                    else:
                        i += 1
                        break
                else:
                    if sql[i] == "\n":
                        out.append("\n")
                    i += 1
            continue
        out.append(ch)
        i += 1
    return "".join(out)


# check_directory 校验全部迁移文件编号不重复，并对编号大于等于 min_version 的文件检查 -- +goose Up 与禁用 DROP/TRUNCATE。
def check_directory(migrations_dir: Path, min_version: int) -> list[str]:
    if not migrations_dir.is_dir():
        return [f"migrations directory not found: {migrations_dir}"]
    errors: list[str] = []
    seen_versions: dict[int, Path] = {}
    for path in sorted(migrations_dir.iterdir()):
        if not path.is_file():
            continue
        match = MIGRATION_NAME_RE.match(path.name)
        if not match:
            continue
        version = int(match.group(1))
        if previous := seen_versions.get(version):
            errors.append(
                f"{path}: duplicate goose migration version {version} (already defined by {previous})"
            )
        else:
            seen_versions[version] = path
        if version < min_version:
            continue
        raw = path.read_text(encoding="utf-8")
        if "-- +goose Up" not in raw:
            errors.append(f"{path}: missing '-- +goose Up' marker")
            continue
        cleaned = strip_comments_and_single_quoted(raw)
        for match in FORBIDDEN_KEYWORD_RE.finditer(cleaned):
            keyword = match.group(1).upper()
            if keyword == "DROP" and ALLOWED_DROP_CONSTRAINT_RE.match(cleaned[match.start() :]):
                continue
            line_no = cleaned.count("\n", 0, match.start()) + 1
            errors.append(
                f"{path}:{line_no}: forbidden SQL keyword '{keyword}' "
                "(DROP except non-cascading DROP CONSTRAINT and TRUNCATE are permanently disabled)"
            )
    return errors


def main() -> int:
    parser = argparse.ArgumentParser(description="Enforce no-DROP / no-TRUNCATE policy on SQL migrations.")
    parser.add_argument(
        "migrations_dir",
        nargs="?",
        type=Path,
        default=Path("backend/db/migrations"),
        help="Directory containing goose SQL migrations",
    )
    parser.add_argument(
        "--min-version",
        type=int,
        default=97,
        help="Minimum migration version number to enforce (default: 97)",
    )
    args = parser.parse_args()
    errors = check_directory(args.migrations_dir, args.min_version)
    if errors:
        for err in errors:
            print(err, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
