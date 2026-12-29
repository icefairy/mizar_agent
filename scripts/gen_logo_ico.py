#!/usr/bin/env python3
"""docs/logo.svg → docs/logo.ico（Windows exe / 窗口图标）。

为什么这样实现：
  本机没有 rsvg-convert / inkscape / ImageMagick，也没有 cairosvg；能正确渲染
  SVG（渐变 / filter / clipPath / 圆角裁剪）的现成渲染器只有 Chrome，所以先用
  Chrome headless 把 SVG 渲成透明 1024 PNG，再用 Pillow 缩成多尺寸 ICO
  （Windows 图标要 16/32/48/64/128/256 各一份，任务栏/资源管理器/高分屏各取所需）。

用法：
  python3 scripts/gen_logo_ico.py                     # docs/logo.svg → docs/logo.ico
  python3 scripts/gen_logo_ico.py --svg x.svg --out y.ico

之后用 rsrc 把 ico 编进 Windows 资源（见 Makefile 的 icon 目标 / cmd/mizar/*.syso）。
"""
import argparse
import os
import shutil
import subprocess
import sys
import tempfile

SIZES = [256, 128, 64, 48, 32, 16]

CHROME_CANDIDATES = [
    "google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
    r"C:\Program Files\Google\Chrome\Application\chrome.exe",
    r"C:\Program Files (x86)\Google\Chrome\Application\chrome.exe",
]


def find_chrome() -> str:
    for c in CHROME_CANDIDATES:
        p = shutil.which(c) or (c if os.path.exists(c) else None)
        if p:
            return p
    sys.exit("!! 找不到 Chrome/Chromium，无法渲染 SVG（可用 --chrome 指定路径）")


def render_svg_to_png(svg: str, out_png: str, size: int, chrome: str) -> None:
    svg_abs = os.path.abspath(svg).replace("\\", "/")
    html = (
        '<html><body style="margin:0;background:transparent">'
        f'<img src="file:///{svg_abs}" style="width:{size}px;height:{size}px;display:block">'
        "</body></html>"
    )
    with tempfile.TemporaryDirectory() as td:
        page = os.path.join(td, "page.html")
        with open(page, "w", encoding="utf-8") as f:
            f.write(html)
        cmd = [
            chrome, "--headless=new", "--no-sandbox", "--disable-gpu",
            "--hide-scrollbars", "--allow-file-access-from-files",
            "--default-background-color=00000000",
            f"--window-size={size},{size}",
            f"--screenshot={os.path.abspath(out_png)}",
            "file:///" + page.replace("\\", "/"),
        ]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
        if not os.path.exists(out_png):
            sys.exit("!! Chrome 渲染失败:\n" + (r.stderr or r.stdout)[-800:])


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--svg", default="docs/logo.svg")
    ap.add_argument("--out", default="docs/logo.ico")
    ap.add_argument("--chrome", default="")
    a = ap.parse_args()

    chrome = a.chrome or find_chrome()
    try:
        from PIL import Image
    except ImportError:
        sys.exit("!! 需要 Pillow：pip install --quiet pillow")

    with tempfile.TemporaryDirectory() as td:
        png = os.path.join(td, "logo1024.png")
        render_svg_to_png(a.svg, png, 1024, chrome)
        img = Image.open(png).convert("RGBA")
        img.save(a.out, format="ICO", sizes=[(s, s) for s in SIZES])
    print(f"✓ {a.out}（{os.path.getsize(a.out)} bytes，尺寸: {SIZES}）")


if __name__ == "__main__":
    main()
