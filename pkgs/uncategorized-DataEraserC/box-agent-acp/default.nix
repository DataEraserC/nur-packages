{
  lib,
  buildGoModule,
  box-agent,
  versionCheckHook,
}:
buildGoModule (finalAttrs: {
  pname = "box-agent-acp";
  version = "1.0.0-unstable-2026-11-30";

  __structuredAttrs = true;
  strictDeps = true;

  src = ./.;

  vendorHash = "sha256-xGPzODAJOls8RyyYdoEbPqz63i4oex41QsF1HNpmWAc=";

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
    "-X main.defaultBoxAgent=${lib.getExe box-agent}"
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
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)" = "box-agent-acp"
    test "$(od -An -tx1 -N4 $out/bin/box-agent-acp | tr -d ' \n')" = 7f454c46
    test "$(env -u BOX_AGENT_ACP_REAL $out/bin/box-agent-acp --version)" = "box-agent-acp ${finalAttrs.version}"
  '';

  passthru = {
    inherit box-agent;
  };

  meta = {
    description = "Headless ACP bridge and login wrapper for the open-source Box-Agent";
    homepage = "https://github.com/Raccoon-Office/Box-Agent";
    license = lib.licenses.mit;
    mainProgram = "box-agent-acp";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
