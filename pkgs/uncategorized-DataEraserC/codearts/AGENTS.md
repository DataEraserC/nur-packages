# codearts 打包经验

- **保持上游 `libexec/codearts/{codearts,bin/codearts}` 布局**：归档里只有 `agentkernel`（154MB 的 Bun ELF）和启动脚本 `codearts`，脚本用 `BASH_SOURCE` 推出 `SCRIPT_DIR` 再 `exec "$SCRIPT_DIR/bin/codearts"`。因此二进制必须装到 `$out/libexec/codearts/bin/codearts`，脚本装到 `$out/libexec/codearts/codearts`，再由 `makeWrapper` 生成 `$out/bin/codearts`；直接 symlink 会让 `BASH_SOURCE` 变成 `$out/bin/codearts`，`SCRIPT_DIR` 错位。
- **fixup 的 patchShebangs 不会改 libexec 里的脚本**：上游脚本 shebang 是 `#!/usr/bin/env bash`，实测 fixupPhase 后仍是原样（运行报 `/usr/bin/env: bad interpreter`）。需在 installPhase 里 `substituteInPlace ... --replace-fail '#!/usr/bin/env bash' '#!${stdenv.shell}'`。
- **干净环境需要显式 PATH**：versionCheckHook 用 `env --ignore-environment` 执行，脚本里的 `dirname`/`cd` 会找不到；wrapper 要 `--prefix PATH` 加 `coreutils`（顺带 `bashInteractive`、`git`、`ripgrep` 供 agent 运行时用）。
- **版本检查要保留 HOME**：`--version` 由 Bun 运行时处理，会写 `$HOME/.cache`/`$HOME/.local/state/codeartsdoer`；配合 `writableTmpDirAsHomeHook` + `versionCheckKeepEnvironment = "HOME"` 才能通过。
- **版本探测用 versioninfo JSON**：`codearts_cli_versioninfo_v1.0.json` 列出全平台 URL，脚本按 `.os == linux and .arch == x64/arm64` 过滤（排除 `x64-baseline`、`x64-musl` 等变体），版本号从 URL 的 `codearts-install-<ver>-linux-x64.tar.gz` 解析。
- **Bun 二进制同样 `dontStrip = true;`**（同 codebuddy，strip 会删掉段外 payload）。

## QP 黑名单补丁（方案四，2026-11-29 落地）

- **`acp` 子命令由启动器的 QP 黑名单禁用，由独立的 `-acp` 变体包解除**：本包与 codearts-intl 保持上游原版；开启 ACP 的 `codearts-acp`/`codearts-intl-acp` 以 `overrideAttrs` 叠加在本包派生上（版本与哈希跟随同一 release.json，变体的 `passthru.updateScript` 置 null 让更新器跳过），在 `postPatch` 里做等长字节替换。Bun SEA 载荷未压缩、明文追加在 ELF 之后且 SEA 偏移按字面位置索引，补丁必须等长——把 `agentkernel` 里唯一的 87 字节字面量 `["web","providers","provider","model","github","pr","extensions","plugin","db","acp"]` 尾项原地换成 `"acq"`（仅 1 字节 p→q）。python3 做 `data.count(old) != 1` 断言：上游增删黑名单项时构建响亮失败而非静默失效。匹配的是数组内容而非压缩器变量名（QP 会在上游重构时改名）。26.11.21 与 26.11.22 的 x64/arm64 归档均恰有一处字面量
- **变体的独立命令名**：变体保留上游 `bin/codearts(-intl)` 并额外 symlink `bin/codearts-acp`/`bin/codearts-intl-acp`（`postInstall` 追加），使变体可与原版共存于同一主机、`meta.mainProgram` 指向变体名。原版与变体的 store 内核完全同源，仅 1 字节黑名单差异
- **补丁后回归全绿**：`acp` 全流程可用（initialize/session/new/list，`sessionCapabilities = {close,fork,list,resume}`、`loadSession: true`、`mcpCapabilities = {http,sse}`，与 deb 内 server 变体同一 ACP 面；CLI 的认证门在 initialize **之前**，无 `CODEARTS_CLI_AK/SK` 时直接退出，dummy 凭据即可过本地门）；`--version` 与 TUI 横幅渲染正常
- **CLI 的信任门只认 `~/.codeartsdoer/cli-data/settings.json`**：headless 测试（ACP/`run`）前必须把 workspace 写进该文件（`security.folderTrust.enabled` + `trustedFolders`）；实测仅写 `~/.local/share/opencode/settings.json` 时仍报「文件夹未被信任」直接退出——此前记录的「两处都查找」对独立 CLI 不成立
- **TUI 没有「签到领免费额度」**：两个内核（CLI 26.11.21 / deb server 126.11.2）按字节搜索 签到/福利/活动福利 均零命中（`strings -n 8` 会把 UTF-8 仅 6 字节的「签到」漏掉，中文串必须按字节搜）。免费额度在内核侧只有自动化的 benefit 领取：登录后加载模型列表时 `benefit-service` 先取 `/api/v1/gateway/config`、再 POST `/api/v1/benefit/claim`，把返回的模型以 `is_free_benefit: true`（带 context/max_tokens 上限）并入模型列表并缓存（`{models,timestamp,version:1}` 写 `Path.cache`）——全程无用户可见的签到 UI；签到 UI 是桌面端（codearts-agent）workbench 的 activityWelfarePane 专属。注意这是两套系统：内核 benefit-service 与桌面签到 pane 的 campaign/ops 系统 API、host、区域均不同（详见 codearts-agent/AGENTS.md）
