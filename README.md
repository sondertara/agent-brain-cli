# agent-brain-cli (v2)

零依赖、纯文件优先的多 Agent 统一记忆与 Skill 治理 CLI —— **纯 Go 静态单二进制（`CGO_ENABLED=0`） + L0/L1/L2 三层记忆架构 + 内嵌 SQLite FTS5 + 跨宿主 L2 会话归档与动作遥测 + 7 工具 stdio MCP**。

## 1. 核心架构（L0 / L1 / L2）

- **单静态二进制（~7.7 MB）**：纯 Go 编译（内嵌 `modernc.org/sqlite` FTS5），零 Python 依赖、零 `llama-server` 常驻内存、零 glibc 版本门槛（麒麟 V10 / glibc 2.31 开箱即用）。
- **L0 热缓存 + L1 高嗅觉索引（仅 `SessionStart` 一次性注入，`<10ms`）**：
  - 彻底移除逐轮盲注 Hook（`PreInvocation` / `UserPromptSubmit` / `prompt-submit`），**100% 保护 Prompt Cache**，彻底杜绝大段代码粘贴触发误召回。
  - L0 仅包含：`core/profile.md` + 命中当前工作区文件的 domain 卡片 + 当前活跃项目 `pitfalls.md`（自动附带 Git 代码锚点过期检测 `⚠ anchor ... modified`）。
  - L1 仅包含未加载领域卡片、Playbook 标题/标签及跨项目目录的一行索引，供 Agent 按需精准拉取。
- **L2 跨宿主无损会话归档**：增量索引本机 Antigravity、OMP、OpenCode v2 SQLite、Claude Code 原始会话到衍生索引 `~/.local/state/agent-brain/index.db`，随时重建不污染纯文本数据仓。
- **内置记忆治理机制**：
  - **Memory Defense**：写入时硬拦截私钥、API Key、Token 与内联凭据；L2 会话入库时自动脱敏为 `[REDACTED:<rule>]`。
  - **Supersession（演进取代）**：通过 `memory_supersede` / `agent-brain supersede` 标记旧观察为 `[superseded:<new_id> | rationale:...]`，默认检索和 L0 注入自动隐藏旧结论并保留历史谱系。
  - **Git Code-Anchor 过期检测**：观察附带 `anchor:<path>@<sha>` 时，`SessionStart` 批量比对 `git diff --name-only` 并标注潜在过期提醒。
- **代码、索引与数据彻底分离**：
  - 个人记忆与自定义跨项目 Skill 存于纯文本数据仓 `storage.data_dir`（默认 `~/agent-brain`），可直接推私有 Git 同步；
  - 衍生 FTS5 索引位于 `~/.local/state/agent-brain/index.db`；
  - 2 个精简内置元技能（`brain-protocol`、`skill-distill`）释放至 `~/.local/share/agent-brain/builtin-skills/`（旧版冗余元技能自动清理），卸载时自动解链，用户自建 Skill 默认**实体还原**（`materialize`）。

## 2. 安装与卸载

### 在线安装或本地源码安装

```bash
# 下载 GitHub Release 静态二进制并自动收敛本机 Agent 配置
curl -fsSL https://raw.githubusercontent.com/sondertara/agent-brain-cli/main/install.sh | bash
agent-brain doctor

# 或从本地源码仓库构建安装
bash install.sh
agent-brain doctor

# 卸载（默认保留 ~/agent-brain 纯文本数据仓，自定义 Skill 实体还原）
agent-brain uninstall
```

### 内网离线一键部署包（~3.4 MB）

```bash
sha256sum -c --ignore-missing SHA256SUMS
tar -xzf agent-brain-bundle-linux-amd64.tar.gz
cd agent-brain-bundle
bash install.sh
agent-brain doctor
```

> **从 v1 迁移内网存量 `~/agent-brain` 资产**：离线包根目录自带 [V2_MIGRATION_FOR_AGENTS.md](docs/V2_MIGRATION_FOR_AGENTS.md)，可直接交给内网 Coding Agent 按步骤清理旧 `llama-embed` 残留、补齐 `aliases:`/`kw:` 与双向 `[[wikilink]]`、压缩超长 `pitfalls.md` 并完成全项核验。

## 3. CLI 命令速查

```bash
agent-brain status                                  # 概览配置、L1/L2 索引量、已接入 Agent 与项目
agent-brain doctor [--fix] [--reindex]              # 全链路体检；--fix 自动收敛配置、Hook、软链与索引
agent-brain search "<query>" [--scope all|global|project|<slug>] [--explain] [--json]
agent-brain write --file domains/go.md --category rule --content "..." [--anchor path@sha]
agent-brain supersede --old-id <id> --content "..." --rationale "..."
agent-brain sessions sync [--force]                 # 增量同步 4 宿主 L2 会话归档
agent-brain sessions search "<query>" [--agent antigravity|omp|opencode|claude] [--project <slug>]
agent-brain sessions read <session_id> [--from 0 --to 10]
agent-brain sessions sql "<SELECT ...>" [--max-rows 50] [--json]
agent-brain harvest [--days 14] [--project <slug>] [--include-covered] [--mark-reviewed] [--json]
agent-brain project init [dir] [--slug <name>]      # 绑定 Git 或非 Git 目录
agent-brain project list
agent-brain project rm <slug-or-dir> [--purge]
agent-brain config [show|path|set|edit]
agent-brain mcp                                     # 启动 7 工具 stdio MCP 服务
agent-brain uninstall [--purge-data] [--unlink-skills]
```

## 4. MCP 工具集（`agent-brain mcp`）

| 工具 | 作用 |
| :--- | :--- |
| `memory_search` | 检索 L1 精选记忆（CJK bigram + 代码标识符 FTS5 BM25，支持 scope 过滤与 `--explain`） |
| `memory_write` | 写入原子观察（强制经过 Memory Defense 密钥/凭据拦截并同步索引） |
| `memory_supersede` | 按 ID 取代过时观察，保留 `superseded` 谱系与 `rationale` |
| `session_search` | 跨宿主检索 L2 历史会话（Antigravity / OMP / OpenCode v2 / Claude Code） |
| `session_read` | 按 `session_id` 与 turn 范围分页读取 L2 原始会话全文 |
| `session_sql` | 受限只读 SQL（`SELECT`/`WITH`/`EXPLAIN`，`mode=ro` + `query_only=ON` + 3s 超时与行数/字节上限），支持临时组合跨会话查询 |
| `harvest_candidates` | 零 LLM 挖掘 L2 会话与动作遥测（Skill 失败修补、Negative-Delta 门控工作流候选、规则纠偏/收尾风格、正负会话对比与僵尸技能剪枝建议） |

## 5. 源码结构与测试

```text
cmd/agent-brain/        # CLI 入口（含灵活参数排序解析与 SessionStart hook 子命令）
internal/
├── assets/             # go:embed 规则模板、2 内置元技能、OMP/OpenCode 插件、Vault 骨架
├── brief/              # L0 热缓存 + L1 高嗅觉索引构建器与多宿主 Hook 输出格式
├── config/             # XDG RuntimeEnv、TOML 配置、JSONC 解析与原子 FilePatcher
├── defense/            # Memory Defense 敏感信息扫描、写拦截与 L2 脱敏
├── doctor/             # Reconcile 收敛引擎、体检检查、全局技能预算告警与安全卸载
├── evals/              # 真实场景回归测试（防跨项目泄漏、Git 过期、L1/L2 闭环、MCP）
├── harvest/            # AutoDream 4 阶段 L2 巩固挖掘引擎（Tool-IDF、Negative-Delta、CODESKILL 修补）
├── index/              # 纯 Go SQLite FTS5 衍生索引 + 4 宿主 L2 流式解析器与动作遥测
├── integrations/       # 6 宿主适配器（Antigravity/Claude/Cursor/OMP/Codex/OpenCode v1 & v2）+ SkillManager
├── mcp/                # JSON-RPC 2.0 stdio MCP 服务（7 工具）
├── project/            # 4 层项目解析器与目录绑定注册表
├── tokenize/           # CJK bigram + camelCase/snake_case 代码分词器
└── vault/              # Markdown/Frontmatter 解析、原子写入、Supersession 与 Git 锚点检查
```

```bash
go vet ./...
go test -race -v ./...
bash scripts/build-offline-bundle.sh --arch amd64
```
