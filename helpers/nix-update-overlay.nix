# Applied to every `nix-update` the auto-update run uses: both the update
# scripts baked from this package set and the `<nixpkgs>` seen by update
# scripts that spawn `nix-shell -p nix-update` themselves.
#
# nix-update 1.16.0 evaluates `--flake` packages through the store copy that
# `nix flake metadata --json` reports. Nix 2.35.5+ only keeps the copy of a
# dirty git tree for the lifetime of that command, so the follow-up evaluation
# fails with
#   error: opening file "/nix/store/<hash>-source": No such file or directory
# which broke every `dsh-*` update. Evaluate the working tree instead, like
# nix-update did before that copy was introduced.
#
# deepseek-harness' buildDshBundle wraps the bundle derivation and re-exports
# `version` at the top level and `src` through passthru, so
# `unsafeGetAttrPos` reports the position in the input's
# lib/mk-dsh-bundle.nix rather than in this repository.
# sanitizePositions then throws
#   error: /nix/store/<input>-source/lib/mk-dsh-bundle.nix is not in /nix/store/<repo>-source
# and every dsh-* update fails before any version check. When the real
# attribute position is outside the flake, fall back to meta.position, which
# points at the package's own default.nix.
final: prev: {
  nix-update = prev.nix-update.overrideAttrs (old: {
    postPatch = (old.postPatch or "") + ''
      substituteInPlace nix_update/options.py --replace-fail \
        'return get_flake_store_path(self.import_path)' \
        'return None  # store copy of a dirty tree is deleted before use'
      substituteInPlace nix_update/eval.nix --replace-fail \
        '  raw_version_position = sanitizePosition (builtins.unsafeGetAttrPos "version" pkg);' \
        '  raw_version_position = (let p = builtins.unsafeGetAttrPos "version" pkg; in if p == null then null else let r = builtins.tryEval (builtins.deepSeq (sanitizePosition p).file (sanitizePosition p)); in if r.success then r.value else sanitizePosition (positionFromMeta pkg));'
      substituteInPlace nix_update/eval.nix --replace-fail \
        '      sanitizePosition (builtins.unsafeGetAttrPos "src" pkg)' \
        '      (let s = sanitizePosition (builtins.unsafeGetAttrPos "src" pkg); r = builtins.tryEval (builtins.deepSeq s.file s); in if r.success then r.value else sanitizePosition (positionFromMeta pkg))'
      # nix-update >= 1.17 expects Position.file/line/column, but
      # positionFromMeta only builds file/line. Add the missing column so the
      # meta.position fallback above returns a valid Position.
      substituteInPlace nix_update/eval.nix --replace-fail \
        '      line = builtins.fromJSON (builtins.elemAt parts 1);' \
        '      line = builtins.fromJSON (builtins.elemAt parts 1);
      column = 0;'
    '';
  });
}
