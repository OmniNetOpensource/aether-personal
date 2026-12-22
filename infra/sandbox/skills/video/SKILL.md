---
name: Video Understanding & Editing
description: Analyze, summarize, transcribe, frame-verify, or erase hardcoded subtitles/watermarks/overlays from video links (X/Twitter, YouTube, Bilibili, Xiaohongshu, Douyin, direct URLs) or uploaded videos/images in the sandbox.
---

# Video Understanding & Editing Skill

Use this workflow whenever a user shares a video link, uploads a video attachment, or asks what happened / what was said in a video. Never rely solely on cover thumbnails or secondhand summaries when actual video evidence is needed. Work in a dedicated directory under `/mnt/workspace/video/<slug>/`.

## Toolchain (Preinstalled in Sandbox)
- Inspection helper CLI: `python3 /opt/aether/skills/video/video_tool.py <subcommand> ...`
  - `fetch <url_or_path> --out <dir> [--max-height 720] [--subs-only]`
  - `extract-audio <video> --out <dir> [--start S] [--end E] [--segment-seconds 1500]`
  - `overview <video> --out <dir> [--mode uniform|scene] [--count 18] [--cols 3] [--max-per-grid 9]`
  - `inspect <video> --start S --end E --out <dir> [--fps 4] [--crop x,y,w,h] [--single]`
- Inpainting helper CLI (OpenCV DIS optical flow + MI-GAN ONNX + PyAV VFR remux): `python3 /opt/aether/skills/video/video_edit.py <subcommand> ...`
  - `inpaint-video <video> --out <out.mp4> [--start S --end E] (--box x,y,w,h ... | --mask <mask.png>) [--auto-text-mask] [--flow-roi x,y,w,h] [--preview <cmp.jpg>]`
  - `inpaint-image <image> --out <out.png> (--box x,y,w,h ... | --mask <mask.png>)`
- Visual inspection: copy target frames/contact sheets into `$DISPLAY_DIR/` (up to 4 images per Bash call, <= 20 MiB each).
- Speech transcription: call OpenRouter `POST https://openrouter.ai/api/v1/audio/transcriptions` directly (sandbox egress gateway injects `Authorization: Bearer ...` on HTTPS port 443; model `qwen/qwen-audio-3.1-asr-flash`, raw audio bytes <= 10 MiB before base64 encoding per segment).

## 1. Acquire Video & Cheap Text Index First
1. **Chat attachment (`oss://...`)**: Download it first via `curl -fsS --create-dirs -G "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" --data-urlencode "source=oss://..." -o /mnt/workspace/video/<slug>/source.mp4`, then run `python3 /opt/aether/skills/video/video_tool.py fetch /mnt/workspace/video/<slug>/source.mp4 --out /mnt/workspace/video/<slug>` to probe metadata.
2. **External link**:
   - **Douyin / Bilibili / YouTube text-first shortcut**: if the user only needs what was said and does not need visual frame inspection, query EveryInfra via the `social-search` skill first to get platform subtitles/transcript directly.
   - Otherwise run `python3 /opt/aether/skills/video/video_tool.py fetch "<url>" --out /mnt/workspace/video/<slug>` (set bash timeout to `180`s for longer downloads).
   - `fetch` probes metadata, downloads Chinese/English subtitles into `[MM:SS]` `transcript.txt`, and prefers video formats capped at `<= 720p` (direct MP4 links or fallback streams may exceed 720p). For X/Twitter links it falls back to `vxtwitter` automatically.
   - For very long videos (`> 20 min`) where the question is purely about what was said, pass `--subs-only` first.

## 2. Audio Understanding (Do Not Watch Spoken Videos Mute)
If `has_audio: true` and spoken content matters:
1. Use platform subtitles first if `fetch` produced a clean, non-empty `transcript.txt`.
2. Otherwise transcribe via OpenRouter ASR:
   - Extract 16kHz mono MP3 segments under 10 MiB:
     `python3 /opt/aether/skills/video/video_tool.py extract-audio <video> --out <dir> --segment-seconds 1500`
   - In Python, encode each segment as base64 and `POST https://openrouter.ai/api/v1/audio/transcriptions` with `{"model": "qwen/qwen-audio-3.1-asr-flash", "input_audio": {"data": "<b64>", "format": "mp3"}}` (parallelize across segments with `ThreadPoolExecutor`), then combine with each segment's `offset_seconds`.

## 3. Coarse-to-Fine Visual Inspection
1. **Stage 1 — Macro Overview**:
   - Run `python3 /opt/aether/skills/video/video_tool.py overview <video> --out <dir>/overview`.
   - Use `--mode uniform --count 18` for short clips (`<= 2 min`) or action videos; `--mode scene` for tutorials, slides, or screen recordings.
   - Copy generated `grid*.jpg` (up to 4 per call; single sheet is named `grid.jpg`) into `$DISPLAY_DIR/` to inspect timestamps (`[MM:SS.d]`).
2. **Stage 2 — Targeted Fine Inspection**:
   - Drill into narrowed windows with `python3 /opt/aether/skills/video/video_tool.py inspect <video> --start <S> --end <E> --out <dir>/fine --fps 4` (add `--crop x,y,w,h` or `--single` for dense text/UI), and copy the resulting image(s) into `$DISPLAY_DIR/`.

## 4. Long-Video Budget Rules
- Never run high-FPS extraction over a full multi-minute video.
- For videos `> 10 min`: anchor with subtitles or ASR first, then inspect only candidate windows.
- Keep intermediate clips, audio, and grids in `/mnt/workspace`.

## 5. Erasing Hardcoded Subtitles, Watermarks & Overlays
Use `video_edit.py` directly—do not install PyTorch/CUDA at runtime or write ad-hoc alignment scripts.
1. Locate exact `--start` / `--end` timestamps and normalized `--box x,y,w,h` via `overview`/`inspect` + `$DISPLAY_DIR`.
2. **Tiny static corner logo**: `ffmpeg -vf delogo=x=...:y=...:w=...:h=...` is instantaneous.
3. **Burned-in subtitles / dynamic overlays**:
   `python3 /opt/aether/skills/video/video_edit.py inpaint-video <source.mp4> --out <cleaned.mp4> --start <S> --end <E> --box <x,y,w,h> --auto-text-mask --preview <dir>/compare.jpg`
   - Pass `--no-flow` only when the overlay spans the entire clip with no clean reference frames.
4. **Single image removal**: `python3 /opt/aether/skills/video/video_edit.py inpaint-image <in.png> --out <out.png> --box <x,y,w,h>`.
5. Copy `<dir>/compare.jpg` into `$DISPLAY_DIR/` to verify clean removal before delivery.

## 6. Delivery
- Upload **only the final `.mp4` (or final edited image)** via `curl -fsS -X POST "$AETHER_API_URL/api/agent/v1/files" -H "Authorization: Bearer $AETHER_EXEC_TOKEN" -F "file=@<path>"` and embed the returned `source` in OpenUI `Video` (ensure custom ffmpeg `.mp4` exports include `-movflags +faststart` for instant browser playback), `Image`, or `File` / `FileList`. Upload alone does not display it.
- Cite concrete `[MM:SS]` timestamps and distinguish directly observed frames from audio/transcript and web corroboration.
