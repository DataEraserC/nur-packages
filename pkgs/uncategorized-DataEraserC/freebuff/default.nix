{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  versionCheckHook,
}:
let
  release = lib.importJSON ./release.json;
  source =
    release.${stdenv.hostPlatform.system}
      or (throw "freebuff: unsupported system ${stdenv.hostPlatform.system}");
in
stdenv.mkDerivation (finalAttrs: {
  pname = "freebuff";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchurl {
    inherit (source) url hash;
    name = "freebuff-${finalAttrs.version}-${stdenv.hostPlatform.system}.tar.gz";
  };

  nativeBuildInputs = [
    autoPatchelfHook
    versionCheckHook
  ];

  buildInputs = [ stdenv.cc.cc.lib ];

  sourceRoot = ".";
  dontStrip = true;
  doInstallCheck = true;
  versionCheckProgramArg = "--version";

  installPhase = ''
    runHook preInstall

    install -Dm755 freebuff $out/libexec/freebuff/freebuff
    install -Dm644 tree-sitter.wasm $out/libexec/freebuff/tree-sitter.wasm
    mkdir -p $out/bin
    ln -s ../libexec/freebuff/freebuff $out/bin/freebuff

    runHook postInstall
  '';

  passthru.updateScript = [ (toString ./update.sh) ];

  meta = {
    description = "Terminal AI coding agent with remote sessions and cloud workspaces";
    homepage = "https://freebuff.com/code";
    license = lib.licenses.unfree;
    mainProgram = "freebuff";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    maintainers = import ../maintainers.nix;
  };
})
