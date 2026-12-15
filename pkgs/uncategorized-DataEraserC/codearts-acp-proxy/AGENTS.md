# codearts-acp-proxy

本包是 `codearts-acp` 的 stdio ACP 前端，补齐两件 vendor 自身没有的事：每个 chat 一份独立的
安全设置，以及 ACP 不暴露的 sandbox / 权限开关。验收条目见
[`../_docs/codearts-acp-proxy.md`](../_docs/codearts-acp-proxy.md)，接线前先逐条核对。

- **唯一入口是 `codearts-acp-proxy`，非 ACP 参数一律 `syscall.Exec` 进 vendor CLI**：`dispatch`
  按首参数 `acp` 选择，其余（TUI、`--session`、`--version`、`run`）原样 exec，argv[0] 保持调用者
  的名字。ACP 路径不复用 exec，因为要注入 `KERNEL_DATA_DIR` 与 `OPENCODE_CONFIG`，且必须自己持有
  kernel 的 stdin。
- **隔离单位是「一次 ACP 进程」而不是「一个 session」**：WebMux 每个 chat 起一个 ACP 进程，kernel
  的内存状态本来就随进程隔离，泄漏的只有账号级数据目录。因此每次 `serve` 建一个 run 目录
  （`<state>/runs/<pid>-<nanos>`），退出时删除。
- **`<state>` 紧贴账号数据目录，不用 `$XDG_STATE_HOME`**：它是 `dirname($KERNEL_DATA_DIR)/codearts-acp-proxy`，
  即 `~/.codeartsdoer/codearts-acp-proxy`。多实例沙箱只保留 app 声明的状态路径（`.codeartsdoer`），
  `~/.local/state` 不在其中，放那里会让快照随 chat 进程结束而丢失，`session/load` 就恢复不了设置。
  `CODEARTS_ACP_PROXY_STATE` 可覆盖（测试与排查用）。
- **run 目录里只有 `storage/permission` 与 `storage/sandbox` 是真实拷贝**：它们决定 bash 模式、权限
  规则、sandbox 文件系统白名单和网络策略，正是要按 chat 分开的部分。`opencode.db`（含 `-wal`/
  `-shm`，SQLite 三个文件必须一起链接，否则 WAL 会落在会被删除的 run 目录里）、`settings.json`、
  `auth.json`、`storage/session_diff`、`tool-output`、`cron` 全部软链到账号目录：历史、登录态和
  session 归档必须只有一份。`log` 故意不链，每个 chat 的日志随 run 目录一起回收。
- **账号目录缺文件时先补齐再链接**（`seedBase`）：全新账号首次运行会写 session 库、登录态和定时
  任务，不补就会把它们写进会被删除的 run 目录。
- **改设置只能走 kernel 的本地 HTTP**：`bash_mode` 与权限规则在内存里，`permission-mode` 只写
  `storage/permission/config.json`，运行中的 kernel 不会重读。可用的写入点是
  `POST /permission/bash/mode`、`PUT /permission/global`（整表替换，必须读-改-写以保留无关规则）、
  `POST /whitelist/global/white-list`（`action:"modify"`，把列表内命令设为 allow、其余 bash 规则设为
  ask）、`POST /sandbox/network-policy`。`/health`、`/reload`、`/worktree`、`GET /global/white-list`
  与 `POST /permission/global` 被 vendor 拦截到 app 后端，返回 `NetworkInterceptedError`，不要用。
- **`/sandbox/network-policy` 要求 kernel 进程有 `OPENCODE_CONFIG`**：没设就 500。proxy 因此总是注入
  它，并指向 kernel 真正读的配置文件（`codeagent.jsonc`，`PLUGIN_ENV=hc` 时是 `codearts.jsonc`）；
  `~/.config/opencode/opencode.json` 属于 opencode，借来当 kernel 配置会因未知键直接退出。
- **网络策略只接受 vendor 支持的 `deny_all|allow_all|custom`**：`sandbox_net` 选项、`/network` 命令与
  写入校验共用同一集合（包含 `custom` 以保证 readPrefs 读到 vendor 值时 `currentValue` 仍在 choices），
  并在发 HTTP 前本地拒绝非法值；曾暴露的 `allow_loopback` 会被 sandbox daemon 以 `ParametersError`
  拒绝，kernel 不结束工具调用，导致 sandbox/always_ask 下 bash 挂起。
- **空白名单必须发 `"white_list":[]` 而不是 `null`**：kernel 对 `white_list:null` 返回 400。命令层
  clear/remove 与 `prefs.apply` 全程保持非 nil 空切片，`kernel.setWhitelist` 再把 nil/空统一规范化为
  `[]` 后序列化。
- **旧快照里的非法网络策略要在读入时归一化**：历史版本的快照可能持久化 `allow_loopback`，而
  vendor 与本地校验只接受 `deny_all|allow_all|custom`。`prefs.normalized` 把非法值回落到
  `defaultPrefs().Network`，并在 `store.load`、`mergeSessionResult`、`prefsFor` 与 `apply` 四处
  兜底，避免 `session/load|resume` 的 `apply` 报错导致响应丢掉 proxy options，以及
  `config_option_update`（含 kernel 未就绪分支）渲染非法 `currentValue` 或把非法值发给 kernel。
- **configOptions 要双向合并**：vendor 的 `session/set_config_option` 只回声 `model`/`mode`，client
  会用它整体替换自己的配置面板，所以这类应答、以及 vendor 主动发的 `config_option_update`，都必须
  把本包的选项补回去，否则改一次模型就丢一次开关。`session/new|load|resume` 的应答同样合并，并按
  session 快照恢复本包自己的值。
- **每 chat 的值靠 proxy 自己的快照持久化**：WebMux 的 `config_reapply` 只认内置 adapter，codearts
  没有 adapter，所以 `session/load` 时由 proxy 读 `sessions/<id>.json` 再经 HTTP 写回 kernel。
- **slash 命令先于 kernel 命中**：`command.list` 里已有同名命令时 vendor 会自己处理，所以本包只声明
  不与 vendor 冲突的名字，并在 `available_commands_update` 里与 vendor 列表合并（同名不覆盖）。
- **kernel 在 stdin EOF 时退出**：`codearts acp` 的生命周期由 stdin 控制，proxy 必须保持管道打开，
  客户端断开时先关 kernel stdin 再 `Wait`。
- **`--port` 由 proxy 分配**：kernel 抢不到端口会静默换随机端口，proxy 就再也找不到自己的设置 API。
  分配失败或 kernel 没在该端口应答时打一行 stderr，而不是静默降级成「没有本包选项的 session」。
- **intl 变体是本包的第二个产物，不是 wrapper**：`codearts-intl-acp-proxy` 用同一份 Go 源码和
  `build.nix` 构建，只把 `defaultRealBinary` 指向 `codearts-intl-acp`。必须是独立 ELF：WebMux 按
  进程名匹配 chat 的直系子进程，shell wrapper 会让 `exec` 后的进程名变成底层二进制名。
