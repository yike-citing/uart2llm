# 开发者与贡献指南 (Contributing Guide)

欢迎参与 `UART2LLM` 的开发、测试与硬件适配工作。在提交 Pull Request 前，请仔细阅读以下目录结构、架构约束与门禁要求。

---

## 1. 仓库结构

| 目录 | 说明 |
| :--- | :--- |
| `cmd/uart2llm/` | 主机守护进程、CLI 子命令、系统托盘启动与 Windows GUI 入口 |
| `cmd/link-bench/` | 串口 TCP 隧道吞吐量、SHA-256 完整性与并发取消压测工具 |
| `cmd/link-recovery/` | 串口链路断线重连与异常恢复测试工具 |
| `cmd/test-upstream/` | 本地 HTTPS 模拟大模型上游服务器（离线全链路验收使用） |
| `internal/link/` | 主机侧串口二进制帧同步、CRC、重传与多路复用会话协议 |
| `internal/device/` | 设备连接管理、Protocomm Security-2 握手、`DialContext` 隧道与目标白名单同步 |
| `internal/gateway/` | 本地 HTTP API 网关、Anthropic⇄OpenAI 桥接器、HTTP/2 连接池、排队准入与模型路径发现 |
| `internal/presets/` & `internal/catalog/` | 14 个内置供应商预设、模型能力推断与 Codex 目录生成器 |
| `internal/clientconfig/` | Claude Code、Codex、OpenCode 配置文件读写、Plan Diff、Apply 与 Restore |
| `internal/pricing/` & `internal/usage/` | USD/CNY 单价结算、持久化请求账本、时序聚合与多轮会话视图 |
| `internal/sessions/` & `internal/inspector/` | 本机 CLI 会话安全扫描器与 15 分钟内存抓包环形缓冲区 |
| `internal/admin/` | 本机管理控制面 API、同源 CSRF/Origin 校验、SSE 实时遥测与 OpenAPI 描述 |
| `firmware/` | ESP-IDF v6.0.1 C 固件工程、分区表、多传输/4G 构建配置与主机侧单元测试 |
| `web/` | React + TypeScript + Vite 前端 v2 控制台（构建后嵌入 `internal/ui/assets/`） |
| `integrations/` | DeepSeek Harness 并发调度器、Codex 接入说明等外部生态集成 |
| `scripts/` & `packaging/` | 构建打包脚本、配对生成工具、源码安全扫描与 NSIS 离线安装脚本 |

---

## 2. 本地开发环境要求

- **Go**: `1.26` 及以上版本（`go.mod` 仅允许极简第三方依赖 `github.com/pelletier/go-toml/v2` 与 `golang.org/x/*` 标准扩展库，新增依赖需充分评估）
- **Node.js & npm**: Node `22+`（用于构建 `web/` 前端及运行 Vitest / 调度器单测）
- **Python**: `3.11+`（用于运行源码检查、固件宿主机测试、配对生成器测试）
- **ESP-IDF**（如需编译或烧录固件）: `v6.0.1`（需先激活 IDF 环境）

---

## 3. 核心架构约束（红线）

开发任何新功能或修改代码时，请务必遵守以下原则：

1. **禁止绕过串口隧道发起直连**：网关与管理后台对云端模型或供应商目录的所有 TCP/HTTPS 访问，必须通过注入的 `DialContext`（即 `device.Manager` / 测试替身）建立连接，不得在默认传输层直接发起直连外网请求。
2. **禁止添加非回环监听**：`api_listen` 与 `admin_listen` 必须保留回环地址约束。
3. **前端零外网依赖**：`web/` 下严禁引入 Google Fonts、CDN JS/CSS、外链图标库或在线统计脚本，确保构建产物可在完全断网的纯内网主机正常运行。
4. **保持并发安全与乐观锁 CAS**：涉及多供应商、模型映射、计价覆盖或客户端配置的写接口必须检查 `revision`（发生并发修改时返回 `409 Conflict`），涉及开发板网络参数必须走两阶段 `pending` -> `confirm` / `rollback` 事务流程。
5. **零密钥入库**：测试与文档中的示例密钥不得触发 `scripts/check-source.py` 中的敏感模式，不得保留个人本机路径（如含个人用户名的路径）。

---

## 4. 提交前必过校验命令

在推送分支或发起 PR 之前，请在仓库根目录执行全部以下验证并确保 100% 通过（详见 [构建与验证指南](docs/BUILDING.md)）：

```powershell
# 1. 编译 Web 控制台 v2、同步到 Go 嵌入目录并运行 Vitest（跳过联网 npm ci 可加 -SkipInstall）
.\scripts\build-ui.ps1 -SkipInstall

# 2. Go 静态检查与全部单元测试
go vet ./...
go test -count=1 ./...

# 3. 源码合规、内部 Markdown 断链与敏感信息扫描
python -B scripts/check-source.py

# 4. Python 打包工具测试 & 固件宿主机逻辑校验
python -m unittest discover -s scripts -p "*test*.py"
node --test integrations/deepseek-harness/scheduler.test.mjs
```

如需构建单个发布的桌面端安装包或排查实机 ESP32-S3，请分别参阅 [文档中心总索引](docs/README.md) 与 [硬件规范与固件手册](docs/HARDWARE_AND_FIRMWARE.md)。
