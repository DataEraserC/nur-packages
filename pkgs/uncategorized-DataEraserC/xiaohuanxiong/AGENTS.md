# xiaohuanxiong 维护说明

- 自 1.3.7 起 `opt/商汤小浣熊/raccoon-ai` 是启动脚本，真正的 Electron ELF 改名 `raccoon-ai.bin`（脚本用 `readlink -f "$0"` 拼出 `.bin`）。手动 `patchelf --set-interpreter` 的对象必须用 `raccoon-ai.bin`；对 shell 脚本执行 patchelf 会以 `patchelf: not an ELF executable` 中止安装。
- deb 自带 `libgbm.so.1` 的 `DT_NEEDED` 含 `libwayland-server.so.0`，且二进制 RUNPATH 的 `$ORIGIN` 优先于 `LD_LIBRARY_PATH`，所以 `libraries` 必须包含 `wayland`，否则启动即报 `libwayland-server.so.0: cannot open shared object file`。
- **下载索引与 CDN 会对共享 CI IP 或 HEAD 请求返回 403/超时**：`latest_url` 用不带 `-L` 的 GET 读 `Location` 头，带浏览器请求头、在 `xiaohuanxiong.com` 与 `www.xiaohuanxiong.com` 之间交替重试 8 次（最多 30s 退避，总预算约 2–3 分钟），并保留 curl stderr 与 HTTP 状态码用于诊断；`nix store prefetch-file` 同样重试 5 次。脚本用同目录临时文件 + `os.replace` 原子替换 `default.nix`，避免并行 auto-update 求值截断文件。
