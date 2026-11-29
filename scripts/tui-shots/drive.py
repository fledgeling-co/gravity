"""Drive the real gty binary through a scripted scenario and screenshot it.

    drive.py <gty-binary> <scenario.json> <out-dir>

A scenario (scenarios/*.json) sets the terminal size, a workspace of files, the
scripted model responses (see fakemodel.py), and the steps:

  ["wait", seconds]          let the program run
  ["type", "text"]           send keystrokes
  ["key", "enter"]           send a named key (see KEYS)
  ["shot", "label"]          render the emulated screen to <label>.png + .txt

"expect" / "reject" map a shot label to strings that must / must not be on the
screen at that shot; "once" to strings that must appear exactly once (a repaint
that duplicates the transcript fails it). The exit status is non-zero if any expectation fails, so a
scenario is a test as well as a screenshot set.

The child runs with an isolated HOME, a dummy GEMINI_API_KEY (the keychain is
never touched) and GRAVITY_API_HOST pointed at the fake model, so no request
leaves the machine. The terminal's startup queries (OSC 11 background colour,
DSR cursor position) are answered the way a real terminal answers them.
"""

import fcntl
import json
import os
import pty
import select
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import termios
import time

import pyte
from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from fakemodel import FakeModel  # noqa: E402

KEYS = {
    "enter": b"\r", "alt+enter": b"\x1b\r", "esc": b"\x1b", "tab": b"\t", "shift+tab": b"\x1b[Z",
    "space": b" ", "up": b"\x1b[A", "down": b"\x1b[B", "right": b"\x1b[C", "left": b"\x1b[D",
    "home": b"\x1b[H", "end": b"\x1b[F", "pgup": b"\x1b[5~", "pgdn": b"\x1b[6~", "backspace": b"\x7f",
    "ctrl+c": b"\x03", "ctrl+o": b"\x0f", "ctrl+a": b"\x01", "ctrl+e": b"\x05", "ctrl+r": b"\x12",
    "ctrl+u": b"\x15", "ctrl+k": b"\x0b", "ctrl+w": b"\x17", "ctrl+j": b"\n",
    "alt+left": b"\x1bb", "alt+right": b"\x1bf", "?": b"?",
}

# Terminal defaults for the render: the design's surface and emphasis text.
DEFAULT_BG = (0x1A, 0x1D, 0x24)
DEFAULT_FG = (0xC7, 0xCB, 0xD1)
NAMED = {
    "black": (0, 0, 0), "red": (205, 49, 49), "green": (13, 188, 121), "brown": (229, 229, 16),
    "yellow": (229, 229, 16), "blue": (36, 114, 200), "magenta": (188, 63, 188), "cyan": (17, 168, 205),
    "white": (229, 229, 229), "brightblack": (102, 102, 102), "brightred": (241, 76, 76),
    "brightgreen": (35, 209, 139), "brightyellow": (245, 245, 67), "brightblue": (59, 142, 234),
    "brightmagenta": (214, 112, 214), "brightcyan": (41, 184, 219), "brightwhite": (255, 255, 255),
}

# Candidate (regular, bold) monospace font pairs across macOS and Linux. Each
# entry is ((path, index), (bold_path, bold_index)).
MONO_FONT_CANDIDATES = [
    (("/System/Library/Fonts/Menlo.ttc", 0), ("/System/Library/Fonts/Menlo.ttc", 1)),
    (("/System/Library/Fonts/SFNSMono.ttf", 0), ("/System/Library/Fonts/SFNSMono.ttf", 0)),
    (("/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf", 0),
     ("/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf", 0)),
    (("/usr/share/fonts/truetype/liberation/LiberationMono-Regular.ttf", 0),
     ("/usr/share/fonts/truetype/liberation/LiberationMono-Bold.ttf", 0)),
    (("/usr/share/fonts/truetype/liberation2/LiberationMono-Regular.ttf", 0),
     ("/usr/share/fonts/truetype/liberation2/LiberationMono-Bold.ttf", 0)),
    (("/usr/share/fonts/truetype/noto/NotoSansMono-Regular.ttf", 0),
     ("/usr/share/fonts/truetype/noto/NotoSansMono-Bold.ttf", 0)),
    (("/usr/share/fonts/truetype/ubuntu/UbuntuMono-R.ttf", 0),
     ("/usr/share/fonts/truetype/ubuntu/UbuntuMono-B.ttf", 0)),
    (("/usr/share/fonts/truetype/freefont/FreeMono.ttf", 0),
     ("/usr/share/fonts/truetype/freefont/FreeMonoBold.ttf", 0)),
]

FALLBACK_FONT_CANDIDATES = [
    "/System/Library/Fonts/Apple Symbols.ttf",
    "/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
    "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
    "/usr/share/fonts/truetype/noto/NotoSansSymbols2-Regular.ttf",
    "/usr/share/fonts/truetype/ancient-scripts/Symbola_hint.ttf",
]


def colour(c, default):
    if c in (None, "default"):
        return default
    if c in NAMED:
        return NAMED[c]
    if len(c) == 6:
        try:
            return tuple(int(c[i:i + 2], 16) for i in (0, 2, 4))
        except ValueError:
            pass
    return default


def _load_mono_fonts(size):
    for (reg_path, reg_idx), (bold_path, bold_idx) in MONO_FONT_CANDIDATES:
        if not os.path.exists(reg_path):
            continue
        try:
            reg = ImageFont.truetype(reg_path, size, index=reg_idx)
        except OSError:
            continue
        try:
            bold = ImageFont.truetype(bold_path, size, index=bold_idx) if os.path.exists(bold_path) else reg
        except OSError:
            bold = reg
        return reg, bold
    try:
        default = ImageFont.load_default(size=size)
    except TypeError:
        default = ImageFont.load_default()
    return default, default


class Renderer:
    SIZE = 15

    def __init__(self):
        self.reg, self.bold = _load_mono_fonts(self.SIZE)
        self.fallbacks = []
        for f in FALLBACK_FONT_CANDIDATES:
            if os.path.exists(f):
                try:
                    fb = ImageFont.truetype(f, self.SIZE)
                    self.fallbacks.append((fb, bytes(fb.getmask("\ufffd"))))
                except OSError:
                    pass
        self.cw = max(1, round(self.reg.getlength("M")))
        if hasattr(self.reg, "getmetrics"):
            asc, desc = self.reg.getmetrics()
            self.ch = max(1, asc + desc + 3)
        else:
            bbox = self.reg.getbbox("Mg")
            self.ch = max(1, (bbox[3] - bbox[1]) + 3) if bbox else self.SIZE + 3
        self.notdef = bytes(self.reg.getmask("\ufffd"))
        self.cache = {}

    def font_for(self, ch, bold):
        key = (ch, bold)
        if key in self.cache:
            return self.cache[key]
        f = self.bold if bold else self.reg
        if ch.strip() and bytes(f.getmask(ch)) == self.notdef:
            for fb, fb_notdef in self.fallbacks:
                if bytes(fb.getmask(ch)) != fb_notdef:
                    f = fb
                    break
        self.cache[key] = f
        return f

    def render(self, screen, path):
        pad = 12
        img = Image.new("RGB", (screen.columns * self.cw + 2 * pad, screen.lines * self.ch + 2 * pad), DEFAULT_BG)
        d = ImageDraw.Draw(img)
        for y in range(screen.lines):
            row = screen.buffer[y]
            for x in range(screen.columns):
                c = row[x]
                fg, bg = colour(c.fg, DEFAULT_FG), colour(c.bg, DEFAULT_BG)
                if c.reverse:
                    fg, bg = bg, fg
                x0, y0 = pad + x * self.cw, pad + y * self.ch
                if bg != DEFAULT_BG:
                    d.rectangle([x0, y0, x0 + self.cw - 1, y0 + self.ch - 1], fill=bg)
                if c.data and c.data != " ":
                    d.text((x0, y0 + 1), c.data, font=self.font_for(c.data, c.bold), fill=fg)
        cur = screen.cursor
        if not cur.hidden and 0 <= cur.y < screen.lines and 0 <= cur.x < screen.columns:
            x0, y0 = pad + cur.x * self.cw, pad + cur.y * self.ch
            d.rectangle([x0, y0, x0 + self.cw - 1, y0 + self.ch - 1], outline=(0xC7, 0xCB, 0xD1))
        img.save(path)


def build_workspace(spec):
    ws = tempfile.mkdtemp(prefix="gty-ws-")
    try:
        for rel, content in (spec.get("files") or {}).items():
            p = os.path.join(ws, rel)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            with open(p, "w") as f:
                f.write(content)
        subprocess.run(["git", "init", "-q"], cwd=ws, check=True)
        subprocess.run(["git", "add", "-A"], cwd=ws, check=True)
        subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init", "--allow-empty"], cwd=ws, check=True)
        for rel, content in (spec.get("dirty_files") or {}).items():
            p = os.path.join(ws, rel)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            with open(p, "w") as f:
                f.write(content)
        return ws
    except Exception:
        shutil.rmtree(ws, ignore_errors=True)
        raise


def write_seed_session(home, ws, seed):
    sdir = os.path.join(home, ".state", "gravity", "sessions", seed["id"])
    os.makedirs(sdir, exist_ok=True)
    if seed.get("other_workdir"):
        owd = os.path.join(home, seed["other_workdir"])
        os.makedirs(owd, exist_ok=True)
        wd = os.path.realpath(owd)
    else:
        wd = os.path.realpath(ws)
    with open(os.path.join(sdir, "workdir"), "w") as f:
        f.write(wd)
    with open(os.path.join(sdir, "events.jsonl"), "w") as f:
        f.write(seed.get("events", ""))
    meta = seed.get("meta")
    if isinstance(meta, dict):
        meta_text = json.dumps(meta)
    elif isinstance(meta, str):
        meta_text = meta
    else:
        meta_text = '{"id":"%s","schema":1}' % seed["id"]
    with open(os.path.join(sdir, "meta.json"), "w") as f:
        f.write(meta_text)
    with open(os.path.join(sdir, "history.json"), "w") as f:
        f.write(seed["history"])


def write_seed_marketplaces(home, mkts):
    cfg_dir = os.path.join(home, ".config", "gravity")
    os.makedirs(cfg_dir, exist_ok=True)
    store = {"marketplaces": [], "plugins": [], "auto_update": False}
    for m in mkts:
        mname = m["name"]
        mdir = os.path.join(cfg_dir, "local-marketplaces", mname)
        os.makedirs(os.path.join(mdir, ".gravity-plugin"), exist_ok=True)
        entries = []
        for p in m.get("plugins", []):
            pname = p["name"]
            rel_src = "./plugins/" + pname
            pdir = os.path.join(mdir, "plugins", pname)
            os.makedirs(os.path.join(pdir, ".gravity-plugin"), exist_ok=True)
            manifest = {
                "name": pname,
                "version": p.get("version", "1.0.0"),
                "description": p.get("description", ""),
            }
            with open(os.path.join(pdir, ".gravity-plugin", "plugin.json"), "w") as f:
                json.dump(manifest, f, indent=2)
            if p.get("changelog"):
                with open(os.path.join(pdir, "CHANGELOG.md"), "w") as f:
                    f.write(p["changelog"])
            for sname, scontent in (p.get("skills") or {}).items():
                sfile = os.path.join(pdir, "skills", sname, "SKILL.md")
                os.makedirs(os.path.dirname(sfile), exist_ok=True)
                with open(sfile, "w") as f:
                    f.write(scontent)
            entries.append({
                "name": pname,
                "source": rel_src,
                "version": manifest["version"],
                "description": manifest["description"],
            })
            if p.get("installed"):
                store["plugins"].append({
                    "plugin": pname,
                    "marketplace": mname,
                    "root": pdir,
                    "enabled": p.get("enabled", True),
                })
        with open(os.path.join(mdir, ".gravity-plugin", "marketplace.json"), "w") as f:
            json.dump({"name": mname, "description": m.get("description", ""), "plugins": entries}, f, indent=2)
        store["marketplaces"].append({
            "name": mname,
            "source": mdir,
            "path": mdir,
            "is_git": False,
            "added": "2026-11-29T00:00:00Z",
        })
    with open(os.path.join(cfg_dir, "plugins.json"), "w") as f:
        json.dump(store, f, indent=2)


def run(binary, scenario_path, out_dir):
    with open(scenario_path) as f:
        sc = json.load(f)
    name = sc["name"]
    cols, rows = sc.get("size", [100, 32])
    out = os.path.join(out_dir, name)
    os.makedirs(out, exist_ok=True)
    fake = FakeModel(sc.get("model", []))
    ws = None
    home = None
    pid = None
    fd = None
    try:
        ws = build_workspace(sc.get("workspace", {}))
        home = tempfile.mkdtemp(prefix="gty-home-")
        for rel, content in (sc.get("home_files") or {}).items():
            p = os.path.join(home, rel)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            with open(p, "w") as f:
                f.write(content)

        screen = pyte.HistoryScreen(cols, rows, history=5000, ratio=0.5)
        stream = pyte.ByteStream(screen)
        renderer = Renderer()
        env = {"HOME": home, "XDG_CONFIG_HOME": home + "/.config", "XDG_STATE_HOME": home + "/.state",
               "PATH": os.environ["PATH"], "TERM": "xterm-256color", "COLORTERM": "truecolor",
               "GEMINI_API_KEY": "dummy-key-render-only", "GRAVITY_API_HOST": fake.url,
               "GRAVITY_MODEL_DEFAULT": sc.get("model_id", "gemini-4-argon")}
        env.update(sc.get("env", {}))
        if sc.get("unset_key"):
            env.pop("GEMINI_API_KEY", None)
        # Seed resumable session(s) for this workspace (TUI-15, SESS-9): write the
        # session dir(s) the way the app does, with workdir pointing at the built ws.
        seed = sc.get("seed_session")
        if seed:
            write_seed_session(home, ws, seed)
        for extra_seed in sc.get("seed_sessions") or []:
            write_seed_session(home, ws, extra_seed)
        if sc.get("seed_marketplaces"):
            write_seed_marketplaces(home, sc["seed_marketplaces"])
        argv = [binary] + sc.get("args", [])

        pid, fd = pty.fork()
        if pid == 0:
            os.chdir(ws)
            os.execve(binary, argv, env)
        fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))

        raw_chunks = []

        def pump(secs):
            end = time.time() + secs
            while time.time() < end:
                r, _, _ = select.select([fd], [], [], 0.02)
                if r:
                    try:
                        data = os.read(fd, 65536)
                    except OSError:
                        return
                    if not data:
                        return
                    raw_chunks.append(data)
                    if b"\x1b]11;?" in data:
                        try:
                            os.write(fd, b"\x1b]11;rgb:1a1a/1d1d/2424\x1b\\")
                        except OSError:
                            return
                    if b"\x1b[6n" in data:
                        try:
                            os.write(fd, b"\x1b[1;1R")
                        except OSError:
                            return
                    stream.feed(data)

        failures = []
        expect, reject, once = sc.get("expect", {}), sc.get("reject", {}), sc.get("once", {})
        expect_fg, reject_fg = sc.get("expect_fg", {}), sc.get("reject_fg", {})
        crashed = []

        def send(b):
            if crashed:
                return
            try:
                os.write(fd, b)
            except OSError:
                crashed.append(True)
                text = "\n".join(line.rstrip() for line in screen.display)
                with open(os.path.join(out, "CRASH.txt"), "w") as f:
                    f.write(text + "\n")
                renderer.render(screen, os.path.join(out, "CRASH.png"))
                failures.append(f"{name}: gty exited unexpectedly (see CRASH.txt)")

        # Wait until the TUI has drawn its input box before typing: keys sent while
        # the terminal is still in cooked mode are line-buffered and Enter arrives as
        # "\n" (ctrl+j, a newline) — a slow start under load once turned /plugins +
        # Enter into a two-line input. CLI subcommands have no box; give them a beat.
        interactive = all(a.startswith("--") for a in sc.get("args", []))
        if interactive:
            deadline = time.time() + 8
            while time.time() < deadline and not any(line.startswith("╭") for line in screen.display):
                pump(0.05)
            pump(0.2)
        else:
            pump(0.6)

        for step in sc.get("steps", []):
            kind = step[0]
            if kind == "wait":
                pump(step[1])
            elif kind == "wait_for":
                needles = [step[1]] if isinstance(step[1], str) else list(step[1])
                timeout = step[2] if len(step) > 2 else 6.0
                deadline = time.time() + timeout
                matched = False
                while time.time() < deadline:
                    cur_text = "\n".join(line.rstrip() for line in screen.display)
                    if all(n in cur_text for n in needles):
                        matched = True
                        break
                    pump(0.05)
                if not matched:
                    cur_text = "\n".join(line.rstrip() for line in screen.display)
                    if all(n in cur_text for n in needles):
                        matched = True
                if not matched:
                    failures.append(f"{name}: wait_for {needles!r} timed out after {timeout}s")
                pump(0.1)
            elif kind == "wait_for_requests":
                want_n = int(step[1])
                timeout = step[2] if len(step) > 2 else 6.0
                deadline = time.time() + timeout
                cur_n = 0
                matched = False
                while time.time() < deadline:
                    with fake.lock:
                        cur_n = len(fake.requests)
                    if cur_n >= want_n:
                        matched = True
                        break
                    pump(0.05)
                if not matched:
                    with fake.lock:
                        cur_n = len(fake.requests)
                    if cur_n >= want_n:
                        matched = True
                if not matched:
                    failures.append(f"{name}: wait_for_requests({want_n}) timed out after {timeout}s (got {cur_n})")
                pump(0.1)
            elif kind == "type":
                for ch in step[1]:
                    send(ch.encode())
                    pump(0.01)
                pump(0.1)
            elif kind == "paste":
                send(b"\x1b[200~" + step[1].encode() + b"\x1b[201~")
                pump(0.2)
            elif kind == "key":
                send(KEYS[step[1]])
                pump(0.15)
            elif kind == "resize":
                cols, rows = step[1], step[2]
                screen.resize(rows, cols)
                fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
                os.kill(pid, signal.SIGWINCH)
                pump(0.3)
            elif kind == "shot":
                label = step[1]
                pump(0.15)
                text = "\n".join(line.rstrip() for line in screen.display)
                renderer.render(screen, os.path.join(out, label + ".png"))
                with open(os.path.join(out, label + ".txt"), "w") as f:
                    f.write(text + "\n")
                for want in expect.get(label, []):
                    if want not in text:
                        failures.append(f"{name}/{label}: expected {want!r} on screen")
                for one in once.get(label, []):
                    if text.count(one) != 1:
                        failures.append(f"{name}/{label}: expected {one!r} exactly once on screen, found {text.count(one)}")
                for bad in reject.get(label, []):
                    if bad in text:
                        failures.append(f"{name}/{label}: did not expect {bad!r} on screen")
                if label in expect_fg or label in reject_fg:
                    fgs = {str(screen.buffer[y][x].fg).lower()
                           for y in range(screen.lines) for x in range(screen.columns)}
                    for hex_fg in expect_fg.get(label, []):
                        if hex_fg.lower().lstrip("#") not in fgs:
                            failures.append(f"{name}/{label}: expected cell fg colour {hex_fg!r} on screen (got {sorted(fgs)})")
                    for hex_fg in reject_fg.get(label, []):
                        if hex_fg.lower().lstrip("#") in fgs:
                            failures.append(f"{name}/{label}: did not expect cell fg colour {hex_fg!r} on screen")

        if sc.get("scrollback_expect"):
            hist = ["".join(row[x].data for x in sorted(row)) for row in screen.history.top]
            alltext = "\n".join(hist) + "\n" + "\n".join(screen.display)
            for want in sc["scrollback_expect"]:
                if want not in alltext:
                    failures.append(f"{name}: expected {want!r} in the terminal scrollback (lost when it scrolled off)")
        for rel in sc.get("workspace_expect_files") or []:
            if not os.path.exists(os.path.join(ws, rel)):
                failures.append(f"{name}: expected workspace file {rel!r} to exist")
        for rel in sc.get("workspace_reject_files") or []:
            if os.path.exists(os.path.join(ws, rel)):
                failures.append(f"{name}: did not expect workspace file {rel!r} to be written")
        raw_text = b"".join(raw_chunks).decode("utf-8", errors="replace")
        for want in sc.get("raw_expect") or []:
            if want not in raw_text:
                failures.append(f"{name}: expected {want!r} in raw PTY output")

        for k in (b"\x03", b"\x03"):
            try:
                os.write(fd, k)
            except OSError:
                break
            pump(0.2)

        with fake.lock:
            decoded_reqs = [r.decode(errors="replace") for r in fake.requests]
        with open(os.path.join(out, "requests.json"), "w") as f:
            json.dump(decoded_reqs, f, indent=1)

        def norm_req(raw):
            try:
                return json.dumps(json.loads(raw), ensure_ascii=False)
            except Exception:
                return raw

        norm_reqs = [norm_req(r) for r in decoded_reqs]
        if "request_count" in sc:
            want_rc = sc["request_count"]
            if len(decoded_reqs) != want_rc:
                failures.append(f"{name}: expected {want_rc} model request(s), got {len(decoded_reqs)}")
        for idx_str, needles in (sc.get("request_expect") or {}).items():
            idx = int(idx_str)
            if idx >= len(norm_reqs):
                failures.append(f"{name}: request[{idx}] missing (only {len(norm_reqs)} request(s) sent)")
            else:
                for want in needles:
                    if want not in norm_reqs[idx] and want not in decoded_reqs[idx]:
                        failures.append(f"{name}: expected {want!r} in model request[{idx}]")
        for idx_str, bads in (sc.get("request_reject") or {}).items():
            idx = int(idx_str)
            if idx >= len(norm_reqs):
                failures.append(f"{name}: request[{idx}] missing (only {len(norm_reqs)} request(s) sent)")
            else:
                for bad in bads:
                    if bad in norm_reqs[idx] or bad in decoded_reqs[idx]:
                        failures.append(f"{name}: did not expect {bad!r} in model request[{idx}]")
        return failures
    finally:
        if pid is not None and pid > 0:
            try:
                os.killpg(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            except PermissionError:
                try:
                    os.kill(pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            try:
                os.waitpid(pid, 0)
            except ChildProcessError:
                pass
        if fd is not None:
            try:
                os.close(fd)
            except OSError:
                pass
        fake.close()
        if home is not None:
            shutil.rmtree(home, ignore_errors=True)
        if ws is not None:
            shutil.rmtree(ws, ignore_errors=True)


if __name__ == "__main__":
    binary, out_dir = sys.argv[1], sys.argv[-1]
    all_fail = []
    for path in sys.argv[2:-1]:
        fails = run(binary, path, out_dir)
        status = "PASS" if not fails else "FAIL"
        print(f"{status}  {os.path.basename(path)}")
        for f in fails:
            print("   ", f)
        all_fail += fails
    sys.exit(1 if all_fail else 0)
