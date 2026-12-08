# freebuff

- The npm package is only a self-updating Node launcher. This package installs the native release binary directly from `https://codebuff.com/api/releases/download/<version>/freebuff-<target>.tar.gz`; `release.json` hashes are converted from the npm release's `binaryChecksums`, so runtime downloads and launcher auto-updates are avoided.
- Keep `freebuff` and `tree-sitter.wasm` together under `libexec/freebuff`; the CLI resolves the WASM beside its executable. `bin/freebuff` is a symlink to the native ELF, not a shell wrapper.
- The Bun native binary needs `dontStrip = true`; stripping removes the appended JS payload. `autoPatchelfHook` plus `stdenv.cc.cc.lib` supplies the NixOS loader and glibc without relying on `nix-ld`.
- Verified with 0.2.38: `--version` prints `0.2.38`; `--help` exposes only `login`, `doctor`, `--continue`, `--cwd`, and `--trust-agents`; state is under `~/.config/manicode` (notably `settings.json`, `analytics-id.json`, and `projects/`).
- Freebuff has no supported ACP surface. WebMux can run it as a plain terminal TUI; structured chat and same-session chat/terminal switching require an official allowlisted ACP endpoint or written vendor permission. See the cross-repository requirements document for the upgrade gate.
