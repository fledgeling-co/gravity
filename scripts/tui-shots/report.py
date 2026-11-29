"""Build the TUI conformance page: each design-of-record frame beside the real
binary's screenshot, with a verdict, plus every interaction scenario.

    report.py <shots-dir> <design-dir> <run-log> <out-dir>

<shots-dir> is drive.py's output, <design-dir> holds one PNG per design frame
(named after the frame), <run-log> is drive.py's stdout. Images are quantised so
the page stays small enough to commit.
"""

import html
import os
import re
import shutil
import subprocess
import sys
from datetime import datetime

from PIL import Image

# Design frame → (scenario, shot, verdict, note). A verdict is "matches",
# "differs" (built, with a named difference) or "not built" (with the reason).
FRAMES = [
    ("main-empty", "01-first-run", "settled", "matches",
     "The input shows a placeholder; the keybar adds “? keys” for the binding list (TUI-11)."),
    ("main-ideal", "12-tools-and-edit", "receipts", "matches",
     "Receipts carry the tool, its argument, the result size and duration (TUI-8); the todo list renders inline."),
    ("main-ideal-80", "25-ideal-80x24", "ideal", "matches",
     "Short chip, shelves and keybar below 90 columns. Accept-edits asks before a command, so the run approves npm test first (shot: approval-80)."),
    ("main-approval", "14-approval", "asked", "matches",
     "The cursor starts on No, as drawn. Option 3 names the exact rule it writes and appears only when that rule is narrow. "
     "The detail line shows what is known without a model (destructive, where it runs); the model-based reviewer of POL-3 is not run."),
    ("main-diff", "12-tools-and-edit", "expanded", "matches",
     "ctrl+o expands the last edit to a numbered diff with whole-line bands; the next edit stays collapsed."),
    ("main-error", "16-error", "error", "differs",
     "ERR-4 shape: what happened, fix, reason. The frame also shows an “or” alternative; the catalogue carries one fix per reason."),
    ("main-done", "17-done-summary", "done", "matches",
     "“Done” with what verified it and what changed, and the /rewind hint. A plain answer gets no outcome line."),
    ("slash", "05-palette", "filtered", "differs",
     "The bordered “commands” panel with “type to filter”. It shows three rows, by your direction; the frame draws seven."),
    ("research", None, None, "not built",
     "Deep research runs on the Gemini API and needs an API key with billing (GAPI); /research says so instead of running."),
    ("usage", "32-cli-usage", "usage", "differs",
     "Account, prices and where the balance lives. Per-model quota bars need a subscription account (none usable here); "
     "plan credits are not readable from the public API, so the page links to billing instead."),
    ("auth", "31-cli-auth-list", "auth", "differs",
     "The account table with the active one marked ❯. Tier and remaining credit read “—”: neither is readable for an API key."),
    ("doctor", "30-cli-doctor", "doctor", "differs",
     "Nine ✓ ⚠ ✗ checks with fixes and a summary. The gemini-api fix does not name an npm package: the PRD gives no install command."),
]

# Optional curated descriptions for interaction scenarios. Any scenario
# directory present in <shots-dir> not covered by FRAMES is auto-discovered, so
# newly added scenarios appear in the report without manual list edits.
INTERACTION_DESCS = {
    "02-first-run-80x24": "First run at the 80×24 floor",
    "03-input-editing": "Input editing: cursor, ←/→ insert mid-line, ctrl+a home, ctrl+u clear",
    "04-multiline-paste": "Multi-line paste grows the input instead of scrolling the first line away",
    "06-help-picker": "/help opens the command list; typing filters it",
    "07-model-picker": "/model picker; the pick shows on the input border",
    "08-think-picker": "/think picker with the levels the model supports",
    "09-mode-cycle": "shift+tab cycles ask → accept edits → auto → plan on the chip",
    "10-keybindings": "? lists every binding (TUI-11)",
    "11-streaming": "A reply streaming in, with the running status line, then rendered markdown",
    "13-todo-list": "update_plan as ☒ ◐ ☐ rows",
    "15-approval-destructive": "A destructive command: only yes / no, flagged, never remembered",
    "18-multi-turn-and-rewind": "A second prompt edits a file read on the first; /rewind undoes the last turn",
    "19-history-recall": "↑ recalls the previous prompt",
    "20-esc-interrupt-and-clear": "Esc interrupts the turn; esc esc clears the input",
    "21-long-output-scrollback": "60 lines of output: the start is kept in the terminal's scrollback",
    "22-resize": "Resizing repaints once at the new width (no duplicate transcript)",
    "23-info-commands": "/usage, /cost and /account",
    "24-plugins-panel": "/plugins in the shared bordered panel",
}

PAGE = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Gravity TUI conformance</title>
<style>
:root {{ --bg:#111317; --panel:#1a1d24; --text:#c7cbd1; --dim:#8b9199; --accent:#8ab4f8; --ok:#81c995; --warn:#f6c445; --bad:#f28b82; --rule:#2a2e37; }}
* {{ box-sizing:border-box }}
body {{ margin:0; background:var(--bg); color:var(--text); font:15px/1.5 -apple-system, "Segoe UI", system-ui, sans-serif; }}
main {{ max-width:1500px; margin:0 auto; padding:32px 16px 64px }}
h1 {{ font-size:24px; margin:0 0 4px }} h2 {{ font-size:18px; margin:40px 0 12px }}
p.lead {{ color:var(--dim); margin:0 0 20px; max-width:900px }}
.tally {{ display:flex; gap:24px; flex-wrap:wrap; margin:16px 0 8px; font-variant-numeric:tabular-nums }}
.tally b {{ font-size:22px; display:block; color:var(--text) }} .tally span {{ color:var(--dim); font-size:13px }}
.frame {{ background:var(--panel); border:1px solid var(--rule); border-radius:8px; padding:16px; margin:16px 0 }}
.frame header {{ display:flex; align-items:baseline; gap:12px; flex-wrap:wrap; margin-bottom:6px }}
.frame h3 {{ margin:0; font-size:16px; font-family:ui-monospace, Menlo, monospace; color:var(--accent) }}
.badge {{ font-size:12px; padding:1px 8px; border-radius:10px; border:1px solid currentColor }}
.matches {{ color:var(--ok) }} .differs {{ color:var(--warn) }} .notbuilt {{ color:var(--bad) }}
.note {{ color:var(--dim); margin:0 0 12px; max-width:1100px }}
.pair {{ display:grid; grid-template-columns:1fr 1fr; gap:16px }}
.pair figure, .shots figure {{ margin:0 }}
figcaption {{ color:var(--dim); font-size:12px; margin-bottom:4px }}
img {{ width:100%; height:auto; border-radius:4px; border:1px solid var(--rule); display:block }}
.shots {{ display:grid; grid-template-columns:repeat(auto-fill, minmax(420px, 1fr)); gap:16px }}
.empty {{ border:1px dashed var(--rule); border-radius:4px; padding:24px; color:var(--dim) }}
code {{ font-family:ui-monospace, Menlo, monospace; font-size:13px }}
@media (max-width:900px) {{ .pair {{ grid-template-columns:1fr }} .shots {{ grid-template-columns:1fr }} }}
</style></head><body><main>
<h1>Gravity TUI conformance</h1>
<p class="lead">Every frame of the design of record (<code>docs/design/tui</code>) next to the real <code>gty</code> binary, driven in a
pseudo-terminal against a scripted model and screenshotted. Then every interaction scenario. Generated {when} from commit <code>{commit}</code>.
Re-run: <code>scripts/tui-shots/run.sh</code>.</p>
<div class="tally">
<div><b>{passed}/{total}</b><span>scenarios pass their on-screen checks</span></div>
<div><b class="matches">{n_match}</b><span>frames match</span></div>
<div><b class="differs">{n_differ}</b><span>frames differ, each named below</span></div>
<div><b class="notbuilt">{n_notbuilt}</b><span>frame not built (needs billing)</span></div>
</div>
<h2>Design frames</h2>
{frames}
<h2>Interactions without a frame</h2>
<div class="shots">{interactions}</div>
</main></body></html>
"""


def quantise(src, dst):
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    with Image.open(src) as raw:
        im = raw.convert("RGB")
        im.quantize(colors=64, method=Image.Quantize.MEDIANCUT).save(dst, optimize=True)


def scenario_description(scen):
    if scen in INTERACTION_DESCS:
        return INTERACTION_DESCS[scen]
    label = re.sub(r"^\d+-", "", scen).replace("-", " ").strip()
    return label[:1].upper() + label[1:] if label else scen


def discover_interactions(shots_dir):
    """Return sorted (scenario_dir_name, description) for every captured
    scenario directory in shots_dir not already shown as a design frame."""
    frame_shots = {(scen, shot + ".png") for _, scen, shot, _, _ in FRAMES if scen and shot}
    entries = []
    for entry in sorted(os.listdir(shots_dir)):
        d = os.path.join(shots_dir, entry)
        if not os.path.isdir(d):
            continue
        pngs = sorted(
            f for f in os.listdir(d)
            if f.endswith(".png") and f != "CRASH.png" and (entry, f) not in frame_shots
        )
        if pngs:
            entries.append((entry, scenario_description(entry), pngs))
    return entries


def main():
    shots, design, log, out = sys.argv[1:5]
    if os.path.isdir(out):
        shutil.rmtree(out)
    os.makedirs(out)
    with open(log) as f:
        text = f.read()
    passed = len(re.findall(r"^PASS", text, re.M))
    total = passed + len(re.findall(r"^FAIL", text, re.M))
    commit = subprocess.run(["git", "rev-parse", "--short", "HEAD"], capture_output=True, text=True).stdout.strip()

    frames_html = []
    counts = {"matches": 0, "differs": 0, "not built": 0}
    for name, scen, shot, verdict, note in FRAMES:
        counts[verdict] += 1
        quantise(os.path.join(design, name + ".png"), os.path.join(out, "design", name + ".png"))
        actual = '<div class="empty">Not built: ' + html.escape(note.split(";")[0]) + "</div>"
        if scen:
            src_png = os.path.join(shots, scen, shot + ".png")
            if os.path.exists(src_png):
                rel = f"shots/{scen}/{shot}.png"
                quantise(src_png, os.path.join(out, rel))
                actual = f'<figure><figcaption>gty — scenario {scen}, shot “{shot}”</figcaption><img src="{rel}" alt="gty {name}"></figure>'
            else:
                actual = f'<div class="empty">Missing shot: <code>{html.escape(scen)}/{html.escape(shot)}.png</code></div>'
        cls = verdict.replace(" ", "")
        frames_html.append(
            f'<section class="frame"><header><h3>{name}</h3><span class="badge {cls}">{verdict}</span></header>'
            f'<p class="note">{html.escape(note)}</p><div class="pair">'
            f'<figure><figcaption>design of record</figcaption><img src="design/{name}.png" alt="design {name}"></figure>'
            f"{actual}</div></section>")

    inter_html = []
    for scen, desc, pngs in discover_interactions(shots):
        d = os.path.join(shots, scen)
        for f in pngs:
            rel = f"shots/{scen}/{f}"
            quantise(os.path.join(d, f), os.path.join(out, rel))
            inter_html.append(f'<figure><figcaption>{html.escape(desc)} — <code>{html.escape(scen)}/{html.escape(f[:-4])}</code></figcaption>'
                              f'<img src="{rel}" alt="{html.escape(desc)}"></figure>')

    page = PAGE.format(when=datetime.now().strftime("%-d %b %Y %H:%M"), commit=commit, passed=passed, total=total,
                       n_match=counts["matches"], n_differ=counts["differs"], n_notbuilt=counts["not built"],
                       frames="\n".join(frames_html), interactions="\n".join(inter_html))
    with open(os.path.join(out, "index.html"), "w") as f:
        f.write(page)
    print(os.path.join(out, "index.html"))


if __name__ == "__main__":
    main()
