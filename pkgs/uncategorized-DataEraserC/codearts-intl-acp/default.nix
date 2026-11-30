{
  python3,
  codearts-intl,
}:
(codearts-intl.overrideAttrs (old: {
  pname = "codearts-intl-acp";

  # The shared scripts (kept next to codearts-acp) rewrite the launcher's QP
  # command blacklist, disable the acp subcommand's hard auth exit, and keep
  # ACP session/close from deleting the session; the Bun SEA payload is
  # plaintext and position-indexed, so every edit must be equal-length and
  # fails loudly when its literal changes upstream.
  nativeBuildInputs = old.nativeBuildInputs ++ [ python3 ];

  postPatch = ''
    python3 ${../codearts-acp/strip-acp-blacklist.py} agentkernel
    python3 ${../codearts-acp/patch-acp-auth-gate.py} agentkernel
    python3 ${../codearts-acp/patch-close-preserve.py} agentkernel
  '';

  # The base install keeps the upstream binary name; the symlink gives the
  # variant its own command so it can coexist with codearts-intl on one host.
  postInstall = (old.postInstall or "") + ''
    ln -s codearts-intl $out/bin/codearts-intl-acp
  '';

  passthru = (old.passthru or { }) // {
    # The version and hashes live in ../codearts-intl/release.json, maintained
    # by that package's updater; this variant follows them and has none of
    # its own.
    updateScript = null;
  };

  meta = old.meta // {
    description = "Terminal coding agent CLI from Huawei Cloud CodeArts international channel with the acp subcommand enabled";
    mainProgram = "codearts-intl-acp";
  };
}))
