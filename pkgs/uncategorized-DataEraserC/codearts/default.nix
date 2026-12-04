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

    # The kernel's folder-trust gate hard-exits without a TTY on an
    # untrusted cwd. The launcher stays upstream-plain: trust is written
    # only on an explicit client request, through this separate idempotent
    # command run in the project directory (WebMux's declared `pretrust`
    # argv). Inside a per-account sandbox $HOME is the instance's own
    # bind-mounted state, so no host-side writer is involved.
    install -Dm755 ${./folder-trust.sh} $out/libexec/codearts/folder-trust
    substituteInPlace $out/libexec/codearts/folder-trust \
      --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}'
    makeWrapper $out/libexec/codearts/folder-trust $out/bin/codearts-trust \
      --prefix PATH : "${
        lib.makeBinPath [
          coreutils
          jq
        ]
      }"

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
