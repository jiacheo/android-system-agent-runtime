#!/usr/bin/env python3
"""Assemble the capability demo from the emulator recordings made by demo.py.

  python3 make_video.py DEMO_DIR            -> DEMO_DIR/sar-demo.mp4 and DEMO_DIR/sar-demo.gif

DEMO_DIR holds segments.json and seg-NN.webm. Each segment is shown at 1920x1080: the phone screen (rounded) on
the left, and the step number, an English title and a Chinese subtitle with a short explanation on the right.
Waiting parts are sped up and marked as such. Title and closing cards are rendered as still segments.
Needs ffmpeg and Pillow.
"""
import json
import os
import subprocess
import sys

from PIL import Image, ImageDraw, ImageFont

W, H = 1920, 1080
PHONE_H = 960
BG_TOP, BG_BOTTOM = (16, 20, 34), (34, 40, 64)
ACCENT = (166, 196, 255)
FONT_EN = "/System/Library/Fonts/HelveticaNeue.ttc"
FONT_ZH = "/Library/Fonts/Arial Unicode.ttf"


def font(path, size, index=0):
    try:
        return ImageFont.truetype(path, size, index=index)
    except OSError:
        return ImageFont.truetype("/System/Library/Fonts/Helvetica.ttc", size)


def wrap(draw, text, f, width):
    out = []
    for para in text.split("\n"):
        line = ""
        cjk = any(ord(c) >= 0x2E80 for c in para)
        units = list(para) if cjk else para.split(" ")
        sep = "" if cjk else " "
        for u in units:
            cand = (line + sep + u) if line else u
            if draw.textlength(cand, font=f) <= width:
                line = cand
            else:
                out.append(line)
                line = u
        out.append(line)
    return out


def background():
    img = Image.new("RGB", (W, H))
    d = ImageDraw.Draw(img)
    for y in range(H):
        t = y / H
        d.line([(0, y), (W, y)], fill=tuple(int(a + (b - a) * t) for a, b in zip(BG_TOP, BG_BOTTOM)))
    return img


def caption_card(seg, idx, total, phone_w):
    img = background()
    d = ImageDraw.Draw(img)
    x0 = 160 + phone_w + 120
    width = W - x0 - 140
    y = 210
    d.text((x0, y), "STEP %d / %d" % (idx, total), font=font(FONT_EN, 30, 1), fill=ACCENT)
    y += 64
    for line in wrap(d, seg["title"], font(FONT_EN, 58, 1), width):
        d.text((x0, y), line, font=font(FONT_EN, 58, 1), fill=(255, 255, 255))
        y += 70
    y += 6
    for line in wrap(d, seg.get("zh", ""), font(FONT_ZH, 40), width):
        d.text((x0, y), line, font=font(FONT_ZH, 40), fill=(220, 226, 245))
        y += 54
    y += 30
    for line in wrap(d, seg.get("text", ""), font(FONT_EN, 32), width):
        d.text((x0, y), line, font=font(FONT_EN, 32), fill=(190, 198, 222))
        y += 44
    if seg.get("speed", 1) > 1:
        tag = "▶▶ %d× speed" % seg["speed"]
        f = font(FONT_ZH, 28)
        tw = d.textlength(tag, font=f)
        d.rounded_rectangle([x0, H - 170, x0 + tw + 40, H - 120], radius=25, fill=(60, 70, 110))
        d.text((x0 + 20, H - 164), tag, font=f, fill=ACCENT)
    d.text((W - 520, H - 70), "SkyBot · System Agent Runtime · Android 14", font=font(FONT_EN, 24), fill=(120, 130, 160))
    return img


def still_card(title, zh, lines):
    img = background()
    d = ImageDraw.Draw(img)
    y = 180
    d.text((160, y), title, font=font(FONT_EN, 76, 1), fill=(255, 255, 255))
    y += 104
    d.text((160, y), zh, font=font(FONT_ZH, 46), fill=ACCENT)
    y += 100
    for en, cn in lines:
        d.ellipse([160, y + 16, 176, y + 32], fill=ACCENT)
        d.text((200, y), en, font=font(FONT_EN, 36), fill=(235, 238, 248))
        d.text((200, y + 46), cn, font=font(FONT_ZH, 28), fill=(170, 180, 210))
        y += 104
    return img


def mask(w, h, r):
    m = Image.new("L", (w, h), 0)
    ImageDraw.Draw(m).rounded_rectangle([0, 0, w - 1, h - 1], radius=r, fill=255)
    return m


def run(cmd):
    subprocess.run(cmd, check=True)


def main():
    d = sys.argv[1]
    meta = json.load(open(os.path.join(d, "segments.json")))
    work = os.path.join(d, "work")
    os.makedirs(work, exist_ok=True)
    phone_w = int(round(PHONE_H * meta.get("width", 1080) / meta.get("height", 2340) / 2) * 2)
    mask(phone_w, PHONE_H, 44).save(os.path.join(work, "mask.png"))
    parts = []

    def still(name, img, secs):
        png = os.path.join(work, name + ".png")
        img.save(png)
        mp4 = os.path.join(work, name + ".mp4")
        run(["ffmpeg", "-v", "error", "-y", "-loop", "1", "-framerate", "30", "-i", png, "-t", str(secs),
             "-vf", "format=yuv420p", "-an", "-c:v", "libx264", "-crf", "20", "-preset", "veryfast", mp4])
        parts.append(mp4)

    still("intro", still_card(meta["intro"]["title"], meta["intro"]["zh"], meta["intro"]["lines"]), 7)
    segs = meta["segments"]
    for i, seg in enumerate(segs, 1):
        src = os.path.join(d, seg["file"])
        bg = os.path.join(work, "bg-%02d.png" % i)
        caption_card(seg, i, len(segs), phone_w).save(bg)
        out = os.path.join(work, "seg-%02d.mp4" % i)
        speed = seg.get("speed", 1)
        trim = []
        if seg.get("start"):
            trim += ["-ss", str(seg["start"])]
        if seg.get("end"):
            trim += ["-to", str(seg["end"])]
        y = (H - PHONE_H) // 2
        src_len = float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", src],
                                       capture_output=True, text=True, check=True).stdout.strip())
        length = ((seg.get("end") or src_len) - (seg.get("start") or 0)) / speed  # looped stills never end on their own
        fc = ("[1:v]setpts=PTS/{sp},fps=30,scale={pw}:{ph},format=rgba[v];[2:v]format=gray[m];[v][m]alphamerge[vm];"
              "[0:v][vm]overlay=160:{y},format=yuv420p[out]").format(sp=speed, pw=phone_w, ph=PHONE_H, y=y)
        run(["ffmpeg", "-v", "error", "-y", "-loop", "1", "-framerate", "30", "-i", bg] + trim + ["-i", src,
             "-loop", "1", "-framerate", "30", "-i", os.path.join(work, "mask.png"), "-filter_complex", fc,
             "-map", "[out]", "-t", "%.3f" % length, "-an", "-c:v", "libx264", "-crf", "20", "-preset", "veryfast", out])
        parts.append(out)
        print("segment", i, seg["title"], flush=True)
    still("outro", still_card(meta["outro"]["title"], meta["outro"]["zh"], meta["outro"]["lines"]), 9)

    lst = os.path.join(work, "list.txt")
    with open(lst, "w") as f:
        for p in parts:
            f.write("file '%s'\n" % p)
    mp4 = os.path.join(d, "sar-demo.mp4")
    run(["ffmpeg", "-v", "error", "-y", "-f", "concat", "-safe", "0", "-i", lst, "-c:v", "libx264", "-crf", "21",
         "-preset", "medium", "-movflags", "+faststart", "-an", mp4])
    # GIF: same cut, smaller and faster, with a palette for clean colors.
    gif = os.path.join(d, "sar-demo.gif")
    pal = os.path.join(work, "palette.png")
    vf = "setpts=PTS/%s,fps=8,scale=960:-1:flags=lanczos" % meta.get("gif_speed", 2)
    run(["ffmpeg", "-v", "error", "-y", "-i", mp4, "-vf", vf + ",palettegen=max_colors=128:stats_mode=diff", pal])
    run(["ffmpeg", "-v", "error", "-y", "-i", mp4, "-i", pal, "-lavfi", vf + "[x];[x][1:v]paletteuse=dither=bayer:bayer_scale=4:diff_mode=rectangle", gif])
    print(mp4)
    print(gif)


if __name__ == "__main__":
    main()
