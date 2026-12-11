{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  gzip,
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

  # The CLI loads this runtime helper beside its own executable; without it
  # the code-mode tools are unavailable but ACP still starts.
  codeModeHost = fetchurl {
    url = source.codeModeHostUrl;
    hash = source.codeModeHostHash;
  };

  # The upstream artifact is a single static-pie executable, not an archive.
  dontUnpack = true;
  # Stripping a self-contained release binary risks dropping the payload.
  dontStrip = true;

  nativeBuildInputs = [
    autoPatchelfHook
    gzip
  ];

  installPhase = ''
    runHook preInstall

    install -d $out/bin $out/libexec/traecli
    gzip -dc $src > $out/libexec/traecli/traex
    gzip -dc $codeModeHost > $out/libexec/traecli/traex-code-mode-host
    chmod 0755 $out/libexec/traecli/traex $out/libexec/traecli/traex-code-mode-host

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
