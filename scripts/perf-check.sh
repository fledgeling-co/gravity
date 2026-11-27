#!/usr/bin/env bash
# PERF-9: measure the CI-gated budgets (PERF-1 startup, PERF-3 idle RSS &
# process count, PERF-7 binary size) and fail on any regression beyond +10%.
set -euo pipefail
cd "$(dirname "$0")/.."

bin="/tmp/gty-perf-$$"
trap 'rm -f "$bin"' EXIT
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$bin" ./cmd/gty

# PERF-7: binary size <= 60 MiB (+10%)
size=$(stat -f%z "$bin" 2>/dev/null || stat -c%s "$bin")
budget=$((60 * 1024 * 1024))
limit=$(( budget + budget/10 ))
echo "PERF-7 binary size: $((size/1024/1024)) MiB (budget 60 MiB +10%)"
[ "$size" -le "$limit" ]

# Warm OS executable signature cache once so first-exec Gatekeeper/AMFI scan on
# the fresh temp binary does not skew PERF-1 startup latency.
"$bin" version >/dev/null 2>&1 || true

# PERF-1 (startup-to-first-frame <= 150ms +10% = 165ms) and
# PERF-3 (idle RSS <= 40 MiB +10% = 44 MiB, 1 process)
python3 -u - "$bin" <<'PY'
import fcntl, os, pty, select, shutil, struct, subprocess, sys, tempfile, termios, time

binary = sys.argv[1]
ws = tempfile.mkdtemp(prefix="gty-perf-ws-")
home = tempfile.mkdtemp(prefix="gty-perf-home-")
env = {
    "HOME": home,
    "XDG_CONFIG_HOME": home + "/.config",
    "XDG_STATE_HOME": home + "/.state",
    "PATH": os.environ["PATH"],
    "TERM": "xterm-256color",
    "COLORTERM": "truecolor",
    "GEMINI_API_KEY": "perf-dummy-key",
}
master, slave = pty.openpty()
fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 32, 100, 0, 0))
t0 = time.monotonic()
proc = subprocess.Popen(
    [binary, "--no-splash"],
    cwd=ws, env=env,
    stdin=slave, stdout=slave, stderr=slave,
    close_fds=True,
)
os.close(slave)

buf = bytearray()
first_frame_ms = None
deadline = time.monotonic() + 5.0
while time.monotonic() < deadline:
    r, _, _ = select.select([master], [], [], 0.01)
    if r:
        try:
            d = os.read(master, 65536)
        except OSError:
            break
        if not d:
            break
        if b"\x1b]11;?" in d:
            os.write(master, b"\x1b]11;rgb:1a1a/1d1d/2424\x1b\\")
        if b"\x1b[6n" in d:
            os.write(master, b"\x1b[1;1R")
        buf.extend(d)
        if first_frame_ms is None and "╭".encode("utf-8") in buf:
            first_frame_ms = (time.monotonic() - t0) * 1000.0
            break

time.sleep(0.3)
rss_kb = int(subprocess.check_output(["ps", "-o", "rss=", "-p", str(proc.pid)], text=True).strip())
children = subprocess.run(["pgrep", "-P", str(proc.pid)], capture_output=True, text=True)
proc_count = 1 + len([x for x in children.stdout.splitlines() if x.strip()])

proc.kill()
proc.wait(timeout=5)
os.close(master)
shutil.rmtree(ws, ignore_errors=True)
shutil.rmtree(home, ignore_errors=True)

rss_mib = rss_kb / 1024.0
print(f"PERF-1 startup to first frame: {first_frame_ms:.1f} ms (budget 150 ms +10% = 165 ms)")
print(f"PERF-3 idle RSS: {rss_mib:.1f} MiB, processes: {proc_count} (budget 40 MiB +10% = 44 MiB, 1 proc)")
assert first_frame_ms is not None and first_frame_ms <= 165.0, f"PERF-1 exceeded: {first_frame_ms}"
assert rss_mib <= 44.0, f"PERF-3 RSS exceeded: {rss_mib:.1f} MiB"
assert proc_count == 1, f"PERF-3 proc count exceeded: {proc_count}"
PY
