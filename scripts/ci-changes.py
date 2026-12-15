#!/usr/bin/env python3
# 本脚本统一计算 PR CI 与生产 Deploy 的变更影响面：按仓库目录映射出需执行的检查或发布目标，并校验无测试文件与 backend/cmd 唯一入口纪律。

from __future__ import annotations

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys

SHA40_RE = re.compile(r"^[a-f0-9]{40}$")
TEST_FILE_RE = re.compile(r"(?:_test\.go|\.(?:test|spec)\.(?:ts|tsx|js|jsx))$")

# PR CI 路径归属表：命中前缀（以 / 结尾）或精确路径时开启对应检查。
PR_RULES: dict[str, tuple[str, ...]] = {
    "backend": (
        "backend/",
        "scripts/check-migrations.py",
        "infra/prod/Dockerfile.backend",
    ),
    "migrations": (
        "backend/db/migrations/",
        "scripts/check-migrations.py",
        "backend/go.mod",
        "backend/go.sum",
    ),
    "sqlc": (
        "backend/db/migrations/",
        "backend/db/queries/",
        "backend/internal/database/",
        "backend/sqlc.yaml",
    ),
    "design": (
        "DESIGN.md",
        "frontend/src/",
        "admin/src/",
        "scripts/check-design.py",
    ),
    "design_md": ("DESIGN.md",),
    "frontend": (
        "frontend/",
        "infra/cloudflare/",
        ".node-version",
        "Makefile",
    ),
    "admin": (
        "admin/",
        ".node-version",
        "infra/prod/Dockerfile.admin",
    ),
    "collector": ("collector/",),
    "scripts": (
        "scripts/",
        "infra/",
        ".github/",
        "Makefile",
        "start.sh",
        "collector/scripts/",
    ),
}

# 改动 CI 自身时强制跑全仓检查，防止误把校验逻辑改坏。
CI_SELF_PATHS = (
    ".github/workflows/ci.yml",
    "scripts/ci-changes.py",
)

# 生产 Deploy 独立发布目标的路径归属表。
DEPLOY_RULES: dict[str, tuple[str, ...]] = {
    "backend": (
        "backend/",
        "infra/prod/Dockerfile.backend",
        "scripts/check-migrations.py",
    ),
    "admin": (
        "admin/",
        "infra/prod/Dockerfile.admin",
    ),
    "host_infra": (
        "infra/prod/compose.yaml",
        "infra/prod/caddy/",
        "scripts/deploy-host.sh",
    ),
    "edge": (
        "frontend/",
        "infra/cloudflare/",
        ".node-version",
        "Makefile",
    ),
}

# 改动部署工作流或本脚本时触发全量部署验证。
DEPLOY_SELF_PATHS = (
    ".github/workflows/deploy.yml",
    "scripts/ci-changes.py",
)

# PR 风险标识路径规则，仅用于在 Step Summary 中醒目提示高关注变更。
RISK_RULES: dict[str, tuple[str, ...]] = {
    "risk_migrations": ("backend/db/migrations/",),
    "risk_agent_loop": (
        "backend/internal/agent/runner.go",
        "backend/internal/agent/before_request.go",
        "backend/internal/agent/request.go",
        "backend/internal/agent/after_request.go",
    ),
    "risk_deps": (
        "backend/go.mod",
        "collector/go.mod",
        "frontend/package.json",
        "admin/package.json",
        "infra/cloudflare/package.json",
    ),
    "risk_deploy": (
        ".github/workflows/deploy.yml",
        "scripts/deploy-host.sh",
        "infra/prod/",
    ),
}


# matches_any 判断单个文件路径是否命中给定前缀或精确路径集合。
def matches_any(path: str, patterns: tuple[str, ...]) -> bool:
    for pattern in patterns:
        if pattern.endswith("/"):
            if path.startswith(pattern):
                return True
        elif path == pattern:
            return True
    return False


# git_diff_files 返回两个提交之间的原始变更路径列表（禁用重命名合并与路径转义，避免跨模块移动或中文路径漏检）。
def git_diff_files(base: str, head: str, diff_filter: str | None = None) -> list[str]:
    cmd = ["git", "diff", "--no-renames", "--name-only", "-z"]
    if diff_filter:
        cmd.append(f"--diff-filter={diff_filter}")
    cmd.extend([base, head])
    out = subprocess.check_output(cmd, text=True)
    return [path for path in out.split("\0") if path]


# is_valid_ancestor 检查给定 SHA 是否存在且是 head 的祖先提交（防止人工回滚或无效标签跳过发布）。
def is_valid_ancestor(base: str, head: str) -> bool:
    if not SHA40_RE.match(base):
        return False
    result = subprocess.run(
        ["git", "merge-base", "--is-ancestor", base, head],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        check=False,
    )
    return result.returncode == 0


# write_github_outputs 将键值对写入 GitHub Actions 的 GITHUB_OUTPUT 文件。
def write_github_outputs(outputs: dict[str, str]) -> None:
    output_path = os.environ.get("GITHUB_OUTPUT")
    if not output_path:
        return
    with Path(output_path).open("a", encoding="utf-8") as fh:
        for key, value in outputs.items():
            if "\n" in value:
                raise ValueError(f"GITHUB_OUTPUT value for {key!r} must be single-line")
            fh.write(f"{key}={value}\n")


# check_repo_guards 校验项目硬纪律：backend/cmd 仅保留 server，且 PR 不新增或修改测试文件。
def check_repo_guards(added_or_modified: list[str]) -> list[str]:
    errors: list[str] = []
    cmd_dir = Path("backend/cmd")
    if cmd_dir.is_dir():
        entries = sorted(p.name for p in cmd_dir.iterdir() if p.name != ".DS_Store")
        if entries != ["server"]:
            errors.append(f"backend/cmd must contain only server (found: {', '.join(entries)})")
    else:
        errors.append("backend/cmd directory not found")

    for path in added_or_modified:
        if TEST_FILE_RE.search(path):
            errors.append(f"forbidden test file in PR: {path} (AGENTS.md forbids test files)")
    return errors


# run_pr 计算 PR CI 的检查矩阵、风险标识并执行仓库基础护栏。
def run_pr(args: argparse.Namespace) -> int:
    changed = git_diff_files(args.base, args.head)
    added_or_modified = git_diff_files(args.base, args.head, diff_filter="AM")

    guard_errors = check_repo_guards(added_or_modified)
    if guard_errors:
        for err in guard_errors:
            print(err, file=sys.stderr)
        return 1

    ci_self_changed = any(matches_any(p, CI_SELF_PATHS) for p in changed)
    outputs: dict[str, str] = {"changed_count": str(len(changed))}

    for name, patterns in PR_RULES.items():
        active = ci_self_changed or any(matches_any(p, patterns) for p in changed)
        outputs[name] = "true" if active else "false"

    for name, patterns in RISK_RULES.items():
        flagged = any(matches_any(p, patterns) for p in changed)
        outputs[name] = "true" if flagged else "false"

    outputs["ci_self_changed"] = "true" if ci_self_changed else "false"
    write_github_outputs(outputs)

    print(f"PR changed files ({len(changed)}):")
    for path in changed[:50]:
        print(f"  - {path}")
    if len(changed) > 50:
        print(f"  ... and {len(changed) - 50} more")
    print("Check matrix:", {k: outputs[k] for k in PR_RULES})
    return 0


# run_deploy 按每个发布目标各自的线上基线 SHA 计算增量发布计划。
def run_deploy(args: argparse.Namespace) -> int:
    bases = {
        "backend": args.backend_base.strip(),
        "admin": args.admin_base.strip(),
        "host_infra": args.host_infra_base.strip(),
        "edge": args.edge_base.strip(),
    }
    force = args.force.strip()
    if force not in ("auto", "all", *DEPLOY_RULES.keys()):
        print(f"invalid --force value: {force}", file=sys.stderr)
        return 1

    selected: dict[str, bool] = {}
    reasons: dict[str, str] = {}

    for target, patterns in DEPLOY_RULES.items():
        if force == "all":
            selected[target] = True
            reasons[target] = "手动全量触发"
            continue
        if force != "auto":
            selected[target] = force == target
            reasons[target] = "手动指定发布" if selected[target] else f"手动仅发布 {force}"
            continue

        base = bases[target]
        if not base:
            selected[target] = True
            reasons[target] = "线上基线未知，保守发布"
            continue
        if base == args.head:
            selected[target] = False
            reasons[target] = f"已运行目标提交 {args.head[:12]}"
            continue
        if not is_valid_ancestor(base, args.head):
            selected[target] = True
            reasons[target] = f"基线 {base[:12]} 非祖先提交，保守发布"
            continue

        changed = git_diff_files(base, args.head)
        if any(matches_any(p, DEPLOY_SELF_PATHS) for p in changed):
            selected[target] = True
            reasons[target] = f"部署流程变动（自 {base[:12]}）"
            continue

        matched = [p for p in changed if matches_any(p, patterns)]
        if matched:
            selected[target] = True
            reasons[target] = f"{len(matched)} 个文件变更（自 {base[:12]}）"
        else:
            selected[target] = False
            reasons[target] = f"无相关改动（保持 {base[:12]}）"

    host_targets = [t for t in ("backend", "admin", "host_infra") if selected[t]]
    host_needed = bool(host_targets)
    any_needed = host_needed or selected["edge"]

    outputs: dict[str, str] = {
        "backend": "true" if selected["backend"] else "false",
        "admin": "true" if selected["admin"] else "false",
        "host_infra": "true" if selected["host_infra"] else "false",
        "edge": "true" if selected["edge"] else "false",
        "host": "true" if host_needed else "false",
        "host_targets": ",".join(host_targets),
        "any": "true" if any_needed else "false",
    }
    for target, reason in reasons.items():
        outputs[f"{target}_reason"] = reason

    write_github_outputs(outputs)
    print("Deploy plan:")
    for target in DEPLOY_RULES:
        flag = "DEPLOY" if selected[target] else "SKIP  "
        print(f"  [{flag}] {target:10s} - {reasons[target]}")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Compute path-aware CI and Deploy execution matrices.")
    subparsers = parser.add_subparsers(dest="command", required=True)

    pr_parser = subparsers.add_parser("pr", help="Compute PR CI check matrix and run repo guards.")
    pr_parser.add_argument("--base", default="HEAD^1", help="Base git revision (default: HEAD^1)")
    pr_parser.add_argument("--head", default="HEAD", help="Head git revision (default: HEAD)")

    deploy_parser = subparsers.add_parser("deploy", help="Compute component-level production deploy plan.")
    deploy_parser.add_argument("--head", required=True, help="Target 40-char commit SHA to deploy")
    deploy_parser.add_argument("--backend-base", default="", help="Currently deployed backend SHA")
    deploy_parser.add_argument("--admin-base", default="", help="Currently deployed admin SHA")
    deploy_parser.add_argument("--host-infra-base", default="", help="Currently deployed host_infra SHA")
    deploy_parser.add_argument("--edge-base", default="", help="Currently deployed edge SHA")
    deploy_parser.add_argument("--force", default="auto", help="Force mode: auto, all, or single target")

    args = parser.parse_args()
    if args.command == "pr":
        return run_pr(args)
    return run_deploy(args)


if __name__ == "__main__":
    raise SystemExit(main())
