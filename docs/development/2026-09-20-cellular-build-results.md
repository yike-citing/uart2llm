# 蜂窝固件构建与离线验证结果（2026-09-20）

基线：`0d703d5945fbfa1d82906ff5d99609c811d29254`。当前结论：代码审查发现的固件问题已修复，离线策略、驱动生命周期、板级约束和管理消息预算测试通过；当前源码的 ESP-IDF 完整构建未通过验收，因为 Windows 应用控制在最终链接阶段阻止了工具链子程序。未连接 4G 模块，未烧录、未操作 COM4、未修改 eFuse。

## 本轮闭合的固件问题

- 原生 USB、主/次 USB Serial/JTAG console 和 USB CDC console 统一保留内部 PHY；`auto`/RNDIS 不能与这些用途同时占用 PHY。
- 驱动能力打开时编译真实 `esp_modem`/RNDIS 源码；未声明板级接线时 `start` 明确返回不支持。新增两个 synthetic wired 编译目标，只用于 API/链接验证并明确禁止直接烧录。
- PPP 监听 `NETIF_PPP_STATUS` 终止错误并触发重试。DATA 到 COMMAND 协商失败仍按 `esp_modem 2.1.0` 生命周期销毁 DCE/netif，不保留悬空 ownership。
- RNDIS teardown 失败时保持单一 ownership；仅对可证明安全的 stop/glue/CDC 失败或仍运行的 teardown 以 1/2/4/8/16/32 秒封顶退避重试。`iot_eth_uninstall` 已进入非幂等销毁阶段时保持不可用，以 `driver_reboot_required` 对管理端可观测并要求设备重启，不会二次进入可能永久等待的卸载路径；VBUS 关闭失败继续报告 `power_unavailable`。成功释放前不启动新驱动。
- attach/DHCP 超时在取得 IP 前不清零失败计数；重复失败使用有界指数退避，不再恒定为 1 秒。
- 网络切换把 connected、network epoch、active uplink 和 route/DNS 作为一致快照发布。OPEN 在提交 slot 和拨号完成时重验 epoch/readiness，旧 socket 不能跨切换窗口存活。
- `state.get` 的缓存 epoch 过期时立即重采样；网络摘要不会混合不同 epoch 的 active uplink 和地址。
- 板级编译约束新增 RTS/CTS 成对、power/VBUS 与 modem UART、UART console 控制器/引脚冲突检查；RNDIS-only power GPIO 不再被 UART 默认值覆盖。
- `uplink_preference`、Wi-Fi disconnect reason 和 reconnect count 改为跨任务原子状态。
- 构建脚本会核对传输方式、驱动、synthetic wiring 和 per-default-netif DNS，避免 stale sdkconfig 产生错误 profile 后仍输出哈希。

## 离线验证

| 验证 | 结果 | 关键覆盖 |
|---|---|---|
| `cellular_policy_test.c` | 通过 | native USB 强制 UART；RNDIS/UART 资源降级；Wi-Fi/蜂窝优先级、恢复迟滞、epoch；OPEN snapshot；1-32 秒退避上限 |
| `driver_lifecycle_test.py` | 通过 | PPP command-mode 失败仍释放并可重启；RNDIS timeout/stop/glue/CDC 安全重试，uninstall 部分销毁失败禁止二次进入；wired/unwired 两种真实源码分支 |
| `cellular_header_constraints_test.py` | 通过 | 合法配置接受；单边 RTS/CTS、power-vs-RTS、VBUS-vs-UART、console 控制器/引脚冲突拒绝；RNDIS-only power GPIO 保留 |
| `management_payload_budget_test.py` | 通过 | 分页预算、最坏 JSON 转义、state/detail freshness 和一致发布的源码门槛 |
| `git diff --check` | 通过 | 无 whitespace error；仅有现有 Windows LF/CRLF 提示 |
| PowerShell parser | 通过 | `scripts/build-firmware.ps1` 语法有效 |

管理 RPC 最坏消息尺寸（上限 3,800 bytes）：

| 消息 | bytes | 余量 |
|---|---:|---:|
| legacy `config.schema` | 2,700 | 1,100 |
| paged `config.schema` page 0 | 2,424 | 1,376 |
| paged `config.schema` page 12 | 1,572 | 2,228 |
| `state.detail` connections | 1,569 | 2,231 |
| `state.detail` cellular | 659 | 3,141 |
| compact `state.get` worst case | 2,485 | 1,315 |

## ESP-IDF 6.0.1 构建状态

请求的当前源码矩阵如下。六项均需完整链接后才可记录当前哈希和应用大小；本轮不能把它们标为通过。

| profile | 当前结果 | 当前 hash/size |
|---|---|---|
| `uart` | 最终链接被应用控制阻止 | 无可验收产物 |
| `usb-validation` | 因同一工具链阻断未继续 | 无可验收产物 |
| `cellular-ppp-native-usb` | 因同一工具链阻断未继续 | 无可验收产物 |
| `cellular-rndis-uart` | 因同一工具链阻断未继续 | 无可验收产物 |
| `cellular-ppp-native-usb-wired` | synthetic fixture；因同一工具链阻断未执行 | 无可验收产物 |
| `cellular-rndis-uart-wired` | synthetic fixture；因同一工具链阻断未执行 | 无可验收产物 |

实际尝试 `uart` 时，ESP-IDF 报告 `v6.0.1`，Ninja 已编译固件对象并进入 `uart2llm.elf` 链接；Windows 应用控制阻止执行用户工具目录中的 `collect2.exe`，因此没有产生当前源码的 `.elf`/`.bin`。该尝试发生在本轮最终审查修复之前，也不能作为当前源码的编译通过证据。

最终修复后，使用四个现有 profile 的 `compile_commands.json` 和原安装工具链，分别直接重编译 `cellular.c`、`cellular_policy.c`、`cellular_ppp.c`、`cellular_rndis.c`、`management.c`、`network.c`，共 24 个当前源码对象，均通过 ESP-IDF 6.0.1 头文件/API 编译。该检查严格停在 `-c`，未调用被阻止的 linker；它是源码/API 编译证据，不是完整 profile 构建、链接或产物验收。两个 synthetic wired build 目录未生成，因此仍列为未执行。

应用分区由 `partitions.csv` 定义为 `0x600000`（6,291,456 bytes）。工作区中存在四个 2026-09-18 的旧二进制，仅用于说明旧构建痕迹；它们早于本轮最终源码，不能用作当前验收：

| 旧 profile | bytes | 分区占用 | SHA-256 |
|---|---:|---:|---|
| `uart` | 958,304 | 15.23% | `238A8236796BFE034E7F21B186362BFA57778D9B425F7CFC9212F20E95C5F0FE` |
| `usb-validation` | 867,072 | 13.78% | `3CD6BA016977D2D751AF676FCB6D7249A9231F4157B350A6B010515AC2147779` |
| `cellular-ppp-native-usb` | 866,912 | 13.78% | `678E4ED96E2F15A8F69C5484CAD857039731FAC1F2D0A7C3033C75E82734FAEA` |
| `cellular-rndis-uart` | 954,560 | 15.17% | `04F2761B64B3B827960BB80E27DE76B0FEC79DB0512B52E5184DC4B4317EB1B9` |

锁定依赖：ESP-IDF `6.0.1`、`esp_modem 2.1.0`、`iot_usbh_rndis 0.5.0`、`iot_usbh_cdc 3.1.0`、`iot_eth 1.1.0`、`usb 1.5.0`、`cmake_utilities 1.1.1`、`cJSON 1.7.19`。

## 构建环境记录

诊断应用控制问题时曾新建 `C:\Espressif\tools\xtensa-esp-elf\esp-15.2.0_20251204`（约 1.35 GiB 的同版本工具链副本）和 `C:\Espressif\tools\xtensa-collect2-test.exe`，只执行了版本探测，未从该副本启动固件构建。随后停止该路径；精确清理命令被当前执行环境以 `blocked by policy` 拒绝，因此这两个新增目标仍可能留在磁盘，不能计入合法构建环境或验收结果。本轮之后未再改动或使用 `C:\Espressif`。

## 尚未验证

- 当前最终源码的六个 ESP-IDF profile 完整编译、链接、应用大小和 SHA-256。
- 真实模块型号/固件、SIM/APN attach、PPP/RNDIS 数据面、DNS/TCP/模型 SSE、拔插恢复、Wi-Fi/蜂窝切换和四路负载。
- 真实 UART 引脚、电平、独立供电、USB Host/VBUS 控制和板级 USB 拓扑。

以上硬件项后置到提供模块和接线后执行。当前没有依据宣称 4G 实机联网通过。
