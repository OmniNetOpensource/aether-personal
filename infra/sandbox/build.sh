#!/usr/bin/env bash
# 本脚本在沙箱镜像构建期安装固定版本系统依赖、正式版 Chrome、Python/Deno/Node 工具链、MI-GAN 模型、@fly-ai/flyai-cli、agent-browser 与 aiod，并把用户主目录软链至未来挂载的工作区。
set -euo pipefail

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
    curl ca-certificates ripgrep tmux python3 python3-pil nodejs npm xvfb x11-utils dbus-x11 \
    libatspi2.0-0 at-spi2-core libgtk-3-0 ffmpeg util-linux \
    fonts-noto-cjk fonts-noto-cjk-extra fonts-dejavu-core fonts-liberation poppler-utils \
    qpdf pandoc jq zip unzip p7zip-full \
    libreoffice-core-nogui libreoffice-writer-nogui libreoffice-calc-nogui libreoffice-impress-nogui
# 安装正式消费版 Chrome 替代基础镜像自带的 Chrome for Testing wrapper，避免自动化特征暴露与强制 --disable-gpu。
curl -fsSL https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb -o /tmp/google-chrome-stable.deb
rm -f /usr/bin/google-chrome
apt-get install -y --no-install-recommends /tmp/google-chrome-stable.deb
rm -f /tmp/google-chrome-stable.deb
rm -rf /var/lib/apt/lists/*

# 将 uv、文档/数据处理及视频下载 Python 工具链安装到 PATH 默认命中的 python3，避免被基础镜像 /usr/local/bin/python3 与系统 /usr/bin/python3 路径差异遮蔽。
DEFAULT_PY="$(command -v python3)"
PIP_BREAK_SYSTEM_PACKAGES=1 "$DEFAULT_PY" -m pip install --no-cache-dir uv
uv pip install --system --break-system-packages --no-cache --python "$DEFAULT_PY" \
    pymupdf pikepdf pypdf pdfplumber reportlab \
    python-docx openpyxl xlsxwriter python-pptx \
    'markitdown[pdf,docx,pptx,xlsx,xls]' \
    'yt-dlp[default]' \
    pandas numpy matplotlib pillow \
    opencv-python-headless av onnxruntime

# 安装单二进制 Deno 供 yt-dlp 默认 JS Challenge 解密（YouTube 提取必需），按当前架构拉取对应 Linux 发布包。
case "$(uname -m)" in
    x86_64|amd64) DENO_ARCH="x86_64-unknown-linux-gnu" ;;
    aarch64|arm64) DENO_ARCH="aarch64-unknown-linux-gnu" ;;
    *) echo "unsupported architecture for deno: $(uname -m)" >&2; exit 1 ;;
esac
curl -fsSL "https://github.com/denoland/deno/releases/latest/download/deno-${DENO_ARCH}.zip" -o /tmp/deno.zip
unzip -oq /tmp/deno.zip -d /usr/local/bin
chmod 755 /usr/local/bin/deno
rm -f /tmp/deno.zip

# 安装无头 PDF 幻灯片渲染所需的 Playwright 驱动、本地 ECharts 静态包，以及固定版本的飞猪官方出行 CLI（内置默认凭据与签名）。
mkdir -p /opt/aether/node /opt/aether/models
PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm install --prefix /opt/aether/node --no-save playwright-core echarts
npm install -g --no-audit --no-fund @fly-ai/flyai-cli@1.0.16

# 固定预置轻量 MI-GAN ONNX 修复模型 (26.8 MB) 并校验摘要，避免运行时现场安装 PyTorch 或下载大权重。
curl --fail --show-error --location https://huggingface.co/andraniksargsyan/migan/resolve/main/migan_pipeline_v2.onnx -o /opt/aether/models/migan_pipeline_v2.onnx
echo '6f1f3530a1a2324b19752018ce756088b07973cda8d7d890034ace5c8a48c40b  /opt/aether/models/migan_pipeline_v2.onnx' | sha256sum -c -
chmod -R a+rX /opt/aether/node /opt/aether/models

# 固定安装 Vercel agent-browser 静态 Rust 二进制与对应版本的 core 技能文档，零 Node 运行时依赖且免 glibc 版本耦合。
curl --fail --show-error --location https://github.com/vercel-labs/agent-browser/releases/download/v0.45.0/agent-browser-linux-musl-x64 -o /usr/local/bin/agent-browser
echo '2f546d64dcf5faca94b8b98effa78233ffe25de1d7b78c8392ac444e6e9858b3  /usr/local/bin/agent-browser' | sha256sum -c -
curl --fail --show-error --location https://registry.npmjs.org/agent-browser/-/agent-browser-0.45.0.tgz -o /tmp/agent-browser.tgz
echo '81dc341752891b7e47c0c58226a9ecfe563066c5e69fed1628f1e01bc9b789c1  /tmp/agent-browser.tgz' | sha256sum -c -
mkdir -p /opt/aether/agent-browser-skills
tar -xzf /tmp/agent-browser.tgz -C /opt/aether/agent-browser-skills --strip-components=2 package/skill-data/core
rm -f /tmp/agent-browser.tgz
chmod -R a+rX /opt/aether/agent-browser-skills

# 固定下载地址与摘要，使快照和自有镜像使用相同的 AIO 守护进程。
curl --fail --show-error --location https://aio-static.tos-cn-beijing.volces.com/v0.9.2/linux-x86_64/aiod -o /usr/local/bin/aiod
echo '1f52cb04e3e6e9df42e0937db060b390c3220af49a14e17bee8696ab9f11faae  /usr/local/bin/aiod' | sha256sum -c -
chmod 755 /usr/local/bin/aiod /usr/local/bin/agent-browser

# 构建期校验 agent-browser、视频编码器与预置文档/媒体工具链，避免坏模板进入生产。
# 不用 grep -q，避免 set -o pipefail 下提前关闭管道触发 ffmpeg SIGPIPE (141)。
/usr/local/bin/agent-browser --version >/dev/null
AGENT_BROWSER_SKILLS_DIR=/opt/aether/agent-browser-skills /usr/local/bin/agent-browser skills get core >/dev/null
flyai --help >/dev/null
ffmpeg -hide_banner -encoders | grep -w libx264 >/dev/null
python3 -c 'import fitz, pikepdf, pypdf, pdfplumber, reportlab, docx, openpyxl, xlsxwriter, pptx, markitdown, pandas, numpy, matplotlib, PIL, cv2, av, onnxruntime'
test -s /opt/aether/models/migan_pipeline_v2.onnx
soffice -env:UserInstallation=file:///tmp/lo-build-check --headless --version >/dev/null
rm -rf /tmp/lo-build-check
qpdf --version >/dev/null
pandoc --version >/dev/null
jq --version >/dev/null
uv --version >/dev/null
zip -v >/dev/null
unzip -v >/dev/null
7z --help >/dev/null

# 主目录和显式浏览器配置都落在挂载点；保留基础镜像的旧主目录供运维查看。
test "$(id -u user)" = 1000
test "$(id -g user)" = 1000
test -x /usr/bin/google-chrome-stable
/usr/bin/google-chrome-stable --version >/dev/null
install -d -o 1000 -g 1000 /mnt/workspace
mv /home/user /opt/aether-default-home
ln -s /mnt/workspace /home/user
usermod -d /mnt/workspace user
