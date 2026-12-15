#!/usr/bin/env bash
# 本文件运行在生产主机上：按传入组件列表从 GHCR 拉取目标提交镜像，先完成热备与数据库迁移再落盘配置，按健康优先顺序无损滚动更新、安全诊断、记录发布事件与清理旧备份/旧镜像。
set -euo pipefail
umask 077

# 固定生产目录与 Compose 项目名，保留既有数据库数据卷，同时避免每次发布堆叠整仓源码目录。
publish_root=${PUBLISH_ROOT:-/opt/aether-personal}
prod_dir=$publish_root/prod
backup_dir=$publish_root/backups
project=${PUBLISH_PROJECT:-aether-personal-prod}

[[ $EUID == 0 ]] || { echo '请通过 sudo -n 执行主机部署脚本' >&2; exit 1; }
[[ $# == 2 || $# == 3 ]] || { echo '用法：deploy-host.sh <配置上传目录> <完整提交 SHA> [组件列表]' >&2; exit 1; }
staging_dir=$1
revision=$2
targets_csv=${3:-backend,admin,host_infra}
[[ $staging_dir == /tmp/aether-deploy-* && -f $staging_dir/compose.yaml && -f $staging_dir/Caddyfile && -f $staging_dir/check-migrations.py ]] || { echo '缺少待同步的生产配置文件' >&2; exit 1; }
[[ $revision =~ ^[a-f0-9]{40}$ ]] || { echo '无效的提交 SHA' >&2; exit 1; }
[[ $(uname -m) == x86_64 ]] || { echo '当前镜像仅支持 linux/amd64 应用主机' >&2; exit 1; }
command -v flock >/dev/null
docker compose version >/dev/null

# 解析本次需要更新的主机组件子集（仅允许 backend、admin、host_infra）。
deploy_backend=false
deploy_admin=false
deploy_host_infra=false
IFS=',' read -r -a requested_targets <<< "$targets_csv"
(( ${#requested_targets[@]} > 0 )) || { echo '组件列表不能为空' >&2; exit 1; }
for target in "${requested_targets[@]}"; do
    case "$target" in
        backend) deploy_backend=true ;;
        admin) deploy_admin=true ;;
        host_infra) deploy_host_infra=true ;;
        *)
            printf -- '未知的主机部署目标：%s\n' "$target" >&2
            exit 1
            ;;
    esac
done

# 固定项目名与环境变量文件，复用既有 PostgreSQL 数据卷。
compose() {
    docker compose --project-name "$project" --env-file "$prod_dir/.env" -f "$prod_dir/compose.yaml" "$@"
}

# 读取某个服务当前健康运行容器的真实提交标签；仅允许唯一且健康的实例返回版本。
running_healthy_revision() {
    local svc=$1 id info
    id=$(docker ps -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=$svc")
    [[ -n $id && $id != *$'\n'* ]] || return 1
    info=$(docker inspect "$id" --format '{{index .Config.Labels "org.opencontainers.image.revision"}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}')
    if [[ $info =~ ^([a-f0-9]{40})\ healthy$ ]]; then
        printf -- '%s\n' "${BASH_REMATCH[1]}"
        return 0
    fi
    return 1
}

# 按健康优先顺序依次滚动 api-1 与 api-2：若 api-2 当前不健康而 api-1 健康，则先修复 api-2，避免瞬间失去全部健康实例。
roll_backend() {
    local first='api-1' second='api-2'
    if running_healthy_revision api-1 >/dev/null 2>&1 && ! running_healthy_revision api-2 >/dev/null 2>&1; then
        first='api-2'
        second='api-1'
    fi
    compose up -d --wait --pull never --no-deps "$first"
    compose up -d --wait --pull never --no-deps "$second"
}

# 失败时仅输出容器状态、健康检查状态码及崩溃退出容器的简短启动错误，避免将运行中业务或数据库日志暴露到公开 Actions 日志。
dump_failure_diagnostics() {
    [[ -f $prod_dir/.env && -f $prod_dir/compose.yaml ]] || return 0
    echo '--- 生产容器状态诊断 ---' >&2
    compose ps -a >&2 || true
    local svc id state health exit_code
    for svc in api-1 api-2 admin gateway redis postgres; do
        id=$(compose ps -aq "$svc" 2>/dev/null || true)
        [[ -n $id ]] || continue
        state=$(docker inspect "$id" --format '{{.State.Status}}' 2>/dev/null || true)
        exit_code=$(docker inspect "$id" --format '{{.State.ExitCode}}' 2>/dev/null || true)
        health=$(docker inspect "$id" --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' 2>/dev/null || true)
        if [[ $state != running || ( $health != healthy && $health != none ) ]]; then
            printf -- '容器 %s 异常：state=%s exit=%s health=%s\n' "$svc" "$state" "$exit_code" "$health" >&2
            if [[ $svc != postgres && ( $state == exited || $state == restarting ) ]]; then
                printf -- '--- 容器 %s 最近 20 行启动日志 ---\n' "$svc" >&2
                docker logs --tail 20 "$id" >&2 || true
            fi
        fi
    done
}

# 清理上传的临时配置目录；若中途失败则打印安全诊断并保留现场，不要自动回滚数据库。
cleanup() {
    local status=$?
    if (( status != 0 )); then
        dump_failure_diagnostics
        echo '主机部署未完成；已保留备份与现场，请排查后重新运行部署，不要自动执行 goose down。' >&2
    fi
    rm -rf -- "$staging_dir"
    exit "$status"
}
trap cleanup EXIT

# 独占主机锁防止并发部署交错执行迁移或容器切换，进程退出由内核自动释放。
install -d -m 700 "$publish_root/publish" "$backup_dir"
install -d -m 755 "$prod_dir" "$prod_dir/caddy"
exec 9>"$publish_root/publish/install.lock"
flock -n 9 || { echo '另一个主机部署正在运行' >&2; exit 1; }

# 预留至少一份新备份体积加 2 GiB 工作余量，避免备份或镜像拉取写满生产磁盘。
check_disk_space() {
    local newest_backup backup_bytes=0 available required
    newest_backup=$(find "$backup_dir" -maxdepth 1 -type f -name 'pre-*.dump' -printf '%T@ %s\n' | sort -nr | sed -n '1p')
    backup_bytes=${newest_backup#* }
    backup_bytes=${backup_bytes:-0}
    available=$(df -B1 --output=avail "$publish_root" | awk 'NR == 2 { print $1 }')
    required=$((backup_bytes + 2 * 1024 * 1024 * 1024))
    if (( available < required )); then
        printf -- '生产磁盘空间不足：可用 %s 字节，部署至少需要 %s 字节\n' "$available" "$required" >&2
        return 1
    fi
}

# 首次从旧版 releases/<id> 目录布局迁移时，自动从正在运行的 api-1 容器定位并复制原生产 .env。
if [[ ! -f $prod_dir/.env ]]; then
    api=$(docker ps -aq --filter "label=com.docker.compose.project=$project" --filter label=com.docker.compose.service=api-1)
    [[ -n $api && $api != *$'\n'* ]] || { echo '未找到固定目录 .env，且无法唯一定位现有 api-1 容器' >&2; exit 1; }
    previous_config=$(docker inspect "$api" --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}')
    [[ $previous_config == /*/compose.yaml && -r ${previous_config%/*}/.env ]] || { echo '无法从现有容器定位原生产 .env' >&2; exit 1; }
    install -m 600 "${previous_config%/*}/.env" "$prod_dir/.env"
fi

# 未选中的组件直接从当前健康运行的容器 Label 取真实版本，绝不依赖可能受部分失败污染的 .env。
if [[ $deploy_backend == true ]]; then
    target_backend_tag=$revision
else
    api1_rev=$(running_healthy_revision api-1) || { echo 'api-1 未处于健康运行状态，请同时包含 backend 部署' >&2; exit 1; }
    api2_rev=$(running_healthy_revision api-2) || { echo 'api-2 未处于健康运行状态，请同时包含 backend 部署' >&2; exit 1; }
    [[ $api1_rev == "$api2_rev" ]] || { echo "api-1($api1_rev) 与 api-2($api2_rev) 版本不一致，请同时包含 backend 部署" >&2; exit 1; }
    target_backend_tag=$api1_rev
fi

if [[ $deploy_admin == true ]]; then
    target_admin_tag=$revision
else
    target_admin_tag=$(running_healthy_revision admin) || { echo 'admin 未处于健康运行状态，请同时包含 admin 部署' >&2; exit 1; }
fi

# 在临时目录拼装并校验新配置；所有拉取、热备与数据库迁移均先在临时配置下完成，避免迁移失败污染生产 .env。
unset RELEASE_TAG BACKEND_TAG ADMIN_TAG
grep -Ev '^(RELEASE_TAG|BACKEND_TAG|ADMIN_TAG)=' "$prod_dir/.env" > "$staging_dir/.env" || true
printf -- 'BACKEND_TAG=%s\nADMIN_TAG=%s\n' "$target_backend_tag" "$target_admin_tag" >> "$staging_dir/.env"
chmod 600 "$staging_dir/.env"
staging_compose() {
    docker compose --project-name "$project" --env-file "$staging_dir/.env" -f "$staging_dir/compose.yaml" "$@"
}
staging_compose config --quiet

check_disk_space

pull_services=()
if [[ $deploy_backend == true ]]; then
    pull_services+=(api-1 api-2)
fi
if [[ $deploy_admin == true ]]; then
    pull_services+=(admin)
fi
if [[ $deploy_host_infra == true ]]; then
    pull_services+=(postgres redis gateway cloudflared)
fi
staging_compose pull "${pull_services[@]}"
check_disk_space

# 仅在 backend 变更时执行在线热备、未应用迁移防删检查与 goose 迁移；任一步失败均不会写入生产 .env。
if [[ $deploy_backend == true ]]; then
    backup=$backup_dir/pre-${revision:0:12}-$(date -u +%Y%m%dT%H%M%SZ).dump
    staging_compose exec -T postgres pg_dump -U aether -d aether -Fc > "$backup.partial"
    staging_compose exec -T postgres pg_restore --list < "$backup.partial" >/dev/null
    chmod 600 "$backup.partial"
    mv "$backup.partial" "$backup"
    printf -- '在线热备完成：%s\n' "$backup"

    current_db_version=$(staging_compose exec -T postgres psql -U aether -d aether -Atc 'SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied')
    migrations_check_dir=$(mktemp -d "$staging_dir/migrations.XXXXXX")
    staging_compose run --rm --pull never --no-deps --entrypoint sh api-1 -c 'tar -C /app/db/migrations -cf - .' | tar -C "$migrations_check_dir" -xf -
    python3 "$staging_dir/check-migrations.py" --min-version "$((current_db_version + 1))" "$migrations_check_dir"

    staging_compose run --rm --pull never migrate
fi

# 热备与迁移全部成功后才落盘生产配置与新镜像标签；Caddyfile 放入独立挂载目录，彻底规避单文件 bind-mount 的 inode 失效问题。
install -m 644 "$staging_dir/compose.yaml" "$prod_dir/compose.yaml"
install -m 644 "$staging_dir/Caddyfile" "$prod_dir/caddy/Caddyfile"
mv "$staging_dir/.env" "$prod_dir/.env"

# 按需滚动更新容器：后端优先修复异常实例，确保零中断切换。
if [[ $deploy_backend == true ]]; then
    roll_backend
fi

if [[ $deploy_admin == true ]]; then
    compose up -d --wait --pull never --no-deps admin
fi

if [[ $deploy_host_infra == true ]]; then
    compose up -d --wait --pull never postgres redis
    roll_backend
    compose up -d --wait --pull never --remove-orphans admin gateway cloudflared
    compose exec -T gateway caddy validate --config /etc/caddy/Caddyfile
    compose exec -T gateway caddy reload --force --config /etc/caddy/Caddyfile
fi

# 核对全部核心容器健康状态与各组件真实运行镜像标签，确保无半成品状态。
redis_container=$(compose ps -q redis)
[[ $(docker inspect "$redis_container" --format '{{.State.Health.Status}}') == healthy ]] || { echo 'redis 未处于健康状态' >&2; exit 1; }
for service in api-1 api-2; do
    actual=$(running_healthy_revision "$service") || { echo "$service 未处于健康运行状态" >&2; exit 1; }
    [[ $actual == "$target_backend_tag" ]] || { echo "$service 未运行目标提交镜像（预期：$target_backend_tag，实际：$actual）" >&2; exit 1; }
done
admin_actual=$(running_healthy_revision admin) || { echo 'admin 未处于健康运行状态' >&2; exit 1; }
[[ $admin_actual == "$target_admin_tag" ]] || { echo "admin 未运行目标提交镜像（预期：$target_admin_tag，实际：$admin_actual）" >&2; exit 1; }

if [[ $deploy_backend == true ]]; then
    database_version=$(compose exec -T postgres psql -U aether -d aether -Atc 'SELECT max(version_id) FROM goose_db_version WHERE is_applied')
    latest_migration=$(compose exec -T api-1 sh -c 'ls /app/db/migrations/[0-9]*_*.sql | sort | tail -n 1')
    latest_migration=$(basename "$latest_migration")
    [[ $database_version -eq $((10#${latest_migration%%_*})) ]] || { echo "数据库版本（$database_version）与镜像迁移（$latest_migration）不一致" >&2; exit 1; }
fi

# 全部验收通过后再原子更新 host_infra 游标并写入生产发布记录，杜绝失败发布污染状态基线。
if [[ $deploy_host_infra == true ]]; then
    printf -- '%s\n' "$revision" > "$staging_dir/.host-infra-revision"
    install -m 644 "$staging_dir/.host-infra-revision" "$prod_dir/.host-infra-revision"
fi

release_summary=''
if [[ -f $staging_dir/release-summary.txt ]]; then
    IFS= read -r release_summary < "$staging_dir/release-summary.txt" || true
fi
tagged_summary="[$targets_csv] $release_summary"
compose exec -T postgres psql -v ON_ERROR_STOP=1 -U aether -d aether \
    -v revision="$revision" \
    -v summary="$tagged_summary" <<'SQL'
INSERT INTO deployments (revision, summary)
VALUES (:'revision', :'summary');
SQL

# 全部验收通过后再保留最近 3 份数据库备份并清理未被容器引用的旧镜像。
if [[ $deploy_backend == true ]]; then
    find "$backup_dir" -maxdepth 1 -type f -name 'pre-*.dump' -printf '%T@ %p\n' |
        sort -k1,1nr -k2,2 | tail -n +4 | cut -d ' ' -f2- |
        while IFS= read -r old_backup; do
            [[ -n $old_backup ]] || continue
            rm -- "$old_backup"
            printf -- '已清理旧备份：%s\n' "$old_backup"
        done
fi
docker image prune -af

compose ps
printf -- '主机部署完成：提交 %s（组件：%s）\n' "$revision" "$targets_csv"
