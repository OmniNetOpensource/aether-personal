#!/usr/bin/env bash
# 本脚本安装固定版本的桌面工具、办公文档处理工具链与 AIO，并把用户主目录指向未来挂载的工作区；供 Docker 与 FC 模板构建共用。
set -euo pipefail

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
    curl ca-certificates ripgrep tmux python3 python3-pil nodejs npm xvfb x11-utils dbus-x11 \
    libatspi2.0-0 at-spi2-core libgtk-3-0 libxdo3 xdotool xclip xfwm4 ffmpeg util-linux \
    fonts-noto-cjk fonts-noto-cjk-extra fonts-dejavu-core fonts-liberation poppler-utils \
    python3-websockets libxtst6 \
    qpdf pandoc jq zip unzip p7zip-full \
    libreoffice-core-nogui libreoffice-writer-nogui libreoffice-calc-nogui libreoffice-impress-nogui
rm -rf /var/lib/apt/lists/*

# 将 uv 与文档/数据处理 Python 工具链安装到 PATH 默认命中的 python3，避免被基础镜像 /usr/local/bin/python3 与系统 /usr/bin/python3 路径差异遮蔽。
DEFAULT_PY="$(command -v python3)"
PIP_BREAK_SYSTEM_PACKAGES=1 "$DEFAULT_PY" -m pip install --no-cache-dir uv
uv pip install --system --break-system-packages --no-cache --python "$DEFAULT_PY" \
    pymupdf pikepdf pypdf pdfplumber reportlab \
    python-docx openpyxl xlsxwriter python-pptx \
    'markitdown[pdf,docx,pptx,xlsx,xls]' \
    pandas numpy matplotlib pillow

# 安装无头 PDF 幻灯片渲染所需的 Playwright 驱动与本地 ECharts 静态包，复用系统已装 Chrome。
mkdir -p /opt/aether/node /opt/aether/skills/slides
PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm install --prefix /opt/aether/node --no-save playwright-core echarts

# 写入幻灯片制作规范、DOM 越界校验与矢量 PDF 导出脚本、缩略图拼图脚本。
cat <<'EOF' > /opt/aether/skills/slides/SKILL.md
# Slide Deck (Vector PDF) Skill

Use this workflow whenever creating a presentation, slide deck, pitch deck, or report deck delivered as PDF.

## Toolchain Paths
- Render & layout check: `node /opt/aether/skills/slides/render_slides.cjs <input.html> <output.pdf>`
- Thumbnail grid generator: `python3 /opt/aether/skills/slides/thumbnail.py <input.pdf> <preview_dir>`
- Local ECharts bundle (offline, vector SVG): `file:///opt/aether/node/node_modules/echarts/dist/echarts.min.js`

## 1. Plan Before Coding
1. Outline the narrative slide by slide so each slide communicates **one clear takeaway** with a concrete title (assertion/insight rather than vague topic labels).
2. Plan **layout diversity** across consecutive slides. Never repeat the same layout twice in a row. Alternate among:
   - Hero cover (dark or rich editorial surface, bold title, subtitle, metadata strip)
   - Asymmetric split (narrative left + big visual/chart/code right)
   - KPI / metric spotlight (2–4 high-contrast big numbers + brief context)
   - Comparison matrix / two-column contrast / structured table
   - Process timeline / architecture flow (inline SVG or clean numbered cards)
   - Data visualization slide (ECharts with `renderer: 'svg'`, `animation: false`)
   - Closing / takeaways / next steps slide
3. Keep information density disciplined: aim for 25–35% open whitespace, concise bullets (<= 15–20 words per item), and no walls of prose.

## 2. Visual System & Typography
Pick **one** cohesive palette suited to the topic (avoid generic purple-on-white gradients):
- Define CSS variables in `:root` for background, surface, border, primary text, muted text, and 1–2 accents.
- CJK & Latin font stack (preinstalled in sandbox):
  `font-family: "Noto Sans CJK SC", "Noto Sans SC", "Liberation Sans", "DejaVu Sans", sans-serif;`
  For editorial serif titles: `"Noto Serif CJK SC", "Noto Serif SC", Georgia, serif;`
  For code/metrics: `"DejaVu Sans Mono", monospace;`
- Minimum readable sizes on a `1280x720` canvas:
  - Cover title: `44–56px`
  - Slide title (`h1`/`h2`): `28–36px`
  - Card title: `18–22px`
  - Body text: `>= 16px` (preferred `17–19px`, line-height `1.45–1.55`)
  - Footnotes / badges / axis labels: `>= 12–13px`
- Use generous slide padding (`48px 56px`) and strong text-to-background contrast.

## 3. Mandatory HTML / CSS Print Rules
```css
@page {
  size: 1280px 720px;
  margin: 0;
}
* {
  box-sizing: border-box;
  -webkit-print-color-adjust: exact;
  print-color-adjust: exact;
}
html, body {
  margin: 0;
  padding: 0;
}
.slide {
  width: 1280px;
  height: 720px;
  position: relative;
  overflow: hidden;
  break-after: page;
  page-break-after: always;
}
.slide:last-child {
  break-after: auto;
  page-break-after: auto;
}
```
- Mark purely decorative background shapes (glow blobs, corner watermarks) with `data-decorative="true"` so overflow checks focus on real content.
- For ECharts, always initialize with `{ renderer: 'svg' }` and set `animation: false` so every chart prints as crisp vector graphics with no partial-animation frames.

## 4. Render, Overflow Check, and Visual QA Loop
1. Run `node /opt/aether/skills/slides/render_slides.cjs deck.html deck.pdf`.
   - This checks DOM bounding boxes (`scrollHeight > clientHeight`, clipped text, out-of-bounds elements, broken images) and verifies the exported PDF page count equals the `.slide` count.
   - If it reports any overflow or page-count mismatch, fix the HTML/CSS (shorten copy, adjust grid proportions, reduce card count) and re-run until it exits `0`.
2. Run `python3 /opt/aether/skills/slides/thumbnail.py deck.pdf ./preview`.
3. Inspect `./preview/thumbnails.png` (or `./preview/thumbnails-*.png`) using `read_image`.
   - For dense slides, charts, or any tile that looks tight, also inspect `./preview/slide-XX.png` directly with `read_image`.
   - Check: text truncation, awkward wrapping, low contrast, overlapping chart labels, unbalanced whitespace, or repetitive slide layouts.
4. Fix every visual flaw in `deck.html`, re-run `render_slides.cjs` and `thumbnail.py`, and re-verify with `read_image` before final delivery.

## 5. Delivery
- Call `sandbox_send_file` **only on the final `.pdf`** (e.g. `/mnt/workspace/slides/deck.pdf`).
- Keep HTML drafts, preview grids, and single-page PNGs inside `/mnt/workspace`; do not send intermediate files or thumbnails to chat unless the user asks for them.
EOF

cat <<'EOF' > /opt/aether/skills/slides/render_slides.cjs
#!/usr/bin/env node
// Render a self-contained .slide HTML deck to vector PDF via system Google Chrome, failing on content overflow or page-count mismatch.
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { execFileSync } = require('node:child_process');
const { chromium } = require('/opt/aether/node/node_modules/playwright-core');

function parseArgs(argv) {
  const args = argv.slice(2);
  if (args.length < 2 || args.includes('--help') || args.includes('-h')) {
    console.error('Usage: render_slides.cjs <input.html> <output.pdf> [--width 1280] [--height 720] [--allow-overflow]');
    process.exit(1);
  }
  let width = 1280;
  let height = 720;
  let allowOverflow = false;
  const positional = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--width') {
      width = Number(args[++i]);
    } else if (args[i] === '--height') {
      height = Number(args[++i]);
    } else if (args[i] === '--allow-overflow') {
      allowOverflow = true;
    } else {
      positional.push(args[i]);
    }
  }
  if (positional.length !== 2 || !Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) {
    console.error('Invalid arguments.');
    process.exit(1);
  }
  return { inputPath: path.resolve(positional[0]), outputPath: path.resolve(positional[1]), width, height, allowOverflow };
}

async function main() {
  const { inputPath, outputPath, width, height, allowOverflow } = parseArgs(process.argv);
  if (!fs.existsSync(inputPath)) {
    console.error(`Input HTML not found: ${inputPath}`);
    process.exit(1);
  }
  fs.mkdirSync(path.dirname(outputPath), { recursive: true });

  const browser = await chromium.launch({
    executablePath: '/usr/bin/google-chrome',
    headless: true,
    args: ['--no-sandbox', '--disable-dev-shm-usage'],
  });

  try {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
    const runtimeErrors = [];
    page.on('pageerror', (err) => runtimeErrors.push(`pageerror: ${err.message}`));
    page.on('console', (msg) => {
      if (msg.type() === 'error') runtimeErrors.push(`console.error: ${msg.text()}`);
    });

    await page.goto(pathToFileURL(inputPath).href, { waitUntil: 'networkidle' });
    await page.evaluate(async () => {
      if (document.fonts && document.fonts.ready) await document.fonts.ready;
      await new Promise((resolve) => setTimeout(resolve, 250));
    });

    const inspection = await page.evaluate(({ expectedWidth, expectedHeight }) => {
      const slides = Array.from(document.querySelectorAll('.slide'));
      const issues = [];
      if (slides.length === 0) {
        issues.push('No .slide elements found. Wrap each slide in <section class="slide">.');
        return { slideCount: 0, issues };
      }

      const describe = (el) => {
        const tag = el.tagName.toLowerCase();
        const cls = typeof el.className === 'string' && el.className.trim() ? '.' + el.className.trim().split(/\s+/).slice(0, 2).join('.') : '';
        const text = (el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 60);
        return text ? `${tag}${cls} ("${text}")` : `${tag}${cls}`;
      };

      const hasDirectText = (el) =>
        Array.from(el.childNodes).some((node) => node.nodeType === Node.TEXT_NODE && node.textContent.trim().length > 0);

      slides.forEach((slide, idx) => {
        const slideNum = idx + 1;
        const slideRect = slide.getBoundingClientRect();
        if (Math.abs(slideRect.width - expectedWidth) > 2 || Math.abs(slideRect.height - expectedHeight) > 2) {
          issues.push(`Slide ${slideNum}: size ${Math.round(slideRect.width)}x${Math.round(slideRect.height)} != ${expectedWidth}x${expectedHeight}`);
        }
        if (slide.scrollHeight > slide.clientHeight + 2) {
          issues.push(`Slide ${slideNum}: vertical overflow on .slide (scrollHeight=${slide.scrollHeight} > clientHeight=${slide.clientHeight})`);
        }
        if (slide.scrollWidth > slide.clientWidth + 2) {
          issues.push(`Slide ${slideNum}: horizontal overflow on .slide (scrollWidth=${slide.scrollWidth} > clientWidth=${slide.clientWidth})`);
        }

        const imgs = Array.from(slide.querySelectorAll('img'));
        for (const img of imgs) {
          if (!img.complete || img.naturalWidth === 0) {
            issues.push(`Slide ${slideNum}: broken image (${img.getAttribute('src') || 'no src'})`);
          }
        }

        const nodes = Array.from(slide.querySelectorAll('*'));
        for (const el of nodes) {
          if (el.closest('[data-decorative="true"]') || el.closest('svg')) continue;
          const style = window.getComputedStyle(el);
          if (style.display === 'none' || style.visibility === 'hidden') continue;
          const rect = el.getBoundingClientRect();
          if (rect.width === 0 && rect.height === 0) continue;

          const clips = style.overflowY === 'hidden' || style.overflowY === 'auto' || style.overflowY === 'scroll' ||
                        style.overflowX === 'hidden' || style.overflowX === 'auto' || style.overflowX === 'scroll';
          if (clips && el.clientHeight > 0 && el.scrollHeight > el.clientHeight + 3) {
            issues.push(`Slide ${slideNum}: vertical content clipped inside ${describe(el)} (scrollHeight=${el.scrollHeight} > clientHeight=${el.clientHeight})`);
          }
          if (clips && el.clientWidth > 0 && el.scrollWidth > el.clientWidth + 3) {
            issues.push(`Slide ${slideNum}: horizontal content clipped inside ${describe(el)} (scrollWidth=${el.scrollWidth} > clientWidth=${el.clientWidth})`);
          }
          if (hasDirectText(el)) {
            if (rect.bottom > slideRect.bottom + 2 || rect.top < slideRect.top - 2 || rect.right > slideRect.right + 2 || rect.left < slideRect.left - 2) {
              issues.push(`Slide ${slideNum}: text outside slide bounds at ${describe(el)}`);
            }
          }
        }
      });

      return { slideCount: slides.length, issues };
    }, { expectedWidth: width, expectedHeight: height });

    const allIssues = [...runtimeErrors, ...inspection.issues];
    if (allIssues.length > 0) {
      console.error('Layout/render issues detected:');
      for (const issue of allIssues.slice(0, 30)) {
        console.error(`  - ${issue}`);
      }
      if (allIssues.length > 30) {
        console.error(`  ... and ${allIssues.length - 30} more issues`);
      }
      if (!allowOverflow) {
        process.exit(2);
      }
    }

    await page.pdf({
      path: outputPath,
      width: `${width}px`,
      height: `${height}px`,
      printBackground: true,
      preferCSSPageSize: true,
      margin: { top: '0px', right: '0px', bottom: '0px', left: '0px' },
    });

    const infoOut = execFileSync('pdfinfo', [outputPath], { encoding: 'utf8' });
    const match = infoOut.match(/^Pages:\s+(\d+)/m);
    const pdfPages = match ? Number(match[1]) : 0;
    if (pdfPages !== inspection.slideCount) {
      console.error(`PDF page count mismatch: expected ${inspection.slideCount} slides, got ${pdfPages} PDF pages (check @page size or trailing page break).`);
      process.exit(3);
    }

    console.log(JSON.stringify({ ok: true, slides: inspection.slideCount, pdfPages, output: outputPath }));
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
EOF

cat <<'EOF' > /opt/aether/skills/slides/thumbnail.py
#!/usr/bin/env python3
"""Render PDF pages with pdftoppm and assemble labeled contact-sheet grids for visual inspection."""
import argparse
import glob
import math
import os
import re
import subprocess
import sys
from PIL import Image, ImageDraw, ImageFont


def natural_key(path):
    return [int(part) if part.isdigit() else part for part in re.split(r'(\d+)', os.path.basename(path))]


def build_grid(tile_paths, start_number, cols, tile_width, out_path):
    first = Image.open(tile_paths[0])
    tile_height = round(tile_width * first.height / first.width)
    first.close()

    padding = 20
    gap = 16
    rows = math.ceil(len(tile_paths) / cols)
    canvas_w = padding * 2 + cols * tile_width + (cols - 1) * gap
    canvas_h = padding * 2 + rows * tile_height + (rows - 1) * gap
    canvas = Image.new('RGB', (canvas_w, canvas_h), (229, 231, 235))
    draw = ImageDraw.Draw(canvas)
    font = ImageFont.load_default()

    for idx, tile_path in enumerate(tile_paths):
        row = idx // cols
        col = idx % cols
        x = padding + col * (tile_width + gap)
        y = padding + row * (tile_height + gap)
        with Image.open(tile_path) as raw:
            resized = raw.convert('RGB').resize((tile_width, tile_height), Image.Resampling.LANCZOS)
        canvas.paste(resized, (x, y))
        draw.rectangle([x - 1, y - 1, x + tile_width, y + tile_height], outline=(148, 163, 184), width=2)

        label = f"#{start_number + idx}"
        badge_w = 18 + len(label) * 7
        draw.rectangle([x + 8, y + 8, x + 8 + badge_w, y + 30], fill=(15, 23, 42))
        draw.text((x + 15, y + 13), label, fill=(255, 255, 255), font=font)

    canvas.save(out_path, format='PNG', optimize=True)
    # Keep each grid under 3.8 MiB so read_image stays lightweight and fast to inspect.
    if os.path.getsize(out_path) > 3_800_000:
        jpg_path = os.path.splitext(out_path)[0] + '.jpg'
        canvas.save(jpg_path, format='JPEG', quality=88, optimize=True)
        os.remove(out_path)
        return jpg_path
    return out_path


def main():
    parser = argparse.ArgumentParser(description='Render PDF slides into PNGs and thumbnail grids.')
    parser.add_argument('input_pdf')
    parser.add_argument('output_dir')
    parser.add_argument('--cols', type=int, default=3)
    parser.add_argument('--dpi', type=int, default=150)
    parser.add_argument('--max-per-grid', type=int, default=12)
    args = parser.parse_args()

    os.makedirs(args.output_dir, exist_ok=True)
    for old in glob.glob(os.path.join(args.output_dir, 'slide-*.png')) + glob.glob(os.path.join(args.output_dir, 'thumbnails*')):
        os.remove(old)

    prefix = os.path.join(args.output_dir, 'slide')
    subprocess.run(['pdftoppm', '-png', '-r', str(args.dpi), args.input_pdf, prefix], check=True)

    slides = sorted(glob.glob(os.path.join(args.output_dir, 'slide-*.png')), key=natural_key)
    if not slides:
        print('No slide PNGs produced.', file=sys.stderr)
        sys.exit(1)

    grids = []
    chunks = [slides[i:i + args.max_per_grid] for i in range(0, len(slides), args.max_per_grid)]
    for chunk_idx, chunk in enumerate(chunks, start=1):
        name = 'thumbnails.png' if len(chunks) == 1 else f'thumbnails-{chunk_idx}.png'
        out_path = os.path.join(args.output_dir, name)
        saved = build_grid(chunk, (chunk_idx - 1) * args.max_per_grid + 1, args.cols, 600, out_path)
        grids.append(saved)

    for grid in grids:
        print(f"GRID {grid} ({os.path.getsize(grid)} bytes)")
    for slide in slides:
        print(f"SLIDE {slide} ({os.path.getsize(slide)} bytes)")


if __name__ == '__main__':
    main()
EOF

chmod -R a+rX /opt/aether/node /opt/aether/skills
chmod 755 /opt/aether/skills/slides/render_slides.cjs /opt/aether/skills/slides/thumbnail.py

# 写入 30 FPS H.264 桌面流与键鼠/中文输入服务端脚本，确保 Docker 与 FC 模板快照构建共用同一份实现。
cat <<'EOF' > /opt/aether/desktop_stream.py
#!/usr/bin/python3
# 本脚本在沙箱内按需采集 X11 画面并编码为 30 FPS H.264 经 WebSocket 推送，同时通过 XTest 与 libxdo 注入键鼠、中文输入与剪贴板；握手强制校验 AIO_API_KEY。

import asyncio
import ctypes
import hmac
import http
import json
import os
import signal
import struct
import sys
import time
import websockets

DISPLAY_NAME = os.environ.get("DISPLAY", ":1")
LISTEN_HOST = os.environ.get("AETHER_DESKTOP_HOST", "0.0.0.0")
LISTEN_PORT = int(os.environ.get("AETHER_DESKTOP_PORT", "18092"))
STREAM_API_KEY = os.environ.get("AIO_API_KEY", "").strip()
SCREEN_WIDTH = 1024
SCREEN_HEIGHT = 768
FRAME_RATE = 30

FLAG_KEYFRAME = 0x01
# 单观众队列容纳 2 秒帧缓冲，避免单次 stdout 读入多帧时同步入队误触发丢帧；新关键帧到来且积压超 8 帧时再清空旧帧直达最新画面。
CLIENT_QUEUE_SIZE = 60
KEYFRAME_FLUSH_DEPTH = 8
MAX_CLIPBOARD_BYTES = 64 * 1024
MAX_TEXT_BYTES = 4096
CLIPBOARD_POLL_SECONDS = 0.8


# X11Input 常驻持有 X11 Display 与 libxdo 句柄，避免每次鼠标移动或按键 fork 子进程。
class X11Input:
    def __init__(self, display_name: str):
        self.x11 = ctypes.CDLL("libX11.so.6")
        self.xtst = ctypes.CDLL("libXtst.so.6")
        self.xdo = ctypes.CDLL("libxdo.so.3")

        self.x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
        self.x11.XOpenDisplay.restype = ctypes.c_void_p
        self.x11.XCloseDisplay.argtypes = [ctypes.c_void_p]
        self.x11.XFlush.argtypes = [ctypes.c_void_p]
        self.x11.XKeysymToKeycode.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        self.x11.XKeysymToKeycode.restype = ctypes.c_ubyte

        self.xtst.XTestFakeMotionEvent.argtypes = [
            ctypes.c_void_p,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_ulong,
        ]
        self.xtst.XTestFakeButtonEvent.argtypes = [
            ctypes.c_void_p,
            ctypes.c_uint,
            ctypes.c_int,
            ctypes.c_ulong,
        ]
        self.xtst.XTestFakeKeyEvent.argtypes = [
            ctypes.c_void_p,
            ctypes.c_uint,
            ctypes.c_int,
            ctypes.c_ulong,
        ]

        self.xdo.xdo_new.argtypes = [ctypes.c_char_p]
        self.xdo.xdo_new.restype = ctypes.c_void_p
        self.xdo.xdo_free.argtypes = [ctypes.c_void_p]
        self.xdo.xdo_enter_text_window.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_char_p,
            ctypes.c_uint,
        ]
        self.xdo.xdo_enter_text_window.restype = ctypes.c_int

        raw = display_name.encode("utf-8")
        self.display = self.x11.XOpenDisplay(raw)
        if not self.display:
            raise RuntimeError(f"failed to open X11 display {display_name}")
        self.xdo_ctx = self.xdo.xdo_new(raw)
        if not self.xdo_ctx:
            self.x11.XCloseDisplay(self.display)
            raise RuntimeError(f"failed to initialize libxdo on {display_name}")

    def move_mouse(self, x: int, y: int) -> None:
        self.xtst.XTestFakeMotionEvent(self.display, -1, x, y, 0)
        self.x11.XFlush(self.display)

    def mouse_button(self, button: int, down: bool) -> None:
        self.xtst.XTestFakeButtonEvent(self.display, button, 1 if down else 0, 0)
        self.x11.XFlush(self.display)

    def key_event(self, keysym: int, down: bool) -> int:
        keycode = int(self.x11.XKeysymToKeycode(self.display, keysym))
        if keycode == 0:
            return 0
        self.xtst.XTestFakeKeyEvent(self.display, keycode, 1 if down else 0, 0)
        self.x11.XFlush(self.display)
        return keycode

    def release_keycode(self, keycode: int) -> None:
        self.xtst.XTestFakeKeyEvent(self.display, keycode, 0, 0)
        self.x11.XFlush(self.display)

    def enter_text(self, text: str) -> None:
        # CURRENTWINDOW(0) 向当前聚焦窗口发送 Unicode 文本，兼容浏览器与终端且不污染剪贴板。
        self.xdo.xdo_enter_text_window(self.xdo_ctx, 0, text.encode("utf-8"), 8000)

    def close(self) -> None:
        if self.xdo_ctx:
            self.xdo.xdo_free(self.xdo_ctx)
            self.xdo_ctx = None
        if self.display:
            self.x11.XCloseDisplay(self.display)
            self.display = None


# find_start_code 在字节流中定位下一个 Annex-B 起始码（00 00 01 或 00 00 00 01）。
def find_start_code(buf: bytearray, start: int) -> tuple[int, int]:
    pos = start
    limit = len(buf) - 3
    while pos <= limit:
        idx = buf.find(b"\x00\x00", pos)
        if idx == -1 or idx > limit:
            return -1, 0
        if buf[idx + 2] == 1:
            return idx, 3
        if idx + 3 < len(buf) and buf[idx + 2] == 0 and buf[idx + 3] == 1:
            return idx, 4
        pos = idx + 1
    return -1, 0


# H264AccessUnitParser 将 ffmpeg 输出的 Annex-B 字节流按 AUD 边界组装为完整单帧，确保每个关键帧附带 SPS 与 PPS。
class H264AccessUnitParser:
    def __init__(self):
        self._buf = bytearray()
        self._sps = b""
        self._pps = b""
        self._current_nals: list[bytes] = []
        self._current_is_key = False
        self._current_has_vcl = False

    def feed(self, chunk: bytes) -> list[tuple[bool, bytes]]:
        self._buf.extend(chunk)
        frames: list[tuple[bool, bytes]] = []

        first_pos, first_len = find_start_code(self._buf, 0)
        if first_pos == -1:
            if len(self._buf) > 4:
                del self._buf[:-4]
            return frames
        if first_pos > 0:
            del self._buf[:first_pos]

        pos = 0
        start_len = first_len
        while True:
            next_pos, next_len = find_start_code(self._buf, pos + start_len)
            if next_pos == -1:
                break
            nalu = bytes(self._buf[pos:next_pos])
            if len(nalu) > start_len:
                nal_type = nalu[start_len] & 0x1F
                self._push_nalu(nal_type, nalu, frames)
            pos = next_pos
            start_len = next_len

        if pos > 0:
            del self._buf[:pos]
        return frames

    def _push_nalu(self, nal_type: int, nalu: bytes, frames: list[tuple[bool, bytes]]) -> None:
        if nal_type == 9:  # AUD：标志着上一帧结束、下一帧开始
            self._flush(frames)
            return
        if nal_type == 7:
            self._sps = nalu
            return
        if nal_type == 8:
            self._pps = nalu
            return
        if nal_type == 6:  # 跳过 SEI，保持喂给 WebCodecs 的码流纯净
            return
        if nal_type == 5:
            self._current_is_key = True
            self._current_has_vcl = True
            self._current_nals.append(nalu)
            return
        if nal_type == 1:
            self._current_has_vcl = True
            self._current_nals.append(nalu)

    def _flush(self, frames: list[tuple[bool, bytes]]) -> None:
        if not self._current_has_vcl:
            self._current_nals.clear()
            self._current_is_key = False
            return
        parts: list[bytes] = []
        if self._current_is_key:
            if not self._sps or not self._pps:
                self._current_nals.clear()
                self._current_is_key = False
                self._current_has_vcl = False
                return
            parts.append(self._sps)
            parts.append(self._pps)
        parts.extend(self._current_nals)
        frames.append((self._current_is_key, b"".join(parts)))
        self._current_nals.clear()
        self._current_is_key = False
        self._current_has_vcl = False


# ClientSlot 隔离每个观众的发送队列与关键帧等待状态，单个慢客户端不会阻塞编码管道或其他观众。
class ClientSlot:
    def __init__(self, websocket):
        self.websocket = websocket
        self.video_queue: asyncio.Queue[bytes] = asyncio.Queue(maxsize=CLIENT_QUEUE_SIZE)
        self.text_queue: asyncio.Queue[str] = asyncio.Queue(maxsize=8)
        self.need_keyframe = True
        self.pressed_keys: set[int] = set()
        self.pressed_buttons: set[int] = set()

    def enqueue_video(self, is_key: bool, packet: bytes) -> None:
        if self.need_keyframe and not is_key:
            return
        if is_key and (self.video_queue.full() or self.video_queue.qsize() > KEYFRAME_FLUSH_DEPTH):
            while not self.video_queue.empty():
                try:
                    self.video_queue.get_nowait()
                except asyncio.QueueEmpty:
                    break
        elif self.video_queue.full():
            self.need_keyframe = True
            return
        try:
            self.video_queue.put_nowait(packet)
            if is_key:
                self.need_keyframe = False
        except asyncio.QueueFull:
            self.need_keyframe = True

    def enqueue_text(self, message: str) -> None:
        if self.text_queue.full():
            try:
                self.text_queue.get_nowait()
            except asyncio.QueueEmpty:
                pass
        try:
            self.text_queue.put_nowait(message)
        except asyncio.QueueFull:
            pass


# DesktopStreamServer 协调按需启停 ffmpeg、广播 H.264 帧、处理键鼠注入与剪贴板轮询。
class DesktopStreamServer:
    def __init__(self, x11_input: X11Input):
        self.x11_input = x11_input
        self.clients: set[ClientSlot] = set()
        self.encoder_proc: asyncio.subprocess.Process | None = None
        self.encoder_task: asyncio.Task | None = None
        self.clipboard_task: asyncio.Task | None = None
        self.last_clipboard = ""
        self.text_lock = asyncio.Lock()
        self.fatal_error: BaseException | None = None
        self.stop_event = asyncio.Event()

    async def start_encoder_if_needed(self) -> None:
        if self.encoder_task and not self.encoder_task.done():
            return
        self.encoder_task = asyncio.create_task(self._run_encoder())
        if not self.clipboard_task or self.clipboard_task.done():
            self.clipboard_task = asyncio.create_task(self._poll_clipboard())

    async def stop_encoder_if_idle(self) -> None:
        if self.clients:
            return
        if self.encoder_task and not self.encoder_task.done():
            self.encoder_task.cancel()
            try:
                await self.encoder_task
            except asyncio.CancelledError:
                pass
        self.encoder_task = None
        if self.clipboard_task and not self.clipboard_task.done():
            self.clipboard_task.cancel()
            try:
                await self.clipboard_task
            except asyncio.CancelledError:
                pass
        self.clipboard_task = None

    async def _run_encoder(self) -> None:
        cmd = [
            "ffmpeg",
            "-loglevel",
            "error",
            "-fflags",
            "nobuffer",
            "-f",
            "x11grab",
            "-draw_mouse",
            "1",
            "-framerate",
            str(FRAME_RATE),
            "-video_size",
            f"{SCREEN_WIDTH}x{SCREEN_HEIGHT}",
            "-i",
            DISPLAY_NAME,
            "-an",
            "-c:v",
            "libx264",
            "-preset",
            "ultrafast",
            "-tune",
            "zerolatency",
            "-pix_fmt",
            "yuv420p",
            "-profile:v",
            "baseline",
            "-bf",
            "0",
            "-g",
            "30",
            "-keyint_min",
            "15",
            "-x264-params",
            "repeat-headers=1:aud=1",
            "-b:v",
            "2000k",
            "-maxrate",
            "3000k",
            "-bufsize",
            "1000k",
            "-flush_packets",
            "1",
            "-f",
            "h264",
            "pipe:1",
        ]
        proc = await asyncio.create_subprocess_exec(
            *cmd,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            env={**os.environ, "DISPLAY": DISPLAY_NAME},
        )
        self.encoder_proc = proc
        parser = H264AccessUnitParser()
        start_ns = time.monotonic_ns()
        last_timestamp_us = 0
        try:
            assert proc.stdout is not None
            while True:
                chunk = await proc.stdout.read(65536)
                if not chunk:
                    break
                for is_key, payload in parser.feed(chunk):
                    flags = FLAG_KEYFRAME if is_key else 0
                    now_us = (time.monotonic_ns() - start_ns) // 1000
                    timestamp_us = now_us if now_us > last_timestamp_us else last_timestamp_us + 1
                    last_timestamp_us = timestamp_us
                    packet = struct.pack(">BQ", flags, timestamp_us) + payload
                    for client in list(self.clients):
                        client.enqueue_video(is_key, packet)
            stderr_bytes = await proc.stderr.read() if proc.stderr else b""
            rc = await proc.wait()
            # 仍有观众时 ffmpeg 意外退出属于运行故障，通知主循环退出以触发 start.sh 整组重启。
            if self.clients:
                detail = stderr_bytes.decode("utf-8", errors="replace").strip()
                self.fatal_error = RuntimeError(f"ffmpeg exited with code {rc}: {detail}")
                self.stop_event.set()
        except asyncio.CancelledError:
            if proc.returncode is None:
                proc.terminate()
                try:
                    await asyncio.wait_for(proc.wait(), timeout=3)
                except asyncio.TimeoutError:
                    proc.kill()
                    await proc.wait()
            raise
        finally:
            if self.encoder_proc is proc:
                self.encoder_proc = None

    async def _poll_clipboard(self) -> None:
        while self.clients:
            await asyncio.sleep(CLIPBOARD_POLL_SECONDS)
            if not self.clients:
                return
            proc = await asyncio.create_subprocess_exec(
                "xclip",
                "-o",
                "-selection",
                "clipboard",
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.DEVNULL,
                env={**os.environ, "DISPLAY": DISPLAY_NAME},
            )
            stdout, _ = await proc.communicate()
            if proc.returncode != 0 or not stdout or len(stdout) > MAX_CLIPBOARD_BYTES:
                continue
            try:
                text = stdout.decode("utf-8")
            except UnicodeDecodeError:
                continue
            if text == self.last_clipboard:
                continue
            self.last_clipboard = text
            payload = json.dumps({"type": "clipboard", "text": text}, ensure_ascii=False)
            for client in list(self.clients):
                client.enqueue_text(payload)

    async def _set_clipboard(self, text: str) -> None:
        raw = text.encode("utf-8")
        if len(raw) > MAX_CLIPBOARD_BYTES:
            return
        self.last_clipboard = text
        proc = await asyncio.create_subprocess_exec(
            "xclip",
            "-i",
            "-selection",
            "clipboard",
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
            env={**os.environ, "DISPLAY": DISPLAY_NAME},
        )
        await proc.communicate(raw)

    def _release_slot_inputs(self, slot: ClientSlot) -> None:
        for button in list(slot.pressed_buttons):
            self.x11_input.mouse_button(button, False)
        slot.pressed_buttons.clear()
        for keycode in list(slot.pressed_keys):
            self.x11_input.release_keycode(keycode)
        slot.pressed_keys.clear()

    async def _handle_control(self, slot: ClientSlot, raw: str) -> None:
        event = json.loads(raw)
        kind = event.get("type")
        if kind == "mouse_move":
            x = max(0, min(SCREEN_WIDTH - 1, int(event["x"])))
            y = max(0, min(SCREEN_HEIGHT - 1, int(event["y"])))
            self.x11_input.move_mouse(x, y)
            return
        if kind == "mouse_button":
            x = max(0, min(SCREEN_WIDTH - 1, int(event["x"])))
            y = max(0, min(SCREEN_HEIGHT - 1, int(event["y"])))
            button = int(event["button"])
            down = bool(event["down"])
            if button < 1 or button > 5:
                return
            self.x11_input.move_mouse(x, y)
            self.x11_input.mouse_button(button, down)
            if down:
                slot.pressed_buttons.add(button)
            else:
                slot.pressed_buttons.discard(button)
            return
        if kind == "mouse_wheel":
            x = max(0, min(SCREEN_WIDTH - 1, int(event["x"])))
            y = max(0, min(SCREEN_HEIGHT - 1, int(event["y"])))
            dx = max(-10, min(10, int(event.get("dx", 0))))
            dy = max(-10, min(10, int(event.get("dy", 0))))
            self.x11_input.move_mouse(x, y)
            if dy != 0:
                btn = 5 if dy > 0 else 4
                for _ in range(abs(dy)):
                    self.x11_input.mouse_button(btn, True)
                    self.x11_input.mouse_button(btn, False)
            if dx != 0:
                btn = 7 if dx > 0 else 6
                for _ in range(abs(dx)):
                    self.x11_input.mouse_button(btn, True)
                    self.x11_input.mouse_button(btn, False)
            return
        if kind == "key":
            keysym = int(event["keysym"])
            down = bool(event["down"])
            if keysym <= 0 or keysym > 0x1FFFFFFF:
                return
            keycode = self.x11_input.key_event(keysym, down)
            if keycode:
                if down:
                    slot.pressed_keys.add(keycode)
                else:
                    slot.pressed_keys.discard(keycode)
            return
        if kind == "text":
            text = str(event.get("text", ""))
            if not text or len(text.encode("utf-8")) > MAX_TEXT_BYTES:
                return
            async with self.text_lock:
                await asyncio.to_thread(self.x11_input.enter_text, text)
            return
        if kind == "clipboard":
            text = str(event.get("text", ""))
            await self._set_clipboard(text)
            return
        if kind == "release_all":
            self._release_slot_inputs(slot)

    async def handle_client(self, websocket, *_args) -> None:
        slot = ClientSlot(websocket)
        self.clients.add(slot)
        await self.start_encoder_if_needed()
        send_lock = asyncio.Lock()

        async def write_video() -> None:
            while True:
                packet = await slot.video_queue.get()
                async with send_lock:
                    await websocket.send(packet)

        async def write_text() -> None:
            while True:
                message = await slot.text_queue.get()
                async with send_lock:
                    await websocket.send(message)

        async def read_control() -> None:
            async for message in websocket:
                if isinstance(message, str):
                    await self._handle_control(slot, message)

        tasks = [
            asyncio.create_task(write_video()),
            asyncio.create_task(write_text()),
            asyncio.create_task(read_control()),
        ]
        try:
            done, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
            await asyncio.gather(*pending, return_exceptions=True)
            for task in done:
                exc = task.exception()
                if exc and not isinstance(exc, (websockets.exceptions.ConnectionClosed, asyncio.CancelledError)):
                    raise exc
        finally:
            self._release_slot_inputs(slot)
            self.clients.discard(slot)
            await self.stop_encoder_if_idle()


async def verify_handshake_auth(arg1, arg2):
    """校验后端代理携带的每实例随机 AIO_API_KEY，兼容 websockets 10~15 的握手签名，防止同网段未授权访问。"""
    headers = getattr(arg2, "headers", arg2)
    provided = (headers.get("Authorization") or "") if hasattr(headers, "get") else ""
    if hmac.compare_digest(provided, "Bearer " + STREAM_API_KEY):
        return None
    if hasattr(arg1, "respond"):
        return arg1.respond(http.HTTPStatus.UNAUTHORIZED, "unauthorized\n")
    return (http.HTTPStatus.UNAUTHORIZED, [("Content-Type", "text/plain")], b"unauthorized\n")


async def main() -> None:
    if not STREAM_API_KEY:
        raise RuntimeError("AIO_API_KEY is required")

    x11_input = X11Input(DISPLAY_NAME)
    server = DesktopStreamServer(x11_input)

    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        loop.add_signal_handler(sig, server.stop_event.set)

    try:
        async with websockets.serve(
            server.handle_client,
            LISTEN_HOST,
            LISTEN_PORT,
            process_request=verify_handshake_auth,
            max_size=128 * 1024,
            ping_interval=15,
            ping_timeout=15,
        ):
            await server.stop_event.wait()
    finally:
        for client in list(server.clients):
            await client.websocket.close()
        await server.stop_encoder_if_idle()
        x11_input.close()

    if server.fatal_error is not None:
        raise server.fatal_error


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except Exception as exc:
        print(f"desktop_stream fatal: {exc}", file=sys.stderr)
        sys.exit(1)
EOF

# 固定下载地址与摘要，使快照和自有镜像使用相同的守护进程。
curl --fail --show-error --location https://aio-static.tos-cn-beijing.volces.com/v0.9.2/linux-x86_64/aiod -o /usr/local/bin/aiod
curl --fail --show-error --location https://aio-static.tos-cn-beijing.volces.com/v0.9.2/linux-x86_64/computer-use -o /usr/local/bin/computer-use
echo '1f52cb04e3e6e9df42e0937db060b390c3220af49a14e17bee8696ab9f11faae  /usr/local/bin/aiod' | sha256sum -c -
echo '7b8458e9e89ec6206eea36505efe55b8630e711adcff75afeca033029439405e  /usr/local/bin/computer-use' | sha256sum -c -
chmod 755 /usr/local/bin/aiod /usr/local/bin/computer-use /opt/aether/start.sh /opt/aether/desktop_stream.py

# 构建期校验 30 FPS H.264 桌面流所需的编码器、采集器与 X11 输入动态库，以及预置文档/数据工具链，避免坏模板进入生产。
# 不用 grep -q，避免 set -o pipefail 下提前关闭管道触发 ffmpeg SIGPIPE (141)。
ffmpeg -hide_banner -encoders | grep -w libx264 >/dev/null
ffmpeg -hide_banner -devices | grep -w x11grab >/dev/null
/usr/bin/python3 -c 'import ctypes, websockets; ctypes.CDLL("libX11.so.6"); ctypes.CDLL("libXtst.so.6"); ctypes.CDLL("libxdo.so.3")'
/usr/bin/python3 -m py_compile /opt/aether/desktop_stream.py
python3 -c 'import fitz, pikepdf, pypdf, pdfplumber, reportlab, docx, openpyxl, xlsxwriter, pptx, markitdown, pandas, numpy, matplotlib, PIL'
python3 /opt/aether/skills/slides/thumbnail.py --help >/dev/null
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
command -v google-chrome
install -d -o 1000 -g 1000 /mnt/workspace
mv /home/user /opt/aether-default-home
ln -s /mnt/workspace /home/user
usermod -d /mnt/workspace user
