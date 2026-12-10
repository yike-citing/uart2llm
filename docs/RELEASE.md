# 下载包选择与一键刷机说明

本指南帮助一般使用者快速确认“应该下载哪一个文件”，以及如何通过图形界面一次性完成 ESP32-S3 小板的固件刷写与日后在线升级。

---

## 🆕 v0.4.0 更新亮点

- **USB + UART 通用双模单固件**：彻底消除「原生 USB 固件」与「UART 固件」二选一烦恼！默认固件同时在原生 `USB-Serial/JTAG`（`GPIO 19/20`）与板载 `UART0`（`GPIO 43/44`）监听握手信号并动态绑定当前活动端口，插板载任意 Type-C 口均可直接使用。
- **单 EXE 内置完整固件，彻底摆脱外部构建产物**：`uart2llm-agent-windows-x64.exe` 直接内嵌已编译的 ESP32-S3 通用双模固件（`bootloader` + `partition-table` + `ota_data` + `uart2llm.bin`）；无论在任何目录独立运行单文件 EXE，都不会再出现「未找到构建产物」，并自动适配原生 USB 与 CH340/CP210x 复位下载时序。
- **多串口卡片式一键切换**：将原有的 `<datalist>` 单选框重制为支持实时状态徽标、芯片类型标签和 **「连接此端口 / 切换至此端口」** 按钮的多串口列表，多块开发板或双口插线环境下可直接点击切换。
- **内置固件一键 OTA 升级与全栈体验打磨**：OTA 升级页新增 **「一键升级至内置固件」**（保留自定义 `.bin` 上传）；同步修复首次配网密码显隐、自定义供应商保存后一键探测模型、CSP 零报错与顶部状态栏端口同步问题。

---

## 一、GitHub Releases 下载资产怎么选？

前往项目的 GitHub Releases 页面时，你会看到以下几类打包文件（全部**不含任何固定出厂密码或私钥**，请按需下载）：

| 你需要做什么 | 应该下载哪个压缩包 / 文件 |
| :--- | :--- |
| **99% 个人办公 / 开发者最快开箱（已含全部功能与通用固件）** | **`uart2llm-agent-windows-x64.exe`**：单文件绿色桌面程序，**已内嵌最新 ESP32-S3 通用双模固件**，双击即可连接已刷板子或给全新空板一键刷机，无需解压任何配套文件 |
| **需要顺带保存独立命令行刷机工具与文档的离线归档** | **`uart2llm-windows-x64-offline.zip`**：在桌面程序基础上额外归档了独立 `esptool.exe`、企业预置工具与说明文档 |
| **仅需独立获取原始 ESP32-S3 固件文件** | **`uart2llm-firmware-uart.zip`**（通用双模默认固件） / **`uart2llm-firmware-usb-validation.zip`**（纯原生 USB 验证固件） |
| **需要命令行批量刷机 / 企业预置锁板工具** | **`uart2llm-device-tools-windows-x64.zip`**：内含独立 `esptool.exe` 与 `provision-device.exe`，无需安装 Python |

---

## 二、首次拿到全新开发板：单 EXE 网页一键刷机（零命令行）

v0.4.0 直接将通用双模 ESP32-S3 固件与纯 Go ROM 烧录引擎打包进单个 `.exe`，**无需下载额外固件包，也无需打开命令行**：

1. 直接双击运行 **`uart2llm-agent-windows-x64.exe`**，程序会打开 Web 控制台 `http://localhost:8766`；
2. 将全新的 ESP32-S3 开发板通过 USB 数据线接入电脑，进入左侧 **「串口与网络 ➔ 固件升级与诊断」** 的 **「全新空板一键刷机向导」**：
   - 确认下方状态显示 **「内置通用双模固件已就绪」**，从端口下拉框选择你的开发板 `COM` 口；
   - 点击 **「开始一键刷写内置固件」**，进度条走完到 `100%` 后小板会自动重启并完成加密绑定。

> **提示**：若曾给同一块开发板配对过其他电脑，再次连接新电脑时页面顶部会给出提示，此时**轻按一下板载 `BOOT` 按钮（30 秒内有效）**再点击 **「重试自动配对」**即可授权本机。

### 备选：命令行单步刷机（可选 CLI 方式）

如果运维场景需要通过终端脚本批量写入（仍无需生成配对文件，假设端口为 `COM4`）：

```powershell
.\device-tools\tools\esptool.exe --chip esp32s3 -p COM4 -b 460800 write-flash `
  0x0 .\firmware\uart\bootloader\bootloader.bin `
  0x8000 .\firmware\uart\partition_table\partition-table.bin `
  0xf000 .\firmware\uart\ota_data_initial.bin `
  0x20000 .\firmware\uart\uart2llm.bin
```

---

## 三、日常如何升级软件和固件（保留全部历史数据）

### 1. 升级电脑桌面端程序
1. 右键点击电脑右下角系统托盘图标选择 **退出**（或在控制台「串口与网络」停止后台）；
2. 将旧的 `uart2llm-agent-windows-x64.exe` 替换为新版文件并双击启动；
3. 原有的模型预设、API Key、串口绑定身份、Wi-Fi 设置和历史对话/计费账单全部自动保留。

### 2. 在图形界面里一键升级内置固件（OTA）
1. 更换新版 `uart2llm-agent-windows-x64.exe` 后，打开控制台 **`http://localhost:8766`** ➔ 左侧 **`串口与网络`** ➔ **`固件升级与诊断`**；
2. 点击 **`一键升级至内置固件`**（如需指定本地编译包，也可展开下方的 **`高级：手动上传本地自定义 .bin 固件文件`**）；
3. 等待进度条完成，开发板会自动重启验证新镜像并保留原有 Wi-Fi 与授权槽位。

---

## 附：校验下载包完整性（可选）

如果需要在内网导入前核对下载文件未被篡改，可在 PowerShell 中核对哈希值是否与 `SHA256SUMS` 一致：

```powershell
Get-FileHash .\uart2llm-agent-windows-x64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS
```
