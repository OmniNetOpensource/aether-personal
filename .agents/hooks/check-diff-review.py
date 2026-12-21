#!/usr/bin/env python3
# 本文件是 Antigravity Stop 生命周期钩子：在顶层主代理准备收尾且后台任务均空闲时，检测当前分支相对 origin/main 的手写代码 diff 规模；
# 若改动超过阈值且该 diff 内容指纹尚未触发过复核，则拦截停机并提示主代理立即派发只读 Review subagent。

import hashlib
import json
from pathlib import Path
import subprocess
import sys

# 触发只读 Review 的手写代码变动阈值（满足其一即触发）。
MIN_CHANGED_LINES = 200
MIN_CHANGED_FILES = 6

# 自动生成文件与锁文件不计入人工审阅体量，避免 sqlc 重新生成或依赖更新造成误触发。
GENERATED_EXACT_PATHS = {
    "backend/internal/database/db.go",
    "backend/internal/database/models.go",
    "backend/internal/database/querier.go",
}
GENERATED_SUFFIXES = (
    ".sql.go",
    ".gen.ts",
    "pnpm-lock.yaml",
    "package-lock.json",
    "go.sum",
)


# is_ignored_path 过滤自动生成代码与依赖锁文件，只统计需要人工或跨模型审阅的手写源码。
def is_ignored_path(rel_path: str) -> bool:
    if rel_path in GENERATED_EXACT_PATHS:
        return True
    return rel_path.endswith(GENERATED_SUFFIXES)


# run_git 在 agent 工作目录下执行只读 git 命令，失败时返回 None 以便外层安全放行。
def run_git(cwd: str, *args: str) -> str | None:
    try:
        proc = subprocess.run(
            ["git", *args],
            cwd=cwd,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            text=True,
            timeout=5,
            check=True,
        )
        return proc.stdout
    except (OSError, subprocess.SubprocessError):
        return None


# compute_diff_stats 统计当前分支（含工作区未提交修改与未跟踪新文件）相对 origin/main 共同祖先的手写代码改动量与内容指纹。
def compute_diff_stats(cwd: str) -> tuple[int, int, int, str] | None:
    branch = run_git(cwd, "rev-parse", "--abbrev-ref", "HEAD")
    if branch is None or branch.strip() == "main":
        return None
    base = run_git(cwd, "merge-base", "origin/main", "HEAD")
    if not base:
        return None
    base_sha = base.strip()
    numstat = run_git(cwd, "diff", "--numstat", base_sha)
    if numstat is None:
        return None

    files = 0
    added = 0
    deleted = 0
    tracked_paths: list[str] = []
    for raw_line in numstat.splitlines():
        parts = raw_line.split("\t", 2)
        if len(parts) != 3:
            continue
        add_text, del_text, file_path = parts
        if is_ignored_path(file_path):
            continue
        files += 1
        tracked_paths.append(file_path)
        if add_text.isdigit():
            added += int(add_text)
        if del_text.isdigit():
            deleted += int(del_text)

    untracked_raw = run_git(cwd, "ls-files", "--others", "--exclude-standard")
    untracked_paths: list[str] = []
    root = Path(cwd)
    if untracked_raw:
        for file_path in untracked_raw.splitlines():
            if not file_path or is_ignored_path(file_path):
                continue
            full_path = root / file_path
            if not full_path.is_file():
                continue
            files += 1
            untracked_paths.append(file_path)
            try:
                raw_bytes = full_path.read_bytes()
                if b"\x00" not in raw_bytes:
                    added += len(raw_bytes.splitlines())
            except OSError:
                pass

    if files == 0:
        return 0, 0, 0, ""

    hasher = hashlib.sha256()
    hasher.update(base_sha.encode("utf-8"))
    if tracked_paths:
        patch = run_git(cwd, "diff", "--no-color", base_sha, "--", *sorted(tracked_paths))
        if patch is None:
            return None
        hasher.update(b"\x00PATCH\x00")
        hasher.update(patch.encode("utf-8", errors="replace"))
    for file_path in sorted(untracked_paths):
        hasher.update(b"\x00UNTRACKED\x00")
        hasher.update(file_path.encode("utf-8"))
        hasher.update(b"\x00")
        try:
            hasher.update((root / file_path).read_bytes())
        except OSError:
            pass

    return files, added, deleted, hasher.hexdigest()


# already_triggered 按会话记录已触发过的 diff 内容指纹，确保同一份改动只触发一次 Review，绝不陷入死循环。
def already_triggered(artifact_dir: str, conversation_id: str, fingerprint: str) -> bool:
    if not artifact_dir or not conversation_id:
        return True
    state_path = Path(artifact_dir) / "scratch" / "large-diff-review-hook.json"
    state: dict[str, str] = {}
    if state_path.is_file():
        try:
            loaded = json.loads(state_path.read_text(encoding="utf-8"))
            if isinstance(loaded, dict):
                state = {str(k): str(v) for k, v in loaded.items()}
        except (OSError, json.JSONDecodeError):
            state = {}
    if state.get(conversation_id) == fingerprint:
        return True
    state[conversation_id] = fingerprint
    try:
        state_path.parent.mkdir(parents=True, exist_ok=True)
        state_path.write_text(json.dumps(state, indent=2) + "\n", encoding="utf-8")
    except OSError:
        return True
    return False


def main() -> int:
    try:
        payload = json.loads(sys.stdin.read() or "{}")
    except json.JSONDecodeError:
        print("{}")
        return 0

    conversation_id = str(payload.get("conversationId") or "")
    root_conversation_id = str(payload.get("rootConversationId") or "")
    # 子代理会话不触发 Stop diff 审查，避免 Review 子代理结束时套娃再次派发审查。
    if root_conversation_id and root_conversation_id != conversation_id:
        print("{}")
        return 0

    # 仅在正常完成一轮（无未决工具调用、后台全部空闲且非 Stop 续跑）时检查 diff 规模。
    if (
        payload.get("terminationReason") != "NO_TOOL_CALL"
        or payload.get("fullyIdle") is not True
        or payload.get("continuationActive") is True
    ):
        print("{}")
        return 0

    cwd = payload.get("cwd") or ""
    if not cwd:
        print("{}")
        return 0

    stats = compute_diff_stats(cwd)
    if stats is None:
        print("{}")
        return 0

    files, added, deleted, fingerprint = stats
    total_lines = added + deleted
    if total_lines < MIN_CHANGED_LINES and files < MIN_CHANGED_FILES:
        print("{}")
        return 0

    if already_triggered(str(payload.get("artifactDirectoryPath") or ""), conversation_id, fingerprint):
        print("{}")
        return 0

    reason = (
        f"检测到当前分支相对 origin/main 的手写代码改动较大"
        f"（{files} 个文件，+{added}/-{deleted} 行，合计 {total_lines} 行）。"
        f"请立即派发一个只读 Review subagent（优先跨模型如 GPT-6.3 Astra）审查本次 diff，"
        f"重点排查真实 bug、数据/并发边界与不必要的防御性代码，汇总审查结论后再结束。"
    )
    print(json.dumps({"decision": "continue", "reason": reason}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
