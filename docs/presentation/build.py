#!/usr/bin/env python3
"""Generate the nixda concept presentation.

This file is the source of the presentation. Do not edit nixda.odp by hand:
change this file and run ./build.sh. The text follows ASD-STE100 (ADR-0003).
"""
import sys

from pptx import Presentation
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE
from pptx.enum.text import MSO_ANCHOR, PP_ALIGN
from pptx.oxml.ns import qn
from pptx.util import Emu, Inches, Pt

DATE = "2026-12-26"
FONT = "Liberation Sans"
MONO = "Liberation Mono"

NAVY = RGBColor(0x1B, 0x26, 0x3B)
TEAL = RGBColor(0x52, 0x77, 0xC3)  # the accent: Nix blue
TEAL_LIGHT = RGBColor(0xDD, 0xE6, 0xF6)
SAND = RGBColor(0x7E, 0xBA, 0xE4)  # the light Nix blue: kickers on the dark header
SAND_LIGHT = RGBColor(0xFB, 0xF1, 0xD9)
AMBER = RGBColor(0xE9, 0xC4, 0x6A)
GREEN = RGBColor(0x2A, 0x9D, 0x8F)
GREEN_LIGHT = RGBColor(0xD8, 0xEF, 0xEC)
CORAL = RGBColor(0xE7, 0x6F, 0x51)
CORAL_LIGHT = RGBColor(0xFB, 0xE2, 0xDB)
GREY = RGBColor(0x5C, 0x67, 0x77)
GREY_LIGHT = RGBColor(0xEE, 0xF0, 0xF3)
WHITE = RGBColor(0xFF, 0xFF, 0xFF)
INK = RGBColor(0x22, 0x22, 0x22)

W, H = Inches(13.333), Inches(7.5)
MARGIN = Inches(0.6)
BODY_TOP = Inches(1.45)

prs = Presentation()
prs.slide_width, prs.slide_height = W, H
# The document properties (the template of python-pptx has its own author).
prs.core_properties.author = "nixda"
prs.core_properties.last_modified_by = "nixda"
prs.core_properties.title = "nixda"
BLANK = prs.slide_layouts[6]
_slide_no = 0


# ---------------------------------------------------------------- helpers

def style_run(run, size, color=INK, bold=False, font=FONT):
    run.font.name = font
    run.font.size = Pt(size)
    run.font.bold = bold
    run.font.color.rgb = color


def set_bullet(p, level, char):
    ppr = p._p.get_or_add_pPr()
    indent = Emu(Inches(0.28 + 0.32 * level))
    ppr.set("marL", str(indent))
    ppr.set("indent", str(-Emu(Inches(0.26))))
    for tag in ("a:buNone", "a:buChar", "a:buAutoNum"):
        for el in ppr.findall(qn(tag)):
            ppr.remove(el)
    bu = ppr.makeelement(qn("a:buChar"), {"char": char})
    ppr.append(bu)


def add_text(slide, left, top, width, height, items, size=18, color=INK,
             bullets=True, anchor=MSO_ANCHOR.TOP, align=PP_ALIGN.LEFT, spacing=6):
    """items: list of str or (level, str). A str that starts with '!' is bold."""
    box = slide.shapes.add_textbox(left, top, width, height)
    tf = box.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = anchor
    tf.margin_left = tf.margin_right = Inches(0.05)
    first = True
    for item in items:
        level, text = item if isinstance(item, tuple) else (0, item)
        bold = text.startswith("!")
        text = text.lstrip("!")
        first_para = first
        p = tf.paragraphs[0] if first else tf.add_paragraph()
        first = False
        p.alignment = align
        p.space_after = Pt(spacing)
        if bullets and text and bold:
            p.space_before = Pt(0 if first_para else 8)
        elif bullets and text:
            set_bullet(p, level, "•" if level == 0 else "–")
        run = p.add_run()
        run.text = text
        style_run(run, size - 2 * level, color, bold)
    return box


def header(slide, title, kicker=None):
    bar = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, 0, W, Inches(1.1))
    bar.fill.solid()
    bar.fill.fore_color.rgb = NAVY
    bar.line.fill.background()
    accent = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, Inches(1.1), W, Inches(0.06))
    accent.fill.solid()
    accent.fill.fore_color.rgb = TEAL
    accent.line.fill.background()
    add_text(slide, MARGIN, Inches(0.18), W - 2 * MARGIN, Inches(0.8), [title],
             size=30, color=WHITE, bullets=False, anchor=MSO_ANCHOR.MIDDLE)
    if kicker:
        add_text(slide, W - Inches(4.6), Inches(0.18), Inches(4.0), Inches(0.8), [kicker],
                 size=14, color=SAND, bullets=False, anchor=MSO_ANCHOR.MIDDLE, align=PP_ALIGN.RIGHT)


def footer(slide):
    global _slide_no
    _slide_no += 1
    add_text(slide, MARGIN, H - Inches(0.45), Inches(8), Inches(0.3),
             [f"nixda – {DATE}"], size=10, color=GREY, bullets=False)
    add_text(slide, W - MARGIN - Inches(1), H - Inches(0.45), Inches(1), Inches(0.3),
             [str(_slide_no)], size=10, color=GREY, bullets=False, align=PP_ALIGN.RIGHT)


def new_slide(title, kicker=None):
    s = prs.slides.add_slide(BLANK)
    header(s, title, kicker)
    footer(s)
    return s


def box(slide, left, top, width, height, lines, fill=TEAL_LIGHT, line=TEAL, size=14,
        color=INK, shape=MSO_SHAPE.ROUNDED_RECTANGLE, bold_first=True, align=PP_ALIGN.CENTER):
    shp = slide.shapes.add_shape(shape, left, top, width, height)
    shp.fill.solid()
    shp.fill.fore_color.rgb = fill
    shp.line.color.rgb = line
    shp.line.width = Pt(1.25)
    if shape == MSO_SHAPE.ROUNDED_RECTANGLE:
        shp.adjustments[0] = 0.08
    tf = shp.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = MSO_ANCHOR.MIDDLE
    tf.margin_left = tf.margin_right = Inches(0.08)
    for i, text in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        p.alignment = align
        run = p.add_run()
        run.text = text
        style_run(run, size if i == 0 else size - 2, color, bold=(bold_first and i == 0))
    return shp


def arrow(slide, x1, y1, x2, y2, color=GREY, both=False, width=1.75):
    # A freeform line, not a connector: LibreOffice turns pptx connectors into elbow connectors.
    fb = slide.shapes.build_freeform(int(x1), int(y1), scale=1.0)
    fb.add_line_segments([(int(x2), int(y2))], close=False)
    c = fb.convert_to_shape()
    c.fill.background()
    c.line.color.rgb = color
    c.line.width = Pt(width)
    ln = c.line._get_or_add_ln()
    ln.append(ln.makeelement(qn("a:tailEnd"), {"type": "triangle"}))
    if both:
        ln.append(ln.makeelement(qn("a:headEnd"), {"type": "triangle"}))
    return c


def table(slide, left, top, width, header_row, rows, col_widths, size=13, row_h=0.42,
          header_fill=NAVY, zebra=GREY_LIGHT, highlight=None):
    """highlight: dict row_index -> fill color."""
    n_rows, n_cols = len(rows) + 1, len(header_row)
    shp = slide.shapes.add_table(n_rows, n_cols, left, top, width, Inches(row_h * n_rows))
    tbl = shp.table
    total = sum(col_widths)
    for i, cw in enumerate(col_widths):
        tbl.columns[i].width = Emu(int(width * cw / total))
    for r in range(n_rows):
        tbl.rows[r].height = Inches(row_h)
        for c in range(n_cols):
            cell = tbl.cell(r, c)
            text = header_row[c] if r == 0 else rows[r - 1][c]
            cell.margin_left = cell.margin_right = Inches(0.08)
            cell.margin_top = cell.margin_bottom = Inches(0.04)
            cell.vertical_anchor = MSO_ANCHOR.MIDDLE
            tf = cell.text_frame
            tf.word_wrap = True
            tf.paragraphs[0].text = ""
            run = tf.paragraphs[0].add_run()
            bold = r == 0 or text.startswith("!")
            run.text = text.lstrip("!")
            style_run(run, size, WHITE if r == 0 else INK, bold=bold)
            cell.fill.solid()
            if r == 0:
                cell.fill.fore_color.rgb = header_fill
            elif highlight and (r - 1) in highlight:
                cell.fill.fore_color.rgb = highlight[r - 1]
            else:
                cell.fill.fore_color.rgb = zebra if r % 2 == 0 else WHITE
    return tbl


def code(slide, left, top, width, height, lines, size=12):
    """A code block: monospace text on a light background."""
    shp = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, left, top, width, height)
    shp.fill.solid()
    shp.fill.fore_color.rgb = GREY_LIGHT
    shp.line.color.rgb = GREY
    shp.line.width = Pt(0.75)
    tf = shp.text_frame
    tf.word_wrap = True
    tf.vertical_anchor = MSO_ANCHOR.TOP
    tf.margin_left = tf.margin_right = Inches(0.12)
    tf.margin_top = Inches(0.08)
    for i, text in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        p.alignment = PP_ALIGN.LEFT
        p.space_after = Pt(1)
        run = p.add_run()
        run.text = text
        style_run(run, size, GREY if text.startswith("#") else INK, font=MONO)
    return shp


def callout(slide, left, top, width, height, title, text, fill=SAND_LIGHT, line=AMBER, size=15):
    shp = box(slide, left, top, width, height, [title, text], fill=fill, line=line, size=size,
              align=PP_ALIGN.LEFT)
    return shp


I = Inches


def label(slide, left, top, width, text, size=12, color=GREY, align=PP_ALIGN.CENTER):
    return add_text(slide, left, top, width, I(0.35), [text], size=size, color=color, bullets=False, align=align)


# ---------------------------------------------------------------- slides

# 1 Title
s = prs.slides.add_slide(BLANK)
bg = s.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, 0, W, H)
bg.fill.solid()
bg.fill.fore_color.rgb = NAVY
bg.line.fill.background()
band = s.shapes.add_shape(MSO_SHAPE.RECTANGLE, 0, I(4.55), W, I(0.08))
band.fill.solid()
band.fill.fore_color.rgb = TEAL
band.line.fill.background()
add_text(s, MARGIN, I(2.0), W - 2 * MARGIN, I(1.4), ["nixda"], size=60, color=WHITE, bullets=False)
add_text(s, MARGIN, I(3.3), W - 2 * MARGIN, I(1.0),
         ["A Nix remote builder and store that runs the builds on cloud VMs – only while there are builds"],
         size=24, color=SAND, bullets=False)
add_text(s, MARGIN, I(4.9), W - 2 * MARGIN, I(1.4),
         ["Concept and architecture",
          f"Status: Phase 1 done (the core with static workers, VM tests); AWS next – {DATE}",
          "\"nix da\" (German): \"nothing there\" – with no builds, nixda runs no machines"],
         size=18, color=WHITE, bullets=False)
_slide_no += 1

# 2 Problem
s = new_slide("The problem", "Why nixda")
add_text(s, MARGIN, BODY_TOP, I(7.4), I(5.2), [
    "!Large Nix builds need much CPU, memory and time.",
    "Examples: a full system closure, a compiler, many NixOS VM tests.",
    "A laptop or a small server is too slow for them.",
    "A large build machine that runs all the time costs much money and does nothing most of the time.",
    "!nixbuild.net solves this as a service.",
    "nixda does the same on the cloud account of the operator: own cost control, own region, own data.",
    "NixOS VM tests need /dev/kvm. Normal cloud VMs do not have it.",
], size=19)
callout(s, I(8.4), BODY_TOP + I(0.2), I(4.3), I(4.6),
        "nixda gives:",
        "• builds with the normal Nix client\n• workers only while there are builds\n"
        "• spot instances: lower cost\n• nested KVM: NixOS VM tests in the cloud\n"
        "• the results stay as a signed cache",
        fill=TEAL_LIGHT, line=TEAL, size=18)

# 3 Goals and non-goals
s = new_slide("Goals and non-goals", "plan 01")
add_text(s, MARGIN, BODY_TOP, I(6.3), I(5.4), [
    "!Goals",
    "Only standard Nix settings on the client (G1)",
    "Two modes: remote store and remote builder (G2)",
    "Results stay on the coordinator, signed, as a substituter (G3)",
    "Start on demand, from 0 to a fixed maximum for each pool; stop after an idle time (G4, G5)",
    "AWS EC2 m8i spot instances with nested KVM (G6)",
    "Workers are NixOS systems that nixda controls (G7)",
    "No VM runs without control – also when the coordinator fails (G8)",
    "A spot interruption does not fail a build (G9)",
], size=16)
add_text(s, I(7.2), BODY_TOP, I(5.5), I(5.4), [
    "!Not in the first releases",
    "A public multi-tenant service: accounts, billing, isolation between users that do not trust each other "
    "(IDEA-0002)",
    "Automatic sizing from metrics or forecasts",
    "Other providers than AWS (IDEA-0001)",
    "aarch64-linux and darwin workers (IDEA-0003)",
    "A web GUI",
], size=16, color=GREY)

# 4 Priorities
s = new_slide("Design priorities", "ADR-0002")
pri = [("1", "Cost safety and integrity", "No VM runs without control. Each result comes from a worker of nixda "
        "or from a trusted substituter.", CORAL_LIGHT, CORAL),
       ("2", "Ease of use", "Standard Nix settings on the client. A short setup for the operator.", TEAL_LIGHT, TEAL),
       ("3", "Speed", "Start time of a worker, throughput of builds and transfers.", GREEN_LIGHT, GREEN),
       ("4", "All other properties", "", GREY_LIGHT, GREY)]
for i, (n, t, d, f, l) in enumerate(pri):
    y = BODY_TOP + I(0.1 + 1.05 * i)
    box(s, MARGIN, y, I(0.9), I(0.85), [n], fill=l, line=l, size=28, color=WHITE)
    box(s, MARGIN + I(1.1), y, I(11.0), I(0.85), [t, d] if d else [t], fill=f, line=l, size=18,
        align=PP_ALIGN.LEFT)
add_text(s, MARGIN, I(5.8), W - 2 * MARGIN, I(1.0), [
    "When two priorities conflict, the default is the higher one, and the operator can select the other one. "
    "Example: no ready workers by default (cost); minWorkers > 0 is possible (speed)."], size=15, color=GREY,
    bullets=False)

# 5 The view of the user
s = new_slide("The view of the user", "ease of use – plan 01 §5")
label(s, MARGIN, BODY_TOP - I(0.05), I(6), "Remote store: the build runs completely in nixda", 14, INK,
      PP_ALIGN.LEFT)
code(s, MARGIN, BODY_TOP + I(0.3), I(12.1), I(0.75), [
    "nix build --store ssh-ng://nixda@nixda.example.org --eval-store auto \\",
    "  .#checks.x86_64-linux.my-vm-test"], size=14)
label(s, MARGIN, BODY_TOP + I(1.2), I(8), "Remote builder: the local daemon sends the builds to nixda", 14, INK,
      PP_ALIGN.LEFT)
code(s, MARGIN, BODY_TOP + I(1.55), I(12.1), I(1.0), [
    "# /etc/nix/nix.conf of the client",
    "builders = ssh-ng://nixda@nixda.example.org x86_64-linux - 64 1 kvm,nixos-test,big-parallel,benchmark",
    "builders-use-substitutes = true"], size=14)
label(s, MARGIN, BODY_TOP + I(2.7), I(8), "Substituter: the results of earlier builds, also of other users", 14,
      INK, PP_ALIGN.LEFT)
code(s, MARGIN, BODY_TOP + I(3.05), I(12.1), I(0.75), [
    "extra-substituters = https://cache.nixda.example.org",
    "extra-trusted-public-keys = nixda.example.org-1:…"], size=14)
callout(s, MARGIN, BODY_TOP + I(4.05), I(12.1), I(1.0), "No plugin, no nixda binary on the client.",
        "The user needs an SSH key entry from the operator. The user is not a trusted user of nixda (spike S-4).",
        size=15)

# 6 Architecture overview
s = new_slide("Architecture overview", "plan 02 §1 – ADR-0007")
# client column
box(s, MARGIN, I(2.0), I(2.3), I(1.2), ["User", "nix build --store …", "or builders = …"], size=15)
box(s, MARGIN, I(4.2), I(2.3), I(1.0), ["User / CI", "substituter (HTTP)"], size=15)
# coordinator frame
frame = s.shapes.add_shape(MSO_SHAPE.ROUNDED_RECTANGLE, I(3.5), I(1.4), I(5.4), I(5.3))
frame.adjustments[0] = 0.04
frame.fill.solid()
frame.fill.fore_color.rgb = GREY_LIGHT
frame.line.color.rgb = NAVY
frame.line.width = Pt(1.5)
label(s, I(3.5), I(1.45), I(5.4), "Coordinator (NixOS, EC2 on-demand)", 14, NAVY)
box(s, I(3.8), I(1.95), I(2.2), I(0.75), ["sshd", "user nixda, not trusted"], size=13)
box(s, I(6.4), I(1.95), I(2.2), I(0.75), ["nix-daemon", "max-jobs = 0"], size=13)
box(s, I(6.4), I(3.05), I(2.2), I(0.75), ["/nix/store", "cache, signed"], fill=SAND_LIGHT, line=AMBER, size=13)
box(s, I(3.8), I(3.05), I(2.2), I(0.75), ["harmonia", "HTTP binary cache"], size=13)
box(s, I(6.4), I(4.15), I(2.2), I(0.85), ["nixda build-hook", "decides; then", "nix __build-remote"],
    fill=TEAL, line=TEAL, size=13, color=WHITE)
box(s, I(3.8), I(4.15), I(2.2), I(2.25), ["nixda serve", "pool manager", "scheduler", "provider (AWS)",
                                          "worker monitor", "watchdog", "metrics"],
    fill=TEAL, line=TEAL, size=13, color=WHITE)
label(s, I(6.4), I(5.05), I(2.2), "↔ nixda serve: unix socket", 11)
# workers
for i in range(3):
    y = I(1.9 + 1.25 * i)
    box(s, I(10.3), y, I(2.4), I(1.0), [f"Worker {i + 1}", "NixOS, nix-daemon,", "/dev/kvm (nested)"],
        fill=GREEN_LIGHT, line=GREEN, size=13)
label(s, I(10.3), I(5.65), I(2.4), "EC2 m8i spot, 0 … N", 13, GREEN)
box(s, I(10.3), I(6.0), I(2.4), I(0.6), ["EC2 API"], fill=WHITE, line=GREY, size=13)
# arrows
arrow(s, MARGIN + I(2.3), I(2.5), I(3.8), I(2.33))
label(s, MARGIN + I(2.3), I(2.55), I(0.9), "ssh-ng", 11)
arrow(s, I(3.8), I(3.43), MARGIN + I(2.3), I(4.6))
arrow(s, I(6.0), I(2.33), I(6.4), I(2.33))
arrow(s, I(7.5), I(2.7), I(7.5), I(3.05), both=True)
arrow(s, I(7.5), I(3.8), I(7.5), I(4.15))
arrow(s, I(6.4), I(4.6), I(6.0), I(4.6), both=True)
arrow(s, I(8.6), I(4.5), I(10.3), I(2.4))
arrow(s, I(8.6), I(4.6), I(10.3), I(3.65))
arrow(s, I(8.6), I(4.7), I(10.3), I(4.9))
label(s, I(8.6), I(4.75), I(1.7), "ssh-ng", 11)
arrow(s, I(6.0), I(6.25), I(10.3), I(6.3))
label(s, I(8.9), I(6.3), I(1.4), "launch, terminate", 11)

# 7 Components
s = new_slide("Components", "plan 02 §2")
table(s, MARGIN, BODY_TOP, W - 2 * MARGIN, ["Component", "Task"], [
    ["!Coordinator", "One NixOS host (NixOS module services.nixda): sshd for the users, nix-daemon, harmonia, "
                     "nixda serve, the signing key, a garbage collection with a size limit."],
    ["!nix-daemon", "The Nix store and the protocol. max-jobs = 0: it builds nothing itself. It asks the build hook "
                    "for each derivation."],
    ["!nixda build-hook", "Decides postpone / accept / decline with the daemon. For accept: starts nix __build-remote "
                          "for the chosen worker (ADR-0010), then signs the outputs."],
    ["!nixda serve", "Pool manager, scheduler, provider, worker monitor, watchdog, API (unix socket), metrics. "
                     "No database: the tags in the cloud are the source of truth."],
    ["!Worker", "A disposable NixOS VM: nix-daemon, sshd only for the coordinator, nixda worker (boot data, "
                "dead-man check, spot notices), nftables. No cloud credentials."],
    ["!Provider", "A small Go interface: Launch, Terminate, List, Events. First: aws. For tests: static "
                  "(fixed hosts)."],
], [2.2, 9.8], size=14, row_h=0.78)

# 8 The path of a build
s = new_slide("The path of a build (remote store mode)", "plan 02 §3.1")
steps = [
    ("1", "Copy", "The client evaluates locally and copies the .drv files and sources (ssh-ng, not trusted)."),
    ("2", "BuildPaths", "nix-daemon substitutes what it can, and asks the build hook for each other derivation."),
    ("3", "Postpone", "No free slot: nixda starts a worker. The hook answers postpone; the daemon asks again "
                      "after 5 s."),
    ("4", "Accept", "A slot is free: the hook starts build-remote for this worker. The worker gets inputs from "
                    "cache.nixos.org when possible."),
    ("5", "Build", "The worker builds in the sandbox (with /dev/kvm for VM tests)."),
    ("6", "Back", "build-remote copies the outputs to the coordinator. The hook signs them."),
    ("7", "Result", "The outputs stay on the coordinator: nix copy --from, or substitute through HTTP."),
]
for i, (n, t, d) in enumerate(steps):
    y = BODY_TOP + I(0.05 + 0.73 * i)
    box(s, MARGIN, y, I(0.6), I(0.6), [n], fill=TEAL, line=TEAL, size=18, color=WHITE,
        shape=MSO_SHAPE.OVAL)
    box(s, MARGIN + I(0.8), y, I(1.7), I(0.6), [t], fill=TEAL_LIGHT, line=TEAL, size=15)
    add_text(s, MARGIN + I(2.7), y + I(0.05), I(9.4), I(0.6), [d], size=15, bullets=False,
             anchor=MSO_ANCHOR.MIDDLE)

# 9 The build hook
s = new_slide("The build hook: a decision proxy", "ADR-0007, ADR-0010 – spike S-4")
code(s, MARGIN, BODY_TOP, I(5.6), I(3.3), [
    "# nix-daemon → hook (Nix wire format)",
    "settings: (1, name, value)* 0",
    "\"try\" amWilling system drvPath features",
    "",
    "# hook → nix-daemon (stderr)",
    "# postpone          (a worker starts)",
    "# accept",
    "ssh-ng://<worker>",
    "# decline-permanently (no pool fits)",
    "",
    "# after accept: inputs, wanted outputs",
    "# exit 0 + valid outputs = success",
], size=13)
add_text(s, I(6.6), BODY_TOP, I(6.1), I(5.4), [
    "!nixda decides – Nix transfers",
    "The hook answers postpone and decline itself.",
    "For accept, it starts nix __build-remote with only the chosen worker in builders, and replays the settings "
    "and the try message.",
    "Nix then does the transfers, the trust rules, the CA outputs and the output locks.",
    "!Why not an own transfer?",
    "The daemon holds the locks of the output paths while the hook runs. Only build-remote can add the outputs "
    "(an internal exception of Nix).",
    "!Retry after a spot interruption",
    "The hook keeps the messages and replays them to a new build-remote for another worker.",
], size=15)
callout(s, MARGIN, I(4.95), I(5.6), I(1.3), "Risk",
        "The hook protocol is internal to Nix. nixda pins Nix and tests the hook in a VM test.", size=14)

# 10 Remote builder mode
s = new_slide("Remote builder mode and trust", "plan 02 §3.3, §7.1 – question 11")
add_text(s, MARGIN, BODY_TOP, I(6.4), I(5.4), [
    "!The users must not be trusted users",
    "A client that is not trusted copies the .drv closure and uses BuildPaths: the hook is asked.",
    "A trusted client uses BuildDerivation: the .drv is not in the store, the hook is not asked, and the build "
    "fails (max-jobs = 0).",
    "!Inputs need a trusted signature",
    "Inputs from cache.nixos.org and inputs that nixda built are signed.",
    "An input that the client built itself is refused: \"lacks a signature by a trusted key\".",
], size=16)
table(s, I(7.3), BODY_TOP, I(5.4), ["Input of the build", "Result"], [
    ["Source (content-addressed)", "!passes"],
    ["From cache.nixos.org", "!passes"],
    ["Built through nixda", "!passes"],
    ["Built by the client, unsigned", "refused"],
    ["Signed by a user key that nixda trusts", "passes (option, default off)"],
], [3.2, 2.2], size=13, row_h=0.6, highlight={3: CORAL_LIGHT, 4: SAND_LIGHT})
callout(s, I(7.3), I(5.3), I(5.4), I(1.35), "Decision (question 11)",
        "Strict by default. A trusted key for each user is an option of the operator: that user can then add "
        "any content to the shared store.", size=13)

# 11 Worker lifecycle
s = new_slide("Worker lifecycle", "plan 02 §5 – ADR-0009")
states = [("requested", TEAL_LIGHT, TEAL), ("booting", TEAL_LIGHT, TEAL), ("ready ⇄ busy", GREEN_LIGHT, GREEN),
          ("draining", SAND_LIGHT, AMBER), ("terminating", CORAL_LIGHT, CORAL), ("gone", GREY_LIGHT, GREY)]
bw, gap = I(1.75), I(0.32)
for i, (n, f, l) in enumerate(states):
    x = MARGIN + i * (bw + gap)
    box(s, x, I(1.8), bw, I(0.8), [n], fill=f, line=l, size=16)
    if i < len(states) - 1:
        arrow(s, x + bw, I(2.2), x + bw + gap, I(2.2))
box(s, MARGIN + (bw + gap) * 0.5, I(3.0), bw, I(0.6), ["failed"], fill=CORAL_LIGHT, line=CORAL, size=15)
arrow(s, MARGIN + bw / 2, I(2.6), MARGIN + (bw + gap) * 0.5 + bw / 2, I(3.0))
table(s, MARGIN, I(3.9), W - 2 * MARGIN, ["Transition", "When"], [
    ["booting → ready", "SSH answers with the expected host key, and nix store ping works (else terminate after "
                        "5 minutes)"],
    ["ready → draining", "idle timeout (10 min), maximum lifetime (12 h), spot notice, rebalance recommendation, "
                         "operator"],
    ["draining → terminating", "no running build (after a spot notice: the builds move to another worker)"],
    ["requested → failed", "no capacity: the next instance type, the next zone, then back-off (max. 5 min)"],
], [2.6, 9.4], size=14, row_h=0.55)

# 12 Scheduler and scaling
s = new_slide("Scheduler and scaling", "plan 02 §4 – question 2")
add_text(s, MARGIN, BODY_TOP, I(6.6), I(5.4), [
    "!Static scaling: on demand, 0 … maxWorkers",
    "The pools have an order: a build goes to the first pool that takes it and has a free slot "
    "(the pool local of the host first, then EC2; plan 12).",
    "A worker has maxJobs slots. One build uses one slot.",
    "New worker when the waiting builds are more than the free slots plus the slots of the workers that start.",
    "Stop after idleTimeout (default 10 min). minWorkers > 0 keeps workers ready (default 0).",
    "First in, first out. No priorities.",
    "Locality: prefer the worker that built the previous build of the same session.",
], size=16)
code(s, I(7.5), BODY_TOP, I(5.2), I(3.65), [
    "services.nixda.pools.x86-kvm = {",
    "  provider = \"aws\";",
    "  system = \"x86_64-linux\";",
    "  features = [ \"kvm\" \"nixos-test\"",
    "               \"big-parallel\" \"benchmark\" ];",
    "  instanceTypes = [ \"m8i.4xlarge\"",
    "    \"c8i.4xlarge\" \"r8i.4xlarge\" ];",
    "  market = \"spot\";",
    "  maxWorkers = 4;",
    "  minWorkers = 0;",
    "  maxJobs = 4;",
    "  idleTimeout = \"10m\";",
    "};",
], size=13)

# 13 AWS
s = new_slide("The AWS provider", "plan 03 – ADR-0006")
add_text(s, MARGIN, BODY_TOP, I(6.2), I(5.4), [
    "!Nested virtualization (2026)",
    "Only c8i, m8i, r8i (and -flex): Intel, 8th generation. Not Graviton (m8g), not AMD (m8a).",
    "A CPU option at launch: CpuOptions.NestedVirtualization = enabled.",
    "KVM is a supported L1 hypervisor. Slower than bare metal.",
    "!Spot",
    "CreateFleet spot, price-capacity-optimized over m8i, c8i, r8i and all zones; else wait (question 14).",
    "On-demand fallback: an option, default off (question 7).",
    "!Spikes",
    "S-1: nested KVM works on spot; VM test 1.4× slower. S-5: spot notice 2 min before the stop.",
    "To SSH: own AMI 35 s (S-2), NixOS AMI + switch 52 s, nixos-anywhere 111 s (S-3).",
], size=16)
table(s, I(7.0), BODY_TOP, I(5.7), ["Launch template", "Value"], [
    ["CpuOptions", "NestedVirtualization = enabled"],
    ["Market", "spot (CreateFleet instant)"],
    ["InstanceInitiatedShutdown…", "terminate (dead-man check)"],
    ["MetadataOptions", "IMDSv2 only, hop limit 1"],
    ["IamInstanceProfile", "none"],
    ["UserData", "boot data: one version per worker"],
    ["Root volume", "gp3, 200 GiB, delete on termination"],
    ["Tags", "nixda:coordinator, :pool, :worker"],
], [2.6, 3.1], size=12, row_h=0.5)

# 14 Worker image
s = new_slide("The worker system", "plan 04 – ADR-0008")
table(s, MARGIN, BODY_TOP, W - 2 * MARGIN, ["Option", "How", "Ready after", "Use"], [
    ["!A. Prepared AMI", "Nix builds the image; nixda aws upload-image (EBS direct API) registers it once",
     "about 1 min", "!default on AWS"],
    ["B. NixOS AMI + switch", "Boot a public NixOS image, nix copy the system, switch-to-configuration",
     "about 2–3 min", "–"],
    ["C. nixos-anywhere", "Boot Debian, kexec into the installer, disko, install, reboot", "about 4–8 min",
     "providers without image upload"],
], [2.4, 5.8, 1.6, 2.3], size=14, row_h=0.62, highlight={0: GREEN_LIGHT})
code(s, MARGIN, I(4.2), I(5.6), I(1.75), [
    "# boot data (UserData), one for each worker",
    "{ \"workerId\": \"w-01JF…\",",
    "  \"hostKey\": \"-----BEGIN OPENSSH …\",",
    "  \"authorizedKey\": \"ssh-ed25519 …\",",
    "  \"maxJobs\": 4, \"cores\": 4,",
    "  \"heartbeatMaxAge\": \"15m\",",
    "  \"hardDeadline\": \"2026-12-11T14:00:00Z\" }",
], size=12)
add_text(s, I(6.6), I(4.2), I(6.1), I(2.5), [
    "One generic image: no keys, no coordinator in it.",
    "A new host key for each worker: no trust on first use.",
    "Only root can read the metadata service (nftables).",
    "The store of a worker is a cache; it goes away with the worker.",
], size=15)

# 15 Spot interruption
s = new_slide("Spot interruption: the build continues", "plan 02 §3.2 – plan 03 §4 – goal G9")
flow = [("Notice", "AWS: 2 min before the stop, in the metadata service"),
        ("nixda worker", "asks every 5 s, writes a file"),
        ("Monitor", "reads it every 10 s over SSH; worker → draining"),
        ("Hook", "build-remote fails; the worker is draining: an infrastructure failure"),
        ("Replay", "a new build-remote on another worker (max. 3 attempts)")]
bw = I(2.25)
for i, (t, d) in enumerate(flow):
    x = MARGIN + i * (bw + I(0.22))
    box(s, x, I(1.9), bw, I(1.9), [t, d], fill=SAND_LIGHT if i == 0 else TEAL_LIGHT,
        line=AMBER if i == 0 else TEAL, size=15)
    if i < len(flow) - 1:
        arrow(s, x + bw, I(2.85), x + bw + I(0.22), I(2.85))
add_text(s, MARGIN, I(4.2), W - 2 * MARGIN, I(2.5), [
    "A real build failure (the builder exits with an error) is not repeated.",
    "The hook does not parse error messages: it asks the daemon for the state of the worker.",
    "A rebalance recommendation sets the worker to draining earlier: no new builds, the running builds continue.",
    "The user sees a longer build, not a failure.",
], size=16)

# 16 Cost safety
s = new_slide("Cost safety: three independent controls", "plan 02 §6 – ADR-0009")
ctl = [("1  The daemon", "Stops idle workers. Every 5 min and at start: compares the VMs in the cloud (by tag) with "
        "its own list, and stops each unknown VM."),
       ("2  The worker (dead-man)", "The coordinator writes a heartbeat every minute. Without it for 15 min, or "
        "after the hard deadline, the worker shuts down – and AWS terminates it."),
       ("3  The limits", "maxWorkers for each pool, maxVcpus in total, instance hours for each day. Then no new "
        "workers. Plus an AWS Budgets alarm (operator).")]
for i, (t, d) in enumerate(ctl):
    x = MARGIN + i * I(4.1)
    box(s, x, BODY_TOP + I(0.2), I(3.85), I(2.9), [t, d], fill=CORAL_LIGHT if i == 1 else TEAL_LIGHT,
        line=CORAL if i == 1 else TEAL, size=16)
callout(s, MARGIN, I(4.9), W - 2 * MARGIN, I(1.6), "Failure of the coordinator",
        "The workers stop themselves after 15 minutes. Running builds fail; nix-daemon asks the hook again when the "
        "coordinator is back. The cloud tags let a new coordinator find and remove all old VMs.", size=15)

# 17 Security
s = new_slide("Security", "plan 02 §7")
add_text(s, MARGIN, BODY_TOP, I(6.0), I(5.4), [
    "!Trust model",
    "The coordinator and the workers are in the trust domain of the operator.",
    "The users are not trusted users: the rules of Nix protect the store.",
    "Each result comes from a worker of nixda or from a trusted substituter, and has the signature of nixda.",
    "All users share one store: for one team that trusts each other (question 3).",
    "!Coordinator",
    "Has the signing key, the SSH key for the workers, the IAM role.",
    "IAM: launch and terminate only with the nixda tags, only c8i/m8i/r8i, only the permitted AMIs.",
], size=15)
add_text(s, I(6.9), BODY_TOP, I(5.8), I(5.4), [
    "!Workers",
    "No cloud credentials (no IAM role).",
    "SSH only from the coordinator; the host key is known before the first connection.",
    "nftables: the build users (fixed-output derivations) cannot reach the metadata service, the VPC or other "
    "private networks.",
    "Disposable: a maximum lifetime, never reused.",
    "!Limit",
    "A sandbox escape on a shared worker could change the builds of other users. Isolation between users: "
    "IDEA-0002.",
], size=15)

# 18 Spike S-4
s = new_slide("Spike S-4: the build hook works", "plans/spikes/s4-build-hook.md – Nix 2.34.9")
table(s, MARGIN, BODY_TOP, W - 2 * MARGIN, ["Step", "Content", "Result"], [
    ["0", "nix store info as the user nixda", "trusted: false"],
    ["1", "Remote store mode: postpone, then accept, build on the worker", "!passed (6 s, 5 s of it postpone)"],
    ["1", "Signature of the output on the coordinator", "none from build-remote → the hook signs: passed"],
    ["2a", "Remote builder mode, source input", "!passed"],
    ["2b", "Remote builder mode, unsigned input of the client", "refused, as expected"],
    ["2c", "As 2b, client key trusted by the coordinator", "!passed"],
    ["2d", "Remote builder mode, input also built through nixda", "!passed"],
], [0.8, 6.6, 4.6], size=14, row_h=0.55, highlight={4: SAND_LIGHT})
add_text(s, MARGIN, I(6.0), W - 2 * MARGIN, I(0.8), [
    "A NixOS VM test: client, coordinator, worker. nix build .#legacyPackages.x86_64-linux.spikes.s4-build-hook"],
    size=13, color=GREY, bullets=False)

# 19 Decisions
s = new_slide("Decisions", "adr/")
table(s, MARGIN, BODY_TOP, W - 2 * MARGIN, ["ADR", "Decision", "Status"], [
    ["0001", "Record architecture decisions", "Accepted"],
    ["0002", "Priorities: cost safety and integrity, ease of use, speed", "Accepted"],
    ["0003", "ASD-STE100 for the documentation", "Accepted"],
    ["0004", "Go, one binary, no cgo", "Accepted"],
    ["0005", "Nix flake with flake-parts and devshell", "Accepted"],
    ["0006", "AWS EC2 m8i spot with nested virtualization first", "Accepted"],
    ["0007", "A normal nix-daemon, with nixda as the build hook", "Accepted"],
    ["0008", "A prepared NixOS AMI; nixos-anywhere as the generic path", "Accepted"],
    ["0009", "Disposable workers with a dead-man check", "Proposed"],
    ["0010", "The build hook is a decision proxy in front of nix __build-remote", "Proposed"],
], [1.0, 8.6, 2.4], size=14, row_h=0.47)

# 20 Roadmap
s = new_slide("Roadmap", "plan 05")
phases = [("Phase 0", "Concept and spikes", "Concept, decisions 1–11, all spikes (S-1 to S-5) done. AWS account "
           "ready.", TEAL_LIGHT, TEAL),
          ("Phase 1 – 0.1", "The core without a cloud", "Done: nixda serve, build-hook (proxy, replay), worker, "
           "status; provider static; NixOS modules; VM tests basic, worker-lost, dead-man.", SAND_LIGHT, AMBER),
          ("Phase 2 – 0.2", "AWS on demand", "Done: provider aws, worker on AWS, image upload, cost guards, "
           "metrics, nixda mcp; exit test on AWS passed (EC2 coordinator, FIS).", SAND_LIGHT, AMBER),
          ("Phase 2b – 0.3", "Coordinator at home", "Done: hybrid host (requireAnyFeature, local builds), "
           "IAM Roles Anywhere, SSH rule follows a dynamic address; Phase 2d replaces box1.", SAND_LIGHT, AMBER),
          ("Phase 2c – 0.3", "Small EC2 coordinator", "Deployed: t3a.small that you stop and start, access "
           "through Nebula; worker DNS fix, swap, 80 GB; next: a full magrathea run.", SAND_LIGHT, AMBER),
          ("Phase 2d – 0.3", "Host builds first", "Done: pool local (local leases end with the output locks), "
           "ordered pools with overflow to EC2; test on AWS passed.", SAND_LIGHT, AMBER),
          ("Phase 2e", "Cache in the region", "Part 1 built (plan 13, a–e): S3 cache for the workers, phases, "
           "metrics; next: your run. Part 2: a coordinator that the clients start.", TEAL_LIGHT, TEAL),
          ("Phase 3", "Later", "Own protocol frontend if necessary (IDEA-0002), other providers, aarch64, "
           "coordinator on Kubernetes.", GREY_LIGHT, GREY)]
for i, (p, t, d, f, l) in enumerate(phases):
    y = BODY_TOP + I(0.05 + 0.7 * i)
    box(s, MARGIN, y, I(2.4), I(0.62), [p, t], fill=l, line=l, size=13, color=INK if l == AMBER else WHITE)
    box(s, MARGIN + I(2.6), y, I(9.5), I(0.62), [d], fill=f, line=l, size=13, bold_first=False,
        align=PP_ALIGN.LEFT)

# 21 Current state and next steps
s = new_slide("Current state and next steps", DATE)
add_text(s, MARGIN, BODY_TOP, I(6.0), I(5.4), [
    "!Done",
    "Concept: plans 01–13, ADR-0001–0010, ideas 0001–0013; questions 1–28 decided; spikes S-1 to S-5 done",
    "Phase 1: nixda (Go), provider static, NixOS modules",
    "VM tests: remote store + builder mode, signature, HTTP cache, isolation, idle timeout, lost worker, dead-man",
    "Phase 2 (plan 09), steps a–i: boot data, host keys, nixda mcp, provider aws, the worker on AWS, image "
    "upload, cost guards, metrics, OpenTofu example",
    "Exit test on AWS passed (local VM, EC2 coordinator): from zero, FIS notice → the build moves; cost < 1 USD",
    "Phase 2b (plan 10), steps a–d: hybrid host, Roles Anywhere, SSH rule, home tutorial; VM tests hybrid, "
    "roles-anywhere",
    "Phase 2c (plan 11): the small EC2 coordinator is deployed; fixes: worker DNS, swap, disk, i686 pool",
    "Phase 2d (plan 12), steps a–e: pool local, ordered pools; test on AWS passed; fixes: no-locks, lease restore",
    "Phase 2e (plan 13), steps a–e: S3 cache in the region, build phases, metrics; VM test cache",
], size=14)
add_text(s, I(6.9), BODY_TOP, I(5.8), I(5.4), [
    "!Next",
    "Phase 2c (you): CPU credits unlimited, client_cidrs = [], a full magrathea run",
    "Phase 2e step f (you): SCP s3:*, new worker image, tofu apply cache_bucket=true, deploy, a magrathea run",
    "Phase 3: you decide the order",
    "!Main risks",
    "Spot capacity for m8i (placement score 3/10) → fallback types c8i, r8i",
    "The internal hook protocol of Nix changes → pinned Nix, VM tests",
    "Home connection: each new worker gets the inputs again → IDEA-0012, IDEA-0013",
], size=16)

out = sys.argv[1] if len(sys.argv) > 1 else "nixda.pptx"
prs.save(out)
print(f"wrote {out} ({_slide_no} slides)")
