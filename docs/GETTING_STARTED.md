# 首次使用

## 1. 选择连接方式

GPIO UART 使用 3.3 V 电平 USB-UART 转换器：ESP TX 接转换器 RX，ESP RX 接转换器 TX，共地。默认 TX17/RX18，可在固件板级菜单修改。普通 UART 每次启动回到 115200 / 8N1 / 无流控，连接后可协商提高速率。

原生 USB Serial/JTAG 必须烧录独立 USB 验证固件。它与生产 GPIO UART 固件不同；给 COM 设置 2,000,000 波特率不会使 USB 物理速率提高。USB 验证版禁用同口控制台输出，不能同时作为普通日志串口使用。

## 2. 烧录和生成自己的配对凭据

先完成[源码构建](BUILDING.md)。在 IDF 环境中，`COMx` 替换为本板烧录口：

```powershell
python scripts/provision-device.py --output "$env:USERPROFILE\uart2llm-device-private"
idf.py -C firmware -p COMx flash
python -m esptool --chip esp32s3 --port COMx write-flash 0x12000 "$env:USERPROFILE\uart2llm-device-private\pairing.bin"
```

以上 `idf.py flash` 对应 GPIO UART 构建。USB 版在相同的 IDF 配置参数下选择 `firmware/build-usb` 后执行 flash，不要混用另一构建的 bootloader、分区表与应用。固件分区以 `firmware/partitions.csv` 为准。

每台设备单独生成凭据。`pairing.json` 保存在仓库外，不提交到 Git，不随安装包分发。重新烧录配对分区会更换配对身份。

## 3. 启动与配对

```powershell
.\dist\uart2llm.exe init
.\dist\uart2llm.exe start
.\dist\uart2llm.exe connect --port COMx --baud 115200
.\dist\uart2llm.exe pair "$env:USERPROFILE\uart2llm-device-private\pairing.json"
```

GPIO UART 使用外接转换器的业务端口；USB 验证版使用开发板原生 USB 端口。后台独占端口，烧录前先断开后台串口连接。

## 4. 配置网络和上游

打开 `http://localhost:8766`。管理页面面向本机用户免密码进入；模型 API 仍单独认证。通过分组表单填写 Wi-Fi，并在“服务设置 → 模型服务商”添加名称、原生协议、HTTPS 地址和 API Key。OpenAI 同时接收 Chat Completions 与 Responses，不需要分别创建配置。

保存后，代理通过 ESP32 自动获取该服务商的模型目录并生成默认映射。可同时添加多个服务商，在“模型映射”修改应用看到的公开模型名；刷新目录保留已有改名和停用状态。目录读取失败时，已保存设置保留，可以重试获取或手动添加。映射较多时使用搜索和分页；提交时保存完整列表。清空全部映射或停用全部模型后，不会自动回退到旧上游。

“默认服务 / 兼容既有配置”保留旧单上游设置。文件、任务和已有响应 ID 等不能由模型名确定归属的资源仍使用默认服务；模型映射不提供这些资源的跨供应商归属管理。

设备配置有暂存、应用和确认步骤。应用设置后检查 Wi-Fi 或 4G 任一上行已获取 IP，再在 30 秒窗口内确认；超时回滚。配置变更前完成活动请求。所选上行必须能直接访问上游；电脑时间与根证书必须支持验证 TLS。

支持蜂窝功能的固件会显示“4G 蜂窝网络”卡片；旧固件保持原有 Wi-Fi 界面。4G 默认关闭，可选择 Wi-Fi 或 4G 优先。USB RNDIS 的 APN 由模块预配置；UART PPP 才使用页面中的 APN。请求 USB 但设备只能使用已接线 UART 时，页面会显示实际降级原因。硬件与配置限制见[蜂窝网络指南](CELLULAR.md)。

每个上游地址都是精确 API 命名空间，不含具体资源名。地址示例：

| 服务 | DeepSeek 示例 | 官方服务示例 |
|---|---|---|
| OpenAI（Chat Completions 与 Responses 共用） | `https://api.deepseek.com` | `https://api.openai.com/v1` |
| Anthropic | `https://api.deepseek.com/anthropic/v1` | `https://api.anthropic.com/v1` |

OpenAI 的一个地址和当前密钥同时用于 Chat Completions 与 Responses，程序按标准资源路径选择上游路径。新服务商分别保存自己的凭据；旧兼容 Anthropic 设置可以共享默认 OpenAI 密钥或使用专用密钥。页面只显示密钥是否已设置，不回读内容。目录成功不代表生成资源已经验证。OpenAI 能力探测使用非生成 `OPTIONS`，实际请求成功提供被动验证依据。

从旧版升级时，如果 Chat 与 Responses 原本使用不同地址或凭据，页面会保留两套工作配置并显示只读迁移提示。明确选择要沿用的一套后才会统一；迁移只切换现有地址和凭据引用，不显示或删除密钥。Anthropic 使用共享凭据时，页面会提示此次选择也会影响它。

配置目录默认 `%APPDATA%/uart2llm`，上游 key 由 Windows 凭据管理器保存。普通用户无需编辑 JSON。管理监听应保持在回环地址；本项目没有多人账户或远程管理隔离。

## 5. IDE 和模型客户端

API key 填以下命令输出的本地 token：

```powershell
.\dist\uart2llm.exe token api
```

按客户端使用的协议填写本地地址：

| 客户端用途 | 本地 Base URL |
|---|---|
| OpenAI（Chat Completions / Responses / Codex） | `http://localhost:8765/v1` |
| Anthropic SDK | `http://localhost:8765/anthropic` |
| Anthropic 直接 HTTP 或 Harness 原生搜索 | `http://localhost:8765/anthropic/v1` |

Anthropic SDK 会自行追加 `/v1`，因此它的 Base URL 应停在 `/anthropic`。直接 HTTP 与 Harness 搜索使用完整的 `/anthropic/v1` 命名空间。不要使用设备配对密码作为 API key，也不要重复追加 `/v1`。

工具调用在客户端执行。模型端点不代理客户端自己的搜索、网页读取和插件安装。协议路由不转换请求格式，也不会声称上游支持未验证的 compact、token count、文件或搜索能力。DeepSeek Harness 接入另见[集成说明](../integrations/deepseek-harness/README.md)。

## 6. 状态与恢复

托盘可查看设备连接与用量。Web 总览的实时输出 Token/s 每秒更新，使用 5 秒平滑窗口；上游没有实时用量时，可识别的输出会标注为估算。估算不会计入累计用量。累计以 M/B 显示；今日、24 小时、7 天、本月及自定义范围按浏览器本地时区统一筛选其他统计和图表。

统计启用有界持久化，分钟历史保留近 32 天，自定义查询最多 31 天。页面显示实际覆盖范围、数据过期和保存异常；从未采集的历史不会补造。成功率仅使用已知成功/失败终态，缺失用量不当作零。

CPU、每核负载、内部 RAM、PSRAM 和芯片温度需要支持遥测的新固件。无效、缺失或过期的采样会显示原因。侧栏分别显示设备链路、电脑原生 USB/UART/SPI 方式及 4G 在线/降级/断开状态；Wi-Fi 在线不代表 4G 在线，代理暂停也不代表设备离线。当前候选的实机与客户端验证边界见[补全测试报告](development/2026-09-21-dashboard-completion-test-report.md)。

关闭界面不停止后台。停止：`uart2llm.exe stop`。串口拔线或设备重启会使旧 TCP/TLS 请求失败，重新连接后接受新请求；后台不自动重放可能已发送的生成、上传或创建任务。

升级前结束活动请求，选择匹配连接方式的应用镜像。候选固件需要启动自检确认；SHA-256 与格式检查不等同于固件发布者签名，默认不烧写 Secure Boot/Flash Encryption eFuse。
