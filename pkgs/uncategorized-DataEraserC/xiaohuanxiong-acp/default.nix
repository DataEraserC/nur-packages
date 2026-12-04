{
  lib,
  buildGoModule,
  martty,
  versionCheckHook,
  box-agent-sandbox,
  xiaohuanxiong,
  xiaohuanxiong-box-agent,
}:
buildGoModule (finalAttrs: {
  pname = "xiaohuanxiong-acp";
  inherit (xiaohuanxiong) version;

  __structuredAttrs = true;
  strictDeps = true;

  src = ./.;

  vendorHash = "sha256-xGPzODAJOls8RyyYdoEbPqz63i4oex41QsF1HNpmWAc=";

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${finalAttrs.version}"
    "-X main.defaultBoxAgent=${xiaohuanxiong-box-agent}/libexec/box-agent-runtime/bin/box-agent-acp"
    "-X main.defaultMartty=${lib.getExe martty}"
    # Box-Agent's host contract: the managed Python execute_code runs in,
    # and for the frozen runtime a login shell that undoes the vendor
    # bootloader's LD_LIBRARY_PATH leak.
    "-X main.defaultSandboxPython=${box-agent-sandbox}/bin/python"
    "-X main.defaultShell=${box-agent-sandbox}/bin/bash"
  ];

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    go test -race ./...
    runHook postCheck
  '';

  postInstall = ''
    ln -s xiaohuanxiong-acp $out/bin/xiaohuanxiong-acp-resume
  '';

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;
  versionCheckProgramArg = "--acp-proxy-version";

  postInstallCheck = ''
    test "$(find $out/bin -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)" = "$(printf '%s\n' xiaohuanxiong-acp xiaohuanxiong-acp-resume | sort)"
    test -L $out/bin/xiaohuanxiong-acp-resume
    test "$(readlink $out/bin/xiaohuanxiong-acp-resume)" = xiaohuanxiong-acp
    test "$(od -An -tx1 -N4 $out/bin/xiaohuanxiong-acp | tr -d ' \n')" = 7f454c46
    # The sandbox interpreter must carry the modules execute_code probes for.
    ${box-agent-sandbox}/bin/python -c 'import ipykernel_launcher, numpy, pandas, sklearn, pypdf'
    # The vendor bootloader leaks its bundle directory onto every child's
    # LD_LIBRARY_PATH; the interpreter and the shell must survive it.
    test "$(LD_LIBRARY_PATH=${xiaohuanxiong-box-agent}/libexec/box-agent-runtime/bin/_internal ${box-agent-sandbox}/bin/python -c 'import ipykernel_launcher, numpy, pandas, sklearn, pypdf; print(1)')" = 1
    test "$(LD_LIBRARY_PATH=${xiaohuanxiong-box-agent}/libexec/box-agent-runtime/bin/_internal ${box-agent-sandbox}/bin/bash -c 'echo shell-ok')" = shell-ok
    test "$(env -u XIAOHUANXIONG_ACP_REAL -u XIAOHUANXIONG_ACP_MARTTY $out/bin/xiaohuanxiong-acp --version)" = "xiaohuanxiong-acp ${finalAttrs.version}"
  '';

  passthru = {
    inherit
      martty
      xiaohuanxiong
      xiaohuanxiong-box-agent
      box-agent-sandbox
      ;
    aiProvenance = [
      {
        agent = "zcode";
        model = "glm-5.4";
        involvement = "assisted";
      }
    ];
  };

  meta = {
    description = "ACP bridge and terminal client for the Raccoon Work agent";
    homepage = "https://xiaohuanxiong.com/";
    license = lib.licenses.mit;
    mainProgram = "xiaohuanxiong-acp";
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    maintainers = import ../maintainers.nix;
  };
})
