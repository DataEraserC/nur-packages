{
  ifNotNUR,
  inputs,
  loadPackages,
  callPackage,
  ...
}:
let
  packages = loadPackages ./. {
    opencode2dsh = p: if inputs == null then ifNotNUR p else p;
    dsh-agent-teams = p: if inputs == null then ifNotNUR p else p;
    dsh-annotation = p: if inputs == null then ifNotNUR p else p;
    dsh-chat-import = p: if inputs == null then ifNotNUR p else p;
    dsh-comfyui = p: if inputs == null then ifNotNUR p else p;
    dsh-cua-driver = p: if inputs == null then ifNotNUR p else p;
    dsh-cua-sandbox = p: if inputs == null then ifNotNUR p else p;
    dsh-free-search = p: if inputs == null then ifNotNUR p else p;
    dsh-git-worktree = p: if inputs == null then ifNotNUR p else p;
    dsh-notifier = p: if inputs == null then ifNotNUR p else p;
    dsh-our-free-model = p: if inputs == null then ifNotNUR p else p;
    dsh-share = p: if inputs == null then ifNotNUR p else p;
    dsh-turn-rewind = p: if inputs == null then ifNotNUR p else p;
    modlens = p: if inputs == null then ifNotNUR p else p;
  };

  upstreamMeta = callPackage ../../pkgs/_meta { inherit loadPackages; };
in
removeAttrs packages [ "_docs" ]
// {
  _meta = upstreamMeta // {
    readme = callPackage ../../downstream/readme.nix { _meta = upstreamMeta; };
    howto = callPackage ../../downstream/howto.nix { _meta = upstreamMeta; };
  };
}
