# 硬件规范、串口传输协议、4G 上行与 OTA 固件

本篇阐述 `UART2LLM` ESP32-S3 固件的硬件要求、Flash 分区结构、物理串口多路复用协议、Wi-Fi / 4G 双上行控制以及双分区安全 OTA 升级流程。

---

## 1. 硬件规格与 Flash 分区表

- **推荐主控**：**ESP32-S3**（16 MiB QIO Flash + 8 MiB Octal PSRAM），支持芯片温度传感器读取、双核 FreeRTOS 负载采样及大吞吐 TCP/LwIP 缓冲。
- **分区规划（`firmware/partitions.csv`）**：

| 分区名称 | 类型 / 子类型 | 起始偏移 | 大小 | 用途说明 |
| :--- | :--- | :--- | :--- | :--- |
| `nvs` | `data` / `nvs` | `0x9000` | `24 KiB` (`0x6000`) | 设备运行时参数：Wi-Fi SSID/密码、静态 IPv4、4G 配置、UART 偏好与日志级别 |
| `otadata` | `data` / `ota` | `0xf000` | `8 KiB` (`0x2000`) | OTA 启动槽位选择与镜像有效性状态 |
| `phy_init` | `data` / `phy` | `0x11000` | `4 KiB` (`0x1000`) | Wi-Fi PHY 射频校准数据 |
| `pairing` | `data` / `nvs` | `0x12000` | `24 KiB` (`0x6000`) | 独立保存 Protocomm Security-2（SRP-3072）用户名、盐值与验证器，**升级或重刷 `nvs` 时不覆盖此分区** |
| `ota_0` | `app` / `ota_0` | `0x20000` | `6 MiB` (`0x600000`) | 应用程序主槽位 0 |
| `ota_1` | `app` / `ota_1` | `0x620000` | `6 MiB` (`0x600000`) | 应用程序主槽位 1 |
| `coredump` | `data` / `coredump` | `0xc20000` | `64 KiB` (`0x10000`) | 崩溃转储分区（支持在控制台导出或清除） |

---

## 2. 物理串口传输模式对比

| 特性 | 原生 USB Serial/JTAG (`usb-validation`) | 外接 UART 转换器 (`uart` 默认) |
| :--- | :--- | :--- |
| **对应构建配置** | `firmware/sdkconfig.usb-validation` | `firmware/sdkconfig.defaults` |
| **PC 接入接口** | ESP32-S3 原生 USB-C（关闭 USB 控制台输出以免帧破坏） | USB 转 TTL/UART 芯片（如 CP2102 / CH343 等） |
| **速率配置** | USB 全速物理层自动协商，**忽略波特率与 RTS/CTS**，吞吐高、延迟低 | 开机初始 `115200 bps`，连接配对后可经控制台两阶段协商提升波特率与 RTS/CTS 流控 |
| **4G 模组互斥** | 原生 USB 外设已被 PC 通信占用时，4G 仅可走硬件预接线的 `UART PPP` | 可根据板级硬件接线在 `UART PPP` 与 `USB RNDIS (USB Host)` 间自动或手动选择 |

---

## 3. 串口二进制多路复用帧与控制安全

主机（`internal/link` + `internal/device`）与 ESP32-S3 之间通过同一条串行字节流同时承载 **安全管理 RPC** 与 **多路并发加密 TCP 隧道流**：

1. **帧校验与会话重置**：所有传输帧带魔数前导码、负载长度、会话编号、CRC32 校验与序列控制。拔插重连或重启时主机重建会话（`session` 自增），旧会话待发字节自动丢弃。
2. **Protocomm Security-2 双向认证**：连接建立后先执行基于 SRP-3072 与 AES-GCM 的配对握手；若主机在 Windows 凭据库中尚无或已变更配对密码，管理员面板会提示重新验证配对，同时断开重打开未认证链路避免错误锁定。
3. **背压与滑动窗口信用（Credit）流控**：每条远端 TCP 流拥有独立的接收窗口与关闭同步屏障（Close Barrier），保证高速响应不会撑爆 ESP32 内部 RAM/PSRAM，且 `POST` 生成请求即使关闭也能正确等待资源释放，防止串联 503。
4. **多目标出站白名单**：通过 `targets.set` RPC 下发当前全部启用供应商的 `host:port`（最多 32 个），ESP32 仅允许与已授权 HTTPS 目标建立 Socket。

---

## 4. Wi-Fi 与 4G 蜂窝双上行网络

ESP32-S3 支持独立 Wi-Fi Station 接入与可选的 4G 蜂窝网络上行（需选用对应启用驱动的蜂窝版构建配置 `sdkconfig.cellular-*`）：

- **Wi-Fi**：支持周边 AP 扫描（`wifi_scan`）、DHCP 或手动静态 IPv4 配置、断线重连计数及实测 RSSI 信号强度上报；
- **4G 上行战略与传输投影**：
  - 支持配置上行偏好（`wifi_first` 或 `cellular_first`）；
  - 当检测到固件报告不支持 4G 或未接蜂窝模组时，前端隐藏不可用控件并清晰给出硬件降级原因；
  - 若请求 `usb_rndis` 但当前开发板正通过原生 USB 连接主机，界面自动投影并提示切换为 `uart_ppp`（仅当 `uart_ppp` 模式时才显示并允许保存自定义 APN）。

---

## 5. 双分区安全 OTA 升级

在 Web 控制台「硬件与网关」➔「固件升级与诊断」或命令行执行 `uart2llm firmware <uart2llm.bin>` 时：

1. 后台强制检查无进行中大模型推理请求且设备处于就绪态，随后将网关置为 `maintenance` 维护锁状态并关闭闲置连接池；
2. 主机分片读取 `.bin` 镜像经串口校验推送至非运行中的另一个 OTA 分区（`ota_0` 或 `ota_1`），前端实时显示写入进度百分比；
3. 写入校验证明完整后设备重启进入新分区；若新固件启动成功并完成主机首次状态握手机制，OTA 状态确认固化（`valid`），否则 Bootloader 在下次重启时自动回滚至上一可用分区。
