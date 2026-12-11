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
