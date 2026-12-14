#!/usr/bin/env python3
"""Refresh flake inputs without drifting the ones nix-config overrides.

nix-config consumes this flake with `inputs.<nur-DataEraserC>.inputs.<name>.follows`,
so the derivations it evaluates use nix-config's own revision of those inputs.
The nightly auto-update must leave them alone: bumping them to upstream's tip
changes every derivation below them and the binary cache built from this lock
stops matching the hosts.

Names to leave alone come from `tools/nix-config-follows.txt`; their revisions
come from nix-config's own lock, which `--from` points at (nix-config's
`just nur-sync` runs that half).
"""

import argparse
import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FOLLOWS = ROOT / "tools" / "nix-config-follows.txt"


def read_lock(source):
    """Read a lock file; accept a local path or an http(s) URL."""
    if source.startswith(("http://", "https://")):
        import urllib.request

        with urllib.request.urlopen(source, timeout=30) as response:
            return json.load(response)
    return json.loads(Path(source).expanduser().read_text())


def resolve(lock, ref):
    """Follow a node reference: either a node name or a path of input names."""
    nodes = lock["nodes"]
    if isinstance(ref, str):
        return nodes[ref]
    node = nodes["root"]
    for name in ref:
        node = nodes[node["inputs"][name]]
    return node


def locked_url(node):
    """Build the flake URL that pins an input to the revision its node records."""
    locked = node["locked"]
    kind = locked["type"]
    if kind in ("github", "gitlab"):
        return f"{kind}:{locked['owner']}/{locked['repo']}/{locked['rev']}"
    if kind == "path":
        return f"path:{locked['path']}"
    sys.exit(f"error: unsupported input type {kind!r}")


def identity(node):
    """Compare origins without their moving parts (rev, ref, narHash)."""
    original = node.get("original", {})
    kind = original.get("type")
    if kind in ("github", "gitlab"):
        # Owner and repo are case-insensitive there, and the two locks disagree
        # on the casing of the same upstream.
        return (kind, original.get("owner").lower(), original.get("repo").lower())
    return (kind, original.get("url"), original.get("path"))


def followed_names():
    """Inputs nix-config overrides, one per line, `#` starts a comment."""
    names = []
    for line in FOLLOWS.read_text().splitlines():
        name = line.split("#", 1)[0].strip()
        if name:
            names.append(name)
    return names


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--from",
        dest="source",
        help="nix-config flake.lock to copy the pinned inputs' revisions from",
    )
    parser.add_argument(
        "--sync-only",
        action="store_true",
        help="only copy the pinned revisions, do not bump the other inputs",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="print the commands instead of running them",
    )
    args = parser.parse_args()

    local = json.loads((ROOT / "flake.lock").read_text())
    local_inputs = local["nodes"]["root"]["inputs"]
    pinned = followed_names()

    for name in pinned:
        if name not in local_inputs:
            sys.exit(
                f"error: {FOLLOWS} lists {name!r}, which is not an input of this flake"
            )

    commands = []

    if not args.sync_only:
        unpinned = sorted(set(local_inputs) - set(pinned))
        if unpinned:
            commands.append(["nix", "flake", "update", *unpinned])
        if pinned:
            print("leaving pinned inputs to nix-config: " + " ".join(sorted(pinned)))

    if args.source:
        remote = read_lock(args.source)
        stale = {}
        for name in pinned:
            # Resolve through nix-config's own lock, so a rename on that side
            # surfaces as an error instead of a silent mismatch.
            remote_inputs = remote["nodes"]["root"]["inputs"]
            if name not in remote_inputs:
                sys.exit(f"error: {args.source} has no {name!r} input")
            target = resolve(remote, remote_inputs[name])
            here = resolve(local, local_inputs[name])
            if identity(here) != identity(target):
                sys.exit(
                    f"error: {name} comes from {identity(here)} here but "
                    f"{identity(target)} in nix-config; refusing to swap the upstream"
                )
            if here.get("locked") != target.get("locked"):
                stale[name] = locked_url(target)
        if stale:
            command = ["nix", "flake", "lock"]
            for name, url in sorted(stale.items()):
                command += ["--override-input", name, url]
            commands.append(command)
        elif pinned:
            print("pinned inputs already match " + str(args.source))

    if not commands:
        print("nothing to do")
        return 0
    for command in commands:
        print("+ " + " ".join(command))
    if args.dry_run:
        return 0

    for command in commands:
        result = subprocess.run(command, cwd=ROOT, check=False)
        if result.returncode != 0:
            return result.returncode
    return 0


if __name__ == "__main__":
    sys.exit(main())
