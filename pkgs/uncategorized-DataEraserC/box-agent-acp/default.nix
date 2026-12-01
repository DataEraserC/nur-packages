{
  lib,
  buildGoModule,
  box-agent,
  martty,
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
    "-X main.defaultMartty=${lib.getExe martty}"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    go test -race ./...
    runHook postCheck
  '';

  postInstall = ''
    ln -s box-agent-acp $out/bin/box-agent-acp-resume
  '';

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--acp-proxy-version";

  postInstallCheck = ''
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)" = "$(printf '%s\n' box-agent-acp box-agent-acp-resume | sort)"
    test -L $out/bin/box-agent-acp-resume
    test "$(readlink $out/bin/box-agent-acp-resume)" = box-agent-acp
    test "$(od -An -tx1 -N4 $out/bin/box-agent-acp | tr -d ' \n')" = 7f454c46
    test "$(env -u BOX_AGENT_ACP_REAL -u BOX_AGENT_ACP_MARTTY $out/bin/box-agent-acp --version)" = "box-agent-acp ${finalAttrs.version}"
  '';

  passthru = {
    inherit box-agent martty;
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
