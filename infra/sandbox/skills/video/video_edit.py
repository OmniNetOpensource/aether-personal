#!/usr/bin/env python3
"""Lightweight CPU video & image erasing CLI: OpenCV DIS optical-flow propagation + MI-GAN ONNX inpainting + exact VFR PyAV remuxing."""

import argparse
from fractions import Fraction
import json
import os
import subprocess
import sys
import tempfile
import time
import av
import cv2
import numpy as np
import onnxruntime as ort

DEFAULT_MODEL_PATH = "/opt/aether/models/migan_pipeline_v2.onnx"


# parse_time 将秒数或 MM:SS / HH:MM:SS 字符串解析为浮点秒数。
def parse_time(value: str) -> float:
    parts = str(value).strip().split(":")
    if len(parts) == 1:
        return float(parts[0])
    if len(parts) == 2:
        return int(parts[0]) * 60 + float(parts[1])
    if len(parts) == 3:
        return int(parts[0]) * 3600 + int(parts[1]) * 60 + float(parts[2])
    raise ValueError(f"invalid timestamp: {value}")


# parse_box 解析归一化 (0..1) 或像素坐标的 x,y,w,h 矩形为裁剪到画幅内的 (x0, y0, x1, y1)。
def parse_box(spec: str, width: int, height: int) -> tuple[int, int, int, int]:
    vals = [float(v.strip()) for v in spec.split(",")]
    if len(vals) != 4:
        raise ValueError(f"box must be x,y,w,h: {spec}")
    x, y, w, h = vals
    if max(vals) <= 1.0:
        x0, y0 = int(round(x * width)), int(round(y * height))
        x1, y1 = int(round((x + w) * width)), int(round((y + h) * height))
    else:
        x0, y0 = int(round(x)), int(round(y))
        x1, y1 = int(round(x + w)), int(round(y + h))
    x0, y0 = max(0, min(width - 1, x0)), max(0, min(height - 1, y0))
    x1, y1 = max(x0 + 1, min(width, x1)), max(y0 + 1, min(height, y1))
    return x0, y0, x1, y1


# build_mask_from_args 按用户提供的 --mask 图片或一个/多个 --box 构建二值蒙版 (uint8: 0/1)。
def build_mask_from_args(args, width: int, height: int) -> np.ndarray:
    mask = np.zeros((height, width), dtype=np.uint8)
    if args.mask:
        loaded = cv2.imread(args.mask, cv2.IMREAD_GRAYSCALE)
        if loaded is None:
            raise FileNotFoundError(f"cannot read mask image: {args.mask}")
        if loaded.shape != (height, width):
            loaded = cv2.resize(loaded, (width, height), interpolation=cv2.INTER_NEAREST)
        mask |= (loaded > 127).astype(np.uint8)
    for box in args.box or []:
        x0, y0, x1, y1 = parse_box(box, width, height)
        mask[y0:y1, x0:x1] = 1
    if not mask.any():
        raise ValueError("empty mask: provide at least one --box or --mask")
    return mask


# build_auto_text_mask 在指定区域内跨字幕帧提取静态高白字芯与紧邻黑描边，大幅保留字缝真实背景像素。
def build_auto_text_mask(frames: list[np.ndarray], region_mask: np.ndarray) -> np.ndarray | None:
    if len(frames) < 3:
        return None
    sample_idx = np.linspace(0, len(frames) - 1, min(len(frames), 36), dtype=int)
    stack = np.stack([frames[i] for i in sample_idx], axis=0)
    min_ch = stack.min(axis=-1)
    max_ch = stack.max(axis=-1)
    region = region_mask > 0

    static_white = (((min_ch > 205) & ((max_ch - min_ch) < 40)).mean(axis=0) > 0.80) & region
    if int(static_white.sum()) < 80:
        return None

    near_white = cv2.dilate(static_white.astype(np.uint8), cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (21, 21))) > 0
    static_black = ((max_ch < 50).mean(axis=0) > 0.80) & near_white & region
    raw = (static_white | static_black).astype(np.uint8)

    num_labels, labels, stats, _ = cv2.connectedComponentsWithStats(raw, connectivity=8)
    cleaned = np.zeros_like(raw)
    for lbl in range(1, num_labels):
        if stats[lbl, cv2.CC_STAT_AREA] >= 16:
            cleaned[labels == lbl] = 1
    return cleaned if cleaned.any() else None


# dilate_mask 对二值蒙版做椭圆外扩，覆盖文字抗锯齿与边缘阴影。
def dilate_mask(mask: np.ndarray, radius: int) -> np.ndarray:
    if radius <= 0:
        return mask.astype(np.uint8)
    k = cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (radius * 2 + 1, radius * 2 + 1))
    return cv2.dilate(mask.astype(np.uint8), k)


# load_migan_session 创建线程数受控的 ONNX Runtime CPU 会话，避免在容器内争抢过多线程。
def load_migan_session(model_path: str) -> ort.InferenceSession:
    opts = ort.SessionOptions()
    cpu_count = os.cpu_count() or 4
    opts.intra_op_num_threads = max(1, min(4, cpu_count))
    opts.inter_op_num_threads = 1
    return ort.InferenceSession(model_path, sess_options=opts, providers=["CPUExecutionProvider"])


# inpaint_migan_bgr 按 migan_pipeline_v2.onnx 契约 (RGB uint8, mask 255=保留/0=修补) 裁剪足够上下文推理并羽化贴回。
def inpaint_migan_bgr(session: ort.InferenceSession, bgr: np.ndarray, hole_mask: np.ndarray, feather: int) -> np.ndarray:
    if not hole_mask.any():
        return bgr.copy()
    h, w = bgr.shape[:2]
    ys, xs = np.where(hole_mask > 0)
    by0, by1 = int(ys.min()), int(ys.max()) + 1
    bx0, bx1 = int(xs.min()), int(xs.max()) + 1
    pad = max(96, max(bx1 - bx0, by1 - by0) // 2)
    cx0, cy0 = max(0, bx0 - pad), max(0, by0 - pad)
    cx1, cy1 = min(w, bx1 + pad), min(h, by1 + pad)

    crop_rgb = cv2.cvtColor(bgr[cy0:cy1, cx0:cx1], cv2.COLOR_BGR2RGB)
    crop_hole = (hole_mask[cy0:cy1, cx0:cx1] > 0).astype(np.uint8)
    # MI-GAN pipeline_v2 约定: 255 表示已知像素，0 表示需要填充的遮挡区域。
    migan_mask = ((1 - crop_hole) * 255).astype(np.uint8)

    img_in = np.transpose(crop_rgb, (2, 0, 1))[None, ...]
    mask_in = migan_mask[None, None, ...]
    out_rgb = session.run(["result"], {"image": img_in, "mask": mask_in})[0][0]
    out_bgr = cv2.cvtColor(np.transpose(out_rgb, (1, 2, 0)), cv2.COLOR_RGB2BGR)

    alpha = crop_hole.astype(np.float32)
    if feather > 0:
        ksize = feather * 2 + 1
        alpha = np.clip(cv2.GaussianBlur(alpha, (ksize, ksize), max(0.8, feather * 0.5)), 0.0, 1.0)
    blended = out_bgr.astype(np.float32) * alpha[..., None] + bgr[cy0:cy1, cx0:cx1].astype(np.float32) * (1.0 - alpha[..., None])
    res = bgr.copy()
    res[cy0:cy1, cx0:cx1] = np.clip(np.round(blended), 0, 255).astype(np.uint8)
    return res


# compute_flow_roi 构造用于光流估计的工作区域，默认排除手机录屏常见的顶部状态栏与底部界面条。
def compute_flow_roi(mask: np.ndarray, width: int, height: int, explicit_roi: str | None) -> tuple[int, int, int, int]:
    if explicit_roi:
        return parse_box(explicit_roi, width, height)
    ys, xs = np.where(mask > 0)
    y0 = max(int(height * 0.07), int(ys.min()) - 220)
    y1 = min(int(height * 0.86), int(ys.max()) + 220)
    if y1 <= int(ys.max()) + 8:
        y1 = min(height, int(ys.max()) + 24)
    if y0 >= int(ys.min()) - 8:
        y0 = max(0, int(ys.min()) - 24)
    return 0, y0, width, y1


# propagate_bidirectional_flow 用 OpenCV DIS 稠密光流与前后向一致性校验，把相邻无字幕帧真实背景搬入遮挡区。
def propagate_bidirectional_flow(
    rois: list[np.ndarray],
    hole_masks: list[np.ndarray],
    max_hops: int = 32,
) -> tuple[list[np.ndarray], list[np.ndarray], float]:
    n = len(rois)
    h, w = rois[0].shape[:2]
    dis = cv2.DISOpticalFlow_create(cv2.DISOPTICAL_FLOW_PRESET_MEDIUM)
    grays = [cv2.cvtColor(im, cv2.COLOR_BGR2GRAY) for im in rois]
    grid_x, grid_y = np.meshgrid(np.arange(w, dtype=np.float32), np.arange(h, dtype=np.float32))

    # 预计算相邻唯一帧之间的双向光流与一致性掩码。
    fwd_flows, bwd_flows = [], []
    for i in range(n - 1):
        fwd_flows.append(dis.calc(grays[i], grays[i + 1], None))
        bwd_flows.append(dis.calc(grays[i + 1], grays[i], None))

    def step_warp(src_img: np.ndarray, src_known: np.ndarray, src_hops: np.ndarray, flow_to_src: np.ndarray, flow_back: np.ndarray):
        map_x = grid_x + flow_to_src[..., 0]
        map_y = grid_y + flow_to_src[..., 1]
        in_bounds = (map_x >= 0) & (map_x <= w - 1) & (map_y >= 0) & (map_y <= h - 1)
        back_x = cv2.remap(flow_back[..., 0], map_x, map_y, cv2.INTER_LINEAR, borderMode=cv2.BORDER_CONSTANT, borderValue=1e4)
        back_y = cv2.remap(flow_back[..., 1], map_x, map_y, cv2.INTER_LINEAR, borderMode=cv2.BORDER_CONSTANT, borderValue=1e4)
        fb_err = np.hypot(flow_to_src[..., 0] + back_x, flow_to_src[..., 1] + back_y)
        warped_known = cv2.remap(src_known.astype(np.uint8), map_x, map_y, cv2.INTER_NEAREST, borderMode=cv2.BORDER_CONSTANT, borderValue=0) > 0
        warped_hops = cv2.remap(src_hops.astype(np.float32), map_x, map_y, cv2.INTER_NEAREST, borderMode=cv2.BORDER_CONSTANT, borderValue=9999.0) + 1.0
        valid = in_bounds & warped_known & (fb_err < 1.8) & (warped_hops <= max_hops)
        warped_img = cv2.remap(src_img, map_x, map_y, cv2.INTER_LINEAR, borderMode=cv2.BORDER_CONSTANT, borderValue=0)
        return warped_img, valid, warped_hops

    # 前向传播 (从较早干净帧向后搬运)
    fwd_imgs = [im.copy() for im in rois]
    fwd_known = [(m == 0) for m in hole_masks]
    fwd_hops = [np.where(m == 0, 0.0, 9999.0).astype(np.float32) for m in hole_masks]
    for i in range(1, n):
        w_img, w_valid, w_hops = step_warp(fwd_imgs[i - 1], fwd_known[i - 1], fwd_hops[i - 1], bwd_flows[i - 1], fwd_flows[i - 1])
        take = (~fwd_known[i]) & w_valid
        fwd_imgs[i][take] = w_img[take]
        fwd_known[i][take] = True
        fwd_hops[i][take] = w_hops[take]

    # 后向传播 (从较晚干净帧向前搬运)
    bwd_imgs = [im.copy() for im in rois]
    bwd_known = [(m == 0) for m in hole_masks]
    bwd_hops = [np.where(m == 0, 0.0, 9999.0).astype(np.float32) for m in hole_masks]
    for i in range(n - 2, -1, -1):
        w_img, w_valid, w_hops = step_warp(bwd_imgs[i + 1], bwd_known[i + 1], bwd_hops[i + 1], fwd_flows[i], bwd_flows[i])
        take = (~bwd_known[i]) & w_valid
        bwd_imgs[i][take] = w_img[take]
        bwd_known[i][take] = True
        bwd_hops[i][take] = w_hops[take]

    # 合并双向传播结果：跳数更小（离真实干净帧更近）的一侧优先，尽量减少累积模糊。
    out_imgs, rem_masks = [], []
    orig_hole_px = 0
    rem_hole_px = 0
    for i in range(n):
        base = rois[i].copy()
        orig_hole = hole_masks[i] > 0
        if not orig_hole.any():
            out_imgs.append(base)
            rem_masks.append(np.zeros((h, w), dtype=np.uint8))
            continue
        orig_hole_px += int(orig_hole.sum())
        has_f = fwd_known[i] & orig_hole
        has_b = bwd_known[i] & orig_hole
        choose_f = has_f & (~has_b | (fwd_hops[i] <= bwd_hops[i]))
        choose_b = has_b & ~choose_f
        base[choose_f] = fwd_imgs[i][choose_f]
        base[choose_b] = bwd_imgs[i][choose_b]
        still_hole = (orig_hole & ~(choose_f | choose_b)).astype(np.uint8)
        rem_hole_px += int(still_hole.sum())
        out_imgs.append(base)
        rem_masks.append(still_hole)

    coverage = 0.0 if orig_hole_px == 0 else (1.0 - rem_hole_px / orig_hole_px)
    return out_imgs, rem_masks, coverage


# build_comparison_sheet 输出原片与修复成片的等距抽帧对比图，便于模型单次 read_image 验收。
def build_comparison_sheet(orig_frames: list[np.ndarray], out_frames: list[np.ndarray], indices: list[int], out_path: str) -> None:
    if not indices:
        return
    picks = [indices[i] for i in np.linspace(0, len(indices) - 1, min(len(indices), 4), dtype=int)]
    top_tiles, bot_tiles = [], []
    for idx in picks:
        a = orig_frames[idx].copy()
        b = out_frames[idx].copy()
        cv2.putText(a, f"orig #{idx + 1}", (10, 28), cv2.FONT_HERSHEY_SIMPLEX, 0.75, (255, 255, 255), 2, cv2.LINE_AA)
        cv2.putText(b, f"edit #{idx + 1}", (10, 28), cv2.FONT_HERSHEY_SIMPLEX, 0.75, (110, 240, 150), 2, cv2.LINE_AA)
        top_tiles.append(a)
        bot_tiles.append(b)
    sheet = np.vstack([np.hstack(top_tiles), np.hstack(bot_tiles)])
    if sheet.shape[1] > 1600:
        scale = 1600.0 / sheet.shape[1]
        sheet = cv2.resize(sheet, (1600, max(1, int(round(sheet.shape[0] * scale)))), interpolation=cv2.INTER_AREA)
    os.makedirs(os.path.dirname(os.path.abspath(out_path)), exist_ok=True)
    cv2.imwrite(out_path, sheet, [cv2.IMWRITE_JPEG_QUALITY, 92])


# cmd_inpaint_image 使用预置 MI-GAN ONNX 对单张图像做局部擦除与羽化融合。
def cmd_inpaint_image(args) -> None:
    t0 = time.time()
    bgr = cv2.imread(args.input)
    if bgr is None:
        raise FileNotFoundError(f"cannot read input image: {args.input}")
    h, w = bgr.shape[:2]
    mask = dilate_mask(build_mask_from_args(args, w, h), args.dilate)
    session = load_migan_session(args.model)
    out = inpaint_migan_bgr(session, bgr, mask, args.feather)
    os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
    cv2.imwrite(args.out, out)
    print(json.dumps({
        "input": os.path.abspath(args.input),
        "output": os.path.abspath(args.out),
        "width": w,
        "height": h,
        "mask_pixels": int(mask.sum()),
        "elapsed_seconds": round(time.time() - t0, 2),
    }, ensure_ascii=False, indent=2))


# cmd_inpaint_video 对视频指定时段与区域执行去重帧、DIS 双向光流传播、MI-GAN 补残洞与 PyAV 原始 VFR PTS 无损音轨重封装。
def cmd_inpaint_video(args) -> None:
    t0 = time.time()
    in_container = av.open(args.input)
    vstream = in_container.streams.video[0]
    src_tb = vstream.time_base
    avg_rate = vstream.average_rate or Fraction(30, 1)
    has_audio = len(in_container.streams.audio) > 0

    frames: list[np.ndarray] = []
    pts_list: list[int] = []
    times: list[float] = []
    for frame in in_container.decode(video=0):
        pts = frame.pts if frame.pts is not None else len(pts_list)
        pts_list.append(pts)
        times.append(float(pts * src_tb))
        frames.append(frame.to_ndarray(format="bgr24"))
    in_container.close()
    if not frames:
        raise RuntimeError(f"no video frames decoded from {args.input}")

    n_total = len(frames)
    h, w = frames[0].shape[:2]
    start_s = parse_time(args.start) if args.start is not None else times[0]
    end_s = parse_time(args.end) if args.end is not None else times[-1]
    edit_indices = [i for i, ts in enumerate(times) if start_s - 1e-3 <= ts <= end_s + 1e-3]
    if not edit_indices:
        raise ValueError(f"no frames found in interval [{start_s}, {end_s}]")
    edit_start, edit_end = edit_indices[0], edit_indices[-1]

    region_mask = build_mask_from_args(args, w, h)
    mask_mode = "box_or_file"
    if args.auto_text_mask and not args.mask:
        auto = build_auto_text_mask(frames[edit_start:edit_end + 1], region_mask)
        if auto is not None:
            region_mask = auto
            mask_mode = "auto_text_tight"
    work_mask = dilate_mask(region_mask, args.dilate)

    # 在 [edit_start, edit_end] 前后扩展同镜头无字幕参考帧窗口，遇到镜头硬切立刻截断。
    ref_start = edit_start
    while ref_start > 0 and (times[edit_start] - times[ref_start - 1]) <= args.ref_pad:
        if float(np.abs(frames[ref_start].astype(np.float32) - frames[ref_start - 1].astype(np.float32)).mean()) > 35.0:
            break
        ref_start -= 1
    ref_end = edit_end
    while ref_end < n_total - 1 and (times[ref_end + 1] - times[edit_end]) <= args.ref_pad:
        if float(np.abs(frames[ref_end].astype(np.float32) - frames[ref_end + 1].astype(np.float32)).mean()) > 35.0:
            break
        ref_end += 1

    rx0, ry0, rx1, ry1 = compute_flow_roi(work_mask, w, h, args.flow_roi)
    roi_mask = work_mask[ry0:ry1, rx0:rx1]
    roi_valid = roi_mask == 0

    # 合并连续重复帧，减少录屏重复帧的冗余光流与模型推理并消除相邻帧抖动。
    unique_rois: list[np.ndarray] = []
    unique_masks: list[np.ndarray] = []
    unique_is_edit: list[bool] = []
    frame_to_unique: dict[int, int] = {}
    prev_roi = None
    prev_is_edit = None
    for idx in range(ref_start, ref_end + 1):
        roi = frames[idx][ry0:ry1, rx0:rx1]
        is_edit = edit_start <= idx <= edit_end
        is_dup = False
        if prev_roi is not None and is_edit == prev_is_edit and roi_valid.any():
            mae = float(np.abs(roi.astype(np.float32) - prev_roi.astype(np.float32)).mean(axis=-1)[roi_valid].mean())
            is_dup = mae < 0.45
        if not is_dup:
            unique_rois.append(roi)
            unique_masks.append(roi_mask if is_edit else np.zeros_like(roi_mask))
            unique_is_edit.append(is_edit)
            prev_roi = roi
            prev_is_edit = is_edit
        frame_to_unique[idx] = len(unique_rois) - 1

    flow_coverage = 0.0
    if not args.no_flow and len(unique_rois) > 1 and any(not e for e in unique_is_edit):
        prop_rois, rem_masks, flow_coverage = propagate_bidirectional_flow(unique_rois, unique_masks)
    else:
        prop_rois = [r.copy() for r in unique_rois]
        rem_masks = [m.copy() for m in unique_masks]

    # 对光流未覆盖到的残洞使用预置 MI-GAN ONNX 补全，再在羽化蒙版内融合回原图。
    session = load_migan_session(args.model) if any(m.any() for m in rem_masks) else None
    repaired_unique: dict[int, np.ndarray] = {}
    for u_idx, is_edit in enumerate(unique_is_edit):
        if not is_edit:
            continue
        filled = prop_rois[u_idx]
        if session is not None and rem_masks[u_idx].any():
            filled = inpaint_migan_bgr(session, filled, rem_masks[u_idx], feather=max(2, args.feather))
        repaired_unique[u_idx] = filled

    alpha_roi = roi_mask.astype(np.float32)
    if args.feather > 0:
        ksize = args.feather * 2 + 1
        alpha_roi = np.clip(cv2.GaussianBlur(alpha_roi, (ksize, ksize), max(0.8, args.feather * 0.5)), 0.0, 1.0)
    alpha_roi = alpha_roi[..., None]

    out_frames = list(frames)
    for idx in range(edit_start, edit_end + 1):
        u_idx = frame_to_unique[idx]
        orig = frames[idx]
        orig_roi = orig[ry0:ry1, rx0:rx1].astype(np.float32)
        blended = repaired_unique[u_idx].astype(np.float32) * alpha_roi + orig_roi * (1.0 - alpha_roi)
        comp = orig.copy()
        comp[ry0:ry1, rx0:rx1] = np.clip(np.round(blended), 0, 255).astype(np.uint8)
        out_frames[idx] = comp

    # 用 PyAV 按原流 time_base 和每帧原始 pts 精确重编码，保持 VFR 帧数与时间戳 1:1 对齐。
    out_abs = os.path.abspath(args.out)
    os.makedirs(os.path.dirname(out_abs), exist_ok=True)
    with tempfile.NamedTemporaryFile(suffix=".mp4", dir=os.path.dirname(out_abs), delete=False) as tmp:
        tmp_video = tmp.name
    try:
        enc_rate = Fraction(src_tb.denominator, src_tb.numerator) if src_tb.numerator == 1 and src_tb.denominator <= 90000 else Fraction(max(1, int(round(float(avg_rate)))), 1)
        out_c = av.open(tmp_video, mode="w")
        out_s = out_c.add_stream("libx264", rate=enc_rate)
        out_s.width = w
        out_s.height = h
        out_s.pix_fmt = "yuv420p"
        out_s.time_base = src_tb
        out_s.options = {"crf": str(args.crf), "preset": "medium"}
        for idx in range(n_total):
            vf = av.VideoFrame.from_ndarray(cv2.cvtColor(out_frames[idx], cv2.COLOR_BGR2RGB), format="rgb24")
            vf.pts = pts_list[idx]
            vf.time_base = src_tb
            for pkt in out_s.encode(vf):
                out_c.mux(pkt)
        for pkt in out_s.encode():
            out_c.mux(pkt)
        out_c.close()

        mux_cmd = ["ffmpeg", "-y", "-v", "error", "-i", tmp_video]
        if has_audio:
            mux_cmd += ["-i", args.input, "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "copy"]
        else:
            mux_cmd += ["-map", "0:v:0", "-c:v", "copy"]
        mux_cmd += ["-movflags", "+faststart", out_abs]
        subprocess.run(mux_cmd, check=True)
    finally:
        if os.path.exists(tmp_video):
            os.remove(tmp_video)

    preview_path = ""
    if args.preview:
        build_comparison_sheet(frames, out_frames, list(range(edit_start, edit_end + 1)), args.preview)
        preview_path = os.path.abspath(args.preview)

    print(json.dumps({
        "input": os.path.abspath(args.input),
        "output": out_abs,
        "bytes": os.path.getsize(out_abs),
        "width": w,
        "height": h,
        "total_frames": n_total,
        "edited_frame_range": [edit_start + 1, edit_end + 1],
        "edited_frames": edit_end - edit_start + 1,
        "unique_edited_frames": sum(1 for e in unique_is_edit if e),
        "unique_ref_frames": sum(1 for e in unique_is_edit if not e),
        "mask_mode": mask_mode,
        "mask_pixels": int(work_mask.sum()),
        "flow_fill_ratio": round(flow_coverage, 3),
        "preview": preview_path,
        "elapsed_seconds": round(time.time() - t0, 2),
    }, ensure_ascii=False, indent=2))


def main() -> None:
    parser = argparse.ArgumentParser(description="CPU-fast video/image subtitle and watermark erasing CLI.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_img = sub.add_parser("inpaint-image", help="Erase masked regions in a single image via MI-GAN ONNX.")
    p_img.add_argument("input", help="Input image path")
    p_img.add_argument("--out", required=True, help="Output image path")
    p_img.add_argument("--box", action="append", help="Region x,y,w,h (normalized 0..1 or pixels); repeatable")
    p_img.add_argument("--mask", help="Binary mask image path (white=erase)")
    p_img.add_argument("--dilate", type=int, default=5, help="Mask dilation radius in pixels (default 5)")
    p_img.add_argument("--feather", type=int, default=3, help="Boundary feather radius in pixels (default 3)")
    p_img.add_argument("--model", default=DEFAULT_MODEL_PATH, help="MI-GAN ONNX model path")
    p_img.set_defaults(func=cmd_inpaint_image)

    p_vid = sub.add_parser("inpaint-video", help="Erase subtitles/overlays in a video with DIS flow + MI-GAN ONNX and exact VFR remuxing.")
    p_vid.add_argument("input", help="Input video path")
    p_vid.add_argument("--out", required=True, help="Output MP4 path")
    p_vid.add_argument("--start", help="Start timestamp (seconds or MM:SS); defaults to start of video")
    p_vid.add_argument("--end", help="End timestamp (seconds or MM:SS); defaults to end of video")
    p_vid.add_argument("--box", action="append", help="Region x,y,w,h (normalized 0..1 or pixels); repeatable")
    p_vid.add_argument("--mask", help="Binary mask image path (white=erase)")
    p_vid.add_argument("--auto-text-mask", action="store_true", help="Refine --box into a tight static white+stroke subtitle mask across the edited interval")
    p_vid.add_argument("--dilate", type=int, default=5, help="Mask dilation radius in pixels (default 5)")
    p_vid.add_argument("--feather", type=int, default=3, help="Boundary feather radius in pixels (default 3)")
    p_vid.add_argument("--flow-roi", help="Optional optical-flow ROI x,y,w,h to exclude static UI overlays")
    p_vid.add_argument("--ref-pad", type=float, default=1.5, help="Clean reference seconds before/after interval for flow propagation (default 1.5)")
    p_vid.add_argument("--no-flow", action="store_true", help="Disable optical-flow propagation and run MI-GAN per unique frame")
    p_vid.add_argument("--crf", type=int, default=14, help="x264 CRF quality (default 14)")
    p_vid.add_argument("--preview", help="Optional output path for a before/after comparison grid JPEG")
    p_vid.add_argument("--model", default=DEFAULT_MODEL_PATH, help="MI-GAN ONNX model path")
    p_vid.set_defaults(func=cmd_inpaint_video)

    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
