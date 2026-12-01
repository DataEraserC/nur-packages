# box-agent-acp

开源 Box-Agent 的 ACP 桥 + Martty 终端 UI：登录、`auth.json`、WebMux 侧 config option / `session/list` / resume 改写 / 内部事件过滤，全部在一个进程里完成。这是 `xiaohuanxiong-acp` 的 fork，两者共享代理逻辑（`permission_mode`、`thought_level`、Martty），但使用独立的状态键和 `BOX_AGENT_ACP_*` 前缀，下游 runtime 是开源源码构建版。

- **TUI 与 ACP**：无参数或 `--resume <id>` 打开 Martty（PTY 根进程是 `node`）；`--acp` 是 chat 端的 stdio ACP server；`--acp --resume <id>` 仍可用于 ACP 侧恢复。`--resume` 把同一个会话交给 Martty，`MARTTY_HOME` 默认在 `<BOX_AGENT_HOME>/martty`。

- **状态目录**：`BOX_AGENT_HOME` 优先；`MULTI_INSTANCE` 下用 `$HOME/.box-agent`，否则 `$XDG_STATE_HOME/box-agent-acp/box-agent`。`BOX_AGENT_CONFIG_DIR` 默认在其下；`prepareState` 建 0700 目录并 seed 一次 `config.yaml`（hosted xiaohuanxiong.com API base）。
- **登录**：`--login` 走官方桌面端的 Linux 兼容网页登录（本地 127.0.0.1 一次性回调）；`--login-qr` 扫二维码；`--login-code <code>` 走 `/login_with_authorization_code`。`auth.json` 0600 + temp+rename，只写非空字段，不打印 token。网页登录的 IAM token 没有 refresh token，优先用 `--login-code` 拿带 `refresh_token` 的凭据。
- **`permission_mode` config option**：三档 `default` / `unrestricted_filesystem` / `full_access`，对应 Box-Agent 的 `_meta.permission_mode`。`session/new` / `session/load` 注入该 meta；用户通过 `session/set_config_option` 改档时，代理本地应答并向同一个 ACP session 发合成 `session/resume`（带新 `_meta`）。下游 `SESSION_BUSY`（回合进行中）时选择仍持久化、本地报成功，下一次 new/load 注入时收敛。档位持久化在 `permission-mode.json`。
- **模型选择**：与 `xiaohuanxiong-acp` 相同——box-agent 没有 `session/set_config_option`，代理在 `session/new`/`session/load` 响应里合成 `model` 配置项，自己应答 `session/set_config_option`，并在 prompt 上注入 `_meta.llm_binding`。模型目录来自 `GET /api/web/llm/v2/model_catalog`（Bearer 取 `auth.json`）。
- **思考强度**：目录里的 `params.raccoon_thinking` 会被冻进 `config/model-profiles.json`，`llm_binding` 用 `source: "profile"`（v2 + revision）让 runtime 接受 `_meta.raccoon_thinking_level`；选择存 `thought-level.json`，改档发合成 `session/resume`。没有 capability 时退回 `_meta.reasoning_effort`，二者互斥。
- **加载响应归一化**：`session/load` 结果可能不带 `sessionId`；代理从请求参数补回，并用它补 `configOptions` 和会话上下文，保证切换前后的身份与 `cwd`。改写后的参数也要回写 `pendingParams`。
- **resume 前先 chdir**：TUI 启动前按 ACP id 查会话库里的 cwd 并切过去；否则 Martty 用调用目录，Box-Agent 会返回 `SESSION_WORKSPACE_MISMATCH`。
- **切回聊天**：Martty 不主动报告空闲/回合状态；WebMux 会询问，选“直接切换”（`choice: force`）即可。不带 `turnChoice` 的直连 API 可能一直等 TUI 退出。
- **调试**：`ACP_BRIDGE_DEBUG=1` 输出双向与合成帧到 stderr；vendor 以独立进程组启动，退出/信号时整组结束。
- **环境变量**：`BOX_AGENT_ACP_REAL`（下游 box-agent-acp 路径）、`BOX_AGENT_ACP_MARTTY`、`BOX_AGENT_ACP_AUTH_BASE`、`BOX_AGENT_ACP_LOGIN_BASE`、`BOX_AGENT_ACP_LLM_ORIGIN`、`BOX_AGENT_ACP_RESUME_SESSION`。不要复用 `XIAOHUANXIONG_ACP_*` 前缀。
- **验证**：`go test -race ./...`；`initialize` 结果应含 `sessionCapabilities.list`；`session/new` 的 `configOptions` 应含 `model`、`permission_mode` 和 `thought_level`；用 `BOX_AGENT_ACP_REAL` 指向假下游可离线验证权限/思考档位切换与 `session/resume` 合成。

同步策略：本包是从 `xiaohuanxiong-acp` fork 的，通用行为（登录、session/list、resume 改写、事件过滤）以后者为准；修改共享逻辑时两边都要评估，但本次不做源码合并重构。
