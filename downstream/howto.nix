{
  writeTextFile,
  lib,
  _meta,
}:
writeTextFile rec {
  name = "00000-howto";
  derivationArgs.__structuredAttrs = true;
  derivationArgs.strictDeps = true;
  text = ''
    This repository has a binary cache for its own packages. Use the following settings to access it:

    nix.settings.substituters = [ "${_meta.cachixUrl}" ];
    nix.settings.trusted-public-keys = [ "${_meta.cachixPublicKey}" ];

    Or, use variables from this repository in case I change them:

    nix.settings.substituters = [ inputs.nur-DataEraserC.meta.cachixUrl ];
    nix.settings.trusted-public-keys = [ inputs.nur-DataEraserC.meta.cachixPublicKey ];
  '';
  meta = {
    maintainers = with lib.maintainers; [ xddxdd ];
    description = text;
    homepage = "https://github.com/DataEraserC/nur-packages";
    license = lib.licenses.unlicense;
  };
}
