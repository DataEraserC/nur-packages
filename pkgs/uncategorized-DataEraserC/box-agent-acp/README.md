# box-agent-acp

`box-agent-acp` is the ACP bridge and Martty terminal UI for the open-source
Box-Agent (source build of `Raccoon-Office/Box-Agent`). It is the sibling of
`xiaohuanxiong-acp`: both share the same proxy logic (login, `auth.json`,
`session/list`, resume rewrite, event filtering, permission modes, thinking
levels and Martty), but this package uses the source-built Python runtime, its
own state key and the `BOX_AGENT_ACP_*` environment prefix.

In `nix-config`, the `modules.box-agent-acp` module enables the package. Login
is one-time per multi-instance account:

```sh
multi-instance box-agent-acp 1 --login-code <authorization-code>
# or --login (browser loopback) / --login-qr
```

Credentials are written to `.box-agent/config/auth.json` (0600) under the
instance HOME; the runtime uses them against
`https://xiaohuanxiong.com/api/web/llm/v2`. Prefer `--login-code`: the web
login's IAM token usually has no `refresh_token`.

## Terminal and hybrid sessions

- `box-agent-acp` / `box-agent-acp --resume <id>` opens Martty; `--acp` is the
  chat-side stdio server. WebMux uses the resume command for the terminal view
  and ACP for the chat view; both share Box-Agent's session store.
- The terminal PTY root is `node` (Martty); the bridge is its ACP child, so a
  WebMux agent declaration lists both executables.
- Before `--resume`, the bridge looks up the session's cwd in the session store
  and `chdir`s there. Without this, Martty would start in the caller's
  directory and Box-Agent would reject the load with
  `SESSION_WORKSPACE_MISMATCH`.
- Switching back to chat: Martty does not report idle/turn state proactively,
  so WebMux asks; choose "直接切换" (`choice: force`). A direct API call without
  `turnChoice` keeps the legacy interrupt path and can wait for the TUI to exit.

## Permission modes and thinking levels

WebMux shows `permission_mode` and `thought_level` selectors when the session
has a chat view.

- `permission_mode` maps to Box-Agent's `_meta.permission_mode`:

| WebMux display | ACP value | Behavior |
|---|---|---|
| Standard | `default` | Workspace only; risky operations need confirmation |
| Extended | `unrestricted_filesystem` | Whole disk readable; dangerous commands still need confirmation |
| Full | `full_access` | Skip permission checks |

- `thought_level` comes from the model catalog's `params.raccoon_thinking`
  (`off` plus `level_1..5`, trimmed per model). The proxy freezes the
  capability into the instance's `config/model-profiles.json`, injects a
  `source: "profile"` `llm_binding` at session creation/load/resume, and sends a
  synthetic `session/resume` with `_meta.raccoon_thinking_level` when the level
  changes. Models without the capability fall back to
  `_meta.reasoning_effort`; the two keys are mutually exclusive.
- Choices persist in `permission-mode.json` and `thought-level.json`. If a turn
  is running and the runtime answers `SESSION_BUSY`, the choice is still
  persisted and applied on the next `session/new` or `session/load`.

## Package layout and validation

- NUR packages: `box-agent` (source Python runtime), `box-agent-acp` (this Go
  wrapper) and `martty` (terminal UI).
- The Python runtime is not installed system-wide (it shares the
  `box-agent-acp` binary name); the wrapper references it by an absolute store
  path from ldflags.
- Validate with `go test -race ./...` and `nix build .#box-agent-acp`.
- Set `ACP_BRIDGE_DEBUG=1` to trace client/vendor/synthetic ACP frames on
  stderr; stdout stays pure NDJSON.
