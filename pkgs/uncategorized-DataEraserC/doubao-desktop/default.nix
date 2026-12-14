{
  lib,
  stdenv,
  replaceVars,
  makeWrapper,
  copyDesktopItems,
  makeDesktopItem,
  bash,
  wineWow64Packages,
  coreutils,
  findutils,
  xrdb,
}:
stdenv.mkDerivation (finalAttrs: {
  pname = "doubao-desktop";
  version = "0.1.0";

  __structuredAttrs = true;
  strictDeps = true;

  dontUnpack = true;

  nativeBuildInputs = [
    makeWrapper
    copyDesktopItems
  ];

  buildInputs = [ bash ];

  installPhase = ''
    runHook preInstall

    install -Dm755 ${replaceVars ./doubao-desktop.sh { inherit bash; }} \
      $out/libexec/doubao-desktop/launcher

    makeWrapper $out/libexec/doubao-desktop/launcher $out/bin/doubao-desktop \
      --prefix PATH : "${
        lib.makeBinPath [
          wineWow64Packages.full
          coreutils
          findutils
          xrdb
        ]
      }"

    runHook postInstall
  '';

  desktopItems = [
    (makeDesktopItem {
      name = "doubao-desktop";
      desktopName = "Doubao";
      comment = "Doubao desktop client (Windows build under Wine)";
      exec = "doubao-desktop %F";
      categories = [ "Network" ];
      startupWMClass = "doubao.exe";
    })
  ];

  passthru = {
    aiProvenance = [
      {
        agent = "codearts";
        model = "speed";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Wine launcher that runs the official Doubao desktop app for Windows from a user-provided installer";
    homepage = "https://github.com/DataEraserC/nur-packages";
    license = lib.licenses.mit;
    mainProgram = "doubao-desktop";
    platforms = [ "x86_64-linux" ];
    maintainers = import ../maintainers.nix;
  };
})
