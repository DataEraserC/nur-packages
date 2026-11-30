# box-agent-acp

开源 Box-Agent 的 headless ACP 桥：登录、`auth.json`、WebMux 侧 config option / `session/list` / resume 改写 / 内部事件过滤，全部在一个进程里完成；下游只有 `box-agent-acp`。这是 `xiaohuanxiong-acp` 的 fork，两者共享行为，但使用独立的状态键和环境变量前缀，且本包不带 Martty TUI。

- **状态目录**：`BOX_AGENT_HOME` 优先；`MULTI_INSTANCE` 下用 `$HOME/.box-agent`，否则 `$XDG_STATE_HOME/box-agent-acp/box-agent`。`BOX_AGENT_CONFIG_DIR` 默认在其下；`prepareState` 建 0700 目录并 seed 一次 `config.yaml`（hosted xiaohuanxiong.com API base）。
- **登录**：`--login` 走官方桌面端的 Linux 兼容网页登录（本地 127.0.0.1 一次性回调）；`--login-qr` 扫二维码；`--login-code <code>` 走 `/login_with_authorization_code`。`auth.json` 0600 + temp+rename，只写非空字段，不打印 token。网页登录的 IAM token 没有 refresh token，优先用 `--login-code` 拿带 `refresh_token` 的凭据。
- **`permission_mode` config option**：三档 `default` / `unrestricted_filesystem` / `full_access`，对应 Box-Agent 的 `_meta.permission_mode`。`session/new` / `session/load` 注入该 meta；用户通过 `session/set_config_option` 改档时，代理本地应答并向同一个 ACP session 发合成 `session/resume`（带新 `_meta`）。下游 `SESSION_BUSY`（回合进行中）时选择仍持久化、本地报成功，下一次 new/load 注入时收敛。档位持久化在 `permission-mode.json`。
- **模型选择**：与 `xiaohuanxiong-acp` 相同——box-agent 没有 `session/set_config_option`，代理在 `session/new`/`session/load` 响应里合成 `model` 配置项，自己应答 `session/set_config_option`，并在 prompt 上注入 `_meta.llm_binding`。模型目录来自 `GET /api/web/llm/v2/model_catalog`（Bearer 取 `auth.json`）。
- **环境变量**：`BOX_AGENT_ACP_REAL`（下游 box-agent-acp 路径）、`BOX_AGENT_ACP_AUTH_BASE`、`BOX_AGENT_ACP_LOGIN_BASE`、`BOX_AGENT_ACP_LLM_ORIGIN`、`BOX_AGENT_ACP_RESUME_SESSION`。不要复用 `XIAOHUANXIONG_ACP_*` 前缀。
- **验证**：`go test -race ./...`；`initialize` 结果应含 `sessionCapabilities.list`；`session/new` 的 `configOptions` 应含 `model` 和 `permission_mode`；用 `BOX_AGENT_ACP_REAL` 指向假下游可离线验证权限档位切换与 `session/resume` 合成。

同步策略：本包是从 `xiaohuanxiong-acp` fork 的，通用行为（登录、session/list、resume 改写、事件过滤）以后者为准；修改共享逻辑时两边都要评估，但本次不做源码合并重构。
