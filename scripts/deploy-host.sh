#!/usr/bin/env bash
# 本文件运行在生产主机上：从 GHCR 拉取目标提交镜像，完成在线热备、数据库迁移、双后端无损滚动切换、记录发布事件与旧备份/旧镜像清理。
set -euo pipefail
umask 077

# 固定生产目录与 Compose 项目名，保留既有数据库数据卷，同时避免每次发布堆叠整仓源码目录。
publish_root=${PUBLISH_ROOT:-/opt/aether-personal}
prod_dir=$publish_root/prod
backup_dir=$publish_root/backups
project=${PUBLISH_PROJECT:-aether-personal-prod}

[[ $EUID == 0 ]] || { echo '请通过 sudo -n 执行主机部署脚本' >&2; exit 1; }
[[ $# == 2 ]] || { echo '用法：deploy-host.sh <配置上传目录> <完整提交 SHA>' >&2; exit 1; }
staging_dir=$1
revision=$2
[[ $staging_dir == /tmp/aether-deploy-* && -f $staging_dir/compose.yaml && -f $staging_dir/Caddyfile && -f $staging_dir/check-migrations.py ]] || { echo '缺少待同步的生产配置文件' >&2; exit 1; }
[[ $revision =~ ^[a-f0-9]{40}$ ]] || { echo '无效的提交 SHA' >&2; exit 1; }
[[ $(uname -m) == x86_64 ]] || { echo '当前镜像仅支持 linux/amd64 应用主机' >&2; exit 1; }
command -v flock >/dev/null
docker compose version >/dev/null

# 清理上传的临时配置目录；若中途失败则提示保留现场、不要自动回滚数据库。
cleanup() {
    local status=$?
    rm -rf -- "$staging_dir"
    if (( status != 0 )); then
        echo '主机部署未完成；已保留备份与现场，请排查后重新运行部署，不要自动执行 goose down。' >&2
    fi
    exit "$status"
}
trap cleanup EXIT

# 独占主机锁防止并发部署交错执行迁移或容器切换，进程退出由内核自动释放。
install -d -m 700 "$publish_root/publish" "$backup_dir"
install -d -m 755 "$prod_dir"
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
        printf '生产磁盘空间不足：可用 %s 字节，部署至少需要 %s 字节\n' "$available" "$required" >&2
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

# 先在临时目录校验新配置与更新后的 .env，确认无误再落盘到固定生产目录，避免坏配置覆盖线上文件。
unset RELEASE_TAG
grep -v '^RELEASE_TAG=' "$prod_dir/.env" > "$staging_dir/.env" || true
printf 'RELEASE_TAG=%s\n' "$revision" >> "$staging_dir/.env"
chmod 600 "$staging_dir/.env"
docker compose --project-name "$project" --env-file "$staging_dir/.env" -f "$staging_dir/compose.yaml" config --quiet

check_disk_space

install -m 644 "$staging_dir/compose.yaml" "$prod_dir/compose.yaml"
install -m 644 "$staging_dir/Caddyfile" "$prod_dir/Caddyfile"
mv "$staging_dir/.env" "$prod_dir/.env"

# 固定项目名与环境变量文件，复用既有 PostgreSQL 数据卷。
compose() {
    docker compose --project-name "$project" --env-file "$prod_dir/.env" -f "$prod_dir/compose.yaml" "$@"
}

# 先按层拉取目标镜像再动数据库与容器，确保镜像不可达或网络故障时线上零影响。
compose pull postgres redis api-1 api-2 admin gateway cloudflared
check_disk_space

# 利用 PostgreSQL MVCC 一致性快照在线热备，不停止正在服务流量的后端容器。
backup=$backup_dir/pre-${revision:0:12}-$(date -u +%Y%m%dT%H%M%SZ).dump
compose exec -T postgres pg_dump -U aether -d aether -Fc > "$backup.partial"
compose exec -T postgres pg_restore --list < "$backup.partial" >/dev/null
chmod 600 "$backup.partial"
mv "$backup.partial" "$backup"
printf '在线热备完成：%s\n' "$backup"

# 执行迁移前先核验镜像内尚未应用的迁移脚本，禁止包含任何 DROP 或 TRUNCATE，防止破坏性变更落库。
current_db_version=$(compose exec -T postgres psql -U aether -d aether -Atc 'SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied')
migrations_check_dir=$(mktemp -d "$staging_dir/migrations.XXXXXX")
compose run --rm --pull never --no-deps --entrypoint sh api-1 -c 'tar -C /app/db/migrations -cf - .' | tar -C "$migrations_check_dir" -xf -
python3 "$staging_dir/check-migrations.py" --min-version "$((current_db_version + 1))" "$migrations_check_dir"

# 先执行向后兼容的数据库迁移，再依次滚动替换 api-1 与 api-2，全程保证至少一个健康后端承接流量。
compose run --rm --pull never migrate
compose up -d --wait --pull never redis api-1
compose up -d --wait --pull never api-2
compose up -d --wait --pull never --remove-orphans api-1 api-2 admin gateway cloudflared
# 固定路径挂载 Caddyfile 时配置变更不会自动重建容器，主动热重载确保最新网关规则生效。
compose exec -T gateway caddy reload --config /etc/caddy/Caddyfile

# 核对所有核心容器健康状态、运行镜像的提交标签以及数据库最新迁移版本。
redis_container=$(compose ps -q redis)
[[ $(docker inspect "$redis_container" --format '{{.State.Health.Status}}') == healthy ]] || { echo 'redis 未处于健康状态' >&2; exit 1; }
for service in api-1 api-2 admin; do
    container=$(compose ps -q "$service")
    actual=$(docker inspect "$container" --format '{{index .Config.Labels "org.opencontainers.image.revision"}} {{.State.Health.Status}}')
    [[ $actual == "$revision healthy" ]] || { echo "$service 未运行目标提交的健康镜像（实际：$actual）" >&2; exit 1; }
done
database_version=$(compose exec -T postgres psql -U aether -d aether -Atc 'SELECT max(version_id) FROM goose_db_version WHERE is_applied')
latest_migration=$(compose exec -T api-1 sh -c 'ls /app/db/migrations/[0-9]*_*.sql | sort | tail -n 1')
latest_migration=$(basename "$latest_migration")
[[ $database_version -eq $((10#${latest_migration%%_*})) ]] || { echo "数据库版本（$database_version）与镜像迁移（$latest_migration）不一致" >&2; exit 1; }

# 全部验收通过后写入一条生产发布记录，供管理看板运行过程展示重新发布标记；使用 psql stdin 变量转义防提交标题含引号。
release_summary=''
if [[ -f $staging_dir/release-summary.txt ]]; then
    IFS= read -r release_summary < "$staging_dir/release-summary.txt" || true
fi
compose exec -T postgres psql -v ON_ERROR_STOP=1 -U aether -d aether \
    -v revision="$revision" \
    -v summary="$release_summary" <<'SQL'
INSERT INTO deployments (revision, summary)
VALUES (:'revision', :'summary');
SQL

# 全部验收通过后再自动保留最近 3 份数据库备份并清理未被容器引用的旧镜像，防止磁盘写满。
find "$backup_dir" -maxdepth 1 -type f -name 'pre-*.dump' -printf '%T@ %p\n' |
    sort -k1,1nr -k2,2 | tail -n +4 | cut -d ' ' -f2- |
    while IFS= read -r old_backup; do
        [[ -n $old_backup ]] || continue
        rm -- "$old_backup"
        printf '已清理旧备份：%s\n' "$old_backup"
    done
docker image prune -af

compose ps
printf '主机部署完成：提交 %s\n' "$revision"
