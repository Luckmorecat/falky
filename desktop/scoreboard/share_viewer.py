"""Compare CPU and native OpenGL share presentation in separate release processes."""

import argparse
import json
import os
from pathlib import Path
import platform
import statistics
import subprocess
import sys
import time


def observe(pid):
    if sys.platform.startswith("linux"):
        proc = Path("/proc") / str(pid)
        stat = (proc / "stat").read_text().rsplit(")", 1)[1].split()
        cpu = (int(stat[11]) + int(stat[12])) / os.sysconf("SC_CLK_TCK")
        pss = next(line for line in (proc / "smaps_rollup").read_text().splitlines()
                   if line.startswith("Pss:"))
        return cpu, int(pss.split()[1]) / 1024
    if sys.platform == "win32":
        import ctypes
        from ctypes import wintypes

        class Counters(ctypes.Structure):
            _fields_ = [("cb", wintypes.DWORD), ("faults", wintypes.DWORD)] + [
                (name, ctypes.c_size_t) for name in (
                    "peak", "working", "paged_peak", "paged", "nonpaged_peak",
                    "nonpaged", "pagefile", "pagefile_peak")]

        kernel = ctypes.windll.kernel32
        kernel.OpenProcess.restype = wintypes.HANDLE
        handle = wintypes.HANDLE(kernel.OpenProcess(0x0410, False, pid))
        if not handle:
            raise ctypes.WinError()
        try:
            times = [ctypes.c_ulonglong() for _ in range(4)]
            counters = Counters()
            counters.cb = ctypes.sizeof(counters)
            if not kernel.GetProcessTimes(handle, *(ctypes.byref(t) for t in times)):
                raise ctypes.WinError()
            if not ctypes.windll.psapi.GetProcessMemoryInfo(handle, ctypes.byref(counters), counters.cb):
                raise ctypes.WinError()
            return (times[2].value + times[3].value) / 1e7, counters.working / 2**20
        finally:
            kernel.CloseHandle(handle)
    stamp, rss = subprocess.check_output(
        ["ps", "-p", str(pid), "-o", "time=", "-o", "rss="], text=True
    ).split()
    cpu = 0.0
    for part in stamp.split(":"):
        cpu = cpu * 60 + float(part)
    return cpu, int(rss) / 1024


def run(args, mode):
    env = dict(os.environ, FALKY_SHARE_RENDERER=mode, ICED_BACKEND="tiny-skia")
    command = [str(args.binary.resolve()), *map(str, [*args.source, *args.view, args.fps, args.seconds])]
    samples = {}
    driver = None
    log = []
    with subprocess.Popen(command, env=env, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True) as proc:
        for raw in proc.stdout:
            line = raw.strip()
            log.append(line)
            if line.startswith("Falky screen share"):
                print(line, flush=True)
                driver = line
            if line.startswith("OpenGL back buffer matched"):
                print(line, flush=True)
            if line.startswith("viewer "):
                parts = line.split()
                stage = parts[1]
                samples[stage] = (time.monotonic(), *observe(proc.pid))
                if stage == "measured":
                    frames, gl_frames, p95 = int(parts[2]), int(parts[3]), float(parts[4])
        code = proc.wait()
        if code or set(samples) != {"idle", "sampling", "measured", "closed"}:
            raise RuntimeError(f"Viewer exited with code {code} after {list(samples)}\n" + "\n".join(log[-30:]))
    start, end = samples["sampling"], samples["measured"]
    elapsed = end[0] - start[0]
    if frames <= 0:
        raise RuntimeError("No frames drawn")
    backend = "opengl" if frames == gl_frames else "cpu" if gl_frames == 0 else "mixed"
    return dict(requested=mode, actual=backend, driver=driver, frames=frames, seconds=elapsed,
                fps=frames/elapsed, cpu_percent=100*(end[1]-start[1])/elapsed,
                p95_frame_interval_ms=p95, idle_mib=samples["idle"][2],
                watching_mib=start[2], closed_mib=samples["closed"][2])


def dimensions(value):
    w, h = map(int, value.lower().split("x"))
    if not (0 < w <= 8192 and 0 < h <= 8192):
        raise argparse.ArgumentTypeError("Use positive dimensions up to 8192")
    return w, h


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--source", type=dimensions, default=(1920, 1080))
    parser.add_argument("--view", type=dimensions, default=(960, 540))
    parser.add_argument("--fps", type=int, choices=range(1, 241), metavar="FPS", default=60)
    parser.add_argument("--seconds", type=int, choices=range(1, 121), metavar="SECONDS", default=6)
    parser.add_argument("--trials", type=int, choices=range(1, 31), metavar="N", default=3)
    parser.add_argument("--json", type=Path)
    parser.add_argument("--require-gl", action="store_true")
    args = parser.parse_args()
    rows = []
    for trial in range(args.trials):
        for mode in (("cpu","opengl") if trial % 2 == 0 else ("opengl","cpu")):
            result = run(args, mode)
            rows.append(result)
            print(json.dumps(result), flush=True)
            if mode == "opengl" and args.require_gl and result["actual"] != "opengl":
                raise SystemExit("Requested native OpenGL was unavailable")
    medians = {}
    for requested in ("cpu", "opengl"):
        group = [r for r in rows if r["requested"] == requested]
        medians[requested] = dict(actual=sorted({r["actual"] for r in group}))
        for key in ("fps","cpu_percent","p95_frame_interval_ms","idle_mib","watching_mib","closed_mib"):
            medians[requested][key] = round(statistics.median(r[key] for r in group), 2)
    report = dict(platform=platform.platform(), source=args.source, view=args.view, target_fps=args.fps,
                  memory="PSS" if sys.platform.startswith("linux") else "RSS",
                  medians=medians, trials=rows)
    print(json.dumps(medians, indent=2))
    if args.json:
        args.json.write_text(json.dumps(report, indent=2)+"\n")


if __name__ == "__main__":
    main()
