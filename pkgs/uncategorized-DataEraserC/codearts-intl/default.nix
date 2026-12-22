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
  python3,
  ripgrep,
  versionCheckHook,
  writableTmpDirAsHomeHook,
}:
let
  release = builtins.fromJSON (builtins.readFile ./release.json);
  source =
    release.${stdenv.hostPlatform.system}
      or (throw "codearts-intl: unsupported platform ${stdenv.hostPlatform.system}");
  # Where the sandbox runner finds the C++ runtime it is linked against.
  runnerRunpath = lib.makeLibraryPath [
    stdenv.cc.cc.lib
    stdenv.cc.cc.libgcc
  ];
in
stdenv.mkDerivation (finalAttrs: {
  pname = "codearts-intl";
  # release.json keeps the full release id (four components since 26.12.7.7)
  # for update detection, but the kernel's own Vw() normalizer reports only
  # the first three components on --version, so versionCheckHook has to
  # compare against that three-part form.
  version = lib.concatStringsSep "." (lib.take 3 (lib.splitString "." release.version));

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
    python3
  ];

  nativeInstallCheckInputs = [
    versionCheckHook
    writableTmpDirAsHomeHook
  ];
  doInstallCheck = true;
  versionCheckKeepEnvironment = "HOME";

  # Only the kernel goes through autoPatchelf: it moves what it patches, and
  # the sandbox runner has to keep its layout (see sandbox-toolset.py). bwrap
  # is static.
  dontAutoPatchelf = true;

  postFixup = ''
    autoPatchelf $out/libexec/codearts-intl/bin
    python3 ${../codearts/sandbox-toolset.py} link $out/libexec/codearts-intl/sandbox-toolset/*/linux_sandbox \
      ${stdenv.cc.bintools.dynamicLinker} ${runnerRunpath}
  '';

  postInstallCheck = ''
    python3 ${../codearts/sandbox-toolset.py} check $out/libexec/codearts-intl/sandbox-toolset
  '';

  installPhase = ''
    runHook preInstall

    install -Dm755 agentkernel $out/libexec/codearts-intl/bin/codearts
    install -Dm644 codearts $out/libexec/codearts-intl/codearts
    chmod +x $out/libexec/codearts-intl/codearts
    # Same KERNEL_DATA_DIR fix as the CN package: honour an explicitly chosen
    # data directory instead of always deriving it from $HOME.
    substituteInPlace $out/libexec/codearts-intl/codearts \
      --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}' \
      --replace-fail 'export KERNEL_DATA_DIR="$HOME/.codeartsdoer/cli-data"' \
      'export KERNEL_DATA_DIR="''${KERNEL_DATA_DIR:-$HOME/.codeartsdoer/cli-data}"'

    # Same sandbox runner as the CN package (shared script): the bash tool
    # runs every command through a runner the kernel otherwise extracts on
    # first start from its own payload, a Node.js binary whose /lib64
    # interpreter cannot start on NixOS.
    python3 ${../codearts/sandbox-toolset.py} extract agentkernel $out/libexec/codearts-intl/sandbox-toolset

    # Same request-driven trust command as the CN package (shared script):
    # the launcher stays upstream-plain, and trust is written only when a
    # client explicitly runs codearts-intl-trust in the project directory
    # (WebMux's declared `pretrust` argv). Inside a per-account sandbox
    # $HOME is the instance's own bind-mounted state.
    install -Dm755 ${../codearts/folder-trust.sh} $out/libexec/codearts-intl/folder-trust
    substituteInPlace $out/libexec/codearts-intl/folder-trust \
      --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}'
    makeWrapper $out/libexec/codearts-intl/folder-trust $out/bin/codearts-intl-trust \
      --prefix PATH : "${
        lib.makeBinPath [
          coreutils
          jq
        ]
      }"

    makeWrapper $out/libexec/codearts-intl/codearts $out/bin/codearts-intl \
      --set-default TOOLSET_DLL_ROOT_PATH $out/libexec/codearts-intl/sandbox-toolset \
      --prefix PATH : "${
        lib.makeBinPath [
          bashInteractive
          coreutils
          git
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
      {
        agent = "zcode";
        model = "glm-5.4";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Terminal coding agent CLI from Huawei Cloud CodeArts (international edition)";
    homepage = "https://support.huaweicloud.com/intl/en-us/codeartsagent/index.html";
    license = lib.licenses.unfree;
    mainProgram = "codearts-intl";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
