# 补充说明：ESP32-S3 硬件选型、双口区分、4G 上行与企业锁板模式

本篇作为硬件技术补充，详细说明固件构建形态、Flash 分区规划、Wi-Fi / 4G 双上行选择以及可选的企业预置锁板配对模式。

---

## 1. 硬件规格与双 Type-C 接口（通用双模架构）

- **推荐模组**：**ESP32-S3-N16R8**（16 MiB Flash + 8 MiB Octal PSRAM）或 **ESP32-S3-N8R8**（8 MiB Flash + 8 MiB Octal PSRAM），具备充足缓冲处理 8 路并发大流量 SSE 响应并上报温度与双核负载。
- **双口并发自适应传输（`CONFIG_U2_DUAL_TRANSPORT=y`）**：
  - 默认通用固件同时启用 ESP32-S3 原生 `USB-Serial/JTAG`（`GPIO 19/20`）与板载 `UART0`（`TX=43, RX=44`），分别运行独立的 `usb-rx` 与 `uart-rx` COBS 解帧任务；
  - 当主机在任一端口发起 `U2_HELLO` 握手时，固件原子切换活动物理通道并自动重置会话，因此用户在开发板的 **`USB`** 口（`VID 303A:1001`，免波特率推荐）与 **`UART` / `COM`** 口（CH340/CP210x `115200 bps`）间拔插或切换端口时**无需重刷不同固件**。
  - 若需纯单模或蜂窝模组编译，仍可通过 `sdkconfig.usb-validation` 等配置独立构建。

---

## 2. Flash 分区规划（`firmware/partitions.csv`）

| 分区 | 偏移 | 大小 | 说明 |
| :--- | :--- | :--- | :--- |
| `nvs` | `0x9000` | `24 KiB` | 存储 Wi-Fi SSID/密码、IP 策略、4G 参数等配置 |
| `otadata` | `0xf000` | `8 KiB` | 双分区 OTA 激活槽位记录 |
| `phy_init` | `0x11000` | `4 KiB` | Wi-Fi 射频参数 |
| `pairing` | `0x12000` | `24 KiB` | 存放 SRP-3072 验证器（首次自动协商认领或企业预烧写均存此处，日常 OTA/重配 Wi-Fi 不会覆盖） |
| `ota_0` | `0x20000` | `3.5 MiB` (`0x380000`) | 应用槽位 0 |
| `ota_1` | `0x3a0000` | `3.5 MiB` (`0x380000`) | 应用槽位 1 |
| `coredump` | `0x720000` | `64 KiB` (`0x10000`) | 崩溃转储诊断分区（适配 8 MiB 与 16 MiB Flash） |

---

## 3. 4G 蜂窝上行扩展（可选）

如果办公桌面周边甚至没有手机热点或 Wi-Fi，可选用带 4G 模组构建配置（`sdkconfig.cellular-ppp-native-usb` 或 `sdkconfig.cellular-rndis-uart`）：
- 支持 `wifi_first`（Wi-Fi 优先、4G 兜底）或 `cellular_first` 上行策略；
- 当电脑已占用 ESP32 原生 USB 时，固件会自动将 4G 模组接入方式约束/投影为板上已接线的 `UART PPP`，避免 USB 外设冲突。若硬件未接入 4G 模组，控制面板自动隐藏对应开关避免误操作。

---

## 4. 进阶附录：企业集中分发时的预置锁板配对模式

普通个人用户无需进行此操作（首次插上即可全自动完成安全认领协商）。

如果企业 IT 部门需要在设备发放前**预先锁死每块小板的唯一配对密码**、不允许后续在任何陌生电脑上首次认领：

1. 在出厂发放计算机上为该小板生成专属凭据与验证器镜像：
   ```powershell
   python scripts/provision-device.py --output .local/board-01
   ```
2. 连同应用固件一起将 `pairing.bin` 烧入 `0x12000` 分区：
   ```powershell
   esptool --chip esp32s3 -p COM4 -b 460800 write-flash 0x0 bootloader.bin 0x8000 partition-table.bin 0xf000 ota_data_initial.bin 0x12000 .local/board-01/pairing.bin 0x20000 uart2llm.bin
   ```
3. 此后该设备在初始化时读取到 `pairing` 分区中存在预置凭据（无 `auto` 认领标志），将永久拒绝自动重认领；员工在使用时只需打开 Web 控制台 **「设备与网络 ➔ 连接」**，展开下方的 **`企业预置配对凭据（锁板模式）`**，填入 `.local/board-01/pairing.json` 中的用户名密码一次即可。
