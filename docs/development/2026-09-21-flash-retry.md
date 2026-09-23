# 烧录、遥测与回归重试记录

日期：2026-09-21。用户明确要求重试此前未完成流程；本次从原安装路径重新激活 ESP-IDF 6.0.1，没有替换或移动受控工具。

## 已发生的结果

1. `scripts/build-firmware.ps1 -Transport usb-validation` 完整链接及镜像生成成功。USB 镜像 873408 bytes，首轮 SHA-256 为 7E2A9C664391B5A8F634AEAB6529C58818993981F2ACA25259123D8607E86A2C。
2. 经应用管理通道尝试升级后出现 UART acknowledgement timeout，设备断线，不能把此次尝试记为升级成功。随后正常 CLI stop 成功。
3. 使用原 ESP-IDF Python 的 esptool，在 COM4 以 460800 写入本构建的 bootloader、分区表、OTA 选择数据和应用；每段哈希校验通过。未擦除配置 NVS（0x9000..0xefff）或 pairing（0x12000..0x17fff）。
4. 新候选后台 `0.3.0-dev.7-telemetry` 已启动，自动重连并配对成功，运行分区 ota_0，镜像状态 2。CPU 2.509%、每核 4.678%/0.340%、温度 35°C 均 valid=true，来自新硬件采样。内部空余 75227 / 总量 377195 bytes；PSRAM 空余 8010656 / 总量 8388608 bytes。
5. 初次完整 Go 回归暴露两个 SSE 终态统计问题，Sol high 子代理修复 `usageBody.Read` 同步 SSE 模式；缺失 DONE/message_stop 的记录保留用量、结果为未知。主代理再次 `go test ./... -count=1` 全部通过，gateway 7.554s。

## 实机发现并继续修复的问题

联网尚未恢复时，两个客户端冒烟均未通过：第一轮默认模型 deepseek-flash 已被用户映射为 deepseek-v4.1-flash，返回 404；第二轮使用已发布的 deepseek-v4-pro，设备尚未联网，返回 502。原始失败证据分别保留在 telemetry-codex-smoke.json 与 telemetry-codex-pro-smoke.json 对应的当日记录，不删除或改写为通过。

主代理审查发现：management.c 的 uplink.preference、cellular.transport 两个 string 枚举字段最大长度均为 0，但 validate 先执行通用字符串长度校验。新默认字段使已保存旧配置在 merge_with_defaults 后始终校验失败，加载器回退为空 Wi-Fi 的默认配置。NVS active 未被覆盖，需修正字段契约后重新启动验证旧值恢复。用户现有上游映射未更改。

## 修复后实机结果

Sol high 子代理把 uplink.preference 最大长度修正为 14、cellular.transport 修正为 9，并增加执行生产 defaults/validate/merge/加载分支的主机 C 回归。主代理复跑配置回归和管理消息大小检查通过；compact state 最坏 3521/3800 bytes。该测试使用主机 cJSON 子集，不代表真实 NVS 掉电测试；下面的实际重启补充正常加载证据。

USB 固件重新完整链接成功，COM4 再次写入应用并校验通过。原 NVS 配置 **revision=14** 自动恢复，Wi-Fi SSID 和已设置密码状态恢复，active_uplink=wifi；没有重新写入 Wi-Fi 凭据。

| 检查 | 结果 |
|---|---|
| 当前后台切换 | 0.3.0-dev.7-telemetry 在 8765/8766 运行；自动连接、配对成功 |
| 当前 Web 资源 | 8766 实际返回 index-BExJJ2Or.js / index-Sm9DhIAr.css，已切换到上轮通过 142 项测试的新 UI |
| 实机连续采样 | 30 秒、30 个独立设备采样，全部 CPU/温度/两类内存及总量有效 |
| 负载期间 CPU | 3.340%–14.363%；期间最多两个真实模型请求 |
| 芯片温度 | 47–53°C |
| 内部 RAM 空余/总量 | 44439–73211 / 377195 bytes |
| PSRAM 空余/总量 | 8010552–8010656 / 8388608 bytes |
| Codex Responses 冒烟 | 实际安装的 Codex、deepseek-v4-pro：通过，真实请求及 SSE 完整终态均观测到 |
| Codex 单独取消回归 | 通过：活动请求取消被网关记录、连接释放、后续请求成功 |
| Codex 单独计划模式 | 通过：实际 app-server collaborationMode=plan，计划块和只读约束通过，Responses 终态完整 |
| Harness Chat 冒烟 | 原主回复及流式接收成功，但辅助请求失败；把本地供应商目录旧 deepseek-flash 同步为网关实际发布的 deepseek-v4.1-flash 后，全部检查通过。保留原失败报告。未改网关自定义映射或供应商凭据 |
| 应用内有线 OTA 重试 | **通过**，13.813 秒上传；新会话、联网恢复、配置保持、无崩溃转储、Wi-Fi 省电关闭均通过 |
| Harness 工作流 | **29 项检查全部通过**：计划审批前不写入、skill、文件搜索/读取、真实子代理及返回标记、审批后写入与执行 11 个夹具测试。11 个模型请求全部成功，最多两路，管理接口最大响应 32ms；清理与路由恢复通过 |
| 全工程静态检查 | go vet ./... 通过 |

原始证据：同目录的 telemetry-live-samples、telemetry-codex-restored-smoke、telemetry-harness-catalog-smoke、telemetry-harness-workflow、telemetry-ota-retry 当日 JSON 文件。其它 profile 结果及 Codex 整套回归限制见下文。

## 其它固件完整构建

PPP Native USB 和 RNDIS UART 已在原安装工具链下完整链接及生成 bin，未烧录，因为当前未连接 4G 模块。

原 firmware/sdkconfig 含 USB 模式残留，而 UART 默认配置开启控制台输出，首次 UART 构建被 link.c 的“控制台会污染二进制帧”检查正确拒绝。保留该本地配置；以 sdkconfig.defaults 在独立 build-uart-clean 目录配置并构建通过。该目录 U2_USB_VALIDATION 关闭，运行时统计开启。

| Profile | 应用大小 | SHA-256 |
|---|---:|---|
| UART（干净配置） | 965952 bytes | D560C66D050395FBDF81E041C149DE6A54BBE772E720E889A5E6029B201BE32F |
| cellular-ppp-native-usb | 889824 bytes | BF2E4E8C1888E0E06B1DD65BE657A72E703ECAB1B6BA247421724384B8DA1793 |
| cellular-rndis-uart | 966608 bytes | 081F2BFE359E0807C58AD31F83E17CB4D3C5B45D2C9676A318E402A64CDCFE1B |

这些构建通过不等于 UART 2M 物理链路或 4G PPP/RNDIS 硬件验收，现有 COM4 实测仍是原生 USB Serial/JTAG。

## 最终候选产物

目录：dist/telemetry-live-verified。

| 文件 | 大小 | SHA-256 |
|---|---:|---|
| uart2llm-agent-windows-x64.exe | 15252992 bytes | DB209782411EC2E88BABE801D01E9096FB2479A29827BD39720C3D1548637E4D |
| uart2llm-esp32s3-usb.bin | 873408 bytes | 2ABF2857A607DA3DF099EF457F57FA8CF467D995043AD5950BD7C9497E6EA181 |

USB bin 是与当前开发板匹配的应用镜像，可通过管理页面的有线升级上传；不是从空白 Flash 的 0 地址烧录的合并镜像。同目录提供 SHA256SUMS.txt。固件内部版本字符串仍为历史 0.2.0-dev，本轮精确构建身份以镜像散列为准。

## 环境边界

浏览器控制重试仍返回 `unsupported Codex auth method: apikey`；本次不把静态资源或 SSR 检查声称为页面视觉验收。4G 模块未连接，继续保留用户既定的后续实机验证范围。

## Codex 整套回归发现的限制

两次 all 运行均未整体验收通过，不能以冒烟通过替代：第二轮分阶段输出中 smoke 通过；reasoning 客户端回合失败；workflow 完成了文件变更、执行和独立夹具验证，但进程/回合未正常成功；subagent 在 300 秒超时、未写入子代理证据；multiturn 10.99 秒通过（恢复同一会话与记忆校验）。取消阶段之后脚本挂起，未生成最终 all JSON。

faulthandler 捕获了 Windows 测试脚本的清理缺陷：subprocess 的继承管道可能让超时清理继续等待，run_cancel 的 stderr.read() 也可能无限等待；观察器默认 server_close 等待未结束 handler。主代理仅终止自己创建并核对身份的测试 Python 进程，后台和设备保持运行。Sol high 子代理正在修复测试脚本的有限时间清理；正式单独取消与计划模式报告分别为 telemetry-codex-cancel-diagnostic 和 telemetry-codex-plan 当日 JSON。

此时仍不能宣称 Codex 全功能或项目全部验收通过。

收尾设备状态（17:56）：已连接/配对/Wi-Fi 联网，活动请求为 0，运行 ota_1 且镜像已确认（state=2）。CPU 3.440%、温度 49°C、内部 RAM 72623/377195 bytes、PSRAM 8010656/8388608 bytes，全部有效；CRC 错误与重传均为 0。精简证据保存在 telemetry-final-state 当日 JSON。

测试脚本已修复输出管道/超时清理与观察器关闭：主代理独立执行 `python -m unittest scripts.test_codex_check`，30 项通过（3.376s）。随后真实 `--phase cancel` 再次通过，网关取消计数、连接释放及后续请求均通过，报告为 2026-09-21-telemetry-codex-bounded-cancel.json。脚本修复不改变 Agent 或固件散列，也不消除上文已观察到的推理/子代理失败；没有把不完整 all 运行补写为通过。

最后代码审查将 cancel 从先终止根进程改为直接终止本 runner 拥有的整棵进程树，避免根退出后遗漏后代；新增定向回归。主代理最终复跑 **31/31 项通过（3.375s）**，差异检查通过。该最终清理小改动仅做离线验证，未再次运行真实模型；上面的真实取消证据对应此前 30 项通过的版本。
