# BRTEX

> 面向授权渗透测试的自托管多智能体平台。规划、执行、资产、流量证据和归档均在一个实例内闭环。

## 项目来源

- 原始基线：[Autumn-27/ARTEX](https://github.com/Autumn-27)，基于最后的开源版本 v0.3.15。
- 上游合并：[BaaRai/ARTEX](https://github.com/BaaRai/ARTEX)，当前同步到 `9657aabb`。
- 本地维护：[ThanatosXingYu/BRTEX](https://github.com/ThanatosXingYu/BRTEX)。
- `norma/`：BRTEX 本地维护的 Norma `v0.4.14`，通过 `go.mod replace` 接入，用于保留断流续写等定制。
- [RuoJi6/ARTEX](https://github.com/RuoJi6/ARTEX) 仅用于功能对比，未合入。

BRTEX 保留 BaaRai 的主干能力，并叠加面向长期无人值守、国内网络和 Windows Docker Desktop 的修改。

## 核心调整

- **断流续写**：保留已输出的正文和思考，修复工具块配对，丢弃未收全的工具调用，并从断点继续。
- **故障重试**：同 Provider 断流固定重试 10 次、间隔 10 秒；模型池使用分阶段冷却。
- **长上下文恢复**：压缩支持 3 次重试、单次 3 分钟、总时限 10 分钟；空正文和截断结果判定失败。
- **主 Agent 自动化**：保留 Bash、文件工具和 WebFetch；Todo 未完成时执行有界续跑。
- **DeepSeek 风控兼容**：将 Planner 与 Worker 默认系统提示词的角色开头改为更中性的规划助手和执行代理表述，减少 DeepSeek 将角色设定误判为高风险请求而触发风控或拒答；不改变任务职责、工具权限、审批规则和执行边界。
- **自主探测**：新任务默认关闭 `target_gate`，不显示目标审批、Scope 审批和隔离降级横幅；目标审批仍可按任务显式启用。
- **国内网络**：Web 搜索支持 Bing 和百度；构建使用 npmmirror、goproxy.cn 和清华 TUNA。
- **Windows 部署**：归档支持复制回退和断点恢复；默认关闭沙箱并禁用执行身份降级，避免绑定目录递归 `chown`。
- **数据与证据**：保留 BaaRai 的流量抓包、扫描结果导入、资产图谱、漏洞流量绑定、复测、归档和报告能力。
- **效率优化**：合入 Planner 进度、假设/能力台账、结构化扫描导入、Prompt Cache、LLM 故障切换和多模型轮转。

## 部署

```bash
git clone https://github.com/ThanatosXingYu/BRTEX.git
cd BRTEX
cp .env.example .env
docker compose up -d --build
```

首次启动后访问 `http://127.0.0.1:8787/setup`，setup token 位于：

```bash
docker compose logs artex | grep "Setup token"
```

运行数据保存在 `data/` 与 PostgreSQL `pgdata` 卷，身份密钥保存在 `keys/`。备份时必须同时保留数据库、`data/` 和 `keys/`。

详细文档：

- [安装](docs/INSTALL.md)
- [架构](docs/ARCHITECTURE.md)
- [运维](docs/OPS.md)
- [沙箱](docs/SANDBOX.md)
- [上游 README](docs/README-upstream.md)
- [安全策略](.github/SECURITY.md)
- [贡献指南](.github/CONTRIBUTING.md)

## 目录结构

### 运行时与管理

| 目录 | 用途 |
|---|---|
| `agent` | Agent 构建、Planner/Worker/Main Agent、提示词、预算与执行守卫。 |
| `server` | HTTP API、任务引擎、认证、调度、归档和嵌入式前端。 |
| `web` | Next.js 控制台。 |
| `db` | PostgreSQL 数据模型、schema、迁移和持久化操作。 |
| `norma` | 本地维护的 Agent SDK，包含 BRTEX 定制补丁。 |
| `cmd` | `artex`、runner、MCP bridge、证据校验等命令入口。 |
| `config` | 配置加载、校验和运行参数。 |
| `sidequestion` | 主 Agent 旁路提问、检查点和上下文捕获。 |

### 安全与执行边界

| 目录 | 用途 |
|---|---|
| `intercept` | 工具审批、目标门禁、规则匹配和命令拦截。 |
| `guard` | Bash argv 解析、命令策略和工具调用守卫。 |
| `sandbox` | Runner、Worker、Kubernetes/Docker 隔离和任务出口策略。 |
| `hardening` | 安全回归、规则检查和加固验证。 |
| `egress` | 目标请求节速、噪声配置和出口治理。 |
| `egress-guard` | 导出任务出口范围并提供外部代理约束。 |
| `llmpolicy` | LLM Provider 的缓存亲和和请求策略。 |

### 渗透测试能力

| 目录 | 用途 |
|---|---|
| `traffic` | HTTP、SOCKS5、TCP/UDP 抓包、回放、改写、HAR 和流量存储。 |
| `evidence` | 证据存储、校验和离线验证。 |
| `enrich` | DNS、HTTP 和站点信息自动补全。 |
| `report` | 漏洞与任务报告生成。 |
| `skills` | 内置 Agent Skills。 |
| `wordlists` | 内置路径、参数、子域等字典。 |
| `knowledge` | ATT&CK、CWE、WSTG 等静态知识数据。 |
| `ghidra` | Ghidra 静态分析 sidecar 客户端。 |
| `extension` | 面向已认证目标的浏览器扩展。 |

### 集成与基础设施

| 目录 | 用途 |
|---|---|
| `archivestore` | 本地与 S3 任务归档后端。 |
| `chatbridge` | Telegram 等聊天平台接入和远程审批。 |
| `notify` | Webhook、机器人等通知渠道。 |
| `llmpool` | LLM 健康检查、故障切换和模型池调度。 |
| `llmrec` | LLM 请求、响应、用量和延迟记录。 |
| `mcphttp` | Streamable HTTP MCP 客户端。 |
| `deploy` | Helm 等部署清单。 |
| `scripts` | 安装、备份、恢复、密钥轮换等运维脚本。 |
| `.github` | Issue/PR 模板、贡献指南、安全策略和依赖更新。 |

### 文档与资源

| 目录 | 用途 |
|---|---|
| `docs` | 安装、架构、运维、沙箱、归档和专项设计文档。 |
| `screenshots` | README 与文档使用的界面截图。 |

根目录中的 `Dockerfile*` 定义主程序、Worker、Runner、Egress Proxy 和 MCP 镜像；`docker-compose*.yml` 提供不同部署组合；`build.sh`、`install.sh`、`update.sh`、`start.sh` 和 `start.bat` 是构建与启动入口。

## 许可

AGPL-3.0，详见 [LICENSE](LICENSE)。本项目仅用于已获得明确授权的安全测试。
