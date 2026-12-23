{
  lib,
  stdenv,
  fetchFromGitHub,
  fetchNpmDeps,
  npmHooks,
  nodejs_24,
  electron_43,
  callPackage,
}:

let
  version = "2026.12.22";

  src = fetchFromGitHub {
    owner = "netease-youdao";
    repo = "LobsterAI";
    tag = version;
    hash = "sha256-SN8EPTvTsI+VK6ixdf7QDBnR6v4eZfh/kO3hz7mBFtc=";
  };

  # Since 2026.11.27 LobsterAI ships the dsh (DeepSeek Harness) engine instead of
  # OpenClaw: the app spawns a bundled dsh host (`--profile lobsterai --host
  # 127.0.0.1 --port 0`, DSH_HOME=<userData>/dsh-profile), fully isolated from a
  # system dsh. The runtime lives under resources/dsh-runtime (lib/bin.js +
  # node_modules + bundled pnpm).
  dshRuntime = callPackage ./lobsterai-dsh-runtime.nix { lobsteraiSrc = src; };

  # Bundled skills that need their own node_modules. web-search (SKILL.md only)
  # and the remaining skills carry no deps and ship straight from src.
  mkSkill =
    {
      pname,
      description,
      skillDir,
      lockfile,
      hash,
    }:
    let
      skillDeps = fetchNpmDeps {
        name = "${pname}-${version}-npm-deps";
        inherit src hash;
        postPatch = ''
          cp ${lockfile} package-lock.json
        '';
      };
    in
    stdenv.mkDerivation {
      inherit pname version src;
      __structuredAttrs = true;
      strictDeps = true;
      env.npm_config_engine_strict = "false";
      npmDeps = skillDeps;
      npmRoot = skillDir;

      nativeBuildInputs = [
        nodejs_24
        npmHooks.npmConfigHook
      ];

      postPatch = ''
        cp ${lockfile} package-lock.json
        cp ${lockfile} ${skillDir}/package-lock.json
      '';

      buildPhase = ''
        runHook preBuild
        runHook postBuild
      '';

      installPhase = ''
        runHook preInstall
        mkdir -p "$out"
        cp -a ${skillDir}/. "$out/"
        runHook postInstall
      '';

      meta = {
        inherit description;
        homepage = "https://github.com/netease-youdao/LobsterAI";
        license = lib.licenses.mit;
        maintainers = import ../maintainers.nix;
        platforms = lib.platforms.linux;
      };
    };

  skillEmail = mkSkill {
    pname = "lobsterai-skill-email";
    description = "Bundled dependencies for the LobsterAI IMAP and SMTP email skill";
    skillDir = "SKILLs/imap-smtp-email";
    lockfile = ./skills/imap-smtp-email/package-lock.json;
    hash = "sha256-vFmpZFvW0CnnUsBJJfttvLgSUvUx/BcHThEfsFzfK8M=";
  };

  skillPptx = mkSkill {
    pname = "lobsterai-skill-pptx";
    description = "Bundled dependencies for the LobsterAI presentation skill";
    skillDir = "SKILLs/pptx";
    lockfile = ./skills/pptx/package-lock.json;
    hash = "sha256-+LFfVwv+FvZsBq8sQtlEF/8OG2EJtQF2RsPSuQ3zfkE=";
  };

  appDeps = fetchNpmDeps {
    name = "lobsterai-${version}-npm-deps";
    inherit src;
    hash = "sha256-WtSmYLC9+SoNtzKvv/Ra4LOH2uzpwCaKZRzxEuVCpzM=";
    postPatch = ''
      cp ${./package-lock.json} package-lock.json
    '';
  };
in
stdenv.mkDerivation (finalAttrs: {
  pname = "lobsterai-dsh-unwrapped";
  inherit version src;

  __structuredAttrs = true;
  strictDeps = true;

  npmDeps = appDeps;
  env.makeCacheWritable = true;
  env.npm_config_engine_strict = "false";

  # npmConfigHook runs `npm rebuild` after the offline install. Everything this
  # tree ships comes from the installPhase `npm ci --ignore-scripts` below, so
  # rebuilding native modules here only compiles into a tree that is thrown
  # away - and 2026.10.16 added selection-hook, whose gyp build wants X11 and
  # libevdev headers for a prebuild it already ships under prebuilds/linux-x64.
  npmRebuildFlags = [ "--ignore-scripts" ];

  dontStrip = true;
  dontPatchELF = true;

  nativeBuildInputs = [
    nodejs_24
    npmHooks.npmConfigHook
  ];

  patches = [
    ./tray-linux-context-menu.patch
    ./remote-turn-skill-catalog.patch
  ];

  postPatch = ''
    cp ${./package-lock.json} package-lock.json
  '';

  preBuild = ''
    ./node_modules/.bin/patch-package --error-on-fail
  '';

  buildPhase = ''
    runHook preBuild

    cp -r ${skillPptx}/. SKILLs/pptx/
    cp -r ${skillEmail}/. SKILLs/imap-smtp-email/

    npm run build
    npm run compile:electron

    runHook postBuild
  '';

  installPhase = ''
    runHook preInstall

    app="$out/opt/lobsterai"
    mkdir -p "$app"
    cp -r ${electron_43.dist}/. "$app/"
    mv "$app/electron" "$app/LobsterAI"
    chmod -R u+w "$app"

    mkdir -p "$app/resources/app/resources"
    cp package.json "$app/resources/app/package.json"
    cp resources/desktop-entry.cjs "$app/resources/app/resources/desktop-entry.cjs"
    cp -r dist "$app/resources/app/dist"
    cp -r dist-electron "$app/resources/app/dist-electron"
    cp resources/SYSTEM_PROMPT.md "$app/resources/app/resources/SYSTEM_PROMPT.md"

    cp package-lock.json "$app/resources/app/package-lock.json"
    pushd "$app/resources/app" >/dev/null
    npm ci --omit=dev --ignore-scripts --no-audit --no-fund
    popd >/dev/null
    rm -f "$app/resources/app/package-lock.json"
    patchShebangs "$app/resources/app/node_modules/.bin"

    mkdir -p "$app/resources/licenses/word" "$app/resources/licenses/sheet"
    cp -r resources/word-licenses/. "$app/resources/licenses/word/"
    cp -r resources/sheet-licenses/. "$app/resources/licenses/sheet/"

    cp -r .keyfrom-build "$app/resources/keyfrom"
    cp -r resources/tray "$app/resources/tray"
    mkdir -p "$app/resources/app-icon"
    install -Dm644 build/icons/png/512x512.png "$app/resources/app-icon/512x512.png"

    # Embedded dsh runtime; the app resolves it at resources/dsh-runtime.
    mkdir -p "$app/resources/dsh-runtime"
    cp -r ${dshRuntime}/. "$app/resources/dsh-runtime/"
    cp -r SKILLs "$app/resources/SKILLs"

    # LobsterAI's own Cordis bundles, shipped by electron-builder as
    # extraResources next to the runtime. resolveBundledDshPaths() looks for
    # them at resources/dsh-bundles/{lobsterai-host,lobsterai-channels}; when
    # they are missing, dsh-app-boot silently skips the bundles (unreadable
    # bundles never fail the boot), the web server comes up without
    # /api/lobsterai/ops, and the app dies on `DSH ops "health" returned
    # non-JSON HTTP 404: not found`. The plugins are plain .mjs with only
    # node builtins and @deepseek-ai/* peers resolved from the runtime, so
    # the source tree ships as-is (upstream filters only *.test.*/*.spec.*).
    mkdir -p "$app/resources/dsh-bundles"
    cp -r dsh-bundles/lobsterai-host "$app/resources/dsh-bundles/"
    cp -r dsh-bundles/lobsterai-channels "$app/resources/dsh-bundles/"
    find "$app/resources/dsh-bundles" \( -name '*.test.*' -o -name '*.spec.*' \) -delete

    # skin-pack is another extraResources entry (mac/win in
    # electron-builder.json); resolveBundledSkinCreatorSkillDir() falls back
    # to <appPath>/resources/skin-pack, which this unpacked layout matches.
    cp -r resources/skin-pack "$app/resources/app/resources/skin-pack"

    runHook postInstall
  '';

  passthru = {
    npmDeps = appDeps;
    updateScript = [ (toString ./update.sh) ];
    aiProvenance = [
      {
        agent = "dsh";
        model = "mimo-v2.6-flash-free";
        involvement = "authored";
      }
      {
        agent = "dsh";
        model = "deepseek-flash";
        involvement = "authored";
      }
    ];
    inherit
      dshRuntime
      skillEmail
      skillPptx
      ;
  };

  meta = {
    description = "Unwrapped LobsterAI application tree (dsh engine) without the launcher wrapper, for use with lobsterai-dsh-wrapper";
    homepage = "https://github.com/netease-youdao/LobsterAI";
    license = lib.licenses.mit;
    maintainers = import ../maintainers.nix;
    platforms = lib.platforms.linux;
  };
})
