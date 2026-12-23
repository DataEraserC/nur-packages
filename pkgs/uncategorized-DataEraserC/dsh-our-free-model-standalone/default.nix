{
  lib,
  stdenv,
  fetchFromGitHub,
  fetchNpmDeps,
  npmHooks,
  git,
  gnutar,
  bzip2,
  gzip,
  xz,
  writeShellScriptBin,
  jq,
  nodejs,
  makeWrapper,
  mihomo,
  openssl,
  xdg-utils,
  nix-update-script,
}:
let
  # Browser-based suites (feedback-e2e, feedback-plugin-ui and friends)
  # `require()` playwright from a Windows developer path baked into the
  # scripts, with `OFM_PLAYWRIGHT_MODULE` as the documented override. The Nix
  # builder has no browser, so point that override at a stub whose launch()
  # rejects with a recognisable marker. checkPhase turns exactly those suites
  # into an explicit SKIP instead of a green pass, so the log never claims
  # browser coverage that did not happen.
  noBrowserPlaywright = builtins.toFile "ofm-no-browser-playwright.js" ''
    const noBrowser = () => {
      const error = new Error("OFM_NO_BROWSER: no browser is available in this build");
      error.code = "OFM_NO_BROWSER";
      return error;
    };
    const chromium = {
      launch: async () => { throw noBrowser(); },
      launchPersistentContext: async () => { throw noBrowser(); },
      connect: async () => { throw noBrowser(); },
      executablePath: () => { throw noBrowser(); },
    };
    module.exports = { chromium, firefox: chromium, webkit: chromium };
  '';

  systemTarBin = writeShellScriptBin "tar" ''
    PATH=${
      lib.makeBinPath [
        gnutar
        bzip2
        gzip
        xz
      ]
    }
    export PATH
    exec ${lib.getExe gnutar} "$@"
  '';

  systemTar = "${systemTarBin}/bin/tar";

in
stdenv.mkDerivation (finalAttrs: {
  pname = "dsh-our-free-model-standalone";
  version = "3.2.4";

  src = fetchFromGitHub {
    owner = "Ebony-Vinyl";
    repo = "dsh-our-free-model";
    rev = "v${finalAttrs.version}";
    hash = "sha256-QmMXNgjd+JiMkKjjv9uxtYxzcUBc0vII0/O7oDIdUaI=";
  };

  __structuredAttrs = true;
  strictDeps = true;

  # Two 2.5.2 suites import packages the package.json lists as peer/dev
  # dependencies only: scripts/reload-test.mjs needs @deepseek-ai/cordis, and
  # scripts/channel-pack-test.mjs --source needs typescript plus dsh-llm and
  # dsh-llm/invariant. Without them 71/73 suites pass and reload plus
  # channel-source fail. The lockfile already pins all of them, so install the
  # tree rather than adding them one by one; nothing is imported at runtime, and
  # installPhase drops node_modules again so the output stays dependency-free.
  # npmConfigHook reads $npmDeps, which __structuredAttrs only exports from env.
  env.npmDeps = fetchNpmDeps {
    name = "dsh-our-free-model-standalone-npm-deps";
    inherit (finalAttrs) src;
    hash = "sha256-8lDPp+6+FyIuz7zJF/JtwaDFQr9y9odk6+luL8qgxg8=";
  };

  nativeBuildInputs = [
    git
    jq
    nodejs
    nodejs.python
    makeWrapper
    npmHooks.npmConfigHook
    # 2.9.0's lane-exit suite mints a throwaway self-signed certificate with
    # `openssl req -x509` so its stand-in exits can terminate TLS; without the
    # binary the suite dies with `spawnSync openssl ENOENT`.
    openssl
  ];

  postPatch = ''
        # 2.7.2's legacy-upgrade suite replays the historical updaters from tags
        # v1.3.1/v2.5.9 via `git show <tag>:<path>` and `git archive <tag>`, so it
        # needs the upstream object database. A fetched source tree has none
        # (`git init -q` below only makes it empty, and fetchGit also stores a
        # .git-less tree), hence the misleading "path exists on disk, but not in
        # <rev>" failure; the remaining 99 suites still run.
        # Drop the list entries by suite name rather than matching one whole
        # literal: upstream retunes per-suite timeouts and argv (3.2.3 raised
        # transition-upgrade to 420_000), which silently stopped the old
        # --replace-fail strings from matching.
        sed -i -E "/^  \['(legacy-upgrade|transition-upgrade)', '(legacy-upgrade|transition-upgrade)-test\.mjs'/d" \
          scripts/test-all.mjs
        # Both must be gone; a leftover only surfaces much later as the
        # misleading "path exists on disk, but not in <rev>" from git replay.
        ! grep -qF -- "-upgrade-test.mjs" scripts/test-all.mjs
        # 3.2.3 moved system-archive.mjs and process.mjs into the signed
        # catalog/integrity.json, so checkPhase cannot rewrite them before the
        # 'manifest' and 'release' suites verify the pristine tree. Run those
        # two suites explicitly first, drop their test-all entries, then patch
        # the files only for the remaining suites and restore them before
        # installPhase; postInstall rewrites the installed copies after its
        # digest gate. See checkPhase/postInstall.
        sed -i -E "/^  \['(manifest|release)', '(build-manifest|release-e2e)\.mjs'/d" \
          scripts/test-all.mjs
        ! grep -qE "^  \['(manifest|release)', '(build-manifest|release-e2e)\.mjs'" scripts/test-all.mjs
        substituteInPlace packages/local-hub/agents/tests/run.mjs \
          --replace-fail "fileURLToPath(new URL('../../../../../../.ofm-task-data/local-hub/cache/b5/', import.meta.url))" "path.join(process.env.TMPDIR, 'ofm-task-data/local-hub/cache/b5')"
        substituteInPlace packages/local-hub/agents/tests/sandbox.mjs \
          --replace-fail "fileURLToPath(new URL('../../../../../../.ofm-task-data/local-hub/sandbox-home/b5/', import.meta.url))" "path.join(process.env.TMPDIR, 'ofm-task-data/local-hub/sandbox-home/b5')"
        substituteInPlace packages/local-hub/agents/tests/run.mjs \
          --replace-fail "TEMP: cache, TMP: cache, XDG_CONFIG_HOME:" "TEMP: cache, TMP: cache, TMPDIR: cache, XDG_CONFIG_HOME:"

        # 3.1.0's aggregate source is CRLF while its signed manifest hashes LF.
        sed -i 's/\r$//' src/aggregate.js

        substituteInPlace scripts/standalone-login-terminal-test.mjs \
          --replace-fail "/usr/bin/printf '%s" "printf '%s"

        # 3.1.5's native-trae-bundle suite compares the raw gzip archive bytes
        # against the committed bundle. Nixpkgs Node links zlib 1.3.2, which emits
        # different compressed bytes than upstream's Node (zlib 1.3.2.1-motley)
        # for identical JSON; comparing decompressed bytes checks the same content.
        if grep -qF "assert.deepEqual(fs.readFileSync(archiveFile), fs.readFileSync(path.join(bundleRoot, path.basename(archiveFile))))" src/plugin-platform/tests/production-trae-bundle.test.mjs; then
          substituteInPlace src/plugin-platform/tests/production-trae-bundle.test.mjs \
            --replace-fail "import fs from 'node:fs'" "import fs from 'node:fs'
    import zlib from 'node:zlib'"
          substituteInPlace src/plugin-platform/tests/production-trae-bundle.test.mjs \
            --replace-fail "assert.deepEqual(fs.readFileSync(archiveFile), fs.readFileSync(path.join(bundleRoot, path.basename(archiveFile))))" \
                           "assert.ok(zlib.gunzipSync(fs.readFileSync(archiveFile)).equals(zlib.gunzipSync(fs.readFileSync(path.join(bundleRoot, path.basename(archiveFile))))))"
        fi


        # engine-payload-test compares applyTokenSavers results directly, but
        # that function is async: the assertion sees two Promise objects and
        # deepStrictEqual rejects them as "same structure but not
        # reference-equal". Await both, keyed on the call itself so the fix
        # disappears if upstream corrects it.
        if grep -qF "assert.deepEqual(bundled.applyTokenSavers(structuredClone(payload), wire, config), source.applyTokenSavers(structuredClone(payload), wire, config))" scripts/engine-payload-test.mjs; then
          substituteInPlace scripts/engine-payload-test.mjs \
            --replace-fail "  await check('已生成省 Token 代码与源码对各协议保持相同行为', () => {" \
                           "  await check('已生成省 Token 代码与源码对各协议保持相同行为', async () => {"
          substituteInPlace scripts/engine-payload-test.mjs \
            --replace-fail "assert.deepEqual(bundled.applyTokenSavers(structuredClone(payload), wire, config), source.applyTokenSavers(structuredClone(payload), wire, config))" \
                           "assert.deepEqual(await bundled.applyTokenSavers(structuredClone(payload), wire, config), await source.applyTokenSavers(structuredClone(payload), wire, config))"
        fi
  '';

  doCheck = true;

  checkPhase = ''
    runHook preCheck
    git init -q
    # The release-package suite cross-checks `git ls-files` against the
    # package.json release whitelist; the fetched tree has no index, so stage
    # exactly those entries (byte-identical to the disk selection).
    #
    # Probe on the suite *name* alone. 2.9.3 wrote the list entry as
    # `['release-package', 'release-package-test.mjs', []],` and 3.0.1 appended
    # a per-suite timeout (`[], process.platform === 'win32' ? 240_000 : ...]`),
    # so a grep for the old literal silently stopped matching: `git add` was
    # skipped and the suite then failed with "Release entry is missing from Git".
    if grep -qF "release-package-test.mjs" scripts/test-all.mjs; then
      jq -r '.files[]' package.json | { echo package.json; cat; } |
        while IFS= read -r entry; do git add -- "$entry"; done
    fi
    # Point the browser suites at the no-browser stub (see noBrowserPlaywright
    # above) and keep their real output, so the SKIP lines below quote what
    # actually happened.
    export OFM_PLAYWRIGHT_MODULE=${noBrowserPlaywright}
    # 3.2.3 moved packages/local-hub/shared/system-archive.mjs and
    # src/plugin-platform/helpers/process.mjs into the signed
    # catalog/integrity.json, so the manifest and release suites (which read
    # the pristine tree and the git index staged above) must run before any
    # rewrite. Check them explicitly, then rewrite the two files and
    # platform.test.mjs only for the remaining test-all suites, and restore the
    # pristine bytes before installPhase copies the tree.
    node scripts/build-manifest.mjs --check
    node scripts/release-e2e.mjs
    patchedFiles="packages/local-hub/shared/system-archive.mjs src/plugin-platform/helpers/process.mjs packages/local-hub/shared/tests/platform.test.mjs"
    for file in $patchedFiles; do
      cp "$file" "$TMPDIR/pristine-$(printf '%s' "$file" | tr / _)"
    done
    substituteInPlace packages/local-hub/shared/system-archive.mjs \
      --replace-fail ": '/usr/bin'" ": '${systemTarBin}/bin'"
    substituteInPlace src/plugin-platform/helpers/process.mjs \
      --replace-fail "/usr/bin/tar" "${systemTar}"
    substituteInPlace packages/local-hub/shared/tests/platform.test.mjs \
      --replace-fail "/usr/bin/tar" "${systemTar}"
    suiteStatus=0
    node scripts/test-all.mjs 2>&1 | tee "$TMPDIR/test-all.log" || suiteStatus=$?
    # Only the browser suites may fail here. Anything else is a real failure.
    failedSuites=$(sed -n "s/^ *FAIL \([a-z0-9-]*\).*/\1/p" "$TMPDIR/test-all.log" | sort -u)
    unexpected=""
    skipped=""
    for suite in $failedSuites; do
      case "$suite" in
        feedback-e2e | feedback-plugin-ui)
          grep -q "OFM_NO_BROWSER" "$TMPDIR/test-all.log" &&
            skipped="$skipped $suite" ||
            unexpected="$unexpected $suite"
          ;;
        # client-async-locale-ui renders React through esbuild and a real
        # Chromium, and it refuses to run at all when OFM_PLAYWRIGHT_MODULE is
        # set but nothing usable backs it: it throws "Configured client browser
        # dependencies are unavailable" rather than degrading, because silently
        # skipping a suite you claimed to configure would be a false green. Our
        # stub is exactly that case, so the variable has to come off for this
        # one suite. Re-run it alone with the variable unset and accept only a
        # clean skip/`OFM_NO_BROWSER` outcome.
        client-async-locale-ui)
          if ( unset OFM_PLAYWRIGHT_MODULE OFM_BROWSER_EXECUTABLE; \
               node scripts/client-async-locale-ui-test.mjs > "$TMPDIR/$suite.log" 2>&1 ); then
            skipped="$skipped $suite"
          else
            echo "checkPhase: $suite failed without the browser variables:" >&2
            tail -20 "$TMPDIR/$suite.log" >&2
            unexpected="$unexpected $suite"
          fi
          ;;
        *) unexpected="$unexpected $suite" ;;
      esac
    done
    if [ -n "$unexpected" ]; then
      echo "checkPhase: non-browser suites failed:$unexpected" >&2
      tail -40 "$TMPDIR/test-all.log" >&2
      return 1
    fi
    for suite in $skipped; do
      echo "SKIP $suite — requires a browser, which this build environment does not have" >&2
    done
    for file in $patchedFiles; do
      cp "$TMPDIR/pristine-$(printf '%s' "$file" | tr / _)" "$file"
    done
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall

    rm -rf .git node_modules
    packageDir=$out/lib/our-free-model-standalone
    mkdir -p $packageDir
    cp -r . $packageDir/
    rm -rf $packageDir/packages/standalone/node_modules

    makeWrapper ${lib.getExe nodejs} $out/bin/our-free-model-standalone \
      --add-flags $packageDir/packages/standalone/cli.mjs \
      --set NODE_ENV production \
      --prefix PATH : ${
        lib.makeBinPath [
          mihomo
          xdg-utils
        ]
      }

    runHook postInstall
  '';

  postInstall = ''
    packageDir=$out/lib/our-free-model-standalone
    test -f $packageDir/packages/standalone/cli.mjs
    test -f $packageDir/packages/standalone/web/index.html
    test -f $packageDir/vendor/channel-pack/qoder-auth-wasm.wasm
    jq -r --arg dir "$packageDir/" '.files[] | "\(.sha256)  \($dir)\(.path)"' catalog/integrity.json | sha256sum --check --strict -

    # 3.2.3 moved these two sources into the signed catalog manifest, so
    # postPatch can no longer rewrite them without failing the manifest/release
    # suites and the digest gate above. Patch the installed copies after the
    # gate instead: the build tree stays pristine and the NixOS install still
    # resolves tar (upstream's hardcoded /usr/bin/tar does not exist here).
    substituteInPlace $packageDir/packages/local-hub/shared/system-archive.mjs \
      --replace-fail ": '/usr/bin'" ": '${systemTarBin}/bin'"
    substituteInPlace $packageDir/src/plugin-platform/helpers/process.mjs \
      --replace-fail "/usr/bin/tar" "${systemTar}"
  '';

  doInstallCheck = true;

  installCheckPhase = ''
    runHook preInstallCheck
    grep -q "Our Free Model" <($out/bin/our-free-model-standalone --help)
    runHook postInstallCheck
  '';

  passthru = {
    aiProvenance = [
      {
        agent = "dsh";
        model = "mimo-v2.6-flash-free";
        involvement = "authored";
      }
      {
        agent = "qoder-cn";
        model = "auto";
        involvement = "assisted";
      }
    ];
    # Same untagged-release trap as ../dsh-our-free-model: only `v<digits>`
    # tags are real releases, and `rev` interpolates the `v` back onto the
    # version, so the regex must strip it.
    updateScript = nix-update-script {
      extraArgs = [
        "--version-regex"
        "^v([0-9].*)$"
      ];
    };
  };

  meta = {
    description = "Standalone zero-setup free-model gateway with a web management console, distilled from dsh-our-free-model and runnable without DeepSeek Harness";
    homepage = "https://github.com/Ebony-Vinyl/dsh-our-free-model";
    license = lib.licenses.mit;
    maintainers = import ../maintainers.nix;
    mainProgram = "our-free-model-standalone";
    platforms = lib.platforms.unix;
  };
})
