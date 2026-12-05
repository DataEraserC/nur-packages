"""Build-time handling for the CodeArts sandbox runner.

The kernel runs every bash tool command through `linux_sandbox`, a runner it
extracts on first start from an archive embedded in its own payload. The
runner is a pkg-packed Node.js executable linked against /lib64's glibc
loader, so on NixOS it exits 127 before printing anything and every bash
call comes back empty.

The package installs a copy under libexec and points the kernel at it
through TOOLSET_DLL_ROOT_PATH. The copy keeps its original layout: pkg
indexes the appended payload by absolute file offset, and patchelf moves
whole sections, so the two things the loader needs are edited in place.

usage:
  sandbox-toolset.py extract <kernel> <toolset-root>
  sandbox-toolset.py link <linux_sandbox> <interpreter> <runpath>
  sandbox-toolset.py check <toolset-root>
"""

import io
import json
import os
import re
import struct
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path

RUNNER = "linux_sandbox"
# The environment variable the kernel's sandbox manager reads first.
ROOT_OVERRIDE = b"TOOLSET_DLL_ROOT_PATH"
# What bubblewrap reports where an unprivileged process may not create
# namespaces, such as a builder without a user namespace or a host whose
# AppArmor confines them.
DENIED = re.compile(r"not permitted|Permission denied|No permissions", re.IGNORECASE)

# Program header types, segment permissions and dynamic section tags the
# link step reads and writes.
PT_LOAD, PT_DYNAMIC, PT_INTERP = 1, 2, 3
PF_X, PF_W = 1, 2
DT_NULL, DT_RPATH, DT_STRTAB, DT_STRSZ, DT_RUNPATH = 0, 15, 5, 10, 29
PAGE = 4096

# Paths the runner binds read-write into the command sandbox when they exist.
HOME_PATHS = (
    ".cache",
    ".local/bin",
    ".local/lib",
    ".local/share",
    "go",
    ".m2/repository",
    ".gradle",
    ".npm",
    ".cargo",
)


def carve(kernel):
    """Return the one archive embedded in the kernel that ships the runner.

    The kernel payload holds several zips, stored raw. Each ends with an end
    of central directory record whose offsets locate the start of its archive.
    """
    found = []
    for record in re.finditer(b"PK\x05\x06", kernel):
        end = record.start()
        if end + 22 > len(kernel):
            continue
        _, _, _, _, _, directory_size, directory_offset, comment_size = (
            struct.unpack_from("<IHHHHIIH", kernel, end)
        )
        start = end - directory_size - directory_offset
        if start < 0 or kernel[start : start + 4] != b"PK\x03\x04":
            continue
        archive = kernel[start : end + 22 + comment_size]
        try:
            with zipfile.ZipFile(io.BytesIO(archive)) as contents:
                if any(
                    name.rsplit("/", 1)[-1] == RUNNER for name in contents.namelist()
                ):
                    found.append(archive)
        except (
            zipfile.BadZipFile,
            NotImplementedError,
            OSError,
            ValueError,
            struct.error,
        ):
            continue
    if len(found) != 1:
        sys.exit(
            "expected exactly one embedded archive shipping %s, found %d"
            % (RUNNER, len(found))
        )
    return found[0]


def extract(kernel, root):
    payload = kernel.read_bytes()
    if ROOT_OVERRIDE not in payload:
        sys.exit(f"the kernel no longer reads {ROOT_OVERRIDE.decode()}")
    with zipfile.ZipFile(io.BytesIO(carve(payload))) as contents:
        files = [info for info in contents.infolist() if not info.is_dir()]
        # The kernel opens <TOOLSET_DLL_ROOT_PATH>/<arch>/linux_sandbox, so
        # the root takes the place of the archive's top-level directory.
        tops = {Path(info.filename).parts[0] for info in files}
        if len(tops) != 1:
            sys.exit(
                "expected one top-level directory in the toolset archive, found %r"
                % sorted(tops)
            )
        for info in files:
            relative = Path(*Path(info.filename).parts[1:])
            if not relative.parts or ".." in relative.parts or relative.is_absolute():
                sys.exit(f"unexpected toolset archive entry {info.filename!r}")
            target = root / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(contents.read(info))
            target.chmod(0o755)
    if len(list(root.glob("*/" + RUNNER))) != 1:
        sys.exit(f"expected exactly one {RUNNER} under {root}")


def padding(data, headers, after):
    """Return the largest zero tail of a read-only load segment past `after`.

    The kernel maps load segments by whole pages and does not zero the tail
    of one that has no BSS, so the padding after its last byte is readable
    at the address that follows the segment's content.
    """
    found = []
    for _, kind, flags, offset, address, _, size, memory, _ in headers:
        if kind != PT_LOAD or flags & (PF_X | PF_W) or size != memory:
            continue
        end = offset + size
        tail = -end % PAGE
        if tail and address + size > after and not any(data[end : end + tail]):
            found.append((tail, end, address + size))
    return max(found, default=None)


def link(runner, interpreter, runpath):
    """Point the runner at the interpreter and the libraries without moving a byte.

    Both paths go into the padding of a load segment. The runpath takes the
    first unused entry of the dynamic section, and the size of the string
    table is grown to reach it: offsets into the table stay within bounds.
    """
    data = bytearray(runner.read_bytes())
    if data[:6] != b"\x7fELF\x02\x01":
        sys.exit(f"expected a 64-bit little endian ELF in {runner}")
    table, sections = struct.unpack_from("<QQ", data, 0x20)
    entry, count, section_entry, section_count, names = struct.unpack_from(
        "<HHHHH", data, 0x36
    )
    headers = [
        (table + i * entry,) + struct.unpack_from("<IIQQQQQQ", data, table + i * entry)
        for i in range(count)
    ]
    if not any(header[1] == PT_INTERP for header in headers):
        sys.exit(f"no interpreter in {runner}")

    dynamic = next((header for header in headers if header[1] == PT_DYNAMIC), None)
    if dynamic is None:
        sys.exit(f"no dynamic section in {runner}")
    entries = [
        struct.unpack_from("<qQ", data, dynamic[3] + i * 16)
        for i in range(dynamic[6] // 16)
    ]
    tags = [tag for tag, _ in entries]
    if DT_RPATH in tags or DT_RUNPATH in tags:
        sys.exit(f"{runner} already has a runpath")
    if DT_STRTAB not in tags or DT_STRSZ not in tags or DT_NULL not in tags:
        sys.exit(f"incomplete dynamic section in {runner}")
    null = tags.index(DT_NULL)
    if null + 1 >= len(entries) or tags[null + 1] != DT_NULL:
        sys.exit(f"expected a spare entry after DT_NULL in {runner}")

    room = padding(data, headers, entries[tags.index(DT_STRTAB)][1])
    needed = len(interpreter) + len(runpath) + 2
    if room is None or room[0] < needed:
        sys.exit(
            "expected at least %d bytes of zero padding in a read-only load segment of %s"
            % (needed, runner)
        )
    _, interpreter_file, interpreter_address = room
    runpath_file = interpreter_file + len(interpreter) + 1
    runpath_address = interpreter_address + len(interpreter) + 1
    data[interpreter_file:runpath_file] = interpreter + b"\0"
    data[runpath_file : runpath_file + len(runpath) + 1] = runpath + b"\0"

    size = len(interpreter) + 1
    for header in headers:
        if header[1] == PT_INTERP:
            struct.pack_into(
                "<QQQQQ",
                data,
                header[0] + 8,
                interpreter_file,
                interpreter_address,
                interpreter_address,
                size,
                size,
            )
    # Tools such as patchelf read the section rather than the segment.
    if section_count:
        strings = struct.unpack_from(
            "<Q", data, sections + names * section_entry + 0x18
        )[0]
        for i in range(section_count):
            base = sections + i * section_entry
            start = strings + struct.unpack_from("<I", data, base)[0]
            if data[start : data.index(b"\0", start)] == b".interp":
                struct.pack_into(
                    "<QQQ",
                    data,
                    base + 0x10,
                    interpreter_address,
                    interpreter_file,
                    size,
                )

    table_address = entries[tags.index(DT_STRTAB)][1]
    struct.pack_into(
        "<qQ", data, dynamic[3] + null * 16, DT_RUNPATH, runpath_address - table_address
    )
    struct.pack_into(
        "<qQ",
        data,
        dynamic[3] + tags.index(DT_STRSZ) * 16,
        DT_STRSZ,
        runpath_address + len(runpath) + 1 - table_address,
    )
    runner.write_bytes(data)


def can_isolate(bwrap):
    """Whether this environment lets an unprivileged bubblewrap isolate."""
    if not bwrap.is_file():
        return True
    probe = subprocess.run(
        [
            str(bwrap),
            "--unshare-user-try",
            "--unshare-ipc",
            "--unshare-pid",
            "--ro-bind",
            "/",
            "/",
            "--proc",
            "/proc",
            "--dev",
            "/dev",
            "--",
            "sh",
            "-c",
            "exit 0",
        ],
        capture_output=True,
        text=True,
        timeout=60,
    )
    if probe.returncode == 0:
        return True
    sys.stderr.write(probe.stderr)
    if not DENIED.search(probe.stderr):
        sys.exit(
            f"bubblewrap failed for a reason other than permissions:\n{probe.stderr}"
        )
    return False


def check(root):
    runners = sorted(root.glob("*/" + RUNNER))
    if len(runners) != 1:
        sys.exit(f"expected exactly one {RUNNER} under {root}")
    if not can_isolate(runners[0].parent / "bwrap"):
        print("skipped the probe: this build environment cannot create a sandbox")
        return
    marker = "codearts-sandbox-ok"
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp)
        for relative in (*HOME_PATHS, "work"):
            (home / relative).mkdir(parents=True)
        # The same request the kernel writes to the runner's stdin.
        request = {
            "action": "execute_background",
            "command": "echo " + marker,
            "config": {
                "workdir": [str(home / "work")],
                "network_policy": "deny_all",
                "resource_limits": {
                    "max_cpu_percent": 50,
                    "max_memory_mb": 8192,
                    "max_execution_time_seconds": 36000,
                },
            },
        }
        run = subprocess.run(
            [str(runners[0])],
            input=json.dumps(request) + "\n",
            capture_output=True,
            text=True,
            env={**os.environ, "HOME": str(home)},
            timeout=120,
        )
    results = []
    for line in run.stdout.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if event.get("type") == "result":
            results.append(event)
    if (
        run.returncode != 0
        or len(results) != 1
        or results[0].get("success") is not True
        or marker not in results[0].get("stdout", "")
    ):
        sys.exit(
            "the sandbox runner did not execute the probe command\nexit: %d\nstdout:\n%s\nstderr:\n%s"
            % (run.returncode, run.stdout, run.stderr)
        )
    print(
        f"sandbox runner executed the probe command: {results[0]['stdout'].strip()!r}"
    )


def main():
    argument_counts = {"extract": 2, "link": 3, "check": 1}
    if len(sys.argv) < 2 or len(sys.argv) - 2 != argument_counts.get(sys.argv[1]):
        sys.exit(__doc__)
    if sys.argv[1] == "link":
        link(Path(sys.argv[2]), sys.argv[3].encode(), sys.argv[4].encode())
    else:
        command = {"extract": extract, "check": check}[sys.argv[1]]
        command(*(Path(argument) for argument in sys.argv[2:]))


if __name__ == "__main__":
    main()
