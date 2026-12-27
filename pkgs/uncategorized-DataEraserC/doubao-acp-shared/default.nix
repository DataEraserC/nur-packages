{
  lib,
  coreutils,
  util-linux,
  doubao-cli,
}:
doubao-cli.overrideAttrs (old: {
  pname = "doubao-acp-shared";

  # Derived from doubao-cli, so prePatch/postPatch and other phases remain
  # available on top of the base package. This package adds a second
  # executable instead of shipping a separate wrapper derivation.
  postInstall = (old.postInstall or "") + ''
    substitute ${./doubao-acp-shared.sh} $out/bin/doubao-acp-shared \
      --replace-fail '@doubao@' "$out/bin/doubao" \
      --replace-fail '@setsid@' "${lib.getExe' util-linux "setsid"}" \
      --replace-fail '@mkdir@' "${lib.getExe' coreutils "mkdir"}"
    chmod +x $out/bin/doubao-acp-shared
  '';

  postInstallCheck = (old.postInstallCheck or "") + ''
    test -x $out/bin/doubao-acp-shared
  '';

  passthru = (old.passthru or { }) // {
    # Version, source and hashes come from ../doubao-cli/release.json and its
    # updater; this variant inherits them and has no update script of its own.
    updateScript = null;
  };

  meta = old.meta // {
    description = "Doubao CLI with a doubao-acp-shared launcher that detaches the shared ACP service";
    mainProgram = "doubao-acp-shared";
  };
})
