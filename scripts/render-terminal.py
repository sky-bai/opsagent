#!/usr/bin/env python3
"""Render the offline slow-case demonstration from a trusted local CLI.

From the repository root with Go dependencies cached, Python 3.9+ and Pillow 10+:
    GOPROXY=off GOWORK=off go build -mod=readonly -o ./opsagent ./cmd/opsagent
    python3 scripts/render-terminal.py ./opsagent

Fonts: Menlo + Hiragino Sans GB on macOS, DejaVu Sans Mono + Noto Sans CJK
on Linux. Font metrics and rasterization can vary across platforms.
"""
import argparse
import json
from pathlib import Path
import re
import subprocess

from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parents[1]
COMMAND = "./opsagent -case slow"
WIDTH, HEIGHT = 1280, 788
BG, PANEL, BORDER = "#0b1929", "#11253a", "#244056"
WHITE, BODY, MUTED = "#f0f7ff", "#d4e1eb", "#93adc2"
MINT, AMBER, BLUE = "#50e1be", "#ffbd66", "#91c8ff"


def fonts():
    menlo = Path("/System/Library/Fonts/Menlo.ttc")
    if menlo.exists():
        cjk = str(menlo.with_name("Hiragino Sans GB.ttc"))
        return (str(menlo), 0), (str(menlo), 1), (cjk, 0), (cjk, 2)
    return (("DejaVuSansMono.ttf", 0), ("DejaVuSansMono-Bold.ttf", 0),
            ("NotoSansCJK-Regular.ttc", 2), ("NotoSansCJK-Bold.ttc", 2))


def capture(exe):
    def run(*args):
        return subprocess.check_output([exe, "-case", "slow", *args],
                                       encoding="utf-8", timeout=10)
    lines = run().splitlines()
    report = json.loads(run("-json"))
    evidence = report["evidence"]
    if (len(lines) != 14 or [e["tool"] for e in evidence] != ["api", "host", "logs", "db", "sql"]
            or report["findings"][0]["sources"] != ["db", "sql"]):
        raise ValueError("The slow report changed. Check line timing and captions.")
    api, _, _, db, sql = [item["values"] for item in evidence]
    captions = [
        ("API latency · P95", f"{api['previous_p95_ms']} → {api['p95_ms']:,} ms"),
        ("Pool in use", f"{db['in_use']} / {db['capacity']}"),
        ("Slow queries", f"{sql['previous_count']} → {sql['count']}"),
        ("Verify next", "DB waits + slow SQL"),
    ]
    return lines, captions


def render(exe):
    lines, captions = capture(exe)
    faces = fonts()
    cache = {}

    def text(x, y, value, size=24, color=BODY, bold=False):
        for part in re.findall(r"[ -~]+|[^ -~]+", value):
            face = int(bold) + (2 if ord(part[0]) > 127 else 0)
            if (face, size) not in cache:
                path, index = faces[face]
                cache[face, size] = ImageFont.truetype(path, size, index)
            font = cache[face, size]
            draw.text((x, y), part, font=font, anchor="ls", fill=color)
            x += round(font.getlength(part))
        if x > WIDTH - 25:
            raise ValueError(f"Text extends beyond the terminal: {value}")
        return x

    screen = Image.new("RGB", (WIDTH, HEIGHT), BG)
    draw = ImageDraw.Draw(screen)
    draw.rectangle((0, 0, WIDTH, 62), fill=PANEL)
    for x, color in zip((45, 74, 103), ("#fb857f", AMBER, MINT)):
        draw.ellipse((x - 8, 23, x + 8, 39), fill=color)
    text(515, 39, "OpsAgent / terminal", 21, WHITE, True)
    text(1040, 39, "OFFLINE REPLAY", 21, MINT)
    draw.line((0, 62, WIDTH, 62), fill=BORDER)
    draw.line((0, 652, WIDTH, 652), fill=BORDER)
    draw.rectangle((0, 653, WIDTH, HEIGHT), fill=PANEL)

    def caption(i):
        x = (43, 380, 647, 900)[i]
        label, value = captions[i]
        text(x, 700, label, 21, MUTED)
        text(x, 748, value, (30, 30, 30, 27)[i], (AMBER, WHITE, WHITE, MINT)[i], True)

    for x in (343, 610, 864):
        draw.line((x, 681, x, 758), fill=BORDER, width=2)
    text(42, 114, "$", 30, MINT, True)
    states = []

    def frame(ms, cursor=None):
        image = screen.copy()
        if cursor:
            x, y = cursor
            ImageDraw.Draw(image).rectangle((x, y - 22, x + 12, y + 3), fill=MINT)
        states.append((image, ms))

    frame(220, (80, 114))
    x = 80
    for char in COMMAND:
        x = text(x, 114, char, 28, WHITE, True)
        frame(230 if char == " " else 70, (x + 2, 114))
    frame(230)
    y = 171
    for i, line in enumerate(lines):
        if not line:
            y += 16
            continue
        if i in (4, 11):
            text(42, y, line, 24, MINT, True)
        elif i in (0, 1, 2):
            text(42, y, line, 23, (WHITE, MUTED, AMBER)[i])
        else:
            x = 42
            for part in re.split(r"(\[[^\]]+\]|(?<![a-zA-Z0-9])\d+(?:\.\d+)?(?:ms|%)?(?![a-zA-Z]))", line):
                if not part:
                    continue
                tool = part.startswith("[")
                metric = part[0].isdigit() and x != 42
                color = BLUE if tool else AMBER if metric else BODY
                x = text(x, y, part, 24, color, tool or metric)
        if i in (5, 8, 9, 13):
            caption({5: 0, 8: 1, 9: 2, 13: 3}[i])
        frame(530 if 5 <= i <= 9 else 250)
        y += 37
    # Start on the full report so paused previews remain useful.
    palette = screen.quantize(colors=160, dither=Image.Dither.NONE)
    frames = [palette]
    durations = [1800]
    for image, ms in states[:-1]:
        frames.append(image.quantize(palette=palette, dither=Image.Dither.NONE))
        durations.append(ms)
    frames.append(palette.copy())
    durations.append(4600)
    target = ROOT / "docs/assets/terminal.gif"
    target.parent.mkdir(parents=True, exist_ok=True)
    frames[0].save(target, save_all=True, append_images=frames[1:], duration=durations,
                   loop=0, disposal=1, optimize=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path, help="trusted, locally built OpsAgent executable")
    render(parser.parse_args().cli.resolve(strict=True))
