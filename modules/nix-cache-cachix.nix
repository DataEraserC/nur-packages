_:
let
  meta = import ../helpers/meta.nix;
in
{
  key = "dataeraserc-nur-packages-nix-cache-cachix";
  config = {
    nix.settings.substituters = [ meta.cachixUrl ];
    nix.settings.trusted-substituters = [ meta.cachixUrl ];
    nix.settings.trusted-public-keys = [ meta.cachixPublicKey ];
  };
}
