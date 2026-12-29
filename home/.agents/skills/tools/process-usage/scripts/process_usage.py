# /// script
# requires-python = ">=3.12"
# dependencies = []
# ///
"""Print a markdown report of what is using the CPU, RAM, swap, and GPU.

CPU and GPU use are measured between two snapshots of /proc and /sys, because
`ps` reports an average over each process's whole life. Command lines can hold
secrets, so only a short program label derived from them is printed.

Linux only. GPU figures come from the DRM and KFD kernel interfaces, which
amdgpu fills in completely and the proprietary NVIDIA driver does not.

Usage:
    uv run process_usage.py [sample-seconds]   (default: 3)
"""

from __future__ import annotations

import os
import re
import shutil
import subprocess
import sys
import time
from collections import defaultdict
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from pathlib import Path

TOP_N = 12
BAR_WIDTH = 20
DEFAULT_SAMPLE_SECONDS = 3.0
MAX_SAMPLE_SECONDS = 60.0
GPU_POLL_SECONDS = 0.1
# Processes below these are left out of their tables.
MIN_LISTED_CORES = 0.01
MIN_LISTED_BYTES = 50 * 1024**2

PROC = Path("/proc")
DRM = Path("/sys/class/drm")
KFD_PROCS = Path("/sys/class/kfd/kfd/proc")
HOME = Path.home()
CLOCK_TICKS = os.sysconf("SC_CLK_TCK")

INTERPRETER = re.compile(r"(node|bun|deno|ruby|perl|php|bash|zsh|sh|python[\d.]*)")
# Interpreter flags whose next argument is a value, not the script.
VALUE_FLAGS = frozenset({"-r", "--require", "--import", "--loader", "-C", "-W", "-X", "-o"})
INLINE_CODE_FLAGS = frozenset({"-e", "-c", "-p", "--eval", "--print"})
# File and directory names that do not identify a program, version hashes included.
VAGUE_NAME = re.compile(r"server|index|main|cli|start|run|app|bundle|dist|build|bin|src|lib|out|[0-9a-f]{7,}")


# --- formatting ---------------------------------------------------------------


def human(n: int) -> str:
    size = float(n)
    for unit in ("B", "K", "M", "G"):
        if size < 1024:
            return f"{size:.0f}{unit}" if unit in ("B", "K") else f"{size:.1f}{unit}"
        size /= 1024
    return f"{size:.1f}T"


def bar(part: float, total: float) -> str:
    share = min(part / total, 1.0) if total else 0.0
    filled = round(share * BAR_WIDTH)
    return f"`{'█' * filled}{'░' * (BAR_WIDTH - filled)}` {share:.0%}"


def age(seconds: float) -> str:
    minutes = int(seconds // 60)
    if minutes < 1:
        return f"{int(seconds)}s"
    if minutes < 60:
        return f"{minutes}m"
    if minutes < 24 * 60:
        return f"{minutes // 60}h {minutes % 60}m"
    return f"{minutes // (24 * 60)}d {minutes // 60 % 24}h"


def code(text: str) -> str:
    """text as inline code that cannot break out of its table cell."""
    return "`" + re.sub(r"[`|\s]+", " ", text).strip() + "`"


def display(path: Path) -> str:
    if path == HOME:
        return "~"
    if path.is_relative_to(HOME):
        return f"~/{path.relative_to(HOME)}"
    return str(path)


def table(headers: list[str], right_aligned: set[int], rows: list[list[str]]) -> str:
    sep = ["--:" if i in right_aligned else "---" for i in range(len(headers))]
    lines = ["| " + " | ".join(headers) + " |", "|" + "|".join(sep) + "|"]
    lines += ["| " + " | ".join(row) + " |" for row in rows]
    return "\n".join(lines)


def section(title: str, body: str) -> str:
    return f"### {title}\n\n{body}"


# --- collection: processes ----------------------------------------------------


def read(path: Path) -> str | None:
    """Contents of a /proc or /sys file, or None if it is gone, unreadable, or unsupported."""
    try:
        return path.read_text(errors="replace")
    except OSError:
        return None


def read_int(path: Path) -> int | None:
    text = (read(path) or "").strip()
    return int(text) if text.isdecimal() else None


def kib_fields(text: str) -> dict[str, int]:
    """Bytes by key, from the `Key:  123 kB` lines of /proc files."""
    return {k: int(v) * 1024 for k, v in re.findall(r"^([\w()-]+):\s+(\d+) [kK]i?B$", text, re.MULTILINE)}


def pids() -> Iterator[int]:
    return (int(p.name) for p in PROC.iterdir() if p.name.isdecimal())


@dataclass(frozen=True)
class ProcId:
    """A process across snapshots; the start time guards against PID reuse."""

    pid: int
    start_ticks: int


def cpu_ticks_by_process() -> dict[ProcId, int]:
    ticks: dict[ProcId, int] = {}
    for pid in pids():
        stat = read(PROC / str(pid) / "stat")
        if stat is None:
            continue
        # The command name is parenthesised and may itself contain spaces or parens.
        fields = stat.rpartition(")")[2].split()
        ticks[ProcId(pid, int(fields[19]))] = int(fields[11]) + int(fields[12])
    return ticks


def machine_busy_ticks() -> int:
    user, nice, system, _idle, _iowait, irq, softirq, steal = map(
        int, (PROC / "stat").read_text().split("\n", 1)[0].split()[1:9]
    )
    return user + nice + system + irq + softirq + steal


def script_name(arg: str) -> str:
    """A script path as its npm package, or else its file name.

    A file name that says nothing (`server.mjs`) gets the nearest telling directory.
    """
    package = re.search(r".*/node_modules/((?:@[^/]+/)?[^/.][^/]*)/", arg)
    if package:
        return package.group(1)
    path = Path(arg)
    if not VAGUE_NAME.fullmatch(path.stem):
        return path.name
    owner = next((d.name for d in path.parents if d.name and not VAGUE_NAME.fullmatch(d.name)), None)
    return f"{owner}/{path.name}" if owner else path.name


def program_label(comm: str, cmdline: str) -> str:
    argv = cmdline.rstrip("\0").split("\0")
    if not argv[0]:
        return f"[{comm}]"
    # A process that rewrites its title (postgres, nginx, sshd) leaves one string.
    program = Path(argv[0]).name if len(argv) > 1 else Path(argv[0].split()[0]).name.rstrip(":")
    if not INTERPRETER.fullmatch(program.lstrip("-")):
        return program
    args = iter(argv[1:])
    for arg in args:
        if arg in INLINE_CODE_FLAGS:
            return f"{program} (inline)"
        if arg == "-m":
            return f"{program} {next(args, '')}".strip()
        if arg in VALUE_FLAGS:
            next(args, None)
        elif arg and not arg.startswith("-") and not INTERPRETER.fullmatch(Path(arg).name):
            return f"{program} {script_name(arg)}"
    return program


@dataclass(frozen=True)
class Process:
    pid: int
    label: str
    age_seconds: float
    cores: float
    private: int
    swap: int
    rss: int


def load_process(proc_id: ProcId, cores: float, uptime: float) -> Process | None:
    base = PROC / str(proc_id.pid)
    status, comm, cmdline = read(base / "status"), read(base / "comm"), read(base / "cmdline")
    if status is None or comm is None or cmdline is None:
        return None
    memory = kib_fields(status)
    return Process(
        pid=proc_id.pid,
        label=program_label(comm.strip(), cmdline),
        age_seconds=max(uptime - proc_id.start_ticks / CLOCK_TICKS, 0.0),
        cores=cores,
        private=memory.get("RssAnon", 0),
        swap=memory.get("VmSwap", 0),
        rss=memory.get("VmRSS", 0),
    )


def container_names() -> dict[str, str]:
    if shutil.which("docker") is None:
        return {}
    cmd = ["docker", "ps", "--no-trunc", "--format", "{{.ID}} {{.Names}}"]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, check=False, timeout=5)
    except subprocess.TimeoutExpired:
        return {}
    return dict(line.split(" ", 1) for line in proc.stdout.splitlines())


def location(pid: int, containers: dict[str, str]) -> str:
    """The container a process runs in, or else its working directory."""
    container = re.search(r"docker[-/]([0-9a-f]{64})", read(PROC / str(pid) / "cgroup") or "")
    if container:
        return f"docker: {code(containers.get(container.group(1), container.group(1)[:12]))}"
    try:
        return code(display((PROC / str(pid) / "cwd").readlink()))
    except OSError:
        return "-"


# --- collection: GPU ----------------------------------------------------------


@dataclass(frozen=True)
class Gpu:
    card: str
    device: Path

    def busy_percent(self) -> int | None:
        return read_int(self.device / "gpu_busy_percent")

    def vram(self) -> tuple[int, int] | None:
        used = read_int(self.device / "mem_info_vram_used")
        total = read_int(self.device / "mem_info_vram_total")
        return None if used is None or total is None else (used, total)


def gpus() -> list[Gpu]:
    cards = sorted(p for p in DRM.glob("card*") if re.fullmatch(r"card\d+", p.name))
    return [Gpu(p.name, p / "device") for p in cards]


@dataclass(frozen=True)
class GpuClient:
    """One open DRM file; a process can hold several, and can share one with a child."""

    pid: int
    engine_ns: dict[str, int]
    vram: int


@dataclass(frozen=True)
class GpuClients:
    by_id: dict[tuple[str, str], GpuClient]
    unreadable_processes: int


def gpu_clients() -> GpuClients:
    found: dict[tuple[str, str], GpuClient] = {}
    unreadable = 0
    for pid in pids():
        base = PROC / str(pid)
        try:
            fds = list((base / "fd").iterdir())
        except PermissionError:
            # Kernel threads have no command line and never open the GPU.
            unreadable += bool(read(base / "cmdline"))
            continue
        except OSError:
            continue
        for fd in fds:
            try:
                if not str(fd.readlink()).startswith("/dev/dri/"):
                    continue
            except OSError:
                continue
            info = read(base / "fdinfo" / fd.name) or ""
            fields = dict(re.findall(r"^(drm-[\w-]+):\s*(.+)$", info, re.MULTILINE))
            if "drm-client-id" not in fields:
                continue
            memory = kib_fields(info)
            found[fields.get("drm-pdev", ""), fields["drm-client-id"]] = GpuClient(
                pid=pid,
                engine_ns={
                    key.removeprefix("drm-engine-"): int(value.split()[0])
                    for key, value in fields.items()
                    if key.startswith("drm-engine-") and value.endswith(" ns")
                },
                vram=memory.get("drm-resident-vram", memory.get("drm-memory-vram", 0)),
            )
    return GpuClients(found, unreadable)


def kfd_vram_by_pid() -> dict[int, int]:
    """VRAM held by ROCm compute processes, whose engine time DRM does not report."""
    if not KFD_PROCS.is_dir():
        return {}
    return {
        int(p.name): sum(read_int(f) or 0 for f in p.glob("vram_*")) for p in KFD_PROCS.iterdir() if p.name.isdecimal()
    }


@dataclass(frozen=True)
class GpuUse:
    engine_shares: dict[str, float]
    vram: int
    compute: bool

    @property
    def busiest(self) -> tuple[str, float]:
        return max(self.engine_shares.items(), key=lambda kv: kv[1], default=("", 0.0))


def gpu_use_by_pid(before: GpuClients, after: GpuClients, seconds: float) -> dict[int, GpuUse]:
    shares: dict[int, dict[str, float]] = defaultdict(lambda: defaultdict(float))
    vram: dict[int, int] = defaultdict(int)
    for client_id, client in after.by_id.items():
        earlier = before.by_id.get(client_id)
        for engine, ns in client.engine_ns.items():
            started_at = earlier.engine_ns.get(engine, 0) if earlier else 0
            shares[client.pid][engine] += max(ns - started_at, 0) / (seconds * 1e9)
        vram[client.pid] += client.vram
    compute = kfd_vram_by_pid()
    return {
        pid: GpuUse(dict(shares[pid]), max(vram[pid], compute.get(pid, 0)), pid in compute)
        for pid in vram.keys() | compute.keys()
    }


# --- collection: sample -------------------------------------------------------


@dataclass(frozen=True)
class Sample:
    seconds: float
    busy_cores: float
    processes: list[Process]
    gpu_busy: dict[str, float]
    gpu_use: dict[int, GpuUse]
    gpu_unreadable: int

    @property
    def unattributed_cores(self) -> float:
        return max(self.busy_cores - sum(p.cores for p in self.processes), 0.0)


def poll_gpu_busy(cards: list[Gpu], seconds: float) -> dict[str, float]:
    """Mean busy percent per card over `seconds`; sleeps for that long either way."""
    readings: dict[str, list[int]] = defaultdict(list)
    deadline = time.monotonic() + seconds
    while (remaining := deadline - time.monotonic()) > 0:
        for card in cards:
            if (busy := card.busy_percent()) is not None:
                readings[card.card].append(busy)
        time.sleep(min(GPU_POLL_SECONDS, remaining))
    return {card: sum(values) / len(values) for card, values in readings.items()}


def take_sample(cards: list[Gpu], seconds: float) -> Sample:
    gpu_before, gpu_started = gpu_clients(), time.monotonic()
    ticks_before, busy_before, cpu_started = cpu_ticks_by_process(), machine_busy_ticks(), time.monotonic()
    gpu_busy = poll_gpu_busy(cards, seconds)
    ticks_after, busy_after, cpu_ended = cpu_ticks_by_process(), machine_busy_ticks(), time.monotonic()
    gpu_after, gpu_ended = gpu_clients(), time.monotonic()

    window = cpu_ended - cpu_started
    uptime = float((PROC / "uptime").read_text().split()[0])
    loaded = (
        load_process(proc_id, (ticks - ticks_before.get(proc_id, 0)) / CLOCK_TICKS / window, uptime)
        for proc_id, ticks in ticks_after.items()
        if proc_id.pid != os.getpid()
    )
    return Sample(
        seconds=window,
        busy_cores=(busy_after - busy_before) / CLOCK_TICKS / window,
        processes=[p for p in loaded if p],
        gpu_busy=gpu_busy,
        gpu_use=gpu_use_by_pid(gpu_before, gpu_after, gpu_ended - gpu_started),
        gpu_unreadable=gpu_after.unreadable_processes,
    )


# --- sections -----------------------------------------------------------------


def pressure(resource: str) -> str:
    """Share of the last minute in which some task was stalled on the resource."""
    m = re.search(r"^some .*avg60=([\d.]+)", read(PROC / "pressure" / resource) or "", re.MULTILINE)
    return f"{float(m.group(1)):.1f}%" if m else "-"


def overview_section(sample: Sample, cards: list[Gpu]) -> str:
    cores = os.cpu_count() or 1
    memory = kib_fields((PROC / "meminfo").read_text())
    ram_total, swap_total = memory["MemTotal"], memory["SwapTotal"]
    ram_used = ram_total - memory["MemAvailable"]
    swap_used = swap_total - memory["SwapFree"]
    rows = [
        ["CPU", f"{sample.busy_cores:.1f} cores", f"{cores} cores", bar(sample.busy_cores, cores), pressure("cpu")],
        ["RAM", human(ram_used), human(ram_total), bar(ram_used, ram_total), pressure("memory")],
    ]
    if swap_total:
        rows.append(["Swap", human(swap_used), human(swap_total), bar(swap_used, swap_total), "-"])
    for card in cards:
        if (busy := sample.gpu_busy.get(card.card)) is not None:
            rows.append([f"GPU ({card.card})", f"{busy:.0f}%", "100%", bar(busy, 100), "-"])
        if (vram := card.vram()) is not None:
            rows.append([f"VRAM ({card.card})", human(vram[0]), human(vram[1]), bar(*vram), "-"])
    return section(
        f"Overview ({sample.seconds:.1f}s sample)",
        table(["Resource", "Used", "Total", "Use", "Stalled (1m)"], {1, 2, 4}, rows),
    )


def cpu_section(sample: Sample, where: Callable[[int], str]) -> str:
    busy = [p for p in sample.processes if p.cores >= MIN_LISTED_CORES]
    top = sorted(busy, key=lambda p: p.cores, reverse=True)[:TOP_N]
    if not top:
        return section("CPU", "_No process used measurable CPU during the sample._")
    rows = [
        [str(p.pid), code(p.label), f"{p.cores:.2f}", bar(p.cores, sample.busy_cores), age(p.age_seconds), where(p.pid)]
        for p in top
    ]
    return section("CPU", table(["PID", "Program", "Cores", "Share of use", "Age", "Where"], {0, 2, 4}, rows))


def memory_section(sample: Sample, where: Callable[[int], str]) -> str:
    large = [p for p in sample.processes if p.private + p.swap >= MIN_LISTED_BYTES]
    top = sorted(large, key=lambda p: p.private + p.swap, reverse=True)[:TOP_N]
    if not top:
        return section("Memory", f"_No process holds {human(MIN_LISTED_BYTES)} or more._")
    rows = [
        [str(p.pid), code(p.label), human(p.private), human(p.swap), human(p.rss), age(p.age_seconds), where(p.pid)]
        for p in top
    ]
    return section(
        "Memory (private RAM + swap)",
        table(["PID", "Program", "Private", "Swap", "RSS", "Age", "Where"], {0, 2, 3, 4, 5}, rows),
    )


def gpu_section(sample: Sample, cards: list[Gpu], where: Callable[[int], str]) -> str:
    if not cards:
        return section("GPU", "_No GPU found under `/sys/class/drm`._")
    processes = {p.pid: p for p in sample.processes}
    users = [(processes[pid], use) for pid, use in sample.gpu_use.items() if pid in processes]
    users.sort(key=lambda pu: (pu[1].busiest[1], pu[1].vram), reverse=True)
    rows = []
    for p, use in users[:TOP_N]:
        engine, share = use.busiest
        busy = f"{share:.0%} {engine}" if share or not use.compute else "compute, not measured"
        rows.append([str(p.pid), code(p.label), busy.strip(), human(use.vram), age(p.age_seconds), where(p.pid)])
    parts = []
    if rows:
        parts.append(table(["PID", "Program", "Busiest engine", "VRAM", "Age", "Where"], {0, 2, 3, 4}, rows))
    else:
        parts.append("_No visible process has the GPU open._")
    silent = [card.card for card in cards if card.card not in sample.gpu_busy]
    if silent:
        parts.append(f"_The driver for {', '.join(silent)} does not report total GPU use through sysfs._")
    if sample.gpu_unreadable:
        parts.append(
            f"_{sample.gpu_unreadable} processes of other users could not be checked for GPU use; "
            "rerun with sudo to include them._"
        )
    return section("GPU", "\n\n".join(parts))


def program_section(sample: Sample) -> str | None:
    groups: dict[str, list[Process]] = defaultdict(list)
    for p in sample.processes:
        groups[p.label].append(p)
    totals = [
        (label, len(ps), sum(p.cores for p in ps), sum(p.private for p in ps), sum(p.swap for p in ps))
        for label, ps in groups.items()
        if len(ps) > 1
    ]
    listed = [t for t in totals if t[3] + t[4] >= MIN_LISTED_BYTES or t[2] >= MIN_LISTED_CORES]
    if not listed:
        return None
    listed.sort(key=lambda t: t[3] + t[4], reverse=True)
    rows = [
        [code(label), str(count), f"{cores:.2f}", human(private), human(swap)]
        for label, count, cores, private, swap in listed[:TOP_N]
    ]
    return section(
        "Programs with several processes",
        table(["Program", "Processes", "Cores", "Private", "Swap"], {1, 2, 3, 4}, rows),
    )


# --- main ---------------------------------------------------------------------


def parse_seconds(args: list[str]) -> float:
    if not args:
        return DEFAULT_SAMPLE_SECONDS
    try:
        seconds = float(args[0])
    except ValueError:
        seconds = 0.0
    if len(args) > 1 or not 0 < seconds <= MAX_SAMPLE_SECONDS:
        sys.exit(
            f"process-usage: expected one sample length in seconds, above 0 and up to "
            f"{MAX_SAMPLE_SECONDS:.0f}, got {' '.join(args)!r}; omit it for {DEFAULT_SAMPLE_SECONDS:.0f}."
        )
    return seconds


def main() -> None:
    if sys.platform != "linux":
        sys.exit(f"process-usage: reads Linux /proc and /sys, which {sys.platform} does not have.")
    seconds = parse_seconds(sys.argv[1:])

    cards = gpus()
    sample = take_sample(cards, seconds)
    containers = container_names()

    def where(pid: int) -> str:
        return location(pid, containers)

    sections = [
        overview_section(sample, cards),
        cpu_section(sample, where),
        memory_section(sample, where),
        gpu_section(sample, cards, where),
        program_section(sample),
    ]
    print("\n\n".join(s for s in sections if s))
    if sample.unattributed_cores >= 0.1:
        print(
            f"\n_{sample.unattributed_cores:.1f} cores of CPU use could not be tied to a running process: "
            "short-lived processes that exited during the sample, interrupts, and this report itself._"
        )


if __name__ == "__main__":
    main()
