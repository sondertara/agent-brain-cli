# agent-brain-cli

轻量、纯文件优先的多 Agent 统一记忆与 Skill 治理 CLI（**Basic Memory + 本地 `Qwen3-Embedding-0.6B` + 纯文本 Data Vault + 两阶段作用域混合召回 Hook**）。

## 1. 架构特点

- **代码与数据彻底分离**：
  - 本仓库只放工具源码，安装到 `~/.local/share/agent-brain/venv` 并暴露唯一命令 `~/.local/bin/agent-brain`；
  - 个人记忆与跨项目自定义 Skill 存在独立的纯文本数据仓 `storage.data_dir`（默认 `~/agent-brain`），可直接推私有 Git 跨设备同步，零工具脚本污染。
- **内置元技能 vs 用户 Skill 隔离**：
  - 5 个内置元技能释放到 `~/.local/share/agent-brain/builtin-skills/`，卸载时自动清理；
  - `<data_dir>/skills/` 中的用户自建通用 Skill 软链至 `~/.agents/skills/` 等目录，卸载时默认**实体还原**（`materialize`）回标准目录，零数据丢失。
- **非 Git / 中文目录 / 子目录兼容**：`agent-brain project init` 通过 `~/.local/state/agent-brain/projects.json` 做最长路径前缀绑定，不向目标项目写任何隐藏空目录。

## 2. 安装、升级与卸载

### 在线一键安装与卸载（`curl | bash`）

```bash
# 一键安装（自动写入 ~/.config/agent-brain/config.toml 并接入所有本机 Agent）
curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash
agent-brain doctor

# 日常原地升级（或指定 --repo-url / --ref）
agent-brain update

# 一键卸载（即使本地已无可执行文件也支持自包含清理；用户自定义 Skill 默认实体还原）
curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash -s -- --uninstall
```

### 内网离线部署包（GitHub Release）

从 [Releases](https://github.com/sondertara/agent-brain-cli/releases/tag/v0.1.0) 下载完整离线包（含 `Qwen3-Embedding-0.6B-Q8_0.gguf`、`llama-server`、`uv`、独立 `cpython-3.12` 与 149 个 `.whl`）：

```bash
sha256sum -c agent-brain-bundle-*.tar.gz.sha256
tar -xzf agent-brain-bundle-*.tar.gz
cd agent-brain-bundle
bash install.sh
agent-brain doctor

# 后续版本离线原地升级
agent-brain update --bundle /path/to/agent-brain-bundle-*.tar.gz
```

## 3. CLI 命令速查

```bash
agent-brain status                                  # 快速只读概览（<0.2s）
agent-brain doctor [--fix] [--reindex]              # 全链路体检；加 --fix 自动收敛/修复配置、软链与索引
agent-brain config                                  # 打印 ~/.config/agent-brain/config.toml
agent-brain config set storage.data_dir=~/notes/brain
agent-brain config set embedding.model=... embedding.dimensions=768   # 修改后自动收敛生效（加 --no-apply 可仅保存）
agent-brain project init [dir] [--slug <name>]      # 为 Git 或非 Git 目录绑定项目记忆
agent-brain project list
agent-brain project rm <slug-or-dir> [--purge]
agent-brain recall "<query>" [--cwd <dir>] [--explain] # 按作用域与混合检索测试/召回观察条目
agent-brain update [--bundle <tar.gz>] [--repo-url <url>] [--ref <rev>]  # 在线/离线原地升级
agent-brain uninstall [--purge-data] [--remove-embed] [--unlink-skills]
```

## 4. 源码结构与测试

```text
src/agent_brain/
├── core/          # RuntimeEnv 依赖注入上下文与 FilePatcher 原子修补器
├── backends/      # BasicMemoryClient 外部网关与 Embedding 探活
├── recall.py      # 作用域过滤 + 向量/词法混合召回 + 后台脏索引同步
├── hook.py        # 两阶段 Hook：SessionStart 基线 + 首轮提问增量召回
├── integrations/  # 6 宿主 Adapter (Antigravity/Claude/Cursor/OMP/Codex/OpenCode v1 & v2) + SkillManager
└── assets/        # builtin_skills / plugins / project_templates / rules / systemd / vault_skeleton
```

```bash
# 运行标准库单元测试（沙箱隔离，不触碰真实宿主配置）
PYTHONPATH=src python3 -m unittest discover -s tests -v
```

## 5. 构建离线部署包（CI 自动发版 & 本地自用）

- **GitHub Actions 自动构建**：推送 `v*` 标签（或在 Actions 页面手动触发 `Release Offline Bundle`），云端 Runner 会自动执行 `--download-embed` 打包、沙箱端到端 `doctor` 冒烟验证，并将离线包与 `.sha256` 发布至 GitHub Release。
- **本地打包自用 / 内网拷贝**：

```bash
# 使用本机已有 embed 包
bash scripts/build-offline-bundle.sh \
  --embed-bundle /path/to/omp-embed-bundle-20261127.tar.gz \
  --output /path/to/agent-brain-bundle.tar.gz

# 或在线自动拉取 llama.cpp 与 Qwen3-Embedding-0.6B-Q8_0.gguf
bash scripts/build-offline-bundle.sh --download-embed --output /path/to/agent-brain-bundle.tar.gz
```
