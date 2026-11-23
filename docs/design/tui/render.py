import json, html, glob, os
META=[  # name, size, caption
 ("main-ideal","100x32","Session · ideal — an inline transcript of tool receipts (⏺ call / ⎿ result), a live todo list, the running step on the status line, and the one input box with its mode chip and model on the border"),
 ("main-ideal-80","80x24","Session · ideal at the 80×24 floor — same layout holds, content trimmed"),
 ("main-empty","100x32","Session · first run — names the action that fills it and shows the input format"),
 ("main-approval","100x32","Interaction · command approval — the reviewer's fields and the four scopes, inline at the command"),
 ("main-diff","100x32","Interaction · an edit expanded to a diff; the next edit stays collapsed with its expand hint"),
 ("main-error","100x32","State · a refusal — what happened, the fix first, the reason code last; quota at 0%"),
 ("main-done","100x32","State · done — the outcome, what verified it, and what changed"),
 ("slash","100x32","Interaction · the command palette, filtered, with the selected row marked"),
 ("research","100x32","Interaction · deep research running as a background job; esc leaves it and you keep working"),
 ("usage","100x32","gty usage — subscription quota per model, and the api-key plan credits"),
 ("auth","100x32","gty auth list — accounts, the active one marked, and the failover chain"),
 ("doctor","100x32","gty doctor — one pass/fail line per check, each failure carrying its fix"),
]
def esc(c): return html.escape(c) if c.strip() else ("&nbsp;" if c==" " else html.escape(c))
def render(path):
    d=json.load(open(path)); out=[]
    for row in d['cells']:
        spans=[]; run=[]; cur=None
        def flush():
            if not run: return
            fg,bg,bold,dim,rev=cur
            if rev: fg,bg=bg,fg
            st=f"color:{fg};background:{bg}"
            if bold: st+=";font-weight:500"
            if dim: st+=";opacity:.62"
            spans.append(f'<span style="{st}">'+''.join(run)+'</span>')
        for cell in row:
            key=(cell['fg'],cell['bg'],cell['bold'],cell['dim'],cell['reverse'])
            if key!=cur: flush(); run=[]; cur=key
            run.append(esc(cell['ch']))
        flush(); out.append(''.join(spans))
    return '\n'.join(out)
cards=[]
for name,size,cap in META:
    f=f"frames/{name}-{size}.json"
    if not os.path.exists(f): continue
    cards.append(f'<section class="card"><h2>{html.escape(name)} <span class="sz">{size}</span></h2><p class="cap">{html.escape(cap)}</p><pre class="frame">{render(f)}</pre></section>')
page=f'''<!doctype html><html lang="en-AU"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Gravity TUI mock</title>
<style>
:root{{--bg:#0E0F12;--panel:#1A1D24;--ink:#C7CBD1;--dim:#7E8692;--line:#262932;--accent:#8AB4F8}}
*{{box-sizing:border-box}} body{{margin:0;background:var(--bg);color:var(--ink);font:15px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',system-ui,sans-serif;padding:32px 16px 80px}}
.wrap{{max-width:980px;margin:0 auto}} h1{{font-weight:650;letter-spacing:-.01em;margin:0 0 4px}} .lede{{color:var(--dim);margin:0 0 28px;max-width:70ch}}
.card{{margin:0 0 28px;border:1px solid var(--line);border-radius:10px;overflow:hidden;background:#14161b}}
.card h2{{font:600 14px/1 ui-monospace,SFMono-Regular,Menlo,monospace;margin:0;padding:14px 16px 0;color:var(--accent)}}
.card h2 .sz{{color:var(--dim);font-weight:400;margin-left:8px}}
.cap{{color:var(--dim);font-size:13px;margin:6px 16px 12px;max-width:80ch}}
pre.frame{{margin:0;padding:14px 16px 20px;background:var(--panel);overflow-x:auto;font:13px/1.45 ui-monospace,'SF Mono',SFMono-Regular,Menlo,Consolas,monospace;-webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale;tab-size:1}}
footer{{color:var(--dim);font-size:13px;max-width:80ch;margin:8px auto 0;max-width:980px}}
</style></head><body><div class="wrap">
<h1>Gravity TUI</h1>
<p class="lede">A composed mock of the terminal UI from the PRD (§16). The layout follows the inline, borderless grammar that Claude Code, Codex and Grok's own terminals share — a flowing transcript on the ground, tool work shown as ⏺/⎿ receipts, and a single bordered input carrying the mode and model on its rule — rather than a panelled dashboard. Every frame was compiled from a declarative spec by the tui-design compiler (the cell arithmetic is the tool's, not drawn by hand) and passed the design and arithmetic gates with 0 findings. Colours are provisional; the seed is chosen in M4. These are design frames, not a running program.</p>
{''.join(cards)}
</div><footer>12 frames · palette drawn from Gemini's brand language (design.google) — vivid Gemini blue <code>#8AB4F8</code> as the one dominant accent and focus colour, on a near-black ground, with calm grey body text and Google's dark-theme green/amber/coral for status. All 12 pass <code>--gate --strict</code> with 0 findings. Build target is Go + Bubble Tea (PRD §16.3).</footer>
</body></html>'''
open('gravity-tui.html','w').write(page); print("wrote gravity-tui.html ·",len(cards),"frames")
