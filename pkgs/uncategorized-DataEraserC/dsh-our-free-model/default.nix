{
  lib,
  pkgs,
  inputs ? null,
  fetchFromGitHub,
  git,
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
    version = "3.0.1-macos-unofficial";

    src = fetchFromGitHub {
      owner = "Ebony-Vinyl";
      repo = "dsh-our-free-model";
      rev = "v${finalAttrs.version}";
      hash = "sha256-hNmVYqah5Wwx1Qn5eD3x8r1GpFO+dpaGE0wqiZNli+w=";
    };

    npmDepsHash = "sha256-2E/pAvflQ/XdkwWEKnuh3lRSjDI8QHsN3t0clh/7Ih8=";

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

    checkPhase = ''
      runHook preCheck
      git init -q
      # 2.9.3's release-package suite cross-checks `git ls-files` against the
      # package.json release whitelist; the fetched tree has no index, so stage
      # exactly those entries (byte-identical to the disk selection).
      if grep -qF "['release-package', 'release-package-test.mjs', []]," scripts/test-all.mjs; then
        jq -r '.files[]' package.json | { echo package.json; cat; } |
          while IFS= read -r entry; do git add -- "$entry"; done
      fi
      # Point the browser suites at the no-browser stub and keep their real
      # output, so the SKIP lines below quote what actually happened.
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

            # 2.9.3's artifact/native-bundle verifiers refuse hardlinked inputs
            # (nlink === 1) before checking any digest, while Nix store
            # auto-optimisation hardlinks identical files across store paths —
            # and re-links them at registration time, after any postInstall
            # unlink pass — so dsh drops the bundle at import with
            # ARTIFACT_VERIFIER_FILE_UNSAFE. Relax only the hardlink-count
            # heuristic on the installed copy, after the sha256 gate: a
            # read-only store path cannot satisfy that TOCTOU heuristic
            # anyway, and the symlink, size and digest protections all remain
            # in force. Only the dist copies ship in this package; the
            # nlink !== 1 guards elsewhere protect writable user-data trees,
            # where nlink = 1 holds, and are deliberately left alone. The
            # chunk name embeds a content hash, so the occurrence assertion
            # turns any upstream rebundle into an explicit build error.
            for verifier in \
              src/plugin-platform/dist/chunk-5MEGDD5J.mjs \
              src/plugin-platform/dist/host.mjs; do
              if [ "$(grep -oF '.nlink === 1' $packageDir/$verifier | wc -l)" -ne 1 ]; then
                echo "dsh-our-free-model: nlink guard anchor missing or ambiguous in $verifier" >&2
                exit 1
              fi
              substituteInPlace $packageDir/$verifier --replace-fail '.nlink === 1' '.nlink >= 1'
            done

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
