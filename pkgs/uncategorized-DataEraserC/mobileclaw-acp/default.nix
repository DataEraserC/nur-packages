{
  lib,
  buildGoModule,
  martty,
  mobileclaw,
  mobileclaw-engine,
  versionCheckHook,
}:
buildGoModule (finalAttrs: {
  pname = "mobileclaw-acp";
  inherit (mobileclaw) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = ./.;

  vendorHash = "sha256-xGPzODAJOls8RyyYdoEbPqz63i4oex41QsF1HNpmWAc=";

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
    "-X main.clientVersion=${mobileclaw.version}"
    "-X main.defaultEngine=${mobileclaw-engine}/libexec/engine/bin"
    "-X main.defaultMartty=${lib.getExe martty}"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    go test -race ./...
    runHook postCheck
  '';

  postInstall = ''
    ln -s mobileclaw-acp $out/bin/mobileclaw-acp-resume
  '';

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--acp-proxy-version";

  postInstallCheck = ''
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)" = "$(printf '%s\n' mobileclaw-acp mobileclaw-acp-resume | sort)"
    test -L $out/bin/mobileclaw-acp-resume
    test "$(readlink $out/bin/mobileclaw-acp-resume)" = mobileclaw-acp
    test "$(od -An -tx1 -N4 $out/bin/mobileclaw-acp | tr -d ' \n')" = 7f454c46
    test "$(env -u MOBILECLAW_ACP_ENGINE_DIR -u MOBILECLAW_ACP_MARTTY $out/bin/mobileclaw-acp --version)" = "mobileclaw-acp ${finalAttrs.version}"
  '';

  passthru = {
    inherit martty mobileclaw mobileclaw-engine;
    aiProvenance = [
      {
        agent = "zcode";
        model = "glm-5.3-flash";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "ACP bridge and terminal client for the MobileClaw agent engine";
    homepage = "https://ecloud.10086.cn/portal/product/hotCase";
    license = lib.licenses.mit;
    mainProgram = "mobileclaw-acp";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
