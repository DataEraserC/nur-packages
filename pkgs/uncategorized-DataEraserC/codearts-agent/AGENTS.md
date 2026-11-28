# codearts-agent 打包经验

- **上游 Linux 端只发 .deb**：华为云 CodeArts Agent（VS Code fork，product.json 带 vscodeVersion = 1.109.5 基线）只有 x64/arm64 的 .deb，URL 内嵌版本与 commit 短哈希（`codearts-agent-linux-x64-<ver>-<commit>.deb`），两者都是字面量、由 update.sh 整体改写；`download.html` 页面是唯一版本源（CLI 的 versioninfo JSON 只覆盖 CLI 包）。arm64 资产缺失或与 x64 版本/commit 不一致时按等待状态处理（警告 + exit 0 保留旧版），页面完全没有 deb 链接才是永久性改版（exit 1）
- **复用 nixpkgs `buildVscode`，.deb 源走 overrideAttrs 的自定义 unpackPhase**：把 deb 的 `usr/share/codearts-agent/*` 重父级化成应用根；musl 变体 koffi.node 用 `autoPatchelfIgnoreMissingDeps = [ "libc.musl-*.so.*" ]` 忽略（glibc 系统不会加载，trae 同款）。详见 `_docs/AGENTS.md` 的「.deb 源复用 buildVscode」一节
- **`dontStrip = true;` 必须保留**：扩展 `huaweicloud.codearts-snap` 捆绑的 `agentkernelServer-linux-x64` 是 203MB 的 Bun SEA 单文件，strip 会切掉段外 payload；versionCheckHook 只查主二进制，发现不了扩展内的静默损坏
- **bin shim 依赖 bash buildInputs**：buildVscode 的 shim 是 `#!/usr/bin/env sh`，strictDeps 下 fixup 的 patchShebangs 解析不到 `sh` 会静默跳过（见 AGENTS_downstream.md 最佳实践），buildInputs 补 `bash` 后才被改写为 store 绝对路径
- **versionCheck 用 overrideAttrs 补**：buildVscode 自身不做 versionCheckHook；`nativeInstallCheckInputs = [ writableTmpDirAsHomeHook versionCheckHook ]` + `doInstallCheck` + `versionCheckKeepEnvironment = "HOME PATH"`（shim 里的 dirname/id/which 在 `env --ignore-environment` 下需要 PATH）。`--version` 输出 `<fork 版本>` / `<commit>` / `<arch>` 三行即健康
- **GUI 冒烟测试：shim 立即退出码 0 是 detach 语义，不是崩溃**：VS Code 系 `bin/<name>` shim 派生分离的 Electron GUI 子进程后自己退出（`code .` 立即返回的同款行为）；验收要查 `ps` 里是否存在分离的 GUI 主进程 + zygote，而不是等 shim 常驻。测试配方：Xvfb `:99` + `HOME`/`--user-data-dir` 指向可写目录；`--verbose` 会改成前台附着模式（shim 不退出），两种行为都正常
- **update.sh 的改写用 sed 地址范围锚定**：`/<URL 字面量锚定>/,+1s|旧|新|` 只改 URL 行的下一行（hash 行），避免两平台旧哈希相同时全局替换串行污染（见 AGENTS_downstream.md updateScript 一节）；写入后 `nix build .#<pkg>.src` 验证 URL 与哈希
