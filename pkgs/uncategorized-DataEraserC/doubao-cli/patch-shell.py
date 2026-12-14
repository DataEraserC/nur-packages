#!/usr/bin/env python3
import os
import re
import struct
import sys


def parse_elf(data):
    assert data[:4] == b"\x7fELF" and data[4] == 2 and data[5] == 1
    phoff = struct.unpack_from("<Q", data, 0x20)[0]
    phentsize = struct.unpack_from("<H", data, 0x36)[0]
    phnum = struct.unpack_from("<H", data, 0x38)[0]
    segments = []
    for i in range(phnum):
        off = phoff + i * phentsize
        p_type, p_flags, p_offset, p_vaddr, _, p_filesz, _, _ = struct.unpack_from(
            "<IIQQQQQQ", data, off
        )
        if p_type == 1:
            segments.append((p_offset, p_vaddr, p_filesz, p_flags))

    def off_to_vaddr(off):
        for p_offset, p_vaddr, p_filesz, _ in segments:
            if p_offset <= off < p_offset + p_filesz:
                return p_vaddr + off - p_offset
        raise ValueError(f"file offset {off:#x} is not in a load segment")

    return segments, off_to_vaddr


def patch_references(data, segments, old_vaddr, new_vaddr):
    patched = 0
    for p_offset, p_vaddr, p_filesz, p_flags in segments:
        if not p_flags & 1:
            continue
        pos = p_offset
        end = p_offset + p_filesz - 7
        while pos <= end:
            idx = data.find(b"\x48\x8d", pos, end + 7)
            if idx < 0:
                break
            pos = idx + 1
            if data[idx + 2] not in (0x05, 0x35):
                continue
            vaddr = p_vaddr + idx - p_offset
            disp = struct.unpack_from("<i", data, idx + 3)[0]
            if vaddr + 7 + disp != old_vaddr:
                continue
            new_disp = (new_vaddr - (vaddr + 7)) & 0xFFFFFFFF
            data[idx + 3 : idx + 7] = struct.pack("<I", new_disp)
            patched += 1
    if patched == 0:
        raise RuntimeError(f"no references to shell string at {old_vaddr:#x}")
    return patched


def find_string_ctor(data, segments, off_to_vaddr):
    pattern = bytes.fromhex("41574156415453504989f74889fb4889f7e8")
    matches = [m.start() for m in re.finditer(re.escape(pattern), data)]
    if len(matches) != 1:
        raise RuntimeError(f"expected one std::string ctor, found {len(matches)}")
    return off_to_vaddr(matches[0])


def find_shell_string(data, segments, off_to_vaddr):
    pos = 0
    while True:
        idx = data.find(b"/bin/bash\x00", pos)
        if idx < 0:
            raise RuntimeError("standalone /bin/bash string not found")
        if idx == 0 or data[idx - 1] == 0:
            return off_to_vaddr(idx)
        pos = idx + 1


def find_injection_slot(data, shell):
    min_len = len(shell) + 1
    for m in re.finditer(rb"/home/[A-Za-z0-9_./+-]+\.(?:cpp|hpp|cc|cxx)\x00", data):
        if min_len <= len(m.group()) <= 256:
            return m.start(), len(m.group())
    raise RuntimeError("no suitable source-path string found for injection")


def patch_file(path, shell):
    data = bytearray(open(path, "rb").read())
    segments, off_to_vaddr = parse_elf(data)
    shell_bytes = shell.encode()

    slot_off, slot_len = find_injection_slot(data, shell_bytes)
    data[slot_off : slot_off + slot_len] = shell_bytes + b"\x00" * (
        slot_len - len(shell_bytes)
    )
    new_vaddr = off_to_vaddr(slot_off)

    old_vaddr = find_shell_string(data, segments, off_to_vaddr)
    patched_refs = patch_references(data, segments, old_vaddr, new_vaddr)

    inline_pattern = bytes.fromhex(
        "41c647081248b82f62696e2f626173498947096641c747116800"
    )
    inline_matches = [m.start() for m in re.finditer(re.escape(inline_pattern), data)]
    if os.path.basename(path) == "libagent_infra.so":
        if len(inline_matches) != 1:
            raise RuntimeError(
                f"expected one inline /bin/bash sequence, found {len(inline_matches)}"
            )
        code_off = inline_matches[0]
        code_vaddr = off_to_vaddr(code_off)
        ctor_vaddr = find_string_ctor(data, segments, off_to_vaddr)
        seq = bytearray(bytes.fromhex("498d7f08"))
        next_vaddr = code_vaddr + len(seq) + 7
        seq += bytes.fromhex("488d35") + struct.pack(
            "<I", (new_vaddr - next_vaddr) & 0xFFFFFFFF
        )
        call_vaddr = code_vaddr + len(seq) + 5
        seq += b"\xe8" + struct.pack("<I", (ctor_vaddr - call_vaddr) & 0xFFFFFFFF)
        seq += b"\x90" * (len(inline_pattern) - len(seq))
        data[code_off : code_off + len(inline_pattern)] = seq
    elif inline_matches:
        raise RuntimeError("unexpected inline /bin/bash sequence")

    open(path, "wb").write(data)
    print(
        f"{os.path.basename(path)}: injected {shell}, patched {patched_refs} references"
    )


def main():
    if len(sys.argv) < 3:
        raise SystemExit(f"usage: {sys.argv[0]} <shell> <elf>...")
    shell = sys.argv[1]
    for path in sys.argv[2:]:
        patch_file(path, shell)


if __name__ == "__main__":
    main()
