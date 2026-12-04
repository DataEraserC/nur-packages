# The runtime a Box-Agent host has to supply. The runtime's manifest declares
# "external_python_sandbox": true and its desktop client hands it a standalone
# Python through BOX_AGENT_SANDBOX_PYTHON; the ACP bridges are that host here.
#
#   bin/python - interpreter for execute_code's kernel
#   bin/bash   - login shell for sessions of the frozen vendor runtime
{
  lib,
  stdenv,
  python3,
  replaceVars,
}:
let
  # SandboxEnvironment._REQUIRED_MODULES in Box-Agent: the runtime probes each
  # one in the host Python and pip-installs whatever is missing.
  python = python3.withPackages (
    ps: with ps; [
      ipykernel
      pandas
      numpy
      matplotlib
      seaborn
      requests
      openpyxl
      xlrd
      scikit-learn
      python-docx
      pypdf
      pdfplumber
      reportlab
      python-pptx
      beautifulsoup4
      lxml
      pillow
      pyyaml
      python-dateutil
      chardet
      pip
    ]
  );
  substitutions = {
    python = "${python}/bin/python";
    cxxRuntime = "${stdenv.cc.cc.lib}/lib";
  };
in
stdenv.mkDerivation {
  pname = "box-agent-sandbox";
  version = "1.0.0";

  src = ./.;

  __structuredAttrs = true;
  strictDeps = true;

  installPhase = ''
    runHook preInstall

    install -Dm755 ${replaceVars ./python-shim.py.in substitutions} $out/bin/python
    install -Dm755 ${replaceVars ./bash-shim.py.in { inherit (substitutions) python; }} $out/bin/bash

    runHook postInstall
  '';

  doInstallCheck = true;
  installCheckPhase = ''
    runHook preInstallCheck

    $out/bin/python -c 'import ipykernel_launcher, numpy, pandas, sklearn, pypdf'
    test "$($out/bin/bash -c 'echo shell-ok')" = shell-ok

    runHook postInstallCheck
  '';

  passthru = {
    inherit python;
    aiProvenance = [
      {
        agent = "zcode";
        model = "glm-5.4";
        involvement = "authored";
      }
    ];
  };

  meta = {
    description = "Managed Python and login shell the Box-Agent runtime expects from its host";
    homepage = "https://github.com/DataEraserC/nur-packages";
    license = lib.licenses.mit;
    mainProgram = "python";
    maintainers = import ../maintainers.nix;
    platforms = lib.platforms.linux;
  };
}
