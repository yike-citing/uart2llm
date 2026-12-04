# 补充说明：源码编译与自动化测试指南

本篇面向参与贡献、安全审计或希望自行二次修改编译的开发者，说明如何从源码构建 Web 控制台、Go 单文件程序与 ESP-IDF 固件并运行完整测试。

---

## 1. 编译前端并嵌入 Go（`web/` ➔ `internal/ui/assets/`）

```powershell
# 安装依赖、执行 tsc / vite 构建、运行全部 206 项 Vitest 测试并更新 Go 嵌入资源
.\scripts\build-ui.ps1

# 本机已有 web/node_modules 时可跳过联网安装
.\scripts\build-ui.ps1 -SkipInstall
```

---

## 2. 编译主机桌面应用与 CLI

```powershell
# 完整 Windows 单文件 GUI 托盘程序
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=2.0.0" -o dist\release\uart2llm-agent-windows-x64.exe .\cmd\uart2llm

# 带标准控制台输出的调试 CLI
go build -trimpath -o dist\uart2llm-cli.exe .\cmd\uart2llm
```

（PowerShell 7 环境中也可直接运行 `.\scripts\build-agent.ps1 -Version 2.0.0`。）

---

## 3. 编译 ESP32-S3 固件（ESP-IDF v6.0.1）

加载 ESP-IDF 环境变量后，请为不同传输版本指定独立的 `-B` 与 `-D SDKCONFIG`，避免配置交叉覆盖：

```powershell
# 1. 标准 UART 版
idf.py -C firmware -B D:/Project/uart2llm-opensource/firmware/build `
  -D "SDKCONFIG=D:/Project/uart2llm-opensource/firmware/build/sdkconfig" `
  -D "SDKCONFIG_DEFAULTS=D:/Project/uart2llm-opensource/firmware/sdkconfig.defaults" build

# 2. 原生 USB Serial/JTAG 版（推荐日常使用）
idf.py -C firmware -B D:/Project/uart2llm-opensource/firmware/build-usb `
  -D "SDKCONFIG=D:/Project/uart2llm-opensource/firmware/build-usb/sdkconfig" `
  -D "SDKCONFIG_DEFAULTS=D:/Project/uart2llm-opensource/firmware/sdkconfig.usb-validation" build
```

如需构建完整离线发行包中的无 Python 依赖刷机工具，可执行 `.\scripts\build-offline-tools.ps1 -Python python` 与 `python scripts/package-firmware.py --transport <uart|usb-validation>`。

---

## 4. 全量自动化测试与合规检查

```powershell
# Go 静态检查与全部核心包测试
go vet ./...
go test -count=1 ./...

# 前端类型、Vitest 与构建打包检查
npm.cmd --prefix web test

# 源码安全与本地文档断链扫描
python -B scripts/check-source.py

# 打包脚本单测 & 固件 C 参数约束校验 & Harness 调度测试
python -m unittest discover -s scripts -p "*test*.py"
python firmware/tests/telemetry_math_test.py
python firmware/tests/management_config_validation_test.py
python firmware/tests/management_payload_budget_test.py
python firmware/tests/cellular_header_constraints_test.py
python firmware/tests/driver_lifecycle_test.py
node --test integrations/deepseek-harness/scheduler.test.mjs
```

如需测量真实物理 ESP32-S3 串口隧道的最大双工吞吐与丢包重传能力，可参阅 [cmd/link-bench 工具说明](../cmd/link-bench/README.md)。
