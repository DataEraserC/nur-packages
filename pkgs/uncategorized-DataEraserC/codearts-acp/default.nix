{
  lib,
  python3,
  codearts,
}:
(codearts.overrideAttrs (old: {
  pname = "codearts-acp";

  # strip-acp-blacklist.py rewrites the launcher's QP command blacklist (the
  # Bun SEA payload is plaintext and position-indexed, so the edit must be
  # equal-length) and fails loudly when the literal changes upstream.
  nativeBuildInputs = old.nativeBuildInputs ++ [ python3 ];

  postPatch = ''
    python3 ${./strip-acp-blacklist.py} agentkernel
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
