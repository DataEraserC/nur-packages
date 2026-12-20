{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
}:
let
  release = builtins.fromJSON (builtins.readFile ./release.json);
  source =
    release.${stdenv.hostPlatform.system}
      or (throw "traecli: unsupported platform ${stdenv.hostPlatform.system}");
in
stdenv.mkDerivation {
  pname = "traecli";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchurl {
    inherit (source) url hash;
  };

  # The upstream artifact is a tar.gz with a flat root.
  dontUnpack = true;
  # Stripping a self-contained release binary risks dropping the payload.
  dontStrip = true;

  nativeBuildInputs = [
    autoPatchelfHook
  ];

  # The bundled musl loader and its BDMS host must stay byte-identical to their
  # upstream archive; only the glibc code-mode host is patched for NixOS.
  dontAutoPatchelf = true;

  postFixup = ''
    autoPatchelf $out/libexec/traecli/traex-code-mode-host
  '';

  installPhase = ''
    runHook preInstall

    install -d $out/bin $out/libexec/traecli
    tar -xzf $src -C $out/libexec/traecli
    chmod 0755 $out/libexec/traecli/traex $out/libexec/traecli/traex-code-mode-host \
      $out/libexec/traecli/bdms/traex-bdms-host $out/libexec/traecli/bdms/ld-musl.so.1 \
      $out/libexec/traecli/dependencies/bwrap $out/libexec/traecli/dependencies/rg

    # The binary reads this policy beside the executable; auto_update must be
    # false because the store is read-only and `traecli update` would fail.
    printf '{"channel":"public","release_channel":"stable","auto_update":false}\n' \
      > $out/libexec/traecli/trae-installation.json

    for name in traex traecli trae-cli trae-agent; do
      ln -s ../libexec/traecli/traex $out/bin/$name
    done

    runHook postInstall
  '';

  passthru = {
    updateScript = [ (toString ./update.sh) ];
    aiProvenance = [
      {
        agent = "codebuddy-code";
        model = "deepseek-v4.1-flash";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "TRAE CLI 2.0, ByteDance's terminal coding agent with an ACP server";
    homepage = "https://docs.trae.cn/cli";
    license = lib.licenses.unfree;
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    mainProgram = "traecli";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
}
