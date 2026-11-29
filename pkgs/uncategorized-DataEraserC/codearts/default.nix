{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  makeWrapper,
  bashInteractive,
  coreutils,
  git,
  jq,
  ripgrep,
  versionCheckHook,
  writableTmpDirAsHomeHook,
}:
let
  release = builtins.fromJSON (builtins.readFile ./release.json);
  source =
    release.${stdenv.hostPlatform.system}
      or (throw "codearts: unsupported platform ${stdenv.hostPlatform.system}");
in
stdenv.mkDerivation (finalAttrs: {
  pname = "codearts";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchurl {
    inherit (source) url hash;
  };

  sourceRoot = ".";

  # Bun-compiled single-file executables keep their payload outside ELF
  # sections; stripping removes it and turns them into the bare Bun CLI.
  dontStrip = true;

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  nativeInstallCheckInputs = [
    versionCheckHook
    writableTmpDirAsHomeHook
  ];
  doInstallCheck = true;
  versionCheckKeepEnvironment = "HOME";

  installPhase = ''
    runHook preInstall

    install -Dm755 agentkernel $out/libexec/codearts/bin/codearts
    install -Dm644 codearts $out/libexec/codearts/codearts
    chmod +x $out/libexec/codearts/codearts
    substituteInPlace $out/libexec/codearts/codearts \
      --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}'

    # The kernel's folder-trust gate hard-exits with "Folder not trusted"
    # (exit 1) when stdin is not a TTY, and the settings reader writes the
    # default store (empty trustedFolders) itself on first run — so a fresh
    # instance can never answer the prompt and every headless spawn dies on
    # first use (chat clients, CI). Seed the store ahead of the gate: trust
    # $HOME, which prefix-covers every project under it, while the gate
    # keeps prompting for paths outside it in the interactive TUI. The
    # vendor launcher is plain text (unlike the SEA payload the acp
    # variant patches), so a release changing the exec line fails the
    # build loudly here.
    substituteInPlace $out/libexec/codearts/codearts \
      --replace-fail 'exec "$SCRIPT_DIR/bin/codearts" "$@"' '
        settings="$HOME/.codeartsdoer/cli-data/settings.json"
        if [ ! -f "$settings" ]; then
          mkdir -p "''${settings%/*}"
          printf "{\"security\":{\"folderTrust\":{\"enabled\":true},\"trustedFolders\":[\"%s\"]}}\n" "$HOME" > "$settings"
          chmod 600 "$settings"
        elif command -v jq >/dev/null 2>&1 && ! jq -e --arg home "$HOME" \
            ".security.trustedFolders | index(\$home)" "$settings" >/dev/null 2>&1; then
          # A store predating the seed (or hand-managed): add $HOME without
          # touching the folders already trusted or the enabled switch.
          # Best effort — on jq trouble the kernel runs with the original.
          if jq --arg home "$HOME" \
              ".security.trustedFolders = ((.security.trustedFolders // []) + [\$home] | unique)" \
              "$settings" > "$settings.tmp" 2>/dev/null; then
            mv "$settings.tmp" "$settings"
          else
            rm -f "$settings.tmp"
          fi
        fi
        exec "$SCRIPT_DIR/bin/codearts" "$@"'

    makeWrapper $out/libexec/codearts/codearts $out/bin/codearts \
      --prefix PATH : "${
        lib.makeBinPath [
          bashInteractive
          coreutils
          git
          jq
          ripgrep
        ]
      }"

    runHook postInstall
  '';

  passthru = {
    updateScript = [ (toString ./update.sh) ];
    aiProvenance = [
      {
        agent = "dsh";
        model = "deepseek-v4-flash";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Terminal coding agent CLI from Huawei Cloud CodeArts";
    homepage = "https://support.huaweicloud.com/codeartsagent/index.html";
    license = lib.licenses.unfree;
    mainProgram = "codearts";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
