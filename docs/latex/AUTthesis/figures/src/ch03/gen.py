#!/usr/bin/env python3
"""Generate the three thesis diagrams (architecture, Alg.1 flow, Alg.2 flow).

mode="export": literal colours, standalone SVG for the thesis (white ground).
mode="page":   colours as CSS variables, for embedding in the theme-aware page.
"""
import re, sys, html, json, pathlib

PAL = {
    "bg": "#ffffff", "ink": "#1f2633", "muted": "#5d6675", "line": "#4b5566",
    "panel": "#f5f7fa", "panelStroke": "#c9d0da",
    "box": "#ffffff", "boxStroke": "#98a2b2",
    "mon": "#e8f0fb", "monStroke": "#8aa6cf", "pod": "#eef0f3",
    "accent": "#0e7c74", "accentFill": "#e4f3f1", "accentStroke": "#5fb3aa",
    "rust": "#b5532d", "rustFill": "#fbeee8", "badge": "#1f2633", "badgeInk": "#ffffff",
}
FA_FONT = "Vazirmatn, 'B Nazanin', Tahoma, 'DejaVu Sans', sans-serif"
MATH_FONT = "'Cambria Math', 'STIX Two Math', 'Latin Modern Math', 'DejaVu Serif', serif"

FA_DIGITS = str.maketrans("0123456789", "۰۱۲۳۴۵۶۷۸۹")


class Fig:
    def __init__(self, mode, w, h, label):
        self.mode, self.w, self.h, self.label = mode, w, h, label
        self.parts = []

    # ---------- colour ----------
    def c(self, k):
        return f"var(--d-{k})" if self.mode == "page" else PAL[k]

    def add(self, s):
        self.parts.append(s)

    # ---------- text ----------
    def fa(self, x, y, s, size=13.5, anchor="middle", weight=400, color="ink", halo=None):
        a = {"middle": "middle", "right": "start", "left": "end"}[anchor]
        st = f"fill:{self.c(color)};font-size:{size}px;font-weight:{weight}"
        if halo:
            st += f";paint-order:stroke;stroke:{self.c(halo)};stroke-width:4px;stroke-linejoin:round"
        # keep Latin tokens with ★ (n★, (p★, n★), (s(p★), n★)) in left-to-right order inside RTL text
        s = re.sub(r"\([a-z]\([A-Za-z]★?\), ?[A-Za-z]★?\)|\([A-Za-z]★?, ?[A-Za-z]★?\)|[A-Za-z]★", lambda m: "⁦" + m.group(0) + "⁩", s)
        self.add(f'<text x="{x}" y="{y}" direction="rtl" text-anchor="{a}" '
                 f'font-family="{FA_FONT}" style="{st}">{html.escape(s)}</text>')

    def math(self, x, y, s, size=13, anchor="middle", color="ink", halo=None):
        a = {"middle": "middle", "right": "end", "left": "start"}[anchor]
        st = f"fill:{self.c(color)};font-size:{size}px;font-style:italic"
        if halo:
            st += f";paint-order:stroke;stroke:{self.c(halo)};stroke-width:4px;stroke-linejoin:round"
        # tokens: _{..} _x ^{..} ^x and X\u0302 (hat drawn as a raised modifier glyph)
        out, off, pend = [], 0, 0
        sub_dy, sub_fs = round(size * 0.3), round(size * 0.72, 1)
        pos = 0
        pat = re.compile("([_^])(\\{[^}]*\\}|.)|(.)\u0302")

        def run(txt, dy=0, dx=0, extra=""):
            attrs = (f' dy="{dy}"' if dy else "") + (f' dx="{dx}"' if dx else "")
            return f'<tspan{attrs}{extra}>{html.escape(txt)}</tspan>' if (attrs or extra) else html.escape(txt)

        for m in pat.finditer(s):
            if m.start() > pos:
                out.append(run(s[pos:m.start()], -off, pend)); off, pend = 0, 0
            if m.group(3):
                out.append(run(m.group(3), -off, pend)); off, pend = 0, 0
                h = -round(size * 0.32)
                out.append(run("ˆ", h, -round(size * 0.44, 1), f' style="font-style:normal"'))
                off, pend = h, -round(size * 0.04, 1)
            else:
                body = m.group(2).strip("{}")
                want = sub_dy if m.group(1) == "_" else -round(size * 0.38)
                out.append(run(body, want - off, pend, f' style="font-size:{sub_fs}px"'))
                off, pend = want, 0
            pos = m.end()
        tail = s[pos:]
        if tail or off:
            out.append(run(tail if tail else "\u200b", -off, pend))
        self.add(f'<text x="{x}" y="{y}" direction="ltr" text-anchor="{a}" '
                 f'font-family="{MATH_FONT}" style="{st}">{"".join(out)}</text>')

    LH = {"fa": 20, "b": 20, "math": 20, "small": 17, "smath": 17}

    def lines(self, cx, top, h, lines, color="ink"):
        tot = sum(self.LH[k] for k, _ in lines)
        y = top + (h - tot) / 2
        for k, t in lines:
            lh = self.LH[k]
            base = y + lh * 0.72
            if k == "fa":
                self.fa(cx, base, t, 13.5, color=color)
            elif k == "b":
                self.fa(cx, base, t, 13.5, weight=700, color=color)
            elif k == "small":
                self.fa(cx, base, t, 11.5, color="muted")
            elif k == "math":
                self.math(cx, base, t, 13, color=color)
            elif k == "smath":
                self.math(cx, base, t, 11.5, color="muted")
            y += lh

    # ---------- shapes ----------
    def rect(self, x, y, w, h, fill="box", stroke="boxStroke", rx=8, sw=1.2, dash=None):
        d = f";stroke-dasharray:{dash}" if dash else ""
        self.add(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{rx}" '
                 f'style="fill:{self.c(fill)};stroke:{self.c(stroke)};stroke-width:{sw}{d}"/>')

    def box(self, x, y, w, h, lines, fill="box", stroke="boxStroke", rx=8, sw=1.2, color="ink"):
        self.rect(x, y, w, h, fill, stroke, rx, sw)
        self.lines(x + w / 2, y, h, lines, color)

    def pill(self, x, y, w, h, lines, fill="panel", stroke="line"):
        self.box(x, y, w, h, lines, fill, stroke, rx=h / 2, sw=1.4)

    def hexa(self, x, y, w, h, lines, fill="box", stroke="line"):
        cy, k = y + h / 2, 22
        pts = f"{x+k},{y} {x+w-k},{y} {x+w},{cy} {x+w-k},{y+h} {x+k},{y+h} {x},{cy}"
        self.add(f'<polygon points="{pts}" style="fill:{self.c(fill)};stroke:{self.c(stroke)};stroke-width:1.4"/>')
        self.lines(x + w / 2, y, h, lines)

    def badge(self, x, y, n):
        self.add(f'<circle cx="{x}" cy="{y}" r="11" style="fill:{self.c("badge")}"/>')
        self.fa(x, y + 4.5, n, 12.5, weight=700, color="badgeInk")

    def panel(self, x, y, w, h, num, title, fill="panel", stroke="panelStroke", title_right=None):
        self.rect(x, y, w, h, fill, stroke, rx=12, sw=1.2)
        r = title_right if title_right is not None else x + w - 16
        self.badge(r - 11, y + 22, num)
        self.fa(r - 30, y + 27, title, 14, anchor="right", weight=700,
                color="accent" if fill == "accentFill" else "ink")

    def arrow(self, pts, color="line", dash=False, end=True, start=False, sw=1.5):
        d = "M" + " L".join(f"{x},{y}" for x, y in pts)
        self.add(f'<path d="{d}" style="fill:none;stroke:{self.c("bg")};stroke-width:{sw+5};'
                 f'stroke-linejoin:round"/>')
        da = ";stroke-dasharray:6 4" if dash else ""
        me = f' marker-end="url(#{self.label}-ah-{color})"' if end else ""
        ms = f' marker-start="url(#{self.label}-ah-{color})"' if start else ""
        self.add(f'<path d="{d}" style="fill:none;stroke:{self.c(color)};stroke-width:{sw};'
                 f'stroke-linejoin:round{da}"{me}{ms}/>')

    def render(self, aria):
        defs = []
        for col in ("line", "accent", "rust"):
            defs.append(
                f'<marker id="{self.label}-ah-{col}" viewBox="0 0 10 10" refX="9" refY="5" '
                f'markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
                f'<path d="M0,0 L10,5 L0,10 z" style="fill:{self.c(col)}"/></marker>')
        bg = f'<rect width="{self.w}" height="{self.h}" style="fill:{self.c("bg")}"/>'
        dims = (f' width="{self.w}" height="{self.h}"' if self.mode == "export" else "")
        return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {self.w} {self.h}"{dims} '
                f'role="img" aria-label="{html.escape(aria)}">'
                f'<defs>{"".join(defs)}</defs>{bg}{"".join(self.parts)}</svg>')


# =====================================================================
# Figure 1: architecture
# =====================================================================
def fig_architecture(mode):
    f = Fig(mode, 1100, 1170, "arch")
    # ---- Row 1: cluster ----
    f.panel(60, 20, 980, 190, "۱", "پایش شبکه در خوشه کوبرنتیز")
    nodes = [(840, "گره کاری ۱", ("A", "B")), (620, "گره کاری ۲", ("B", "C")),
             (400, "گره کاری ۳", ("A", "C"))]
    for x, name, pods in nodes:
        f.rect(x, 54, 180, 136, "box", "boxStroke", 10)
        f.fa(x + 90, 76, name, 13.5, weight=700)
        f.box(x + 14, 88, 152, 32, [("fa", "عامل پایش RTT")], "mon", "monStroke", 6, 1)
        for i, p in enumerate(pods):
            px = x + 14 + (1 - i) * 80
            f.box(px, 134, 72, 30, [("small", f"پاد {p}")], "pod", "boxStroke", 6, 1)
    for xa, xb in ((800, 840), (580, 620)):
        f.arrow([(xa + 3, 104), (xb - 3, 104)], dash=True, start=True, sw=1.3)
        f.math((xa + xb) / 2, 96, "RTT", 10.5, color="muted")
    f.box(225, 54, 150, 136, [("b", "کارساز API"), ("fa", "کوبرنتیز"),
                              ("small", "محل پادها و نسخه‌ها")])
    f.box(80, 54, 130, 136, [("b", "پایش برنامه"), ("small", "زمان پاسخ زنجیره"),
                             ("small", "نرخ درخواست و فراخوانی")])

    # ---- Row 2: data ----
    f.panel(60, 260, 980, 132, "۲", "گردآوری و اعتبارسنجی")
    f.box(720, 312, 300, 64, [("fa", "پنجره هر مسیر جهت‌دار و تازگی شواهد"),
                              ("math", "W_{ij}(t),  T_W,  T_{fresh},  N_{min}")])
    f.box(395, 312, 300, 64, [("fa", "محل و تعداد نسخه‌های آماده"),
                              ("math", "k_j(q)  →  π_j(q)")])
    f.box(80, 312, 295, 64, [("fa", "زمان پاسخ و نرخ‌های زنجیره"),
                             ("math", "R_{95,c},  λ_c,  r_e")])
    # row1 -> row2
    f.arrow([(930, 190), (930, 232)], end=False)
    f.arrow([(710, 190), (710, 232)], end=False)
    f.arrow([(490, 190), (490, 232), (930, 232)], end=False)
    f.arrow([(760, 232), (760, 312)])
    f.fa(600, 226, "نمونه‌های RTT: مبدأ، مقصد، زمان", 11.5, color="muted", halo="bg")
    f.arrow([(330, 190), (330, 246), (450, 246), (450, 312)])
    f.arrow([(145, 190), (145, 312)])

    # ---- Row 3: cost model ----
    f.panel(60, 440, 980, 135, "۳", "مدل هزینه مشترک (ms)", "accentFill", "accentStroke")
    f.box(700, 484, 320, 74, [("fa", "هزینه هر یال: صدک ۹۵ توزیع آمیخته"),
                              ("math", "D_e = inf{ x : Σ_j π_j F̂_{ij}(x) ≥ 0.95 }")],
          "box", "accentStroke", sw=1.4)
    f.box(410, 484, 255, 74, [("fa", "هزینه شبکه‌ای زنجیره"),
                              ("math", "N_c(p,n) = Σ_e m_e · D_e")], "box", "accentStroke", sw=1.4)
    f.box(80, 484, 295, 74, [("fa", "نرمال‌سازی با بودجه هدف خدمت"),
                             ("math", "J_c = N_c / S_{95,c}")], "box", "accentStroke", sw=1.4)
    f.arrow([(700, 521), (667, 521)], "accent")
    f.arrow([(410, 521), (377, 521)], "accent")
    # row2 -> row3
    f.arrow([(800, 376), (800, 484)])
    f.math(806, 428, "F̂_{ij}", 11.5, anchor="left", color="muted", halo="bg")
    f.arrow([(600, 376), (600, 414), (735, 414), (735, 484)])
    f.math(668, 408, "π_j", 11.5, color="muted", halo="bg")
    f.arrow([(320, 376), (320, 424), (470, 424), (470, 484)])
    f.math(395, 418, "m_e = r_e / λ_c", 11.5, color="muted", halo="bg")
    f.arrow([(150, 376), (150, 484)])
    f.math(156, 428, "λ_c", 11.5, anchor="left", color="muted", halo="bg")

    # ---- Row 4: decision layers ----
    # L4 (right) initial scheduling
    f.panel(560, 625, 480, 470, "۴", "زمان‌بندی اولیه (افزونه زمان‌بند)", title_right=992)
    bx, bw = 600, 390
    f.box(bx, 670, bw, 74, [("fa", "PreFilter: ترتیب وابستگی‌ها"),
                            ("small", "انتظار تا آماده شدن ریزخدمات پیشین"),
                            ("smath", "≤ T_{wait}")])
    f.box(bx, 774, bw, 62, [("fa", "Filter: منابع و مقصد پاد جایگزین"),
                            ("small", "پاد جایگزین بازاستقرار فقط روی n★")])
    f.box(bx, 866, bw, 84, [("fa", "PreScore / Score: امتیاز شبکه‌ای"),
                            ("math", "S_{net} ∈ [0, 100]"),
                            ("small", "نگاشت کمینه–بیشینه با کف مقیاس"), ("smath", "J_{ref}")],
          "box", "accentStroke", sw=1.4)
    f.box(bx, 980, bw, 74, [("fa", "امتیاز نهایی و انتخاب گره"),
                            ("math", "S_{final} = w_{net} S_{net} + Σ_j w_j S_j")])
    for y1, y2 in ((744, 774), (836, 866), (950, 980)):
        f.arrow([(795, y1), (795, y2)])
    # J lane
    f.arrow([(1014, 575), (1014, 908), (990, 908)], "accent", sw=1.8)
    f.math(1008, 606, "J(p,n)", 12, anchor="right", color="accent", halo="bg")
    # Bind back to cluster
    f.arrow([(990, 1017), (1076, 1017), (1076, 122), (1020, 122)])
    f.fa(1034, 1010, "انقیاد", 11.5, color="muted", halo="bg")

    # L5 (left) adaptive redeployment
    f.panel(60, 625, 460, 520, "۵", "بازبینی و بازاستقرار (کنترل‌کننده)", title_right=478)
    lx, lw = 130, 350
    cx5 = lx + lw / 2
    f.box(lx, 670, lw, 62, [("fa", "تشخیص نقض در هر بازبینی"),
                            ("math", "E_c = R_{95,c} − S_{95,c} > 0")])
    f.box(lx, 756, lw, 84, [("fa", "کاهش پیش‌بینی‌شده و سه شرط پذیرش"),
                            ("math", "ΔN_c ≥ max{ δ, ρ E_c }"),
                            ("small", "(ج) سایر زنجیره‌ها: حداکثر کسر β از فاصله تا هدف")],
          "box", "accentStroke", sw=1.4)
    f.box(lx, 864, lw, 62, [("fa", "تأیید در K بازبینی پیاپی"), ("math", "κ_c ≥ K")])
    f.box(lx, 950, lw, 62, [("fa", "ابتدا ایجاد، سپس حذف"),
                            ("small", "یک نسخه اضافه، آماده‌شدن، حذف پاد قدیمی")])
    f.box(lx, 1036, lw, 84, [("fa", "قفل زنجیره و بررسی پس از اجرا"),
                             ("math", "R^{before} − R^{after} ≥ η · ΔN_c"),
                             ("smath", "T_{cd} ≥ max{T_R, T_W} + T_{ready}")])
    for y1, y2 in ((732, 756), (840, 864), (926, 950), (1012, 1036)):
        f.arrow([(cx5, y1), (cx5, y2)])
    # R95 into L5 via left gutter
    f.arrow([(80, 360), (36, 360), (36, 600), (170, 600), (170, 670)])
    f.math(42, 594, "R_{95,c}", 11.5, anchor="left", color="muted", halo="bg")
    # N_c lane into L5
    f.arrow([(500, 575), (500, 798), (480, 798)], "accent", sw=1.8)
    f.math(506, 606, "N_c", 12, anchor="left", color="accent", halo="bg")
    # make-before-break -> Filter of L4
    f.arrow([(480, 981), (540, 981), (540, 805), (600, 805)])
    f.math(510, 974, "+1", 11.5, color="muted", halo="bg")
    f.fa(570, 798, "فقط n★", 11, color="muted", halo="bg")
    # post-check failure feedback
    f.arrow([(lx, 1078), (96, 1078), (96, 798), (lx, 798)], "rust", dash=True)
    f.fa(104, 944, "ناموفق: ممنوعیت", 11, anchor="left", color="rust", halo="panel")
    f.fa(104, 960, "موقت (s(p), n)", 11, anchor="left", color="rust", halo="panel")
    # legend
    ly = 1156
    f.arrow([(1010, ly - 4), (970, ly - 4)])
    f.fa(962, ly, "جریان داده و کنترل", 11.5, anchor="right", color="muted")
    f.arrow([(840, ly - 4), (800, ly - 4)], "accent", sw=1.8)
    f.fa(792, ly, "خروجی مدل هزینه مشترک", 11.5, anchor="right", color="muted")
    f.arrow([(640, ly - 4), (600, ly - 4)], "rust", dash=True)
    f.fa(592, ly, "بازخورد جابه‌جایی ناموفق", 11.5, anchor="right", color="muted")
    return f.render("معماری پنج‌لایه روش پیشنهادی: پایش، گردآوری، مدل هزینه مشترک، "
                    "زمان‌بندی اولیه و بازاستقرار تطبیقی")


# =====================================================================
# Flowchart helpers
# =====================================================================
MX, MW = 270, 460          # main column
MC = MX + MW / 2           # 500
SX, SW = 30, 210           # side column
SC = SX + SW / 2           # 135


def phase(f, y1, y2, title, sub=None):
    x = 768
    f.add(f'<path d="M{x+8},{y1} L{x},{y1} L{x},{y2} L{x+8},{y2}" '
          f'style="fill:none;stroke:{f.c("boxStroke")};stroke-width:1.2"/>')
    mid = (y1 + y2) / 2
    if sub:
        f.fa(985, mid - 3, title, 13, anchor="right", weight=700)
        f.math(985, mid + 15, sub, 11.5, anchor="right", color="muted")
    else:
        f.fa(985, mid + 5, title, 13, anchor="right", weight=700)


def yes_no(f, x, y, s, anchor="left"):
    f.fa(x, y, s, 11.5, anchor=anchor, color="muted", halo="bg")


# =====================================================================
# Figure 2: initial placement
# =====================================================================
def fig_alg1(mode):
    f = Fig(mode, 1000, 1080, "alg1")
    f.pill(MX + 60, 20, MW - 120, 44, [("b", "پاد p وارد چرخه زمان‌بندی می‌شود")])
    f.arrow([(MC, 64), (MC, 96)])
    f.hexa(MX, 96, MW, 84, [("fa", "ریزخدمت پیشینی بدون نسخه آماده هست"),
                            ("fa", "و مهلت انتظار تمام نشده است؟"),
                            ("smath", "t_{wait} < T_{wait}")])
    f.box(SX, 112, SW, 52, [("fa", "بازگشت به صف"), ("small", "Unschedulable؛ تلاش دوباره")])
    f.arrow([(MX, 138), (SX + SW, 138)])
    yes_no(f, 255, 131, "بله", "middle")
    f.arrow([(SC, 112), (SC, 42), (MX + 60, 42)])
    f.arrow([(MC, 180), (MC, 208)])
    yes_no(f, MC + 8, 199, "خیر")
    f.box(MX, 208, MW, 62, [("fa", "Filter: افزونه‌های استاندارد و مقصد بازاستقرار"),
                            ("math", "F(p)")])
    f.arrow([(MC, 270), (MC, 298)])
    f.box(MX, 298, MW, 62, [("fa", "زنجیره‌های قابل ارزیابی و گره‌های دارای شواهد کامل"),
                            ("math", "C_{eval},   F_v ⊆ F(p)")])
    f.arrow([(MC, 360), (MC, 388)])
    f.hexa(MX, 388, MW, 66, [("math", "C_{eval} = ∅   ∨   F_v = ∅"),
                             ("fa", "شواهد کافی برای مقایسه وجود ندارد؟")])
    # neutral-50 side box shared by D2 and D3
    f.box(SX, 520, SW, 70, [("b", "امتیاز ۵۰ برای همه گره‌ها"),
                            ("small", "انتخاب به افزونه‌های دیگر"), ("small", "سپرده می‌شود")])
    f.arrow([(MX, 421), (SC, 421), (SC, 520)])
    yes_no(f, 255, 414, "بله", "middle")
    f.arrow([(MC, 454), (MC, 482)])
    yes_no(f, MC + 8, 473, "خیر")
    f.box(MX, 482, MW, 110, [("fa", "برای هر گره معتبر n و هر زنجیره c"),
                             ("math", "N_c(p,n) = Σ_e m_e · MixtureP95(e, n)"),
                             ("math", "J_c(p,n) = N_c(p,n) / S_{95,c}"),
                             ("math", "J(p,n) = Σ_c λ_c J_c / Σ_c λ_c")],
          "accentFill", "accentStroke", sw=1.4)
    f.arrow([(MC, 592), (MC, 620)])
    f.hexa(MX, 620, MW, 62, [("math", "J_{max} = J_{min}"),
                             ("fa", "هزینه همه گره‌های معتبر برابر است؟")])
    f.arrow([(MX, 651), (SC, 651), (SC, 590)])
    yes_no(f, 255, 644, "بله", "middle")
    f.arrow([(MC, 682), (MC, 710)])
    yes_no(f, MC + 8, 701, "خیر")
    f.box(MX, 710, MW, 84, [("fa", "نگاشت کمینه–بیشینه با کف مقیاس"),
                            ("math", "S_{net} = round( 100 [ 1 − (J − J_{min}) / max{J_{max} − J_{min}, J_{ref}} ] )"),
                            ("small", "گره‌های بدون شواهد کامل: کمترین امتیاز معتبر")],
          "box", "accentStroke", sw=1.4)
    f.arrow([(MC, 794), (MC, 822)])
    f.box(MX, 822, MW, 52, [("fa", "ذخیره امتیاز در CycleState"),
                            ("small", "Score همان مقدار ذخیره‌شده را برمی‌گرداند")])
    f.arrow([(SX, 555), (16, 555), (16, 848), (MX, 848)])
    f.arrow([(MC, 874), (MC, 902)])
    f.box(MX, 902, MW, 62, [("fa", "ترکیب با افزونه‌های پیش‌فرض زمان‌بند"),
                            ("math", "S_{final}(p,n) = w_{net} S_{net} + Σ_j w_j S_j")])
    f.arrow([(MC, 964), (MC, 992)])
    f.pill(MX + 40, 992, MW - 80, 44, [("b", "انقیاد پاد به گره با بیشترین امتیاز نهایی")])
    phase(f, 96, 180, "فاز ۰", "PreFilter")
    phase(f, 208, 270, "پالایش", "Filter")
    phase(f, 298, 454, "فاز ۱: شواهد", "PreScore")
    phase(f, 482, 592, "فاز ۲: هزینه", "PreScore")
    phase(f, 620, 794, "فاز ۳: امتیاز", "PreScore")
    phase(f, 822, 874, "امتیازدهی", "Score")
    phase(f, 902, 1036, "زمان‌بند", "kube-scheduler")
    return f.render("جریان تصمیم الگوریتم جایابی اولیه شبکه‌آگاه در نقاط توسعه چارچوب زمان‌بندی")


# =====================================================================
# Figure 3: adaptive redeployment
# =====================================================================
def fig_alg2(mode):
    f = Fig(mode, 1000, 1560, "alg2")
    f.pill(MX + 60, 20, MW - 120, 44, [("b", "آغاز بازبینی دوره‌ای")])
    f.arrow([(MC, 64), (MC, 92)])
    f.hexa(MX, 92, MW, 56, [("fa", "عملیات جابه‌جایی دیگری فعال است؟")])
    f.pill(SX + 15, 98, SW - 30, 44, [("fa", "بدون اقدام")], "panel", "boxStroke")
    f.arrow([(MX, 120), (SX + SW - 15, 120)])
    yes_no(f, 255, 113, "بله", "middle")
    f.arrow([(MC, 148), (MC, 176)])
    yes_no(f, MC + 8, 167, "خیر")
    f.box(MX, 176, MW, 84, [("fa", "انتخاب زنجیره‌های ناقض با داده معتبر"),
                            ("math", "E_c = R_{95,c} − S_{95,c} > 0"),
                            ("small", "پس از آغاز پنجره جدید و بدون قفل؛ به ترتیب شدت نسبی نقض")])
    f.arrow([(MC, 260), (MC, 288)])
    f.box(MX, 288, MW, 44, [("fa", "زنجیره بعدی c از فهرست")])
    f.arrow([(MC, 332), (MC, 360)])
    f.box(MX, 360, MW, 84, [("fa", "برای هر پاد p و مقصد مجاز n (بدون ممنوعیت)"),
                            ("math", "ΔN_c = N_c(p, n_{cur}) − N_c(p, n)"),
                            ("small", "هر دو جمله از یک تصویر واحد داده‌های شبکه")],
          "accentFill", "accentStroke", sw=1.4)
    f.arrow([(MC, 444), (MC, 472)])
    f.hexa(MX, 472, MW, 62, [("math", "ΔN_c ≥ max{ δ, ρ · E_c }"),
                             ("fa", "شرط‌های (الف) و (ب) برقرار است؟")])
    f.arrow([(MC, 534), (MC, 562)])
    yes_no(f, MC + 8, 553, "بله")
    f.hexa(MX, 562, MW, 66, [("fa", "(ج) افزایش هزینه سایر زنجیره‌ها مجاز است؟"),
                             ("smath", "ΔN_{c'} ≤ β · max{0, S_{95,c'} − R_{95,c'}}")])
    f.arrow([(MC, 628), (MC, 656)])
    yes_no(f, MC + 8, 647, "بله")
    f.box(MX, 656, MW, 52, [("fa", "نگه‌داشتن بهترین جفت b"),
                            ("small", "جفت دارای بیشترین کاهش پیش‌بینی‌شده")])
    # candidate loop lane
    lane = 210
    f.arrow([(MX, 503), (lane, 503)], end=False)
    yes_no(f, 248, 496, "خیر", "middle")
    f.arrow([(MX, 595), (lane, 595)], end=False)
    yes_no(f, 248, 588, "خیر", "middle")
    f.arrow([(MX, 682), (lane, 682), (lane, 402), (MX, 402)])
    f.fa(lane - 8, 545, "جفت بعدی", 11.5, anchor="right", color="muted", halo="bg")
    f.arrow([(MC, 708), (MC, 736)])
    yes_no(f, MC + 8, 727, "همه جفت‌ها بررسی شد")
    f.hexa(MX, 736, MW, 56, [("fa", "جفت واجد شرایط b یافت شد؟")])
    f.box(SX - 10, 780, SW - 40, 62, [("fa", "ثبت نقض غیرشبکه‌ای"), ("math", "κ_c ← 0")],
          "panel", "boxStroke")
    f.arrow([(MX, 764), (MX - 20, 764), (MX - 20, 811), (SX + SW - 50, 811)])
    yes_no(f, MX - 28, 757, "خیر", "right")
    f.arrow([(SX - 10, 811), (10, 811), (10, 310), (MX, 310)])
    f.fa(16, 300, "زنجیره بعدی", 11.5, anchor="left", color="muted", halo="bg")
    f.arrow([(MC, 792), (MC, 860)])
    yes_no(f, MC + 8, 812, "بله")
    f.box(MX, 860, MW, 62, [("fa", "به‌روزرسانی شمارنده تأیید"),
                            ("math", "κ_c ← (b = s_c) ? κ_c + 1 : 1,    s_c ← b")])
    f.arrow([(MC, 922), (MC, 950)])
    f.hexa(MX, 950, MW, 62, [("math", "κ_c ≥ K"), ("fa", "در K بازبینی پیاپی تأیید شده است؟")])
    f.pill(SX + 15, 959, SW - 30, 44, [("fa", "انتظار تا بازبینی بعد")], "panel", "boxStroke")
    f.arrow([(MX, 981), (SX + SW - 15, 981)])
    yes_no(f, 255, 974, "خیر", "middle")
    f.arrow([(MC, 1012), (MC, 1040)])
    yes_no(f, MC + 8, 1031, "بله")
    f.box(MX, 1040, MW, 62, [("fa", "ابتدا ایجاد: افزایش یک نسخه برای پاد p★"),
                             ("small", "افزونه Filter پاد جدید را فقط روی n★ مجاز می‌داند")])
    f.arrow([(MC, 1102), (MC, 1130)])
    f.hexa(MX, 1130, MW, 62, [("fa", "پاد جدید پیش از پایان مهلت آماده شد؟"),
                              ("smath", "≤ T_{ready}^{max}")])
    f.box(SX, 1124, SW, 74, [("fa", "حذف پاد جدید و"), ("fa", "بازگرداندن تعداد نسخه‌ها"),
                             ("small", "ممنوعیت موقت (s(p★), n★)")], "rustFill", "rust")
    f.arrow([(MX, 1161), (SX + SW, 1161)], "rust")
    yes_no(f, 255, 1154, "خیر", "middle")
    f.arrow([(MC, 1192), (MC, 1220)])
    yes_no(f, MC + 8, 1211, "بله")
    f.box(MX, 1220, MW, 62, [("fa", "سپس حذف: کمترین هزینه حذف برای پاد قدیمی"),
                             ("small", "کاهش یک نسخه؛ ReplicaSet پاد قدیمی را حذف می‌کند")])
    f.arrow([(MC, 1282), (MC, 1310)])
    f.box(MX, 1310, MW, 84, [("fa", "قفل زنجیره، صفر کردن شمارنده و آغاز پنجره‌های جدید"),
                             ("math", "T_{cd} ≥ max{ T_R, T_W } + T_{ready}"),
                             ("small", "پنجره‌های پاسخ و تأخیر فقط از نمونه‌های پس از جابه‌جایی")])
    f.arrow([(MC, 1394), (MC, 1422)])
    f.hexa(MX, 1422, MW, 62, [("fa", "در پایان قفل، اثر واقعی کافی بود؟"),
                              ("math", "R_{95,c}^{before} − R_{95,c}^{after} ≥ η · ΔN_c")])
    f.box(SX, 1422, SW, 62, [("fa", "ممنوعیت (s(p★), n★) به مدت"), ("math", "T_{ban}")],
          "rustFill", "rust")
    f.arrow([(MX, 1453), (SX + SW, 1453)], "rust")
    yes_no(f, 255, 1446, "خیر", "middle")
    f.arrow([(MC, 1484), (MC, 1512)])
    yes_no(f, MC + 8, 1503, "بله")
    f.pill(MX + 60, 1512, MW - 120, 40, [("b", "ثبت جابه‌جایی موفق")])
    phase(f, 92, 260, "تشخیص نقض")
    phase(f, 288, 792, "ارزیابی جفت‌ها")
    phase(f, 860, 1012, "پایداری زمانی")
    phase(f, 1040, 1282, "ابتدا ایجاد، سپس حذف")
    phase(f, 1310, 1552, "بررسی پس از اجرا")
    return f.render("جریان تصمیم الگوریتم بازبینی تطبیقی و بازاستقرار با سه شرط پذیرش، "
                    "تأیید پیاپی، ابتدا ایجاد سپس حذف و بررسی پس از اجرا")


FIGS = {"ch03-architecture": fig_architecture, "ch03-alg1-flow": fig_alg1, "ch03-alg2-flow": fig_alg2}

if __name__ == "__main__":
    out = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else "out")
    out.mkdir(exist_ok=True)
    page = {}
    for name, fn in FIGS.items():
        (out / f"{name}.svg").write_text(
            '<?xml version="1.0" encoding="UTF-8"?>\n' + fn("export"), encoding="utf-8")
        page[name] = {"page": fn("page"), "export": fn("export")}
    (out / "page-fragments.json").write_text(json.dumps(page, ensure_ascii=False), encoding="utf-8")
    print("ok")
