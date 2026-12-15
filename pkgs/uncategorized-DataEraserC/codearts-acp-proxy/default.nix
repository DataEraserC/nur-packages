{
  lib,
  buildGoModule,
  codearts-acp,
  versionCheckHook,
}:
import ./build.nix { inherit lib buildGoModule versionCheckHook; } {
  pname = "codearts-acp-proxy";
  vendor = codearts-acp;
}
