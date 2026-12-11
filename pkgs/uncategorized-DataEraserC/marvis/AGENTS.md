# Marvis (腾讯马维斯)

## 来源

- 官网 `marvis.qq.com` 只发布 Windows / macOS / Android / iOS / 鸿蒙包；Linux
  客户端只在银河麒麟、统信 UOS、deepin 应用商店分发。
- 可复现的源是统信 apt 池：`com.tencent.marvis` 的 `Filename`/`SHA256` 都在
  `https://com-store-packages.uniontech.com/appstore/dists/eagle/appstore/binary-<arch>/Packages.gz`
  里，`update.sh` 从该索引取版本与哈希。
- deb 的 CDN 对不带商店 User-Agent 的请求返回 403，`fetchurl` 必须带
  `--user-agent deepin-app-store` 与 appstore Referer，否则更新和构建都会失败。
- 包是闭源的（`licenses.unfree`），且单架构安装后约 4 GiB；`dontStrip` 不能省，
  否则内置的 Python 3.11 / PyInstaller 运行时会被 strip 成不可用。

## 运行期

- Linux 上 Electron 的 userData 是 `~/.config/Marvis`（app 名 Marvis），私有数据
  在其下 `MarvisData`；`modules.agent-accounts` 用独立 `XDG_CONFIG_HOME` 做多账号。
- 设备 GUID 由 `/etc/machine-id` 派生，多实例需要 per-instance machine-id。
- `UOS_KB_FILES_ROOT = /opt/apps/com.tencent.marvis/files` 只用于
  `isUosStoreRuntime()` 的精确路径判断；Nix 安装路径不匹配时只是跳过 UOS
  知识库兼容筛选，不影响启动，不需要 bind mount 该 FHS 路径。
- 1.0.4 的 Linux 构建里 `ENABLE_AUTO_UPDATE_CHECK = false`，不会尝试写入
  store；升级仍由本包的 `update.sh` 完成。
- `run.sh` 用 `--disable-setuid-sandbox`，wrapper 沿用该参数；store 里的
  `chrome-sandbox` 不能 setuid。

## 验证

- `nix build .#marvis`
- `$out/bin/marvis --version` 不可用（应用没有该参数）；需要 GUI 冒烟时在
  Xvfb 下启动并确认进程存活，再检查 `~/.config/Marvis` 是否生成。
