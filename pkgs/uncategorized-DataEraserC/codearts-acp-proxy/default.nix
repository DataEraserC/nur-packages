{
  lib,
  buildGoModule,
  codearts-acp,
  versionCheckHook,
}:
buildGoModule (finalAttrs: {
  pname = "codearts-acp-proxy";
  version = "1.0.0";

  __structuredAttrs = true;
  strictDeps = true;

  src = ./.;

  vendorHash = null;

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
    "-X main.defaultRealBinary=${lib.getExe codearts-acp}"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    go test -race ./...
    runHook postCheck
  '';

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--acp-proxy-version";

  postInstallCheck = ''
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n')" = codearts-acp-proxy
    test -f $out/bin/codearts-acp-proxy
    test ! -L $out/bin/codearts-acp-proxy
    test ! -e $out/libexec
    test "$(od -An -tx1 -N4 $out/bin/codearts-acp-proxy | tr -d ' \n')" = 7f454c46
    test "$(env -u CODEARTS_ACP_REAL $out/bin/codearts-acp-proxy --acp-proxy-version)" = ${finalAttrs.version}
    # --version is the vendor CLI, which creates its data directory under
    # $HOME before printing; the sandbox home is not writable.
    test "$(env -u CODEARTS_ACP_REAL HOME=$(mktemp -d) $out/bin/codearts-acp-proxy --version)" = ${codearts-acp.version}
  '';

  passthru = {
    inherit codearts-acp;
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
    mainProgram = "codearts-acp-proxy";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
