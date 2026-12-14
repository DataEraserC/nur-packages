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
- 安装后前缀里有多个 `Doubao.exe`（`Application/Doubao.exe`、`app/Doubao.exe`、
  `app/launcher/Doubao.exe`），启动器优先选 `Application/Doubao.exe`（主入口，旁边有
  `Doubao.ini`），找不到时才回退到任意匹配。
