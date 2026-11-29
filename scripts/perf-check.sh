#!/usr/bin/env bash
# PERF-9: measure the live PRD §19 CI budgets — PERF-1 (`gty --version` latency
# & peak RSS), PERF-2 (launch to first interactive frame), PERF-3 (idle TUI RSS
# & process count), and PERF-7 (stripped binary size) — and fail on any
# regression beyond +10%.
#
# This script only MEASURES. Every budget and the tolerance live in
# internal/perf (CIMetrics, WithinBudget); internal/perf/perfgate judges the
# readings, so the script and the Go budget table cannot drift. Runs on macOS
# and Linux (CI runs it on both).
set -euo pipefail
cd "$(dirname "$0")/.."

work="$(mktemp -d "${TMPDIR:-/tmp}/gty-perf.XXXXXX")"
trap 'rm -rf "$work"' EXIT
bin="$work/gty"
gate="$work/perfgate"

CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$bin" ./cmd/gty
go build -o "$gate" ./internal/perf/perfgate

# Warm the OS executable signature cache once so the first-exec Gatekeeper/AMFI
# scan of the fresh temp binary does not skew PERF-1/PERF-2 latency.
"$bin" --version >/dev/null 2>&1 || true

python3 -u - "$bin" >"$work/readings" <<'PY'
import fcntl, os, platform, pty, select, shutil, struct, subprocess, sys, tempfile, termios, time

binary = sys.argv[1]
out = sys.stdout

def emit(name, value):
    print(f"{name}={value:.3f}", file=out)

# --- PERF-7: stripped binary size ---
emit("perf7_binary_mib", os.path.getsize(binary) / (1024.0 * 1024.0))

# --- PERF-1: gty --version latency (median of 9) + peak RSS ---
def run_version():
    """Spawn `gty --version` and reap it with wait4 so its own rusage (peak RSS)
    is read without depending on /usr/bin/time being installed."""
    devnull = os.open(os.devnull, os.O_WRONLY)
    try:
        t0 = time.perf_counter()
        pid = os.posix_spawn(binary, [binary, "--version"], dict(os.environ),
                             file_actions=[(os.POSIX_SPAWN_DUP2, devnull, 1),
                                           (os.POSIX_SPAWN_DUP2, devnull, 2)])
        _, status, ru = os.wait4(pid, 0)
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
    finally:
        os.close(devnull)
    code = os.waitstatus_to_exitcode(status)
    if code != 0:
        sys.exit(f"perf-check: gty --version exited {code}")
    # ru_maxrss is bytes on macOS and KiB on Linux.
    rss_mib = ru.ru_maxrss / (1024.0 * 1024.0) if platform.system() == "Darwin" else ru.ru_maxrss / 1024.0
    return elapsed_ms, rss_mib

samples = [run_version() for _ in range(9)]
times = sorted(s[0] for s in samples)
emit("perf1_version_median_ms", times[len(times) // 2])
rss = sorted(s[1] for s in samples)
emit("perf1_version_rss_mib", rss[len(rss) // 2])

# --- PERF-2 (launch to first frame, median of 5) + PERF-3 (idle RSS & procs) ---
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
    proc = None
    try:
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 32, 100, 0, 0))
        t0 = time.monotonic()
        proc = subprocess.Popen(
            [binary, "--no-splash"],
            cwd=ws, env=env,
            stdin=slave, stdout=slave, stderr=slave,
            close_fds=True, start_new_session=True,
        )
        os.close(slave)
        slave = None

        buf = bytearray()
        first_frame_ms = None
        deadline = time.monotonic() + 5.0
        while time.monotonic() < deadline:
            r, _, _ = select.select([master], [], [], 0.002)
            if not r:
                continue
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
            if "╭".encode("utf-8") in buf:
                first_frame_ms = (time.monotonic() - t0) * 1000.0
                break
        if first_frame_ms is None:
            tail = bytes(buf[-400:]).decode("utf-8", "replace")
            sys.exit(f"perf-check: PERF-2 no first frame within 5s (exit={proc.poll()}); output tail:\n{tail}")

        rss_kb, proc_count = None, None
        if keep_idle:
            time.sleep(0.3)
            rss_kb = int(subprocess.check_output(["ps", "-o", "rss=", "-p", str(proc.pid)], text=True).strip())
            children = subprocess.run(["pgrep", "-P", str(proc.pid)], capture_output=True, text=True)
            proc_count = 1 + len([x for x in children.stdout.splitlines() if x.strip()])
        return first_frame_ms, rss_kb, proc_count
    finally:
        if proc is not None and proc.poll() is None:
            try:
                os.killpg(proc.pid, 9)
            except ProcessLookupError:
                pass
        if proc is not None:
            proc.wait(timeout=5)  # reap: no zombies left behind
        if slave is not None:
            os.close(slave)
        os.close(master)
        shutil.rmtree(ws, ignore_errors=True)
        shutil.rmtree(home, ignore_errors=True)

launch_samples = []
rss_kb, proc_count = None, None
for i in range(5):
    ms, r_kb, p_cnt = measure_launch(keep_idle=(i == 4))
    launch_samples.append(ms)
    if i == 4:
        rss_kb, proc_count = r_kb, p_cnt
launch_samples.sort()
print(f"PERF-2 samples (ms): {[round(x, 1) for x in launch_samples]}", file=sys.stderr)
emit("perf2_first_frame_ms", launch_samples[len(launch_samples) // 2])
emit("perf3_idle_rss_mib", rss_kb / 1024.0)
emit("perf3_idle_processes", float(proc_count))
PY

"$gate" <"$work/readings"
