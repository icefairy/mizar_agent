#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
生成知乎文章封面图（1200x675，16:9）—— 开阳 Mizar · A2A 篇
用法: /usr/bin/python3 scripts/gen_zhihu_cover_a2a.py [输出路径]
默认输出 docs/zhihu-a2a-cover.png

依赖: Pillow + numpy，中文字体 Noto Sans CJK (SC)。
（可对比 scripts/gen_zhihu_cover_repomap.py 的同款版式）
"""
import sys, random
import numpy as np
from PIL import Image, ImageDraw, ImageFont, ImageFilter

W, H = 1200, 675
OUT = sys.argv[1] if len(sys.argv) > 1 else "docs/zhihu-a2a-cover.png"

BOLD = "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc"
REG = "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"
SC_BOLD, SC_REG = 2, 3


def fb(size):
    return ImageFont.truetype(BOLD, size, index=SC_BOLD)


def fr(size):
    return ImageFont.truetype(REG, size, index=SC_REG)


# ---------------------------------------------------------------- 背景
def background():
    yy, xx = np.mgrid[0:H, 0:W].astype(np.float32)
    u, v = xx / W, yy / H
    t = np.clip(0.72 * u + 0.28 * v, 0, 1)[..., None]
    base = np.array([6, 12, 28], np.float32) * (1 - t) + np.array([4, 8, 20], np.float32) * t

    def glow(cx, cy, rx, ry, color, strength):
        d = ((xx - cx) / rx) ** 2 + ((yy - cy) / ry) ** 2
        a = np.exp(-d * 2.2) * strength
        return a[..., None], np.array(color, np.float32)

    for cx, cy, rx, ry, col, s in [
        (0.80 * W, 0.26 * H, 620, 430, (80, 120, 255), 0.30),
        (0.10 * W, 0.92 * H, 520, 380, (0, 190, 190), 0.16),
        (0.46 * W, -0.06 * H, 460, 300, (140, 90, 255), 0.20),
    ]:
        a, c = glow(cx, cy, rx, ry, col, s)
        base = base * (1 - a) + c * a

    vig = 1.0 - 0.30 * (((u - 0.5) * 2) ** 2 + ((v - 0.5) * 2) ** 2) ** 1.3
    base = base * np.clip(vig, 0.55, 1.0)[..., None]
    return Image.fromarray(np.clip(base, 0, 255).astype(np.uint8), "RGB").convert("RGBA")


def stars_layer():
    rng = random.Random(20261231)
    lay = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    d = ImageDraw.Draw(lay)
    for _ in range(150):
        x, y = rng.uniform(0, W), rng.uniform(0, H)
        r = rng.uniform(0.55, 1.65)
        a = int(rng.uniform(70, 190))
        d.ellipse([x - r, y - r, x + r, y + r], fill=(207, 224, 255, a))
    return lay.filter(ImageFilter.GaussianBlur(0.4))


def glow_dot(size, radius, blur=14):
    n = size
    img = Image.new("RGBA", (n, n), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    c = n // 2
    for rr, col in radius:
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
        pad = 40
        big = Image.new("RGBA", (w + pad * 2, h + pad * 2), glow_color + (0,))
        m2 = Image.new("L", (w + pad * 2, h + pad * 2), 0)
        m2.paste(mask, (pad, pad))
        big.putalpha(m2.point(lambda v: int(v * 0.45)).filter(ImageFilter.GaussianBlur(28)))
        base.alpha_composite(big, (int(xy[0] - pad), int(xy[1] - pad)))

    base.alpha_composite(
        Image.composite(grad_img, Image.new("RGBA", (w, h), (0, 0, 0, 0)), mask), (int(xy[0]), int(xy[1]))
    )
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


# ---------------------------------------------------------------- 右上角：三个节点互联的网络图
NODES = [
    ("dev", 900, 300, (110, 231, 255)),
    ("jragent", 1082, 214, (168, 140, 255)),
    ("novel", 1072, 400, (95, 208, 255)),
    ("default", 900, 470, (120, 255, 220)),
]


def net_graph(base):
    d = ImageDraw.Draw(base)
    pts = [(x, y) for _, x, y, _ in NODES]
    # 全连接（画成虚线感：细线 + 低透明度）
    for i in range(len(pts)):
        for j in range(i + 1, len(pts)):
            d.line([pts[i], pts[j]], fill=(120, 170, 255, 70), width=2)

    # 中心：UDP 7801 的小标记
    cx = sum(p[0] for p in pts) / len(pts)
    cy = sum(p[1] for p in pts) / len(pts)
    paste_centered(base, glow_dot(220, [(52, (74, 168, 255, 90)), (26, (158, 232, 255, 150))], 40), cx, cy)

    for (name, x, y, col) in NODES:
        paste_centered(base, glow_dot(140, [(16, col + (170,)), (7, (255, 255, 255, 235))], 16), x, y)
        ImageDraw.Draw(base).ellipse([x - 5, y - 5, x + 5, y + 5], fill=(255, 255, 255, 255))
        f = fb(17)
        dd = ImageDraw.Draw(base)
        tw = text_w(dd, name, f)
        dd.text((x - tw / 2, y + 20), name, font=f, fill=(178, 205, 255, 255))

    # 中心标签
    dd = ImageDraw.Draw(base)
    lab = "UDP 7801"
    f = fb(18)
    tw = text_w(dd, lab, f)
    dd.text((cx - tw / 2, cy - 12), lab, font=f, fill=(160, 220, 255, 255))


# ---------------------------------------------------------------- 主流程
def main():
    img = background()
    img.alpha_composite(stars_layer())
    net_graph(img)

    X = 74
    pill(img, X, 96, "开阳 Mizar · A2A", fr(19), 17, 9,
         fill=(70, 140, 255, 28), outline=(120, 200, 255, 96),
         text_color=(143, 215, 255, 255), dot=(79, 214, 255, 255))

    gradient_text(img, (X - 6, 140), "智能体团", fb(94),
                  [(0.0, (255, 255, 255)), (0.42, (168, 216, 255)),
                   (0.72, (111, 168, 255)), (1.0, (185, 140, 255))],
                  glow_color=(120, 170, 255))

    d = ImageDraw.Draw(img)
    draw_spaced(d, X + 4, 278, "A2A · AGENT TO AGENT", fb(24), (127, 147, 196, 255), spacing=8)

    rule = Image.new("RGBA", (84, 5), (0, 0, 0, 0))
    rd = ImageDraw.Draw(rule)
    for i in range(84):
        a = int(255 * (1 - i / 84) ** 0.8)
        rd.line([(i, 0), (i, 4)], fill=(120, 190, 255, a))
    img.alpha_composite(rule, (X, 330))

    d = ImageDraw.Draw(img)
    f_lead = fb(36)
    y1 = 348
    x = X
    d.text((x, y1), "让 AI 们在", font=f_lead, fill=(242, 246, 255, 255))
    x += text_w(d, "让 AI 们在", f_lead)
    d.text((x, y1), "局域网里", font=f_lead, fill=(95, 208, 255, 255))
    d.text((X, y1 + 52), "互相串门", font=f_lead, fill=(242, 246, 255, 255))
    x2 = X + text_w(d, "互相串门", f_lead) + 14
    d.text((x2, y1 + 62), "不用中心服务", font=fb(26), fill=(160, 196, 255, 255))

    tags = [("UDP 组播自发现", True), ("Ed25519 签名 + 人工配对", False),
            ("mode=auto 自动干活", False), ("黑名单 / 频控", False),
            ("工具即 A2A", False), ("单二进制零依赖", False)]
    f_tag = fb(19)
    ty, tx = 478, X
    max_x = 620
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

    d = ImageDraw.Draw(img)
    fy = ty + 62
    d.text((X, fy), "配对才认人 · 消息先进收件箱 · 你点头才交给 AI", font=fr(19), fill=(130, 150, 194, 255))
    d.text((X, fy + 30), "gitee.com/icefairy/mizar", font=fb(20), fill=(201, 220, 255, 255))

    d.rounded_rectangle([W - 210, 36, W - 56, 74], radius=8,
                        fill=(10, 18, 38, 140), outline=(120, 170, 255, 56), width=1)
    d.text((W - 194, 43), "v1.0.8 · AGPL v3", font=fr(17), fill=(123, 141, 184, 255))

    out = Image.composite(img, Image.new("RGBA", (W, H), (6, 11, 24, 255)), img.split()[3]).convert("RGB")
    out.save(OUT, "PNG", optimize=True)
    print("saved:", OUT, out.size)


if __name__ == "__main__":
    main()
