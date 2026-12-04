# box-agent（开源版 Box-Agent，源码构建）

上游：<https://github.com/Raccoon-Office/Box-Agent>（MIT）。版本 1.0.0，但仓库没有 `1.0.0` tag（最新 tag 是 v0.9.8），按 main 的 commit `f1eb32d93b6503ecdf5c13f901d678b736ae8a49`（2026-11-30）取源码，因此版本号为 `1.0.0-unstable-2026-11-30`。

## 为什么不复用 xiaohuanxiong-box-agent

`xiaohuanxiong-box-agent` 从桌面端 `.deb` 抽出的是厂商自行打包的 PyInstaller 二进制（unfree），快照日期为 2026-11-09；本包从源码构建，便于独立升级和审计。两者同属 1.0.0，但不是逐字节一致。

## 依赖 pin

上游 pyproject 严格固定 `mcp==1.19.0`、`openai==2.8.0`、`websockets>=15,<16`，而 nixpkgs 默认版本更新且 API 不兼容。这里用 `overrideAttrs` + `fetchPypi` 锁定精确版本；这些旧版本的 nixpkgs 测试套件不适用，已设 `doCheck=false; doInstallCheck=false;`，以 `pythonImportsCheck` 为准。openai 2.8.0 还需要追加 `hatch-fancy-pypi-readme` 并放宽 `hatchling` 版本 pin；mcp 1.19.0 需要补 `httpx-sse` / `pydantic-settings`。

## 冒烟验证

```
BOX_AGENT_HOME=$(mktemp -d) result/bin/box-agent-acp
```

喂一行 `initialize` JSON-RPC，应返回 `agentInfo.name = "box-agent"`，`agentCapabilities.loadSession = true`。注意 `config.yaml` 不存在时 runtime 会自己生成默认配置；开箱即用的 hosted API base 是 `https://xiaohuanxiong.com/api/web/llm/v2`，凭据由宿主包装器写入的 `auth.json` 提供。

本包不与 `xiaohuanxiong-box-agent` 冲突：它不进 `environment.systemPackages`，只由 `box-agent-acp` 包装器通过 ldflags 绝对 store path 引用。
