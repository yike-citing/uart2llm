# 补充说明：ESP32-S3 硬件选型、双口区分、4G 上行与企业锁板模式

本篇作为硬件技术补充，详细说明固件构建形态、Flash 分区规划、Wi-Fi / 4G 双上行选择以及可选的企业预置锁板配对模式。

---

## 1. 硬件规格与双 Type-C 接口说明

- **推荐模组**：**ESP32-S3-N16R8**（16 MiB Flash + 8 MiB Octal PSRAM），具备充足缓冲处理多路并发大流量 SSE 响应并上报温度与双核负载。
- **双口连接辨别**：
  - **原生 `USB`（或 `OTG`）口**：直连 ESP32-S3 内置 USB Serial/JTAG，对应 **`usb-validation`** 固件。无需串口芯片转换，**忽略一切波特率与流控设置，日常桌面使用首选**。
  - **`UART` / `COM` 口**：连接板载 CP2102/CH343 芯片，对应 **`uart`** 默认固件。初始连接速度 `115200 bps`，绑定后可协商提高波特率。

---

## 2. Flash 分区规划（`firmware/partitions.csv`）

| 分区 | 偏移 | 大小 | 说明 |
| :--- | :--- | :--- | :--- |
| `nvs` | `0x9000` | `24 KiB` | 存储 Wi-Fi SSID/密码、IP 策略、4G 参数等配置 |
| `otadata` | `0xf000` | `8 KiB` | 双分区 OTA 激活槽位记录 |
| `phy_init` | `0x11000` | `4 KiB` | Wi-Fi 射频参数 |
| `pairing` | `0x12000` | `24 KiB` | 存放 SRP-3072 验证器（首次自动协商认领或企业预烧写均存此处，日常 OTA/重配 Wi-Fi 不会覆盖） |
| `ota_0` | `0x20000` | `6 MiB` | 应用槽位 0 |
| `ota_1` | `0x620000` | `6 MiB` | 应用槽位 1 |
| `coredump` | `0xc20000` | `64 KiB` | 崩溃转储诊断分区 |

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
3. 此后该设备在初始化时读取到 `pairing` 分区中存在预置凭据（无 `auto` 认领标志），将永久拒绝自动重认领；员工在使用时只需打开 Web 控制台 **「串口与网络」**，展开右侧 **`高级选项：手动输入企业预置配对凭据`**，填入 `.local/board-01/pairing.json` 中的用户名密码一次即可。
