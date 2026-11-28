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
    ["shot", "offer"], ["type", "/resume"], ["key", "enter"], ["shot", "picker"], ["key", "enter"], ["wait", 0.4], ["shot", "resumed"],
], args=["--no-splash"],
    seed_session={"id": "prev-session", "history": '[{"role":"user","parts":[{"text":"add a rate limiter"}]},{"role":"model","parts":[{"text":"Added the limiter and the tests pass."}]},{"role":"user","parts":[{"text":"now log blocked attempts"}]}]',
                  "events": '{"seq":1,"type":"session_start"}\n'},
    expect={"offer": ["previous session", "2 turns", "/resume"],
            "picker": ["resume session", "add a rate limiter"],
            "resumed": ["resumed", "prev-session", "2 turns restored"]})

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

# --- exhaustive interactive TUI validation (scenarios 35..44) ------------------------------
scenario("35-login-masked-and-esc", [
    ["type", "/login"], ["key", "enter"], ["shot", "prompt"],
    ["type", "secret-test-key"], ["shot", "masked"],
    ["key", "esc"], ["shot", "cancelled"],
], args=["--no-splash"],
    expect={"prompt": ["Paste your Gemini API key"], "masked": ["•••••"], "cancelled": ["tab accept"]},
    reject={"masked": ["secret-test-key"], "cancelled": ["Paste your Gemini API key"]})

scenario("36-approval-scopes-and-decline", [
    # 1. Edit approval in ask mode -> decline via 'n' (stops turn immediately)
    ["type", "edit auth and run tests"], ["key", "enter"], ["wait", 1.0], ["shot", "edit-asked"],
    ["type", "n"], ["wait", 1.0], ["shot", "edit-declined"],
    # 2. First bash command -> press '2' (ApproveSession), second runs auto, destructive STILL asks -> Esc declines
    ["type", "run checks then clean"], ["key", "enter"], ["wait", 1.0], ["shot", "cmd-asked"],
    ["type", "2"], ["wait", 1.6], ["shot", "destructive-still-asked"],
    ["key", "esc"], ["wait", 1.0], ["shot", "destructive-declined"],
    # 3. Reset autoApprove via mode cycle, approve with policy rule ('3')
    ["key", "shift+tab"], ["key", "shift+tab"], ["key", "shift+tab"], ["key", "shift+tab"],
    ["type", "run echo rule"], ["key", "enter"], ["wait", 1.0], ["shot", "rule-asked"],
    ["type", "3"], ["wait", 1.2], ["shot", "rule-saved"],
], args=["--no-splash"], model=[
    # Turn 1: view + edit (declined -> turn stops cleanly without calling model again)
    [{"call": {"name": "view_file", "args": {"path": "routes/auth.ts"}}}, usage()],
    [{"call": EDIT}, usage()],
    # Turn 2: safe cmd 1 (approved for session) -> safe cmd 2 (auto) -> destructive rm -rf (still asks, declined -> stops)
    [{"call": {"name": "run_command", "args": {"command": "echo first-ok"}}}, usage()],
    [{"call": {"name": "run_command", "args": {"command": "echo second-auto"}}}, usage()],
    [{"call": {"name": "run_command", "args": {"command": "rm -rf build"}}}, usage()],
    # Turn 3: cmd approved with policy rule -> final reply
    [{"call": {"name": "run_command", "args": {"command": "echo saved-rule"}}}, usage()],
    [{"text": "Rule saved and command ran."}, usage()],
], expect={
    "edit-asked": ["Do you want to make this edit?", "routes/auth.ts"],
    "edit-declined": ["declined", "Stopped"],
    "cmd-asked": ["echo first-ok", "don't ask again"],
    "destructive-still-asked": ["rm -rf build", "destructive"],
    "destructive-declined": ["declined", "Stopped"],
    "rule-asked": ["echo saved-rule", "add an allow rule to policy"],
    "rule-saved": ["allow rule added", "Rule saved"],
}, reject={"destructive-still-asked": ["don't ask again"]})

scenario("37-palette-tab-mode-and-errors", [
    ["type", "/mo"], ["key", "tab"], ["shot", "tabbed"],
    ["key", "esc"],
    ["type", "/mode plan"], ["key", "enter"], ["shot", "plan-mode"],
    ["type", "/mode bogus"], ["key", "enter"], ["shot", "bad-mode"],
    ["type", "/think low"], ["key", "enter"], ["shot", "think-low"],
    ["type", "/think invalid"], ["key", "enter"], ["shot", "bad-think"],
    ["type", "/nonexistent"], ["key", "enter"], ["shot", "unknown-cmd"],
], args=["--no-splash"], expect={
    "tabbed": ["/mod"],
    "plan-mode": ["plan"],
    "bad-mode": ["unknown mode bogus"],
    "think-low": ["thinking: low"],
    "bad-think": ["not supported"],
    "unknown-cmd": ["unknown command /nonexistent"],
})

scenario("38-all-slash-commands", [
    ["type", "/agents"], ["key", "enter"], ["shot", "agents"], ["key", "esc"],
    ["type", "/agents status"], ["key", "enter"], ["shot", "agents-status"],
    ["type", "/policy rm -rf /"], ["key", "enter"], ["shot", "policy"],
    ["type", "/mcp"], ["key", "enter"], ["shot", "mcp"], ["key", "esc"],
    ["type", "/plan"], ["key", "enter"], ["shot", "plan"],
    ["type", "/jobs"], ["key", "enter"], ["shot", "jobs"],
    ["type", "/fork"], ["key", "enter"], ["shot", "fork-empty"],
    ["type", "/compact"], ["key", "enter"], ["shot", "compact-empty"],
    ["type", "/image"], ["key", "enter"], ["shot", "image-usage"],
    ["type", "/analyze"], ["key", "enter"], ["shot", "analyze-usage"],
    ["type", "/tts hi"], ["key", "enter"], ["shot", "tts-err"],
    ["type", "/clear"], ["key", "enter"], ["shot", "cleared"],
], args=["--no-splash"], env={"GEMINI_API_BIN": "/nonexistent/gemini-api"}, expect={
    "agents": ["agents inbox", "esc"],
    "agents-status": ["explore", "worker", "review"],
    "policy": ["destructive: yes"],
    "mcp": ["MCP", "esc"],
    "plan": ["no plan yet"],
    "jobs": ["no background jobs"],
    "fork-empty": ["forked session"],
    "compact-empty": ["nothing to compact"],
    "image-usage": ["needs a prompt"],
    "analyze-usage": ["needs a file path"],
    "tts-err": ["gemini-api"],
    "cleared": ["cleared"],
})

scenario("39-markdown-custom-command", [
    ["type", "/dep"], ["shot", "in-palette"],
    ["key", "esc"],
    ["type", "/deploy staging"], ["key", "enter"], ["wait", 1.2], ["shot", "ran"],
], args=["--no-splash"],
    workspace={"files": {
        "README.md": "# app\n",
        ".gravity/commands/deploy.md": "---\ndescription: deploy service to env\n---\nPrepare release checklist for target environment.",
    }},
    model=[[{"text": "Checklist ready for staging deploy."}, usage()]],
    expect={"in-palette": ["/deploy", "deploy service"], "ran": ["Checklist ready for staging deploy."]})

scenario("40-plugins-panel-actions", [
    ["type", "/plugins"], ["key", "enter"], ["shot", "open"],
    ["type", "a"], ["shot", "toggled"],
    ["type", "r"], ["shot", "refreshed"],
    ["type", "u"], ["shot", "updated"],
    ["type", "q"], ["shot", "closed-q"],
    ["type", "/skills"], ["key", "enter"], ["shot", "skills-open"],
    ["key", "esc"],
    ["type", "/marketplaces"], ["key", "enter"], ["shot", "mkts-open"],
    ["key", "esc"], ["shot", "done"],
], args=["--no-splash"], expect={
    "open": ["plugins", "auto-update off"],
    "toggled": ["auto-update on"],
    "refreshed": ["refreshed"],
    "closed-q": ["tab accept"],
    "skills-open": ["skills"],
    "mkts-open": ["marketplaces"],
})

scenario("41-background-jobs-and-topic", [
    ["key", "shift+tab"], ["key", "shift+tab"],
    ["type", "start dev server"], ["key", "enter"], ["wait", 1.5], ["shot", "started"],
    ["type", "/jobs"], ["key", "enter"], ["shot", "listed"],
    ["type", "/jobs stop job1"], ["key", "enter"], ["shot", "stopped"],
], args=["--no-splash"], model=[
    [{"call": {"name": "update_topic", "args": {"title": "Dev server", "summary": "launching background listener"}}}, usage()],
    [{"call": {"name": "run_command", "args": {"command": "sleep 20", "background": True}}}, usage()],
    [{"text": "Background server started."}, usage()],
], expect={
    "started": ["Dev server", "Background server started"],
    "listed": ["job1", "running"],
    "stopped": ["stopped job1"],
})

scenario("42-advanced-input-and-ctrlc", [
    ["type", "first line"], ["key", "ctrl+j"], ["type", "second line"], ["shot", "multiline"],
    ["key", "ctrl+c"], ["shot", "ctrlc-cleared"],
    ["type", "one two three"], ["key", "alt+left"], ["key", "ctrl+w"], ["shot", "word-del"],
    ["key", "ctrl+e"], ["type", " end"], ["key", "ctrl+a"], ["key", "ctrl+k"], ["shot", "killed"],
], args=["--no-splash"], expect={
    "multiline": ["first line", "second line"],
    "word-del": ["one three"],
}, reject={"ctrlc-cleared": ["first line"], "killed": ["one three"]})

scenario("43-no-color-accessibility", [
    ["type", "hello"], ["key", "enter"], ["wait", 1.0], ["shot", "done"],
], args=["--no-splash"], env={"NO_COLOR": "1"},
    model=[[{"text": "Accessible plain response."}, usage()]],
    expect={"done": ["gravity", "Accessible plain response.", "tab accept"]})

scenario("44-multi-turn-fork-and-cost", [
    ["type", "turn one"], ["key", "enter"], ["wait", 1.0],
    ["type", "turn two"], ["key", "enter"], ["wait", 1.0],
    ["type", "/fork branch-a"], ["key", "enter"], ["shot", "forked"],
    ["type", "/cost"], ["key", "enter"], ["shot", "cost"],
], args=["--no-splash"], model=[
    [{"text": "Answer one."}, usage(1000, 100)],
    [{"text": "Answer two."}, usage(1200, 150)],
], expect={
    "forked": ["forked session", "branch-a"],
    "cost": ["this session", "tokens"],
})

# --- PRD v2 interactive TUI E2E validation (scenarios 45..54) ------------------------------
scenario("45-rename-and-clear-context", [
    ["type", "remember token ALPHA-CONTEXT-7741"], ["key", "enter"],
    ["wait_for", "Stored ALPHA-CONTEXT-7741.", 6.0], ["shot", "turn1"],
    ["type", "/rename release-sprint"], ["key", "enter"],
    ["wait_for", "renamed session: release-sprint", 4.0], ["shot", "renamed"],
    ["type", "/clear"], ["key", "enter"],
    ["wait_for", "cleared — conversation reset", 4.0], ["shot", "cleared"],
    ["type", "fresh turn after clear"], ["key", "enter"],
    ["wait_for", "Fresh clean response.", 6.0], ["shot", "turn2"],
], args=["--no-splash"], model=[
    [{"text": "Stored ALPHA-CONTEXT-7741."}, usage(1000, 80)],
    [{"text": "Fresh clean response."}, usage(700, 40)],
], expect={
    "turn1": ["Stored ALPHA-CONTEXT-7741."],
    "renamed": ["renamed session: release-sprint", "git:main · release-sprint"],
    "cleared": ["cleared — conversation reset"],
    "turn2": ["Fresh clean response."],
}, reject={
    "turn2": ["git:main · release-sprint"],
}, raw_expect=["gty — release-sprint"],
    request_count=2,
    request_expect={"0": ["ALPHA-CONTEXT-7741"], "1": ["fresh turn after clear"]},
    request_reject={"1": ["ALPHA-CONTEXT-7741"]})

scenario("46-midprompt-multiskill-and-file-mentions", [
    ["type", "use /des"],
    ["wait_for", ["skills", "/design-craft"], 5.0], ["shot", "skill1-popup"],
    ["key", "tab"],
    ["type", "and /ux"],
    ["wait_for", ["skills", "/ux-craft"], 5.0], ["shot", "skill2-popup"],
    ["key", "tab"],
    ["type", "on @auth"],
    ["wait_for", ["files", "@routes/auth.ts"], 5.0], ["shot", "file-popup"],
    ["key", "enter"],
    ["wait_for", "use /design-craft and /ux-craft on @routes/auth.ts", 4.0], ["shot", "composed"],
    ["key", "enter"],
    ["wait_for", "Reviewed auth route with both skills.", 6.0], ["shot", "submitted"],
], args=["--no-splash"],
    workspace={"files": {
        "routes/auth.ts": AUTH_TS,
        "routes/auth.test.ts": "import r from './auth'\n\ntest('login', () => {})\n",
        "package.json": '{ "name": "acme-api" }\n',
        "README.md": "# acme-api\n",
        ".agents/skills/design-craft/SKILL.md": "---\nname: design-craft\ndescription: Visual hierarchy and typography review\n---\nAudit visual hierarchy and spacing.\n",
        ".agents/skills/ux-craft/SKILL.md": "---\nname: ux-craft\ndescription: Interaction flows and usability audit\n---\nAudit user flows and recovery states.\n",
    }},
    model=[[{"text": "Reviewed auth route with both skills."}, usage(1400, 90)]],
    expect={
        "skill1-popup": ["skills", "/design-craft", "Visual hierarchy"],
        "skill2-popup": ["skills", "/ux-craft", "Interaction flows"],
        "file-popup": ["files", "@routes/auth.ts"],
        "composed": ["use /design-craft and /ux-craft on @routes/auth.ts"],
        "submitted": ["Reviewed auth route with both skills."],
    },
    request_count=1,
    request_expect={"0": ["<invoked_skills>", "design-craft", "ux-craft", "routes/auth.ts", "loginHandler"]})

scenario("47-shell-escape-local", [
    ["type", "!echo local-shell-escape-47"], ["key", "enter"],
    ["wait_for", ["!echo local-shell-escape-47", "exit 0", "local-shell-escape-47"], 6.0],
    ["shot", "echo-receipt"],
    ["type", "!git status --short"], ["key", "enter"],
    ["wait_for", ["!git status --short", "exit 0"], 6.0],
    ["shot", "git-receipt"],
], args=["--no-splash"],
    model=[[{"text": "SHOULD NOT BE CALLED"}, usage()]],
    expect={
        "echo-receipt": ["!echo local-shell-escape-47", "exit 0", "local-shell-escape-47"],
        "git-receipt": ["!git status --short", "exit 0"],
    },
    reject={
        "echo-receipt": ["SHOULD NOT BE CALLED"],
        "git-receipt": ["SHOULD NOT BE CALLED"],
    },
    request_count=0)

scenario("48-streaming-queue-and-btw", [
    ["type", "start long refactor"], ["key", "enter"],
    ["wait_for", ["Phase 1: scanning modules...", "esc to interrupt"], 6.0],
    ["type", "now run verification"], ["key", "enter"],
    ["wait_for", "+1 queued", 4.0], ["shot", "queued"],
    ["type", "/btw which port does auth use?"], ["key", "enter"],
    ["wait_for", ["btw: which port does auth use?", "Auth binds to port 8443."], 5.0],
    ["shot", "btw-mid-turn"],
    ["wait_for", ["Phase 2: refactor complete.", "Verification passed after refactor."], 8.0],
    ["shot", "all-done"],
], args=["--no-splash"], model=[
    [{"text": "Phase 1: scanning modules...\n"}, {"sleep": 3.5}, {"text": "Phase 2: refactor complete."}, usage(1000, 100)],
    [{"text": "Auth binds to port 8443."}, usage(600, 30)],
    [{"text": "Verification passed after refactor."}, usage(1200, 80)],
], expect={
    "queued": ["Phase 1: scanning modules...", "esc to interrupt", "+1 queued"],
    "btw-mid-turn": ["btw: which port does auth use?", "Auth binds to port 8443.", "esc to interrupt", "+1 queued"],
    "all-done": ["Phase 2: refactor complete.", "now run verification", "Verification passed after refactor."],
}, reject={
    "all-done": ["+1 queued", "esc to interrupt"],
}, request_count=3,
    request_expect={"0": ["start long refactor"], "1": ["which port does auth use?"], "2": ["now run verification"]},
    request_reject={"2": ["Auth binds to port 8443."]})

scenario("49-mcp-modal-interactive", [
    ["type", "/mcp"], ["key", "enter"],
    ["wait_for", ["mcp servers", "2 server(s)", "docs-user", "repo-tool"], 5.0],
    ["shot", "open"],
    ["key", "down"], ["shot", "navigated"],
    ["key", "enter"],
    ["wait_for", ["mcp · repo-tool", "pending project approval"], 4.0],
    ["shot", "inspect"],
    ["key", "esc"],
    ["wait_for", "mcp servers", 4.0],
    ["type", "a"],
    ["wait_for", ["project trust", "Review project MCP server"], 4.0],
    ["shot", "approve-prompt"],
    ["key", "esc"],
    ["wait_for", "mcp servers", 4.0],
    ["key", "esc"],
    ["wait_for", "tab accept", 4.0], ["shot", "closed"],
], args=["--no-splash"],
    home_files={
        ".config/gravity/mcp.json": json.dumps({
            "servers": [
                {"name": "docs-user", "transport": "stdio", "command": "echo", "args": ["docs"], "scope": "user"},
            ]
        }),
    },
    workspace={"files": {
        "README.md": "# acme-api\n",
        ".mcp.json": json.dumps({
            "mcpServers": {
                "repo-tool": {"command": "echo", "args": ["project-mcp"]},
            }
        }),
    }},
    expect={
        "open": ["mcp servers", "2 server(s)", "docs-user", "repo-tool", "idle", "pending"],
        "navigated": ["❯", "repo-tool"],
        "inspect": ["mcp · repo-tool", "scope:", "project", "pending project approval", "esc back"],
        "approve-prompt": ["project trust", "repo-tool", "SHA-256"],
        "closed": ["tab accept"],
    },
    reject={"closed": ["mcp servers"]})

scenario("50-plugins-4tab-modal", [
    ["type", "/plugins"], ["key", "enter"],
    ["wait_for", ["[1 Explore]", "alpha-tools@demo-mkt", "beta-lint@demo-mkt"], 5.0],
    ["shot", "tab1-explore"],
    ["type", "/beta"],
    ["wait_for", "beta-lint@demo-mkt", 4.0],
    ["shot", "filtered"],
    ["key", "esc"],
    ["type", "2"],
    ["wait_for", ["[2 Marketplaces]", "demo-mkt"], 4.0],
    ["shot", "tab2-marketplaces"],
    ["type", "3"],
    ["wait_for", ["[3 Installed]", "alpha-tools@demo-mkt"], 4.0],
    ["shot", "tab3-installed"],
    ["type", "4"],
    ["wait_for", "[4 Doctor]", 4.0],
    ["shot", "tab4-doctor"],
    ["key", "esc"],
    ["wait_for", "tab accept", 4.0], ["shot", "closed"],
], args=["--no-splash"],
    seed_marketplaces=[{
        "name": "demo-mkt",
        "description": "Local demo marketplace",
        "plugins": [
            {
                "name": "alpha-tools",
                "version": "1.2.0",
                "description": "Alpha refactoring toolkit",
                "installed": True,
                "enabled": True,
                "skills": {
                    "alpha-skill": "---\nname: alpha-skill\ndescription: Alpha skill helper\n---\nHelp with alpha.\n",
                },
            },
            {
                "name": "beta-lint",
                "version": "0.9.0",
                "description": "Beta static lint checks",
                "installed": False,
            },
        ],
    }],
    expect={
        "tab1-explore": ["[1 Explore]", "alpha-tools@demo-mkt", "beta-lint@demo-mkt"],
        "filtered": ["beta-lint@demo-mkt"],
        "tab2-marketplaces": ["[2 Marketplaces]", "demo-mkt"],
        "tab3-installed": ["[3 Installed]", "alpha-tools@demo-mkt", "alpha-skill"],
        "tab4-doctor": ["[4 Doctor]", "ok"],
        "closed": ["tab accept"],
    },
    reject={
        "filtered": ["alpha-tools@demo-mkt"],
        "closed": ["[4 Doctor]"],
    })

scenario("51-resume-picker-and-diff-modal", [
    ["type", "/resume"], ["key", "enter"],
    ["wait_for", ["resume session", "Auth rate limiter", "Billing webhook fix"], 5.0],
    ["shot", "resume-open"],
    ["type", "a"],
    ["wait_for", ["all workspaces", "Other repo cleanup"], 4.0],
    ["shot", "resume-all"],
    ["type", "a"],
    ["wait_for", "this workspace", 4.0],
    ["type", "/billing"],
    ["wait_for", ["search:", "Billing webhook fix"], 4.0],
    ["shot", "resume-filtered"],
    ["key", "enter"],
    ["wait_for", "resumed", 5.0], ["shot", "resumed"],
    ["type", "/diff"], ["key", "enter"],
    ["wait_for", ["diff", "routes/auth.ts", "rateLimit"], 5.0],
    ["shot", "diff-open"],
    ["key", "enter"],
    ["wait_for", "▸", 4.0], ["shot", "diff-folded"],
    ["key", "esc"],
    ["wait_for", "tab accept", 4.0], ["shot", "diff-closed"],
], args=["--no-splash"],
    workspace={
        "files": {
            "routes/auth.ts": AUTH_TS,
            "README.md": "# acme-api\n",
        },
        "dirty_files": {
            "routes/auth.ts": AUTH_TS.replace(
                "r.post('/login', loginHandler)",
                "const limiter = rateLimit({ max: 5 })\nr.post('/login', limiter, loginHandler)",
            ),
        },
    },
    seed_sessions=[
        {
            "id": "sess-auth",
            "meta": {"id": "sess-auth", "schema": 2, "title": "Auth rate limiter", "git_branch": "feat/auth"},
            "history": '[{"role":"user","parts":[{"text":"add auth rate limiter"}]},{"role":"model","parts":[{"text":"Added auth limiter."}]}]',
            "events": '{"seq":1,"type":"session_start"}\n{"seq":2,"type":"outcome","data":{"outcome":"done"}}\n',
        },
        {
            "id": "sess-billing",
            "meta": {"id": "sess-billing", "schema": 2, "title": "Billing webhook fix", "git_branch": "feat/billing"},
            "history": '[{"role":"user","parts":[{"text":"fix billing webhook retries"}]},{"role":"model","parts":[{"text":"Fixed webhook retries."}]}]',
            "events": '{"seq":1,"type":"session_start"}\n{"seq":2,"type":"outcome","data":{"outcome":"done"}}\n',
        },
        {
            "id": "sess-other",
            "other_workdir": "other-repo",
            "meta": {"id": "sess-other", "schema": 2, "title": "Other repo cleanup", "git_branch": "main"},
            "history": '[{"role":"user","parts":[{"text":"clean up docs"}]},{"role":"model","parts":[{"text":"Cleaned docs."}]}]',
            "events": '{"seq":1,"type":"session_start"}\n{"seq":2,"type":"outcome","data":{"outcome":"done"}}\n',
        },
    ],
    expect={
        "resume-open": ["resume session", "this workspace", "Auth rate limiter", "Billing webhook fix"],
        "resume-all": ["all workspaces", "Other repo cleanup"],
        "resume-filtered": ["Billing webhook fix"],
        "resumed": ["resumed", "sess-billing"],
        "diff-open": ["diff", "1 file", "routes/auth.ts", "[unstaged]", "@@", "rateLimit"],
        "diff-folded": ["▸", "routes/auth.ts"],
        "diff-closed": ["tab accept"],
    },
    reject={
        "resume-open": ["Other repo cleanup"],
        "resume-filtered": ["Auth rate limiter"],
        "diff-folded": ["rateLimit"],
        "diff-closed": ["j/k scroll"],
    })

scenario("52-context-theme-and-copy", [
    ["type", "summarise auth route"], ["key", "enter"],
    ["wait_for", "Auth exposes a single POST /login endpoint.", 6.0],
    ["type", "/context"], ["key", "enter"],
    ["wait_for", ["context breakdown", "system prompt", "conversation"], 5.0],
    ["shot", "context"],
    ["type", "/theme light"], ["key", "enter"],
    ["wait_for", "theme: light", 4.0], ["shot", "theme-light"],
    ["type", "/theme dark"], ["key", "enter"],
    ["wait_for", "theme: dark", 4.0], ["shot", "theme-dark"],
    ["type", "/copy"], ["key", "enter"],
    ["wait_for", "copied last reply", 5.0], ["shot", "copied"],
], args=["--no-splash"], model=[
    [{"text": "Auth exposes a single POST /login endpoint."}, usage(1800, 120)],
], expect={
    "context": ["context breakdown", "1,800 / 128,000 tokens (1%)", "1% context", "system prompt", "core tools", "mcp schemas", "skills", "instructions", "conversation", "auto-compact:"],
    "theme-light": ["theme: light"],
    "theme-dark": ["theme: dark"],
    "copied": ["copied last reply", "bytes via"],
}, reject={
    "context": ["[0m", "[1;38;2;", "[38;2;"],
}, expect_fg={
    "theme-light": ["1967d2"],
    "theme-dark": ["8ab3f8"],
}, reject_fg={
    "theme-light": ["8ab3f8"],
    "theme-dark": ["1967d2"],
})

scenario("53-vim-modal-mode", [
    ["shot", "default-mode"],
    ["type", "/vim on"], ["key", "enter"],
    ["wait_for", ["vim mode enabled", "╰─ INSERT ·"], 4.0],
    ["shot", "vim-insert"],
    ["type", "hello world"],
    ["wait_for", "hello world", 4.0],
    ["key", "esc"],
    ["wait_for", "╰─ NORMAL ·", 4.0],
    ["shot", "vim-normal"],
    ["type", "0dw"],
    ["wait_for", "world", 4.0],
    ["shot", "vim-edited"],
    ["key", "esc"],
    ["wait_for", "press esc again to clear the input", 4.0],
    ["shot", "esc-first"],
    ["key", "esc"],
    ["wait", 0.2],
    ["shot", "esc-cleared"],
    ["type", "i"],
    ["wait_for", "╰─ INSERT ·", 4.0],
    ["type", "/vim off"], ["key", "enter"],
    ["wait_for", ["vim mode disabled", "╰─ git:main"], 4.0],
    ["shot", "vim-off"],
], args=["--no-splash"], expect={
    "default-mode": ["tab accept", "╰─ git:main"],
    "vim-insert": ["vim mode enabled", "╰─ INSERT ·"],
    "vim-normal": ["╰─ NORMAL ·", "hello world"],
    "vim-edited": ["╰─ NORMAL ·", "world"],
    "esc-first": ["press esc again to clear the input", "world"],
    "esc-cleared": ["╰─ NORMAL ·"],
    "vim-off": ["vim mode disabled", "╰─ git:main"],
}, reject={
    "default-mode": ["╰─ INSERT", "╰─ NORMAL"],
    "vim-normal": ["╰─ INSERT"],
    "vim-edited": ["hello world"],
    "esc-cleared": ["world"],
    "vim-off": ["╰─ INSERT", "╰─ NORMAL"],
})

scenario("54-memory-init-schedule-and-agents-dash", [
    ["type", "/memory add deploy-note Always run migrations before deploy"], ["key", "enter"],
    ["wait_for", "saved memory project/deploy-note", 5.0],
    ["type", "/memory list"], ["key", "enter"],
    ["wait_for", ["memories (1):", "deploy-note"], 5.0],
    ["shot", "memory"],
    ["type", "/init"], ["key", "enter"],
    ["wait_for", ["preview for AGENTS.md (not written yet", "acme-api"], 5.0],
    ["shot", "init-preview"],
    ["type", "/schedule list"], ["key", "enter"],
    ["wait_for", "no scheduled tasks", 4.0],
    ["type", "/schedule add 10m --max-iterations=2 Check build health"], ["key", "enter"],
    ["wait_for", ["scheduled sched-1", "10m", "max 2 iterations"], 5.0],
    ["type", "/schedule list"], ["key", "enter"],
    ["wait_for", ["sched-1", "active", "Check build health"], 5.0],
    ["shot", "schedule-active"],
    ["type", "/schedule stop sched-1"], ["key", "enter"],
    ["wait_for", "stopped sched-1", 4.0],
    ["key", "left"],
    ["wait_for", ["agents inbox", "Active", "Settled"], 5.0],
    ["shot", "agents-via-left"],
    ["key", "esc"],
    ["wait_for", "tab accept", 4.0],
    ["shot", "agents-closed-1"],
    ["type", "/agents"], ["key", "enter"],
    ["wait_for", ["agents inbox", "Active", "Settled"], 5.0],
    ["shot", "agents-via-cmd"],
    ["key", "esc"],
    ["wait_for", "tab accept", 4.0],
    ["shot", "agents-closed-2"],
], args=["--no-splash"], size=[110, 34],
    seed_sessions=[
        {
            "id": "sess-inbox-1",
            "meta": {"id": "sess-inbox-1", "schema": 2, "title": "API gateway audit", "git_branch": "feat/gateway"},
            "history": '[{"role":"user","parts":[{"text":"audit api gateway"}]},{"role":"model","parts":[{"text":"Audit underway."}]}]',
            "events": '{"seq":1,"type":"session_start"}\n',
        },
    ],
    expect={
        "memory": ["saved memory project/deploy-note", "memories (1):", "deploy-note"],
        "init-preview": ["preview for AGENTS.md (not written yet", "acme-api"],
        "schedule-active": ["scheduled sched-1", "sched-1", "active", "Check build health"],
        "agents-via-left": ["agents inbox", "Active", "Settled", "API gateway audit", "esc"],
        "agents-closed-1": ["tab accept"],
        "agents-via-cmd": ["agents inbox", "API gateway audit"],
        "agents-closed-2": ["tab accept"],
    },
    reject={
        "agents-closed-1": ["agents inbox"],
        "agents-closed-2": ["agents inbox"],
    },
    workspace_reject_files=["AGENTS.md", "GEMINI.md"])

# 55. Startup resume (`gty --resume=<title>`) restores title, emits OSC window
#     title, prints startup resumed notice, and `/cost` shows `$0.00` at 0 tok.
scenario("55-startup-resume-and-cost", [
    ["wait_for", ["resumed", "resume-target"], 5.0],
    ["shot", "resumed-startup"],
    ["type", "/cost"], ["key", "enter"],
    ["wait_for", ["this session", "0 tokens"], 5.0],
    ["shot", "cost-zero"],
], args=["--no-splash", "--resume=resume-target"], size=[120, 32],
    seed_session={
        "id": "sess-resume-target",
        "meta": {"id": "sess-resume-target", "schema": 2, "title": "resume-target", "git_branch": "main"},
        "history": '[{"role":"user","parts":[{"text":"remember RESUME-KITE-55"}]},{"role":"model","parts":[{"text":"Remembered RESUME-KITE-55."}]}]',
        "events": '{"seq":1,"type":"session_start"}\n{"seq":2,"type":"outcome","data":{"outcome":"done"}}\n',
    },
    expect={
        "resumed-startup": ["resumed", "resume-target", "1 turn restored"],
        "cost-zero": ["0 tokens · $0.00"],
    },
    reject={
        "cost-zero": ["price unknown"],
    },
    raw_expect=["\x1b]2;gty — resume-target"])

os.makedirs(OUT, exist_ok=True)
for f in os.listdir(OUT):
    if f.endswith(".json"):
        os.remove(os.path.join(OUT, f))
for sc in S:
    with open(os.path.join(OUT, sc["name"] + ".json"), "w") as f:
        json.dump(sc, f, indent=1)
print(f"wrote {len(S)} scenarios to {OUT}")
