# 下载包选择与一键刷机说明

本指南帮助一般使用者快速确认“应该下载哪一个文件”，以及如何一次性完成 ESP32-S3 小板的固件刷写与日后一键升级。

---

## 一、GitHub Releases 下载资产怎么选？

前往项目的 GitHub Releases 页面时，你会看到以下几类打包文件（全部**不含任何固定出厂密码或私钥**，请按需下载）：

| 你需要做什么 | 应该下载哪个压缩包 / 文件 |
| :--- | :--- |
| **日常办公 / 纯离线带走全部资料（最推荐）** | **`uart2llm-windows-x64-offline.zip`**：一份包里包含 Windows 桌面程序、双版本固件、免 Python 烧录工具与说明，拷到内网电脑就能直接用 |
| **只更新电脑上的桌面管理软件** | **`uart2llm-agent-windows-x64.exe`**：单文件绿色桌面程序，无需安装，双击即可运行托盘和浏览器控制台 |
| **给常见双 Type-C ESP32-S3 刷机（接板子原生 `USB` 口）** | **`uart2llm-firmware-usb-validation.zip`**：原生 USB 版固件（免调波特率、延迟低、稳定性最佳，推荐优先使用） |
| **使用外接 USB 转串口板（如 CP2102/CH343）或需要 4G USB RNDIS** | **`uart2llm-firmware-uart.zip`**：标准 UART 版固件 |
| **没有安装 Python 环境想在 Windows 刷机** | **`uart2llm-device-tools-windows-x64.zip`**：内含独立 `esptool.exe`，无需装 Python |

---

## 二、首次拿到新开发板：一条命令刷好固件（无需生成配对文件）

新版本已实现**主机首次连接时全自动协商加密密钥（SRP-3072 TOFU）**，**不再需要**预先运行脚本去生成 `pairing.json` 或 `pairing.bin`！

以从 `uart2llm-windows-x64-offline.zip` 解压目录出发（假设开发板接在 `COM4`、使用原生 `USB` 口推荐固件）：

```powershell
# 一条命令将启动引导、分区表与主固件写入芯片（端口号 COM4 按电脑设备管理器实际显示修改）
.\device-tools\tools\esptool.exe --chip esp32s3 -p COM4 -b 460800 write-flash `
  0x0 .\firmware\usb-validation\bootloader\bootloader.bin `
  0x8000 .\firmware\usb-validation\partition_table\partition-table.bin `
  0xf000 .\firmware\usb-validation\ota_data_initial.bin `
  0x20000 .\firmware\usb-validation\uart2llm.bin
```

刷写完成后**直接双击启动 `uart2llm-agent-windows-x64.exe`**，在控制台首页点击 **`一键连接 COM4`** 即可全自动完成安全绑定！

> （仅企业严格管控场景需要出厂锁死固定设备密码时，可额外参考 [硬件细节与企业锁板配对附录](HARDWARE_AND_FIRMWARE.md)。）

---

## 三、日常如何升级软件和固件（保留全部历史数据）

### 1. 升级电脑桌面端程序
1. 右键点击电脑右下角系统托盘图标选择 **退出**（或在控制台「串口与网络 ➔ 固件升级与诊断」点 **停止代理后台**）；
2. 将旧的 `uart2llm-agent-windows-x64.exe` 替换为新版文件，直接双击启动；
3. 原来的模型预设、API Key、串口绑定身份、Wi-Fi 设置和历史计费账单全部自动保留。

### 2. 在图形界面里一键升级 ESP32-S3 固件（OTA）
无需重新拔插进入下载模式，也不用再找刷机命令：
1. 打开网页控制台 **`http://localhost:8766`** ➔ 左侧 **`串口与网络`** ➔ 切换到 **`固件升级与诊断`** 标签；
2. 点击选择新版固件包解压出来的 **`uart2llm.bin`** 文件；
3. 点击 **`上传并升级固件`**，等待进度条走完，开发板自动重启进入新固件并保持原有 Wi-Fi 与安全绑定状态。

---

## 附：校验下载包完整性（可选）

如果需要在内网导入前核对下载文件未被篡改，可在 PowerShell 中核对哈希值是否与 `SHA256SUMS` 一致：

```powershell
Get-FileHash .\uart2llm-agent-windows-x64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS
```
