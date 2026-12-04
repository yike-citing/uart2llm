# 发行包资产与纯离线部署手册

本手册面向从 GitHub Releases 下载发行产物的用户与纯内网隔离环境管理员，说明各发行包的用途、完整性校验方法以及首次离线烧录配对流程。

---

## 1. 发行产物一览

每次打版本标签（`v*`）由 GitHub Actions 自动构建以下验证通过的离线资产（均**不含任何预置配对密码或 API Key**）：

| 文件名 | 内容与用途 |
| :--- | :--- |
| `uart2llm-windows-x64-offline.zip` | **完整一体化离线包**：汇总 Agent 主程序、全部固件版本、独立配对/烧录工具、第三方许可及根级 `SHA256SUMS` |
| `uart2llm-agent-windows-x64.exe` | **Windows 主机端单文件可执行程序**：内置桌面托盘、Web 控制台 v2（`http://localhost:8766`）与大模型网关（`http://localhost:8765`），免安装、双击即用 |
| `uart2llm-firmware-usb-validation.zip` | **原生 USB 版 ESP32-S3 固件**（推荐用于自带双 Type-C 的开发板，直插 `USB` 口无需配置波特率） |
| `uart2llm-firmware-uart.zip` | **标准 UART 版 ESP32-S3 固件**（适用于外接 CP2102 / CH343 串口转换器或需要保留 ESP32 USB Host 给 4G 模组的场景） |
| `uart2llm-device-tools-windows-x64.zip` | **免 Python 离线配网刷机工具**：包含独立的 `provision-device.exe` 与 `esptool.exe` |
| `LICENSES.txt` / `SHA256SUMS` | 全量开源组件合规声明与发布资产 SHA-256 校验清单 |

---

## 2. 完整性校验（Checksum Verification）

部署到内网计算机后，建议先核对文件哈希值（以离线包解压目录为例）：

```powershell
# PowerShell 核对单文件 SHA-256 与 SHA256SUMS 一致性
Get-FileHash .\uart2llm-agent-windows-x64.exe -Algorithm SHA256

# 或验证签名列表逐行比对
Get-Content .\SHA256SUMS
```

---

## 3. 离线首次为开发板生成配对凭据并刷机

在无外网环境下，从离线包（或对应压缩包解压目录）执行以下步骤完成一块全新 ESP32-S3 的初始化：

### 第一步：生成此板专属的安全配对身份

```powershell
# 创建输出目录，请务必妥善保留生成的 pairing.json（建议加密或存放在安全盘）
.\device-tools\tools\provision-device.exe --output .\my-board-pairing
```

### 第二步：选择固件版本并一次性烧录

根据你接电脑所使用的物理端口，选用 `firmware\usb-validation\`（推荐插板载原生 `USB` 口）或 `firmware\uart\`（插板载 `UART` / `COM` 口），执行烧录命令（以 `COM4` 为例）：

```powershell
.\device-tools\tools\esptool.exe --chip esp32s3 -p COM4 -b 460800 write-flash `
  0x0 .\firmware\usb-validation\bootloader\bootloader.bin `
  0x8000 .\firmware\usb-validation\partition_table\partition-table.bin `
  0xf000 .\firmware\usb-validation\ota_data_initial.bin `
  0x12000 .\my-board-pairing\pairing.bin `
  0x20000 .\firmware\usb-validation\uart2llm.bin
```

> **注意**：`pairing.bin` 与你的物理开发板一一对应，切勿将他人的 `pairing.bin` 刷入已配对设备，否则需要通过 `my-board-pairing\pairing.json` 重新在控制台完成配对覆盖。

---

## 4. 启动运行与日常版本升级

### 启动控制台与日常接入
1. 双击运行 `uart2llm-agent-windows-x64.exe`，浏览器自动打开 **`http://localhost:8766`**。
2. 首次启动在 **「硬件与网关」** 连接 `COMx`、填入 `pairing.json` 中的账号密码并配置 Wi-Fi 确认保存。
3. 在 **「上游与模型」** 通过 **14 个预设向导** 或 **自定义上游** 添加你的 API 接口并探测模型，接着在首页 **「运行看板」** 即可一键接管 Claude Code / Codex / OpenCode。

### 平滑升级版本
- **主机端升级**：在托盘右键选择退出（或控制台「停止代理后台」），直接替换为新版 `uart2llm-agent-windows-x64.exe` 启动即可。原供应商配置、计费账本、本地令牌与操作系统凭据库内容均自动保留。
- **ESP32-S3 固件升级**：进入 Web 控制台 **「硬件与网关」** ➔ **「固件升级与诊断」**，选择新版固件压缩包中的 `uart2llm.bin` 点击 **上传并升级固件** 即可通过串口完成安全 OTA 更新，**无需重新配对或重新配网**。
