{
  lib,
  cmake,
  fetchFromGitHub,
  nix-update-script,
  oniguruma,
  pkg-config,
  python3,
  rustPlatform,
  versionCheckHook,
}:
rustPlatform.buildRustPackage (finalAttrs: {
  pname = "anymd";
  version = "8.5.19";

  src = fetchFromGitHub {
    owner = "SylphxAI";
    repo = "anymd";
    tag = "v${finalAttrs.version}";
    hash = "sha256-5UCixXSNu2pGY0Tj2JYM0jVbmID8wki5ANSBWOTvPKQ=";
  };
  __structuredAttrs = true;
  strictDeps = true;

  cargoHash = "sha256-EsaOav5iqgkZjMSZwHwrOpyHrXF/CrUKCfaIbuefKT8=";

  nativeBuildInputs = [
    cmake
    pkg-config
  ];

  buildInputs = [ oniguruma ];

  nativeCheckInputs = [ python3 ];

  nativeInstallCheckInputs = [ versionCheckHook ];
  doInstallCheck = true;

  passthru = {
    updateScript = nix-update-script { };
    aiProvenance = [
      {
        agent = "dsh";
        involvement = "authored";
      }
    ];
  };

  meta = {
    changelog = "https://github.com/SylphxAI/anymd/blob/v${finalAttrs.version}/CHANGELOG.md";
    description = "Convert any file to clean Markdown for AI agents, as a CLI and MCP server";
    homepage = "https://github.com/SylphxAI/anymd";
    license = lib.licenses.mit;
    mainProgram = "anymd";
    maintainers = import ../maintainers.nix;
  };
})
