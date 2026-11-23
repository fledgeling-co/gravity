#!/usr/bin/env python3
"""Cell-accurate TUI launch animation for `gravity`.

Proves what a real terminal (Bubble Tea, truecolor) can actually draw: letters
step in from scattered CELL positions, particles fall into the centre of mass, a
truecolor luminance 'glow' ramps up, a sheen sweeps, then it holds static. No
sub-cell motion, no blur, no rotation/scale — everything is a whole-cell paint,
which is the honest constraint. Output is a flip-book of pre-rendered cell grids
(exactly the frames the TUI would push each tick), played in HTML.
"""
import json, random, math

COLS, ROWS = 72, 16
random.seed(7)

# palette (rgb) — matches the mock: slate ground, Google/Gemini blue accent
SLATE   = (26, 29, 36)
ACCENT  = (138, 180, 248)
DIM     = (118, 124, 132)
DIMBLUE = (70, 92, 130)
WHITE   = (232, 238, 247)
PARTCL  = (96, 120, 160)
GLOW    = (44, 74, 120)      # the colour the ground tints toward near the mass

WORD = "gravity"
GAP = 2                                   # 1 blank cell between letters → logo spacing
WROW = 6
SPAN = (len(WORD) - 1) * GAP              # 12
WSTART = (COLS - (SPAN + 1)) // 2         # left cell of first letter
TARGETS = [(WSTART + i * GAP, WROW) for i in range(len(WORD))]
CX, CY = WSTART + SPAN // 2, WROW         # centre of mass

def lerp(a, b, t): return tuple(round(a[i] + (b[i] - a[i]) * t) for i in range(3))
def clamp(x): return 0.0 if x < 0 else 1.0 if x > 1 else x
def easeout(t): return 1 - (1 - t) ** 3

# letters: each flung to a scattered start cell, pulled to its target
LET = []
for i, ch in enumerate(WORD):
    ang = random.uniform(0, 2 * math.pi)
    d = random.uniform(10, 26)
    sx = max(1, min(COLS - 2, round(CX + math.cos(ang) * d)))
    sy = max(0, min(ROWS - 3, round(CY + math.sin(ang) * d * 0.55)))
    LET.append({"ch": ch, "sx": sx, "sy": sy, "tx": TARGETS[i][0], "ty": TARGETS[i][1],
                "delay": i * 0.7})

# particles: single glyphs streaking into the centre, then swallowed
GLYPHS = "·•∙⋅"
PARTS = []
for _ in range(20):
    ang = random.uniform(0, 2 * math.pi)
    d = random.uniform(14, 30)
    PARTS.append({"ch": random.choice(GLYPHS),
                  "sx": max(1, min(COLS - 2, round(CX + math.cos(ang) * d))),
                  "sy": max(0, min(ROWS - 2, round(CY + math.sin(ang) * d * 0.55))),
                  "start": random.uniform(0, 9), "dur": random.uniform(13, 21)})

ASSEMBLE_END = 26
SHEEN = (27, 35)
TAGLINE_IN = 34
HOLD_END = 64

def blank():
    return [[(" ", ACCENT, SLATE) for _ in range(COLS)] for _ in range(ROWS)]

def put(g, x, y, ch, fg, bg=None):
    if 0 <= y < ROWS and 0 <= x < COLS:
        g[y][x] = (ch, fg, bg if bg else g[y][x][2])

def apply_glow(g, inten):
    if inten <= 0: return
    rx, ry = 20.0, 5.0
    for y in range(ROWS):
        for x in range(COLS):
            dx, dy = (x - CX) / rx, (y - CY) / ry
            fall = 1 - math.hypot(dx, dy)
            if fall > 0:
                g[y][x] = (g[y][x][0], g[y][x][1], lerp(SLATE, GLOW, clamp(fall * inten)))

def frame(f):
    g = blank()
    # glow ramps 2..24 then holds ~0.42
    gi = clamp((f - 2) / 22) * 0.42 if f < 24 else 0.42
    apply_glow(g, gi)
    # particles (during assemble)
    for p in PARTS:
        t = (f - p["start"]) / p["dur"]
        if 0 <= t <= 1:
            e = easeout(clamp(t))
            x = round(p["sx"] + (CX - p["sx"]) * e)
            y = round(p["sy"] + (CY - p["sy"]) * e)
            if t < 0.82:  # swallowed near the centre
                put(g, x, y, p["ch"], lerp(PARTCL, GLOW, t))
    # letters
    sweep = None
    if SHEEN[0] <= f <= SHEEN[1]:
        sweep = WSTART - 2 + (SPAN + 4) * (f - SHEEN[0]) / (SHEEN[1] - SHEEN[0])
    for L in LET:
        t = clamp((f - L["delay"]) / 22)
        if t <= 0:
            continue
        e = easeout(t)
        # slight settle overshoot on the vertical
        ov = math.sin(min(1, t) * math.pi) * 0.0
        x = round(L["sx"] + (L["tx"] - L["sx"]) * e)
        y = round(L["sy"] + (L["ty"] - L["sy"]) * e + ov)
        fg = lerp(DIMBLUE, ACCENT, t)
        if sweep is not None and abs(L["tx"] - sweep) <= 1 and t >= 0.99:
            fg = WHITE
        put(g, x, y, L["ch"], fg)
    # static chrome, after the word has settled
    if f >= TAGLINE_IN:
        tag = "a coding agent for gemini  ·  argon · high  ·  ~/dev/acme-api"
        tx = (COLS - len(tag)) // 2
        for i, ch in enumerate(tag):
            put(g, tx + i, WROW + 3, ch, DIM)
        hint = "›"
        put(g, WSTART, WROW + 6, hint, ACCENT)
        # blinking cursor block in the hold
        if f >= TAGLINE_IN + 4 and ((f // 6) % 2 == 0):
            put(g, WSTART + 2, WROW + 6, " ", WHITE, ACCENT)
        keys = "/help  commands   ·   /model  choose a model   ·   /usage  credits"
        kx = (COLS - len(keys)) // 2
        for i, ch in enumerate(keys):
            put(g, kx + i, WROW + 8, ch, (90, 96, 104))
    return g

def rgb(c): return f"rgb({c[0]},{c[1]},{c[2]})"

def render(g):
    rows = []
    for row in g:
        out, run, cur = [], [], None
        def flush():
            if run:
                fg, bg = cur
                out.append(f'<span style="color:{rgb(fg)};background:{rgb(bg)}">' + "".join(run) + "</span>")
        for ch, fg, bg in row:
            key = (fg, bg)
            if key != cur:
                flush(); run.clear(); cur = key
            run.append("&nbsp;" if ch == " " else ch)
        flush()
        rows.append("".join(out))
    return "\n".join(rows)

frames = [render(frame(f)) for f in range(HOLD_END)]

html = """<!doctype html><html lang="en-AU"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Gravity launch (TUI)</title>
<style>
:root{--bg:#0E0F12;--dim:#767C84;--ink:#9AA0A6;--accent:#8AB4F8;--line:#262932}
*{box-sizing:border-box} body{margin:0;background:var(--bg);color:#C7CBD1;
  font:15px/1.5 -apple-system,BlinkMacSystemFont,system-ui,sans-serif;min-height:100vh;
  display:flex;flex-direction:column;align-items:center;justify-content:center;gap:16px;padding:40px 16px}
.caption{color:var(--dim);font-size:13px;text-align:center;max-width:76ch}.caption b{color:var(--ink);font-weight:600}
.term{background:#1A1D24;border:1px solid var(--line);border-radius:12px;padding:18px 20px;
  font:14px/1.15 ui-monospace,'SF Mono',SFMono-Regular,Menlo,Consolas,monospace;-webkit-font-smoothing:antialiased}
pre{margin:0;white-space:pre}
.row{display:flex;gap:10px;align-items:center}
.btn{color:var(--accent);background:none;border:1px solid var(--line);border-radius:7px;padding:6px 12px;font:13px/1 ui-monospace,Menlo,monospace;cursor:pointer}
.btn:hover{border-color:var(--accent)}
.note{color:var(--dim);font-size:12.5px}
</style></head><body>
<p class="caption"><b>Gravity launch — the real-terminal version.</b> Every frame below is a whole-cell paint with truecolor per cell: the glow is a blocky luminance ramp, motion snaps to cells, and there is no blur, rotation or scale. This is the honest ceiling of what a Bubble&nbsp;Tea TUI can draw — played at ~30fps it still reads as matter falling into a gravity well, then it holds static.</p>
<div class="term"><pre id="screen"></pre></div>
<div class="row"><button class="btn" onclick="play()">↻ replay</button><span class="note" id="meta"></span></div>
<script>
const FRAMES=__FRAMES__;
const scr=document.getElementById('screen'), meta=document.getElementById('meta');
let i=0,timer=null;
const FPS=30, HOLD=28;              // frames to pause on the final static screen before looping
function step(){
  scr.innerHTML=FRAMES[i];
  i++;
  if(i>=FRAMES.length){ clearInterval(timer); timer=setTimeout(play, 1400); return; }
}
function play(){ clearInterval(timer); clearTimeout(timer); i=0; timer=setInterval(step, 1000/FPS); }
meta.textContent=FRAMES.length+" frames · "+FPS+"fps · 72×16 cells · truecolor";
if(matchMedia('(prefers-reduced-motion: reduce)').matches){ scr.innerHTML=FRAMES[FRAMES.length-1]; }
else play();
</script></body></html>"""
html = html.replace("__FRAMES__", json.dumps(frames))
open("gravity-intro-tui.html", "w").write(html)
print("wrote gravity-intro-tui.html ·", len(frames), "frames")
