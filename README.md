# UART2LLM

面向高安全与内网隔离工作站的大模型**硬件安全网关**、**多上游路由中枢**与**全链路遥测看板**。

`UART2LLM` 通过一根物理串口线（原生 USB Serial/JTAG 或外接 UART 转换器）驱动外部独立联网（Wi-Fi / 4G 蜂窝）的 **ESP32-S3** 建立受控出站 TCP 隧道，将本地 AI 编程终端、IDE 与脚本的请求安全地转发至云端大模型。整个过程**不创建虚拟网卡、不修改主机路由表、不开启系统全局代理**，且在主机侧完成端到端 TLS 1.2/1.3 加密与校验证书，ESP32-S3 全程仅转发密文流量。

---

## 架构拓扑

```mermaid
flowchart LR
    CLI["AI 客户端 / SDK\nClaude Code · Codex · OpenCode"] -->|"http://localhost:8765\nBearer / x-api-key"| GW["本机协议网关\nTLS 1.2/1.3 终结 · Anthropic⇄OpenAI 桥接\nHTTP/2 连接池 · Token 计费账本"]
    UI["Web 控制台 v2\nhttp://localhost:8766\n运行看板 · 抓包 · 配网"] -->|"同源免密会话\nSSE 实时流"| ADMIN["本机管理控制面\nCAS 配置 · 凭据库接入"]
    GW --> MUX["串口多路复用帧\nProtocomm Security-2 (SRP-3072)"]
    ADMIN --> MUX
    MUX -->|"USB Serial/JTAG\n或 UART"| ESP["ESP32-S3 硬件网桥\n32 目标白名单 · Wi-Fi / 4G 上行"]
    ESP -->|"仅转发 TLS 密文"| UP["云端大模型上游\nOpenAI / Anthropic / 国内及聚合平台"]
```

---

## 核心能力

1. **物理层网络隔离与主机端到端 TLS**
   - 计算机保持物理断网或仅接公司内网，上游模型通信严格经过串口隧道与 ESP32-S3 独立无线网络。
   - 所有上游 HTTPS TLS 握手与系统根证书校验在主机 Go `crypto/tls` 完成，API Key 与对话明文从不暴露给开发板芯片或无线链路中间节点。
   - 开发板侧强制执行硬件级 `host:port` 出站白名单（多目标固件支持最多 32 个上游地址），拒绝任意非白名单出站连接。

2. **全新 Web 控制台 v2（以运行总览看板为首页）**
   - 默认首页为**运行总览与遥测看板**，实时呈现 5 段端到端硬件链路拓扑、ESP32-S3 PSRAM / 内部 SRAM / 芯片温度 / 串口收发速率、并发槽位、Token 时间趋势与模型费用排行。
   - 内置 **Obsidian Carbon（深色）** 与 **Daylight Precision（浅色）** 双主题，纯本地静态资源嵌入二进制，适配完全离线内网 PC。
   - **快捷客户端切换台**与**最新实时请求流水**直接在看板展示，无需层层跳转即可切换模型并观测延迟与费用。

3. **多供应商聚合、模型探测与协议桥接**
   - 支持配置最多 **64 个上游供应商** 与 **1024 条模型路由映射**，内置 **14 个主流预设**（OpenAI、Anthropic、DeepSeek、智谱、阿里百炼、Moonshot/Kimi、MiniMax、硅基流动、OpenRouter 等）及任意自定义 HTTPS 端口（如 NewAPI / OneAPI 中转）。
   - 支持通过 ESP32-S3 实时探测上游 `/models` 目录（针对根路径返回 HTML SPA 的聚合网关自动兼容回退至 `/v1/models`）。
   - **Anthropic ⇄ OpenAI 实时双向协议桥接**：可将 OpenAI 兼容上游透明桥接为标准 Anthropic `/anthropic/v1/messages` JSON 与 SSE 事件流，支持流式思维链、工具调用（`tool_use`/`tool_result`）与用量上报。

4. **一键接管主流 AI 编程客户端**
   - 原生支持 **Claude Code**（`~/.claude/settings.json`）、**Codex CLI**（`~/.codex/config.toml` + `uart2llm-models.json`）与 **OpenCode**（`~/.config/opencode/opencode.json`）。
   - 自动写入独立客户端本机令牌、生成脱敏配置差异预览（Plan ➔ Apply）、一键热切换（Live Switch），并在写入前自动备份原有配置支持无损恢复（Restore）。

5. **全链路可观测性、计费与调试**
   - 请求账本精确记录输入、缓存读取/写入、推理与输出 Token、首字延迟（`ttft_ms`）、输出速度（`tps`）、工具调用次数与双币种（USD / CNY）微单位费用估算，支持自定义通配符价格覆盖规则。
   - **网关多轮会话流**：按 Session ID 自动聚合多轮对话成本与每轮瀑布延迟；**本机 CLI 历史**：只读扫描本地 Claude / Codex 对话记录并脱敏展示。
   - **按需实时抓包（Inspector）**：默认关闭，按需开启 15 分钟内存环形缓冲区（最多 100 笔），自动将认证头脱敏为 `[REDACTED]`，超时自动销毁。

---

## 快速上手（5 分钟跑通）

### 1. 准备开发板凭据并刷写固件

发行固件不包含任何固定出厂密码。首次使用前需为每块 ESP32-S3 生成唯一的 Protocomm Security-2 配对身份，并刷入 `0x12000` `pairing` 分区：

```powershell
# 生成单板独立配对凭据（保存在仓库外的安全目录）
python scripts/provision-device.py --output .local/device-private

# 按 flasher_args.json 刷写固件与 pairing.bin（以实际 COM 端口为准）
esptool --chip esp32s3 -p COM4 -b 460800 write-flash 0x0 bootloader.bin 0x8000 partition-table.bin 0xf000 ota_data_initial.bin 0x12000 pairing.bin 0x20000 uart2llm.bin
```

### 2. 启动本机代理后台并打开控制台

```powershell
# 初始化默认配置（或直接双击打包后的桌面可执行文件运行托盘）
uart2llm init
uart2llm start
```

浏览器打开 **`http://localhost:8766`**（管理页面强制仅限本机回环同源免密访问）：

1. 进入 **「硬件与网关」**，选择设备端口（如 `COM4`）点击 **连接开发板**，填写 `pairing.json` 中的配对用户名与密码完成 Security-2 认证。
2. 扫描并输入 Wi-Fi 名称与密码，点击应用后在顶部倒计时确认条中验证开发板已获取 IP，点击 **确认保存** 将网络参数固化到设备 NVS。
3. 进入 **「上游与模型」**，打开 **14 个预设向导** 或 **自定义上游**，填入 HTTPS 地址与上游 API Key（加密存入系统凭据管理器），点击 **探测模型** 并发布模型列表。
4. 返回首页 **「运行看板」** 或进入 **「客户端路由」**，选择 Claude Code / Codex / OpenCode 目标模型，点击 **立即切换**。

---

## 常用 CLI 命令

数据目录默认为 `%APPDATA%\uart2llm`（可通过环境变量 `UART2LLM_DATA_DIR` 覆盖独立运行）：

| 命令 | 用途 |
| :--- | :--- |
| `uart2llm`（无参数） | 以桌面托盘模式启动守护进程并打开 Web 控制台 |
| `uart2llm init` | 初始化配置目录与本机 API / Admin 随机令牌 |
| `uart2llm serve` / `start` / `stop` | 前台运行 / 后台启动 / 优雅停止本机服务 |
| `uart2llm status` / `ports` | 查看守护进程、设备链路、网络与本机串口列表 |
| `uart2llm connect --port COM4 --baud 115200` | 命令行连接串口（原生 USB 固件忽略波特率） |
| `uart2llm pair pairing.json` | 读取配对文件完成设备 Security-2 认证 |
| `uart2llm token api\|admin` | 打印本机 API 调用令牌或 CLI 管理令牌 |
| `uart2llm firmware <image.bin>` | 经串口安全通道推送 OTA 固件更新并重启设备 |

---

## 文档体系

| 文档 | 内容说明 |
| :--- | :--- |
| [文档中心总索引](docs/README.md) | 全站文档地图与按角色阅读指南 |
| [快速部署与使用指南](docs/GETTING_STARTED.md) | 硬件准备、配对刷机、首次配网、预设接入与客户端切换完整教程 |
| [系统架构与数据流](docs/ARCHITECTURE.md) | 三平面解耦架构、请求生命周期、连接池、状态版本 CAS 与两阶段配置事务 |
| [多供应商与客户端路由](docs/PROVIDERS_AND_CLIENTS.md) | 14 个预设、根地址兼容发现、Anthropic⇄OpenAI 桥接器与三大 CLI 适配器 |
| [遥测看板、计费与调试](docs/OBSERVABILITY.md) | 看板指标口径、Token/TTFT/TPS 核算、USD/CNY 计价引擎、会话流与 Inspector 抓包 |
| [硬件规范、串口协议与固件](docs/HARDWARE_AND_FIRMWARE.md) | ESP32-S3 Flash 分区、Native USB vs UART、帧多路复用协议、4G 上行与 OTA |
| [HTTP API 参考手册](docs/API_REFERENCE.md) | 数据面网关（`:8765`）与管理控制面（`:8766/admin/v1`）完整接口规范 |
| [源码构建与验证指南](docs/BUILDING.md) | Web 资源构建、Go 单文件编译、ESP-IDF 固件编译矩阵与全套自动化测试 |
| [发行包与离线部署手册](docs/RELEASE.md) | 离线压缩包组成、SHA-256 校验、离线配对烧录与版本升级流程 |
| [安全架构与威胁模型](SECURITY.md) | 信任边界、七项核心安全不变量与漏洞报告规范 |
| [开发者与贡献指南](CONTRIBUTING.md) | 代码结构规范、架构红线及提交前门禁校验 |

---

## 相关组件与开源许可

- 串口吞吐与压测基准工具：[cmd/link-bench](cmd/link-bench/README.md)
- DeepSeek Harness 并发调度集成：[integrations/deepseek-harness](integrations/deepseek-harness/README.md)
- Codex 客户端适配说明：[integrations/codex](integrations/codex/README.md)
- 离线工具与安装包构建说明：[packaging](packaging/README.md)
- 开源协议：[LICENSE](LICENSE) · 第三方许可声明：[THIRD_PARTY.md](THIRD_PARTY.md)
