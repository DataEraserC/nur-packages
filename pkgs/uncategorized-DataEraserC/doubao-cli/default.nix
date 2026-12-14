{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  versionCheckHook,
  writableTmpDirAsHomeHook,
  bash,
  python3,
  gnutls,
  libgcrypt,
  glib,
  nss,
  nspr,
  zlib,
}:
let
  release = builtins.fromJSON (builtins.readFile ./release.json);
  source =
    release.${stdenv.hostPlatform.system}
      or (throw "doubao-cli: unsupported platform ${stdenv.hostPlatform.system}");
in
stdenv.mkDerivation (finalAttrs: {
  pname = "doubao-cli";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchurl {
    inherit (source) url hash;
  };

  noDumpEnvVars = true;

  dontStrip = true;

  nativeBuildInputs = [
    autoPatchelfHook
    python3
  ];

  buildInputs = [
    bash
    glib
    gnutls
    libgcrypt
    nspr
    nss
    zlib
    stdenv.cc.cc.lib
  ];

  installPhase = ''
    runHook preInstall

    mkdir -p $out/libexec/doubao-cli
    cp -a . $out/libexec/doubao-cli/
    chmod -R u+w $out/libexec/doubao-cli

    mkdir -p $out/bin
    ln -s ../libexec/doubao-cli/doubao $out/bin/doubao

    install -Dm644 clipboard-native-licenses.txt \
      $out/share/doc/doubao-cli/clipboard-native-licenses.txt 2>/dev/null || true

    runHook postInstall
  '';

  postFixup = ''
    python3 ${./patch-shell.py} "${bash}/bin/bash" \
      "$out/libexec/doubao-cli/libagent_infra.so" \
      "$out/libexec/doubao-cli/file_utils_host"
  '';

  nativeInstallCheckInputs = [
    versionCheckHook
    writableTmpDirAsHomeHook
  ];
  doInstallCheck = true;
  versionCheckProgramArg = "--version";
  versionCheckKeepEnvironment = "HOME";

  postInstallCheck = ''
    test -x $out/bin/doubao
    test -f $out/libexec/doubao-cli/manifest.json
    test -f $out/libexec/doubao-cli/doubao
  '';

  passthru = {
    updateScript = [ (toString ./update.sh) ];
    aiProvenance = [
      {
        agent = "codearts";
        model = "speed";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Doubao CLI, ByteDance's terminal agent for the Doubao assistant";
    homepage = "https://www.doubao.com/work/docs/zh-cn/doubao-cli";
    license = lib.licenses.unfree;
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    mainProgram = "doubao";
    platforms = [ "x86_64-linux" ];
    maintainers = import ../maintainers.nix;
  };
})
