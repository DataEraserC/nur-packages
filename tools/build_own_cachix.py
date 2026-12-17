#!/usr/bin/env nix-shell
#!nix-shell -i python3 -p python3
import json
import os
import re
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SYSTEM = "x86_64-linux"
DEFAULT_BATCH_SIZE = 20
RESULTS_FILE = os.environ.get("BUILD_RESULTS_FILE") or os.path.join(
    ROOT, "build-results.json"
)
LOG_DIR = os.environ.get("BUILD_LOG_DIR") or os.path.join(ROOT, "build-logs")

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


def log_path_for(name):
    # One readable file per package, matching the auto-update artifact naming.
    return os.path.join(LOG_DIR, re.sub(r"[./]", "__", name) + ".log")


def write_results(results):
    parent = os.path.dirname(RESULTS_FILE)
    if parent:
        os.makedirs(parent, exist_ok=True)
    with open(RESULTS_FILE, "w", encoding="utf-8") as f:
        json.dump(results, f, indent=2)
        f.write("\n")


def record(results, name, status):
    results.append({"attrPath": name, "status": status})
    write_results(results)


def run_logged(cmd, log):
    proc = subprocess.Popen(
        cmd,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        bufsize=1,
    )
    assert proc.stdout is not None
    output = []
    for line in proc.stdout:
        sys.stdout.write(line)
        sys.stdout.flush()
        log.write(line)
        output.append(line)
    return proc.wait(), "".join(output)


def append_full_build_logs(output, log):
    # The runner config caps `nix build` failure output at log-lines; fetch
    # the complete builder log for every failed derivation so the uploaded
    # per-package log is self-contained.
    for drv in dict.fromkeys(re.findall(r"Cannot build '([^']+\.drv)'", output)):
        p = subprocess.run(
            ["nix", "log", drv],
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        if p.stdout:
            log.write(f"\n=== full build log: {drv} ===\n")
            log.write(p.stdout)


def attempt(attrs, log_path):
    count = len(attrs)
    cleanup_results(count)
    os.makedirs(LOG_DIR, exist_ok=True)
    with open(log_path, "w", encoding="utf-8") as log:
        rc, output = run_logged(["nix", "build"] + [f".#{a}" for a in attrs], log)
        if rc != 0:
            append_full_build_logs(output, log)
            log.flush()
            return False
        rc, _ = run_logged(["cachix", "push", "dataeraserc"] + result_paths(count), log)
        cleanup_results(count)
        if rc != 0:
            return False
        rc, _ = run_logged(["nix", "store", "gc"], log)
        return rc == 0


def build_batch(attrs, results):
    if not attrs:
        return
    count = len(attrs)
    print(f"=== batch ({count}): {' '.join(attrs)}")
    fd, batch_log = tempfile.mkstemp(prefix="build-batch-", suffix=".log")
    os.close(fd)
    if attempt(attrs, batch_log):
        for a in attrs:
            try:
                os.remove(log_path_for(a))
            except FileNotFoundError:
                pass
            record(results, a, "success")
        try:
            os.remove(batch_log)
        except FileNotFoundError:
            pass
        return

    # One or more packages in the batch failed. Retry individually so a single
    # failure does not drop the successful packages of this batch and each
    # package gets its own log and result.
    try:
        os.remove(batch_log)
    except FileNotFoundError:
        pass
    cleanup_results(count)
    for a in attrs:
        print(f"=== retrying individually: {a}")
        path = log_path_for(a)
        if attempt([a], path):
            try:
                os.remove(path)
            except FileNotFoundError:
                pass
            record(results, a, "success")
        else:
            cleanup_results(1)
            record(results, a, "failed")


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
    os.makedirs(LOG_DIR, exist_ok=True)
    results = []
    write_results(results)
    names = apply_build_only(candidates())
    print(f"found {len(names)} own packages, batch size {batch_size}")
    for i in range(0, len(names), batch_size):
        build_batch(names[i : i + batch_size], results)
    failed = [r["attrPath"] for r in results if r["status"] == "failed"]
    if failed:
        print(f"failed packages: {failed}", file=sys.stderr)
        sys.exit(1)
    print("done")


if __name__ == "__main__":
    main()
