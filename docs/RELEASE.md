# 下载包选择与一键刷机说明

本指南帮助一般使用者快速确认“应该下载哪一个文件”，以及如何通过图形界面一次性完成 ESP32-S3 小板的固件刷写与日后在线升级。

---

## 🆕 v0.3.0 更新亮点

- **8 通道硬件并发升级**：固件与主机链路由 4 通道正式扩展至 **8 路物理串口 TCP 数据通道（12 逻辑通道）**，数据通道任务栈移入 PSRAM，配合 HTTP/2 连接池支撑更高并发与多工具同时运行。
- **网页端纯 Go 空板一键刷机 + 智能串口识别**：Windows 控制台自动识别 `ESP32-S3 原生 USB`、`CH340`、`CP210x` 并优先推荐端口；解压离线包后可在控制台 **1 键写入全新空板固件**，无需安装 Python 或命令行运行 `esptool`。
- **兼容 8 MiB / 16 MiB ESP32-S3**：统一调整固件分区布局与自检下限，支持 **ESP32-S3-N8R8（8 MiB Flash）** 与 **N16R8（16 MiB Flash）** 两种常见开发板并保留完整双 OTA 回滚能力。
- **办公级内置「AI 对话」**：新增纯离线防 XSS Markdown/代码/表格渲染、左侧历史会话持久化列表（支持搜索、重命名、`.md` 导出）、输入法防误发及 `60,000` 字符滑动窗口裁剪。
- **物理 TOFU 安全加固与多用户回环鉴权**：板载最多记忆 4 台授权主机的配对槽位；已绑定开发板换接新电脑需短按板载 **`BOOT` 按钮**授权（30 秒有效）；控制台采用每用户一次性 `webui.ticket`（`/#boot=`）引导登录，并支持管理员令牌降级解锁。
- **模型探测与配置修复**：解锁新增已配置密钥供应商的「探测模型」入口，修复 `queue_timeout_seconds` 设为 `0` 时配置不生效的缺陷，并全面中文化异常指引。

---

## 一、GitHub Releases 下载资产怎么选？

前往项目的 GitHub Releases 页面时，你会看到以下几类打包文件（全部**不含任何固定出厂密码或私钥**，请按需下载）：

| 你需要做什么 | 应该下载哪个压缩包 / 文件 |
| :--- | :--- |
| **日常办公 / 纯离线带走全部资料（最推荐）** | **`uart2llm-windows-x64-offline.zip`**：内含 Windows 桌面程序、双模式完整固件、离线工具与说明，拷贝到内网电脑解压即可通过网页一键刷机使用 |
| **只更新电脑上的桌面管理软件** | **`uart2llm-agent-windows-x64.exe`**：单文件绿色桌面程序，无需安装，双击即可运行托盘和浏览器控制台 |
| **单独获取原生 `USB` 口固件（ESP32-S3 USB 直连）** | **`uart2llm-firmware-usb-validation.zip`**：原生 USB 版完整固件包（免调波特率、延迟低、推荐优先使用） |
| **单独获取外接 USB 转串口固件（CH340 / CP210x / 4G RNDIS）** | **`uart2llm-firmware-uart.zip`**：标准 UART 版完整固件包 |
| **需要命令行批量刷机 / 企业预置锁板工具** | **`uart2llm-device-tools-windows-x64.zip`**：内含独立 `esptool.exe` 与 `provision-device.exe`，无需安装 Python |

---

## 二、首次拿到全新开发板：推荐网页一键刷机（零命令行）

v0.3.0 已集成纯 Go ESP32-S3 ROM 烧录引擎与自动加密协商，**无需预先生成 `pairing.json`/`pairing.bin`，也无需打开命令行**：

1. 解压 **`uart2llm-windows-x64-offline.zip`**（保持目录下 `uart2llm-agent-windows-x64.exe` 与 `firmware/` 子目录在同一文件夹）；
2. 将全新的 ESP32-S3 开发板通过 USB 数据线接入电脑，双击运行 **`uart2llm-agent-windows-x64.exe`**，程序会自动打开控制台；
3. 进入左侧 **「串口与网络」 ➔ 「固件升级与诊断」** 的 **「全新空板一键刷机向导」**：
   - 确认下拉框中带有 `[推荐]` 标识的 `COM` 端口与匹配的固件模式（接板载 `USB` 口选 **原生 USB 固件**；接 `CH340`/`CP210x` 选 **UART 串口桥接固件**）；
   - 点击 **「开始一键刷写固件」**，进度条走完到 `100%` 后小板会自动重启并完成加密绑定。

> **提示**：若曾给同一块开发板配对过其他电脑，再次连接新电脑时页面顶部会给出提示，此时**轻按一下板载 `BOOT` 按钮（30 秒内有效）**再点击 **「重试自动配对」**即可授权本机。

### 备选：命令行单步刷机（可选 CLI 方式）

如果运维场景需要通过终端脚本批量写入（仍无需生成配对文件，假设端口为 `COM6`）：

```powershell
.\device-tools\tools\esptool.exe --chip esp32s3 -p COM6 -b 460800 write-flash `
  0x0 .\firmware\usb-validation\bootloader\bootloader.bin `
  0x8000 .\firmware\usb-validation\partition_table\partition-table.bin `
  0xf000 .\firmware\usb-validation\ota_data_initial.bin `
  0x20000 .\firmware\usb-validation\uart2llm.bin
```

---

## 三、日常如何升级软件和固件（保留全部历史数据）

### 1. 升级电脑桌面端程序
1. 右键点击电脑右下角系统托盘图标选择 **退出**（或在控制台「串口与网络」停止后台）；
2. 将旧的 `uart2llm-agent-windows-x64.exe` 替换为新版文件并双击启动；
3. 原有的模型预设、API Key、串口绑定身份、Wi-Fi 设置和历史对话/计费账单全部自动保留。

### 2. 在图形界面里一键 OTA 升级固件
1. 打开网页控制台 **`http://localhost:8766`** ➔ 左侧 **`串口与网络`** ➔ **`固件升级与诊断`**；
2. 选择新版固件包里的 **`uart2llm.bin`**；
3. 点击 **`上传并升级固件`**，等待进度条完成，开发板会自动重启进入新固件并保持原有 Wi-Fi 与授权槽位。

---

## 附：校验下载包完整性（可选）

如果需要在内网导入前核对下载文件未被篡改，可在 PowerShell 中核对哈希值是否与 `SHA256SUMS` 一致：

```powershell
Get-FileHash .\uart2llm-agent-windows-x64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS
```
