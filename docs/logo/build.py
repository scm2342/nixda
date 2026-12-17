"""The logo of nixda (docs/logo/README.md): the empty set and the lambda. "nix da" is German for "nothing there".

The ring is the empty set (with no builds, nixda runs no machines). The orange lambda (Nix) breaks through it: its
long leg is the slash of the empty set. The word mark is "nixda!" ("nixda!" is also German for "nope!").

Usage: build.py <directory of the Inter font> <output directory>. nix/logo.nix runs it.
"""

import math
import os
import sys

from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.ttLib import TTCollection, TTFont

BLUE = "#3f6fb5"
ORANGE = "#f08c2e"
INK = "#1d2b3a"
WHITE = "#ffffff"

S60, C60 = math.sin(math.radians(60)), math.cos(math.radians(60))
R, W, T = 100, 26, 30  # the ring: radius (centre line) and width; the width of the lambda legs
BEYOND, GAP = 26, 7  # how far the legs go past the ring; the gap where a leg crosses the ring


def bar(x0, y0, x1, y1, t):
    """A bar along (x0,y0)-(x1,y1) with horizontal ends, t wide (at a right angle to the bar)."""
    h = t / S60 / 2
    return f"{x0-h:.2f},{y0:.2f} {x0+h:.2f},{y0:.2f} {x1+h:.2f},{y1:.2f} {x1-h:.2f},{y1:.2f}"


def icon(uid):
    """The icon, centred on (0,0); it fits into a circle of the radius R + W/2 + BEYOND."""
    n = R + W / 2 + BEYOND
    long_leg = bar(-n * C60, -n * S60, n * C60, n * S60, T)
    # the short leg starts on the axis of the long leg (no notch at the joint) and goes down to the left
    sy0 = -T * 0.25
    sx0 = sy0 * C60 / S60
    short_leg = bar(sx0, sy0, -n * C60, n * S60, T * 26 / 30)
    # The gaps in the ring are a mask, so that the background shows through (also on dark backgrounds).
    return (
        f'<defs><mask id="gap{uid}" maskUnits="userSpaceOnUse" x="-200" y="-200" width="400" height="400">'
        f'<rect x="-200" y="-200" width="400" height="400" fill="white"/>'
        f'<polygon points="{long_leg}" fill="black" stroke="black" stroke-width="{2*GAP}"/>'
        f'<polygon points="{short_leg}" fill="black" stroke="black" stroke-width="{2*GAP}"/>'
        f"</mask></defs>"
        f'<circle r="{R}" fill="none" stroke="{BLUE}" stroke-width="{W}" mask="url(#gap{uid})"/>'
        f'<polygon points="{long_leg}" fill="{ORANGE}"/>'
        f'<polygon points="{short_leg}" fill="{ORANGE}"/>'
    )


def load_bold(directory):
    """Inter Bold: a static Bold file, or the variable font at the weight 700."""
    files = []
    for root, _, names in os.walk(directory):
        for name in names:
            if name.lower().endswith((".ttf", ".otf", ".ttc")) and "italic" not in name.lower():
                files.append(os.path.join(root, name))
    static = [f for f in files if os.path.basename(f).lower() in ("inter-bold.ttf", "inter-bold.otf")]
    if static:
        return TTFont(static[0])
    for f in sorted(files):
        fonts = TTCollection(f).fonts if f.lower().endswith(".ttc") else [TTFont(f)]
        for font in fonts:
            if "fvar" in font:
                from fontTools.varLib.instancer import instantiateVariableFont

                return instantiateVariableFont(font, {"wght": 700})
            if font["OS/2"].usWeightClass == 700:
                return font
    sys.exit(f"no Inter Bold in {directory}: {files}")


def text(font, x, y, size, parts, tracking=-2):
    """The text as paths: parts is a list of (string, colour)."""
    upm = font["head"].unitsPerEm
    cmap = font.getBestCmap()
    glyphs = font.getGlyphSet()
    hmtx = font["hmtx"]
    k = size / upm
    out = []
    for s, colour in parts:
        for ch in s:
            name = cmap[ord(ch)]
            pen = SVGPathPen(glyphs)
            glyphs[name].draw(pen)
            out.append(
                f'<path transform="translate({x:.2f},{y:.2f}) scale({k:.5f},{-k:.5f})" fill="{colour}" '
                f'd="{pen.getCommands()}"/>'
            )
            x += hmtx[name][0] * k + tracking
    return "".join(out), x


def svg(w, h, body, bg=None):
    rect = f'<rect width="{w}" height="{h}" fill="{bg}"/>' if bg else ""
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}">'
        f"{rect}{body}</svg>\n"
    )


def main():
    font_dir, out = sys.argv[1], sys.argv[2]
    font = load_bold(font_dir)
    half = R + W / 2 + BEYOND
    with open(os.path.join(out, "nixda-icon.svg"), "w") as f:
        f.write(svg(2 * half, 2 * half, f'<g transform="translate({half},{half})">{icon("i")}</g>'))
    for name, ink, bg in (("nixda-logo.svg", INK, None), ("nixda-logo-dark.svg", WHITE, INK)):
        scale = 0.62
        words, end = text(font, 215, 150, 120, [("nix", ink), ("da", BLUE), ("!", ORANGE)])
        body = f'<g transform="translate(110,110) scale({scale})">{icon(name)}</g>{words}'
        with open(os.path.join(out, name), "w") as f:
            f.write(svg(round(end + 30), 220, body, bg))


if __name__ == "__main__":
    main()
