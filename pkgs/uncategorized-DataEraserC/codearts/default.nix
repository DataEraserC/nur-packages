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
      or (throw "codearts: unsupported platform ${stdenv.hostPlatform.system}");
  # Where the sandbox runner finds the C++ runtime it is linked against.
  runnerRunpath = lib.makeLibraryPath [
    stdenv.cc.cc.lib
    stdenv.cc.cc.libgcc
  ];
in
stdenv.mkDerivation (finalAttrs: {
  pname = "codearts";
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
    autoPatchelf $out/libexec/codearts/bin
    python3 ${./sandbox-toolset.py} link $out/libexec/codearts/sandbox-toolset/*/linux_sandbox \
      ${stdenv.cc.bintools.dynamicLinker} ${runnerRunpath}
  '';

  postInstallCheck = ''
    python3 ${./sandbox-toolset.py} check $out/libexec/codearts/sandbox-toolset
  '';

  installPhase = ''
    runHook preInstall

    install -Dm755 agentkernel $out/libexec/codearts/bin/codearts
    install -Dm644 codearts $out/libexec/codearts/codearts
    chmod +x $out/libexec/codearts/codearts
    # The launcher overwrites KERNEL_DATA_DIR from $HOME, so an explicitly
    # chosen data directory never reached the kernel. Default it instead: a
    # caller that sets it (codearts-acp-proxy's per-chat directory) keeps its
    # value, everything else behaves exactly as before.
    substituteInPlace $out/libexec/codearts/codearts \
      --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}' \
      --replace-fail 'export KERNEL_DATA_DIR="$HOME/.codeartsdoer/cli-data"' \
      'export KERNEL_DATA_DIR="''${KERNEL_DATA_DIR:-$HOME/.codeartsdoer/cli-data}"'

    # The bash tool runs every command through a sandbox runner that the
    # kernel otherwise extracts on first start from its own payload: a
    # Node.js binary whose /lib64 interpreter cannot start on NixOS, so
    # each bash call came back empty. Ship a patched copy and point the
    # kernel at it with the variable its sandbox manager reads first.
    python3 ${./sandbox-toolset.py} extract agentkernel $out/libexec/codearts/sandbox-toolset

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
      --set-default TOOLSET_DLL_ROOT_PATH $out/libexec/codearts/sandbox-toolset \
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
      {
        agent = "zcode";
        model = "glm-5.4";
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
