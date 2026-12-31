#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
生成知乎文章封面图（1200x675，16:9）—— 开阳 Mizar · repo_map 篇
用法: python3 scripts/gen_zhihu_cover_repomap.py [输出路径]
默认输出 docs/zhihu-repomap-cover.png

依赖: Pillow + numpy，中文字体 Noto Sans CJK (SC)。
"""
import sys, os, math, random
import numpy as np
from PIL import Image, ImageDraw, ImageFont, ImageFilter

W, H = 1200, 675
OUT = sys.argv[1] if len(sys.argv) > 1 else "docs/zhihu-repomap-cover.png"

BOLD = "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc"
REG = "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"
SC_BOLD, SC_REG = 2, 3  # ttc 子字体序号：Noto Sans CJK SC


def font(path, size, index):
    return ImageFont.truetype(path, size, index=index)


def fb(size):
    return font(BOLD, size, SC_BOLD)


def fr(size):
    return font(REG, size, SC_REG)


# ---------------------------------------------------------------- 背景
def background():
    yy, xx = np.mgrid[0:H, 0:W].astype(np.float32)
    u, v = xx / W, yy / H
    # 斜向线性渐变 #060c1c -> #040814
    t = np.clip(0.72 * u + 0.28 * v, 0, 1)[..., None]
    base = np.array([6, 12, 28], np.float32) * (1 - t) + np.array([4, 8, 20], np.float32) * t

    def glow(cx, cy, rx, ry, color, strength):
        d = ((xx - cx) / rx) ** 2 + ((yy - cy) / ry) ** 2
        a = np.exp(-d * 2.2) * strength
        return a[..., None], np.array(color, np.float32)

    for cx, cy, rx, ry, col, s in [
        (0.78 * W, 0.30 * H, 620, 430, (80, 120, 255), 0.30),
        (0.12 * W, 0.90 * H, 520, 380, (0, 190, 190), 0.16),
        (0.48 * W, -0.06 * H, 460, 300, (140, 90, 255), 0.20),
    ]:
        a, c = glow(cx, cy, rx, ry, col, s)
        base = base * (1 - a) + c * a

    # 轻微暗角
    vig = 1.0 - 0.30 * (((u - 0.5) * 2) ** 2 + ((v - 0.5) * 2) ** 2) ** 1.3
    base = base * np.clip(vig, 0.55, 1.0)[..., None]
    return Image.fromarray(np.clip(base, 0, 255).astype(np.uint8), "RGB").convert("RGBA")


def stars_layer():
    rng = random.Random(20261229)
    lay = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    d = ImageDraw.Draw(lay)
    for _ in range(150):
        x, y = rng.uniform(0, W), rng.uniform(0, H)
        r = rng.uniform(0.55, 1.65)
        a = int(rng.uniform(70, 190))
        d.ellipse([x - r, y - r, x + r, y + r], fill=(207, 224, 255, a))
    return lay.filter(ImageFilter.GaussianBlur(0.4))


# ---------------------------------------------------------------- 工具
def glow_dot(size, radius, inner, mid, blur=14):
    """返回一张带径向光晕的正方形图层 (RGBA, size x size)"""
    n = size
    img = Image.new("RGBA", (n, n), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    c = n // 2
    for k, (rr, col) in enumerate(radius):
        d.ellipse([c - rr, c - rr, c + rr, c + rr], fill=col)
    return img.filter(ImageFilter.GaussianBlur(blur))


def paste_centered(base, lay, cx, cy):
    base.alpha_composite(lay, (int(cx - lay.width / 2), int(cy - lay.height / 2)))


def text_w(draw, s, f, spacing=0):
    if not spacing:
        return draw.textlength(s, font=f)
    return sum(draw.textlength(ch, font=f) for ch in s) + spacing * (len(s) - 1)


def draw_spaced(draw, x, y, s, f, fill, spacing=0):
    if not spacing:
        draw.text((x, y), s, font=f, fill=fill)
        return
    cx = x
    for ch in s:
        draw.text((cx, y), ch, font=f, fill=fill)
        cx += draw.textlength(ch, font=f) + spacing


def gradient_text(base, xy, s, f, stops, glow_color=None):
    """带水平渐变 + 外发光的文字"""
    probe = ImageDraw.Draw(base)
    w = int(text_w(probe, s, f)) + 8
    asc, desc = f.getmetrics()
    h = asc + desc
    mask = Image.new("L", (w, h), 0)
    ImageDraw.Draw(mask).text((0, 0), s, font=f, fill=255)

    grad = np.zeros((h, w, 4), np.float32)
    xs = np.linspace(0, 1, w)
    stops = sorted(stops, key=lambda t: t[0])
    for ch in range(3):
        grad[..., ch] = np.interp(xs, [p[0] for p in stops], [p[1][ch] for p in stops])[None, :]
    grad[..., 3] = 255
    grad_img = Image.fromarray(grad.astype(np.uint8), "RGBA")

    if glow_color:
        gl = Image.new("RGBA", (w, h), glow_color + (0,))
        gl.putalpha(mask.point(lambda v: int(v * 0.55)))
        gl = gl.filter(ImageFilter.GaussianBlur(16))
        base.alpha_composite(gl, (int(xy[0] - 16), int(xy[1] - 16)))
        # 用全尺寸画布再叠一次以获得更宽的晕
        pad = 40
        big = Image.new("RGBA", (w + pad * 2, h + pad * 2), glow_color + (0,))
        m2 = Image.new("L", (w + pad * 2, h + pad * 2), 0)
        m2.paste(mask, (pad, pad))
        big.putalpha(m2.point(lambda v: int(v * 0.45)).filter(ImageFilter.GaussianBlur(28)))
        base.alpha_composite(big, (int(xy[0] - pad), int(xy[1] - pad)))

    base.alpha_composite(Image.composite(grad_img, Image.new("RGBA", (w, h), (0, 0, 0, 0)), mask),
                         (int(xy[0]), int(xy[1])))
    return w


def pill(base, x, y, text, f, pad_x, pad_y, fill, outline, text_color, dot=None):
    d = ImageDraw.Draw(base)
    tw = text_w(d, text, f)
    asc, desc = f.getmetrics()
    h = asc + desc + pad_y * 2 - 4
    lead = 26 if dot else 0
    w = tw + pad_x * 2 + lead
    d.rounded_rectangle([x, y, x + w, y + h], radius=h / 2, fill=fill,
                        outline=outline, width=1 if outline else 0)
    tx = x + pad_x
    if dot:
        cy = y + h / 2
        d.ellipse([tx, cy - 4, tx + 8, cy + 4], fill=dot)
        tx += lead
    d.text((tx, y + pad_y - 6), text, font=f, fill=text_color)
    return w, h


# ---------------------------------------------------------------- 星图
# 北斗七星（按画布坐标）：天枢 天璇 天玑 天权 玉衡 开阳 瑶光
BIG_DIPPER = [
    ("天枢", 960, 470), ("天璇", 838, 434), ("天玑", 852, 306), ("天权", 976, 328),
    ("玉衡", 918, 218), ("开阳", 806, 246), ("瑶光", 672, 282),
]
ALCOR = ("辅", 748, 190)  # 伴星


def constellation(base):
    d = ImageDraw.Draw(base)
    pts = {n: (x, y) for n, x, y in BIG_DIPPER}
    # 连线：斗勺（天枢-天璇-天玑-天权）+ 斗柄（天权-玉衡-开阳-瑶光）
    for a, b in [("天枢", "天璇"), ("天璇", "天玑"), ("天玑", "天权"),
                 ("天权", "玉衡"), ("玉衡", "开阳"), ("开阳", "瑶光")]:
        d.line([pts[a], pts[b]], fill=(127, 176, 255, 96), width=2)
    # 双星连线（开阳 ↔ 辅）
    d.line([pts["开阳"], (ALCOR[1], ALCOR[2])], fill=(127, 212, 255, 110), width=1)

    # 普通星
    for n, x, y in BIG_DIPPER:
        if n == "开阳":
            continue
        paste_centered(base, glow_dot(90, [(9, (255, 255, 255, 150)), (5, (255, 255, 255, 220))], None, 12), x, y)
        d.ellipse([x - 1.1, y - 1.1, x + 1.1, y + 1.1], fill=(234, 243, 255, 255))

    # 开阳：大光晕 + 十字星芒
    x, y = pts["开阳"]
    halo = glow_dot(320, [(70, (74, 168, 255, 120)), (34, (158, 232, 255, 190))], None, 46)
    paste_centered(base, halo, x, y)
    for (x1, y1, x2, y2) in [(x, y - 62, x, y - 22), (x, y + 22, x, y + 62),
                             (x - 62, y, x - 22, y), (x + 22, y, x + 62, y)]:
        ImageDraw.Draw(base).line([(x1, y1), (x2, y2)], fill=(191, 240, 255, 210), width=2)
    ImageDraw.Draw(base).ellipse([x - 7, y - 7, x + 7, y + 7], fill=(255, 255, 255, 255))

    # 辅（伴星）
    ax, ay = ALCOR[1], ALCOR[2]
    paste_centered(base, glow_dot(110, [(11, (255, 255, 255, 130)), (5, (217, 242, 255, 200))], None, 14), ax, ay)
    ImageDraw.Draw(base).ellipse([ax - 3, ay - 3, ax + 3, ay + 3], fill=(217, 242, 255, 255))

    f = fb(19)
    ImageDraw.Draw(base).text((ax - 46, ay - 40), "辅", font=f, fill=(127, 212, 255, 255))
    ImageDraw.Draw(base).text((x - 68, y + 78), "开阳 Mizar", font=fb(20), fill=(169, 200, 255, 255))
    ImageDraw.Draw(base).text((x - 46, y + 108), "主星 · Go 核心", font=fr(15), fill=(111, 134, 184, 255))
    ImageDraw.Draw(base).text((ax - 104, ay - 76), "辅星 · 插件 / 技能 / MCP", font=fr(15), fill=(111, 134, 184, 255))


# ---------------------------------------------------------------- 主流程
def main():
    img = background()
    img.alpha_composite(stars_layer())
    constellation(img)

    d = ImageDraw.Draw(img)
    X = 74

    # 顶部小标签
    pill(img, X, 96, "开阳 Mizar · repo_map", fr(19), 17, 9,
         fill=(70, 140, 255, 28), outline=(120, 200, 255, 96),
         text_color=(143, 215, 255, 255), dot=(79, 214, 255, 255))

    # 主标题：开阳（渐变 + 发光）
    gradient_text(img, (X - 6, 140), "仓库地图", fb(94),
                  [(0.0, (255, 255, 255)), (0.42, (168, 216, 255)),
                   (0.72, (111, 168, 255)), (1.0, (185, 140, 255))],
                  glow_color=(120, 170, 255))

    # 拉丁名
    d = ImageDraw.Draw(img)
    draw_spaced(d, X + 4, 278, "REPO MAP", fb(28), (127, 147, 196, 255), spacing=12)

    # 分隔短线
    rule = Image.new("RGBA", (84, 5), (0, 0, 0, 0))
    rd = ImageDraw.Draw(rule)
    for i in range(84):
        a = int(255 * (1 - i / 84) ** 0.8)
        rd.line([(i, 0), (i, 4)], fill=(120, 190, 255, a))
    img.alpha_composite(rule, (X, 340))
    d = ImageDraw.Draw(img)

    # 主卖点两行
    f_lead = fb(37)
    y1 = 356
    x = X
    d.text((x, y1), "给 AI Agent 的", font=f_lead, fill=(242, 246, 255, 255))
    x += text_w(d, "给 AI Agent 的", f_lead)
    d.text((x, y1), "符号级", font=f_lead, fill=(95, 208, 255, 255))
    d.text((X, y1 + 52), "仓库地图", font=f_lead, fill=(242, 246, 255, 255))
    x2 = X + text_w(d, "仓库地图", f_lead) + 12
    d.text((x2, y1 + 52), "500 token 定位到函数", font=fb(27), fill=(160, 196, 255, 255))

    # 特性标签（流式排布）
    tags = [("785 文件 / 6400 符号", True), ("只做签名 + 行号", False),
            ("token 预算截断", False), ("不引 tree-sitter", False), ("不做 call graph", False),
            ("人和模型同一份地图", False)]
    f_tag = fb(19)
    ty, tx = 485, X
    max_x = 640
    for text, hot in tags:
        tw = text_w(d, text, f_tag) + 36
        if tx + tw > max_x and tx > X:
            tx = X
            ty += 46
        if hot:
            pill(img, tx, ty, text, f_tag, 18, 9,
                 fill=(110, 231, 255, 255), outline=None, text_color=(10, 18, 36, 255))
        else:
            pill(img, tx, ty, text, f_tag, 18, 9,
                 fill=(90, 140, 255, 33), outline=(120, 170, 255, 72),
                 text_color=(188, 212, 255, 255))
        d = ImageDraw.Draw(img)
        tx += tw + 11

    # 页脚
    d = ImageDraw.Draw(img)
    fy = ty + 62
    d.text((X, fy), "AST 压缩 · 词法 IDF 打分 · 测试文件降权 · 只重算变更文件", font=fr(19), fill=(130, 150, 194, 255))
    d.text((X, fy + 30), "github.com/icefairy/mizar_agent", font=fb(20), fill=(201, 220, 255, 255))

    # 右上版本角标
    d.rounded_rectangle([W - 210, 36, W - 56, 74], radius=8,
                        fill=(10, 18, 38, 140), outline=(120, 170, 255, 56), width=1)
    d.text((W - 194, 43), "v1.0.6 · AGPL v3", font=fr(17), fill=(123, 141, 184, 255))

    out = Image.composite(img, Image.new("RGBA", (W, H), (6, 11, 24, 255)), img.split()[3])
    out = out.convert("RGB")
    out.save(OUT, "PNG", optimize=True)
    print("saved:", OUT, out.size)


if __name__ == "__main__":
    main()
