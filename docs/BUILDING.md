# 补充说明：源码编译与自动化测试指南

本篇面向参与贡献、安全审计或希望自行二次修改编译的开发者，说明如何从源码构建 Web 控制台、Go 单文件程序与 ESP-IDF 固件并运行完整测试。

---

## 1. 编译前端并嵌入 Go（`web/` ➔ `internal/ui/assets/`）

```powershell
# 安装依赖、执行 tsc / vite 构建、运行全部 Vitest 测试并更新 Go 嵌入资源
.\scripts\build-ui.ps1

# 本机已有 web/node_modules 时可跳过联网安装
.\scripts\build-ui.ps1 -SkipInstall
```

---

## 2. 编译主机桌面应用与 CLI

`scripts/build-agent.ps1` 兼容 **Windows PowerShell 5.1 与 PowerShell 7**，会自动编译无黑框 `WINDOWS_GUI` 单文件程序、写出 `LICENSES.txt`、复制 `README.md` 并生成 `SHA256SUMS`：

```powershell
# 一键构建正式发布目录 dist/release/（推荐；含 GUI、CLI、LICENSES.txt、README.md 与 SHA256SUMS）
.\scripts\build-agent.ps1 -Version 0.6.1

# 说明：dist/ 根目录仅放置可选开发辅助工具（如 link-bench.exe）与调试副本，正式分发请使用 dist/release/。
```

---

## 3. 编译并嵌入 ESP32-S3 通用双模固件（ESP-IDF v6.0.1）

默认 `firmware/sdkconfig.defaults` 已启用 **UART + 原生 USB-Serial/JTAG 通用双模自适应**，编译后通过 `scripts/embed-firmware.py` 内嵌进 Go 程序（`internal/espflash/assets/esp32s3-universal.tar.gz`）：

```powershell
# 1. 编译通用双模固件（同时支持原生 USB 口与板载 UART 桥接口）
idf.py -C firmware -B D:/Project/uart2llm-opensource/firmware/build `
  -D "SDKCONFIG=D:/Project/uart2llm-opensource/firmware/build/sdkconfig" `
  -D "SDKCONFIG_DEFAULTS=D:/Project/uart2llm-opensource/firmware/sdkconfig.defaults" build

# 2. 将通用固件打包并嵌入 Go 单文件程序
python scripts/embed-firmware.py --build-dir firmware/build --version 0.6.1

# 3. （可选）单独编译纯原生 USB 验证固件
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
