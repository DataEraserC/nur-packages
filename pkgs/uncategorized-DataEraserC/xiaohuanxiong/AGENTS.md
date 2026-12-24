# xiaohuanxiong 维护说明

- 自 1.3.7 起 `opt/商汤小浣熊/raccoon-ai` 是启动脚本，真正的 Electron ELF 改名 `raccoon-ai.bin`（脚本用 `readlink -f "$0"` 拼出 `.bin`）。手动 `patchelf --set-interpreter` 的对象必须用 `raccoon-ai.bin`；对 shell 脚本执行 patchelf 会以 `patchelf: not an ELF executable` 中止安装。
