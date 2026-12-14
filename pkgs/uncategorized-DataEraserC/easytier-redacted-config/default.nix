# EasyTier with `easytier-cli node config` redacted.
#
# The management RPC portal authenticates clients by source address only, so
# every local user reaches it over loopback and can read `network_secret`
# through `easytier-cli node config`. Upstream already implements
# `dump_redacted()` and uses it for the startup log; only this reply keeps the
# plain config. Recommended over plain `easytier` wherever the RPC portal is
# reachable by users who must not hold the network secret.
{
  pkgs,
}:
# `pkgs` rather than a named argument: the package set puts its own attributes
# on top of `pkgs`, so a bare `easytier` would resolve to this very override.
pkgs.easytier.overrideAttrs (old: {
  patches = (old.patches or [ ]) ++ [ ./redact-node-config.patch ];

  passthru = (old.passthru or { }) // {
    # Drop nixpkgs' update script: it points at nixpkgs' own package.nix in
    # the read-only store, so running it fails with PermissionError. Version
    # and src follow the nixpkgs `easytier` package through flake.lock.
    updateScript = null;
    ownPackage = true;
    aiProvenance = [
      {
        agent = "opencode";
        model = "deepseek-v4.1-flash-free";
        involvement = "authored";
      }
    ];
  };

  meta = (old.meta or { }) // {
    maintainers = (old.meta.maintainers or [ ]) ++ (import ../maintainers.nix);
  };
})
