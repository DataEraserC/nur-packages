{
  lib,
  stdenv,
  fetchurl,
  fetchNpmDeps,
  nodejs_24,
  node-gyp,
  pkg-config,
  python3,
  vips,
  lobsteraiSrc,
}:
# Builds the dsh (DeepSeek Harness) runtime that LobsterAI embeds, mirroring
# upstream scripts/build-dsh-runtime.cjs for target linux-x64:
#   npm pack/extract @deepseek-ai/dsh -> npm install --omit=dev -> bundle pnpm
#   -> apply scripts/dsh-patches/<version>/*.cjs -> emit runtime-build-info.json
# The app locates it under resources/dsh-runtime (lib/bin.js + node_modules),
# spawns it as `... --profile lobsterai --host 127.0.0.1 --port 0` with
# DSH_HOME=<userData>/dsh-profile, so it never touches a system dsh install.
let
  dshVersion = "0.2.2-rc.5";
  pnpmVersion = "11.28.5";
  dshPackage = "@deepseek-ai/dsh";

  dshSrc = fetchurl {
    url = "https://registry.npmjs.org/${dshPackage}/-/dsh-${dshVersion}.tgz";
    hash = "sha256-Z9paPEWPRs0njg7satDjpE6Z/RMIfG8RobNiJokApSw=";
  };

  pnpmSrc = fetchurl {
    url = "https://registry.npmjs.org/pnpm/-/pnpm-${pnpmVersion}.tgz";
    hash = "sha256-HvTkR6aHE2VgZPPxdMD0RxmWCgQ6P+IpkWnQjPHb+O4=";
  };

  # The published tarball ships devDependencies + scripts and no zod pin. The
  # runtime must drop the former and pin zod to 4.6.6 (the version every
  # bundled @deepseek-ai/* package already resolves), otherwise the plugin
  # loader sees two zod copies. dsh-package.json / dsh-package-lock.json are the
  # pre-modified manifest and the pure-production lock derived from it.
  pkgOverlay = ''
    cp ${./dsh-package.json} package.json
    cp ${./dsh-package-lock.json} package-lock.json
  '';

  npmDeps = fetchNpmDeps {
    name = "lobsterai-dsh-runtime-${dshVersion}-npm-deps";
    src = dshSrc;
    sourceRoot = "package";
    postPatch = pkgOverlay;
    hash = "sha256-daoA5aGEWekWvH9Tjj/C92K54RMqDuL5x3SprmtPkeA=";
  };

  patchDir = "${lobsteraiSrc}/scripts/dsh-patches/${dshVersion}";
  patchFiles = [
    "${patchDir}/01-app-boot-expose-internals-fallback.cjs"
    "${patchDir}/02-app-boot-startup-timings.cjs"
    "${patchDir}/03-hmr-electron-module-binding.cjs"
    "${patchDir}/04-preserve-session-images.cjs"
  ];
  patchHash = builtins.hashString "sha256" (
    builtins.concatStringsSep "" (map (p: builtins.readFile p) patchFiles)
  );
in
stdenv.mkDerivation (finalAttrs: {
  pname = "lobsterai-dsh-runtime";
  version = dshVersion;

  src = dshSrc;

  # fetchurl resolves to a .tgz that wraps everything in `package/`; drop that
  # prefix so $out already looks like the runtime root.
  unpackPhase = ''
    runHook preUnpack
    tar -xzf $src --strip-components=1
    chmod -R u+w .
    runHook postUnpack
  '';

  nativeBuildInputs = [
    nodejs_24
    node-gyp
    pkg-config
    python3
  ];

  buildInputs = [ vips ];

  postPatch = pkgOverlay;

  buildPhase = ''
    runHook preBuild

    export HOME="$TMPDIR"
    cp -r ${npmDeps} "$TMPDIR/cache"
    chmod -R u+w "$TMPDIR/cache"
    export npm_config_cache="$TMPDIR/cache"
    export npm_config_offline="true"
    export npm_config_progress="false"
    export npm_config_update_notifier="false"

    # --ignore-scripts: the only postinstall that matters for linux-x64 is
    # node-pty chmod'ing its prebuilt .node (handled below); running arbitrary
    # install scripts would try to reach the network in the sandbox.
    npm ci --omit=dev --ignore-scripts --no-audit --no-fund --loglevel=error
    patchShebangs node_modules || true

    export SHARP_FORCE_GLOBAL_LIBVIPS=1
    node-gyp rebuild --directory=node_modules/sharp/src --jobs="$NIX_BUILD_CORES" --nodedir=${nodejs_24}
    rm -rf node_modules/sharp/src/build/Release/.deps \
      node_modules/sharp/src/build/Release/obj.target \
      node_modules/sharp/src/build/Release/node_modules \
      node_modules/sharp/src/build/Release/nothing.a \
      node_modules/@img/sharp-linux-x64 \
      node_modules/@img/sharp-libvips-linux-x64

    runHook postBuild
  '';

  installPhase = ''
        runHook preInstall

        mkdir -p "$out"
        cp -r lib package.json "$out"/
        cp -r node_modules "$out"/

        # Bundled pnpm for dsh's plugin manager (kept outside node_modules so it is
        # not part of dsh's dependency graph), matching DSH_PNPM_PACKAGE_RELPATH.
        mkdir -p "$out/package-manager/pnpm"
        tar -xzf ${pnpmSrc} --strip-components=1 -C "$out/package-manager/pnpm"

        # Make the node-pty prebuild executable; --ignore-scripts skipped npm's
        # chmod postinstall for it.
        find "$out/node_modules" -path '*/prebuilds/*' -name '*.node' -exec chmod +x {} + 2>/dev/null || true

        # Apply LobsterAI's dsh patches (they target installed node_modules files,
        # each is idempotent and throws if its anchor is missing).
        for p in ${lib.concatMapStringsSep " " (p: "\"${p}\"") patchFiles}; do
          node -e 'require(process.argv[1]).apply(process.argv[2])' "$p" "$out"
        done

        cat > "$out/runtime-build-info.json" <<EOF
    {
      "builtAt": "1970-01-01T00:00:00.000Z",
      "target": "linux-x64",
      "platform": "linux",
      "arch": "x64",
      "npmPackage": "${dshPackage}",
      "dshVersion": "${dshVersion}",
      "pnpmVersion": "${pnpmVersion}",
      "patchHash": "${patchHash}",
      "builderVersion": 4
    }
    EOF

        runHook postInstall
  '';

  passthru = {
    inherit dshVersion pnpmVersion;
  };

  meta = {
    description = "DeepSeek Harness (dsh) runtime embedded into LobsterAI, built from the published npm package";
    homepage = "https://github.com/deepseek-ai/dsh";
    license = lib.licenses.mit;
    maintainers = import ../maintainers.nix;
    platforms = [ "x86_64-linux" ];
  };
})
