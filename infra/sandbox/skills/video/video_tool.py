#!/usr/bin/env python3
"""Video understanding CLI for the sandbox: fetch video/subtitles, extract compact MP3 audio segments, build timestamped overview contact sheets, and inspect narrowed windows with high FPS or crop."""

import argparse
import glob
import html
import json
import math
import os
import re
import subprocess
import sys
import urllib.parse
import urllib.request
from PIL import Image, ImageDraw, ImageFont

FONT_CANDIDATES = (
    "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf",
)
VTT_TIME_RE = re.compile(r"^(?:(\d+):)?(\d{2}):(\d{2})[.,](\d{3})\s*-->\s*(?:(\d+):)?(\d{2}):(\d{2})[.,](\d{3})")
TAG_RE = re.compile(r"<[^>]+>")
X_STATUS_RE = re.compile(r"https?://(?:(?:www|mobile)\.)?(?:x\.com|twitter\.com)/([^/\s]+)/status/(\d+)")
SHOWINFO_PTS_RE = re.compile(r"pts_time:([0-9.]+)")
MAX_GRID_BYTES = 3_600_000
MAX_INSPECT_FRAMES = 36


# parse_time 将秒数或 MM:SS / HH:MM:SS 字符串解析为浮点秒数。
def parse_time(value: str) -> float:
    text = str(value).strip()
    parts = text.split(":")
    if len(parts) == 1:
        return float(parts[0])
    if len(parts) == 2:
        return int(parts[0]) * 60 + float(parts[1])
    if len(parts) == 3:
        return int(parts[0]) * 3600 + int(parts[1]) * 60 + float(parts[2])
    raise ValueError(f"invalid timestamp: {value}")


# format_timestamp 将秒数格式化为 [MM:SS] 或带小数位 [MM:SS.d] 徽章文本。
def format_timestamp(seconds: float, tenths: bool = False) -> str:
    sec = max(0.0, float(seconds))
    hours = int(sec // 3600)
    minutes = int((sec % 3600) // 60)
    rem = sec % 60
    if tenths:
        if hours > 0:
            return f"{hours:02d}:{minutes:02d}:{rem:04.1f}"
        return f"{minutes:02d}:{rem:04.1f}"
    whole = int(round(sec))
    hours = whole // 3600
    minutes = (whole % 3600) // 60
    s = whole % 60
    if hours > 0:
        return f"{hours:02d}:{minutes:02d}:{s:02d}"
    return f"{minutes:02d}:{s:02d}"


# load_badge_font 加载清晰易读的无衬线粗体，用于缩略图左上角时间戳徽章。
def load_badge_font(size: int = 20):
    for candidate in FONT_CANDIDATES:
        if os.path.exists(candidate):
            try:
                return ImageFont.truetype(candidate, size=size)
            except OSError:
                pass
    return ImageFont.load_default()


# probe_media 调用 ffprobe 读取视频时长、宽高、帧率与是否存在音轨。
def probe_media(video_path: str) -> dict:
    cmd = [
        "ffprobe",
        "-v",
        "error",
        "-show_entries",
        "format=duration,size:stream=codec_type,width,height,r_frame_rate",
        "-of",
        "json",
        video_path,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, check=True)
    info = json.loads(proc.stdout)
    fmt = info.get("format", {})
    duration = float(fmt.get("duration") or 0.0)
    width = 0
    height = 0
    fps = 0.0
    has_audio = False
    for stream in info.get("streams", []):
        codec_type = stream.get("codec_type")
        if codec_type == "video" and width == 0:
            width = int(stream.get("width") or 0)
            height = int(stream.get("height") or 0)
            rate = stream.get("r_frame_rate", "")
            if "/" in rate:
                num, den = rate.split("/", 1)
                if float(den) > 0:
                    fps = round(float(num) / float(den), 3)
        elif codec_type == "audio":
            has_audio = True
    return {
        "duration_seconds": round(duration, 3),
        "width": width,
        "height": height,
        "fps": fps,
        "has_audio": has_audio,
        "bytes": os.path.getsize(video_path),
    }


# clean_vtt_to_transcript 清洗 WebVTT/SRT 字幕，去除标记和连续滚动重复行并统一成 [MM:SS] 文本。
def clean_vtt_to_transcript(vtt_path: str, out_path: str) -> tuple[int, str]:
    with open(vtt_path, "r", encoding="utf-8", errors="replace") as fh:
        raw_lines = fh.read().splitlines()

    entries = []
    cur_start = None
    cur_buf = []

    def flush():
        nonlocal cur_start, cur_buf
        if cur_start is None or not cur_buf:
            cur_start = None
            cur_buf = []
            return
        text = " ".join(cur_buf)
        text = html.unescape(TAG_RE.sub("", text))
        text = re.sub(r"\s+", " ", text).strip()
        if text:
            if entries:
                prev_ts, prev_text = entries[-1]
                # 合并 YouTube 自动字幕常见的滚动前缀重复行。
                if text == prev_text or text in prev_text:
                    cur_start = None
                    cur_buf = []
                    return
                if prev_text in text and cur_start - prev_ts <= 8.0:
                    entries[-1] = (prev_ts, text)
                    cur_start = None
                    cur_buf = []
                    return
            entries.append((cur_start, text))
        cur_start = None
        cur_buf = []

    for line in raw_lines:
        stripped = line.strip()
        m = VTT_TIME_RE.match(stripped)
        if m:
            flush()
            h = int(m.group(1) or 0)
            mi = int(m.group(2))
            s = int(m.group(3))
            ms = int(m.group(4))
            cur_start = h * 3600 + mi * 60 + s + ms / 1000.0
            continue
        if not stripped:
            flush()
            continue
        if cur_start is None:
            continue
        if stripped.isdigit() or stripped.startswith(("WEBVTT", "Kind:", "Language:", "NOTE")):
            continue
        cur_buf.append(stripped)
    flush()

    rendered = [f"[{format_timestamp(ts)}] {txt}" for ts, txt in entries]
    with open(out_path, "w", encoding="utf-8") as out:
        out.write("\n".join(rendered) + ("\n" if rendered else ""))
    preview = "\n".join(rendered[:12])
    return len(rendered), preview


# pick_best_subtitle 在抓取到的字幕文件中按中英优先级与人工字幕优先选出最合适的一份。
def pick_best_subtitle(out_dir: str) -> str | None:
    candidates = sorted(glob.glob(os.path.join(out_dir, "subs*.vtt")))
    if not candidates:
        return None
    lang_priority = (".zh-hans.", ".zh-cn.", ".zh.", ".zh-hant.", ".en.", ".en-us.", ".en-orig.")
    def rank(p: str):
        low = os.path.basename(p).lower()
        for idx, token in enumerate(lang_priority):
            if token in low:
                return (idx, len(low))
        return (len(lang_priority), len(low))
    return min(candidates, key=rank)


# fallback_vxtwitter_download 在 yt-dlp 无法抓 X/Twitter 视频时，通过公开 vxtwitter API 拉取最高清 MP4 直链。
def fallback_vxtwitter_download(url: str, out_dir: str) -> tuple[str, str]:
    match = X_STATUS_RE.search(url)
    if not match:
        raise RuntimeError("not an X/Twitter status URL")
    user, status_id = match.group(1), match.group(2)
    api_url = f"https://api.vxtwitter.com/{user}/status/{status_id}"
    req = urllib.request.Request(api_url, headers={"User-Agent": "aether-video-tool/1.0"})
    with urllib.request.urlopen(req, timeout=25) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    media = data.get("media_extended") or []
    videos = [m for m in media if m.get("type") in ("video", "gif") and m.get("url")]
    if not videos:
        raise RuntimeError("vxtwitter response contained no video media")
    video_url = videos[0]["url"]
    out_video = os.path.join(out_dir, "video.mp4")
    subprocess.run(["curl", "-fsSL", video_url, "-o", out_video], check=True)
    return out_video, (data.get("text") or "").strip()


# cmd_fetch 获取本地或网络视频的元数据、清洗后的平台字幕与适中画质原片。
def cmd_fetch(args):
    out_dir = os.path.abspath(args.out)
    os.makedirs(out_dir, exist_ok=True)
    source = args.source.strip()

    if os.path.exists(source):
        abs_src = os.path.abspath(source)
        meta = probe_media(abs_src)
        result = {"source": abs_src, "video_path": abs_src, **meta}
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return

    parsed = urllib.parse.urlparse(source)
    if parsed.scheme not in ("http", "https"):
        print(f"Error: source does not exist and is not an HTTP(S) URL: {source}", file=sys.stderr)
        sys.exit(1)

    title = ""
    video_path = ""
    transcript_path = ""
    transcript_lines = 0
    transcript_preview = ""

    # 对直链媒体文件直接 curl 下载，避免 yt-dlp 解析开销。
    if re.search(r"\.(mp4|mov|webm|mkv|m4v)(\?.*)?$", parsed.path, re.IGNORECASE):
        video_path = os.path.join(out_dir, "video" + (os.path.splitext(parsed.path)[1] or ".mp4"))
        subprocess.run(["curl", "-fsSL", source, "-o", video_path], check=True)
    else:
        for old in glob.glob(os.path.join(out_dir, "subs*")):
            os.remove(old)

        # 第一步先拉元数据与中英文字幕，不等待整片下载完成。
        sub_cmd = [
            "yt-dlp",
            "--no-playlist",
            "--skip-download",
            "--write-subs",
            "--write-auto-subs",
            "--sub-langs",
            "zh-Hans,zh-CN,zh,zh-Hant,en.*,en",
            "--convert-subs",
            "vtt",
            "--print",
            "%(title)s",
            "-o",
            os.path.join(out_dir, "subs.%(ext)s"),
            source,
        ]
        sub_proc = subprocess.run(sub_cmd, capture_output=True, text=True)
        if sub_proc.returncode == 0:
            lines = [ln.strip() for ln in sub_proc.stdout.splitlines() if ln.strip()]
            if lines:
                title = lines[-1]
            best_sub = pick_best_subtitle(out_dir)
            if best_sub:
                transcript_path = os.path.join(out_dir, "transcript.txt")
                transcript_lines, transcript_preview = clean_vtt_to_transcript(best_sub, transcript_path)

        if not args.subs_only:
            for old in glob.glob(os.path.join(out_dir, "video.*")):
                os.remove(old)
            fmt = f"bv*[height<={args.max_height}]+ba/b[height<={args.max_height}]/b"
            dl_cmd = [
                "yt-dlp",
                "--no-playlist",
                "-f",
                fmt,
                "--merge-output-format",
                "mp4",
                "-o",
                os.path.join(out_dir, "video.%(ext)s"),
                source,
            ]
            dl_proc = subprocess.run(dl_cmd, capture_output=True, text=True)
            if dl_proc.returncode == 0:
                found = sorted(glob.glob(os.path.join(out_dir, "video.*")))
                found = [p for p in found if not p.endswith((".part", ".ytdl", ".vtt", ".srt"))]
                if found:
                    video_path = found[0]
            elif X_STATUS_RE.search(source):
                video_path, vx_text = fallback_vxtwitter_download(source, out_dir)
                if not title:
                    title = vx_text
            else:
                detail = (dl_proc.stderr or dl_proc.stdout).strip()
                print(f"Error: yt-dlp failed: {detail}", file=sys.stderr)
                sys.exit(1)

    result = {
        "source": source,
        "title": title,
        "video_path": video_path,
        "transcript_path": transcript_path,
        "transcript_lines": transcript_lines,
        "transcript_preview": transcript_preview,
    }
    if video_path and os.path.exists(video_path):
        result.update(probe_media(video_path))
    print(json.dumps(result, ensure_ascii=False, indent=2))


# cmd_extract_audio 抽取 16kHz 单声道 32kbps MP3 音频，长视频自动分段以保证单段远低于 Gemini 14 MiB 上限。
def cmd_extract_audio(args):
    video_path = os.path.abspath(args.video)
    out_dir = os.path.abspath(args.out)
    os.makedirs(out_dir, exist_ok=True)

    meta = probe_media(video_path)
    if not meta["has_audio"]:
        print(json.dumps({"video_path": video_path, "has_audio": False, "segments": []}, ensure_ascii=False, indent=2))
        return

    total = meta["duration_seconds"]
    start = parse_time(args.start) if args.start is not None else 0.0
    end = parse_time(args.end) if args.end is not None else total
    start = max(0.0, start)
    end = min(total, end) if total > 0 else end
    if end <= start:
        print(f"Error: invalid interval start={start} end={end}", file=sys.stderr)
        sys.exit(1)

    seg_len = max(60, int(args.segment_seconds))
    for old in glob.glob(os.path.join(out_dir, "audio_*.mp3")):
        os.remove(old)

    segments = []
    cursor = start
    index = 1
    while cursor < end - 0.1:
        seg_end = min(end, cursor + seg_len)
        seg_dur = seg_end - cursor
        out_mp3 = os.path.join(out_dir, f"audio_{index:02d}.mp3")
        cmd = [
            "ffmpeg",
            "-y",
            "-loglevel",
            "error",
            "-ss",
            f"{cursor:.3f}",
            "-i",
            video_path,
            "-t",
            f"{seg_dur:.3f}",
            "-vn",
            "-ac",
            "1",
            "-ar",
            "16000",
            "-b:a",
            "32k",
            out_mp3,
        ]
        subprocess.run(cmd, check=True)
        segments.append({
            "path": out_mp3,
            "offset_seconds": int(round(cursor)),
            "duration_seconds": round(seg_dur, 2),
            "bytes": os.path.getsize(out_mp3),
        })
        cursor = seg_end
        index += 1

    print(json.dumps({
        "video_path": video_path,
        "has_audio": True,
        "segments": segments,
    }, ensure_ascii=False, indent=2))


# build_contact_sheets 把带时间戳的帧列表拼成若干张体积受控的 JPEG 网格图供 read_image 宏观检视。
def build_contact_sheets(
    frames: list[tuple[str, float]],
    out_dir: str,
    prefix: str,
    cols: int,
    max_per_grid: int,
    tile_width: int,
) -> list[dict]:
    if not frames:
        return []
    first = Image.open(frames[0][0])
    tile_height = max(1, round(tile_width * first.height / first.width))
    first.close()

    font = load_badge_font(20)
    padding = 16
    gap = 12
    grids = []
    chunks = [frames[i:i + max_per_grid] for i in range(0, len(frames), max_per_grid)]

    for chunk_idx, chunk in enumerate(chunks, start=1):
        rows = math.ceil(len(chunk) / cols)
        canvas_w = padding * 2 + cols * tile_width + (cols - 1) * gap
        canvas_h = padding * 2 + rows * tile_height + (rows - 1) * gap
        canvas = Image.new("RGB", (canvas_w, canvas_h), (24, 24, 27))
        draw = ImageDraw.Draw(canvas)

        for idx, (frame_path, ts) in enumerate(chunk):
            r = idx // cols
            c = idx % cols
            x = padding + c * (tile_width + gap)
            y = padding + r * (tile_height + gap)
            with Image.open(frame_path) as raw:
                resized = raw.convert("RGB").resize((tile_width, tile_height), Image.Resampling.LANCZOS)
            canvas.paste(resized, (x, y))
            draw.rectangle([x - 1, y - 1, x + tile_width, y + tile_height], outline=(63, 63, 70), width=2)

            label = format_timestamp(ts, tenths=True)
            bbox = draw.textbbox((0, 0), label, font=font)
            tw, th = bbox[2] - bbox[0], bbox[3] - bbox[1]
            draw.rectangle([x + 6, y + 6, x + 20 + tw, y + 16 + th], fill=(0, 0, 0))
            draw.text((x + 13, y + 10), label, fill=(250, 204, 21), font=font)

        name = f"{prefix}.jpg" if len(chunks) == 1 else f"{prefix}-{chunk_idx}.jpg"
        out_path = os.path.join(out_dir, name)
        quality = 86
        canvas.save(out_path, format="JPEG", quality=quality, optimize=True)
        while os.path.getsize(out_path) > MAX_GRID_BYTES and quality > 55:
            quality -= 10
            canvas.save(out_path, format="JPEG", quality=quality, optimize=True)

        grids.append({
            "path": out_path,
            "bytes": os.path.getsize(out_path),
            "frames": len(chunk),
            "start_timestamp": format_timestamp(chunk[0][1], tenths=True),
            "end_timestamp": format_timestamp(chunk[-1][1], tenths=True),
        })
    return grids


# extract_uniform_frames 使用快速关键帧定位均匀抽取 count 帧，即使面对 1 小时以上长视频也能在数秒内完成。
def extract_uniform_frames(video_path: str, duration: float, count: int, frames_dir: str) -> list[tuple[str, float]]:
    if duration <= 0:
        return []
    n = max(1, count)
    if n == 1:
        timestamps = [duration / 2.0]
    else:
        margin = min(0.25, duration * 0.02)
        span = max(0.0, duration - 2 * margin)
        timestamps = [margin + span * i / (n - 1) for i in range(n)]

    extracted = []
    for idx, ts in enumerate(timestamps, start=1):
        out_jpg = os.path.join(frames_dir, f"u_{idx:03d}.jpg")
        cmd = [
            "ffmpeg",
            "-y",
            "-loglevel",
            "error",
            "-ss",
            f"{ts:.3f}",
            "-i",
            video_path,
            "-frames:v",
            "1",
            "-q:v",
            "3",
            out_jpg,
        ]
        proc = subprocess.run(cmd, capture_output=True)
        if proc.returncode == 0 and os.path.exists(out_jpg) and os.path.getsize(out_jpg) > 0:
            extracted.append((out_jpg, ts))
    return extracted


# extract_scene_frames 按 ffmpeg 画面切换阈值抽取关键场景帧并解析 showinfo 精确时间戳。
def extract_scene_frames(video_path: str, threshold: float, count: int, frames_dir: str) -> list[tuple[str, float]]:
    pattern = os.path.join(frames_dir, "s_%04d.jpg")
    cmd = [
        "ffmpeg",
        "-y",
        "-i",
        video_path,
        "-vf",
        f"select='eq(n\\,0)+gt(scene\\,{threshold})',showinfo",
        "-vsync",
        "vfr",
        "-q:v",
        "3",
        pattern,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True)
    if proc.returncode != 0:
        return []
    pts_list = [float(m.group(1)) for m in SHOWINFO_PTS_RE.finditer(proc.stderr)]
    files = sorted(glob.glob(os.path.join(frames_dir, "s_*.jpg")))
    pairs = [(f, pts_list[i] if i < len(pts_list) else 0.0) for i, f in enumerate(files)]
    if len(pairs) > count:
        step = (len(pairs) - 1) / max(1, count - 1)
        pairs = [pairs[round(i * step)] for i in range(count)]
    return pairs


# cmd_overview 执行阶段一宏观粗览：均匀或按切镜抽帧并拼成带时间戳的网格图。
def cmd_overview(args):
    video_path = os.path.abspath(args.video)
    out_dir = os.path.abspath(args.out)
    frames_dir = os.path.join(out_dir, "frames")
    os.makedirs(frames_dir, exist_ok=True)
    for old in glob.glob(os.path.join(frames_dir, "*.jpg")) + glob.glob(os.path.join(out_dir, "grid*.jpg")):
        os.remove(old)

    meta = probe_media(video_path)
    duration = meta["duration_seconds"]
    mode_used = args.mode
    if args.mode == "scene":
        frames = extract_scene_frames(video_path, args.scene_threshold, args.count, frames_dir)
        if len(frames) < 4:
            mode_used = "uniform"
            frames = extract_uniform_frames(video_path, duration, args.count, frames_dir)
    else:
        frames = extract_uniform_frames(video_path, duration, args.count, frames_dir)

    if not frames:
        print("Error: failed to extract any overview frames", file=sys.stderr)
        sys.exit(1)

    grids = build_contact_sheets(frames, out_dir, "grid", args.cols, args.max_per_grid, args.tile_width)
    print(json.dumps({
        "video_path": video_path,
        "duration_seconds": duration,
        "mode": mode_used,
        "frame_count": len(frames),
        "grids": grids,
    }, ensure_ascii=False, indent=2))


# parse_crop_spec 解析归一化（0..1）或像素坐标的 x,y,w,h 裁剪参数并返回 ffmpeg crop 表达式。
def parse_crop_spec(spec: str, width: int, height: int) -> str:
    parts = [float(x.strip()) for x in spec.split(",")]
    if len(parts) != 4:
        raise ValueError("crop must be x,y,w,h")
    x, y, w, h = parts
    if 0.0 <= x <= 1.0 and 0.0 <= y <= 1.0 and 0.0 < w <= 1.0 and 0.0 < h <= 1.0:
        px = int(round(x * width))
        py = int(round(y * height))
        pw = int(round(w * width))
        ph = int(round(h * height))
    else:
        px, py, pw, ph = int(round(x)), int(round(y)), int(round(w)), int(round(h))
    px = max(0, min(px, width - 2))
    py = max(0, min(py, height - 2))
    pw = max(2, min(pw, width - px))
    ph = max(2, min(ph, height - py))
    return f"crop={pw}:{ph}:{px}:{py}"


# cmd_inspect 执行阶段二微观精查：在锁定区间内高帧率抽帧、可选裁剪放大并输出精查网格或单帧清单。
def cmd_inspect(args):
    video_path = os.path.abspath(args.video)
    out_dir = os.path.abspath(args.out)
    frames_dir = os.path.join(out_dir, "frames")
    os.makedirs(frames_dir, exist_ok=True)
    for old in glob.glob(os.path.join(frames_dir, "*.jpg")) + glob.glob(os.path.join(out_dir, "fine-grid*.jpg")):
        os.remove(old)

    meta = probe_media(video_path)
    duration = meta["duration_seconds"]
    start = max(0.0, parse_time(args.start))
    end = min(duration, parse_time(args.end)) if duration > 0 else parse_time(args.end)
    if end <= start:
        print(f"Error: invalid interval start={start} end={end}", file=sys.stderr)
        sys.exit(1)

    fps = float(args.fps)
    estimated = int(math.ceil((end - start) * fps))
    if estimated > MAX_INSPECT_FRAMES:
        print(
            f"Error: interval {end - start:.2f}s at {fps} fps would produce ~{estimated} frames (limit {MAX_INSPECT_FRAMES}); narrow the window or lower --fps",
            file=sys.stderr,
        )
        sys.exit(1)

    filters = [f"fps={fps}"]
    if args.crop:
        filters.append(parse_crop_spec(args.crop, meta["width"], meta["height"]))
    filters.append("showinfo")

    pattern = os.path.join(frames_dir, "f_%03d.jpg")
    cmd = [
        "ffmpeg",
        "-y",
        "-ss",
        f"{start:.3f}",
        "-i",
        video_path,
        "-t",
        f"{end - start:.3f}",
        "-vf",
        ",".join(filters),
        "-q:v",
        "2",
        pattern,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True)
    if proc.returncode != 0:
        print(f"Error: ffmpeg inspect failed: {proc.stderr.strip()}", file=sys.stderr)
        sys.exit(1)

    pts_list = [float(m.group(1)) for m in SHOWINFO_PTS_RE.finditer(proc.stderr)]
    files = sorted(glob.glob(os.path.join(frames_dir, "f_*.jpg")))
    if not files:
        print("Error: no frames extracted in requested interval", file=sys.stderr)
        sys.exit(1)

    frames = []
    for idx, fpath in enumerate(files):
        rel = pts_list[idx] if idx < len(pts_list) else idx / fps
        frames.append((fpath, start + rel))

    result = {
        "video_path": video_path,
        "start_seconds": round(start, 3),
        "end_seconds": round(end, 3),
        "fps": fps,
        "crop": args.crop or "",
        "frame_count": len(frames),
    }
    if not args.single:
        result["grids"] = build_contact_sheets(frames, out_dir, "fine-grid", args.cols, args.max_per_grid, args.tile_width)
    else:
        # 单帧模式同样给每张图左上角印上时间戳徽章，方便逐张核对。
        font = load_badge_font(22)
        frame_items = []
        for fpath, ts in frames:
            with Image.open(fpath) as raw:
                img = raw.convert("RGB")
            draw = ImageDraw.Draw(img)
            label = format_timestamp(ts, tenths=True)
            bbox = draw.textbbox((0, 0), label, font=font)
            tw, th = bbox[2] - bbox[0], bbox[3] - bbox[1]
            draw.rectangle([8, 8, 22 + tw, 18 + th], fill=(0, 0, 0))
            draw.text((15, 12), label, fill=(250, 204, 21), font=font)
            img.save(fpath, format="JPEG", quality=90, optimize=True)
            frame_items.append({"path": fpath, "timestamp": label, "bytes": os.path.getsize(fpath)})
        result["frames"] = frame_items

    print(json.dumps(result, ensure_ascii=False, indent=2))


def main():
    parser = argparse.ArgumentParser(description="Sandbox video understanding helper CLI.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_fetch = sub.add_parser("fetch", help="Probe local video or download external video and subtitles.")
    p_fetch.add_argument("source", help="HTTP(S) video URL or local file path")
    p_fetch.add_argument("--out", required=True, help="Output working directory inside /mnt/workspace")
    p_fetch.add_argument("--max-height", type=int, default=720)
    p_fetch.add_argument("--subs-only", action="store_true", help="Only probe metadata and download subtitles")
    p_fetch.set_defaults(func=cmd_fetch)

    p_audio = sub.add_parser("extract-audio", help="Extract compact mono 16kHz 32kbps MP3 segment(s) for Gemini ASR.")
    p_audio.add_argument("video", help="Path to local video file")
    p_audio.add_argument("--out", required=True, help="Output directory for MP3 segment(s)")
    p_audio.add_argument("--start", default=None, help="Optional start timestamp (seconds or MM:SS)")
    p_audio.add_argument("--end", default=None, help="Optional end timestamp (seconds or MM:SS)")
    p_audio.add_argument("--segment-seconds", type=int, default=2700, help="Max duration per MP3 segment (default 2700s)")
    p_audio.set_defaults(func=cmd_extract_audio)

    p_over = sub.add_parser("overview", help="Extract overview frames and assemble timestamped contact-sheet grids.")
    p_over.add_argument("video", help="Path to local video file")
    p_over.add_argument("--out", required=True, help="Output directory for grid images")
    p_over.add_argument("--mode", choices=["uniform", "scene"], default="uniform")
    p_over.add_argument("--count", type=int, default=18)
    p_over.add_argument("--cols", type=int, default=3)
    p_over.add_argument("--max-per-grid", type=int, default=9)
    p_over.add_argument("--tile-width", type=int, default=640)
    p_over.add_argument("--scene-threshold", type=float, default=0.3)
    p_over.set_defaults(func=cmd_overview)

    p_insp = sub.add_parser("inspect", help="Extract high-FPS frames from a narrow interval with optional crop.")
    p_insp.add_argument("video", help="Path to local video file")
    p_insp.add_argument("--start", required=True, help="Start timestamp (seconds or MM:SS)")
    p_insp.add_argument("--end", required=True, help="End timestamp (seconds or MM:SS)")
    p_insp.add_argument("--out", required=True, help="Output directory for fine grids or frames")
    p_insp.add_argument("--fps", type=float, default=4.0)
    p_insp.add_argument("--crop", default="", help="Optional x,y,w,h (0..1 normalized or pixels)")
    p_insp.add_argument("--cols", type=int, default=3)
    p_insp.add_argument("--max-per-grid", type=int, default=12)
    p_insp.add_argument("--tile-width", type=int, default=640)
    p_insp.add_argument("--single", action="store_true", help="Keep labeled full-res single frames instead of a grid")
    p_insp.set_defaults(func=cmd_inspect)

    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
