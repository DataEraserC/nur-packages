{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  makeWrapper,
  openssl,
  git,
  openssh,
  curl,
  cacert,
}:
let
  release = lib.importJSON ./release.json;

  source =
    release.${stdenv.hostPlatform.system}
      or (throw "codeg-server: unsupported system ${stdenv.hostPlatform.system}");

  # The archive is a release bundle: four binaries plus the Next.js static
  # export the server serves. `codeg-mcp` must sit next to `codeg-server`
  # because the server locates it by exe-sibling lookup.
  binaries = [
    "codeg-server"
    "codeg-mcp"
    "codeg-cli"
    "codeg-computer-helper"
  ];
in
stdenv.mkDerivation (finalAttrs: {
  pname = "codeg-server";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchurl {
    inherit (source) url hash;
    name = source.file;
  };

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  # libssl/libcrypto are the only non-base shared libraries the bundle links;
  # libgcc_s/libm come from the compiler runtime.
  buildInputs = [
    openssl
    stdenv.cc.cc.lib
  ];

  sourceRoot = ".";

  installPhase = ''
    runHook preInstall

    cd codeg-server-linux-*
    mkdir -p $out/libexec/codeg $out/bin $out/share
    for binary in ${lib.escapeShellArgs binaries}; do
      install -Dm755 "$binary" "$out/libexec/codeg/$binary"
      ln -s "../libexec/codeg/$binary" "$out/bin/$binary"
    done

    cp -a web $out/share/codeg-web

    runHook postInstall
  '';

  # The server resolves its static export from CODEG_STATIC_DIR and shells
  # out to git, ssh and curl for repositories, uploads and the SRN catalog;
  # agents are added by the module, which prepends the login user's profile.
  postFixup = ''
    for binary in codeg-server codeg-cli; do
      wrapProgram "$out/bin/$binary" \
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
    description = "Collaborative multi-agent coding workspace, headless server";
    homepage = "https://github.com/spacering-net/codeg";
    license = lib.licenses.asl20;
    mainProgram = "codeg-server";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    maintainers = import ../maintainers.nix;
  };
})
