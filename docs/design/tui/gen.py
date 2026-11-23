import json

# Palette: provisional dark ground, calm by design. Real terminals keep body text at a mid-grey
# (~6:1), not near-white, and spend brightness sparingly — so body is #9299A4, emphasis is a
# modest lift + weight rather than pure white, and the status hues are desaturated. Focus shares
# the accent hue (like Claude Code's single colour). Role ladder: dim < text < strong, all held
# above their floors. Real seed chosen in M4 (PRD TUI-2).
ROLES = {
    "surface":      {"bg": "#1A1D24"},   # lifted slate ground (like Gemini's hero cards), not near-black
    "text":         {"fg": "#9AA0A6"},   # Google dark secondary grey — calm body
    "text-strong":  {"fg": "#C7CBD1"},   # emphasis = a small lift + light weight, not a glare
    "text-dim":     {"fg": "#767C84"},   # recessive, but holds ≥3:1 on the lifted ground
    "border":       {"fg": "#6B7079"},   # structural lines — lifted to clear 3:1 on the new surface
    "accent":       {"fg": "#8AB4F8"},   # Google/Gemini dark-mode blue — the brand accent; also the focus colour
    "border-focus": {"fg": "#8AB4F8"},
    "ok":           {"fg": "#81C995"},   # Google dark-theme green
    "warn":         {"fg": "#F6C445"},   # Google dark-theme amber
    "danger":       {"fg": "#F28B82"},   # Google dark coral-red — the warm end of the Gemini wave
    # diff bands: the status fg sits on a dark tinted row (real terminals band the whole line).
    # fg reuses ok/danger so the frame gains no new foreground colour, only a background.
    "diff-add":     {"fg": "#81C995", "bg": "#18331F"},
    "diff-del":     {"fg": "#F28B82", "bg": "#3F2420"},
}

# ---------- primitives ----------
def frame(title, root, cols=100, rows=32):
    return {"schema": "tui-design/spec/1", "title": title, "size": {"cols": cols, "rows": rows},
            "theme": "dark", "roles": ROLES, "alt_screen": True, "root": root}

def L(s, role="text"):                       # one transcript line
    return {"h": 1, "text": {"lines": [s], "role": role}}

def BLANK(h=1): return {"h": h, "blank": {}}
def FILL():     return {"flex": 1, "blank": {}}

def rule(width=46, role="text-dim"):         # thin left-aligned separator (Grok ⸻ style)
    return L("─" * width, role)

def band(s, role, cols=98):                  # a diff row tinted across its whole width
    s = s[:cols]
    return {"h": 1, "text": {"lines": [s + " " * (cols - len(s))], "role": role}}

# Input is the ONE box. Mode chip rides the top-left border, model+level the top-right,
# context+cost the bottom rule. Focus is carried on two channels (border colour + title),
# which is what a terminal must do in place of a shadow or a glow.
def inputbox(text="› ", model="argon · high", mode="accept edits", meta="24% context · $0.04"):
    return {"h": 3, "panel": {"border": "round", "border_role": "border-focus", "focus": True,
            "pad": 0, "title": mode, "shelf_right": model, "shelf_bottom_right": meta,
            "child": {"text": {"lines": [text], "role": "text"}}}}

# Footer = one dim keybar line, left-aligned (no row arithmetic, so it cannot collapse a spacer).
def keys(cols=100):
    full = "tab accept   ·   shift+tab mode   ·   /  commands   ·   ctrl+c stop"
    tight = "tab accept · shift+tab mode · ctrl+c stop"
    return L(tight if cols < 92 else full, "text-dim")

def screen(lines, inp="› ", model="argon · high", mode="accept edits",
           meta="24% context · $0.04", status=None, cols=100, rows=32):
    children = [{"flex": 1, "dir": "col", "gap": 0, "children": list(lines)}]
    if status:
        children.append(L(status, "accent"))     # live status line, just above the input
    children.append(inputbox(inp, model, mode, meta))
    children.append(keys(cols))
    return frame("gravity", {"dir": "col", "gap": 0, "children": children}, cols, rows)

F = {}

# ---- ideal: inline receipt transcript (⏺ call / ⎿ result), todos, running step ----
F["main-ideal"] = screen([
    L("› add a rate limiter to the login route and cover it with a test", "text-strong"),
    BLANK(),
    L("I'll add a token-bucket limiter to POST /login, then a test that trips it.", "text"),
    BLANK(),
    L("⏺ Grep(\"login\")", "accent"),              L("  ⎿ 4 matches", "text-dim"),
    L("⏺ Read(routes/auth.ts)", "accent"),         L("  ⎿ 80 lines", "text-dim"),
    L("⏺ Update(routes/auth.ts)", "accent"),       L("  ⎿ +18 −0   ctrl+o to expand", "ok"),
    L("⏺ Update(routes/auth.test.ts)", "accent"),  L("  ⎿ +24 −0", "ok"),
    L("⏺ Update Todos", "accent"),
    L("  ⎿ ☒ read the route and its tests", "text-dim"),
    L("     ☒ add the token-bucket limiter", "text-dim"),
    L("     ☒ write the test", "text-dim"),
    L("     ◐ run the test", "text"),
    L("     ☐ commit", "text-dim"),
    L("⏺ Bash(npm test -- auth)", "accent"),
    FILL(),
    L("Tests pass (14/14). The limiter allows 5 attempts per minute per IP, then", "text"),
    L("returns 429 with a Retry-After header. Want me to commit this?", "text"),
], status="⏺ running npm test -- auth … 12s   ·   esc to interrupt", meta="24% context · $0.04")

# ---- 80x24 floor ----
F["main-ideal-80"] = screen([
    L("› add a rate limiter to /login and test it", "text-strong"), BLANK(),
    L("Adding a token-bucket limiter, then a test.", "text"), BLANK(),
    L("⏺ Update(routes/auth.ts)", "accent"),      L("  ⎿ +18 −0  ctrl+o", "ok"),
    L("⏺ Update(routes/auth.test.ts)", "accent"), L("  ⎿ +24 −0", "ok"),
    L("⏺ Bash(npm test -- auth)", "accent"),
    FILL(),
    L("Tests pass (14/14). Commit?", "text"),
], status="⏺ running … 12s · esc to interrupt", model="argon", mode="accept",
   meta="24% · $0.04", cols=80, rows=24)

# ---- empty / first run (banner at TOP, left-aligned — Codex/Claude, not centered) ----
F["main-empty"] = screen([
    L("gravity", "accent"),
    L("a coding agent for gemini  ·  argon · high  ·  ~/dev/acme-api", "text-dim"),
    rule(44),
    BLANK(),
    L("ask it to build, fix or explain something — for example", "text"),
    L("  add a rate limiter to the login route and test it", "text-strong"),
    BLANK(),
    L("/help  commands    ·    /model  choose a model    ·    /usage  credits", "text-dim"),
    FILL(),
], inp="› add a rate limiter to the login route and cover it with a test",
   mode="ask every edit", meta="0% context · $0.00")

# ---- diff (expanded) ----
F["main-diff"] = screen([
    L("⏺ Update(routes/auth.ts)   ctrl+o to collapse", "accent"),
    L("  ⎿  12    import { Router } from 'express'", "text-dim"),
    band("     13  + import { rateLimit } from '../mw/limit'", "diff-add"),
    L("     14", "text-dim"),
    L("     15    const r = Router()", "text-dim"),
    band("     16  + const loginLimit = rateLimit({ max: 5, window: '1m' })", "diff-add"),
    band("     17  + r.post('/login', loginLimit, loginHandler)", "diff-add"),
    band("     18  − r.post('/login', loginHandler)", "diff-del"),
    BLANK(),
    L("⏺ Update(routes/auth.test.ts)", "accent"),  L("  ⎿ +24 −0   ctrl+o to expand", "ok"),
    FILL(),
    L("Both edits applied. Running the test next.", "text-strong"),
], meta="26% context · $0.05")

# ---- approval (inline numbered prompt — Claude-Code style) ----
F["main-approval"] = screen([
    L("The migration must run before the test. I'd run:", "text"),
    BLANK(),
    L("  npm run db:migrate -- --env test", "text-strong"),
    L("  reviewer · reversible · local · writes ./.tmp only", "text-dim"),
    BLANK(),
    L("Do you want to run this command?", "text"),
    L("  1. Yes", "text"),
    L("  2. Yes, and don't ask again this session", "text"),
    L("  3. Yes, and add an allow rule to policy", "text"),
    L("❯ 4. No, tell gravity what to do differently", "accent"),
    FILL(),
], inp="› ", mode="ask", meta="22% context · $0.04")

# ---- error / refusal (inline, no box) ----
F["main-error"] = screen([
    L("› ok, deploy it to staging", "text-strong"),
    BLANK(),
    L("✗ Blocked — the subscription sign-in has expired, so the call was refused.", "danger"),
    L("  a refresh was tried once and failed. nothing was deployed.", "text-dim"),
    BLANK(),
    L("  fix     run  gty auth login  to sign in again, then retry", "text-strong"),
    L("  or      switch to a metered key with  gty auth switch <id>", "text-dim"),
    L("  reason  SUBSCRIPTION_AUTH_EXPIRED", "text-dim"),
    FILL(),
], inp="› ", mode="auto", meta="31% context · $0.13")

# ---- done ----
F["main-done"] = screen([
    L("⏺ Bash(npm test -- auth)", "accent"),              L("  ⎿ 14/14 pass · 3.1s", "ok"),
    L("⏺ Bash(git commit -m \"rate-limit login\")", "accent"), L("  ⎿ 1 file changed", "ok"),
    FILL(),
    L("✓ Done — rate limiter added and committed; tests pass (14/14).", "text-strong"),
    L("  verified by  npm test -- auth   ·   2 files · +42 −1", "text-dim"),
    BLANK(),
    L("  /rewind to undo   ·   /cost for the breakdown", "text-dim"),
], meta="31% context · $0.13")

# ---- research (inline background job) ----
F["research"] = screen([
    L("› /research best-practice 429 Retry-After header semantics", "text-strong"),
    BLANK(),
    L("⏺ Deep Research  —  managed agent on your plan credits", "accent"),
    L("  ⎿ ☒ planned 6 sub-questions", "text-dim"),
    L("     ☒ searched the web · 41 sources", "text-dim"),
    L("     ◐ reading rfc 6585 and vendor docs", "text"),
    L("     ☐ draft the report", "text-dim"),
    FILL(),
    L("I'll fold the findings in when it lands — keep working, esc leaves it running.", "text"),
], status="⏺ deep research … 2m14s   ·   $0.00 (plan credits)   ·   esc to background",
   inp="› ", mode="auto", meta="18% context · $0.21")

# ---- slash command palette (popup above the input) ----
def slash_popup():
    rows = [["/model", "choose the gemini model"],
            ["/think", "set the thinking level"],
            ["/usage", "remaining quota and credits"],
            ["/research", "deep research, in the background"],
            ["/rewind", "undo to an earlier turn"],
            ["/account", "switch account"],
            ["/mode", "plan · ask · accept-edits · auto"]]
    return {"h": 9, "panel": {"border": "round", "border_role": "border-focus", "focus": True,
            "title": "commands", "shelf_right": "type to filter", "pad": 0,
            "child": {"table": {"selected": 2, "selected_marker": "❯", "header": False, "gap": 2,
                      "columns": [{"name": "c", "w": 10, "role": "accent"}, {"name": "d", "w": 44}],
                      "rows": rows}}}}
F["slash"] = frame("gravity", {"dir": "col", "gap": 0, "children": [
    {"flex": 1, "dir": "col", "gap": 0, "children": [FILL(), L("Tests pass. Want me to commit this?", "text-strong")]},
    slash_popup(),
    inputbox("› /u", "argon · high", "accept edits", "24% context · $0.04"),
    keys(100)]})

# ---- usage (borderless command output) ----
F["usage"] = frame("gty usage", {"dir": "col", "gap": 0, "children": [
    {"flex": 1, "dir": "col", "gap": 0, "children": [
        L("gty usage", "accent"),
        L("account  luke · NH3  (subscription)    ·    as of 14:32", "text-dim"),
        BLANK(),
        L("subscription quota  ·  remaining per model  ·  resets in 28m", "text-dim"),
        {"h": 5, "table": {"gap": 2, "header": False,
            "columns": [{"name": "m", "w": 20}, {"name": "bar", "w": 24}, {"name": "r", "w": 6, "align": "right"}],
            "rows": [["gemini-4-argon", "████████████████░░░░", "83%"],
                     ["gemini-4-carbon", "██████████████████░░", "92%"],
                     ["gemini-4-neon", "███████████░░░░░░░░░░", "55%"],
                     ["gemini-4-hydrogen", "████████████████████", "100%"]]}},
        BLANK(),
        L("api-key account  ·  Google AI Pro plan credits", "text-dim"),
        L("  plan credits   $7.20 of $10.00 left   ·   resets 1 Dec", "text-strong"),
        L("  this session   $0.13 · 41.0k tok · 71% cached", "text"),
        FILL(),
        L("deep research and media tools draw on the plan credits — gty usage --explain", "text-dim")]},
    inputbox("› ", "argon · high", "accept edits", "31% context · $0.13"),
    keys(100)]})

# ---- auth (borderless list) ----
F["auth"] = frame("gty auth list", {"dir": "col", "gap": 0, "children": [
    {"flex": 1, "dir": "col", "gap": 0, "children": [
        L("gty auth list    ·    enter to switch · n to add", "accent"),
        BLANK(),
        {"h": 5, "table": {"selected": 0, "selected_marker": "❯", "gap": 2,
            "columns": [{"name": "ACCOUNT", "w": 16}, {"name": "MODE", "w": 14},
                        {"name": "TIER", "w": 12}, {"name": "LEFT", "w": 10, "align": "right"}],
            "rows": [["luke · NH3", "subscription", "business", "83%"],
                     ["luke@gmail", "api-key", "AI Pro", "$7.20"],
                     ["acme-vertex", "vertex", "—", "metered"]]}},
        BLANK(),
        L("failover   luke · NH3  →  luke@gmail", "text"),
        L("           when the subscription hits its limit, calls move to the AI Pro key.", "text-dim"),
        FILL()]},
    inputbox("› ", "argon · high", "accept edits", "24% context · $0.04"),
    keys(100)]})

# ---- doctor (borderless checks) ----
F["doctor"] = frame("gty doctor", {"dir": "col", "gap": 0, "children": [
    {"flex": 1, "dir": "col", "gap": 0, "children": [
        L("gty doctor    ·    9 checks", "accent"),
        BLANK(),
        L("✓ sandbox       bubblewrap available", "ok"),
        L("✓ account       luke · NH3 signed in · 83% quota", "ok"),
        L("✓ agy binary    1.5.14 · credentials readable", "ok"),
        L("✓ backend       cloudcode-pa.googleapis.com reachable", "ok"),
        L("⚠ api-key       none configured — deep research and media tools are off", "warn"),
        L("                fix  gty usage --explain  to set up a key and claim plan credits", "text-dim"),
        L("✓ mcp           router on :8879 · 21 servers", "ok"),
        L("✓ terminal      truecolor · 100×32 · OSC 11 ok", "ok"),
        L("✗ gemini-api    not installed — media tools off (research still works)", "danger"),
        L("                fix  npm i -g @google/gemini-api   (optional)", "text-dim"),
        FILL(),
        L("7 ok · 1 warning · 1 missing (optional)", "text-strong")]},
    inputbox("› ", "argon · high", "accept edits", "24% context · $0.04"),
    keys(100)]})

for n, s in F.items():
    json.dump(s, open(f"specs/{n}.json", "w"), indent=2, ensure_ascii=False)
print("wrote", len(F), "specs")
