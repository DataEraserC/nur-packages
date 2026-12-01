# xiaohuanxiong-acp

Raccoon Work 的 ACP 桥 + Martty 终端 UI。安装 `xiaohuanxiong-acp`，另有 `xiaohuanxiong-acp-resume` 符号链接（`argv[0]` 以 `-resume` 结尾时自动补 `--resume`）。

- **状态目录**：`BOX_AGENT_HOME` 优先；`MULTI_INSTANCE` 下用 `$HOME/.box-agent`，否则 `$XDG_STATE_HOME/xiaohuanxiong-acp/box-agent`。`BOX_AGENT_CONFIG_DIR` / `MARTTY_HOME` 默认在其下；`prepareState` 建 0700 目录并 seed 一次 `config.yaml`。桌面 `xiaohuanxiong` 也用 `~/.box-agent`，但 multi-instance 的 `stateDirectoryKey` 不同，互不影响。
- **`session/list` 的 UUID 必须从首行 `type == "session"` 记录取，不能用文件名**：Box-Agent 所有 transcript 都叫 `session.jsonl`，用文件名会把全部会话折叠成一个。ACP ID 是 `acp-v1-` + base64url(UUID)；cwd/title 也从首行和第一条 user message 恢复。
- **resume 靠把第一个 `session/new` 改写成 `session/load`**：WebMux 在 `resume` argv 末尾追加 session id；`--resume` 把它塞进 `XIAOHUANXIONG_ACP_RESUME_SESSION`，proxy 只改写第一次 `session/new`，之后原样透传。改写后的参数要回写到 `pendingParams`，否则 `session/load` 结果没有 `sessionId`，拿不到 cwd/configOptions。
- **resume 前先 chdir**：TUI 启动前按 ACP id 查会话库里的 cwd 并切过去；否则 Martty 用调用目录，Box-Agent 的 `session/load` 会返回 `SESSION_WORKSPACE_MISMATCH`。
- **切回聊天**：Martty 不主动报告空闲/回合状态；WebMux 会询问，选“直接切换”（`choice: force`）即可。不带 `turnChoice` 的直连 API 走 legacy 中断路径，可能一直等 TUI 退出。
- **WebMux 的 `processExecutables` 只写 `node`**：WebMux 看的是 PTY 根进程（Martty 是 node），不要写 ACP 侧的 `xiaohuanxiong-acp` / `box-agent-acp`，否则 hybrid 判定失败。
- **登录**：`--login` 走官方桌面端的 Linux 兼容网页登录——本地 `127.0.0.1` 一次性回调 + `/authorize?login_source=desktop&desktop_callback=loopback&redirect=...&state=...`，浏览器完成后拿 code 换 token；`--login-qr` 仍保留二维码（轮询 `/login_with_qrcode_code`，仅当手机 App 有扫码时才可用）；`--login-code <code>` 走 `/login_with_authorization_code`。回调只接受本机、一次性 state（64 hex）和单个 code，页面自带 CSP。`auth.json` 用 0600 + temp+rename，只写非空字段，不打印 token；IAM token 没有 refresh token，刷新由官方 Box-Agent runtime 在请求前完成并原子回写。
- **模型选择**：box-agent 没有 `session/set_config_option`、也不返回 `configOptions`；官方桌面端用每条 `session/prompt` 的 `_meta.llm_binding` 切模型。代理在 `session/new`/`session/load` 响应里合成标准 `model` 配置项，自己应答 `session/set_config_option`，按会话记住选择（`model-selection.json`），并在 prompt 上注入 `{source: "builtin", model, contextWindow, maxTokens}`。模型目录来自 `GET /api/web/llm/v2/model_catalog`（Bearer，token 取 `auth.json`），带磁盘缓存；没有 token 时只保留配置里的默认模型。
- **思考强度**：目录里每个模型的 `params.raccoon_thinking` 带 `display_levels` / `can_disable` / `default_level`。代理把它冻进 `config/model-profiles.json`（`raccoonThinkingModels`，`authFile` 指向本实例的 `auth.json`），并把 `llm_binding` 改成 `source: "profile"`（v2 + `profileRevision`），否则 runtime 会拒绝 `raccoon_thinking_level`。`session/new|load|resume` 都注入该 binding；用户选择存 `thought-level.json`，改档时发合成 `session/resume`，带 `_meta.raccoon_thinking_level`。模型没有 capability 时退回 `_meta.reasoning_effort`，两者绝不并存。`thought_level` 的 category 也用 `thought_level`（WebMux 用脑图标，Martty 读 `thought_level`/`effort`）。
- **加载响应归一化**：Box-Agent 的 `session/load` 结果不带 `sessionId`。代理从请求参数补回 `sessionId`，再用它补 `configOptions` 和会话上下文（cwd/mcpServers），否则后续合成 `session/resume` 会因缺 `cwd` 被拒。
- **过滤内部进度事件**：box-agent 把 `llm-output-*` / `turn-usage-*` / `agent-activity-*` 发成 `tool_call(update)`（无 title/status/content，`rawOutput.type` 为 `llm_output` / `turn_usage` / `agent_activity_v1`）。代理在转发前丢弃，否则 WebMux 会给每个 id 建一张空工具卡并显示 Pending；真实工具（有 title 或有 status/content）原样通过。
- **调试**：`ACP_BRIDGE_DEBUG=1` 把 client/vendor/合成帧写到 stderr（stdout 只走 NDJSON）。vendor 用独立进程组启动，代理收到 SIGINT/SIGTERM/SIGHUP 时整组结束，避免切换后残留子进程持有 session 写锁。
- **`vendorHash` 非 null**：唯一依赖是 `github.com/skip2/go-qrcode`。`versionCheckProgramArg = "--acp-proxy-version"` 是因为 `versionCheckHook` 要裸版本号，`--version` 输出带 `xiaohuanxiong-acp ` 前缀。
- 验证：`go test ./...`；`initialize` 结果应含 `sessionCapabilities.list`；把 `XIAOHUANXIONG_ACP_REAL` 指向假脚本可离线验证 `session/list` 与 `session/new` → `session/load` 改写。

- 另有本包的 fork `../box-agent-acp/`：同一套代理逻辑（permission_mode、thought_level、Martty TUI 都有），但用开源 runtime、独立状态键和 `BOX_AGENT_ACP_*` 前缀。共享逻辑以本包为准。
