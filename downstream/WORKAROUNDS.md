# Downstream Workarounds

Downstream-owned packages in `pkgs/uncategorized-DataEraserC/` that exist only to
work around an upstream bug or client behavior are recorded here. Remove the
code and mark the row `removed` once the upstream fix lands. Consumer-side
wiring in `nix-config` is tracked separately in that repository's
`docs/WORKAROUNDS_downstream.md` (for example DWA-002 points at `NUR-WA-001`).

| ID         | What & where                                                                                          | Why                                                                                                                                                                                                                                                       | Removal condition                                                                                    | Added      | Revisit                            | Status |
| ---------- | ----------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- | ---------- | ---------------------------------- | ------ |
| NUR-WA-001 | `doubao-acp-shared` variant of `doubao-cli` (via `overrideAttrs`) — `pkgs/uncategorized-DataEraserC/doubao-acp-shared/` adds `bin/doubao-acp-shared` alongside `bin/doubao` | Doubao CLI's shared `--type=service` backend is spawned as a child of the first `acp serve` for a state directory; an ACP client that kills the connection's process tree (codeg's idle sweep) takes the backend and every other attached `acp serve` down with it mid-turn | Drop once doubao-cli detaches its shared service from the frontend process tree, or ACP clients stop tree-killing shared agent backends | 2026-12-24 | on doubao-cli or codeg-server bump | active |
