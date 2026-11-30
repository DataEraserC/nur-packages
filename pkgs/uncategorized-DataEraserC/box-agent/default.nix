{
  lib,
  python3Packages,
  fetchFromGitHub,
  fetchPypi,
  nix-update-script,
}:
let
  # Upstream pins these exactly; nixpkgs has newer, API-incompatible releases.
  mcp_1_19 = python3Packages.mcp.overrideAttrs (o: {
    version = "1.19.0";
    propagatedBuildInputs = o.propagatedBuildInputs ++ [
      python3Packages.httpx-sse
      python3Packages.pydantic-settings
    ];
    # Nixpkgs' test suites target newer releases; import check is authoritative here.
    doCheck = false;
    doInstallCheck = false;
    src = fetchPypi {
      pname = "mcp";
      version = "1.19.0";
      hash = "sha256-IT3g081j9xvAj/6cyNRAnMh6z/04P2GV0s4EV8AhtcE=";
    };
  });
  openai_2_8 = python3Packages.openai.overrideAttrs (o: {
    version = "2.8.0";
    nativeBuildInputs = o.nativeBuildInputs ++ [ python3Packages.hatch-fancy-pypi-readme ];
    propagatedBuildInputs = o.propagatedBuildInputs ++ [
      python3Packages.distro
      python3Packages.tqdm
    ];
    postPatch = "sed -i 's/hatchling==1.26.3/hatchling/' pyproject.toml";
    # Nixpkgs' test suites target newer releases; import check is authoritative here.
    doCheck = false;
    doInstallCheck = false;
    src = fetchPypi {
      pname = "openai";
      version = "2.8.0";
      hash = "sha256-SFGQj21vysvUe6ZZxawIT3clt1K2v6HpSLb7/BEaa60=";
    };
  });
  websockets_15 = python3Packages.websockets.overrideAttrs (o: {
    version = "15.0.1";
    # Nixpkgs' test patch expects files absent from the 15.x sdist; import check suffices.
    doCheck = false;
    doInstallCheck = false;
    src = fetchPypi {
      pname = "websockets";
      version = "15.0.1";
      hash = "sha256-glRN4CB2uvugOM4FXuZBLWjaE6tH8MYMq4JzRt6Cje4=";
    };
  });
in
python3Packages.buildPythonApplication (finalAttrs: {
  pname = "box-agent";
  version = "1.0.0-unstable-2026-11-30";

  pyproject = true;

  src = fetchFromGitHub {
    owner = "Raccoon-Office";
    repo = "Box-Agent";
    rev = "f1eb32d93b6503ecdf5c13f901d678b736ae8a49";
    hash = "sha256-guvuOt8uqeKQHPuihlsODVKJG29fp33ffLBilO0raV0=";
  };

  __structuredAttrs = true;
  strictDeps = true;

  build-system = [ python3Packages.setuptools ];

  dependencies = with python3Packages; [
    cryptography
    pydantic
    jsonschema
    pyyaml
    httpx
    h2
    socksio
    mcp_1_19
    requests
    tiktoken
    prompt-toolkit
    anthropic
    openai_2_8
    agent-client-protocol
    jupyter-client
    ipykernel
    pillow
    websockets_15
  ];

  # The packaged desktop runtime is a Nuitka binary; this is the source build.
  pythonImportsCheck = [ "box_agent" ];

  passthru.updateScript = nix-update-script { extraArgs = [ "--version=unstable" ]; };

  meta = {
    description = "AI agent framework with ACP stdio server, Jupyter sandbox and MCP tools";
    homepage = "https://github.com/Raccoon-Office/Box-Agent";
    license = lib.licenses.mit;
    mainProgram = "box-agent-acp";
    maintainers = import ../maintainers.nix;
    platforms = lib.platforms.linux;
  };
})
