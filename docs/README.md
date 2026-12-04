# UART2LLM 文档中心

本目录提供 `UART2LLM` 从零硬件烧录、Web 控制台 v2 操作、多供应商协议桥接、AI 编程工具一键路由，到底层串口协议、HTTP API 与离线发行构建的完整技术文档。

---

## 全站文档索引

| 文档 | 核心主题 | 适用对象 |
| :--- | :--- | :--- |
| [快速部署与使用指南](GETTING_STARTED.md) | 硬件选购建议、单板配对生成与烧录、桌面运行、Wi-Fi 配网、14 个预设接入与客户端一键切换 | 首次上手用户 / 运维部署 |
| [系统架构与数据流](ARCHITECTURE.md) | 数据面/控制面/串口隧道三平面设计、并发准入与连接池、Go 后端模块与前端 SSE 架构、NVS 两阶段事务 | 架构师 / 核心开发者 |
| [多供应商与客户端路由](PROVIDERS_AND_CLIENTS.md) | 64 上游路由模型、根地址目录兼容、Anthropic⇄OpenAI 双向桥接、Claude Code / Codex / OpenCode 适配原理 | AI 编程重度用户 / 集成者 |
| [遥测看板、计费与调试](OBSERVABILITY.md) | 首页看板指标口径、Token/TTFT/TPS 核算、USD/CNY 单价覆盖、会话瀑布流、本机历史与 Inspector 抓包 | 成本审计 / 调优与排障 |
| [硬件规范、串口协议与固件](HARDWARE_AND_FIRMWARE.md) | ESP32-S3 Flash 分区表、Native USB vs UART 比较、二进制帧多路复用、4G PPP/RNDIS 与 OTA 升级 | 嵌入式开发者 / 硬件工程师 |
| [HTTP API 参考手册](API_REFERENCE.md) | 网关代理面（`:8765`）协议端点、管理控制面（`:8766/admin/v1`）鉴权与全部 REST 端点详解 | 自动化脚本 / 插件开发者 |
| [源码构建与验证指南](BUILDING.md) | 前端构建嵌入、Go 单文件编译、ESP-IDF 多配置固件编译、全部 Go/Vitest/Python/压测检查 | 贡献者 / CI 构建工程师 |
| [发行包与离线部署手册](RELEASE.md) | 发行包资产列表、SHA-256 校验、纯离线环境烧录与配对工具使用、平滑升级流程 | 纯内网隔离环境管理员 |

---

## 按角色推荐阅读路径

- **我希望 5 分钟在断网办公机上用上 Claude Code / Codex**：
  直接阅读 [快速部署与使用指南](GETTING_STARTED.md) ➔ [多供应商与客户端路由](PROVIDERS_AND_CLIENTS.md)。
- **我负责企业安全评估与网络准入审计**：
  重点查看 [安全架构与威胁模型](../SECURITY.md) ➔ [系统架构与数据流](ARCHITECTURE.md) ➔ [硬件规范、串口协议与固件](HARDWARE_AND_FIRMWARE.md)。
- **我需要自建 NewAPI / DeepSeek 中转并监控每日花费**：
  重点查看 [多供应商与客户端路由](PROVIDERS_AND_CLIENTS.md) ➔ [遥测看板、计费与调试](OBSERVABILITY.md)。
- **我需要在无外网 GitHub Runner 外手工编译固件或调试硬件链路**：
  参考 [源码构建与验证指南](BUILDING.md) ➔ [串口压测工具说明](../cmd/link-bench/README.md) ➔ [发行包与离线部署手册](RELEASE.md)。
