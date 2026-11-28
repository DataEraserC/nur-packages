{
  lib,
  stdenv,
  dpkg,
  autoPatchelfHook,
  makeShellWrapper,
  mobileclaw,
}:
# The headless agent runtime extracted from the MobileClaw desktop deb.
#
# The Electron app is only a launcher: `resources/binaries/engine-node.js` is a
# self-contained OpenCode fork served over HTTP
# (`node engine-node.js serve --port N --print-logs`), driven by the desktop
# through a small set of MOBILECLAW_* environment variables. Everything the
# engine needs at boot is embedded in the bundle (the opencode-shaped baseline
# config included), except the two tree-sitter wasm files, which are resolved
# relative to the bundle directory and must sit next to it.
stdenv.mkDerivation (finalAttrs: {
  pname = "mobileclaw-engine";
  inherit (mobileclaw) version src;

  __structuredAttrs = true;
  strictDeps = true;

  nativeBuildInputs = [
    dpkg
    autoPatchelfHook
    makeShellWrapper
  ];

  # The bundled Node runtime needs libstdc++/libgcc; glibc comes implicitly.
  buildInputs = [ stdenv.cc.cc.lib ];

  autoPatchelfIgnoreMissingDeps = [ "libc.musl-*.so.*" ];

  unpackPhase = ''
    runHook preUnpack
    dpkg -x $src .
    runHook postUnpack
  '';

  installPhase = ''
    runHook preInstall

    mkdir -p $out/libexec/engine/bin $out/bin
    cp opt/MobileClaw/resources/binaries/engine-node.js \
      opt/MobileClaw/resources/binaries/tree-sitter-*.wasm \
      $out/libexec/engine/bin/
    # The bundle imports jsonc-parser (config parsing) and node-pty (terminal
    # tools) as ESM externals, resolved from node_modules next to the bundle.
    cp -r opt/MobileClaw/resources/binaries/node_modules $out/libexec/engine/bin/
    chmod -R u+w $out/libexec/engine

    # The engine is started through this node build, never through PATH:
    # the bundle assumes the resource layout next to it and the desktop app
    # also uses its own bundled interpreter.
    # Renamed from node-<target-triple>: the desktop app picks the file by that
    # suffix, the bridge always wants the same name. The ELF patching (runtime
    # id, libstdc++/libgcc) is left to autoPatchelfHook's fixup pass.
    cp opt/MobileClaw/resources/binaries/node-* $out/libexec/engine/bin/node
    chmod +x $out/libexec/engine/bin/node

    # Convenience wrapper for manual inspection: `mobileclaw-engine serve
    # --port 1234 --print-logs`. The ACP bridge builds its own environment and
    # execs the interpreter directly instead of going through this wrapper.
    makeShellWrapper $out/libexec/engine/bin/node $out/bin/mobileclaw-engine \
      --add-flags "$out/libexec/engine/bin/engine-node.js" \
      --set MOBILECLAW_NODE "$out/libexec/engine/bin/node"

    runHook postInstall
  '';

  passthru = {
    inherit (mobileclaw) version;
    engineDir = "${placeholder "out"}/libexec/engine/bin";
    aiProvenance = [
      {
        agent = "zcode";
        model = "glm-5.3-flash";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Headless agent engine extracted from the MobileClaw desktop client";
    homepage = "https://ecloud.10086.cn/portal/product/hotCase";
    license = lib.licenses.unfree;
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    maintainers = import ../maintainers.nix;
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
  };
})
