# 快速部署与使用指南

本指南带你完成 ESP32-S3 开发板烧录、本地守护进程启动、Wi-Fi 配网、上游模型发布以及一键接管 Claude Code / Codex / OpenCode。

---

## 1. 硬件准备

- **主控芯片**：**ESP32-S3**（推荐 **16 MiB Flash + 8 MiB Octal PSRAM** 模组，如 ESP32-S3-N16R8 开发板，满足多目标白名单与高并发 TLS 隧道缓冲需要）。
- **物理连接方式**：
  - **原生 USB Serial/JTAG（推荐）**：直接通过 USB-C 数据线连接 ESP32-S3 原生 USB 口（板载 `USB` / `OTG` 标记端口），使用 `usb-validation` 固件即可获得高速低延迟通信，**无需调节波特率或 RTS/CTS 流控**。
  - **外接 UART 转换器**：连接板载 UART 转串口芯片（如 CP2102 / CH343），使用标准 `uart` 固件，初始握手波特率为 `115200`，配对后支持高速率动态协商。

> **重要提醒**：请勿在设备处于其他程序占用（如 IDF Monitor 串口监视器）时启动 `uart2llm` 连接同一 COM 口。

---

## 2. 生成单板唯一配对凭据并刷写固件

为了保证出厂发行固件绝对安全，`UART2LLM` 不预设通用配对密码。每块开发板首次部署前都需要执行一次本地配对生成：

### 步骤 A：生成 Protocomm Security-2 配对镜像

```powershell
# 输出目录必须放在源码外且妥善保存，pairing.json 包含用户名和密码
python scripts/provision-device.py --output .local/device-private
```

完成后会在 `.local/device-private` 下生成：
- `pairing.json`：明文用户名与高强度随机密码（首次配对使用，随后存入主机凭据库）；
- `pairing.bin`：对应 SRP-3072 验证器的 NVS 二进制分区镜像。

### 步骤 B：刷写固件与配对分区

使用打包提供的 `esptool`（或 ESP-IDF 环境中的 `esptool.py`）将固件镜像和 `pairing.bin` 烧录到 ESP32-S3（以端口 `COM4` 为例）：

```powershell
esptool --chip esp32s3 -p COM4 -b 460800 write-flash `
  0x0 bootloader.bin `
  0x8000 partition-table.bin `
  0xf000 ota_data_initial.bin `
  0x12000 pairing.bin `
  0x20000 uart2llm.bin
```

> **提示**：日常更新或重刷应用固件时，只要保留 `0x9000`（Wi-Fi 等 `nvs`）和 `0x12000`（`pairing`），就可以免去重新配对或重新输入 Wi-Fi 密码；仅更新应用时只需要刷写 `0x20000 uart2llm.bin` 或通过控制台执行 OTA 升级。

---

## 3. 启动桌面端与打开 Web 控制台 v2

### 桌面托盘模式（推荐日常使用）

直接双击构建或发行包中的 `uart2llm-agent-windows-x64.exe`（或无参数执行 `uart2llm.exe`），系统托盘会出现状态图标并自动拉起本机浏览器访问管理页面：

- **Web 管理控制台地址**：`http://localhost:8766`
- **本地大模型 API 入口**：`http://localhost:8765/v1`

### 命令行守护进程模式

如需通过环境变量指定独立配置目录，可在终端运行：

```powershell
# 初始化默认配置并生成本机随机 API / Admin Token
uart2llm init

# 后台守护运行（日志与数据默认存于 %APPDATA%\uart2llm，可通过 UART2LLM_DATA_DIR 自定义）
uart2llm start

# 检查状态
uart2llm status
```

---

## 4. 连接 ESP32-S3、安全配对与 Wi-Fi 配网

打开浏览器访问 `http://localhost:8766`（首次访问会自动通过同源免密会话建立认证）：

1. 在左侧导航栏点击 **「硬件与网关」** ➔ **「设备连接与网络」**。
2. 在「开发板串口连接」卡片选择或填写端口（例如 `COM4`），点击 **连接开发板**。
3. 在右侧「Security-2 设备配对」填写 `.local/device-private/pairing.json` 中的 `username` 与 `password`，点击 **验证并配对**。配对完成后主机凭据库将长期记住该身份，后续插上开发板即可自动重连认证。
4. 在下方「ESP32-S3 Wi-Fi 上行网络」点击 **扫描周边 Wi-Fi** 选择目标热点、填写密码并点击 **应用 Wi-Fi 设置**。
5. 此时页面顶部会出现黄色 **「开发板配置处于临时验证窗口」** 横幅并开始倒计时。确认卡片上已显示新获取的 **设备 IP** 后，点击 **确认保存**，开发板即永久将网络配置写入 NVS。

> **为什么需要倒计时确认？** 如果你在调试网络时误填了错误密码导致开发板失联，倒计时结束后 ESP32-S3 会自动回滚至上一次确认可用的配置，避免"配置写死后开发板彻底连不上网"。

---

## 5. 接入上游供应商并探测模型

在左侧导航栏进入 **「上游与模型」**：

1. **方式一（推荐）：使用内置 14 个预设向导**
   点击右上角 **「14 个预设向导」**，从官方直连（OpenAI、Anthropic）、国内厂商（DeepSeek、智谱 GLM、阿里百炼、Moonshot/Kimi、MiniMax、字节火山等）或聚合平台中选择模板，填入你的 API Key 并勾选需要发布的默认模型，一键完成保存。
2. **方式二：自定义 HTTPS 中转 / NewAPI / OneAPI**
   点击 **「自定义上游」**，填写名称、HTTPS Base URL（完整支持带自定义端口号与根路径，如 `https://gateway.example:3002`）、选择协议（OpenAI 兼容或 Anthropic 原生）并填入密钥保存。
3. **经 ESP32-S3 实时探测模型列表**
   在已添加的供应商卡片上点击 **「探测模型」**。主机网关会通过刚刚连上网的 ESP32-S3 自动探测上游模型接口（兼容 `/models` 与 `/v1/models` 路径），在右侧抽屉中勾选要开放给客户端的模型，点击 **「发布选中的模型」**。

> 每次启停或编辑供应商时，主机都会自动向 ESP32-S3 同步最新的多目标 `host:port` 白名单（最多 32 个上游地址），无需手动修改硬件允许列表。

---

## 6. 一键切换 AI 编程客户端与监控用量

1. 回到左侧默认首页 **「运行看板」**，即可直接看到完整的 5 段端到端硬件链路全部亮起（绿/青色脉冲）。
2. 在看板左下角 **「快捷客户端切换台」** 中选择已发布的模型（若使用 OpenAI 供应商的模型切换 Claude Code，系统会自动标出 `[OpenAI ➔ Anthropic 桥接]`），点击 **立即切换**。
   - 若需要预览将会改写哪些本地文件、或者设置 Codex `responses`/`chat` 与 `Fast Model`，可进入 **「客户端路由」** 页面点击 **预览 Diff** 并应用，或随时点击 **恢复原配置** 无损还原。
3. 现在直接在你的终端运行 `claude`、`codex` 或 `opencode` 发起对话，所有流量均通过 ESP32-S3 硬件隧道完成请求，首页看板与 **「账单与调试」** 会实时记录每次调用的 **TTFT、输出 TPS、Token 明细与费用结算**。
