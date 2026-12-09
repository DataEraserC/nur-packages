{
  lib,
  stdenv,
  fetchFromGitHub,
  fetchNpmDeps,
  npmHooks,
  git,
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
in
stdenv.mkDerivation (finalAttrs: {
  pname = "dsh-our-free-model-standalone";
  version = "3.0.1-macos-unofficial";

  src = fetchFromGitHub {
    owner = "Ebony-Vinyl";
    repo = "dsh-our-free-model";
    rev = "v${finalAttrs.version}";
    hash = "sha256-hNmVYqah5Wwx1Qn5eD3x8r1GpFO+dpaGE0wqiZNli+w=";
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
    hash = "sha256-2E/pAvflQ/XdkwWEKnuh3lRSjDI8QHsN3t0clh/7Ih8=";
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
        substituteInPlace scripts/test-all.mjs \
          --replace-fail "  ['legacy-upgrade', 'legacy-upgrade-test.mjs', mode === 'contributor' ? [] : ['--production']],
    " ""

        # 2.9.3 rewrote the sandbox-DNS assertion to a stub lookup with an
        # example.invalid host, so no real DNS runs and the offline relaxation
        # is no longer needed; apply it only while the old anchor exists.
        if grep -qF "resolveLoopbackBind('example.com'), /loopback/" scripts/forward-test.mjs; then
          substituteInPlace scripts/forward-test.mjs \
            --replace-fail "resolveLoopbackBind('example.com'), /loopback/" "resolveLoopbackBind('example.com'), /loopback|could not resolve/"
        fi
        substituteInPlace scripts/standalone-login-terminal-test.mjs \
          --replace-fail "/usr/bin/printf '%s" "printf '%s"
  '';

  doCheck = true;

  checkPhase = ''
    runHook preCheck
    git init -q
    # 2.9.3's release-package suite cross-checks `git ls-files` against the
    # package.json release whitelist; the fetched tree has no index, so stage
    # exactly those entries (120 files, byte-identical to the disk selection).
    if grep -qF "['release-package', 'release-package-test.mjs', []]," scripts/test-all.mjs; then
      jq -r '.files[]' package.json | { echo package.json; cat; } |
        while IFS= read -r entry; do git add -- "$entry"; done
    fi
    # Point the browser suites at the no-browser stub (see noBrowserPlaywright
    # above) and keep their real output, so the SKIP lines below quote what
    # actually happened.
    export OFM_PLAYWRIGHT_MODULE=${noBrowserPlaywright}
    suiteStatus=0
    node scripts/test-all.mjs 2>&1 | tee "$TMPDIR/test-all.log" || suiteStatus=$?
    if [ "$suiteStatus" -eq 0 ]; then
      runHook postCheck
      return 0
    fi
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
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall

    rm -rf .git node_modules
    packageDir=$out/lib/our-free-model-standalone
    mkdir -p $packageDir
    cp -r . $packageDir/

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

    # 2.9.3's artifact/native-bundle verifiers refuse hardlinked inputs
    # (nlink === 1) before checking any digest, while Nix store
    # auto-optimisation hardlinks identical files across store paths — and
    # re-links them at registration time, after any postInstall unlink pass —
    # so even `--help` died with ARTIFACT_VERIFIER_FILE_UNSAFE. Relax only the
    # hardlink-count heuristic on the installed copy, after the sha256 gate:
    # a read-only store path cannot satisfy that TOCTOU heuristic anyway, and
    # the symlink, size and digest protections all remain in force. The
    # pristine tree and every gate reading it stay untouched; none of these
    # four code files is hashed by the consumer lock (which covers data files
    # only). The nlink !== 1 guards elsewhere protect writable user-data
    # trees, where nlink = 1 holds, and are deliberately left alone. dist
    # chunk names embed a content hash, so the occurrence assertions turn any
    # upstream rebundle into an explicit build error instead of silent drift.
    for verifier in \
      src/plugin-platform/artifacts/index.mjs \
      src/plugin-platform/production-bundle.mjs \
      src/plugin-platform/dist/chunk-5MEGDD5J.mjs \
      src/plugin-platform/dist/host.mjs; do
      if [ "$(grep -oF '.nlink === 1' $packageDir/$verifier | wc -l)" -ne 1 ]; then
        echo "dsh-our-free-model-standalone: nlink guard anchor missing or ambiguous in $verifier" >&2
        exit 1
      fi
      substituteInPlace $packageDir/$verifier --replace-fail '.nlink === 1' '.nlink >= 1'
    done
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
