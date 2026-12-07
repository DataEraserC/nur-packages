{
  lib,
  stdenv,
  buildVscode,
  fetchurl,
  bash,
  patchelf,
  writableTmpDirAsHomeHook,
  versionCheckHook,
}:
let
  version = "26.11.400";
  commit = "6a3edb4";
  baseUrl = "https://codearts-agent-obs-cdn.huaweicloud.com/codearts/ai/latest";
  src =
    if stdenv.hostPlatform.isAarch64 then
      fetchurl {
        url = "${baseUrl}/codearts-agent-linux-arm64-${version}-${commit}.deb";
        hash = "sha256-lsng8V4VYMP1RPwubocGR06/BPeLPQ4vMn3RmgBkKkc=";
      }
    else
      fetchurl {
        url = "${baseUrl}/codearts-agent-linux-x64-${version}-${commit}.deb";
        hash = "sha256-+h0UtLWUnk3jqbtth3h+0gRinhfcn7Q1QRwysFdfKIs=";
      };
in
(buildVscode {
  pname = "codearts-agent";
  inherit version src;

  executableName = "codearts-agent";
  longName = "CodeArts Agent";
  shortName = "codearts-agent";
  iconName = "codearts-agent";
  libraryName = "codearts-agent";
  vscodeVersion = "1.109.5";

  commandLineArgs = "";
  sourceRoot = ".";

  updateScript = ./update.sh;

  tests = { };

  meta = {
    description = "AI coding IDE from Huawei Cloud CodeArts";
    homepage = "https://codearts.huaweicloud.com/";
    license = lib.licenses.unfree;
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    maintainers = import ../maintainers.nix;
    mainProgram = "codearts-agent";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
  };
}).overrideAttrs
  (old: {
    unpackPhase = ''
      runHook preUnpack

      ar x $src
      mkdir unpacked-root
      tar xf data.tar.xz -C unpacked-root
      mv unpacked-root/usr/share/codearts-agent unpacked-root/app
      rm -rf unpacked-root/usr
      cd unpacked-root/app

      runHook postUnpack
    '';

    dontStrip = true;

    buildInputs = (old.buildInputs or [ ]) ++ [ bash ];
    nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [ patchelf ];

    # The bundled kernel is a 200 MB Bun SEA single-file binary. Giving it
    # buildVscode's ~700 character Electron RUNPATH makes patchelf relocate the
    # ELF and corrupt its version tables, so the loader dies in
    # _dl_check_map_versions (SIGSEGV) before Bun starts. It only needs libc,
    # which the loader finds next to the interpreter, so keep it out of
    # autoPatchelf (a postFixupHooks entry that runs after postFixup) and patch
    # the interpreter alone.
    dontAutoPatchelf = true;

    postFixup = (old.postFixup or "") + ''
      kernel=$out/lib/codearts-agent/resources/app/extensions/huaweicloud.codearts-snap/agentkernelServer-linux-x64
      mv "$kernel" "$TMPDIR/agentkernelServer-linux-x64"
      autoPatchelf $out
      install -Dm755 "$TMPDIR/agentkernelServer-linux-x64" "$kernel"
      patchelf --set-interpreter ${stdenv.cc.bintools.dynamicLinker} "$kernel"
    '';

    nativeInstallCheckInputs = [
      writableTmpDirAsHomeHook
      versionCheckHook
    ];
    doInstallCheck = true;
    versionCheckKeepEnvironment = "HOME PATH";

    autoPatchelfIgnoreMissingDeps = (old.autoPatchelfIgnoreMissingDeps or [ ]) ++ [
      "libc.musl-*.so.*"
    ];

    passthru = (old.passthru or { }) // {
      aiProvenance = [
        {
          agent = "zcode";
          model = "glm-5.3-flash";
          involvement = "authored";
        }
      ];
    };
  })
