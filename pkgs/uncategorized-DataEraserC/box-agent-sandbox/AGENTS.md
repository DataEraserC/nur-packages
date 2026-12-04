# box-agent-sandbox

Box-Agent 运行时要求宿主提供的两样东西：`execute_code` 用的 Python（`bin/python`）和冻结版的登录 shell（`bin/bash`）。不进 `environment.systemPackages`，只由 `xiaohuanxiong-acp` / `box-agent-acp` 经 ldflags 以绝对 store path 引用。

- **这是宿主契约，不是打包时的顺手补充**：运行时的 `manifest.json` 声明 `"external_python_sandbox": true`，官方桌面端用 `BOX_AGENT_SANDBOX_PYTHON` 传入一个 python-build-standalone。拿不到时运行时退回进程内内核并报 `KERNEL_START_FAILED: ipykernel.inprocess not available`，该内核没有打进厂商包。`python3.withPackages` 的清单即 `SandboxEnvironment._REQUIRED_MODULES`（21 项，含 pip），运行时逐个探测、缺什么装什么。
- **`bin/python` 是 shim，不能是 symlink**：冻结版的 PyInstaller 引导程序把 `libexec/box-agent-runtime/bin/_internal` 放到所有子进程 `LD_LIBRARY_PATH` 的最前面，其中的 `libstdc++.so.6` 只到 `GLIBCXX_3.4.25`，会话里的 `nix`、`node`、系统 Python 的 `pyexpat` 和一切 nix 构建的 Python C++ 扩展都会因此失效。shim 在 `execv` 前剔除这一项并追加 `${stdenv.cc.cc.lib}/lib`；裸 Python 同样中招。
- **`pip` 的落点**：shim 预建 `$BOX_AGENT_HOME/runtime-packages` 并设 `PIP_TARGET`。nixpkgs 的 pip 受 PEP 668 限制，不设则运行时的自动装包与会话内的 `%pip` 都失败；内核也只在该目录已存在时才把它放进 `PYTHONPATH`。
- **`bin/bash` 只给冻结版**：运行时的 bash 工具先看 `$SHELL`（名字是 bash 就直接用），否则依次找 `/bin/bash`、`/usr/bin/bash`、PATH，所以桥把 `SHELL` 指到这里（`$SHELL` 是别的 shell 时改把本目录放到 PATH 最前）。shim 剔除同一项 `LD_LIBRARY_PATH` 后转交给 PATH 上真正的 bash。源码构建版没有这个泄漏，不注入。
- **升级 `xiaohuanxiong` / `box-agent` 时复查两个前提**：运行时是否仍要求外部内核（不再要求则 `bin/python` 可删），引导程序是否仍改写子进程的 `LD_LIBRARY_PATH`（不再改写则两个 shim 可删）。`xiaohuanxiong-acp` 的安装检查只覆盖后者。
- 验证：安装检查导入 `ipykernel_launcher`、numpy、pandas、sklearn、pypdf；端到端用本地 mock 模型驱动真实桥（不消耗模型额度），`execute_code` 与 bash 工具各跑一次，确认会话内 `LD_LIBRARY_PATH` 未设置、`nix --version` 可用。
