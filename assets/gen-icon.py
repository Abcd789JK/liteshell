#!/usr/bin/env python3
"""按 icon.svg 的规格生成 PNG 各尺寸和 Windows .ico（需要 Pillow）。

造型（>L 提示符版）：墨绿圆角底 #123B2C、薄荷绿 > 提示符 #7FD1A8、
黄色 L #F2C14E，两个符号同高同基线、线宽 112。
改造型先改 icon.svg，再同步这里的坐标，然后重跑本脚本。
"""
from pathlib import Path

from PIL import Image, ImageDraw

HERE = Path(__file__).resolve().parent
SS = 4  # 超采样倍数，抗锯齿


def stroke(d, pts, k, color, w=96):
    """折线描边：线段 + 圆头/圆角接头，和 SVG 的 round cap/join 对齐。"""
    pts = [(x * k, y * k) for x, y in pts]
    width = round(w * k)
    d.line(pts, fill=color, width=width, joint="curve")
    for x, y in pts:
        d.ellipse([x - width / 2, y - width / 2, x + width / 2, y + width / 2],
                  fill=color)


def draw(size):
    s = size * SS
    k = s / 1024
    im = Image.new("RGBA", (s, s), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    d.rounded_rectangle([64 * k, 64 * k, 960 * k, 960 * k],
                        radius=200 * k, fill=(18, 59, 44, 255))
    stroke(d, [(255, 355), (435, 512), (255, 669)], k, (127, 209, 168, 255), 112)
    stroke(d, [(595, 355), (595, 669), (765, 669)], k, (242, 193, 78, 255), 112)
    return im.resize((size, size), Image.LANCZOS)


def main():
    master = draw(1024)
    master.save(HERE / "icon.png")  # mygo.json 的 icon 指向它
    sizes = [512, 256, 128, 64, 48, 32, 16]
    imgs = {}
    for size in sizes:
        imgs[size] = draw(size)
        imgs[size].save(HERE / f"icon-{size}.png")
    master.save(HERE / "icon.ico",
                sizes=[(s, s) for s in (256, 128, 64, 48, 32, 24, 16)])
    print("已生成 icon.png、icon-{}.png、icon.ico".format("/".join(map(str, sizes))))


if __name__ == "__main__":
    main()
