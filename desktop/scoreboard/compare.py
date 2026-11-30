"""Release fixtures and Linux process measurements for the two desktop clients."""

import argparse
import collections
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time

from run import DESKTOP, RESULT, signin_process, terminate

COMMON = "falky-desktop-common"
PROFILES = ("classic", "simplified", "lean")
SCENES = ("idle", "voice_silent", "stage", "chat", "share")


def build(spec, destination):
    destination.mkdir(parents=True, exist_ok=True)
    feature = "lean" if spec == "lean" else "classic"
    package = "falky-desktop-lean" if feature == "lean" else "falky-desktop"
    suffix = ".exe" if os.name == "nt" else ""
    for test in (False, True):
        flags = (
            ["test", "-p", COMMON, "--lib", "--no-default-features", "--features", feature, "--no-run"]
            if test else ["build", "-p", package]
        )
        command = ["cargo", "+stable", *flags, "--locked", "--release", "--message-format=json-render-diagnostics"]
        result = subprocess.run(command, cwd=DESKTOP, text=True, stdout=subprocess.PIPE, check=True)
        artifacts = [json.loads(line) for line in result.stdout.splitlines()]
        binary, = [
            item["executable"] for item in artifacts if item.get("executable") and
            item["target"]["name"] == (COMMON.replace("-", "_") if test else package)
        ]
        shutil.copy2(binary, destination / (("scoreboard" if test else "desktop") + suffix))


def checksum(binary):
    digest = hashlib.sha256()
    with binary.open("rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def fields(file):
    return {k: int(v) for k, v in re.findall(r"^(\w+):\s+(\d+)\b", file.read_text(), re.M)}


def drm_memory(proc):
    # A process can have several fds pointing at the same DRM client.
    clients = {}
    for entry in (proc / "fdinfo").iterdir():
        try:
            info = entry.read_text()
        except FileNotFoundError:
            continue
        driver = re.search(r"^drm-driver:\s*(\S+)", info, re.M)
        client = re.search(r"^drm-client-id:\s*(\d+)", info, re.M)
        if not (driver and client):
            continue
        device = re.search(r"^drm-pdev:\s*(\S+)", info, re.M)
        key = driver[1], device[1] if device else "", client[1]
        regions = re.findall(r"^drm-(resident-[\w-]+):\s*(\d+)\s*(KiB|MiB|bytes|B)\s*$", info, re.M)
        clients[key] = {name: int(value) * {"B": 1, "bytes": 1, "KiB": 1024, "MiB": 1024**2}[unit]
                        for name, value, unit in regions}
    if not clients or not all(clients.values()):
        return None
    totals = collections.Counter()
    for regions in clients.values():
        totals.update(regions)
    return dict(totals)


def driver_mapping_pss(proc):
    drivers = r"(libvulkan|libLLVM|libEGL|libGLX|libGL\.so|/dri/)"
    regions = collections.Counter()
    mapped = None
    for line in (proc / "smaps").read_text().splitlines():
        if re.match(r"^[0-9a-f]+-", line):
            parts = line.split(maxsplit=5)
            mapped = Path(parts[5]).name if len(parts) == 6 and re.search(drivers, parts[5]) else None
        elif mapped and line.startswith("Pss:"):
            regions[mapped] += int(line.split()[1]) * 1024
    return regions


def process_memory(pid):
    proc = Path("/proc") / str(pid)
    smaps = fields(proc / "smaps_rollup")
    status = fields(proc / "status")
    result = {key.lower() + "_bytes": smaps[key] * 1024 for key in
              ("Pss", "Pss_Anon", "Pss_File", "Pss_Shmem", "Rss")}
    result["vm_hwm_bytes"] = status["VmHWM"] * 1024
    drivers = driver_mapping_pss(proc)
    result["driver_mappings_pss_bytes"] = sum(drivers.values())
    result["driver_mappings_pss_by_file"] = dict(drivers)
    result["drm_resident_bytes_by_region"] = drm_memory(proc)
    return result


def scheduler(pid):
    proc = Path("/proc") / str(pid)
    threads = {}
    for task in (proc / "task").iterdir():
        try:
            status = fields(task / "status")
            sched = (task / "sched").read_text()
        except FileNotFoundError:
            continue
        wakeups = re.search(r"^se.statistics.nr_wakeups\s*:\s*(\d+)\s*$", sched, re.M)
        threads[task.name] = (status["voluntary_ctxt_switches"], int(wakeups[1]) if wakeups else None)
    return threads


def observe(pid, seconds):
    start = scheduler(pid)
    sampled = time.monotonic()
    time.sleep(seconds)
    end = scheduler(pid)
    elapsed = time.monotonic() - sampled
    values = process_memory(pid)
    values["sample_seconds"] = elapsed
    stable = start.keys() == end.keys()
    for index, name in enumerate(("voluntary_context_switches_per_sec", "scheduler_wakeups_per_sec")):
        valid = stable and all(start[t][index] is not None and end[t][index] is not None for t in start)
        values[name] = sum(end[t][index] - start[t][index] for t in start) / elapsed if valid else None
    return values


class VulkanAllocations:
    """Track explicit VkDeviceMemory allocations observed by the Vulkan API dump layer."""

    def __init__(self):
        self.handles = {}
        self.operation = None
        self.device = None
        self.size = None
        self.count = 0
        self.live = 0
        self.peak = 0

    def consume(self, line):
        if match := re.match(r"vk(\w+)\(", line):
            self.operation = match[1] if match[1] == "FreeMemory" or (
                match[1] == "AllocateMemory" and "VK_SUCCESS" in line) else None
            self.size = self.device = None
            return
        if not self.operation:
            return
        if match := re.match(r"\s*device:\s+VkDevice = (0x[0-9a-f]+)", line):
            self.device = match[1]
        if self.operation == "AllocateMemory":
            if match := re.match(r"\s*allocationSize:\s+VkDeviceSize = (\d+)", line):
                self.size = int(match[1])
            if match := re.match(r"\s*pMemory:\s+VkDeviceMemory\* = (0x[0-9a-f]+)", line):
                key = self.device, match[1]
                if self.device is None or self.size is None or key in self.handles:
                    raise ValueError("Unexpected vkAllocateMemory trace")
                self.handles[key] = self.size
                self.live += self.size
                self.count += 1
                self.peak = max(self.peak, self.live)
                self.operation = None
        elif match := re.match(r"\s*memory:\s+VkDeviceMemory = (0x[0-9a-f]+)", line):
            if int(match[1], 16):
                self.live -= self.handles.pop((self.device, match[1]))
            self.operation = None

    def sample(self):
        return {"vk_allocations": self.count, "vk_live_bytes": self.live, "vk_peak_bytes": self.peak}


def invoke(binary, selector, env, log, trace=None):
    results = {}
    backend = None
    with subprocess.Popen([binary, selector, "--ignored", "--nocapture", "--test-threads=1"],
                          env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True) as child, log.open("w") as record:
        try:
            for line in child.stdout:
                if trace is not None:
                    trace.consume(line)
                if trace is None or "falky-" in line or "test result:" in line:
                    record.write(line)
                if match := re.search(r"falky-inspect (\w+)", line):
                    snapshot = trace.sample() if trace is not None else process_memory(child.pid)
                    for key, value in snapshot.items():
                        results[f"{match[1]}.{key}"] = value
                    child.stdin.write("sampled\n")
                    child.stdin.flush()
                if match := RESULT.search(line):
                    kind, key, value = match.groups()
                    if kind == "perf":
                        results[key] = float(value)
                    elif kind == "backend":
                        backend = key
            if child.wait() != 0:
                raise RuntimeError(f"Fixture failed, see {log}")
        finally:
            terminate(child)
    return results, backend


def save_report(destination, report):
    (destination / "measurements.json").write_text(json.dumps(report, indent=2) + "\n")
    rows = [
        "# Desktop renderer comparison",
        "",
        "Each row uses a fresh release test process, a synthetic session and the headless renderer. "
        "PSS includes shared pages weighted by the number of processes mapping them. "
        "Vulkan figures count explicit live allocations in a separate traced run.",
        "",
        "| Scene | Client | PSS MiB | Peak RSS MiB | Rust live MiB | Vulkan live MiB | Shell timer Hz |",
        "|---|---|---:|---:|---:|---:|---:|",
    ]
    residues = []
    for profile, result in report["profiles"].items():
        for scene, data in result["scenes"].items():
            values = data["median"]
            def mib(key, source=values):
                return f"{source[key] / (1024**2):.2f}" if key in source else "—"
            timers = result["shell_frame_timers"]
            hz = timers.get(f"wakeups.{scene}.hz")
            rows.append(f"| {scene} | {profile} | {mib('open.pss_bytes')} | {mib('open.vm_hwm_bytes')} | "
                        f"{mib('open.rust_heap_bytes')} | {mib('open.vk_live_bytes', data.get('vulkan_trace', {}))} | "
                        f"{f'{hz:.1f}' if hz is not None else '—'} |")
            if "before.rust_heap_bytes" in values:
                cells = [mib(f"{phase}.{key}_vs_before") for key in ("pss_bytes", "rust_heap_bytes")
                         for phase in ("closed", "closed_5", "closed_50")]
                residues.append(f"| {scene} | {profile} | " + " | ".join(cells) + " |")
    if residues:
        rows += [
            "", "## Memory after closing chat or a screen share", "",
            "Values show the change in MiB from the same process before opening the view.", "",
            "| Scene | Client | PSS after 1 | PSS after 5 | PSS after 50 | Rust after 1 | Rust after 5 | Rust after 50 |",
            "|---|---|---:|---:|---:|---:|---:|---:|", *residues,
        ]
    native = [(p, r["native_signin"]) for p, r in report["profiles"].items() if "native_signin" in r]
    if native:
        rows += ["", "## Native application at sign-in", "",
                 "| Client | PSS MiB | Peak RSS MiB | Kernel wakeups/s | Voluntary context switches/s |",
                 "|---|---:|---:|---:|---:|"]
        for profile, sample in native:
            cells = [f"{sample[key]:.1f}" if sample[key] is not None else "—"
                     for key in ("scheduler_wakeups_per_sec", "voluntary_context_switches_per_sec")]
            rows.append(f"| {profile} | {sample['pss_bytes'] / 1024**2:.2f} | "
                        f"{sample['vm_hwm_bytes'] / 1024**2:.2f} | " + " | ".join(cells) + " |")
    (destination / "summary.md").write_text("\n".join(rows) + "\n")


def record(args, scratch):
    destination = args.output.resolve()
    destination.mkdir(parents=True, exist_ok=False)
    suffix = ".exe" if os.name == "nt" else ""
    base = dict(os.environ, TZ="UTC")
    base.setdefault("LP_NUM_THREADS", "2")
    base.setdefault("TOKIO_WORKER_THREADS", "4")
    for name in ("HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"):
        path = scratch / name.lower()
        path.mkdir(mode=0o700)
        base[name] = str(path)
    report = {
        "platform": platform.platform(),
        "commit": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=DESKTOP, text=True).strip(),
        "cargo": subprocess.check_output(["cargo", "+stable", "--version"], text=True).strip(),
        "profile": "release", "scene_source": "headless renderer, synthetic signed-in session",
        "profiles": {},
    }
    for profile in args.profiles:
        directory = destination / profile
        directory.mkdir()
        feature = "lean" if profile == "lean" else "classic"
        binaries = args.binaries.resolve() / feature
        executable = binaries / ("scoreboard" + suffix)
        env = dict(base, FALKY_PERF_PROFILE=profile, FALKY_PERF_GOLDENS=str(directory))
        data = report["profiles"][profile] = {
            "scenes": {}, "scoreboard_sha256": checksum(executable),
            "desktop_sha256": checksum(binaries / ("desktop" + suffix)),
        }
        invoke(executable, "compare_desktop_screenshots", env, directory / "screenshots.log")
        if not any(directory.glob("voice-*.png")):
            raise RuntimeError(f"Missing screenshots in {directory}")
        if args.screenshots_only:
            continue
        data["shell_frame_timers"], _ = invoke(executable, "scoreboard_wakeups", env, directory / "timers.log")
        for scene in SCENES:
            runs = []
            for index in range(args.count):
                scene_env = dict(env, FALKY_COMPARE_SCENE=scene)
                if sys.platform == "linux":
                    scene_env["FALKY_INSPECT_PROCESS"] = "1"
                metrics, backend = invoke(executable, "compare_desktop_scene", scene_env, directory / f"{scene}-{index}.log")
                if backend is None or "open.rust_heap_bytes" not in metrics:
                    raise RuntimeError(f"Missing renderer or heap metrics for {profile}/{scene}")
                data["renderer"] = backend
                runs.append(metrics)
            for run in runs:
                if "before.rust_heap_bytes" in run:
                    for phase in ("closed", "closed_5", "closed_50"):
                        for key in ("rust_heap_bytes", "pss_bytes"):
                            if f"before.{key}" in run:
                                run[f"{phase}.{key}_vs_before"] = run[f"{phase}.{key}"] - run[f"before.{key}"]
            data["scenes"][scene] = {
                "samples": runs,
                "median": {key: statistics.median(run[key] for run in runs)
                           for key in runs[0] if all(isinstance(run[key], (int, float)) for run in runs)},
            }
            if args.vulkan_allocations:
                trace_env = dict(env, FALKY_COMPARE_SCENE=scene, FALKY_INSPECT_PROCESS="1",
                                 FALKY_TRACE_ONE_CYCLE="1", WGPU_BACKEND="vulkan",
                                 VK_INSTANCE_LAYERS="VK_LAYER_LUNARG_api_dump", VK_APIDUMP_FLUSH="true",
                                 VK_APIDUMP_OUTPUT_FORMAT="text")
                trace_env.pop("VK_APIDUMP_LOG_FILENAME", None)
                trace = VulkanAllocations()
                metrics, _ = invoke(executable, "compare_desktop_scene", trace_env, directory / f"{scene}-vulkan.log", trace)
                if profile != "lean" and not trace.count:
                    raise RuntimeError("Classic renderer made no traced allocations; check VK_LAYER_LUNARG_api_dump")
                data["scenes"][scene]["vulkan_trace"] = {k: v for k, v in metrics.items() if ".vk_" in k}
        data["share_cycles"], _ = invoke(executable, "scoreboard_share_cycles", env, directory / "cycles.log")
        if args.signin:
            native = []
            for index in range(args.count):
                output = directory / f"signin-{index + 1:02}"
                output.mkdir()
                sample, _ = signin_process(binaries / ("desktop" + suffix), env, output,
                                           lambda pid: observe(pid, 2))
                native.append(sample)
            data["native_signin_samples"] = native
            data["native_signin"] = {
                key: statistics.median(run[key] for run in native)
                if all(isinstance(run[key], (int, float)) for run in native) else None
                for key in native[0]
            }
        save_report(destination, report)
    save_report(destination, report)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    sub = cli.add_subparsers(dest="action", required=True)
    builder = sub.add_parser("build", help="build each renderer in isolation and copy release binaries")
    builder.add_argument("output", type=Path)
    builder.add_argument("--features", choices=("classic", "lean"), nargs="+", default=["classic", "lean"])
    capture = sub.add_parser("capture", help="render fixture PNGs at three window sizes per variant and compare memory")
    capture.add_argument("binaries", type=Path)
    capture.add_argument("output", type=Path, help="fresh result directory")
    capture.add_argument("--profiles", choices=PROFILES, nargs="+", default=PROFILES)
    capture.add_argument("--count", type=int, default=3, help="fresh scene processes per measurement")
    capture.add_argument("--screenshots-only", action="store_true")
    capture.add_argument("--vulkan-allocations", action="store_true",
                         help="run a separate Vulkan device memory trace; requires the Vulkan SDK api_dump layer")

    capture.add_argument("--signin", action="store_true", help="also launch release apps under Xvfb (Linux)")
    probe = sub.add_parser("observe", help="sample a running Linux client, including when hidden to tray")
    probe.add_argument("pid", type=int)
    probe.add_argument("scene", help="label for the current state, for example hidden-in-voice")
    probe.add_argument("--seconds", type=float, default=5)
    args = cli.parse_args()
    if args.action == "build":
        for feature in args.features:
            build(feature, args.output.resolve() / feature)
    elif args.action == "capture":
        if args.count < 1:
            cli.error("--count must be positive")
        if args.signin and sys.platform != "linux":
            cli.error("--signin requires Xvfb and Linux procfs")
        with tempfile.TemporaryDirectory(prefix="falky-compare-") as scratch:
            record(args, Path(scratch))
    else:
        if not (sys.platform == "linux" and args.seconds > 0):
            cli.error("observe requires Linux and a positive duration")
        print(json.dumps({"scene": args.scene, "pid": args.pid, **observe(args.pid, args.seconds)}, indent=2))


if __name__ == "__main__":
    main()
