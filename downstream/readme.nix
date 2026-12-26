{
  writeTextFile,
  callPackage,
  lib,
  _meta,
  _packages,
}:
let
  inherit (callPackage ../helpers/flatten-pkgs.nix { })
    isDerivation
    isHiddenName
    isTargetPlatform'
    flattenPkgs'
    ;

  allPlatforms = [
    "x86_64-linux"
    "aarch64-linux"
  ];

  escapeTableCell = lib.replaceStrings [ "|" "\n" "\r" ] [ "\\|" " " " " ];

  packageList =
    prefix: ps:
    let
      packageToMeta = n: v: rec {
        path = n;
        pname = v.pname or v.name or n;
        version = v.version or "";
        description = v.meta.description or "";
        broken = v.meta.broken or false;
        platforms = v.meta.platforms or [ ];
        url = v.meta.homepage or null;

        supportAllPlatforms = builtins.foldl' (a: b: a && b) true (
          builtins.map (p: isTargetPlatform' p v) allPlatforms
        );
        platformTags = lib.flatten (
          builtins.map (p: if isTargetPlatform' p v then [ p ] else [ ]) allPlatforms
        );
        tags = (lib.optional broken "Broken") ++ (lib.optionals (!supportAllPlatforms) platformTags);
      };
      metaToString =
        v:
        "| ${lib.concatMapStringsSep " " (v: "`${v}`") v.tags} | `${escapeTableCell v.path}` | ${
          if v.url != null then "[${escapeTableCell v.pname}](${v.url})" else escapeTableCell v.pname
        } | ${escapeTableCell v.version} | ${escapeTableCell v.description} |";
      isBadPackage = p: builtins.elem "Deprecated" p.tags || builtins.elem "Broken" p.tags;

      packageList = lib.mapAttrsToList packageToMeta (flattenPkgs' prefix "." ps);
      goodPackageList = builtins.filter (p: !isBadPackage p) packageList;
      badPackageList = builtins.filter isBadPackage packageList;
    in
    builtins.map metaToString (goodPackageList ++ badPackageList);

  flatGroupPackageNames = lib.concatMap (
    n:
    let
      v = _packages.${n};
    in
    if (builtins.tryEval v).success && lib.isAttrs v && !(isDerivation v) then
      builtins.attrNames v
    else
      [ ]
  ) (builtins.attrNames _packages);

  packageSets = lib.filterAttrs (
    n: v:
    v != null
    && (builtins.tryEval v).success
    && !(isHiddenName n)
    && !(lib.isDerivation v)
    && packageList n v != [ ]
  ) _packages;

  packageSetOutput =
    name: path: v:
    let
      list = packageList path v;
    in
    ''
      <details>
      <summary>Package set: ${name} (${builtins.toString (builtins.length list)} packages)</summary>

      | State | Path | Name | Version | Description |
      | ----- | ---- | ---- | ------- | ----------- |
      ${builtins.concatStringsSep "\n" list}
      </details>
    '';

  topLevelPackages = lib.filterAttrs (
    n: v: (builtins.tryEval v).success && isDerivation v && !(builtins.elem n flatGroupPackageNames)
  ) _packages;

  uncategorizedOutput =
    if topLevelPackages == { } then "" else packageSetOutput "(Uncategorized)" "" topLevelPackages;

  packageSetsOutput = builtins.concatStringsSep "\n" (
    lib.mapAttrsToList (n: v: packageSetOutput n n v) packageSets
  );
in
writeTextFile {
  name = "README.md";
  derivationArgs.__structuredAttrs = true;
  derivationArgs.strictDeps = true;
  text = ''
    # DataEraserC's NUR Packages

    ![Build and cache own packages](https://github.com/DataEraserC/nur-packages/actions/workflows/dataeraserc-build-cache.yml/badge.svg)

    ## Warning

    This repository is a downstream fork of [xddxdd/nur-packages](https://github.com/xddxdd/nur-packages) for my own use. Packages under `uncategorized-DataEraserC` are maintained and customized by me. I do not ensure that they stay backwards compatible or functionally stable, nor do I accept any requests to tailor them for public use.

    Packages in all other categories are inherited from upstream. Refer to [xddxdd/nur-packages](https://github.com/xddxdd/nur-packages) for their maintenance and support.

    ## How to use

    ```nix
    # flake.nix
    {
      inputs = {
        nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
        nur-DataEraserC = {
          url = "github:DataEraserC/nur-packages";
          inputs.nixpkgs.follows = "nixpkgs";
        };
      };

      outputs = { self, nixpkgs, ... }@inputs: {
        nixosConfigurations.default = nixpkgs.lib.nixosSystem {
          system = "x86_64-linux";
          modules = [
            # Add packages from this repo
            inputs.nur-DataEraserC.nixosModules.setupOverlay

            # Setup QEMU userspace emulation that works with Docker
            inputs.nur-DataEraserC.nixosModules.qemu-user-static-binfmt

            # Binary cache (optional, see guide below)
            inputs.nur-DataEraserC.nixosModules.nix-cache-cachix
          ];
        };
      };
    }
    ```

    ## Binary Cache

    This repository automatically builds and pushes build artifacts for its own packages to the `dataeraserc` binary cache. You can use it to speed up your build.

    ```nix
    {
      nix.settings.substituters = [ "${_meta.cachixUrl}" ];
      nix.settings.trusted-public-keys = [ "${_meta.cachixPublicKey}" ];
    }
    ```

    Or, use variables from this repository in case I change them:

    ```nix
    {
      nix.settings.substituters = [ inputs.nur-DataEraserC.meta.cachixUrl ];
      nix.settings.trusted-public-keys = [ inputs.nur-DataEraserC.meta.cachixPublicKey ];
    }
    ```

    ## Packages

    ${uncategorizedOutput}

    ${packageSetsOutput}
  '';
  meta = {
    maintainers = with lib.maintainers; [ xddxdd ];
    description = "README.md for DataEraserC's NUR Repo";
    homepage = "https://github.com/DataEraserC/nur-packages";
    license = lib.licenses.unlicense;
  };
}
