# doubao-acp-shared 打包经验

`doubao-acp-shared` 是 `doubao-cli` 的 ACP 启动变体（workaround），登记在
[`downstream/WORKAROUNDS.md`](../../../downstream/WORKAROUNDS.md) 的 `NUR-WA-001`。

- **修什么问题**：同一状态目录（multi-instance 的一个实例，或 global 账号）的多个
  `doubao acp serve` 共用 `/tmp/dcli-<uid>/js-service.sock` 后面的单个
  `doubao --type=service`。该 service 最初由第一个 `acp serve` 拉起，属于那个连接的
  进程树；客户端若回收连接的整棵进程树（例如 codeg 的 ACP idle sweep `kill_tree`），
  service 会被一起带走，同账号里其他正在工作的 `acp serve` 会同时断开，transcript
  断写且不回填。
- **包形态**：`default.nix` 用 `doubao-cli.overrideAttrs` 构建本包，`pname` 改为
  `doubao-acp-shared`，版本、`src`、哈希和更新脚本源都继承自 `../doubao-cli/release.json`，
  `passthru.updateScript = null` 避免变体被单独更新。因为就是在 `doubao-cli` 派生上
  叠加，需要时可以直接在这里加 `prePatch`/`postPatch` 或其他 phase。
- **新增可执行文件**：`postInstall` 在同一个 `$out/bin` 里新增
  `doubao-acp-shared`，原 `bin/doubao` 保持存在；`meta.mainProgram` 指向新命令。
  脚本模板 `doubao-acp-shared.sh` 的 `@doubao@`、`@setsid@`、`@mkdir@` 在构建期替换为
  本包自己的 `$out/bin/doubao`、`util-linux` 的 `setsid` 与 `coreutils` 的 `mkdir`
  绝对路径（shebang 由 stdenv `patchShebangs` 改写为 store 里的 bash），因此
  不依赖调用方 `PATH`。
- **做法**：在真正启动 `acp serve`（或 `--acp`）之前，先用 `setsid` 在子 shell 里拉起
  `<doubao> --type=service`（stdin/stdout/stderr 都重定向到 `/dev/null`），让 service
  被过继到 init 而脱离当前连接进程树；随后 `exec <doubao> "$@"`。共享后端已经存在时启动
  命令会在毫秒级以 exit 7 退出，忽略即可；最后一个 `acp serve` 退出后 service 会自行退出。
  service 的 `TMPDIR`/`TMP`/`TEMP` 固定到 `/tmp/dcli-<uid>/doubao-acp-service`（同一
  multi-instance 实例隔离的 `/tmp/dcli-<uid>` 下），不继承 ACP 客户端（如 codeg）按连接
  分配的 scratch 目录：service 的 Mojo endpoint 建在 `TMPDIR` 里，客户端 idle sweep 会
  删掉自己的 scratch 目录，若 service 沿用该目录，`/tmp/dcli-<uid>/js-service.sock` 会一直
  返回已不存在的 endpoint，导致后续所有 ACP 连接在 `mojo.connect` 处失败。
- **依赖边界**：不引用 `multi-instance` 或其他 nix-config 命令，也不写死实例名；在
  multi-instance 沙箱里、其他沙箱里或普通全局账号下都能直接工作。消费侧只需把要启动的
  可执行文件指向 `doubao-acp-shared`（需要时与 `multi-instance doubao-cli N doubao-acp-shared`
  组合），本包不负责修改外部宿主配置。
- **接口**：`doubao-acp-shared [doubao args...]`，是与 `bin/doubao` 同级的 drop-in
  包装器，所有参数原样转发给本包的 `bin/doubao`。只有 `acp serve` / `--acp` 会先拉起
  detached service；其他子命令（如 `login`、`--resume`）行为与直接调用 `doubao` 相同。
- **验证**：`nix build .#doubao-acp-shared` 会执行继承来的 `versionCheckHook`（经新
  `mainProgram` 走 `--version`）和 `postInstallCheck`（额外校验新可执行文件存在）。
  真实行为验证在隔离实例上做：通过
  `multi-instance doubao-cli <instance> doubao-acp-shared acp serve`（以及普通
  `doubao-acp-shared acp serve`）启动后检查 detached `doubao --type=service` 的 PPID 为 1，
  日志出现 `Connected to shared service`；杀掉客户端连接后其他 `acp serve` 仍存活，最后
  一个客户端退出后 service 自行退出。确认 service 的 `/proc/<pid>/environ` 中 `TMPDIR`
  指向 `/tmp/dcli-<uid>/doubao-acp-service`，删除客户端自己的 scratch 目录后新的
  `acp serve` 仍能连接并输出 `Connected to shared service`。
- **移除条件**：上游 `doubao-cli` 自己把共享 service 脱离前端进程树，或 ACP 客户端不再
  tree-kill 共享后端。移除时同时删掉本包与 `NUR-WA-001` 登记，并让消费侧改回 `doubao`。
