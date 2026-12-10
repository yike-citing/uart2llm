# UART2LLM 文档中心

这里是 `UART2LLM` 串口大模型代理的全部使用文档导航。我们把**普通用户和日常开发者常用的图形界面操作**放在最前面，把**命令行、接口开发与底层原理**作为补充附录放在后面，方便按需取用。

---

## 一、日常图形界面（GUI）使用主线（推荐优先阅读）

| 文档 | 你能在这里看到什么 |
| :--- | :--- |
| [图形界面新手上手教程](GETTING_STARTED.md) | 买哪块 ESP32-S3 小板、先刷哪一个固件、双击打开软件后如何点三下连上外网并开始 AI 对话，以及常见问题解答 |
| [大模型配置与软件一键接入](PROVIDERS_AND_CLIENTS.md) | 如何在网页「AI 对话」写周报/翻译/问答，如何配置 14 个预设或自定义中转，以及如何一键自动接入 Claude Code / Codex / OpenCode / Cherry Studio |
| [下载包选择与一键刷机说明](RELEASE.md) | GitHub Release 各下载文件的区别、单步 USB 刷机指南，以及日后如何在网页中点一下升级软件与固件 |

---

## 二、补充与进阶技术文档（选读）

> 以下文档主要面向习惯用命令行脚本控制、需要对接本地 HTTP API、开展安全评估或从源码自行编译的开发者：

| 文档 | 内容说明 |
| :--- | :--- |
| [补充：命令行 (CLI) 与 HTTP 接口参考](CLI_AND_API.md) | `uart2llm` 命令行参数速查、本地代理地址与 `/admin/v1/*` HTTP REST 接口清单 |
| [补充：串口过网原理与安全架构](ARCHITECTURE.md) | 数据转发面 / 管理控制面 / 串口多路复用帧三层架构、自动 SRP-3072 协商流程与防失联事务机制 |
| [补充：看板指标、费用账单与抓包调试](OBSERVABILITY.md) | 首页遥测看板指标口径、Token/TTFT/TPS 账本、USD/CNY 单价规则覆盖及 15 分钟实时抓包 |
| [补充：硬件细节、4G 模块与源码架构](HARDWARE_AND_FIRMWARE.md) | ESP32-S3 Flash 分区规划、Native USB 与 UART 区别、4G 蜂窝备份及企业预置锁板配对模式 |
| [补充：源码编译与自动化测试](BUILDING.md) | 编译前端界面、Go 主程序、ESP-IDF v6.0.1 固件矩阵与运行全套测试回归 |
| [开发计划与版本演进路线图](PRD_AND_ROADMAP.md) | Phase P0–P2 分阶段工作包、架构红线、技术方案决策与里程碑验收门禁 |
| [产品级工程审查报告基线](PRODUCT_ENGINEERING_REVIEW.md) | 八维产品级评估、P0/P1/P2 工程缺陷审计与文档扩展蓝图 |

---

## 其他组件资料

- [串口隧道压测工具说明 (link-bench)](../cmd/link-bench/README.md)
- [Codex CLI 集成说明](../integrations/codex/README.md)
- [DeepSeek Harness 调度插件](../integrations/deepseek-harness/README.md)
- [离线打包资源目录说明](../packaging/README.md)
