# Shared builder for the CodeArts ACP proxies. Both editions ship the same
# kernel, so one Go source serves them; a build differs only in the vendor CLI
# it execs and therefore in its own binary name. The name has to match the
# process WebMux sees, which is why each edition gets a real ELF instead of a
# shell wrapper: a wrapper execs the same binary under a different name, and
# processExecutables would no longer match the chat's direct child.
{
  lib,
  buildGoModule,
  versionCheckHook,
}:
{
  pname,
  vendor,
}:
buildGoModule (finalAttrs: {
  inherit pname;

  version = "1.0.0";

  __structuredAttrs = true;
  strictDeps = true;

  src = ./.;

  vendorHash = null;

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
    "-X main.defaultRealBinary=${lib.getExe vendor}"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    go test -race ./...
    runHook postCheck
  '';

  # `go build` names the binary after the source directory, so an edition that
  # is not the source's own name has to rename it here. The name must be final
  # before installCheck runs: WebMux matches the chat's direct child by it.
  postInstall = ''
    if [ ${pname} != codearts-acp-proxy ]; then
      mv $out/bin/codearts-acp-proxy $out/bin/${pname}
    fi
  '';

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--acp-proxy-version";

  postInstallCheck = ''
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n')" = ${pname}
    test -f $out/bin/${pname}
    test ! -L $out/bin/${pname}
    test ! -e $out/libexec
    test "$(od -An -tx1 -N4 $out/bin/${pname} | tr -d ' \n')" = 7f454c46
    test "$(env -u CODEARTS_ACP_REAL $out/bin/${pname} --acp-proxy-version)" = ${finalAttrs.version}
    # --version is the vendor CLI, which creates its data directory under
    # $HOME before printing; the sandbox home is not writable.
    test "$(env -u CODEARTS_ACP_REAL HOME=$(mktemp -d) $out/bin/${pname} --version)" = ${vendor.version}
  '';

  passthru = {
    inherit vendor;
    aiProvenance = [
      {
        agent = "dsh";
        model = "deepseek-v4.1-flash-free";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Per-chat ACP proxy for CodeArts that isolates kernel settings and exposes the sandbox and permission options ACP omits";
    homepage = "https://github.com/DataEraserC/nur-packages";
    license = lib.licenses.mit;
    mainProgram = pname;
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
