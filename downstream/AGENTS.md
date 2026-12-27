# Downstream (DataEraserC) Specific Rules

本文件收纳 [xddxdd/nur-packages](https://github.com/xddxdd/nur-packages) 的 DataEraserC fork 的下游经验与规则（上游仓库没有的内容）；根 [`AGENTS.md`](../AGENTS.md) 保持上游原文，以最小化同步上游时的合并冲突。

- **下游治理汇总**：Fork 的 CI 启用/禁用、配置、治理成文见 [`downstream/README.md`](README.md)（指南 [`downstream/AGENTS.md`](AGENTS.md)）
- **Workaround 登记**：下游为上游缺陷新增的兜底包/包装器/补丁必须登记到 [`downstream/WORKAROUNDS.md`](WORKAROUNDS.md)（含 What & where、Why、Removal condition、Added、Revisit、Status），并在对应包的 `AGENTS.md` 引用编号；上游修复后删除代码并把行标为 `removed`。若消费侧（如 nix-config）也登记对应 workaround，两边用同一个问题描述互相指向
- **硬规则**：根 `AGENTS.md`「工作流程」要求的『修改包后更新经验教训』，在本 fork 一律写入本文件，禁止写入根 `AGENTS.md`
- Fork 仓库管理、维护者列表、AI 参与记录等 Fork 特有规则见 [`pkgs/uncategorized-DataEraserC/_docs/AGENTS.md`](../pkgs/uncategorized-DataEraserC/_docs/AGENTS.md) 中的「Fork 特有规则」章节；自有模块的规则在 [`modules/AGENTS.md`](../modules/AGENTS.md)；单包经验在各包目录的 `AGENTS.md`
- **更新 WebMux、`webmux-acp`、`codebuddy-acp` 或其 nix-config 接线时**，先读 [`webmux-codebuddy-acp-requirements.md`](../pkgs/uncategorized-DataEraserC/_docs/webmux-codebuddy-acp-requirements.md)，按稳定需求 ID 逐项验证并在交付摘要记录结果；该文件是这些跨包/跨仓不变量的单一事实源
- **ACP 桥的变体包**（如从 `xiaohuanxiong-acp` fork 的 `box-agent-acp`）必须有独立的 `stateDirectoryKey` / 状态目录和独立的 `*_ACP_*` 环境变量前缀；下游同名 Python runtime 包不要进 `environment.systemPackages`，只由 Go wrapper 通过 ldflags 绝对 store path 引用（2026-11-30：`box-agent` 与 `box-agent-acp` 同名冲突）

## 共享主树的 git 纪律（多会话）

多个会话共用同一个 main 检出时，主树上只做 fast-forward 合并与只读检查：

- `git reset`、`git rebase`、`commit --amend` 一类历史改写只允许在自己的 worktree 分支上执行——`reset HEAD~1` 撤的是「当前 main 顶端」，那个顶端很可能是别的会话刚落的提交（2026-11-30：一个会话的 `reset HEAD~1` 与 `rebase origin/main` 丢弃了另一会话已合并/未推送的提交，靠 reflog 全部找回）。
- 需要撤销自己已落的提交时用 `git revert`（生成反向提交），不用 reset。
- 提交前先 `git log --oneline -3` 看一眼顶端；如果顶端是其他会话的提交而你想撤自己的，先确认哪个才是你的。
- 工作树里发现来源不明的未暂存改动时不要顺手 `checkout --` 丢弃——先看内容（可能是丢失提交的残留）。

## 提交信息格式

- 自动化提交用 `auto: update packages`；整仓库性修复可用描述性标题，如 `Fix Hydra build failures (eval <id>)`（下游修订：上游原文此处的示例为 `Fix package evaluation errors`）

## nixpkgs 输入与 nix-config 对齐

- **`nixpkgs` 这个 flake input 应尽量与本机 `/home/nixos/nix-config` 的 `flake.lock` 中 `nixpkgs` 的 locked rev 保持一致**：对齐方法是读 `~/nix-config/flake.lock` 取该 rev，再在本仓库执行 `nix flake lock --override-input nixpkgs github:NixOS/nixpkgs/<rev>`（本仓库该 input 名称就是 `nixpkgs`，见 [`flake.nix`](../flake.nix) 的 `inputs.nixpkgs.url`）
- 这类 `flake.lock` 变更**单独提交**，提交信息写明与 nix-config 对齐（如 `chore(flake): align nixpkgs input with nix-config`），不要混进包改动或上游合并的提交
- 对齐后 README 需用 `nix build --no-link --print-out-paths .#_meta.readme` 重新生成：部分包的 `version` 来自 nixpkgs，rev 变化会改到 README 的版本列
- **每次更新上游并 merge 进下游后，顺手检查并重新对齐该 nixpkgs rev**
- **README/howto 模板放在下游独有的 `downstream/readme.nix` / `downstream/howto.nix`，不要改上游的 `pkgs/_meta/*`**：上游文件保持原样以免每次上游动模板都冲突；在 `pkgs/uncategorized-DataEraserC/default.nix` 里把本组导出的 `_meta` 覆盖为 `upstreamMeta // { readme = callPackage ../../downstream/readme.nix { _meta = upstreamMeta; }; howto = ...; }`（`uncategorized-DataEraserC` 是最后一个 flat group，`foldl //` 会用它覆盖顶层 `_meta`；`upstreamMeta` 通过 `callPackage ../../pkgs/_meta { inherit loadPackages; }` 取得，上游将来新增 `_meta` 子包自动保留）。改模板后用 `nix build --no-link --print-out-paths .#_meta.readme` 重生成并提交。fork 化模板时只改标题和 flake input 名不够，还必须核对缓存、命名空间与徽章——本 fork 的缓存是 `helpers/meta.nix` 的 `cachixUrl`/`cachixPublicKey`（上游 `atticUrl`/`atticPublicKey` 是 `cache.lantian.pub`，本 fork 不推送），模块用 `nixosModules.nix-cache-cachix`（`nix-cache-attic` 仍指向 lantian），变量 snippet 用 `inputs.nur-DataEraserC.meta.cachixUrl`/`.cachixPublicKey`（flake 输出 `meta`；fork 未注册 NUR，`nur.repos.xddxdd.*` 无效），徽章指向 `.github/workflows/dataeraserc-build-cache.yml`（上游 `Build and populate cache` 已禁用）。生成器通用坑：表格单元格必须转义 `|`/换行（`rime-ice` 等 description 含 `|`，不转义会把行拆列）；flat group 的包同时出现在顶层 `_packages` 和命名包集里，顶层 `(Uncategorized)` 需按 flat group 成员名去重，空 attrset（如 `UnknownAnimeGamePS` 的空桩）要跳过避免 0 包小节

## Nix 包定义规范

### 禁止依赖 nix-ld（硬规则）

- **任何包都不得把 `programs.nix-ld`、`nix-ld`、`stub-ld`、宿主 `/lib64` 的 FHS loader、`steam-run`/`nix-alien` 一类系统级 FHS 运行时作为可用性前提**：nix-ld 是留给用户临时运行上游预编译程序的逃生门，不是打包工具。包依赖它等于把「能不能跑」转嫁给宿主配置——Hydra、未开启 nix-ld 的机器、其它用户的系统上包直接不可用，同时掩盖真正的打包问题（interpreter、RPATH、依赖来源）。在 nix-config 里给宿主加 `programs.nix-ld` 来让某个包跑起来同样属于违规修法，评审看到应直接拒绝
- 正确做法按优先级：
  1. 构建期修：`autoPatchelfHook` 或手工 `patchelf --set-interpreter`，依赖进 `buildInputs`，RPATH 指向 Nix store；
  2. 运行期才产生、构建期改不到的通用 FHS 二进制：在包内提供私有 mount namespace，把真实 Nix glibc loader 绑到它写死的解释器路径（实例：`xiaohuanxiong` 的 `launcher.sh.in` 用 bwrap 把 loader 绑到 `/lib64/ld-linux-x86-64.so.2`），只影响该应用进程树，不改变宿主；
  3. 需要绝对路径依赖时用 `patchelf --replace-needed <soname> <store 路径>`；自解析自身 ELF 的二进制（如 PyInstaller 的 bootloader）不能用 `--set-RUNPATH`——patchelf 0.19 会新增段导致其启动段错误（实例：`xiaohuanxiong` 的 `box-agent-acp`），且要设 `dontPatchELF = true` 防 fixup 二次改写；
  4. 上游运行时可由包内预置再复制到可写目录（seed），或把解释器换成 Nix 提供的版本
- 自查：包定义里 `grep -n "nix-ld\|NIX_LD"` 必须为空；只有文档中说明「不要使用」的文字可以出现

### 最佳实践

- **重型 Electron 应用拆 unwrapped + wrapper 两个包，启动逻辑照抄 nixpkgs qq 做 ozone 自适应**：当本体构建极慢（大型 npm 树拼装）而启动逻辑（平台 flag、环境变量、desktop 条目）需要频繁调整时，主包只产出原始应用树（如 `$out/opt/<app>`，无 `bin/`、无 desktop 条目，`meta.mainProgram` 一并去掉——`check_package_meta.py` 只在产物存在 `bin/` 时校验它），主包的目录名与 `pname` 都带 `-unwrapped` 后缀、在包名上写明它是未包装产物（如 `lobsterai-unwrapped`），另建 `<pkg>-wrapper` 目录用 `makeWrapper` 指向主包内的可执行文件，desktop 条目与图标也放 wrapper 使 launcher 自包含；wrapper 用 `inherit (pkg-unwrapped) version;` 跟版本、`passthru.unwrapped = pkg-unwrapped` 反向引用。Wayland ozone 自适应用 nixpkgs qq 的原文：`--add-flags "\''${NIXOS_OZONE_WL:+\''${WAYLAND_DISPLAY:+--ozone-platform-hint=auto --enable-features=WaylandWindowDecorations --enable-wayland-ime=true --wayland-text-input-version=3}}"`——`\''${` 让 Nix 输出字面 `\${`，使展开发生在 wrapper 脚本**运行期**而非 installPhase 构建期；写成 `''${...}` 会在构建期就展开成空串、flag 静默失效。ssh/waypipe 等远程会话通常没有 `NIXOS_OZONE_WL`（sshd 不透传），需沿用显式 `--ozone-platform=wayland`（实例：lobsterai-unwrapped / lobsterai-wrapper）
- **GL/SDL 桌面应用的 GLEW 必须按会话上下文选后端，wrapper 运行期分发二进制**：GLEW 默认 GLX 构建（`glXGetProcAddress` 取入口）在 Wayland 会话下必挂——SDL3 在 Wayland 只创建 EGL 上下文，`glewInit` 报 `Missing GL version`（glGetString 走 EGL 通用 stub 拿不到版本串）或 `Unknown error`；改开 `GLEW_EGL=ON`（经 cmake initial-cache 传入 `-C` 文件即可，CMake 变量跨语言包照常生效）后 X11 的 GLX 上下文又挂——后端 × 上下文四种组合只有同后端成立，而 SDL3 按会话自动选驱动（Wayland 会话默认 wayland、X11 会话默认 x11），构建期不可知该配哪种。SDL2 遗留的 `SDL_VIDEO_X11_FORCE_EGL` 在 SDL3 实测不生效，全局 `SDL_VIDEO_FORCE_EGL=1` 能让单 EGL 二进制双腿可用（实测过），但它只是环境变量、用户可覆盖。可靠做法：同一配方出两个 unwrapped 变体（`glewEgl ? false` 参数化、变体 pname 加 `-egl` 后缀），wrapper 用 `--run` 按 `${SDL_VIDEODRIVER:-}` 首选驱动加 `${WAYLAND_DISPLAY}` 存在性 `exec` 对应二进制，其余环境全量透传（实例：BongoCat 的 GLX/EGL 双变体）。验证必须 `SDL_VIDEODRIVER=wayland` 与 `SDL_VIDEODRIVER=x11` 各实跑一次到 `Startup ready`，单腿绿不代表可用
- **`POST_BUILD` 拷到 build 目录旁的运行期资源必须在 `installPhase` 一并安装**：为构建期测试拷出的资源，产物里不会自动带上，构建照常成功、运行期静默失效（实例：BongoCat 的 Cubism `FrameworkShaders` 只 `cp` 进 build 目录时，二进制旁缺文件，每次启动刷上百行 shader 加载失败日志、模型加载报 0x501）
- **NixOS 无 `/usr/share/fonts`，自绘 UI 硬编码 FHS 字体候选会让 CJK 页面整页空白**：Nuklear/stb_truetype 一类自绘 UI 常把 Linux 字体候选写死为 `/usr/share/fonts/...` 绝对路径（无 fontconfig/XDG/环境变量逃逸），NixOS 上全部 `readable()` 落空 → 回退 Nuklear 内置默认字体（仅拉丁字形）→ 切换中文等 CJK 语言后每个标签绘空，表现为「设置页不显示」。修法：`postPatch` 用 `substituteInPlace` 把 nixpkgs 字体的 store 路径插进候选数组（实例：BongoCat 注入 `lxgw-neoxihei` 的 `share/fonts/truetype/LXGWNeoXiHei.ttf`）；二进制内的 store 路径字符串会被 fixup 引用扫描自动拉进闭包，buildInputs 再列一份更可读。**选字体必须 TrueType glyf 轮廓**：stb_truetype 烘不出 CFF/OpenType-PS，`noto-fonts-cjk-sans`（`NotoSansCJK-VF.otf.ttc`，CFF）不可用，`lxgw-neoxihei`/`wqy_zenhei` 实测 glyf 可用；替换锚点选以 `",` 结尾的候选行可同时命中正文与粗体两处、又天然排除以 `"};` 结尾的韩文分支。验证用上游 CI 旗标 `--ci-smoke --ci-preferences --ci-language=zh-CN`，读状态文件 `ui-frame.txt` 的 `font_path/font_file/font_probe` 全 1 且 `valid=1` 即过。测试机械注意：`SDL_GetWindowID` 的值**不是** X11 XID（`preferences-window.txt` 里存的是 SDL id，直接喂 `import` 会失败且该进程报错后可能睡死，外面必须套 `timeout`），真 XID 用 `xdotool search` 枚举、按 `getwindowgeometry` 尺寸挑设置窗（对 612x536 的猫窗认 1800x1360）；`--ci-smoke` 下应用约 3 秒自退（实测），截图必须 `--ci-exit-ms=` 拉长存活期
- **Wine 11 应用白屏优先怀疑静默回退到 Wayland 驱动**：Wine 的 explorer 按 `x11,wayland` 顺序选图形驱动，`winex11` 打不开 X display 时会无声切到 `winewayland.drv`；在 NixOS/NVIDIA 上该驱动因 MESA EGL `failed to create dri2 screen` 只渲染空白白窗，症状还包括进程在跑但 `xprop -root _NET_CLIENT_LIST` 为空、日志反复报 `Authorization required, but no authorization protocol specified`。GNOME Wayland 下 XWayland 重启会重新生成 `$XDG_RUNTIME_DIR/.mutter-Xwaylandauth.*`，长寿 shell 里继承的旧 `XAUTHORITY` 随之失效，启动器应在发现更新的该文件时切换 `XAUTHORITY`；验证要看到 X11 窗口且页面实际渲染，不能只看进程存活。另：Chromium 在 Wine 里报告 96 DPI，HiDPI 会话需读 `Xft.dpi` 传 `--force-device-scale-factor`，否则窗口虽正常但界面很小（doubao-desktop 实例）

- **Bun 编译的单文件可执行不能 strip**：Bun 把业务 JS 作为 payload 放在 ELF 段之外（`codebuddy`/`codearts` 的原生发布物都是这种 150MB 左右的二进制）。stdenv fixupPhase 默认的 `strip` 会删掉 payload，二进制退化成裸 Bun CLI：`--version` 打印 Bun 帮助而不是应用版本，versionCheckHook 随之失败。必须 `dontStrip = true;`；`patchelf --set-interpreter`/autoPatchelfHook 本身不会破坏 payload。排查特征：versionCheckPhase 输出一大段 `bun install --help`（实例：codebuddy / codearts）
- **上游程序在运行期才从自身载荷解出 FHS 二进制的，补丁要落到解出物上，并找上游的覆盖口**：`autoPatchelfHook` 只扫 `$out`，运行期自解出的文件仍是写死 `/lib64` 解释器的 glibc ELF，在 NixOS 上静默退出 127，上游通常还把它的 stderr 吞进 debug 日志（实例：CodeArts 内核启动时把内嵌 zip 里的 bash 沙箱 runner 解到 `~/.codeartsdoer/sandbox_runner/`，表现为 bash 工具零输出）。做法：构建期把归档从二进制里抠出来按常规打补丁装进包里，再用上游读取的环境变量指向它（wrapper 用 `--set-default`，调用方显式值优先），并在构建期断言二进制里仍有该变量名——上游改名时响亮失败，而不是悄悄退回坏掉的默认路径。**`pkg` 打包的 Node 单文件可执行不要过 patchelf，原地改写**：载荷与 prelude 按绝对文件偏移索引（偏移以定宽十进制串烤进 V8 代码缓存），patchelf 挪动布局后引导代码读到乱码；`ld.so --library-path 原文件` 的免补丁运行法也无效（`/proc/self/exe` 变成 loader）。解释器与 RUNPATH 需要的空间自己找：字符串放进只读 LOAD 段末尾页内的全零填充（内核整页映射、无 BSS 的段不清零尾部），`DT_RUNPATH` 占 `.dynamic` 里 `DT_NULL` 之后的闲置表项并相应扩大 `DT_STRSZ`，文件不变长。细节见 `codearts/AGENTS.md`
- **autoPatchelf 没有排除机制**：它挂在 `postFixupHooks`（排在派生的 `postFixup` 属性之后），对每个带 `.interp` 的文件无条件重跑 `patchelf --set-interpreter`，不判断是否已是正确路径。不让它碰某个文件时只能 `dontAutoPatchelf = true`，在 `postFixup` 里对指定子目录手动 `autoPatchelf` 后紧跟后续修补。安装检查用 `postInstallCheck` 属性——现行 stdenv 的默认 `installCheckPhase` 不再消费 `installCheck` 属性，只在末尾 `runHook postInstallCheck`（执行同名变量），`versionCheckHook` 仍挂在 `preInstallCheckHooks`
- **patchelf 0.19.2 二次改写可产出重叠的 `PT_LOAD`，程序启动即 SIGSEGV 且零输出**：autoPatchelf 的顺序是先 `--set-interpreter` 后 `--set-rpath`，各触发一次改写；0.19.2 在已改写过的文件上做第二次改写时，把 `.dynamic` 挪进第一段尾部并把新段扩成可写，却没有截短旧的只读段，两个段重叠。内核按程序头顺序映射，后映射的只读段把 `.dynamic` 所在页盖成只读，ld.so 往主程序的 `DT_DEBUG` 槽写 `_r_debug` 地址时 `SEGV_ACCERR`。排查：`strace` 里 `execve` 后一两条系统调用就 `SIGSEGV {si_code=SEGV_ACCERR, si_addr=…}`，把 `si_addr` 对到 `.dynamic` 里 `DT_DEBUG` 的槽；`readelf -lW` 看段区间是否重叠；二分 patchelf 版本与运行库。0.19.2 下只有「先 rpath 后 interpreter、分两次调用」能跑（0.15.2 各种顺序都行），但这是押 patchelf 的内部启发式——对布局敏感的二进制（载荷按偏移索引、带自校验）优先原地改写。实例：codearts 沙箱 runner
- **核对消费方实际使用的 nixpkgs 要从根输入追节点**：大型配置仓库的 flake.lock 里往往有十几个 nixpkgs 节点（`nixpkgs`、`nixpkgs_2`…），名字叫 `nixpkgs` 的那个未必是根输入，`follows = "nixpkgs"` 到达的是根节点的 `inputs.nixpkgs` 所指的节点；按节点名或 grep rev 取会认错工具链（曾把 nix-config 里别的节点钉的 patchelf 0.19.2 当成部署工具链，实际根输入是另一个 patchelf 0.15.2 的 rev）。可靠做法：取根输入所指节点的 `locked.rev`，再用派生的实际输入复核——`nix derivation show` 结果的 `inputs.drvs` 里找 stdenv 派生，看它的 patchelf/glibc 输入是否与已部署产物一致（已部署二进制的解释器路径就写着 glibc 的 store 路径）
- **strictDeps 下 fixup 的 patchShebangs 用 HOST_PATH 解析解释器，脚本运行时要用的解释器必须进 `buildInputs`**：`patchShebangs`（含 fixup 的 `patchShebangsAuto`）对 store 内文件按 `HOST_PATH`（strictDeps 下只含 buildInputs 侧）做 `type -P` 解析 `#!/usr/bin/env <x>` shebang；解析不到时**静默跳过**、文件原样保留 `#!/usr/bin/env ...`，构建全绿，产物在 NixOS 真机或 versionCheck（`env --ignore-environment`）时才报 `/usr/bin/env: bad interpreter`。修法：把 `bash`（同时提供 `sh`）等实际解释器加进 `buildInputs`，让 shebang 被改写为 store 绝对路径——脚本运行期本来就依赖解释器，这同时把依赖收进闭包。排查特征：`nix log` 里 `patching script interpreter paths in <文件>` 打印了但产物首行没变。实例：codearts-agent 的 bin shim（buildVscode 产物）与手写 `install` 进 `$out/bin` 的上游 bash 启动脚本
- **`helpers/update.nix` 的 `usesSources` 启发式会误伤多源包**：它读 `meta.position` 指向的文件内容，只要出现 `sources.` 子串（包括 `builtins.readFile ./sources.json` 这种文件名引用）就把整包从更新列表里跳过，`passthru.updateScript` 永远不会执行。多平台预编译包若用自定义 `update.sh` 维护哈希，把 JSON 命名为 `release.json`（绑定叫 `release`）即可规避，不必放弃自定义更新脚本（实例：codebuddy / codearts / workbuddy）
- **只改 nixpkgs 包的包装派生必须把继承来的 `passthru.updateScript` 置 null**：`pkgs.easytier.overrideAttrs`/`<pkg>.overrideAttrs` 会连 nixpkgs 的 `updateScript`（`nix-update-script`）一起继承，而它的 `meta.position` 指向 nixpkgs 源码派生里的 `pkgs/by-name/.../package.nix`——那是只读 store 路径。auto-update 跑到这个包时 nix-update 先打出 `Update 2.7.0 -> 2.7.1 in /nix/store/…-source/pkgs/by-name/ea/easytier/package.nix`，随后在 `fileinput` 备份改名处 `PermissionError: [Errno 13]` 失败；workflow 的回滚步骤还把 `/nix/store/.../pkgs/by-name/ea/easytier` 当仓库目录，打出 `rollback dir missing, skipping` 的空回滚。修法是在包装派生里 `passthru = (old.passthru or { }) // { updateScript = null; ... }`（版本/src 跟随 nixpkgs 经 flake.lock 推进，与 meoo2api-firefox/codearts-acp 同做法），优先写进包内的 `passthru`（与 meoo2api-firefox/codearts-acp 一致），不要往 `helpers/update.nix` 的 `excludes` 里继续加名字——上游合并时那份列表越短越好
- **npm 发布的 pnpm monorepo 插件 tarball 可能残留 `workspace:*` devDependencies**：`ds-harness-remote` 的发布包 `devDependencies` 仍含 `@dsh-remote/*: workspace:*`，直接 `npm install` 报 `EUNSUPPORTEDPROTOCOL`。打包时用 `jq 'del(.devDependencies)'` 去掉（update.sh 也必须做同样处理），再用真实 `npm install --legacy-peer-deps --ignore-scripts` 生成 lockfile，并以 `prefetch-npm-deps` 算 `npmDepsHash`；`buildNpmPackage` 的 `--ignore-scripts` 不会替你跳过 devDependencies 解析
- **不要在 Nix 字符串里内嵌长代码（bash/python/perl/JS）**：heredoc 写脚本依赖 Nix 缩进串的公共缩进剥离，代码稍长就踩缩进与语法渲染坑。拆成独立脚本文件放进包目录，原插值改传参：构建期占位符（`@var@`）用 `install` + `substituteInPlace --replace-fail` 或 `pkgs.replaceVars` 显式替换（`pkgs.substituteAll` 已被 nixpkgs 移除），运行期参数用 argv（脚本内 `sys.argv`/argparse）。短一行赋值（如 `preBackupCommand`）豁免。实例：pgy 的 `pgy-launcher.sh`/`patch-string.pl`、codearts-acp 与 codearts-intl-acp 共享的 `strip-acp-blacklist.py`（argv 传内核路径）、dsh 的 `qq-bridge.sh`（replaceVars 传 store 路径）。只改下游新增的文件，上游包（按提交作者区分，如 Lan Tian 的 easycliproxyapi/strata/project-maya）不顺手重构，避免合并冲突
- **DSH 插件版本必须按 peerDependencies 对齐锁定内核**：`ds-harness-remote` 0.4.1 的 peer 范围是 DSH `<0.2.0`，而本 fork 的 deepseek-harness 锁定 `dsh-runtime 0.2.2-rc.3`，装上也无法加载。选版本时先看 npm registry 的 `peerDependencies`（或 tarball 的 package.json），而不是只看文档里提到的那个旧版本号（实例：ds-harness-remote 选 0.6.6）
- **应用运行时保留源 mode 复制包内资源（fs.cp/fs.cpSync）会把 Nix store 的 0444/0555 传染进 $HOME，必须在启动器里盖可写模式副本**：Node/Electron 应用把内置资源复制到用户目录时保留源 mode，副本归用户所有但继承 store 的 444/555；应用随后必须改写这些副本（如往 staged SKILL.md 注入策略元数据）并在下次启动清理旧 staging，`writeFile`/`unlink` 全部 EACCES，启动直接失败，且每失败一次多留一份 staging 垃圾。构建期 `chmod -R u+w` 无效——Nix 注册 store path 时统一置只读。修法在启动器里做：`mktemp -d` 出每启动一份的唯一目录，`cp -a` + `chmod -R u+w` 复制应用会复制的资源树，再用 bwrap `--ro-bind` 盖到 store 原路径（放在 `--ro-bind / /` 之后即生效），应用视角与 deb 安装一致、自身逻辑全部可用，不改应用代码；每启动唯一目录避免并发实例竞态，残留由 /tmp tmpfiles 清理，源目录用 `[ -d ]` 守卫（上游改名/删目录时不能让启动器直接挂）。已落地的旧状态要一次性 `chmod -R u+w` 修掉，否则应用清不掉历史 staging（实例：xiaohuanxiong 的 `launcher.sh.in`，conversation-skills、hyperframes-assets）

## updateScript 包更新机制（nixpkgs 风格）

- **每个 `update.sh` 必须以可执行位（git mode `100755`）提交**：auto-update runner 直接执行 `pkgs/.../<pkg>/update.sh`，模式是 `100644` 时日志只有 `Permission denied`，脚本内容本身完全正确（实例：`codeg-server-nightly` 首次加入时漏 `chmod +x`）。
- **manifest 驱动更新要同时适配 schema 与产物布局**：上游删掉 `sidecars`、把单文件 gzip 改成 tar.gz 时，`update.sh` 的 jq 会直接报 `Cannot iterate over null`，而且只改脚本不够，`default.nix` 的 fetchurl/解包/安装布局也要一起改（实例：`traecli` 0.225.0 移除 code_mode_host sidecar、改为平铺目录 tar.gz）。
- **上游 `.npmrc` 开 `engine-strict` 而 nixpkgs Node 小版本不够时**：在派生里设 `env.npm_config_engine_strict = "false"`（structuredAttrs 下必须放在 `env.` 里，`mkSkill` 和主派生都要），并在 `update.sh` 中 `export npm_config_engine_strict=false`；更新脚本还要显式 `export npm_config_registry=https://registry.npmjs.org`，否则本机 `~/.npmrc` 的镜像会把重新生成的 lockfile 里 `resolved` 全部改写成镜像地址，与 CI 产物不一致（实例：`lobsterai-dsh-unwrapped` 2026.12.17 要求 node >=24.22.3，而 nixpkgs `nodejs_24` 是 24.22.2）。
- **更新脚本改写仓库内的 `.nix` 文件必须原子替换**：并行运行的包更新会同时求值整个 flake，`open(path, "w")` 截断文件瞬间会让别的 `nix-update` 拷到空文件并报 `syntax error, unexpected end of file`，把无关包的更新也带失败；先写同目录临时文件再 `os.replace`（实例：`SakuraFrp/update.sh` 写 `SakuraFrp.nix`）。
- **更新脚本用 `builtins.getEnv` 取变量前要先 `export`，哈希捕获不要用 `set -euo pipefail` + `head`**：`head` 提前关闭管道会让仍在输出的 `nix build` 收到 SIGPIPE，`pipefail` 让命令替换直接失败且无提示；用 `out=$(nix build ... || true)` 存下输出再逐行匹配 `got:`；改写 `.nix` 里的多个哈希时也不要按旧哈希值全局 `sed`（两个字段哈希相同时会一起被替换），应限定字段模式（实例：`codeg-server-nightly/update.sh`）。
- **测试不要比较 gzip 压缩后的原始字节**：Nixpkgs `nodejs_24` 链接的 zlib 1.3.2 与上游 Node 的 zlib 1.3.2.1-motley 对同一份 JSON 会产出不同的 gzip 字节，直接 `assert.deepEqual` 两个约 1MB 的 Buffer 不仅必失败，还会让 Node 的差异输出把 RSS 拖到十几 GB 后被 OOM killer 杀掉；在 `postPatch` 里改为 `zlib.gunzipSync(...)` 后比较解压内容（实例：`dsh-our-free-model` 3.1.5 `native-trae-bundle` 套件）。
- **`fetchzip` 的 `hash` 是解包后目录树的递归哈希，更新脚本必须用 `nix store prefetch-file --unpack`**：不带 `--unpack` 得到的是 zip 文件本身的扁平哈希，nix-update/auto-update 会把错误值提交进 `default.nix`，之后构建必然报 FOD hash mismatch（实例：`MIO_KITCHEN_bin` 5.0.3 首次更新）。
- **update.sh 里不要用键名带连字符的关联数组——treefmt 的 shell 格式化会静默改语义**：`declare -A URL=([x86_64-linux]=…)` 提交时会被 treefmt（shfmt）整体重排，且把下标改写成 `[x86_64 - linux]`（插了空格），键变成算术表达式，所有 `${URL[$system]}` 查找静默变空——shellcheck 与 `bash -n` 全绿、Hydra/构建不经过 update.sh，只有真实跑一次更新才会炸。多架构包按 qoderclicn/mobileclaw 的写法用 case 分发 + 并行索引数组（下标无连字符，treefmt 安全）（实例：qwenwork 2026-11-28，首个版本就被 pre-commit 的 treefmt 改坏，靠提交钩子 fail-on-change 拦下）
- **多平台哈希的整文件改写必须用 sed 地址范围锚定单行，不要全局替换哈希值**：`s|旧哈希|新哈希|` 全局替换在两个平台的旧哈希字符串相同时（占位假哈希、或历史巧合）会把 arm64 的 hash 行也换成 x64 的新哈希，第二轮对 arm64 的替换因旧值已消失而空转——产出「arm64 哈希 = x64 哈希」的错误文件且脚本照常退出 0。用 `sed -i "/<URL 字面量锚定>/,+1s|旧|新|"` 把替换限制在锚定 URL 行及其下一行（hash 行紧跟 url 行的排版），假哈希回环测试（把仓库内版本/哈希改成假值再跑脚本、`diff` 验证逐字节还原）能稳定抓出这类错（实例：codearts-agent 的 update.sh）
- **更新脚本只在版本变化时写哈希 = 既有哈希永远不被校验**：上游内容漂移（如旧 tag 上新增 `.gitmodules`、re-tag）或脚本自身写错哈希都不会被更新流程发现，只有等 Hydra 构建失败才暴露。写哈希的脚本必须在写入后（或每次运行时对易错条目）做一次真实构建验证，把哈希错误挡在提交之前，而不是依赖 CI 构建兜底（下游修订：上游原文此处为「只有等构建失败才暴露」）
- **上游只发源码、不提交 lockfile 的应用：更新脚本必须自己生成整棵 lockfile，并用旧 lockfile 做种子**：LobsterAI 各 tag 里一个 lockfile 都没有（2026.10.13 的 3523 个条目零 lockfile），`lobsterai-unwrapped` 目录下的 lockfile 是打包时用 `npm install --ignore-scripts` 生成的工件、与版本强耦合；缺 `passthru.updateScript` 时 `helpers/update.nix` 直接跳过该包（它只收集声明了 updateScript 的派生），版本只能手改。`update.sh` 的闭环：`git ls-remote --tags --refs` 取 tag——该仓库已从 `v0.x.y` 换成 `2026.10.16` 日期 tag，`sort -V` 会把 `v0.2.4` 排到日期 tag 之后，必须先按 `^[0-9]{4}\.[0-9]{1,2}\.[0-9]{1,2}$` 过滤再 `sort -t. -k1,1n -k2,2n -k3,3n`；`nix-update --src-only --flake` 只动 version/src 哈希；然后对根与 3 个 `SKILLs/*` 逐个**先把已提交 lockfile 拷进新源码再** `npm install --ignore-scripts`（全新解析会把同 tag 的 62 个 caret 子依赖整体漂到最新，连带破坏 patch-package 补丁锁定的版本假设；种子法在 10.13→10.16 只产生 502/574 行改动），`prefetch-npm-deps <lockfile>` 回写 4 处哈希（根哈希同时出现在 `openclaw-runtime.nix` 的 `appDeps`，两处必须一起改；该 CLI 输出与 `fetchNpmDeps` 的 FOD 哈希逐字一致，已用三份已提交 lockfile 复算验证），最后 `nix build .#<pkg>.npmDeps` 与三个 `.<skill>.npmDeps` 把哈希错误挡在提交前。第二上游要设闸门：内嵌 openclaw 运行时由 LobsterAI `package.json` 的 `.openclaw.version` 钉版本，其 src/pnpmDeps/`openclaw-prod` 与 `cfmind-package*.json` 都在 `openclaw-runtime.nix`，pin 一变脚本直接报错退出，不要产出一个运行时静默落后的树；同理先用 `patch --dry-run` 验证 `openclaw-runtime-offline.patch` 仍能应用到新 tag。脚本层的 `npmDeps` 验证只覆盖哈希一致，新增原生依赖仍只能靠整包构建暴露：2026.10.16 新增 `selection-hook`（`hasInstallScript`，`node-gyp-build` 编译 `src/linux/protocols/x11.cc`），而失败点不是它的 install 脚本（`npm ci --ignore-scripts` 不会跑）而是 `npmConfigHook` 在安装后无条件执行的 `npm rebuild`——它对任何带 `binding.gyp` 的包跑 `node-gyp rebuild`，于是缺 `python3`/X11 头就炸。修法**不是**补 gyp 依赖：重编译产物不出现在包里（`installPhase` 的 `npm ci --omit=dev --ignore-scripts` 才决定最终树），且上游 tarball 已带 `prebuilds/linux-x64/selection-hook.node`，所以在 `default.nix` 与 `openclaw-runtime.nix` 两处都设 `npmRebuildFlags = [ "--ignore-scripts" ]`（实例：lobsterai-unwrapped）。跳过编译后 prebuild 的 `DT_NEEDED` 仍需满足，`lobsterai-wrapper` 的 `LD_LIBRARY_PATH` 因此要加 `libevdev`/`libx11`/`libxtst`/`libxfixes`/`wayland`。脚本重入条件同理要收紧：只有「版本已是最新**且**四个 `npmDeps` FOD 能构建」才算跑完——在 `nix-update` 之后中断的运行会留下新版本 + 旧哈希，只比版本号会把它误判为 `already at`。
- **手写 installPhase 复刻 electron-builder 布局时，extraResources 里的引擎插件 bundle 也是必装项，缺失是静默降级不是启动报错**：LobsterAI 2026.11.27 起换 dsh 引擎，`resources/dsh-runtime` 只是内核；LobsterAI 自己的 Cordis 插件（ops-rpc/model-bridge/channels 等）在源码 `dsh-bundles/{lobsterai-host,lobsterai-channels}`，由 electron-builder.json 的 `extraResources` 装到 `resources/dsh-bundles/`。`resolveBundledDshPaths()` 按该路径找 bundle 并 symlink 进 `<userData>/dsh-profile/profiles/lobsterai/node_modules/@lobsterai/`；dsh-app-boot 的 `loadProfileDirectory` 对**不可读的 bundle 只记 skippedBundles、不失败**，于是 web server 照常起来但 `/api/lobsterai/ops` 路由从未注册，应用健康检查报 `DSH ops "health" returned non-JSON HTTP 404: not found`，一键修复（只是 restart）永远修不好。openclaw→dsh 拆包时只搬了 runtime 忘了 bundles 即触发（lobsterai-dsh-unwrapped 2026.11.30 实例）。修法：installPhase 把 `dsh-bundles/lobsterai-host`、`lobsterai-channels` 原样拷入 `resources/dsh-bundles/`（纯 .mjs、无独立依赖，peer 从 runtime 的 node_modules 解析；按上游 filter 删 `*.test.*`/`*.spec.*`），顺带补 `resources/skin-pack`（packaged 回退路径 `<appPath>/resources/skin-pack`）。验收不能只看构建成功：仿上游 `scripts/dsh-upgrade-check.cjs` 用普通 node `--expose-internals lib/bin.js --profile lobsterai --host 127.0.0.1 --port 0` 拉起隔离 profile，`/connect?token=` 换 cookie 后 POST ops health 断言 JSON 200 且 8 个 pluginsReady 全 true——这一步在缺 bundles 的树上稳定复现 404，补齐后通过。通用教训：Electron 应用「引擎起来了但 API 404」优先怀疑 extraResources/asarUnpack 清单没搬全，而不是引擎本身
- **上游不提交 lockfile 的前端包：种子锁与新 package.json 冲突时会 ERESOLVE，而更新脚本缺 `set -euo pipefail` 会把「版本前进、锁落后」当成成功提交**：`cliproxyapi-management-center` 的每个 tag 里都没有 `package-lock.json`（只有 `bun.lock`），仓库里那份是打包生成物、与版本强耦合。`update.sh` 原本用上一记的种子法（拷旧锁进新源码再 `npm install`），1.28.x 把 `@typescript-eslint/*`、`typescript-eslint` 抬到 `^8.72.0`，而种子锁里的 `typescript-eslint@8.70.0` 子树要求 plugin 8.70.0、新解析出的 plugin 8.73.0 又要 parser `^8.73.0`，`npm install` 直接 `ERESOLVE could not resolve`——生产日志 `44440008250` 02:10:45 的顺序就是 `Update 1.28.1 -> 1.28.3 in …/default.nix` → 22 行 `npm error` → `>>> uncategorized-DataEraserC.cliproxyapi-management-center: done`。脚本没有 `set -e`，失败后照常往下走：拷回仓库的是**未改动**的旧锁（git 里连差异都不产生）、`prefetch-npm-deps` 算出与旧值相同的哈希、`sed` 空操作，退出码取最后那条 `sed` = 0，于是 runner 记 success、不进 `update-rollback.jsonl`。结果 11-16/17/19 三次 bump 每次 diff 只有 version+src 哈希 2 行，锁与 `npmDepsHash` 停在 09-30（`b87a550f`），而 npmDeps FOD 以 `--offline`（npm cache mode `only-if-cached`）运行，npm 必须按新 package.json 重新解析 `@codemirror/merge ^6.12.3` → `ENOTCACHED`，包从 1.27.4 起就构建不过，只被 CI 常年的其他红灯掩盖。三件修法缺一不可：(1) `set -euo pipefail`；(2) 去掉种子、每次发布整棵重新解析——全新 `npm install` 无冲突，证明冲突纯属「旧锁 + 新 range」这组混合造出来的，`--legacy-peer-deps` 只是把它永久掩盖（实测代价：fresh 相对旧锁差 1108 行、条目 279；seeded + `--legacy-peer-deps` 差 787 行、条目 278，两者都能把 package.json↔锁对齐到 desync=0）。判据与 LobsterAI 那条相反：只在**无 patch-package、无版本假设的原生依赖**的纯前端包上才允许整棵漂到最新，靠补丁锁定子依赖版本的包继续种子法；(3) 重入闸门不能只比版本号——参照 lobsterai-unwrapped：「src 未变**且** `nix build .#<pkg>.npmDeps` 能过」才算跑完，并在脚本末尾再构建一次 `npmDeps`，把锁/哈希错误挡在提交前而不是留给 CI 兜底。脚本里所有 `nix-update`/`nix build` 都要用 `ROOT=$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel)` 包成 `(cd "$ROOT" && …)`，手跑时才不会因 cwd 不在仓库根而失败
- **上游连不上不等于哈希漂移：重算哈希的更新脚本必须区分「文件消失」与「传输失败」**：SakuraFrp 的镜像（`nya.globalslb.net`，Cloudflare 后面）对境外网络长期不可靠——回源失败给 521、13 MB 的 tar.zst 常只传到 4 MB 就被 RST（`nix store prefetch-file` 报 `HTTP error 200 (curl error: Stream error in the HTTP/2 framing layer)`）、连续请求后返回 429 `请求过于频繁，请 1 小时后再试`（明确写了避免多线程下载工具）。它的 `update.sh` 为防上游原地重发（3.1.8 就重发过，七个固定输出哈希全漂）每次运行都无条件重算全部哈希，于是上游抽风一次就等于每周 CI 必红，而仓库里的哈希其实是对的。规则：每个 prefetch 重试 3 次（递增退避）；失败后按错误分类——`HTTP error 404/410`（上游删档/改名）与「版本已变化」（必须拿到新哈希才能提交）永远硬失败；其余传输类错误在版本未变时降级为告警 + `exit 0` 且**不写文件**（没写就没有未验证的哈希），并跳过末尾的验证构建（它同样会因下载失败而红，判定要放在脚本里而不是靠构建兜底）。索引页取不到时同样跳过，索引取到但解不出版本号（上游改了目录结构）才硬失败
- **上游存在「不发 tag 的 release」时 nix-update 会把它当成最新版本，`--version-regex` 必须同时负责剥离 tag 前缀**：这类 release 在 `releases.atom` 里以 `untagged-<hex>` 出现，nix-update 1.16.0 的比较器把它排在 `2.8.9`、`3.0.0` 乃至 `10.0.0` **之上**（实测 `version_compare`），而 `find_prefixed_version` 在「最新 v-tag 恰好等于当前 rev」时主动弃权、回落到排序首位，于是每天都能「发现一个更新」；src 若写成 `rev = "v${finalAttrs.version}"`，拼出的 `vuntagged-…` 直接 404，哈希 echo 拿不到 `got:` 行而 FAILED，而那次错误改写已经先落进提交（实例：dsh-our-free-model 的 `dc157215`、`3e5d2414`）。修法给包传 `extraArgs = [ "--version-regex" "^v([0-9].*)$" ]` 只认它真实发版格式；注意**捕获组就是写进 `version` 的串**，所以纯黑名单式 `^(?!untagged-)(.*)$` 会把 `v` 一起捕获、变成 `vv2.8.9-…` 照样 404，前缀必须在 pattern 里被显式消费掉。untagged 条目要等它滑出 feed 最近 10 条窗口才自然消失，等新版本发出来是等不来的
- **`helpers/update.nix` 的并行回收会把「喂循环的进程替换」当成作业记账，从而每晚静默丢一个包**：`reap_one` 用 `wait -n -p PID` 收割任意一个已退出的后台作业，而 `while IFS= read -r PKG; do … done < <(jq -c '.[]' packages.json)` 的进程替换在 bash 5.x 里也是作业表里的条目。它的 PID 不在 `JOB_ATTR` 里，于是 `ATTR_PATH`/`LOG` 取空（控制台留一行 `cat: '': No such file or directory`）、状态 0 被算成一次「成功」，而 `RUNNING=$((RUNNING - 1))` 照减——计数器从此比真实少 1，收尾的 `while [ "$RUNNING" -gt 0 ]` 会在最后一个包还在跑时退出。三层静默叠加：被丢的包没有 `done`/`FAILED` 结论、不进 `update-results.json`、也不进 `update-rollback.jsonl`（所以不会被回滚），而它已经改写好的 version/hash 照样被 workflow 的 `git add .` 提交。实测本 fork 最近 8 次 auto-update run **全部**命中（`44223037853` 丢 axonhub，之后连续 6 次丢 `uncategorized-DataEraserC.webmux`，`44937334021` 丢 `cua-driver`；11-18 `69f5212e`、11-20 `3f58cc2e` 两条人工「pin the pnpm hash …」修补就是这类未验证落库的善后）。同一段代码在上游 `xddxdd/nur-packages` 最近 10 次 run 里 0 命中——上游 205 个包、脚本普遍短，drain 时不再有存活作业；本 fork 296 个包且有一批跑十几分钟的自定义 `update.sh`，才把长尾暴露出来。修法是在取到 PID 后、记账之前加一句 `[ -z "''${JOB_ATTR[$PID]:-}" ] && return 0`（不减 `RUNNING`）；**不要**改成「把进程替换换成临时文件」——那只堵住这一个来源，守卫对任何幻影作业都免疫。附带两个盲区：幻影的 `RUNNING` 只会偏小不会偏大，所以加守卫不会让 `wait -n` 空转；而 bot 用 `AUTOMERGE_TOKEN` 推的 `auto: update packages` 提交**不触发任何 workflow**（`cdf998ad` 与历史三个 auto 提交的 runs 数均为 0），这些 bump 从来没有 CI 构建兜底，Hydra 也只在有人推手动提交时才轮到它们
- **运行期产物（per-package 日志）不得在仓库内增删：nix-update 的整 flake 求值会按 git index 拷工作树，index 与磁盘不一致直接 abort**：`helpers/update.nix` 原先把 `UPDATE_LOG_DIR` 指到仓库内 `update-logs/`，launch 时建日志、成功时 `rm -f`；而 overlay 补丁过的 nix-update 用 `getFlake "path:…"` 直接求值工作树（见 `helpers/nix-update-overlay.nix`），Nix 的 git 源按 index 列文件再逐个拷贝——并行包求值期间另一个包成功删日志（或 `nix flake update` 改写 flake.lock），就报 `error: path '…/update-logs/<pkg>.log' does not exist`，与求值哪个包无关（实例：opencode2dsh 的失败日志里消失的却是 m365-copilot2api 的日志）。`.gitignore` 救不了：竞态发生在 index/磁盘一致性层。修法：活跃日志一律放仓库外 `mktemp -d`，drain loop 结束（不再有并行求值）后才把失败日志拷回 `UPDATE_LOG_DIR` 供 workflow 上传；成功日志直接在临时目录删

- 下游修订：「多源包的 sources.json 模式」一节的示例包列表在本 fork 含 `lantianCustomized.nginx`（上游原文示例为「fr24feed、dbip-lite、qemu-user-static、qq」）

## 源码管理

- 多源包使用 `sources.json` + `importJSON`/`fromJSON`（如 fr24feed、qemu-user-static、lantianCustomized.nginx），由包内 `update.sh` 整体重写（下游修订：上游原文此处的示例列表不含 `lantianCustomized.nginx`）
- **闭源预编译二进制不进 git，改放本仓库的 GitHub release 资产**：`fetchurl` 的 `url` 指向 `https://github.com/DataEraserC/nur-packages/releases/download/<tag>/<file>`，`hash` 用 `nix store prefetch-file --json <url>` 取值；仓库里已有先例（`alipan` 的 `aDrive` tag、`cisco-packet-tracer` 的 `lsof` 式 deb tag、`Adobe_Photoshop_CS6_appimage`）。理由：几 MB 的 `.so`/`.exe`/`.deb` 提交进 git 后每次 clone、CI checkout、`nix flake` 求值都要拖这份历史，且二进制无法 review、diff 无法读。建 release 时把 `SHA256SUMS` 一并上传，`notes` 里写清每个资产的来源、哈希与用途。注意 release 资产**不是** FOD 缓存：删掉 release 会让包永久不可构建，所以换版本时保留旧 tag。实例：`bstar`（见 `pkgs/uncategorized-DataEraserC/bstar/AGENTS.md`）
- **`fetchurl` 拉预编译产物要配 `dontUnpack = true` + `meta.sourceProvenance = with sourceTypes; [ binaryNativeCode ]`**：前者避免 stdenv 尝试解包一个 `.so`，后者让 Hydra/NUR 正确标注产物来源；`autoPatchelfHook` 仍照常对 `$out` 里的 `.so` 生效（实测 `bstar` 修完 RUNPATH 与改动前逐字节一致）

## Hydra 构建失败修复

当被要求修复 Hydra 构建失败时，按以下流程执行：

1. 访问 <https://hydra.lantian.pub/jobset/lantian/nur-packages>，进入最近一次构建（latest build）
2. 从该构建的 job 列表中找出所有失败的包
3. 逐个修复失败的包

不要凭猜测或历史构建判断失败项，一律以该 jobset 的最新构建为准。

### 必须同时检查评估错误

「Hydra 构建失败」包含两类失败，二者都要修：

- **评估错误（eval errors）**：求值阶段就失败的 job（如引用了已删除/改名的 nixpkgs 属性、`throw` 等），它们在 job 列表里根本不出现或只显示为空，只会出现在 jobset 的 Errors 标签页。**这类错误不会出现在构建失败列表里，容易漏修**。
- **构建失败（build failures）**：求值成功但构建失败的 job（`Failed` / `Dependency failed`）。

取完整失败清单的方法：

- 评估错误：取 <https://hydra.lantian.pub/jobset/lantian/nur-packages> 页面里最新的 eval id（`latest-eval`），再打开 `https://hydra.lantian.pub/eval/<id>/errors?full=1`。
- 构建失败：`https://hydra.lantian.pub/eval/<id>/builds`（`Accept: application/json`）返回该 eval 的全部 build，`buildstatus` 非 0 的即失败（1=Failed，2=Dependency failed）。jobset 页面默认的 Jobs 标签页只列 canonical 名，`uncategorized-` 等别名 job 会被漏掉。
- 依赖失败要顺着 `it-tools: Dependency failed` 之类的行找到真正失败的依赖 build 日志（`https://hydra.lantian.pub/build/<id>/nixlog/<n>` 会重定向到出错依赖的 drv 日志）。

### 已知易错点：fetchPnpmDeps 哈希在 GitHub Actions 上不可复现

it-tools 的 `pnpmDeps` 哈希会被 auto-update 反复改错（`ba9c1129` 手工修正后 `6362f6d4` 又改回错误值）。已定位为 **GHA runner 环境导致的 pnpm store 生成竞态**，不是 nixpkgs 版本差异：

- 从 GHA auto-update run 日志（`gh run view <id> --repo xddxdd/nur-packages --log`）确认该 run 用 `NIX_PATH=nixpkgs=channel:nixos-unstable`，而 `channels.nixos.org/nixos-unstable/git-revision` 当时和现在都是 `a7868a7…`，即与 flake.lock 钉住的 nixpkgs 完全相同。
- 用 channel a7868a7（默认 config）和 flake（带 allowUnfree 等 config）分别求值 `it-tools.pnpmDeps.drvPath`，得到同一个 drv `42x3kyifb9ds…`。同一个 drv、同一个 pnpm 11.27.0 / node 24.21.0 / sqlite 3.53.3，GHA 算出 `sha256-qfoBr6…`，兰天构建机算出 `sha256-Qn2DCJ…`。
- 即纯粹是构建环境/时序差异（nixpkgs issue #422889、#484013），GHA 产物在 hash mismatch 后即被丢弃，不在任何 store/cache 里，无法事后 diff。

**实测只影响 `fetcherVersion = 4`（pnpm 11）：**

- it-tools 用 `pnpm_11` + `fetcherVersion = 4`，GHA 与兰天哈希不一致，已实测复现。改用 `pnpm_10` + `fetcherVersion = 3` 不可行：it-tools 的 lockfile（pnpm 11 生成）在 `patchedDependencies:` 里存的是 pnpm 11 的补丁哈希，pnpm 10.34.5 校验时报 `ERR_PNPM_LOCKFILE_CONFIG_MISMATCH`。因此 it-tools 保持 `nix-update-script { extraArgs = [ "--src-only" ]; }`，auto-update 只更新 version/src，**不写 GHA 上算出的 pnpmDeps 哈希**；版本升级后哈希变旧、Hydra 报 FOD hash mismatch，需在可信构建机上手工刷新。
- axonhub 用 `pnpm_10` + `fetcherVersion = 3`，不受影响：GHA 算出的 `sha256-Juge/qz…` 与本地/远程构建机一致（pnpm 10.34.5 已含 10.29.0 的 `initStore` 修复）。历史上 axonhub 出现过的 vendorHash 被污染是 `passthru.pnpmDeps` 缺失导致的字段错位（见 commit `0aa06b4a`，由 `75b86aff` 修复），与哈希不可复现无关。因此 axonhub 保持普通 `nix-update-script { extraArgs = [ "--version" "unstable" ]; }`。

## 包元数据检查（check-package-meta）

每次 push 由 `.github/workflows/dataeraserc-build-cache.yml` 的 `check-package-meta` job 运行 `tools/check_package_meta.py`；失败不阻断构建，但会一直保持红叉。`nur-check` 等其它 job 不覆盖这些规则。

本地复现时，Nix 的缓存目录必须可写（沙箱里 `~/.cache/nix` 只读，否则报 `opening lock file ...: Read-only file system`）：

```bash
export XDG_CACHE_HOME=$PWD/.cache
python3 tools/check_package_meta.py
```

只想验证少量包时，导入该脚本并直接调用 `check_package((attr, False))`，避免 `nix search` 扫全仓库：

```python
import importlib.util
spec = importlib.util.spec_from_file_location("cpm", "tools/check_package_meta.py")
cpm = importlib.util.module_from_spec(spec); spec.loader.exec_module(cpm)
cpm.check_package(("packages.x86_64-linux.foo", False))
```

容易踩的规则（脚本实现，不是主观约定）：

- **`description` 不得以包名开头**：比较是 `description.lower().startswith(package_name.lower())`，`package_name` 取属性名（`fhs`、`bstar`、`XiaoMiToolV2` …）。所以 `fhs: FHS sandbox ...`、`cpolar: cpolar (Polar Cloud) ...` 都会被判违规；换成不以包名开头的说法。
- 其余 description 规则：首字母大写、不以 `a/an/the` 开头、不以句号结尾、不含 `. `（多句）。`version` 不以 `v` 开头；上游 tag 带 `v` 时，`version` 去掉前缀，更新脚本里 **URL 用带 `v` 的 tag、`version` 用去前缀值**（snell-server 的 `update.sh` 即此模式）。
- **分阶段脚本必须显式带 `runHook preX` / `runHook postX`**，包括自定义的 `unpackPhase`；只写 `installPhase` 的自定义内容同样要补。
- `license` / `homepage` / `maintainers` 必须非空：仓库自有 wrapper、示例包用仓库自身（MIT + 本仓库 URL）；聚合 `buildEnv` / FHS 环境用被聚合工具的 license；闭源二进制用 `licenses.unfree`。
- 检查会同时跑 `packages.*` 与 `legacyPackages.*` 两个命名空间，报错成对出现，改一处即可。

## Rust 源码包

- **`cargoBuildHook` 会带 `--target <triple>`，产物不在 `target/release/`**：Rust 派生里 cargo 命令由 `cargoBuildHook` 拼装，它无条件追加 `--target ${stdenv.hostPlatform.rust.rustcTargetSpec}`，因此 cdylib 实际落在 `target/<triple>/release/`（第 3 层）。写成 `find target -maxdepth 2 -name '*.so'` 会**静默匹配不到**，`installPhase` 仍然返回 0，但 `$out/lib` 是空的，只有回头检查产物才发现。安装路径统一写 `target/${stdenv.hostPlatform.rust.rustcTargetSpec}/release/<artifact>`；要钉某个 crate 时 `cargoTestFlags` 同理也要给。
- **依赖哈希用 `cargoHash`，不要提交本地 `./Cargo.lock`**：`cargoLock.lockFile = ./Cargo.lock` 虽不产生 IFD（不同于 `${finalAttrs.src}/Cargo.lock`），但 nix-update 不会改写仓库里的 lock 文件，版本升级后 lock 与新 Cargo.toml 失步才炸。用 `cargoHash` 时先填字面量占位哈希（`sha256-AAAA...=`），构建失败后从报错的 `got:` 行取真实值——**不要**用 `lib.fakeHash`。
- **cargo workspace 根在子目录的仓库，用 `cargoRoot` + `buildAndTestSubdir` 都指到子目录，多形态各出一个包**：仓库根只有 `package.json`、Rust workspace root 在 `desktop-tauri/src-tauri/`（该 `Cargo.toml` 同时是 package 与 workspace root）时，两个属性必须成对给——`cargoRoot` 只决定 `fetchCargoVendor` 与 `cargoSetupPostPatchHook` 去哪读 `Cargo.lock`，`buildAndTestSubdir` 才让 cargo 在子目录里跑（hook 不会把两者叠加）。在 workspace 根直接 `cargo build` 编的是 root package，所以 headless 包必须再用 `cargoBuildFlags`/`cargoTestFlags` 限定 `-p <server crate>`，否则会把 GUI 依赖树（tauri + webkit2gtk）拖进本该无 GUI 依赖的产物。同一棵源码树的多个形态若产物不同（服务端二进制 vs Tauri 壳）就出多个包，不要合成一个多输出 drv。
- **Rust 测试把状态写进 `$HOME` 时，`preCheck` 里先给一个可写 HOME**：凭证/密钥类实现常用 `$HOME/.<app>` 作为配置目录，而沙箱 HOME 是只读的 `/homeless-shelter`，测试会以 `Permission denied (os error 13)` 成片失败（agent2api 51 个用例），看起来像上游代码问题。`preCheck = ''export HOME=$(mktemp -d)''` 即可，别因为这个关 `doCheck`。能否共用一个 HOME 取决于测试自身的库目录：用 `std::env::temp_dir()+pid+序号` 隔离的可以共用，把库也放在配置目录下的不行。
- **Tauri 2 桌面端在 Nix 下的三处硬约定**：①`path().resource_dir()` 在 Linux 上是 `exe/../lib/<productName>`（productName 取自 `tauri.conf.json`），而 `bundle.resources` 里越出应用目录的 `..` 段会被映射成 `_up_`，所以资源要装到 `$out/lib/<productName>/_up_/<dir>`；②托盘 `libappindicator-sys` 是运行期 `dlopen("libayatana-appindicator3.so.1")`，没有 DT_NEEDED，`wrapGAppsHook3` 补的 rpath 管不到，必须 `makeWrapperArgs = [ "--prefix" "LD_LIBRARY_PATH" ":" (lib.makeLibraryPath [ libayatana-appindicator ]) ]`，否则启动即 panic；③`cargoInstallHook` 会把 `crate-type` 里的 cdylib/staticlib 一起拷进 `$out/lib`，`postInstall` 里删掉；二进制名是 cargo package 名（`mainBinaryName` 只影响 tauri 打包器），改名要在 `postInstall` 做——`postFixup` 时 wrapGAppsHook 已按旧名包好了。上游只出 Windows/macOS 安装包（`bundle.targets = ["nsis"]`）时，Linux 桌面端只能源码构建。

## 构建期测试与打包产物的顺序

- **上游测试里 shell 出 `git show`/`git archive`/`git log` 的，在 Nix 沙箱里必然不可行，要按「无历史」设计**：`fetchFromGitHub` 的树只有 `.gitignore`/`.gitattributes`、没有 `.git`，`fetchgit` 也救不了——本机 Nix 的 `builtins.fetchGit`（连 `allRefs = true` + `file://` 克隆都验过）存进 store 的同样是不含 `.git` 的树，所以两条路都拿不到对象库。checkPhase 里惯用的 `git init -q` 只造出零对象的空仓库，git 解析不到 rev 时会**回退去查工作区**，于是报出误导性的 `path '<file>' exists on disk, but not in '<rev>'`（真实原因是零对象库，不是文件缺失；代码看着完全相干、极难第一时间定位）。三种处理：①测试只是检查脏工作区/`git describe` 之类可降级的，`git init` 后按需打 tag 或改读 `package.json`；②测试的**全部价值**就在历史版本回放（升级器/迁移回归），沙箱里无法成立，就在 `postPatch` 里 `substituteInPlace` 删掉 `test-all.mjs` 之类运行器里对应的条目并写注释说明，其余套件照跑、`doCheck` 保持开启，别整个关掉 `doCheck`；③真要保留检查，把历史版本的 tarball 作为额外 FOD 引入，把脚本里的 git 调用改成读那些目录。删条目时**连同行尾换行一起替换**（`--replace-fail "<整行>\n" ""`），只删行内容会留下空行或悬空注释（实例：dsh-our-free-model-standalone 的 `legacy-upgrade`）
- **Node 测试用 `new URL(...).pathname` 拼路径时，`replace(/^\//, "")` 在 Linux 上会把绝对路径变成相对路径**：那一步本意是处理 Windows 的 `/C:/...`，在 Linux 上却让 `path.join(libDir, ...)` 得到 `build/source/lib/engines` 这种相对 cwd 的路径，于是报 `ENOENT: scandir 'build/source/lib/engines'`（看着像源码缺目录，其实是路径拼错）。修法是用 `fileURLToPath(new URL("..", import.meta.url))` 取根目录、再 `path.join(root, "lib")`，用独立补丁文件改掉脚本即可继续跑完整套件，不要因此关 `doCheck`（dsh-free-search 的 `assert-lossless-output.mjs` 实例）
- **`checkPhase` 早于 `installPhase` / `postInstall`**：只在 `postInstall` 落盘的东西（从别的派生拷来的原生库、生成的文件）在测试阶段都不存在。若测试要读它，必须同时在 `preCheck` 里准备一份。否则现象是测试拿到「不可用」的降级结果（如 503）而不是直接报错，很容易被误判成功能正常。反过来，让测试断言 200 而不是写 `if (!available) return` 跳过，等于在构建期真的把接口跑了一遍，更有价值。

## 用独立命名的 stdio 代理补齐上游 CLI 的 ACP 能力

- **消费端有通用外部 ACP 声明时，代理保持独立命名，不 shadow vendor 命令**：`codebuddy-acp` 只公开 `bin/codebuddy-acp`；WebMux 的 `WEBMUX_ACP_AGENTS` 分别声明 launch、ACP 与 resume argv，不要求三者的 executable 与稳定 agent ID 同名。这样 vendor `codebuddy` 仍由原包拥有，代理不会改变系统 PATH 上既有命令的含义
- **需要原样 exec 的入口直接安装 ELF，vendor 默认路径用 ldflags 注入**：Nix 以 `-X main.defaultRealBinary=${lib.getExe codebuddy}` 编译默认路径，caller 的非空 `CODEBUDDY_ACP_REAL` 仍可覆盖；非 stdio 路径把 caller 的 `os.Args[0]`、其余 argv 与 `os.Environ()` 原样交给 `syscall.Exec`。不要在公开入口外再套 `makeWrapper --set CODEBUDDY_ACP_REAL`：wrapper 会把 proxy 看到的 argv0 改成私有可执行路径并向 caller 环境注入变量，破坏透明透传。安装检查同时断言唯一公开 bin 是直接 ELF、无 libexec wrapper，并在 unset override 时验证 vendor `--version`
- **代理只改该改的帧，其余逐行透传**：`codebuddy-acp` 仅在 `initialize` 响应里注入上游缺失的 `sessionCapabilities.list`、并把 `session/list` 截在自己这里应答，其余 JSON-RPC 原样双向转发；不选择 stdio ACP 时直接 `syscall.Exec` vendor，使 TUI 与 print 等行为和开销保持不变
- **派生补丁里的文案跟随上游的分层，不要因为"上游是中文项目"就一律写中文**：webmux 没有 i18n 框架（无 gettext/go-i18n/多语言资源，前端字符串也硬编码），但两类文案语言不同——**面向用户的**（API 返回、hybrid 切换失败原因、tray 菜单）写简体中文，**面向开发者/只进日志的**（`slog` 字段、`http.Error`、内部校验错误）写英文。判断标准看**消费方**：错误最终出现在 UI 就中文，只被 `slog.Warn(..., "err", err)` 打出来就英文；领域术语（worktree、session/list、ACP、acpArg）两种都保留英文原词
- **`session/list` 的数据从 CLI 自己的落盘会话推导，字段语义必须与消费端的解析方式对齐**：`updatedAt` 取 `.jsonl` 的 mtime 并格式化成 RFC3339Nano（消费端用 `time.Parse(time.RFC3339Nano, ...)`，格式不符的会话永远不入选且**不会报错**，现象只是"看起来没有会话"）；`cwd` 从文件头部记录里恢复，不要按目录名反推（slug 有损）；`title` 取首条用户消息截断。上游若把会话落盘位置改成可配置目录，要跟着 `CODEBUDDY_CONFIG_DIR` 走而不是硬编码 `$HOME/.codebuddy`

## 预编译二进制包

- **升级后 autoPatchelf 报缺库时按库补齐 `buildInputs` 与 wrapper 的 `LD_LIBRARY_PATH`**：上游新增 Qt 插件会引入新的动态依赖，缺 `libGL`/`libEGL` 用 `libglvnd`，另按报错补 `wayland`、`libdrm`、`libxkbcommon` 与对应 `libxcb-*` 顶层包（注意当前 nixpkgs 属性名是 `libxcb-cursor`、`libxcb-wm` 等，不是 `xcb-util-*`）；MIO_KITCHEN_bin V5.0.3.R1 新增 PySide6 Qt wayland 插件实例

## 更新脚本

- **需要查询 GitHub release 的 update.sh 必须复用 `tools/github-api.sh`**：共享 runner 未认证 IP 的 REST 配额只有 60 次/小时，直接 `curl https://api.github.com/...` 会 403；source 仓库根 helper 并调用 `gh_latest_tag`/`gh_api`/`gh_release_assets`，它优先用 `GITHUB_TOKEN`/`GH_TOKEN`，失败时回退到 releases 重定向和 `releases.atom`（v2ray-rules-dat、wechat_dev_tools_appimage 的 403 实例）
- **auto-update workflow 允许失败后继续提交，但最终 job 状态必须反映失败**：`Update packages` 保持 `continue-on-error: true` 以便回滚失败包、上传日志、提交成功包，但 `dataeraserc-auto-update.yml` 末尾 `Fail if any package update failed`（`if: always()`）会在 `update-results.json` 有 `failed` 条目或 update 步骤 outcome 非 success 时把 job 标红；summary 同时单列 `allowed-failure` 数量，避免整轮 run 在静默失败包的情况下显示绿色。
- **更新脚本的验证构建只构建 FOD，不整包构建**：大 Rust/内核项目整包编译会超 `UPDATE_PACKAGE_TIMEOUT=1800s`（instance: codeg-server-nightly 的 cargo vendor + 编译，以及 dsh-ego-browser）；`fod_hash` 已通过真实 FOD 构建拿到哈希后，脚本只构建对应 FOD（`.#<pkg>.src`、`.npmDeps`，或直接 `nix build` `fetchFromGitHub` 表达式）并校验写入的哈希字段，完整闭包交给 `dataeraserc-build-cache.yml`。
- **发布 tag 元数据自相矛盾的包要在 update.sh 里跳过坏版本**：上游可能把 `package.json` 升到新版本却忘记重新生成/签名 manifest（实例：dsh-our-free-model v3.2.8 的 `feed/manifest.json` 停在 3.1.2、`catalog/integrity.json` 停在 3.2.7，`build-manifest --check` 失败）。不要为坏 tag 关测试或放宽校验；通过 `tools/github-api.sh` 的 `gh_release_tags` 从新到旧找元数据自洽的最新 tag，跳过坏版本（`nix-update --version <good>`），等上游修复后自动恢复。
