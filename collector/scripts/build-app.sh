#!/usr/bin/env bash
# 本文件用于打包、签名并启停 AetherCollector.app，以及安装/卸载 macOS launchd 开机自启项。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
APP_NAME="AetherCollector.app"
APP_PATH="$ROOT_DIR/$APP_NAME"
BUNDLE_ID="fun.forkicks.aether.collector"
LAUNCHD_LABEL="fun.forkicks.aether.collector"
LAUNCHD_PLIST="$HOME/Library/LaunchAgents/$LAUNCHD_LABEL.plist"
CODESIGN_IDENTITY="${CODESIGN_IDENTITY:--}"

build_app() {
  mkdir -p "$APP_PATH/Contents/MacOS"
  cat > "$APP_PATH/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleExecutable</key>
  <string>collector</string>
  <key>CFBundleIdentifier</key>
  <string>$BUNDLE_ID</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>AetherCollector</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSBackgroundOnly</key>
  <true/>
</dict>
</plist>
EOF

  (cd "$ROOT_DIR" && go build -o "$APP_PATH/Contents/MacOS/collector" .)
  codesign --force --deep --sign "$CODESIGN_IDENTITY" "$APP_PATH"
  codesign --verify --verbose=1 "$APP_PATH"
  echo "已构建并签名: ${APP_PATH}（签名标识: ${CODESIGN_IDENTITY}）"
}

stop_app() {
  if [[ -f "$ROOT_DIR/collector.pid" ]]; then
    pid="$(cat "$ROOT_DIR/collector.pid")"
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid"
      sleep 1
      echo "已停止采集器 PID=$pid"
    fi
  fi
}

start_app() {
  if [[ ! -f "$ROOT_DIR/config.json" ]]; then
    echo "缺少 $ROOT_DIR/config.json，请先从 config.example.json 复制并填入 token。" >&2
    exit 1
  fi
  if [[ ! -d "$APP_PATH" ]]; then
    build_app
  fi
  stop_app
  open -a "$APP_PATH" --args \
    -config "$ROOT_DIR/config.json" \
    -state "$ROOT_DIR/state.json" \
    -log "$ROOT_DIR/events.log" \
    -pid "$ROOT_DIR/collector.pid"
  sleep 1
  tail -n 12 "$ROOT_DIR/events.log" 2>/dev/null || true
}

install_launchd() {
  if [[ ! -f "$ROOT_DIR/config.json" ]]; then
    echo "缺少 $ROOT_DIR/config.json，请先配置好再安装自启。" >&2
    exit 1
  fi
  if [[ ! -d "$APP_PATH" ]]; then
    build_app
  fi
  mkdir -p "$HOME/Library/LaunchAgents"
  cat > "$LAUNCHD_PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>$LAUNCHD_LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/bin/open</string>
    <string>-W</string>
    <string>-a</string>
    <string>$APP_PATH</string>
    <string>--args</string>
    <string>-config</string>
    <string>$ROOT_DIR/config.json</string>
    <string>-state</string>
    <string>$ROOT_DIR/state.json</string>
    <string>-log</string>
    <string>$ROOT_DIR/events.log</string>
    <string>-pid</string>
    <string>$ROOT_DIR/collector.pid</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
EOF
  launchctl bootout "gui/$(id -u)" "$LAUNCHD_PLIST" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$LAUNCHD_PLIST"
  echo "已安装并启动开机自启: $LAUNCHD_PLIST"
}

uninstall_launchd() {
  launchctl bootout "gui/$(id -u)" "$LAUNCHD_PLIST" 2>/dev/null || true
  rm -f "$LAUNCHD_PLIST"
  stop_app
  echo "已卸载开机自启: $LAUNCHD_PLIST"
}

case "${1:-}" in
  build) build_app ;;
  reveal) open -R "$APP_PATH" ;;
  start) start_app ;;
  stop) stop_app ;;
  logs) tail -n 40 "$ROOT_DIR/events.log" ;;
  install-launchd) install_launchd ;;
  uninstall-launchd) uninstall_launchd ;;
  *)
    echo "用法: $0 {build|reveal|start|stop|logs|install-launchd|uninstall-launchd}" >&2
    exit 1
    ;;
esac
