# 离线工具包与安装包构建资源 (`packaging/`)

本目录存放用于生成 Windows 无 Python 依赖设备工具与可安装/离线发行包的辅助入口、依赖清单、NSIS 脚本及全部第三方开源组件许可文本。

---

## 1. 目录组成

| 文件 / 子目录 | 用途 |
| :--- | :--- |
| [esptool_entry.py](esptool_entry.py) | 供 PyInstaller 打包独立 `esptool.exe` 使用的精简入口包装器 |
| [offline-tools-requirements.txt](offline-tools-requirements.txt) | 冻结离线烧录（`esptool` 5.4.0）与配对生成器（`esp-idf-nvs-partition-gen` 等）所需的精确依赖清单 |
| `sources/esptool-5.4.0.tar.gz` | 离线归档的 `esptool` 上游源码压缩包，用于断网复现工具构建 |
| [windows.nsi](windows.nsi) | NSIS Windows 安装程序脚本（由 [scripts/package.ps1](../scripts/package.ps1) 在安装有 Makensis 的环境中调用） |
| `licenses/` | 收录 Go、React、ESP-IDF、lwIP、mbedTLS、FreeRTOS、esptool 及 Python 运行时全套第三方许可声明 |

---

## 2. 构建与整包校验流程

- **构建免 Python 独立硬件工具**（输出 `provision-device.exe` 与 `esptool.exe`）：
  ```powershell
  .\scripts\build-offline-tools.ps1 -Python python
  ```
- **合成验证完整离线分发 ZIP**（自动拦截 `..` 路径遍历、重复文件成员、私钥/配对敏感文件，并校验所有固件 `SHA256SUMS`）：
  ```powershell
  python scripts/package-offline.py --assets dist/release
  ```

详见 [源码构建与验证指南](../docs/BUILDING.md) 与 [发行包与离线部署手册](../docs/RELEASE.md)。
