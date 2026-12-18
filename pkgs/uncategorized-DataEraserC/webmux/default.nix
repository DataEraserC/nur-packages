{
  lib,
  stdenv,
  fetchFromGitHub,
  fetchPnpmDeps,
  git,
  pnpm_12,
  pnpmConfigHook,
  nodejs_26,
  buildGo127Module,
  nix-update-script,
  unstableGitUpdater,
  versionCheckHook,
  writeShellApplication,
  webPnpmDepsHash ? "sha256-Gb2nLNaxGfgUHZWu6lVeIPUjbsLoeDLqp/UVFrRWRTg=",
  webmuxSource ? fetchFromGitHub {
    owner = "mzdluo123";
    repo = "webmux";
    rev = "5bfb369d17442425805dedfa61ed43e470586007";
    hash = "sha256-6YZ1yQmZtZen91B5UtFWpqp3d/EnqvzUW5wIYjeeihM=";
  },
}:

let
  version = "0.23.0-unstable-2026-12-18";
  # `src` must stay the fetchFromGitHub FOD so nix-update/unstableGitUpdater can
  # read its outputHash and bump rev/hash on auto-update. The stale
  # `vitest: "catalog:"` specifier in web/pnpm-lock.yaml (importer "." pins the
  # old value while package.json asks for the catalog) only breaks the pnpm
  # install, so only the frontend builds (`webPnpmDeps`, `frontendDist`) use the
  # patched copy `webSrc`; the Go build uses the unpatched FOD.
  # `name = "source"` keeps the unpack directory identical to fetchFromGitHub's
  # (...-source strips to "source"), so sourceRoot = "source/web" still resolves.
  src = webmuxSource;
  webSrc = stdenv.mkDerivation {
    name = "source";
    src = webmuxSource;
    dontUnpack = true;
    dontConfigure = true;
    dontBuild = true;
    installPhase = ''
      runHook preInstall
      cp -a ${webmuxSource} "$out"
      chmod -R u+w "$out"
      if grep -q '"vitest": "catalog:"' "$out/web/package.json"; then
        sed -i "/^      vitest:$/{n;s|^        specifier: .*|        specifier: 'catalog:'|}" "$out/web/pnpm-lock.yaml"
      fi
      runHook postInstall
    '';
  };

  sourceUpdater = unstableGitUpdater {
    url = "https://github.com/mzdluo123/webmux.git";
    tagFormat = "v*";
    tagPrefix = "v";
  };

  dependencyUpdater = nix-update-script {
    extraArgs = [
      "--version"
      "skip"
      "--no-src"
    ];
  };

  updater = writeShellApplication {
    name = "webmux-update";
    derivationArgs = {
      __structuredAttrs = true;
      strictDeps = true;
    };
    text = ''
      ${lib.escapeShellArgs sourceUpdater}
      ${lib.escapeShellArgs dependencyUpdater}
    '';
  };

  webPnpmDeps = fetchPnpmDeps {
    pname = "webmux-web";
    inherit version;
    src = webSrc;
    sourceRoot = "source/web";
    pnpm = pnpm_12;
    fetcherVersion = 4;
    hash = webPnpmDepsHash;
  };

  frontendDist = stdenv.mkDerivation {
    pname = "webmux-web-dist";
    inherit version;
    src = webSrc;
    sourceRoot = "source/web";
    __structuredAttrs = true;
    strictDeps = true;
    pnpmDeps = webPnpmDeps;
    nativeBuildInputs = [
      nodejs_26
      pnpm_12
      pnpmConfigHook
    ];
    buildPhase = ''
      runHook preBuild
      # Upstream aliases the `vite` catalog entry to @voidzero-dev/vite-plus-core
      # (no `vite` binary); the CLI is `vp`, which is what `vp build` runs.
      pnpm exec vp build
      runHook postBuild
    '';
    installPhase = ''
      runHook preInstall
      mkdir -p $out
      cp dist/embed.zip $out/
      runHook postInstall
    '';
  };
in
buildGo127Module (finalAttrs: {
  pname = "webmux";
  inherit version src;
  __structuredAttrs = true;
  strictDeps = true;
  vendorHash = "sha256-tbHvbksjkLUzAcdK/jllx1opL1H8TUXUm4gtcbhoyGc=";

  subPackages = [ "cmd/webmux" ];

  # cmd/webmux tests spawn a cloudflared tunnel and hit the network, which fails
  # in the sandbox; skip checks for packaging.
  doCheck = false;

  preBuild = ''
    mkdir -p web/dist
    cp ${frontendDist}/embed.zip web/dist/embed.zip
  '';

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
  ];

  # CLI tests shell out to `git` (worktree / workspace tests). The build
  # sandbox has no git on PATH, so `go test ./...` fails without it.
  nativeCheckInputs = [ git ];

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--version";

  passthru = {
    updateScript = lib.getExe updater;
    # nix-update reads pkg.pnpmDeps.outputHash; without this the frontend's
    # hash in the let-bound webPnpmDeps goes stale on version bumps
    pnpmDeps = webPnpmDeps;
    aiProvenance = [
      {
        agent = "dsh";
        model = "1AgentRouter/gpt-5.6-sol";
        involvement = "assisted";
      }
      {
        agent = "dsh";
        model = "2AgentRouter/gpt-5.6-sol";
        involvement = "assisted";
      }
    ];
  };

  meta = {
    changelog = "https://github.com/mzdluo123/webmux/releases";
    description = "Browser-based persistent terminal server that keeps sessions alive across disconnects";
    homepage = "https://github.com/mzdluo123/webmux";
    license = lib.licenses.mit;
    mainProgram = "webmux";
    maintainers = import ../maintainers.nix;
    platforms = lib.platforms.unix;
  };
})
