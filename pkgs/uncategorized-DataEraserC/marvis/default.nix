{
  lib,
  stdenv,
  fetchurl,
  dpkg,
  autoPatchelfHook,
  makeShellWrapper,
  wrapGAppsHook3,
  alsa-lib,
  at-spi2-core,
  bzip2,
  cairo,
  cups,
  dbus,
  expat,
  fontconfig,
  gcc-unwrapped,
  gdk-pixbuf,
  glib,
  gtk3,
  libdrm,
  libffi,
  libgbm,
  libglvnd,
  libnotify,
  libpulseaudio,
  libsecret,
  libx11,
  libxcb,
  libxcomposite,
  libxdamage,
  libxext,
  libxfixes,
  libxkbcommon,
  libxrandr,
  libxscrnsaver,
  libxt,
  libxtst,
  mesa,
  ncurses,
  nspr,
  nss,
  openssl,
  pango,
  readline,
  sqlite,
  systemd,
  util-linux,
  xdg-utils,
  xdotool,
  xz,
  zlib,
  tesseract,
}:
let
  release = lib.importJSON ./release.json;

  source =
    release.${stdenv.hostPlatform.system}
      or (throw "marvis: unsupported system ${stdenv.hostPlatform.system}");

  libraries = [
    alsa-lib
    at-spi2-core
    bzip2
    cairo
    cups
    dbus
    expat
    fontconfig
    gcc-unwrapped.lib
    gdk-pixbuf
    glib
    gtk3
    libdrm
    libffi
    libgbm
    libglvnd
    libnotify
    libpulseaudio
    libsecret
    libx11
    libxcb
    libxcomposite
    libxdamage
    libxext
    libxfixes
    libxkbcommon
    libxrandr
    libxscrnsaver
    libxt
    libxtst
    mesa
    ncurses
    nspr
    nss
    openssl
    pango
    readline
    sqlite
    systemd
    util-linux
    xz
    zlib
  ];

  # The client shells out for system actions (window/input control, OCR and
  # opening files) instead of linking those tools, so they must be on PATH.
  runtimeTools = [
    xdotool
    tesseract
    xdg-utils
  ];
in
stdenv.mkDerivation (finalAttrs: {
  pname = "marvis";
  inherit (release) version;

  __structuredAttrs = true;
  strictDeps = true;

  # marvis.qq.com publishes only Windows/macOS/mobile builds. The Linux client
  # ships exclusively through the Kylin/UOS/deepin stores; the UOS apt pool
  # serves the same deb from a stable object path. Its CDN rejects requests
  # without the store User-Agent, so pass one explicitly.
  src = fetchurl {
    inherit (source) url hash;
    name = source.file;
    curlOptsList = [
      "--user-agent"
      "deepin-app-store"
      "--referer"
      "https://appstore.uniontech.com/"
    ];
  };

  nativeBuildInputs = [
    dpkg
    autoPatchelfHook
    makeShellWrapper
    wrapGAppsHook3
  ];

  buildInputs = libraries;

  unpackPhase = ''
    runHook preUnpack
    dpkg -x $src .
    runHook postUnpack
  '';

  # The resources tree carries a PyInstaller/Python 3.11 runtime (with
  # OpenVINO, lancedb, PyMuPDF and pyarrow) and a Rust doc-preview library.
  # Stripping the former turns it into a broken interpreter, so it is off for
  # the whole tree.
  dontStrip = true;

  installPhase = ''
    runHook preInstall

    mkdir -p $out/opt/apps $out/bin $out/share
    cp -a opt/apps/com.tencent.marvis $out/opt/apps/

    chmod +x \
      $out/opt/apps/com.tencent.marvis/files/marvis \
      $out/opt/apps/com.tencent.marvis/files/run.sh \
      $out/opt/apps/com.tencent.marvis/files/chrome-sandbox \
      $out/opt/apps/com.tencent.marvis/files/chrome_crashpad_handler

    # The theme directory must exist first: with a missing destination cp
    # treats `$out/share/icons/` as the copy target itself and the icons land
    # outside any theme, where GTK cannot resolve `com.tencent.marvis`.
    install -d $out/share/icons/hicolor
    cp -a opt/apps/com.tencent.marvis/entries/icons/hicolor/. $out/share/icons/hicolor/
    install -Dm644 opt/apps/com.tencent.marvis/entries/applications/com.tencent.marvis.desktop \
      $out/share/applications/com.tencent.marvis.desktop

    substituteInPlace $out/share/applications/com.tencent.marvis.desktop \
      --replace-fail 'Exec=/opt/apps/com.tencent.marvis/files/run.sh' "Exec=$out/bin/marvis"

    # run.sh itself uses --disable-setuid-sandbox so the Suid helper in the
    # store (which cannot be setuid) is never needed. makeShellWrapper keeps
    # the Wayland flag conditional at run time; wrapGAppsHook3's setup hook
    # redefines makeWrapper to the binary variant, which would bake the shell
    # expression into argv unchanged.
    makeShellWrapper $out/opt/apps/com.tencent.marvis/files/marvis $out/bin/marvis \
      --add-flags "--disable-setuid-sandbox" \
      --add-flags "\''${NIXOS_OZONE_WL:+''${WAYLAND_DISPLAY:+--ozone-platform-hint=auto --enable-features=WaylandWindowDecorations --enable-wayland-ime=true --wayland-text-input-version=3}}" \
      --prefix LD_LIBRARY_PATH : "${lib.makeLibraryPath libraries}" \
      --prefix PATH : "${lib.makeBinPath runtimeTools}"

    runHook postInstall
  '';

  passthru = {
    updateScript = [ (toString ./update.sh) ];
    aiProvenance = [
      {
        agent = "buffy";
        model = "deepseek-v4.1-flash";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Tencent Marvis (马维斯) desktop AI butler, repacked from the UOS store deb";
    homepage = "https://marvis.qq.com";
    license = lib.licenses.unfree;
    mainProgram = "marvis";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    maintainers = import ../maintainers.nix;
  };
})
