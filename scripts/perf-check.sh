#!/usr/bin/env bash
# PERF-9: measure live PRD §19 budgets — PERF-1 (`gty --version` latency & peak
# RSS), PERF-2 (launch to first interactive frame), PERF-3 (idle TUI RSS &
# process count), and PERF-7 (stripped binary size) — failing on any regression
# beyond +10%.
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
# the fresh temp binary does not skew PERF-1/PERF-2 latency.
"$bin" --version >/dev/null 2>&1 || true

# PERF-1 (`gty --version` <= 15 ms median, <= 15 MiB peak RSS; +10% tolerance),
# PERF-2 (launch to first interactive frame <= 100 ms; +10% tolerance), and
# PERF-3 (idle TUI <= 40 MiB RSS, 1 process; +10% tolerance).
python3 -u - "$bin" <<'PY'
import fcntl, os, platform, pty, re, select, shutil, struct, subprocess, sys, tempfile, termios, time

binary = sys.argv[1]

# --- PERF-1: gty --version latency (9 runs) + peak RSS ---
times = []
for _ in range(9):
    t0 = time.perf_counter()
    subprocess.run([binary, "--version"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
    times.append((time.perf_counter() - t0) * 1000.0)
times.sort()
ver_median_ms = times[len(times) // 2]

if platform.system() == "Darwin":
    tproc = subprocess.run(["/usr/bin/time", "-l", binary, "--version"], capture_output=True, text=True, check=True)
    m = re.search(r"(\d+)\s+maximum resident set size", tproc.stderr)
    assert m, f"could not parse macOS peak RSS:\n{tproc.stderr}"
    ver_rss_mib = int(m.group(1)) / (1024.0 * 1024.0)
else:
    tproc = subprocess.run(["/usr/bin/time", "-v", binary, "--version"], capture_output=True, text=True, check=True)
    m = re.search(r"Maximum resident set size \(kbytes\):\s+(\d+)", tproc.stderr)
    assert m, f"could not parse Linux peak RSS:\n{tproc.stderr}"
    ver_rss_mib = int(m.group(1)) / 1024.0

print(f"PERF-1 gty --version: {ver_median_ms:.2f} ms median, {ver_rss_mib:.2f} MiB peak RSS (budget <=15 ms / <=15 MiB +10%)")
assert ver_median_ms <= 16.5, f"PERF-1 latency exceeded: {ver_median_ms:.2f} ms"
assert ver_rss_mib <= 16.5, f"PERF-1 peak RSS exceeded: {ver_rss_mib:.2f} MiB"

# --- PERF-2 (launch to first frame, median of 5 runs) + PERF-3 (idle RSS & proc count) ---
def measure_launch(keep_idle=False):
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
        r, _, _ = select.select([master], [], [], 0.002)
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

    rss_kb, proc_count = None, None
    if keep_idle:
        time.sleep(0.3)
        rss_kb = int(subprocess.check_output(["ps", "-o", "rss=", "-p", str(proc.pid)], text=True).strip())
        children = subprocess.run(["pgrep", "-P", str(proc.pid)], capture_output=True, text=True)
        proc_count = 1 + len([x for x in children.stdout.splitlines() if x.strip()])

    proc.kill()
    proc.wait(timeout=5)
    os.close(master)
    shutil.rmtree(ws, ignore_errors=True)
    shutil.rmtree(home, ignore_errors=True)
    return first_frame_ms, rss_kb, proc_count

launch_samples = []
rss_kb, proc_count = None, None
for i in range(5):
    ms, r_kb, p_cnt = measure_launch(keep_idle=(i == 4))
    assert ms is not None, f"PERF-2 did not render first frame on run {i + 1}"
    launch_samples.append(ms)
    if i == 4:
        rss_kb, proc_count = r_kb, p_cnt

launch_samples.sort()
first_frame_ms = launch_samples[len(launch_samples) // 2]
rss_mib = rss_kb / 1024.0
print(f"PERF-2 launch to first frame: {first_frame_ms:.1f} ms median ({[round(x, 1) for x in launch_samples]}; budget <=100 ms +10% = 110 ms)")
print(f"PERF-3 idle RSS: {rss_mib:.1f} MiB, processes: {proc_count} (budget <=40 MiB +10% = 44 MiB, 1 proc)")
assert first_frame_ms <= 110.0, f"PERF-2 exceeded: {first_frame_ms:.1f} ms"
assert rss_mib <= 44.0, f"PERF-3 RSS exceeded: {rss_mib:.1f} MiB"
assert proc_count == 1, f"PERF-3 proc count exceeded: {proc_count}"
PY
