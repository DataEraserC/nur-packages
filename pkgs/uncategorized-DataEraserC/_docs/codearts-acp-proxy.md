# codearts-acp-proxy 需求与接线闸门

本文件是 `codearts-acp-proxy` 与 WebMux / nix-config 接线的需求源。改本包或把它设成 chat 入口前先逐条核对，
并在 PR 里记录验收结果。实现经验留在包级 `AGENTS.md`。

## 1. 背景

`codearts acp` 有两处缺口：

1. 一个账号只有一个数据目录，`storage/permission`（bash 模式、权限规则）与 `storage/sandbox`（文件系统白名单、
   网络策略）都在里面。同一账号下并发的多个 ACP 进程共享这些开关，一个 chat 放开外写，另一个也跟着放开。
2. ACP 只广告 `model` 与 `mode` 两个 configOption，决定「能不能写工作区外」「网络能不能出网」的开关没有 UI 入口，
   只能手工改文件——而运行中的 kernel 根本不重读这些文件。

kernel 的内存设置随进程隔离，WebMux 又为每个 chat 起一个 ACP 进程，所以补一个 stdio proxy、给每次运行一份私有
数据目录就够了，不需要在 proxy 里做 session 路由。

## 2. 需求

### CA-01：入口分发保真

- 首参数为 `acp` 时跑 proxy；其余参数用 `syscall.Exec` 进真实 CLI，argv[0] 用调用者的名字。
- 真实二进制先取 `CODEARTS_ACP_REAL`，再取构建期 `main.defaultRealBinary`；两者都空时报错退出，不回退到别的路径。
- 非 ACP 路径不得创建、拷贝或删除任何状态目录。

### CA-02：每次运行一份私有设置

- run 目录为 `<state>/runs/<pid>-<nanos>`，`KERNEL_DATA_DIR` 指向它；进程退出时删除，`CODEARTS_ACP_KEEP_RUN`
  可保留用于排查。`<state>` 是 `dirname($KERNEL_DATA_DIR)/codearts-acp-proxy`，即账号目录旁的
  `~/.codeartsdoer/codearts-acp-proxy`——多实例沙箱只保留 app 声明的状态路径，`~/.local/state` 会随
  chat 进程消失。`CODEARTS_ACP_PROXY_STATE` 覆盖。
- vendor 启动器必须认 `KERNEL_DATA_DIR`：上游脚本无条件 `export KERNEL_DATA_DIR="$HOME/.codeartsdoer/cli-data"`，
  会把 proxy 注入的值盖掉（隔离静默失效）。`codearts` / `codearts-intl` 包已改成默认值写法；proxy 在启动后检查
  run 目录是否出现 kernel 的 `log`，不出现就打 stderr 警告。
- `storage/permission` 与 `storage/sandbox` 是真实拷贝（初始值来自账号目录，因此新 chat 继承账号默认）。
- `opencode.db`、`opencode.db-wal`、`opencode.db-shm`、`settings.json`、`auth.json`、`cron`、`storage/session_diff`、
  `tool-output` 及账号目录下的其它条目一律软链到账号目录；`log` 不同步、不链接，随 run 目录回收。
- 账号目录缺文件时先建（空 SQLite 库、空 JSON、空定时任务表）再链接，保证首次运行的会话历史、登录态不会随 run 目录消失。
- 超过 24 小时的 run 目录（进程被 `SIGKILL` 时残留）在下次启动时清理。

### CA-03：设置只经 kernel 本地 HTTP 生效

- bash 模式：`GET/POST /permission/bash/mode`，取值 `sandbox|always_ask|always_allow`。
- 权限规则：`GET /permission/global` 取整表，`PUT` 回去；只改目标权限的 `pattern:"*"` 条目，其它条目原样保留。
- 白名单：`GET /whitelist/global/white-list` 读，`POST` 以 `action:"modify"` 整表写（列表内命令 allow，其余 bash 规则 ask）。
- 网络策略：`GET/POST /sandbox/network-policy`；kernel 进程必须带 `OPENCODE_CONFIG`，否则写入 500。
- 不得调用被 vendor 拦截到 app 后端的 `/health`、`/reload`、`/worktree`、`GET /global/white-list`、`POST /permission/global`。

### CA-04：configOptions 双向合并 + 每 session 快照

- `session/new|load|resume` 的应答里追加 `bash_mode`、`sandbox_net`、`perm_external_directory_read`、
  `perm_external_directory_write`、`perm_dotfile`、`perm_websearch`，vendor 的 `model`/`mode` 原位保留。
- 本包选项的 `session/set_config_option` 由 proxy 自己应答：校验枚举、经 HTTP 写入 kernel、保存快照，返回完整列表；
  vendor 选项照常转发，但它的应答和它主动发的 `config_option_update` 都要补回本包选项。
- 每个 session 的快照存 `<state>/sessions/<id>.json`（`bashMode`、`network`、`permissions`、`whitelist`），
  必须跨 chat 进程存活，因此随账号状态目录一起保留；
  `session/load` 先写回 kernel 再应答。`session/new` 用 kernel 当前值建快照。
- kernel 的 HTTP API 不可用时，选项仍要以默认值出现在应答里，并打一行 stderr，不得静默省略。

### CA-05：自带 slash 命令

- 必须自己应答：`/status`、`/bash-mode`、`/network`、`/perm`、`/whitelist`、`/session`、`/help`；`available_commands_update`
  里与 vendor 列表合并，同名不覆盖。
- 命令走和 `session/set_config_option` 相同的校验与写入路径；改到选项时补发 `config_option_update`，让配置面板跟上。
- 失败以文本形式回给 chat，不得让整轮 prompt 失败。

### CA-06：生命周期与端口

- proxy 为 kernel 分配空闲回环端口并用 `--port` 显式传入；调用者已给 `--port` 时沿用。
- kernel 在 stdin EOF 时退出：客户端断开时先关 kernel stdin，再 `Wait`；kernel 自行退出时不得阻塞在仍打开的 stdin 上。
- client stdout 只有一个加锁 writer，两个方向的 frame 不得交织。

### CA-07：nix-config 接线

把 proxy 设成 WebMux 的 ACP 入口时：

- `match` / `resume` 仍是 vendor CLI：`codearts-acp-proxy` + `--session`，proxy 会 exec 进 TUI。
- `acp` 变成 `codearts-acp-proxy acp`（`multi-instance codearts-acp <n> codearts-acp-proxy acp`）。
- `processExecutables` 必须同时覆盖两条路径的直接子进程名：ACP 路径是 `codearts-acp-proxy`，TUI 路径仍是 vendor 的
  `codearts`；WM-ACP-05 要求每条路径恰好一个匹配。改之前用 `webmux` 实机确认匹配的是 `/proc/<pid>/exe` 还是 comm，
  并验证 terminal→chat 切换。
- `codearts-trust` 预信任继续由 `pretrust` 触达同一账号目录，proxy 链接 `settings.json`，因此信任记录对 chat 可见。
- intl 通道用第二个产物 `codearts-intl-acp-proxy`（同一份源码，`build.nix` 只换 `defaultRealBinary`），接线与 CN 通道相同：
  `exe`/`acp`/`resume` 换成该名字，`processExecutables` 同时覆盖它与 TUI 路径的 `codearts`。不能共用 CN 的引脚：WebMux 的
  agent spec 没有 env 字段，`CODEARTS_ACP_REAL` 传不进去。
