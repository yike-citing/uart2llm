# 源码构建与自动化验证指南

本指南涵盖从零构建嵌入式 Web 控制台、Go 单文件可执行程序、ESP32-S3 多传输固件、离线工具包以及运行全套回归测试与硬件基准测试的完整流程。

---

## 1. 构建并嵌入 Web 控制台 v2（`web/` ➔ `internal/ui/assets/`）

前端产物必须先编译打包并同步进 Go 嵌入式静态资源目录，Go 编译才会包含最新 Web 控制台：

```powershell
# 首次构建（自动安装 npm 依赖、tsc 类型检查、vite 生产构建、vitest 测试并同步资源）
.\scripts\build-ui.ps1

# 本地已有 node_modules 时跳过 npm ci
.\scripts\build-ui.ps1 -SkipInstall
```

构建成功后会同步更新 `internal/ui/assets/` 下的生产 HTML 与静态资源文件，并自动执行 `vitest run` 验证前端单元测试。

---

## 2. 编译主机代理与 CLI 工具

### 通过 PowerShell 打包脚本编译 Windows 桌面端（GUI + 托盘 + 内置 CLI）

```powershell
# 在 PowerShell 7 中执行（如仅安装 Windows PowerShell 5.1，可使用下方原生 go build 命令）
.\scripts\build-agent.ps1 -Version 2.0.0
```

### 原生 `go build` 命令（全平台适用）

```powershell
# 桌面托盘无黑框发行版 (Windows)
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=2.0.0" -o dist\release\uart2llm-agent-windows-x64.exe .\cmd\uart2llm

# 命令行控制台完整版（带标准输出与诊断工具）
go build -trimpath -o dist\uart2llm-cli.exe .\cmd\uart2llm
```

---

## 3. 编译 ESP32-S3 固件（ESP-IDF v6.0.1）

所有编译需先加载 ESP-IDF 环境（如 `export.ps1` 或 `. "$IDF_PATH/export.sh"`），并显式传入独立 `-D SDKCONFIG` 与构建目录 `-B`，避免残留的 `firmware/sdkconfig` 污染不同传输模式之间的配置：

### 标准 UART 版固件（`sdkconfig.defaults`）

```powershell
idf.py -C firmware -B firmware/build `
  -D "PROJECT_VER=2.0.0" `
  -D "SDKCONFIG=D:/Project/uart2llm-opensource/firmware/build/sdkconfig" `
  -D "SDKCONFIG_DEFAULTS=D:/Project/uart2llm-opensource/firmware/sdkconfig.defaults" build

python scripts/package-firmware.py --transport uart
```

### 原生 USB Serial/JTAG 版固件（`sdkconfig.usb-validation`）

```powershell
idf.py -C firmware -B firmware/build-usb `
  -D "PROJECT_VER=2.0.0" `
  -D "SDKCONFIG=D:/Project/uart2llm-opensource/firmware/build-usb/sdkconfig" `
  -D "SDKCONFIG_DEFAULTS=D:/Project/uart2llm-opensource/firmware/sdkconfig.usb-validation" build
```

如需构建 `uart2llm-firmware-usb-validation.zip`，请在对应 `firmware/build` 目录完成编译后执行 `python scripts/package-firmware.py --transport usb-validation`。

### 4G 蜂窝扩展构建配置
- `firmware/sdkconfig.cellular-ppp-native-usb`：原生 USB 连接电脑 + 经由板级 UART 接入 4G 模组（PPP）；
- `firmware/sdkconfig.cellular-rndis-uart`：外接 UART 连接电脑 + 经由 ESP32 USB Host 接入 4G 模组（USB RNDIS）。

---

## 4. 构建离线配对与烧录工具（可选）

将 `provision-device.py` 与随仓库打包的 `esptool` 源码冻结为免 Python 环境的独立 `.exe`（输出至 `dist/tools/`）：

```powershell
.\scripts\build-offline-tools.ps1 -Python python
```

也可使用 `scripts/package-offline.py --assets <目录>` 将 Agent 可执行文件、设备工具包与双传输固件 zip 合成为带全量 `SHA256SUMS` 校验的单份离线分发包。

---

## 5. 全量自动化验证矩阵

```powershell
# 1. Go 静态分析与全部核心测试（涵盖网关、桥接、连接池、计价、会话、管理接口与跨模块联调）
go vet ./...
go test -count=1 ./...
# （注意：无交互桌面锁屏或 CI 环境若需跳过实际写 Windows 凭据库往返测试，可加 -skip '^TestWindowsCredentialRoundTrip$'）

# 2. Web 前端 TypeScript 校验与 Vitest 组件测试
npm.cmd --prefix web test

# 3. 嵌入式固件宿主机 C 逻辑与载荷预算校验
python3 firmware/tests/telemetry_math_test.py
python3 firmware/tests/management_config_validation_test.py
python3 firmware/tests/management_payload_budget_test.py
python3 firmware/tests/cellular_header_constraints_test.py
python3 firmware/tests/driver_lifecycle_test.py

# 4. 源码合规性（断链扫描、私钥/密钥特征检测与绝对用户路径检测）
python -B scripts/check-source.py

# 5. Python 打包工具链单测 & DeepSeek Harness 调度器测试
python -m unittest discover -s scripts -p "*test*.py"
node --test integrations/deepseek-harness/scheduler.test.mjs
```

### 实机硬件链路基准压测（`cmd/link-bench`）
在接入真实 ESP32-S3 时，停止 `uart2llm` 后台后可使用 [cmd/link-bench](../cmd/link-bench/README.md) 对串口 TCP 隧道的并发吞吐与 SHA-256 零误码率进行独立测量。
