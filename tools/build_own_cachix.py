#!/usr/bin/env nix-shell
#!nix-shell -i python3 -p python3
import json
import os
import re
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SYSTEM = "x86_64-linux"
DEFAULT_BATCH_SIZE = 20

# The own-package rules (directories + passthru.ownPackage) live in
# helpers/own-packages.nix, shared with the auto-update selection
# (tools/update-package --own via the runner's predicate argument).
#
# BUILD_ONLY (env, optional): comma/space separated own-package names. When set,
# only those packages are built, so a single package (e.g. codeg-server-nightly)
# can be built and cached without touching unrelated, possibly-broken packages.


def candidates():
    # Pin <nixpkgs> to the flake-locked tree so the lib used by the filter
    # matches what the flake builds; --impure because the filter imports
    # helpers/own-packages.nix from the working tree.
    nixpkgs = subprocess.run(
        [
            "nix",
            "eval",
            "--impure",
            "--raw",
            "--expr",
            "(builtins.getFlake (toString ./.)).inputs.nixpkgs.outPath",
        ],
        capture_output=True,
        text=True,
        check=True,
        cwd=ROOT,
    ).stdout.strip()
    expr = f"""
      x:
      let
        lib = (import {nixpkgs} {{ }}).lib;
        inherit (import {ROOT}/helpers/own-packages.nix {{ inherit lib; }}) isOwnPackage;
      in
      builtins.filter
        (n:
          let d = x.${{n}}; in
          (builtins.tryEval d).success
          && (d ? drvPath)
          && !(d.meta.broken or false)
          && ((d.meta.platforms or [ ]) == [ ] || builtins.elem "{SYSTEM}" d.meta.platforms)
          && isOwnPackage d)
        (builtins.attrNames x)
    """
    out = subprocess.run(
        [
            "nix",
            "eval",
            "--impure",
            "--json",
            f".#legacyPackages.{SYSTEM}",
            "--apply",
            expr,
        ],
        capture_output=True,
        text=True,
        check=True,
        cwd=ROOT,
    )
    return json.loads(out.stdout)


def result_paths(count):
    return ["./result"] + [f"./result-{i}" for i in range(2, count + 1)]


def cleanup_results(count):
    # nix build leaves ./result, ./result-2, ... symlinks; drop any stale ones
    subprocess.run(["rm", "-rf"] + result_paths(count), check=False)


def push_and_clean(count):
    subprocess.run(["cachix", "push", "dataeraserc"] + result_paths(count), check=True)
    cleanup_results(count)
    subprocess.run(["nix", "store", "gc"], check=True)


def build_batch(attrs, failed):
    if not attrs:
        return
    count = len(attrs)
    print(f"=== batch ({count}): {' '.join(attrs)}")
    cleanup_results(count)
    p = subprocess.run(["nix", "build"] + [f".#{a}" for a in attrs])
    if p.returncode == 0:
        push_and_clean(count)
        return

    # One or more packages in the batch failed. Retry individually so a single
    # failure does not drop the successful packages of this batch.
    cleanup_results(count)
    for a in attrs:
        print(f"=== retrying individually: {a}")
        p = subprocess.run(["nix", "build", f".#{a}"])
        if p.returncode != 0:
            failed.append(a)
            cleanup_results(1)
            continue
        push_and_clean(1)


def apply_build_only(names):
    only = os.environ.get("BUILD_ONLY", "").strip()
    if not only:
        return names
    wanted = [token for token in re.split(r"[,\s]+", only) if token]
    selected = [name for name in names if name in wanted]
    missing = [name for name in wanted if name not in names]
    if missing:
        print(
            "warning: BUILD_ONLY entries are not own packages: " + ", ".join(missing),
            file=sys.stderr,
        )
    if not selected:
        print("no requested packages to build: " + ", ".join(wanted), file=sys.stderr)
        sys.exit(1)
    print("BUILD_ONLY -> " + ", ".join(selected))
    return selected


def main():
    batch_size = int(os.environ.get("BATCH_SIZE", str(DEFAULT_BATCH_SIZE)))
    if batch_size < 1:
        batch_size = DEFAULT_BATCH_SIZE
    names = apply_build_only(candidates())
    print(f"found {len(names)} own packages, batch size {batch_size}")
    failed = []
    for i in range(0, len(names), batch_size):
        build_batch(names[i : i + batch_size], failed)
    if failed:
        print(f"failed packages: {failed}", file=sys.stderr)
        sys.exit(1)
    print("done")


if __name__ == "__main__":
    main()
