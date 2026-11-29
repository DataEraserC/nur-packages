{
  lib,
  python3,
  codearts,
}:
(codearts.overrideAttrs (old: {
  pname = "codearts-acp";

  # The launcher's QP blacklist disables the `acp` subcommand; the Bun SEA
  # payload is plaintext and position-indexed, so the edit must be
  # equal-length: flip the trailing "acp" entry to "acq". A count of zero
  # or two means upstream changed the launcher, so fail loudly instead of
  # shipping a silently different binary.
  nativeBuildInputs = old.nativeBuildInputs ++ [ python3 ];

  postPatch = ''
    python3 - <<'PY'
    import sys

    old = b'["web","providers","provider","model","github","pr","extensions","plugin","db","acp"]'
    new = b'["web","providers","provider","model","github","pr","extensions","plugin","db","acq"]'
    data = open("agentkernel", "rb").read()
    count = data.count(old)
    if count != 1:
        sys.exit("expected exactly one QP command blacklist literal, found %d" % count)
    open("agentkernel", "wb").write(data.replace(old, new))
    PY
  '';

  # The base install keeps the upstream binary name; the symlink gives the
  # variant its own command so it can coexist with codearts on one host.
  postInstall = (old.postInstall or "") + ''
    ln -s codearts $out/bin/codearts-acp
  '';

  passthru = (old.passthru or { }) // {
    # The version and hashes live in ../codearts/release.json, maintained by
    # that package's updater; this variant follows them and has none of its
    # own.
    updateScript = null;
  };

  meta = old.meta // {
    description = "Terminal coding agent CLI from Huawei Cloud CodeArts with the acp subcommand enabled";
    mainProgram = "codearts-acp";
  };
}))
