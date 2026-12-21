# 本文件供本机定时 Dreaming 使用：通过现有发布 SSH 连接导出生产增量对话与个人 Wiki 页面（附带页面集指纹），整理抽象后在用户事务锁与可选基线指纹校验下原子写回生产 PostgreSQL。

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import posixpath
import re
import shlex
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[2]
PROJECT_FILTER = "label=com.docker.compose.project=aether-personal-prod"
MAX_PAGE_CHARS = 12000
FORBIDDEN_NAME_RE = re.compile(r"(^|[-_/])(log|part-\d+|\d{4}-\d{2}-\d{2})([-_./]|$)", re.IGNORECASE)


# 沿用发布配置中的 SSH 目标与主机公钥校验，不引入额外连接配置。
def ssh_command(config, repo_root):
    host = config["ssh_host"]
    if not re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_.@-]*", host):
        raise ValueError("ssh_host 必须为 SSH alias 或 user@host")
    command = [
        "ssh", "-T", "-C", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
        "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=15",
        "-o", "ServerAliveCountMax=3",
    ]
    if "ssh_config" in config:
        command.extend(["-F", str(repo_root / Path(config["ssh_config"]).expanduser())])
    return [*command, host]


# 在远端宿主执行 Docker 命令并通过 stdin 传递 SQL，避免远端 shell 拼接转义风险。
def docker(ssh, *arguments, input_text=None):
    result = subprocess.run(
        [*ssh, shlex.join(["sudo", "-n", "docker", *arguments])],
        input=input_text,
        stdin=subprocess.DEVNULL if input_text is None else None,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        check=True,
    )
    return result.stdout


# 按 Compose 标签定位生产 PostgreSQL 容器，发布重建容器后依然可用。
def find_postgres_container(ssh):
    containers = docker(
        ssh, "ps", "-aq", "--filter", PROJECT_FILTER,
        "--filter", "label=com.docker.compose.service=postgres",
    ).splitlines()
    if len(containers) != 1:
        raise ValueError(f"生产 postgres 服务匹配到 {len(containers)} 个容器")
    return containers[0]


# 在只读事务与统一超时内执行 PostgreSQL 查询并返回原始 stdout。
def run_readonly_sql(ssh, container, sql):
    wrapped = (
        "BEGIN READ ONLY;\n"
        "SET LOCAL statement_timeout = '30s';\n"
        "SET LOCAL TIME ZONE 'UTC';\n"
        f"{sql.strip()}\n"
        "ROLLBACK;\n"
    )
    return docker(
        ssh, "exec", "-i", container, "psql", "-U", "aether", "-d", "aether",
        "-X", "-q", "-t", "-A", "--no-password", "--set=ON_ERROR_STOP=1",
        "--pset=pager=off", "--file=-",
        input_text=wrapped,
    )


# 执行返回单列单行 JSON 的只读 SQL 查询，便于 Python 直接解析复杂正文。
def query_json(ssh, container, sql):
    output = run_readonly_sql(ssh, container, sql).strip()
    return json.loads(output) if output else None


# 按用户名或 UUID 解析唯一目标用户，避免误改他人 Wiki。
def resolve_user(ssh, container, identifier):
    ident_hex = identifier.encode("utf-8").hex()
    row = query_json(
        ssh,
        container,
        f"""
        SELECT coalesce(
            (SELECT json_build_object('id', id, 'username', username)
             FROM users
             WHERE username = convert_from(decode('{ident_hex}', 'hex'), 'UTF8')
                OR id::text = convert_from(decode('{ident_hex}', 'hex'), 'UTF8')
             LIMIT 1),
            'null'::json
        );
        """,
    )
    if not row:
        raise ValueError(f"未找到用户：{identifier}")
    return row


# 列出指定小时窗口内有新用户对话的活跃账号与当前 Wiki 体量。
def cmd_active_users(ssh, container, hours):
    if hours <= 0 or hours > 720:
        raise ValueError("hours 必须在 1 到 720 之间")
    rows = query_json(
        ssh,
        container,
        f"""
        WITH recent AS (
            SELECT user_id,
                   count(*) AS new_user_messages,
                   min(created_at) AS first_msg_at,
                   max(created_at) AS last_msg_at
            FROM messages
            WHERE created_at >= now() - interval '{hours} hours'
              AND role = 'user'
              AND NOT is_summary
              AND content ->> 'name' IS DISTINCT FROM 'current_time'
            GROUP BY user_id
        ),
        wiki AS (
            SELECT user_id,
                   count(*) AS wiki_pages,
                   coalesce(sum(char_length(content)), 0) AS wiki_chars,
                   max(updated_at) AS last_wiki_updated_at
            FROM wiki_pages
            GROUP BY user_id
        )
        SELECT coalesce(json_agg(row_to_json(t) ORDER BY t.last_msg_at DESC), '[]'::json)
        FROM (
            SELECT u.id,
                   u.username,
                   r.new_user_messages,
                   r.first_msg_at,
                   r.last_msg_at,
                   coalesce(w.wiki_pages, 0) AS wiki_pages,
                   coalesce(w.wiki_chars, 0) AS wiki_chars,
                   w.last_wiki_updated_at
            FROM recent r
            JOIN users u ON u.id = r.user_id
            LEFT JOIN wiki w ON w.user_id = u.id
        ) t;
        """,
    )
    print(json.dumps(rows, ensure_ascii=False, indent=2))


# wiki_fingerprint_expr 返回在 PostgreSQL 内对单用户全部 wiki_pages 计算稳定 SHA-256 指纹的 SQL 表达式，供导出与写回锁内复用。
def wiki_fingerprint_expr(user_id):
    return (
        "encode("
        "sha256("
        "convert_to("
        "coalesce("
        "(SELECT string_agg(path || E'\\x1f' || content, E'\\x1e' ORDER BY path) "
        f"FROM wiki_pages WHERE user_id = '{user_id}'::uuid), ''"
        "), 'UTF8')"
        "), 'hex')"
    )


# 导出指定用户的当前 Wiki 页面、基线指纹、定时任务与窗口内增量对话，供本机 Dreaming 整理抽象。
def cmd_export(ssh, container, user_identifier, hours, since, wiki_only, out_path):
    user = resolve_user(ssh, container, user_identifier)
    user_id = user["id"]

    wiki_snapshot = query_json(
        ssh,
        container,
        f"""
        SELECT json_build_object(
            'fingerprint', {wiki_fingerprint_expr(user_id)},
            'pages', coalesce(
                (SELECT json_agg(
                    json_build_object(
                        'path', path,
                        'chars', char_length(content),
                        'updated_at', updated_at,
                        'content', content
                    ) ORDER BY path
                )
                FROM wiki_pages
                WHERE user_id = '{user_id}'::uuid),
                '[]'::json
            )
        );
        """,
    )
    wiki_fingerprint = wiki_snapshot["fingerprint"]
    wiki_pages = wiki_snapshot["pages"]

    schedules = query_json(
        ssh,
        container,
        f"""
        SELECT coalesce(
            json_agg(
                json_build_object(
                    'id', id,
                    'title', title,
                    'cron', cron,
                    'paused', paused,
                    'next_run_at', next_run_at
                ) ORDER BY created_at DESC
            ),
            '[]'::json
        )
        FROM schedules
        WHERE user_id = '{user_id}'::uuid AND NOT paused;
        """,
    )

    messages = []
    if not wiki_only:
        if since:
            since_hex = since.encode("utf-8").hex()
            time_clause = f"created_at >= convert_from(decode('{since_hex}', 'hex'), 'UTF8')::timestamptz"
        else:
            if hours <= 0 or hours > 720:
                raise ValueError("hours 必须在 1 到 720 之间")
            time_clause = f"created_at >= now() - interval '{hours} hours'"

        # 在 PostgreSQL 侧直接抽取消息正文、过滤纯工具调用空行并截断超长外部采集批次，按行输出 JSON 避免单行超大 json_agg 传输截断。
        message_lines = run_readonly_sql(
            ssh,
            container,
            f"""
            WITH extracted AS (
                SELECT m.sequence,
                       m.role,
                       m.content ->> 'name' AS name,
                       m.created_at,
                       CASE jsonb_typeof(m.content -> 'content')
                           WHEN 'string' THEN btrim(m.content ->> 'content', E' \\t\\r\\n')
                           WHEN 'array' THEN coalesce(
                               (
                                   SELECT string_agg(part_text, E'\\n' ORDER BY ord)
                                   FROM (
                                       SELECT ord,
                                              CASE
                                                  WHEN jsonb_typeof(elem) = 'object'
                                                   AND elem ->> 'type' = 'text'
                                                   AND jsonb_typeof(elem -> 'text') = 'string'
                                                  THEN btrim(elem ->> 'text', E' \\t\\r\\n')
                                                  WHEN jsonb_typeof(elem) = 'object'
                                                   AND elem ->> 'type' = 'image_url'
                                                  THEN '[image]'
                                                  ELSE ''
                                              END AS part_text
                                       FROM jsonb_array_elements(m.content -> 'content') WITH ORDINALITY AS arr(elem, ord)
                                   ) parts
                                   WHERE parts.part_text <> ''
                               ),
                               ''
                           )
                           ELSE ''
                       END AS text
                FROM messages m
                WHERE m.user_id = '{user_id}'::uuid
                  AND {time_clause}
                  AND NOT m.is_summary
                  AND m.role IN ('user', 'assistant')
                  AND m.content ->> 'name' IS DISTINCT FROM 'current_time'
            )
            SELECT row_to_json(out)
            FROM (
                SELECT sequence,
                       role,
                       name,
                       created_at,
                       CASE
                           WHEN name = 'collector_digest' AND char_length(text) > 2000
                           THEN left(text, 2000) || E'\\n...[truncated collector_digest]'
                           ELSE text
                       END AS text
                FROM extracted
                WHERE text <> ''
            ) out
            ORDER BY out.sequence ASC;
            """,
        )
        messages = [json.loads(line) for line in message_lines.splitlines() if line.strip()]

    payload = {
        "user": user,
        "exported_at": datetime.now(timezone.utc).isoformat(),
        "wiki_fingerprint": wiki_fingerprint,
        "wiki_pages": wiki_pages,
        "active_schedules": schedules,
        "messages": messages,
    }
    encoded = json.dumps(payload, ensure_ascii=False, indent=2)
    if out_path:
        target = Path(out_path)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(encoded + "\n", encoding="utf-8")
        print(f"Exported {user['username']}: {len(wiki_pages)} wiki pages, {len(messages)} messages -> {target}")
    else:
        print(encoded)


# 校验待写入的目标 Wiki 页面集合，确保路径合法、单页不超限且不退化为日期流水账或分卷。
def validate_wiki_bundle(pages_map, max_page_chars):
    if not isinstance(pages_map, dict) or not pages_map:
        raise ValueError("输入 JSON 必须包含非空的 pages 对象")
    if "/wiki/index.md" not in pages_map:
        raise ValueError("pages 必须包含总索引 /wiki/index.md")

    total_chars = 0
    normalized = {}
    for page_path, content in pages_map.items():
        if not isinstance(page_path, str) or not isinstance(content, str):
            raise ValueError("pages 的键和值都必须是字符串")
        if not page_path.startswith("/wiki/") or not page_path.endswith(".md"):
            raise ValueError(f"非法 Wiki 路径（须位于 /wiki/ 且以 .md 结尾）：{page_path}")
        if "\\" in page_path or "\x00" in page_path or posixpath.normpath(page_path) != page_path:
            raise ValueError(f"非法或未归一的 Wiki 路径：{page_path}")
        rel = page_path[len("/wiki/"):]
        if FORBIDDEN_NAME_RE.search(rel):
            raise ValueError(f"禁止按日期流水账或分卷命名 Wiki 页面：{page_path}")
        body = content.strip() + "\n"
        chars = len(body)
        if chars > max_page_chars:
            raise ValueError(f"{page_path} 长度 {chars} 超过单页上限 {max_page_chars}")
        total_chars += chars
        normalized[page_path] = body

    sorted_paths = sorted(normalized)
    for idx, current in enumerate(sorted_paths):
        prefix = current + "/"
        if idx + 1 < len(sorted_paths) and sorted_paths[idx + 1].startswith(prefix):
            raise ValueError(f"页面路径与隐式目录冲突：{current} 与 {sorted_paths[idx + 1]}")

    return normalized, total_chars


# 写前将生产现有 Wiki 备份到 .local/wiki-backups/（权限 0600），便于随时回滚。
def backup_existing_wiki(ssh, container, user, backup_dir):
    existing = query_json(
        ssh,
        container,
        f"""
        SELECT coalesce(
            json_agg(
                json_build_object('path', path, 'content', content, 'updated_at', updated_at)
                ORDER BY path
            ),
            '[]'::json
        )
        FROM wiki_pages
        WHERE user_id = '{user["id"]}'::uuid;
        """,
    )
    backup_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(backup_dir, 0o700)
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    safe_name = re.sub(r"[^a-zA-Z0-9._-]+", "_", user["username"])
    backup_path = backup_dir / f"{safe_name}-{stamp}.json"
    backup_path.write_text(
        json.dumps({"user": user, "backed_up_at": stamp, "pages": existing}, ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    os.chmod(backup_path, 0o600)
    return backup_path, len(existing)


# 在单个 PostgreSQL 事务内原子同步用户 Wiki：加同款用户事务锁与在线追加串行；若提供基线指纹，锁内核对一致后再写回，防止覆盖整理期间的在线追加。
def cmd_apply(ssh, container, user_identifier, input_path, max_page_chars, dry_run, backup_dir, expected_fingerprint):
    raw = json.loads(Path(input_path).read_text(encoding="utf-8"))
    pages_map = raw["pages"] if isinstance(raw, dict) and "pages" in raw else raw
    if not expected_fingerprint and isinstance(raw, dict):
        expected_fingerprint = raw.get("expected_fingerprint") or raw.get("wiki_fingerprint") or ""
    expected_fingerprint = expected_fingerprint.strip().lower()
    if expected_fingerprint and not re.fullmatch(r"[0-9a-f]{64}", expected_fingerprint):
        raise ValueError("expected_fingerprint 必须为 64 位十六进制 SHA-256")
    normalized, total_chars = validate_wiki_bundle(pages_map, max_page_chars)
    user = resolve_user(ssh, container, user_identifier)
    user_id = user["id"]

    if dry_run:
        print(f"[DRY RUN] {user['username']}: {len(normalized)} pages, {total_chars} chars valid")
        for p, body in sorted(normalized.items()):
            print(f"  {p} ({len(body)} chars)")
        return

    backup_path, prev_count = backup_existing_wiki(ssh, container, user, backup_dir)

    path_literals = ", ".join(
        f"convert_from(decode('{p.encode('utf-8').hex()}', 'hex'), 'UTF8')"
        for p in sorted(normalized)
    )
    statements = [
        "BEGIN;",
        "SET LOCAL statement_timeout = '30s';",
        f"SELECT pg_advisory_xact_lock(hashtextextended('wiki:{user_id}', 0));",
    ]
    if expected_fingerprint:
        statements.append(
            f"""
            DO $$
            DECLARE
                cur_fp text;
            BEGIN
                SELECT {wiki_fingerprint_expr(user_id)} INTO cur_fp;
                IF cur_fp <> '{expected_fingerprint}' THEN
                    RAISE EXCEPTION 'wiki_pages changed since export (expected %, current %); re-export and retry', '{expected_fingerprint}', cur_fp;
                END IF;
            END $$;
            """.strip()
        )
    statements.append(
        f"DELETE FROM wiki_pages WHERE user_id = '{user_id}'::uuid AND path NOT IN ({path_literals});"
    )
    for p, body in sorted(normalized.items()):
        p_hex = p.encode("utf-8").hex()
        b_hex = body.encode("utf-8").hex()
        statements.append(
            f"""
            INSERT INTO wiki_pages (user_id, path, content, updated_at)
            VALUES (
                '{user_id}'::uuid,
                convert_from(decode('{p_hex}', 'hex'), 'UTF8'),
                convert_from(decode('{b_hex}', 'hex'), 'UTF8'),
                now()
            )
            ON CONFLICT (user_id, path) DO UPDATE
            SET content = EXCLUDED.content,
                updated_at = now()
            WHERE wiki_pages.content IS DISTINCT FROM EXCLUDED.content;
            """.strip()
        )
    statements.append("COMMIT;")

    docker(
        ssh, "exec", "-i", container, "psql", "-U", "aether", "-d", "aether",
        "-X", "-q", "--no-password", "--set=ON_ERROR_STOP=1",
        "--pset=pager=off", "--file=-",
        input_text="\n".join(statements) + "\n",
    )
    print(
        f"Applied wiki for {user['username']}: "
        f"{prev_count} -> {len(normalized)} pages, {total_chars} chars "
        f"(backup: {backup_path})"
    )


def main():
    parser = argparse.ArgumentParser(description="导出生产增量对话与个人 Wiki 页面，或手动校验后原子写回 PostgreSQL。")
    parser.add_argument("--config", type=Path, default=ROOT / ".local/publish.json")
    sub = parser.add_subparsers(dest="command", required=True)

    p_active = sub.add_parser("active-users", help="列出指定小时窗口内有新用户对话的账号")
    p_active.add_argument("--hours", type=int, default=26)

    p_export = sub.add_parser("export", help="导出指定用户的当前 Wiki 与增量对话")
    p_export.add_argument("--user", required=True, help="用户名或 UUID")
    p_export.add_argument("--hours", type=int, default=26)
    p_export.add_argument("--since", help="RFC3339 起始时间（覆盖 --hours）")
    p_export.add_argument("--wiki-only", action="store_true", help="仅导出 Wiki 页面，不拉取对话")
    p_export.add_argument("--out", help="输出到指定 JSON 文件")

    p_apply = sub.add_parser("apply", help="校验并原子写回指定用户的完整 Wiki 页面集")
    p_apply.add_argument("--user", required=True, help="用户名或 UUID")
    p_apply.add_argument("--input", required=True, help="包含 pages 映射的 JSON 文件路径")
    p_apply.add_argument("--max-page-chars", type=int, default=MAX_PAGE_CHARS)
    p_apply.add_argument("--expected-fingerprint", default="", help="导出时的 wiki_fingerprint；传入后在锁内校验未发生并发改动")
    p_apply.add_argument("--dry-run", action="store_true", help="仅校验不写库")

    args = parser.parse_args()
    config_path = args.config.resolve()
    config = json.loads(config_path.read_text(encoding="utf-8"))
    repo_root = config_path.parent.parent if config_path.parent.name == ".local" else ROOT
    ssh = ssh_command(config, repo_root)
    container = find_postgres_container(ssh)

    if args.command == "active-users":
        cmd_active_users(ssh, container, args.hours)
    elif args.command == "export":
        cmd_export(ssh, container, args.user, args.hours, args.since, args.wiki_only, args.out)
    elif args.command == "apply":
        backup_dir = args.config.resolve().parent / "wiki-backups"
        cmd_apply(
            ssh, container, args.user, args.input, args.max_page_chars,
            args.dry_run, backup_dir, args.expected_fingerprint,
        )


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        if error.stderr:
            print(error.stderr.rstrip("\n"), file=sys.stderr)
        sys.exit(error.returncode if error.returncode > 0 else 1)
    except (KeyError, OSError, TypeError, ValueError, json.JSONDecodeError) as error:
        sys.exit(f"Wiki 同步失败：{error}")
