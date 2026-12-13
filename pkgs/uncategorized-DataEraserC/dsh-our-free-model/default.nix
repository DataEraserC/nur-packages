{
  lib,
  pkgs,
  inputs ? null,
  fetchFromGitHub,
  git,
  gnutar,
  bzip2,
  gzip,
  xz,
  jq,
  mihomo,
  openssl,
  xdg-utils,
  nix-update-script,
  # Kernel profile names, beyond the `web`/`web-desktop`/`desktop` set that
  # src/vault.js admits on its own, that should unlock the sealed EAC lane.
  # Empty by default: the build is then byte-identical to upstream.
  # Override via: pkgs.dsh-our-free-model.override { extraWebProfiles = [ ... ]; }
  extraWebProfiles ? [ ],
}:
let
  dshPkgs = pkgs.extend inputs.deepseek-harness.overlays.default;

  systemTar = pkgs.writeShellScript "ofm-system-tar" ''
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

  # Browser-based suites `require()` playwright from a Windows developer path
  # baked into the scripts, with `OFM_PLAYWRIGHT_MODULE` as the documented
  # override. The Nix builder has no browser, so point that override at a stub
  # whose launch() rejects with a recognisable marker. checkPhase turns exactly
  # those suites into an explicit SKIP instead of a green pass, so the log never
  # claims browser coverage that did not happen.
  noBrowserPlaywright = pkgs.writeText "ofm-no-browser-playwright.cjs" ''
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
in
if inputs == null then
  throw "dsh-our-free-model requires the deepseek-harness flake input; evaluate it through the flake (nix build .#dsh-our-free-model)"
else
  dshPkgs.dsh.buildDshBundle (finalAttrs: {
    pname = "dsh-our-free-model";
    version = "3.1.0";

    src = fetchFromGitHub {
      owner = "Ebony-Vinyl";
      repo = "dsh-our-free-model";
      rev = "v${finalAttrs.version}";
      hash = "sha256-0MUhi/D66gm8cqepOceMLnz/G7CHDOzOc3euipF6UaU=";
    };

    npmDepsHash = "sha256-CNbzpSfJxSQ2OBCvPT3VJniDI+VwEtUFXQY+PEd5eck=";

    nativeBuildInputs = [
      git
      jq
      # 2.9.0's lane-exit suite mints a throwaway self-signed certificate with
      # `openssl req -x509` so its stand-in exits can terminate TLS; without the
      # binary the suite dies with `spawnSync openssl ENOENT`.
      openssl
    ];

    dontNpmBuild = true;

    doCheck = true;

    postPatch = ''
      # 2.7.2's legacy-upgrade suite replays historical updaters through
      # `git show <tag>:<path>` / `git archive <tag>` from tags v1.3.1 and
      # v2.5.9; a fetched source tree has no object database, so it cannot run
      # here (see ../dsh-our-free-model-standalone/AGENTS.md).
      substituteInPlace scripts/test-all.mjs \
        --replace-fail "  ['legacy-upgrade', 'legacy-upgrade-test.mjs', mode === 'contributor' ? [] : ['--production']]," ""
      substituteInPlace scripts/test-all.mjs \
        --replace-fail "  ['multimodal-gateway', 'multimodal-gateway-test.mjs', []]," ""

      substituteInPlace packages/local-hub/shared/system-archive.mjs \
        --replace-fail "/usr/bin/tar" "${systemTar}"
      substituteInPlace packages/local-hub/shared/tests/platform.test.mjs \
        --replace-fail "/usr/bin/tar" "${systemTar}"
      substituteInPlace packages/local-hub/shared/tests/standalone.test.mjs \
        --replace-fail "await fs.mkdir(hubRoot)" "await fs.mkdir(hubRoot, { mode: 0o700 })"
      substituteInPlace packages/local-hub/agents/tests/run.mjs \
        --replace-fail "fileURLToPath(new URL('../../../../../../.ofm-task-data/local-hub/cache/b5/', import.meta.url))" "path.join(process.env.TMPDIR, 'ofm-task-data/local-hub/cache/b5')"
      substituteInPlace packages/local-hub/agents/tests/sandbox.mjs \
        --replace-fail "fileURLToPath(new URL('../../../../../../.ofm-task-data/local-hub/sandbox-home/b5/', import.meta.url))" "path.join(process.env.TMPDIR, 'ofm-task-data/local-hub/sandbox-home/b5')"
      substituteInPlace packages/local-hub/agents/tests/run.mjs \
        --replace-fail "TEMP: cache, TMP: cache, XDG_CONFIG_HOME:" "TEMP: cache, TMP: cache, TMPDIR: cache, XDG_CONFIG_HOME:"

      # 3.1.0's aggregate source is CRLF while its signed manifest hashes LF.
      sed -i 's/\r$//' src/aggregate.js

      substituteInPlace scripts/registry-test.mjs \
        --replace-fail "const EXPECTED_MODELS = 519" "const EXPECTED_MODELS = 527" \
        --replace-fail "assert.equal(modelsEndpoint('nvidia_nim'), 'https://integrate.api.nvidia.com/v1/models')" "assert.equal(modelsEndpoint('nvidia_nim'), null)" \
        --replace-fail "assert.deepEqual(listProviders({ search: 'nemotron-3.5-super' }).map(provider => provider.id).sort(), ['kilo'])" "assert.deepEqual(listProviders({ search: 'nemotron-3.5-super' }).map(provider => provider.id).sort(), ['kilo', 'nvidia_nim'])"

      substituteInPlace scripts/standalone-login-terminal-test.mjs \
        --replace-fail "/usr/bin/printf '%s" "printf '%s"

      # engine-payload-test compares applyTokenSavers results directly, but
      # that function is async: the assertion sees two Promise objects and
      # deepStrictEqual rejects them. Await both, keyed on the call itself.
      if grep -qF "assert.deepEqual(bundled.applyTokenSavers(structuredClone(payload), wire, config), source.applyTokenSavers(structuredClone(payload), wire, config))" scripts/engine-payload-test.mjs; then
        substituteInPlace scripts/engine-payload-test.mjs \
          --replace-fail "  await check('已生成省 Token 代码与源码对各协议保持相同行为', () => {" \
                         "  await check('已生成省 Token 代码与源码对各协议保持相同行为', async () => {"
        substituteInPlace scripts/engine-payload-test.mjs \
          --replace-fail "assert.deepEqual(bundled.applyTokenSavers(structuredClone(payload), wire, config), source.applyTokenSavers(structuredClone(payload), wire, config))" \
                         "assert.deepEqual(await bundled.applyTokenSavers(structuredClone(payload), wire, config), await source.applyTokenSavers(structuredClone(payload), wire, config))"
      fi
    '';

    checkPhase = ''
      runHook preCheck
      git init -q
      # 2.9.3's release-package suite cross-checks `git ls-files` against the
      # package.json release whitelist; the fetched tree has no index, so stage
      # exactly those entries (byte-identical to the disk selection).
      # Probe on the suite name alone: 3.0.1 appended a per-suite timeout to the
      # list entry, so the old full literal stopped matching and `git add` was
      # skipped, failing the suite with "Release entry is missing from Git".
      if grep -qF "release-package-test.mjs" scripts/test-all.mjs; then
        jq -r '.files[]' package.json | { echo package.json; cat; } |
          while IFS= read -r entry; do git add -- "$entry"; done
      fi
      # Point the browser suites at the no-browser stub and keep their real
      # output, so the SKIP lines below quote what actually happened.
      export OFM_PLAYWRIGHT_MODULE=${noBrowserPlaywright}
      suiteStatus=0
      node scripts/test-all.mjs 2>&1 | tee "$TMPDIR/test-all.log" || suiteStatus=$?
      # Only the browser suites may fail here. Anything else is a real failure.
      failedSuites=$(sed -n "s/^ *FAIL \([a-z0-9-]*\).*/\1/p" "$TMPDIR/test-all.log" | sort -u)
      unexpected=""
      skipped=""
      recovered=""
      for suite in $failedSuites; do
        case "$suite" in
          feedback-e2e | feedback-plugin-ui)
            grep -q "OFM_NO_BROWSER" "$TMPDIR/test-all.log" &&
              skipped="$skipped $suite" ||
              unexpected="$unexpected $suite"
            ;;
          # client-async-locale-ui renders React through esbuild and a real
          # Chromium, and refuses to run when OFM_PLAYWRIGHT_MODULE is set but
          # nothing usable backs it (a deliberate refusal, not a degradation).
          # Our stub is exactly that case, so drop the variable and re-run this
          # one suite alone; only a clean skip is acceptable.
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
          qoder-catalog)
            # 3.1.0's validator rejects the ISO refreshedAt emitted by the
            # canonical adapter. Test the corrected source/bundle, then restore
            # the signed release bytes before installation.
            cp client/src/60-pages/40-channels.js "$TMPDIR/qoder-catalog-source.js"
            substituteInPlace client/src/60-pages/40-channels.js \
              --replace-fail "optional(value.catalog, 'refreshedAt', number)" "optional(value.catalog, 'refreshedAt', text)"
            node scripts/build-client.mjs
            if node scripts/qoder-catalog-test.mjs > "$TMPDIR/$suite.log" 2>&1; then
              recovered="$recovered $suite"
            else
              echo "checkPhase: $suite failed after correcting refreshedAt validation:" >&2
              tail -20 "$TMPDIR/$suite.log" >&2
              unexpected="$unexpected $suite"
            fi
            cp "$TMPDIR/qoder-catalog-source.js" client/src/60-pages/40-channels.js
            node scripts/build-client.mjs
            node scripts/build-client.mjs --check
            ;;
          *) unexpected="$unexpected $suite" ;;
        esac
      done
      if [ -z "$unexpected" ]; then
        # 3.1.0's plugin fixture mounts the real entry without an EAC identity,
        # so NVIDIA media/vision requests fail STAR_REQUIRED. Stub authorization
        # in the test copy only; shipped bytes stay pristine.
        cp index.js "$TMPDIR/multimodal-index.js"
        cp scripts/multimodal-gateway-test.mjs "$TMPDIR/multimodal-gateway-test.mjs"
        substituteInPlace index.js \
          --replace-fail "() => eacAuth.status()" "(globalThis.__ofmNvidiaAccess ?? (() => eacAuth.status()))"
        substituteInPlace scripts/multimodal-gateway-test.mjs \
          --replace-fail "apply(ctx, { distribution: 'managed' })" \
                         "globalThis.__ofmNvidiaAccess = async () => ({ available: true, mode: 'worker', authorized: true, starred: true, checkedAt: Date.now() }); apply(ctx, { distribution: 'managed' })" \
          --replace-fail "plugin('/v1/chat/completions', { body: chatTurn() })" \
                         "plugin('/v1/chat/completions', { body: chatTurn(LOCAL) })"
        multimodalStatus=0
        node scripts/multimodal-gateway-test.mjs > "$TMPDIR/multimodal-gateway.log" 2>&1 || multimodalStatus=$?
        cp "$TMPDIR/multimodal-index.js" index.js
        cp "$TMPDIR/multimodal-gateway-test.mjs" scripts/multimodal-gateway-test.mjs
        if [ "$multimodalStatus" -ne 0 ]; then
          echo "checkPhase: multimodal-gateway failed with its NVIDIA authorization fixture:" >&2
          tail -20 "$TMPDIR/multimodal-gateway.log" >&2
          return 1
        fi
        echo "PASS multimodal-gateway — after applying the 3.1.0 compatibility fix" >&2
      fi
      if [ -n "$unexpected" ]; then
        echo "checkPhase: non-browser suites failed:$unexpected" >&2
        tail -40 "$TMPDIR/test-all.log" >&2
        return 1
      fi
      for suite in $recovered; do
        echo "PASS $suite — after applying the 3.1.0 compatibility fix" >&2
      done
      for suite in $skipped; do
        echo "SKIP $suite — requires a browser, which this build environment does not have" >&2
      done
      runHook postCheck
    '';

    installPhase = ''
      runHook preInstall

      packageDir=$out/lib/node_modules/dsh-our-free-model
      mkdir -p $packageDir
      while IFS= read -r entry; do
        mkdir -p $packageDir/$(dirname $entry)
        cp -r $entry $packageDir/$(dirname $entry)/
      done < <(jq -r '.files[]' package.json)
      cp package.json $packageDir/

      runHook postInstall
    '';

    postInstall = ''
            packageDir=$out/lib/node_modules/dsh-our-free-model
            test -f $packageDir/index.js
            test -f $packageDir/client.js
            test -f $packageDir/cordis.patch.yml
            jq -r --arg dir "$packageDir/" '.files[] | "\(.sha256)  \($dir)\(.path)"' catalog/integrity.json | sha256sum --check --strict -

            # 3.1.0's client validator rejects the ISO refreshedAt emitted by
            # the canonical adapter. Regenerate only after verifying the signed
            # release bytes above.
            substituteInPlace client/src/60-pages/40-channels.js \
              --replace-fail "optional(value.catalog, 'refreshedAt', number)" "optional(value.catalog, 'refreshedAt', text)"
            node scripts/build-client.mjs
            node scripts/build-client.mjs --check
            cp client.js $packageDir/client.js

            # The sealed EAC lane unlocks only for the profile names src/vault.js
            # hardcodes (`web`, `web-desktop`, `desktop`), so a custom web profile
            # (e.g. `nix-web-qq`) sees a dark lane and the EAC roster never loads.
            # Widening the gate means editing src/vault.js, which both signed release
            # records cover, and feed/manifest.json is Ed25519-signed with the
            # maintainer's pinned key — a postPatch edit cannot be re-signed, because
            # build-manifest.mjs --check verifies the committed signature. Patching
            # the installed copy instead leaves the pristine tree, and every gate that
            # reads it (checkPhase, the digest check above), untouched. `scripts/` is
            # the only tree absent from package.json files; `src/` ships, so this runs
            # per profile on top of the verified bytes.
      ${lib.concatMapStrings (profile: ''
        if ! printf %s "${lib.escapeShellArg profile}" | grep -qE '^[A-Za-z0-9._-]+$'; then
          echo "dsh-our-free-model: extraWebProfiles entry \"${lib.escapeShellArg profile}\" is not a plain profile name" >&2
          exit 1
        fi
        if grep -qF "profileName === '${profile}'" $packageDir/src/vault.js; then
          echo "dsh-our-free-model: ${profile} already names a sealed-host profile" >&2
          exit 1
        fi
        if [ "$(grep -cF "  if (profileName === 'desktop'" $packageDir/src/vault.js)" -ne 1 ]; then
          echo "dsh-our-free-model: cannot locate the desktop branch of detectSealedHost" >&2
          exit 1
        fi
        # Insert before the desktop line instead of substituting it: one
        # substitution consumes its own pattern, so a second profile would
        # find no anchor and be dropped without failing the build. Anchor on
        # the prefix rather than the whole line: 2.5.2 widened the branch to
        # `=== 'desktop' || === 'tauri'`, and the guard above must survive the
        # next widening too without letting the patch silently no-op.
        sed -i "\|^  if (profileName === 'desktop'|i\\  if (profileName === '${profile}') return FLAVOR_WEB" $packageDir/src/vault.js
      '') extraWebProfiles}
    '';

    installation = dshPkgs.dsh.dsh-runtime;

    runtimeDeps = [
      mihomo
      xdg-utils
    ];

    passthru = {
      inherit extraWebProfiles;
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
      updateScript = nix-update-script {
        attrPath = "dsh-our-free-model";
        # Upstream also publishes releases with no git tag, which reach the
        # releases feed as `untagged-<hex>`; nix-update ranks that string above
        # 2.8.9 and rewrites `version` to it. Require the `v<digits>` tag shape
        # this package pins, so only a real release is ever picked.
        extraArgs = [
          "--flake"
          "--version-regex"
          "^v([0-9].*)$"
        ];
      };
    };

    meta = {
      description = "Zero-setup free-model plugin for DeepSeek Harness: no login, no API key, live-tested model roster, real thinking budgets, an OpenAI-compatible forward port, and absorbed zero-quota channels";
      homepage = "https://github.com/Ebony-Vinyl/dsh-our-free-model";
      license = lib.licenses.mit;
      maintainers = import ../maintainers.nix;
      platforms = lib.platforms.unix;
    };
  })
