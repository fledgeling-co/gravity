"""Generate the TUI screenshot scenarios (scenarios/*.json).

Each scenario drives one use case of the interactive TUI or a CLI screen, with
on-screen expectations taken from the design of record
(docs/design/tui/specs/*.json, PRD §16). Run:  python3 gen_scenarios.py
"""

import json
import os

HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(HERE, "scenarios")

AUTH_TS = """import { Router } from 'express'

const r = Router()

r.post('/login', loginHandler)

export default r
"""
WORKSPACE = {"files": {
    "routes/auth.ts": AUTH_TS,
    "routes/auth.test.ts": "import r from './auth'\n\ntest('login', () => {})\n",
    "package.json": '{ "name": "acme-api", "scripts": { "test": "echo 14 passing" } }\n',
    "README.md": "# acme-api\n",
}}

EDIT = {"name": "edit", "args": {"path": "routes/auth.ts", "edits": [
    {"target": "import { Router } from 'express'\n",
     "replacement": "import { Router } from 'express'\nimport { rateLimit } from '../mw/limit'\n"},
    {"target": "r.post('/login', loginHandler)",
     "replacement": "const loginLimit = rateLimit({ max: 5, window: '1m' })\nr.post('/login', loginLimit, loginHandler)"},
]}}

PLAN = {"name": "update_plan", "args": {"items": [
    {"id": "1", "text": "read the route and its tests", "status": "done"},
    {"id": "2", "text": "add the token-bucket limiter", "status": "done"},
    {"id": "3", "text": "write the test", "status": "done"},
    {"id": "4", "text": "run the test", "status": "in_progress"},
    {"id": "5", "text": "commit", "status": "pending"},
]}}

PROMPT = "add a rate limiter to the login route and cover it with a test"


def usage(i=1200, o=300):
    return {"usage": {"in": i, "out": o}}


S = []


def scenario(name, steps, model=None, expect=None, reject=None, **kw):
    sc = {"name": name, "size": kw.pop("size", [100, 32]), "workspace": kw.pop("workspace", WORKSPACE),
          "model": model or [], "steps": steps, "expect": expect or {}, "reject": reject or {}}
    sc.update(kw)
    S.append(sc)


# --- first run -----------------------------------------------------------------
scenario("01-first-run", [["shot", "launch"], ["wait", 2.2], ["shot", "settled"]],
         args=[],
         expect={"settled": ["gravity", "a coding agent for gemini", "ask it to build, fix or explain",
                             "/help", "ask every edit", "gemini-4-argon", "tab accept", "shift+tab mode"]},
         reject={"settled": ["g r a v i t y"]})

scenario("02-first-run-80x24", [["wait", 2.2], ["shot", "settled"]], size=[80, 24],
         expect={"settled": ["gravity", "ask", "tab accept"]})

# --- input editing ---------------------------------------------------------------
scenario("03-input-editing", [
    ["type", "fix the bug"], ["shot", "typed"],
    ["key", "left"], ["key", "left"], ["key", "left"], ["type", "login "], ["shot", "inserted-mid"],
    ["key", "ctrl+a"], ["type", "please "], ["shot", "home-insert"],
    ["key", "ctrl+u"], ["shot", "cleared-to-start"],
], args=["--no-splash"],
    expect={"typed": ["fix the bug"], "inserted-mid": ["fix the login bug"],
            "home-insert": ["please fix the login bug"]})

scenario("04-multiline-paste", [
    ["paste", "line one\nline two\nline three"], ["shot", "pasted"],
], args=["--no-splash"], expect={"pasted": ["line one", "line two", "line three"]})

# --- the slash palette and pickers ---------------------------------------------------
scenario("05-palette", [
    ["type", "/"], ["shot", "slash"], ["type", "u"], ["shot", "filtered"],
    ["key", "down"], ["shot", "moved"], ["key", "esc"], ["shot", "closed"],
], args=["--no-splash"], expect={"slash": ["commands", "type to filter"], "filtered": ["/usage"]})

scenario("06-help-picker", [
    ["type", "/help"], ["key", "enter"], ["shot", "open"], ["type", "mod"], ["shot", "filtered"],
    ["key", "esc"], ["shot", "closed"],
], args=["--no-splash"], expect={"open": ["/account"], "filtered": ["/model", "/mode"]})

scenario("07-model-picker", [
    ["type", "/model"], ["key", "enter"], ["shot", "open"], ["key", "down"], ["key", "enter"],
    ["shot", "switched"],
], args=["--no-splash"], expect={"open": ["gemini-4-argon", "gemini-4-carbon"], "switched": ["gemini-4-carbon"]})

scenario("08-think-picker", [
    ["type", "/think"], ["key", "enter"], ["shot", "open"], ["type", "high"], ["key", "enter"],
    ["shot", "set"],
], args=["--no-splash"], expect={"open": ["default", "low", "medium", "high"], "set": ["high"]})

scenario("09-mode-cycle", [
    ["key", "shift+tab"], ["shot", "accept-edits"], ["key", "shift+tab"], ["shot", "auto"],
    ["key", "shift+tab"], ["shot", "plan"], ["key", "shift+tab"], ["shot", "ask"],
], args=["--no-splash"], expect={"accept-edits": ["accept edits"], "auto": ["auto"], "plan": ["plan"]})

scenario("10-keybindings", [["type", "?"], ["shot", "help"], ["key", "esc"], ["shot", "closed"]],
         args=["--no-splash"], expect={"help": ["esc", "shift+tab", "ctrl+o"]})

# --- a turn ------------------------------------------------------------------------------
scenario("11-streaming", [
    ["type", "explain the login route"], ["key", "enter"], ["wait", 1.2], ["shot", "streaming"],
    ["wait", 3.0], ["shot", "done"],
], args=["--no-splash"], model=[[
    {"text": "The login route "}, {"text": "is a single POST handler ", "delay": 0.9},
    {"text": "with **no rate limiting**.\n\n", "delay": 0.9},
    {"text": "- it accepts any number of attempts\n- it has no test for abuse\n", "delay": 0.9},
    usage(),
]], expect={"streaming": ["esc to interrupt"], "done": ["no rate limiting", "it accepts any number of attempts"]},
    reject={"done": ["**no rate limiting**"]})

scenario("12-tools-and-edit", [
    ["key", "shift+tab"], ["type", PROMPT], ["key", "enter"], ["wait", 2.0], ["shot", "receipts"],
    ["key", "ctrl+o"], ["shot", "expanded"], ["key", "ctrl+o"], ["shot", "collapsed"],
], args=["--no-splash"], model=[
    [{"text": "I'll add a token-bucket limiter to POST /login, then a test that trips it.\n"},
     {"call": {"name": "grep_search", "args": {"query": "login"}}}, usage()],
    [{"call": {"name": "view_file", "args": {"path": "routes/auth.ts"}}}, usage()],
    [{"call": EDIT}, usage()],
    [{"call": PLAN}, usage()],
    [{"text": "Edited the route. Want me to run the tests?"}, usage(1500, 200)],
], expect={"receipts": ["Grep(", "login", "Read(routes/auth.ts)", "Update(routes/auth.ts)", "+3", "ctrl+o"],
           "expanded": ["rateLimit", "loginLimit"], "collapsed": ["ctrl+o to expand"]})

scenario("25-ideal-80x24", [
    ["key", "shift+tab"], ["type", "add a rate limiter to /login and test it"], ["key", "enter"], ["wait", 1.8],
    ["shot", "approval-80"], ["type", "1"], ["wait", 1.5], ["shot", "ideal"],
], args=["--no-splash"], size=[80, 24], model=[
    [{"text": "Adding a token-bucket limiter, then a test.\n"},
     {"call": {"name": "view_file", "args": {"path": "routes/auth.ts"}}}, usage()],
    [{"call": EDIT}, usage()],
    [{"call": {"name": "run_command", "args": {"command": "npm test"}}}, usage()],
    [{"text": "Tests pass (14/14). Commit?"}, usage()],
], expect={"approval-80": ["npm test", "Do you want to run this command?"],
           "ideal": ["Update(routes/auth.ts)", "Bash(npm test)", "accept", "tab accept"]})

scenario("13-todo-list", [
    ["key", "shift+tab"], ["key", "shift+tab"], ["type", PROMPT], ["key", "enter"], ["wait", 1.5],
    ["shot", "todos"],
], args=["--no-splash"], model=[[{"call": PLAN}, usage()], [{"text": "Plan set."}, usage()]],
    expect={"todos": ["read the route and its tests", "run the test", "commit"]})

scenario("14-approval", [
    ["type", "run the tests"], ["key", "enter"], ["wait", 1.0], ["shot", "asked"],
    ["key", "down"], ["shot", "moved"], ["type", "1"], ["wait", 1.5], ["shot", "ran"],
], args=["--no-splash"], model=[
    [{"text": "I'll run the test suite.\n"}, {"call": {"name": "run_command", "args": {"command": "npm test"}}}, usage()],
    [{"text": "Tests pass (14/14)."}, usage()],
], expect={"asked": ["npm test", "Do you want to run this command?", "Yes", "don't ask again",
                     "add an allow rule to policy: the command npm test", "❯ 4. No, tell gravity what to do differently"],
           "ran": ["Tests pass"]})

scenario("15-approval-destructive", [
    ["key", "shift+tab"], ["key", "shift+tab"], ["type", "clean the build"], ["key", "enter"], ["wait", 1.0],
    ["shot", "asked"],
], args=["--no-splash"], model=[
    [{"call": {"name": "run_command", "args": {"command": "rm -rf build"}}}, usage()],
    [{"text": "ok"}, usage()],
], expect={"asked": ["rm -rf build", "Yes"]}, reject={"asked": ["don't ask again"]})

scenario("16-error", [
    ["type", "deploy it to staging"], ["key", "enter"], ["wait", 1.2], ["shot", "error"],
], args=["--no-splash"], model=[[{"error": 503, "body": {"error": {"code": 503, "status": "UNAVAILABLE",
                                                                  "message": "The model is overloaded. Please try again later."}}}]],
    env={"GRAVITY_MODEL_RETRIES": "0"},  # the error screen itself; retries are scenario 33
    expect={"error": ["✗", "overloaded", "reason"]})

scenario("33-retry", [
    ["type", "summarise the readme"], ["key", "enter"], ["wait", 0.4], ["shot", "waiting"], ["wait", 2.6], ["shot", "answered"],
], args=["--no-splash"], model=[
    [{"error": 503, "body": {"error": {"code": 503, "status": "UNAVAILABLE", "message": "The model is overloaded."}}}],
    [{"text": "The README explains how to run the service locally."}, usage(900, 40)],
], env={"GRAVITY_MODEL_RETRIES": "4"},
    expect={"waiting": ["busy (503)", "retry 1 of 4"], "answered": ["busy (503)", "explains how to run"]},
    reject={"answered": ["✗"]})

scenario("34-resume-offer", [
    ["shot", "offer"], ["type", "/resume"], ["key", "enter"], ["wait", 0.4], ["shot", "resumed"],
], args=["--no-splash"],
    seed_session={"id": "prev-session", "history": '[{"role":"user","parts":[{"text":"add a rate limiter"}]},{"role":"model","parts":[{"text":"Added the limiter and the tests pass."}]},{"role":"user","parts":[{"text":"now log blocked attempts"}]}]',
                  "events": '{"seq":1,"type":"session_start"}\n'},
    expect={"offer": ["previous session", "3 turns", "/resume"],
            "resumed": ["resumed", "3 turns"]})

scenario("17-done-summary", [
    ["key", "shift+tab"], ["key", "shift+tab"], ["type", PROMPT], ["key", "enter"], ["wait", 2.5],
    ["shot", "done"],
], args=["--no-splash"], model=[
    [{"call": {"name": "view_file", "args": {"path": "routes/auth.ts"}}}, usage()],
    [{"call": EDIT}, usage()],
    [{"call": {"name": "run_command", "args": {"command": "npm test"}}}, usage()],
    [{"text": "Rate limiter added; tests pass (14/14)."}, usage(1600, 120)],
], expect={"done": ["✓", "Done", "verified by", "npm test", "/rewind"]})

scenario("18-multi-turn-and-rewind", [
    ["key", "shift+tab"], ["type", "add the limiter"], ["key", "enter"], ["wait", 1.5], ["shot", "turn1"],
    ["type", "now also log blocked attempts"], ["key", "enter"], ["wait", 1.5], ["shot", "turn2"],
    ["type", "/rewind"], ["key", "enter"], ["shot", "rewound"],
], args=["--no-splash"], model=[
    [{"call": {"name": "view_file", "args": {"path": "routes/auth.ts"}}}, usage()],
    [{"call": EDIT}, usage()],
    [{"text": "Limiter added."}, usage()],
    [{"call": {"name": "edit", "args": {"path": "routes/auth.ts", "edits": [
        {"target": "export default r", "replacement": "// log blocked attempts\nexport default r"}]}}}, usage()],
    [{"text": "Logging added."}, usage()],
], expect={"turn2": ["Logging added"], "rewound": ["rewound"]},
    reject={"turn2": ["not read this session"]})

scenario("19-history-recall", [
    ["type", "first prompt"], ["key", "enter"], ["wait", 1.0], ["key", "up"], ["shot", "recalled"],
], args=["--no-splash"], model=[[{"text": "ok"}, usage()]], expect={"recalled": ["first prompt"]})

scenario("20-esc-interrupt-and-clear", [
    ["type", "write a long essay"], ["key", "enter"], ["wait", 0.6], ["key", "esc"], ["wait", 0.5],
    ["shot", "interrupted"], ["type", "draft"], ["key", "esc"], ["shot", "after-one-esc"],
    ["key", "esc"], ["shot", "after-two-esc"],
], args=["--no-splash"], model=[[{"text": "Once upon a time"}, {"sleep": 8}, {"text": " the end"}]],
    expect={"interrupted": ["interrupted"], "after-one-esc": ["draft"]},
    reject={"after-two-esc": ["draft"]})

scenario("21-long-output-scrollback", [
    ["type", "list everything"], ["key", "enter"], ["wait", 1.5], ["shot", "end"],
], args=["--no-splash"], size=[100, 24],
    model=[[{"text": "".join(f"line {i:02d} of the long answer\n" for i in range(1, 61))}, usage()]],
    expect={"end": ["line 60 of the long answer"]}, scrollback_expect=["line 01 of the long answer"])

scenario("22-resize", [
    ["type", "hello"], ["key", "enter"], ["wait", 1.0], ["resize", 80, 24], ["shot", "80x24"],
    ["resize", 120, 36], ["shot", "120x36"],
], args=["--no-splash"], model=[[{"text": "Hi — what should we work on?"}, usage()]],
    expect={"80x24": ["tab accept"], "120x36": ["tab accept"]},
    once={"80x24": ["› hello", "what should we work on"], "120x36": ["› hello", "what should we work on"]})

scenario("23-info-commands", [
    ["type", "/usage"], ["key", "enter"], ["shot", "usage"],
    ["type", "/cost"], ["key", "enter"], ["shot", "cost"],
    ["type", "/account"], ["key", "enter"], ["shot", "account"],
], args=["--no-splash"], expect={"usage": ["api-key"], "cost": ["this session", "tokens"]})

scenario("24-plugins-panel", [["type", "/plugins"], ["key", "enter"], ["shot", "panel"], ["key", "esc"],
                              ["shot", "closed"]], args=["--no-splash"], expect={"panel": ["plugins", "marketplaces", "skills", "esc back"]})

# --- CLI screens ---------------------------------------------------------------------------
scenario("30-cli-doctor", [["wait", 1.5], ["shot", "doctor"]], args=["doctor"],
         expect={"doctor": ["sandbox", "terminal"]})
scenario("31-cli-auth-list", [["wait", 1.0], ["shot", "auth"]], args=["auth", "list"],
         expect={"auth": ["api-key"]})
scenario("32-cli-usage", [["wait", 1.0], ["shot", "usage"]], args=["usage"], expect={"usage": ["api-key"]})

os.makedirs(OUT, exist_ok=True)
for f in os.listdir(OUT):
    if f.endswith(".json"):
        os.remove(os.path.join(OUT, f))
for sc in S:
    with open(os.path.join(OUT, sc["name"] + ".json"), "w") as f:
        json.dump(sc, f, indent=1)
print(f"wrote {len(S)} scenarios to {OUT}")
