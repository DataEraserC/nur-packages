# codeg-server-nightly — TEMPORARY, implemented this way only for now.
#
# Backend is built from spacering-net/codeg main HEAD; the Next.js `web/` static
# is reused from the latest released codeg-server bundle because SWC cannot build
# in the Nix build sandbox (ERR_SWC_NATIVE_CACHE). Frontend (web) and backend
# versions may therefore differ. Switch back to the released package once it
# includes the ACP `initialize` clientInfo fix (upstream PR #1496).
{
  lib,
  stdenv,
  fetchurl,
  fetchFromGitHub,
  rustPlatform,
  pkg-config,
  openssl,
  sqlite,
  zstd,
  makeWrapper,
  autoPatchelfHook,
  git,
  openssh,
  curl,
  cacert,
}:
let
  release = builtins.fromJSON (builtins.readFile ../codeg-server/release.json);
  releaseSource =
    release.${stdenv.hostPlatform.system}
      or (throw "codeg-server-nightly: unsupported system ${stdenv.hostPlatform.system}");
  webBundle = fetchurl {
    inherit (releaseSource) url hash;
    name = releaseSource.file;
  };

  version = "unstable-2026-12-15";
  rev = "513091d1d90f49dcec4ca54681b5ffc80d13be04";
  src = fetchFromGitHub {
    owner = "spacering-net";
    repo = "codeg";
    inherit rev;
    hash = "sha256-uFV50JruS4Crc9+lIvM1LLtC05BUK3hZTydNtqHKfa4=";
  };

  backend = rustPlatform.buildRustPackage {
    pname = "codeg-server-nightly";
    inherit version src;
    __structuredAttrs = true;
    strictDeps = true;
    sourceRoot = "source/src-tauri";
    cargoHash = "sha256-e79wW1NnMjs/r48JAXxjpCp7gFJvZgUHGNRV3YmxQnM=";
    doCheck = false;
    buildNoDefaultFeatures = true;
    buildFeatures = [ "server-bin" ];
    nativeBuildInputs = [
      pkg-config
      makeWrapper
      autoPatchelfHook
    ];
    buildInputs = [
      openssl
      sqlite
      zstd
      stdenv.cc.cc.lib
    ];
    postBuild = ''
      cargo build --release --no-default-features --features server-bin --bin codeg-server
      cargo build --release -p codeg-mcp -p codeg-cli -p codeg-computer-helper
    '';
    installPhase = ''
      runHook preInstall
      mkdir -p $out/bin
      for b in codeg-server codeg-mcp codeg-cli codeg-computer-helper; do
        bin=$(find "$NIX_BUILD_TOP" -type f -path "*/release/$b" -print -quit)
        if [ -z "$bin" ]; then echo "codeg-server-nightly: missing $b" >&2; exit 1; fi
        install -Dm755 "$bin" "$out/bin/$b"
      done
      runHook postInstall
    '';
  };
in
stdenv.mkDerivation {
  pname = "codeg-server-nightly";
  inherit version;
  __structuredAttrs = true;
  strictDeps = true;
  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];
  buildInputs = [
    openssl
    sqlite
    stdenv.cc.cc.lib
    zstd
  ];
  dontUnpack = true;
  installPhase = ''
    runHook preInstall
    mkdir -p $out/libexec/codeg $out/bin $out/share
    mkdir -p web-unpack
    tar -xzf ${webBundle} -C web-unpack
    cp -a web-unpack/codeg-server-linux-*/web $out/share/codeg-web
    for b in codeg-server codeg-mcp codeg-cli codeg-computer-helper; do
      install -Dm755 "${backend}/bin/$b" "$out/libexec/codeg/$b"
      ln -s "../libexec/codeg/$b" "$out/bin/$b"
    done
    runHook postInstall
  '';
  postFixup = ''
    for b in codeg-server codeg-cli; do
      wrapProgram "$out/bin/$b" \
        --set CODEG_STATIC_DIR "$out/share/codeg-web" \
        --prefix PATH : "${
          lib.makeBinPath [
            git
            openssh
            curl
          ]
        }" \
        --set SSL_CERT_FILE "${cacert}/etc/ssl/certs/ca-bundle.crt"
    done
  '';
  passthru.updateScript = [ (toString ./update.sh) ];
  meta = {
    description = "Temporary codeg headless server built from main HEAD with the web static reused from the latest release (versions may differ)";
    homepage = "https://github.com/spacering-net/codeg";
    license = lib.licenses.asl20;
    mainProgram = "codeg-server";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
}
