---
name: Video Understanding & Editing
description: Analyze, summarize, transcribe, frame-verify, or erase hardcoded subtitles/watermarks/overlays from video links (X/Twitter, YouTube, Bilibili, Xiaohongshu, Douyin, direct URLs) or uploaded videos/images in the sandbox.
---

# Video Understanding Skill

Use this workflow whenever a user shares a video link, uploads a video attachment, or asks what happened / what was said in a video. Never rely solely on cover thumbnails or secondhand summaries when actual video evidence is needed. Call `launch_sandbox` first and work in a dedicated directory under `/mnt/workspace/video/<slug>/`.

## Toolchain (preinstalled in sandbox + backend)
- Sandbox helper CLI (inspection): `python3 /opt/aether/skills/video/video_tool.py <subcommand> ...`
  - `fetch <url_or_path> --out <dir> [--max-height 720] [--subs-only]`
  - `extract-audio <video> --out <dir> [--start S] [--end E] [--segment-seconds 2700]`
  - `overview <video> --out <dir> [--mode uniform|scene] [--count 18] [--cols 3] [--max-per-grid 9]`
  - `inspect <video> --start S --end E --out <dir> [--fps 4] [--crop x,y,w,h] [--single]`
- Sandbox helper CLI (erasing/inpainting, preinstalled OpenCV DIS flow + MI-GAN ONNX + PyAV VFR remux): `python3 /opt/aether/skills/video/video_edit.py <subcommand> ...`
  - `inpaint-video <video> --out <out.mp4> [--start S --end E] (--box x,y,w,h ... | --mask <mask.png>) [--auto-text-mask] [--flow-roi x,y,w,h] [--preview <cmp.jpg>]`
  - `inpaint-image <image> --out <out.png> (--box x,y,w,h ... | --mask <mask.png>)`
- Audio transcription (backend Gemini ASR): `sandbox_transcribe_audio(path="/mnt/workspace/...", hint="...", offset_seconds=...)`
- Visual inspection: `read_image(source="/mnt/workspace/...")`

## 1. Acquire Video & Cheap Text Index First
1. **Chat attachment (`oss://...`)**: Import it first via `sandbox_import_file(source="oss://...", path="/mnt/workspace/video/<slug>/source.mp4")`, then run `video_tool.py fetch /mnt/workspace/video/<slug>/source.mp4 --out /mnt/workspace/video/<slug>` to probe metadata (duration, resolution, audio track).
2. **External link**:
   - **Douyin / Bilibili / YouTube text-first shortcut**: if the user only needs what was said (quotes, arguments, summary, timeline) and does not need visual frame verification, call `fetch_url` first—it returns video metadata plus platform subtitles/spoken transcript directly without launching the sandbox. Only launch the sandbox below when visual frame inspection is needed or `fetch_url` returns no transcript/subtitles.
   - Run `python3 /opt/aether/skills/video/video_tool.py fetch "<url>" --out /mnt/workspace/video/<slug>` (set bash timeout to `180`s for longer downloads).
   - `fetch` probes metadata, downloads available Chinese/English subtitles (including auto-captions) into a cleaned `[MM:SS]` `transcript.txt`, and downloads the video capped at `<= 720p`. For X/Twitter links it automatically falls back to `vxtwitter` if needed.
   - For Xiaohongshu/WeChat/platform notes where `fetch_url` already returned a direct MP4 URL, pass that direct MP4 URL straight to `fetch`.
   - For very long YouTube/Bilibili videos (`> 20 min`) where the question is purely about what was said, pass `--subs-only` first: if clean platform subtitles already exist, read `transcript.txt` before deciding whether to download the full video.

## 2. Audio Understanding (Do Not Watch Spoken Videos Mute)
If the video has speech (`has_audio: true`) and spoken content matters (interviews, talks, podcasts, tutorials, commentary, news clips):
1. **Use platform subtitles first** if `fetch` produced a non-empty `transcript.txt` (verify it isn't garbled auto-captions).
2. **Otherwise transcribe via Gemini ASR**:
   - Run `python3 /opt/aether/skills/video/video_tool.py extract-audio <video> --out <dir>` (add `--start`/`--end` if you only need a target interval). It outputs 16kHz mono 32kbps MP3 segment(s) under 14 MiB (`segments` array with `path` and `offset_seconds`).
   - Call `sandbox_transcribe_audio(path=seg["path"], offset_seconds=seg["offset_seconds"], hint="<video title / names>")`. For multiple segments, call them in parallel or via `run_code`.
   - Use the timestamped transcript to locate the exact moments that require visual verification.

## 3. Coarse-to-Fine Visual Inspection (Agentic Loop)
Follow a two-stage visual loop instead of dumping dozens of full-res frames into context:
1. **Stage 1 — Macro Overview**:
   - Run `python3 /opt/aether/skills/video/video_tool.py overview <video> --out <dir>/overview`.
   - Defaults: `--mode uniform --count 18` (2 contact sheets of 3x3 labeled tiles) works well for short clips (`<= 2 min`) and action/event videos; use `--mode scene` for edited videos, slides, tutorials, or screen recordings with distinct visual transitions.
   - Inspect all generated `grid-*.jpg` files in parallel with `read_image`. Every tile carries a `[MM:SS.d]` timestamp badge so you can pinpoint exact intervals.
2. **Stage 2 — Targeted Fine Inspection (Zoom & High FPS)**:
   - Whenever an action is brief (`< 2s`), disputed, or contains small details (hands, facial expressions, slide text, code, UI elements), run `inspect` strictly on the narrowed window:
     `python3 /opt/aether/skills/video/video_tool.py inspect <video> --start <S> --end <E> --out <dir>/fine --fps 4`
   - Add `--crop x,y,w,h` (supports normalized `0..1` fractions like `0.1,0.15,0.65,0.75` or pixel integers) to zoom in on the subject, or `--single` when dense text/charts need full-resolution single frames.
   - Inspect the resulting fine grid or selected single frames with `read_image`. Repeat only if a critical visual ambiguity remains.

## 4. Long-Video Budget Rules
- Never run high-FPS extraction over a full multi-minute video.
- For videos `> 10 min`: anchor with subtitles or `extract-audio` + `sandbox_transcribe_audio` first, then run `overview` (or `inspect` directly on candidate intervals). If there is no speech, run a sparse `overview --count 24` to map the structure before drilling into 1–3 key windows.
- Keep intermediate clips, audio, and frame grids inside `/mnt/workspace`; only display intermediate images when explicitly requested, using the `read_image` source in OpenUI.

## 5. Grounded Reporting
- Cite concrete `[MM:SS]` timestamps for key claims, quotes, or visual evidence.
- Clearly distinguish what you directly observed in frames, what was heard in the audio/transcript, and what came from external web corroboration. If a visual detail is too blurry or off-camera to confirm, state that plainly.

## 6. Erasing Hardcoded Subtitles, Watermarks & Overlays (CPU-Fast Workflow)
Use `video_edit.py` directly—**do not install PyTorch/CUDA packages at runtime**, and **do not waste turns writing ad-hoc SIFT/ECC homography alignment scripts** on shaky, smoky, or screen-recorded footage.
1. **Locate exact interval & region first**:
   - Run `video_tool.py overview` (and `inspect` near the appear/disappear transitions) and check with `read_image` to determine the exact `--start` / `--end` timestamps and normalized `--box x,y,w,h` covering the text or watermark.
   - Distinguish the user's requested target (e.g., center burned-in captions) from platform chrome/status bars; do not crop away frame area unless asked.
2. **Choose the right mode**:
   - **Tiny corner logo on a uniform background**: `ffmpeg -vf delogo=x=...:y=...:w=...:h=...` is sufficient and instantaneous.
   - **Burned-in subtitles / titles / dynamic overlays in video**: Run `python3 /opt/aether/skills/video/video_edit.py inpaint-video <source.mp4> --out <cleaned.mp4> --start <S> --end <E> --box <x,y,w,h> --auto-text-mask --preview <dir>/compare.jpg`.
     - `--auto-text-mask` refines `--box` into a tight static text+stroke mask so real background between characters is preserved as anchors.
     - The CLI automatically deduplicates screen-recording duplicate frames, excludes static phone/app UI chrome during DIS bidirectional optical-flow propagation from nearby clean frames, fills any remaining occluded pixels with the preinstalled MI-GAN ONNX model, and remuxes via PyAV preserving original VFR timestamps and untouched audio.
     - Pass `--no-flow` only when the overlay spans the entire clip with no clean reference frames or across constant rapid scene cuts.
   - **Single image watermark/text removal**: Run `python3 /opt/aether/skills/video/video_edit.py inpaint-image <in.png> --out <out.png> --box <x,y,w,h>` (or pass a custom `--mask`).
3. **Verify once & deliver**:
   - Inspect `<dir>/compare.jpg` with `read_image` to confirm clean removal with no residual stroke halo or edge seams; if the mask clipped a shadow edge, re-run with slightly larger `--dilate` (e.g. `7` or `8`).
   - Deliver the final video via `upload_file` or display the final image via `read_image` and OpenUI Image and keep intermediate frames/previews in `/mnt/workspace`. Embed the returned file source in OpenUI File or FileList. Upload alone does not display it.
