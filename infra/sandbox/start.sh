#!/usr/bin/env bash
# 本脚本在长期工作区挂载后启动持久化 Chrome 浏览器进程组（Xvfb + CDP）；浏览器排他锁阻止两个计算实例同时写同一个浏览器档案。
set -euo pipefail

cd /mnt/workspace
test "$(id -u)" = 1000
mountpoint -q /mnt/workspace

export AGENT_BROWSER_CONFIG=/opt/aether/agent-browser.json
export AGENT_BROWSER_SKILLS_DIR=/opt/aether/agent-browser-skills

# ready_browser 校验持久化 Chrome 的本地 CDP 调试端口已可响应，供 agent-browser 附着。
ready_browser() {
    curl --max-time 2 -fsS 'http://127.0.0.1:9222/json/version' >/dev/null
}

# serve_browser 持有工作区浏览器排他锁，在 Xvfb :1 上拉起全屏无框消费版 Chrome 并暴露 127.0.0.1:9222 CDP。
serve_browser() {
    exec 9>.aether-browser.lock
    if ! flock -n 9; then
        echo 'Workspace browser is already running or held by another instance.' >&2
        exit 1
    fi
    umask 077
    mkdir -p .config .local/share browser-profile/Default Downloads
    mkdir -p /tmp/aether-cache /tmp/aether-chrome-cache/disk-cache
    export DISPLAY=:1
    export XDG_CONFIG_HOME=/mnt/workspace/.config
    export XDG_CACHE_HOME=/tmp/aether-cache
    export XDG_DATA_HOME=/mnt/workspace/.local/share
    export npm_config_cache=/tmp/aether-cache/npm

    # 先登记清理，再逐个启动子进程，启动途中失败也释放已启动的服务与浏览器锁。
    pids=()
    trap 'if ((${#pids[@]})); then kill "${pids[@]}" 2>/dev/null || true; fi' EXIT
    eval "$(dbus-launch --sh-syntax)"
    pids+=("$DBUS_SESSION_BUS_PID")
    Xvfb :1 -ac -screen 0 1440x900x24 -nolisten tcp &
    xvfb_pid=$!
    pids+=("$xvfb_pid")
    for ((attempt=0; attempt<50; attempt++)); do
        if xdpyinfo -display :1 >/dev/null 2>&1; then break; fi
        sleep 0.1
    done
    xdpyinfo -display :1 >/dev/null

    # 锁确保旧实例已退出；清理残留主机锁并重置 Crashed 标记，避免启动后弹出恢复页面气泡。
    rm -f browser-profile/SingletonLock browser-profile/SingletonCookie browser-profile/SingletonSocket
    python3 - <<'PY'
import json, os

path = "browser-profile/Default/Preferences"
if os.path.isfile(path):
    with open(path, "r", encoding="utf-8") as f:
        data = json.load(f)
    profile = data.setdefault("profile", {})
    profile["exit_type"] = "Normal"
    profile["exited_cleanly"] = True
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, separators=(",", ":"))
    os.replace(tmp, path)
PY

    # 将 Chrome 纯缓存子目录重定向到临时盘，保留持久盘中的 Cookie、登录态与偏好配置，并在旧工作区首次启动时顺带回收历史缓存文件数。
    rm -rf browser-profile/Default/Cache
    chrome_cache_dirs=(
        "Default/Code Cache"
        "Default/GPUCache"
        "Default/DawnGraphiteCache"
        "Default/DawnWebGPUCache"
        "GrShaderCache"
        "GraphiteDawnCache"
        "ShaderCache"
        "Crashpad"
        "BrowserMetrics"
    )
    for rel in "${chrome_cache_dirs[@]}"; do
        key="${rel//\//__}"
        key="${key// /_}"
        target="/tmp/aether-chrome-cache/$key"
        dst="browser-profile/$rel"
        mkdir -p "$target"
        if [[ ! -L "$dst" || "$(readlink "$dst")" != "$target" ]]; then
            rm -rf "$dst"
            ln -s "$target" "$dst"
        fi
    done

    /usr/bin/google-chrome-stable --no-sandbox --disable-dev-shm-usage --no-first-run --no-default-browser-check \
        --hide-crash-restore-bubble --disable-blink-features=AutomationControlled --lang=zh-CN \
        --use-gl=angle --use-angle=swiftshader --enable-unsafe-swiftshader \
        --force-renderer-accessibility --password-store=basic --remote-debugging-address=127.0.0.1 \
        --remote-debugging-port=9222 --user-data-dir=/mnt/workspace/browser-profile \
        --disk-cache-dir=/tmp/aether-chrome-cache/disk-cache --disk-cache-size=268435456 \
        --window-position=0,0 --window-size=1440,900 about:blank &
    chrome_pid=$!
    pids+=("$chrome_pid")

    # Chrome 或 Xvfb 任一退出即收尾整个浏览器进程组并释放锁。
    wait -n "$chrome_pid" "$xvfb_pid"
}

# wait_ready 在墙钟上限内轮询服务就绪，超时退出前输出日志尾部以便后端留存诊断信息。
wait_ready() {
    local check_fn="$1"
    local timeout="$2"
    local log_file="$3"
    local label="$4"
    local deadline=$((SECONDS + timeout))
    while ((SECONDS < deadline)); do
        if "$check_fn" >/dev/null 2>&1; then return 0; fi
        sleep 0.5
    done
    echo "$label did not become ready within ${timeout}s." >&2
    if [[ -s "$log_file" ]]; then
        echo "--- tail $log_file ---" >&2
        tail -n 40 "$log_file" >&2
    fi
    return 1
}

case "${1:-}" in
    browser)
        if ready_browser >/dev/null 2>&1; then exit 0; fi
        nohup setsid "$0" --serve-browser </dev/null >/tmp/aether-browser.log 2>&1 &
        wait_ready ready_browser 35 /tmp/aether-browser.log Browser
        ;;
    --serve-browser)
        serve_browser
        ;;
    *)
        echo "Usage: $0 browser" >&2
        exit 2
        ;;
esac
