# doubao-cli 打包经验

豆包 CLI（`@bytedance/doubao-cli`）官方只发预编译产物：npm 包里只有启动脚本和
`artifacts.json` 下载清单，真正运行的是按平台下载的 `linux-x64` 压缩包。

- **直接打包 CDN 上的原生压缩包，不经过 npm、不依赖 Node.js**：npm 包的 `postinstall`
  （`scripts/install.cjs`）会在安装时联网下载 256 MB 原生包并按 `app/current/doubao`
  布局解出。Nix 构建不能联网、也不能靠 nix-ld，所以 `fetchurl` 打
  `https://lf-flow-web-cdn.doubao.com/.../doubao-cli-<ver>-linux-x64-signed.tar.gz`，
  版本/URL/sha256 全部读自 npm 包里的 `artifacts.json`（`update.sh` 的做法）。这与 AUR
  `doubao-cli` 的做法一致（`source=` 就是同一个 CDN tar.gz）。
- **原生树是多文件 Chromium/V8 应用，必须整棵装进 libexec 再软链**：压缩包里有
  `doubao`（85 MB Chromium 主程序）、`doubao_mcp_helper`、`file_utils_host`、`sbox/`
  （Chromium seccomp 沙箱 + crashpad）、`resources/js_app/`（JS + wasm）、
  `task-mode-resource/runtime-bundle/` 以及 `libsscronet.so` 等自带 `.so`。主程序按
  `/proc/self/exe` 的真实路径找同目录的 `resources/`、`sbox/` 和 `.so`，所以装到
  `$out/libexec/doubao-cli/` 后只软链 `$out/bin/doubao -> ../libexec/doubao-cli/doubao` 即可
  （软链会被 `readlink` 解析到真身，资源照常命中）。
- **不能 strip**：`dontStrip = true`。这是被 strip 过的 Chromium 发布物，V8 snapshot 与
  资源按真实文件布局索引，stdenv 默认 `stripPhase` 会破坏它（同 `codebuddy`/`codearts`
  的 Bun 单文件同类问题，本质都是「发布物里含按偏移索引的载荷」）。
- **`autoPatchelfHook` 修所有 ELF 的 `/lib64` 解释器**：`doubao`、`doubao_mcp_helper`、
  `file_utils_host`、`sbox/*`、所有 `.so` 都写死 `/lib64/ld-linux-x86-64.so.2`，NixOS 上
  不存在；`buildInputs` 按 `patchelf --print-needed` 全集给：`glib`（gobject/glib/gio，给
  `libsscronet.so`）、`gnutls`、`libgcrypt`、`nss`、`nspr`、`zlib`、`stdenv.cc.cc.lib`
  （libstdc++/libgcc_s）。
- **原生组件写死 `/bin/bash`，必须在构建期改写成 Nix 的 bash 路径**：`libagent_infra.so`
  与 `file_utils_host` 的本地 shell 运行时会从默认 shell 表里取 `/bin/bash`（`libagent_infra.so`
  的 bash 分支甚至直接用 libc++ SSO 内联构造 9 字节 `/bin/bash`），`exec` 时不查 `$SHELL` 也不搜
  `PATH`。NixOS 没有 `/bin/bash`，TUI 里输入任何内容都会在沙箱准备阶段失败并结束本轮：
  `本地执行环境设置失败 (UNKNOWN)`，日志里是 `resolve shell executable failed: No such file or
  directory (system_error=2)`（agent_infra code 430028）；即使只把内联路径改成 `/bin/sh` 能让
  沙箱建起来，`env:set_shell_type` 也会返回 `SANDBOX_SDK_INVALID_RESPONSE`，因为 bash 分支还会
  传 `--noprofile --norc --noediting` 等 bash 参数，不能拿 `/bin/sh` 冒充 bash。做法是 `default.nix`
  在 `postFixup`（必须在 `autoPatchelfHook` 之后，patchelf 会改 ELF 布局，固定地址偏移会失效）
  调用 `patch-shell.py`：把 `${bash}/bin/bash` 注入 `libagent_infra.so` 和 `file_utils_host`
  里现有的长日志源路径字符串槽位（保持原长度、末尾补零），把指向原 `/bin/bash` 字符串的所有
  RIP 相对 `lea` 改指向注入地址，再把 `libagent_infra.so` 里那段 26 字节内联 SSO 构造替换成
  调用 libc++ 的 `std::string(const char*)` 构造函数（该函数没有动态符号，靠其固定机器码前导
  `41 57 41 56 41 54 53 50 49 89 f7 48 89 fb 48 89 f7 e8` 定位）。脚本按 ELF program header
  自行换算文件偏移/虚拟地址，并对每个匹配数量做断言，升级版本后模式变化会直接构建失败而不是
  静默改坏二进制；同时记得把生成的 `patch-shell.py` 加入 git 跟踪，否则 flake 源里看不到。
- **只有 x86_64-linux**：上游 `artifacts.json` 仅提供 `linux-x64`、`darwin-arm64`、
  `win32-x64`，没有 Linux arm64，`platforms` 只列 `x86_64-linux`，缺平台 `throw`。
- **版本探测 `--version` 输出的是原生程序版本，不保证等于 npm 包版本**：`--version`
  走 `查看原生程序版本`（`cli-manifest.json` 里的 JS 应用版本是 `1.0.0.211`，npm 包版本是
  `2.40.2`）。因此不用 `versionCheckHook`（会按 `2.40.2` 比对而失败），改用
  `postInstallCheck` 断言 `--version` 非空。
- **license 是 `lib.licenses.unfree`**：`LICENSE` 写明「北京春田知韵科技有限公司 …
  Use is subject to Legal Agreements https://www.doubao.com/legal/terms」，无标准 SPDX。
  `sourceProvenance = [ binaryNativeCode ]`。
- **ACP 能力**：`doubao acp serve` / `--acp` 在 stdio 上提供 ACP v1 JSON-RPC，`--resume
  [会话ID]` 回 TUI；nix-config 侧据此接 `modules.doubao-cli` 与 WebMux 的
  `1 global + 2 multi-instance`（direct form 是 `doubao ...`，wrapped 是
  `multi-instance doubao-cli N ...`）。
- **共享 `--type=service` 后端不能被客户端进程树回收**：同一状态目录（multi-instance
  的一个实例，或 global 账号）的多个 `acp serve` 共用由首个 `acp serve` 拉起的
  `doubao --type=service`（属于那个连接的进程树）；客户端若 kill_tree 该连接（codeg 的
  ACP idle sweep），后端和同账号其他正在工作的 `acp serve` 会一起断开。同仓库的
  `doubao-acp-shared` 通过 `overrideAttrs` 基于本包构建，并在同一输出新增
  `bin/doubao-acp-shared`，先 `setsid` 拉起 detached service 再 exec 本包的 `doubao`
  规避；它不依赖 multi-instance，需要时由消费侧把可执行文件指向该命令。详见该包
  `AGENTS.md` 与 `downstream/WORKAROUNDS.md` 的 `NUR-WA-001`。
