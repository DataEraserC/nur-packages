# doubao-desktop（豆包电脑版 · Windows 版经 Wine 封装）

## 为什么是 Wine，而不是 macOS 版

豆包电脑版官方只有 Windows 与 macOS 两个桌面安装包，没有 Linux 原生版。在
Linux/NixOS 上的可行性与取舍：

- **macOS 版：不可行。** 它是面向 macOS 的 Mach-O（arm64）应用，依赖 macOS 的
  dyld / AppKit / Metal。Linux 内核无法执行 Mach-O，Wine 只实现 Win32 PE 而不实现
  macOS，故在 NixOS 上无法运行。排除。
- **Windows 版：可行。** 豆包电脑版是一个 Chromium 应用（Windows 上是 `Doubao.exe`），
  社区已验证在 Ubuntu/Kali + Wine 11 下可原生窗口运行（见
  [quyinrui/kali-doubao](https://github.com/quyinrui/kali-doubao)，实测豆包 2.39.20 /
  Chromium 147：界面、登录、对话、技能入口均正常）。

所以走 **Windows 版 + Wine**。

## 为什么不 `fetchurl` 官方安装包

官方安装包下载走的是登录态接口：网页 `download` 由 `/samantha/aispace/get_download_info`
下发 URL，未登录直接返回 `login invalid`（未认证无法拿到稳定直链），且这是字节跳动的闭源
分发物，不应由本仓库转存分发。因此本包**不下载、不内置**安装包，只提供：

1. Wine 运行环境；
2. 一个私有的、每用户独立的 Wine 前缀管理；
3. 首次运行时用官方安装包在该前缀内完成安装，之后直接拉起 `Doubao.exe`。

这与 `kali-doubao` 的思路一致（它同样要求用户自备官方安装包）。

## 用法

```bash
# 1) 在一台已登录豆包的 Windows 机器上取得官方安装包 Doubao-setup.exe，
#    或从登录后的官网下载。放到：
mkdir -p ~/.local/share/doubao-desktop/installer
cp Doubao-setup.exe ~/.local/share/doubao-desktop/installer/
# 2) 首次运行会自动在该前缀里静默安装并启动：
doubao-desktop
```

也可显式指定安装包与前缀：

```bash
DOUBAO_INSTALLER=/path/to/Doubao-setup.exe \
DOUBAO_WINEPREFIX=~/.local/share/doubao-desktop/prefix \
doubao-desktop
```

中文界面建议准备 CJK 字体，运行时拷贝进前缀：

```bash
DOUBAO_CJK_FONT=$(nix build --no-link --print-out-paths nixpkgs#noto-fonts-cjk-sans)/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc doubao-desktop
```

真实 GUI 启动无法在本仓库的构建沙箱（无显示器、无登录态安装包）内验证，故本包只保证
构建与静态产物正确；Wine 下能否显示窗口属于运行期，需在桌面会话中实测。

## Wine 前缀排错

- **nixpkgs 顶层 `wine` 是 32 位 wine32，64 位 Windows 程序必须用
  `wineWow64Packages.full`**。wine32 即使在 `WINEARCH=win64` 下也会创建 32 位前缀
  （`system.reg` 里 `#arch=win32`），随后同环境里的 `wine` 全部报
  `WINEARCH set to win64 but ... is a 32-bit installation`，静默安装不会执行但退出码
  仍为 0。本包最初误用 `wine` 导致该问题，改用 `wineWow64Packages.full`
  （`wine-wow64-11.0`，含 `lib/wine/x86_64-unix` 与 `x86_64-windows`）后解决。
- 若已存在的前缀是 32 位（`system.reg` 中 `#arch=win32`），启动器设置
  `WINEARCH=win64` 后每次调用 wine 都会报
  `WINEARCH set to win64 but ... is a 32-bit installation`，随后静默安装也不会执行。
  启动器现已检查 `system.reg` 的 `#arch=win64` 标记，把不兼容前缀移到
  `prefix.incompatible.<时间戳>` 后重建，不会删除用户数据。
- Wine 11 下官方安装包（9 MB 的 `doubao_client_*_ext.exe`）可用 `wine <installer> /S`
  完成静默安装，安装到
  `drive_c/users/<用户>/AppData/Local/Doubao/Application/`。
- 安装后前缀里有多个 `Doubao.exe`（`Application/app/Doubao.exe`、
  `Application/Doubao.exe`、`Application/app/launcher/Doubao.exe`），启动器优先选
  `Application/app/Doubao.exe`（主程序），其次 `Application/Doubao.exe`，最后任意匹配。

## 启动白屏（实际是回退到 Wine Wayland 驱动）

- 本机（NixOS GNOME Wayland + NVIDIA）实测确认：白窗不是 Chromium GPU
  参数问题，而是 Wine 的 `explorer` 按 `x11,wayland` 顺序选图形驱动时，
  `winex11` 因 X11 认证失败（日志 `Authorization required, but no
  authorization protocol specified`）打不开 display，于是静默回退到
  `winewayland.drv`；后者在 NVIDIA 上报
  `MESA-EGL: warning: egl: failed to create dri2 screen`，只给出空白白窗。
  此时进程在跑，但 `xprop -root _NET_CLIENT_LIST` 里没有窗口。
- 认证失败的来源：GNOME 的 XWayland 重启后会生成新的
  `$XDG_RUNTIME_DIR/.mutter-Xwaylandauth.*`，长寿 shell / tmux 里仍指向旧的
  auth 文件。启动器现在在 `DISPLAY` 存在时若发现更新的 auth 文件就把
  `XAUTHORITY` 切到最新一份；修复后 `xdotool search --name 豆包` 能找到 X11
  窗口且页面正常渲染。
- HiDPI：Wine 报告 96 DPI，Chromium 默认 `--device-scale-factor=1`，在
  GNOME 200% 缩放（`Xft.dpi: 192`）下界面很小。启动器通过 `xrdb -query`
  读取 `Xft.dpi` 并传 `--force-device-scale-factor`，使界面按桌面缩放显示。
- 其他参数仍沿用 `quyinrui/kali-doubao` 的实测组合：从
  `Application/app/Doubao.exe`（主程序，不是 `Application/Doubao.exe`
  启动器）直接启动，并带 `--disable-gpu --disable-gpu-compositing
  --enable-low-end-device-mode --js-flags=--max-old-space-size=768
  --renderer-process-limit=4 --disk-cache-size=268435456`，同时设置
  `WINEDLLOVERRIDES=mscoree,mshtml=`、`WINEFSYNC=1`、`WINEDEBUG=-all`。
- 官方安装器安装完成后会自己拉起一次无参数的豆包；首次安装必须用
  `wineserver -k` + `wineserver -w` 杀掉这个实例，再由启动器启动，否则单
  实例机制会激活那个实例。
- 客户端常驻内存较高（多个 renderer 进程，未限内存时 8–10 GB），低内存参数
  同时降低触发 OOM 的风险。

## 签到失效与票据库（BDTicket）

Wine 下「每日签到」永远不触发，日志持续刷
`[BDTicket SDK] Generate private key fail: Failed to save private key to storage, type:ree`
与 `empty ree tssign`，`User Data/bdticket/BDTicketData/data.mdb` 自安装起从不被写入。
原因不是权限、磁盘或 Wine 版本（10.0、11.0、staging 11.21 现象一致），而是 Win32 section 语义：

- bdticket 内嵌的 LMDB 用 10 MB mapsize 打开只有 8 KB 的 `data.mdb`；
- `NtCreateSection` 的 `MaximumSize` 为 NULL，section 按文件真实大小建成 8192 字节；
- `NtMapViewOfSection` 申请 10 MB 视图，Wine 返回 `STATUS_INVALID_VIEW_SIZE (0xC000001F)`
  （Windows 把超界视图截断到 section 大小，不会报错）；
- 该 NTSTATUS 折成 `EACCES(5)` 成为 `mdb_env_open` 返回值，`StorageKit::Initialize` 不置就绪位，
  之后每次保存私钥零 I/O 直接失败。

用 mingw 写 PE 直接调 `bdticket.dll` 的内部 LMDB（`mdb_env_create` RVA `0x136290`、
`mdb_env_set_mapsize` `0x136338`、`mdb_env_open` `0x1365d5`）即可复现：同一份真实 8 KB 文件
`rc=5`，`truncate -s 10M` 后 `rc=0`；把 `NtMapViewOfSection` 的 `ViewSize` 夹到 8192 同样 `rc=0`。

启动器因此在启动前把已存在的 `data.mdb` 扩到 10 MB（幂等、只扩不缩、首次改动留 `.bak`）。
预创建空文件不可行：全零 10 MB 文件被 LMDB 判 `MDB_INVALID(-30793)`，必须由 LMDB 自己先写出
8 KB 骨架，所以新前缀的第一次启动仍会失败一次，从第二次启动起正常。
