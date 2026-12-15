{
  lib,
  buildGoModule,
  codearts-intl-acp,
  versionCheckHook,
}:
import ../codearts-acp-proxy/build.nix { inherit lib buildGoModule versionCheckHook; } {
  pname = "codearts-intl-acp-proxy";
  vendor = codearts-intl-acp;
}
