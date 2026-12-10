# UART2LLM 产品需求规格与分阶段开发计划（Roadmap v3）

> **文档定位**：本计划基于 [产品级工程审查报告基线](PRODUCT_ENGINEERING_REVIEW.md) 与真机硬件压测结果（ESP32-S3 Native USB + DeepSeek Harness `@deepseek-ai/dsh`）制定，作为后续所有功能开发、架构加固与文档扩展的**单一事实来源（Single Source of Truth）**。

---

## 1. 规划背景与演进说明

### 1.1 已完成基础能力与真机验证基线

在进入本版路线图前，项目已完成原型闭环并通过了真实 ESP32-S3（`COM4`）与 DeepSeek Harness（`@deepseek-ai/dsh`）端到端验证：

- **串口安全隧道与并发能力**：初期实现主机端终结 TLS 1.2/1.3、HTTP/2 连接池复用与 4 路物理串口 TCP 通道（在真实 `COM4` 链路上验证了 16–32 路并发 SSE 流、`8` 进程并发 `@deepseek-ai/dsh`、总计近万帧收发 **0 错帧 / 0 重传**）；自 Phase P0（`WP-CH8`）起进一步取消默认 4 通道限制，直接扩展为 **8 路物理串口 TCP 数据通道（12 逻辑通道）**。
- **多协议网关与账本基础**：上线 14 套主流供应商预设、OpenAI Chat / Responses 与 Anthropic 双向桥接、Token / 费用（CNY/USD）统计、会话聚合与实时抓包检查器（含敏感请求头自动脱敏）。
- **零接触配对与 GUI 主线雏形**：上线 SRP-3072 首次自动配对协商（`sec-claim`）、Web 控制台 V2（含内置「AI 对话」页）以及 GUI 优先的文档重构。

### 1.2 从“工程原型”升级为“商业化产品”的演进重点

结合 [PRODUCT_ENGINEERING_REVIEW.md](PRODUCT_ENGINEERING_REVIEW.md) 指出的体验断崖、安全性漏洞与容量瓶颈，以及实测中发现的边界缺陷（例如 `queue_timeout_seconds` 设为 `0` 触发 `omitempty` 导致热更新失败 `CFG-01`），将原有路线图正式升级为 **Phase P0 -> Phase P1 -> Phase P2 + 配套文档轨道**：

1. **体验破局优先（P0）**：打通第 0 步空板图形化一键刷机与智能串口识别、解除自定义上游探测死锁、将内置「AI 对话」升级到日常办公可交付水准、收紧 TOFU 物理换绑与同机多用户鉴权边界。
2. **加固与扩容（P1）**：清偿三代 UI 并存与安装包脚本债务、修复双轴遥测语义、实现跨域名连接池 LRU 淘汰与 RPC 超时隔离、升级串口多帧滑动窗口（8 帧窗口 + 2048 B 负载）与纯 Go 分片账本。
3. **信创跨平台与生态扩展（P2）**：支持统信 UOS / 银河麒麟（Linux）与 macOS、落地非对称固件签名与安装包 Authenticode 签名、完善推理块/PDF/多模态桥接与 Embeddings/Rerank/Gemini 接口、以声明式适配器支持更多 AI 编程工具。

---

## 2. 产品定位、核心用户画像与架构合规红线

### 2.1 三类核心目标用户画像

| 用户画像 | 典型使用场景 | 核心诉求与验收导向 |
| :--- | :--- | :--- |
| **画像 A：受控内网非技术办公人员** | 公文润色、周报撰写、表格整理、资料翻译 | **全程零命令行**：插线即识串口、网页向导一键初始化空板、内置「AI 对话」支持 Markdown/表格排版与多会话保存、报错全中文人话指引 |
| **画像 B：隔离网软件研发工程师** | Claude Code / Codex / OpenCode / DeepSeek Harness 高频编程 | **高吞吐与协议完整性**：大数据包流式传输低延迟、支持 16–32 MiB 上下文与多模态/PDF/Thinking 块无损透传、10 万+ 条长期账本、客户端一键接管 |
| **画像 C：政企安全保密与 IT 运维管理员** | 隔离网终端终端准入审计、企业批量配发设备 | **可审计、可锁板、跨平台**：零网卡零路由可验证证据、同机多用户鉴权隔离、防私接物理按键授权、安装包无 EDR/SmartScreen 拦截、统信/麒麟支持 |

### 2.2 四条架构合规红线（Non-Negotiable Invariants）

> [!CAUTION]
> 以下四条架构底线在任何迭代、性能优化或界面重构中均**严禁突破**，任何违背红线的 PR 均不得合入主线：

1. **零虚拟网卡、零路由修改、零系统全局代理**：主机端严禁通过 RNDIS、CDC-ECM、NCM 或 TUN/TAP 建立虚拟网卡，严禁修改操作系统路由表或全局 `HTTP_PROXY`/`HTTPS_PROXY`；ESP32-S3 外网 IP 与办公电脑完全物理逻辑隔离。
2. **本机端到端 TLS 终结与密钥隔离**：上游 API Key 仅存本机受信任凭据库；TLS 1.2/1.3 握手与根证书校验必须在主机 Go 进程内完成；ESP32-S3 仅转发密文 TCP 字节流并强制校验 32 条 `host:port` 目标白名单，硬件丢失不泄露任何明文与密钥。
3. **100% 纯离线前端自包含**：Web 控制台（见 [package.json](../web/package.json)、[style.css](../web/src/style.css)）必须完全离线可用，严禁引入任何外网 CDN 字体、图标、脚本或远端统计探针。
4. **极简依赖与源码安全合规门禁**：保持纯 Go 零 CGo、极简第三方依赖（参考 [go.mod](../go.mod)）；每次变更必须 100% 通过 [check-source.py](../scripts/check-source.py)（无本机绝对路径、无疑似密钥、无失效本地链接）与全量自动化测试。

---

## 3. 分阶段开发计划（Phase P0 ~ Phase P2）

### 第一阶段（Phase P0）：8 通道架构扩容、体验破局与高危安全加固

> **阶段目标**：取消默认 4 通道限制直接扩展至 **8 路并发 TCP 通道**，同时消除新手上手断崖与交互死锁，让非技术办公用户无障碍用上图形化刷机与办公级「AI 对话」，并封堵跨主机/多用户高危安全缺陷。

#### `WP-CH8`：取消 4 通道限制，全栈升级至 8 路物理 TCP 数据通道
- **涉及模块**：[sdkconfig.defaults](../firmware/sdkconfig.defaults)、[sdkconfig.usb-validation](../firmware/sdkconfig.usb-validation)、[u2.h](../firmware/main/u2.h)、[link.c](../firmware/main/link.c)、[network.c](../firmware/main/network.c)、[management.c](../firmware/main/management.c)、[frame.go](../internal/link/frame.go)、[link.go](../internal/link/link.go)、[pool.go](../internal/gateway/pool.go)、[server.go](../internal/admin/server.go)、[scheduler.mjs](../integrations/deepseek-harness/scheduler.mjs)
- **改造内容**：
  1. **固件 8 通道与 PSRAM 任务栈**：全线开启 `CONFIG_SPIRAM_ALLOW_STACK_EXTERNAL_MEMORY=y` 与 `CONFIG_LWIP_MAX_SOCKETS=16`；定义 `U2_DATA_CHANNELS 8` 与 `U2_CHANNELS 12`（`0=management`、`1..8=TCP`、`9=telemetry`、`10=logs`、`11=OTA`）；将 8 路通道对应的 `data-tx`、`tcp-write`、`tcp-read`、`tcp-connect` 任务栈通过 `xTaskCreateWithCaps` 放入 8 MB PSRAM，确保 ESP32-S3 内部 SRAM 裕量充足。
  2. **主机链路、连接池与调度器对齐**：同步更新 `internal/link`、`upstreamPool`（`MaxIdleConns: 16, MaxIdleConnsPerHost: 8, MaxConnsPerHost: 8`）、`/admin/v1/capabilities` 与 DeepSeek Harness 调度器（`maxActive` 上限放宽并默认设为 `8`）。
- **验收标准**：ESP-IDF 双目标编译与主机 `go test` / `scheduler.test.mjs` / `management_payload_budget_test.py` 全绿；`COM4` 实测 `capabilities.device.max_connections == 8`、`logical_channels == 12`，8 路并发下内部 SRAM 健康且 0 错帧。

#### `WP-P0-1`：解除自定义上游探测死锁、全量错误汉化与配置热更新修复
- **对应审查项**：`UX-02`、`UX-06` 及压测发现 `CFG-01`
- **涉及模块**：[v2-providers.tsx](../web/src/v2-providers.tsx)、[model.ts](../web/src/model.ts)、[main.tsx](../web/src/main.tsx)、[config.go](../internal/config/config.go)
- **改造内容**：
  1. **解除探测按钮死锁**：将供应商卡片「探测模型」按钮的禁用条件从依赖 `!u.statusGood`（要求已有已启用模型映射）解耦，改为仅校验设备在线且外部上行链路连通、当前未保存/未阻塞即可触发探测；在卡片显著位置展示「API Key 已配置 / 未配置」状态徽章。
  2. **全站错误汉化与术语消隐**：扩展 `explainError()` 映射表，覆盖全部后端 HTTP 4xx/5xx（400/401/403/404/409/413/429/502/503/504）、设备 RPC 超时与修订版本冲突提示，并将面向终端用户的底层工程术语（`SRP-3072`、`CAS`、`NVS`、`Endpoint` 等）替换为场景化中文引导文案。
  3. **修复 `CFG-01` 配置热更新缺陷**：移除或白名单放行 [config.go](../internal/config/config.go) 中 `Host.QueueTimeout`（`queue_timeout_seconds`）的 `omitempty` 标签，防止将其热更新为 `0` 后在后续 `PATCH /admin/v1/config` 中触发 `unknown host configuration "queue_timeout_seconds"` 报错。
- **验收标准**：新建自定义上游且 `model_mappings` 为空时可直接点击「探测模型」拉取并发布模型；全站常见错误弹窗均显示中文排障建议；`queue_timeout_seconds` 在 `0` 与正整数之间反复切换热更新 100% 成功。

#### `WP-P0-2`：智能串口芯片识别与内置纯 Go「空板一键刷机向导」
- **对应审查项**：`UX-01`、`UX-04`、`UX-05`
- **涉及模块**：[windows.go](../internal/serialport/windows.go)、新增纯 Go 烧录包 `internal/espflash/`、[server.go](../internal/admin/server.go)、[v2-hardware.tsx](../web/src/v2-hardware.tsx)、[v2-dashboard.tsx](../web/src/v2-dashboard.tsx)、[package-offline.py](../scripts/package-offline.py)
- **技术决策**：避免继续依赖 PyInstaller 解压运行外部 `esptool.exe`（易触发政企终端 EDR 与 SmartScreen 拦截），直接在 Go 主程序内实现轻量级 ESP32-S3 ROM SLIP 烧录器。
- **改造内容**：
  1. **智能硬件端口识别**：通过 Windows SetupAPI / PnP 注册表提取串口设备友好名称、USB `VID:PID` 与接口描述，识别并置顶标注 `ESP32-S3 原生 USB 口 (303A:1001)`、`USB-UART 桥接芯片 (CH343/CP210x/FTDI)`，隐藏或折叠非硬件虚拟端口。
  2. **纯 Go 图形化一键初始化向导**：在守护进程内置 ESP32-S3 ROM 握手、RTS/DTR 自动进入下载模式与 zlib 分块写入能力，新增 `POST /admin/v1/flash-blank` 与 SSE 实时百分比进度事件；配合打包产出的合并单文件全量固件镜像，在首页引导卡与「硬件与网络」页提供「插线 -> 选型号/固件 -> 一键初始化烧录 -> 自动连入配对」向导。
  3. **插错口主动诊断**：当所选固件类型（Native USB vs UART）与当前串口 `VID:PID` 不匹配，或握手无响应时，弹窗给出换插板载另一 Type-C 口或更换全功能数据线的定向提示。
- **验收标准**：空白未烧录 ESP32-S3 插入电脑后，无需打开终端或输入任何十六进制偏移地址，在网页向导点选 1 次即可完成首次刷机、自动连接与配对；端口列表清楚显示硬件芯片类型。

#### `WP-P0-3`：内置「AI 对话」升级至日常办公交付标准
- **对应审查项**：`UX-03`
- **涉及模块**：[v2-chat.tsx](../web/src/v2-chat.tsx)、新增纯离线渲染器 `web/src/markdown.tsx`、[api.ts](../web/src/api.ts)、[main.tsx](../web/src/main.tsx)、[server.go](../internal/admin/server.go)、[local.go](../internal/sessions/local.go)
- **改造内容**：
  1. **纯离线排版与代码复制**：编写零外部依赖的轻量安全 Markdown/GFM 渲染器，支持标题、有序/无序列表、对齐表格、代码高亮与代码块右上角一键复制。
  2. **修复中文输入法（IME）误发送**：输入框 `onKeyDown` 增加 `!e.nativeEvent.isComposing && e.keyCode !== 229` 判断，消除中文/日文拼音组合选词按 Enter 时发送半截文本的问题。
  3. **复用认证与上下文滑动窗口**：改用 [api.ts](../web/src/api.ts) 统一的 401 自动重建会话封装，挂机超过 8 小时不断连；内置 Token 预算估算，超限前提供自动裁剪较早轮次历史或提示开启新会话。
  4. **多会话本地持久化与状态提升**：在后端本地数据目录持久化网页对话列表与内容，将流式接收状态提升至全局路由之外，支持左侧栏新建、切换、重命名、导出 Markdown 与删除对话，切换导航菜单或刷新页面不丢对话。
- **验收标准**：表格/代码/公文排版工整可复制；搜狗/微软拼音选词回车零误触；流式生成中途切换到「运行看板」再切回仍持续渲染；刷新页面后历史对话列表完整恢复。

#### `WP-P0-4`：多槽位物理授权 TOFU 配对、凭据防误覆写与同机多用户隔离
- **对应审查项**：`REL-01`、`REL-02`
- **涉及模块**：[management.c](../firmware/main/management.c)、[manager.go](../internal/device/manager.go)、[server.go](../internal/admin/server.go)、[main.go](../cmd/uart2llm/main.go)、[v2-hardware.tsx](../web/src/v2-hardware.tsx)
- **改造内容**：
  1. **固件 4 槽位配对 + `BOOT` 物理按键换绑授权**：将 NVS 配对凭据扩展为最多 **4 个主机配对槽位（LRU）**。全新空白板（0 槽位）保持第 1 台电脑 **零按键自动认领**；当板卡已有至少 1 台认领主机时，另一台陌生电脑发起未认证 `sec-claim` 必须检测到板载 **`BOOT`（`GPIO0`）物理按键按下确认** 才写入新槽位，既保留原电脑配对不失效，又彻底封堵物理短接/未授权静默接管漏洞，前端同步弹出「请按一下开发板 BOOT 键授权本电脑」图文提示；企业预烧录锁板模式（`!auto_claimed`）继续无条件拒绝一切 `sec-claim`。
  2. **按板卡唯一 ID 隔离主机凭据与半连接自愈**：[manager.go](../internal/device/manager.go) 将自动认领凭据按设备芯片唯一标识分槽存储，禁止覆盖通用企业锁板凭据；修复 `autoClaim` 失败后保留在 `connected: true, paired: false` 状态导致后台重连循环不再重试的死锁。
  3. **本机管理端启动票据鉴权与 ACL 隔离**：取消无条件免密签发会话 Cookie 的 `POST /admin/v1/session` 后门，改为守护进程启动时在当前用户配置目录写入仅当前 OS 账户可读的 `0600` 启动一次性票据，浏览器打开时通过 `#boot=` 片段校验换取 `HttpOnly; SameSite=Strict` 会话 Cookie 并立即清除 URL 片段（CLI 维持 `admin-token` 校验），阻止同机多用户/远程桌面低权限账户越权读取 `/admin/v1/api-token`、聊天记录与刷机接口。
- **验收标准**：A/B 电脑共用同一开发板互不覆盖失效，未按 `BOOT` 键无法静默认领已绑定开发板；企业锁板凭据永不被空白板误洗；同机其他本地账户无法免密访问 `/admin/v1/*`。

---

### 第二阶段（Phase P1）：架构可靠性加固、UI/打包清理与高吞吐扩容

> **阶段目标**：清偿前端历史代码与打包脚本债务，解除 4 通道异域饥饿、RPC 连坐断流与单帧停等吞吐瓶颈，支撑重度 AI 编程工程师长期高频使用。

#### `WP-P1-1`：清理三代 UI 债务、统一安装包链路与补齐 V2 专业运维能力
- **对应审查项**：`UX-05`、`UI-01`、`UI-02`、`UI-03`
- **涉及模块**：[web/src/](../web/src/)、[native/](../native/)、[windows.nsi](../packaging/windows.nsi)、[package.ps1](../scripts/package.ps1)
- **改造内容**：
  1. 移除废弃的 V1 页面组件（`pages.tsx`、`dashboard.tsx`、`providers.tsx`、`clients.tsx`、`usage.tsx`）及功能滞后的 C++ wxWidgets `native/` 代码树；统一 `windows.nsi` 与 `package.ps1` 的主程序入口、服务/快捷方式名称为 `uart2llm-agent-windows-x64.exe`。
  2. 修复 [v2-dashboard.tsx](../web/src/v2-dashboard.tsx) 实时硬件遥测图：拆分串口吞吐量（`KiB/s`）与 `CPU %` 双轴/独立图防止高吞吐压扁 CPU 曲线；校正主机视角的上行写入/下行读取标签方向；在 `AreaChart` 中使用 `React.useId()` 隔离渐变 `id`。
  3. 补齐 V2 页面丢失的专业控制项与无障碍体验：在 `V2Hardware` 恢复 `factory_reset`（使用自定义模态框替代原生 `window.confirm`）、CoreDump 导出与清理、设备端 UART 高波特率（2–3 Mbps）切换、OTA 上传 4 MiB 前置校验，以及结构化表格化的网络诊断与 FreeRTOS 任务栈视图；在 `V2Providers` 补全自定义请求头、优先级编辑、缓存读写单价输入与页面底部常驻未保存栏；为 `Drawer` 增加 Focus Trap、背景滚动锁定并拆分细粒度异步锁代替全局单一 `busyRef`。
- **验收标准**：`.\scripts\build-ui.ps1 -SkipInstall` 全绿且产物体积瘦身；NSIS 安装/卸载与托盘入口一致；V2 覆盖全部设备/供应商高级运维项。

#### `WP-P1-2`：跨域名连接池 LRU 淘汰、RPC 超时隔离与固件异步看门狗
- **对应审查项**：`REL-03` 及第 5.1 节「多路通道异域池饥饿」
- **涉及模块**：[pool.go](../internal/gateway/pool.go)、[gateway.go](../internal/gateway/gateway.go)、[inspector/](../internal/inspector/)、[link.go](../internal/link/link.go)、[network.c](../firmware/main/network.c)、[management.c](../firmware/main/management.c)
- **改造内容**：
  1. **连接池主动 LRU 淘汰与状态修正**：当 8 条 ESP32 物理 TCP 通道均被连接池占据而有新域名（第 9+ 家供应商）拨号时，`upstreamPool` 按 LRU 主动驱逐最久空闲连接让出通道；在配置变更时主动调用 `Device.SyncTargets` 批量同步 32 目标白名单；修复 `pool_enabled = false` 时未剥离下游 `Accept-Encoding` 导致压缩体跳过 Token 统计的问题。
  2. **控制面与数据面故障隔离**：将 [link.go](../internal/link/link.go) 中 `Link.RPC` 升级为按 `rpcID` 并发复用的响应路由表，单个管理 RPC 超时仅取消该笔等待，**严禁调用 `l.Close()` 连坐摧毁正在流式推理的 TCP 通道**；为 [inspector](../internal/inspector/) 增加周期性内存过期清理协程。
  3. **固件去阻塞与动态回滚窗口**：将 `u2_wifi_scan` 改为非阻塞事件触发（不在持有全局递归锁期间阻塞管理任务），为 `getaddrinfo` 增加有界超时；将 `management`、`uart-rx`、`uplink-manager` 注册到 ESP-IDF 硬件 Task Watchdog；配置中含 4G 蜂窝启停时动态延长两阶段确认窗口至 **75 秒**。
- **验收标准**：依次高频请求 6 个不同域名供应商零 `503` 池饥饿；并发流式生图/写代码期间执行 Wi-Fi 扫描零断流；弱信号启用 4G 不再在 30 秒被误回滚。

#### `WP-P1-3`：串口多帧滑动窗口协议、大请求体流式扩容与分片账本
- **对应审查项**：第 5.1 节「串口停等吞吐 / 2 MiB 请求体 / 2 万条全量重写账本 / 无索引本地会话」
- **涉及模块**：[frame.go](../internal/link/frame.go)、[link.c](../firmware/main/link.c)、[windows.go](../internal/serialport/windows.go)、[gateway.go](../internal/gateway/gateway.go)、[usage/](../internal/usage/)、[local.go](../internal/sessions/local.go)
- **改造内容**：
  1. **多帧滑动窗口 + Overlapped 事件复用**：在 `HELLO`/`HELLO_ACK` 阶段向后兼容协商窗口大小（默认 `Window = 8`，单帧负载拓展至 `2048 B`），彻底摆脱窗口 `=1` 的停等 RTT 惩罚；Windows 串口读写器持久复用预分配 Overlapped Event 句柄，消除逐帧 `CreateEventW`/`CloseHandle` 内核开销。
  2. **可配置大上下文网关**：将硬编码 `2 MiB` 请求体上界升级为可配置 `max_request_body_mb`（默认 `16 MiB`，上限 `32 MiB`），采用流式轻量解析/局部替换避免多份全量 JSON 内存拷贝。
  3. **纯 Go 分片追加账本与会话索引缓存**：将 `usage.json` 的 2 万条全量数组重写升级为 **按天分片追加写入（`.jsonl`）+ 月度聚合摘要索引**（保持 100% 纯 Go 零 CGo），消除 5 秒全量写盘尖峰与 15 天淘汰失真；为 [local.go](../internal/sessions/local.go) 建立 `path + mtime + size` 增量元数据缓存。
- **验收标准**：使用 [cmd/link-bench](../cmd/link-bench/README.md) 实测原生 USB 吞吐提升至 `≥ 800 KiB/s` 且大上下文上传耗时成倍下降；账本稳定承载 **10 万+ 条** 记录秒级检索；16 MiB 多图/长代码上下文请求正常转发。

---

### 第三阶段（Phase P2）：跨平台信创适配、签名信任链与协议/生态扩展

> **阶段目标**：跨越操作系统与单机单板物理限制，对齐主流 AI 工具新特性并满足信创终端与企业签名部署需求。

#### `WP-P2-1`：Linux（统信 UOS / 银河麒麟）与 macOS 适配及签名发布流水线
- **对应审查项**：`REL-02`（未签名固件与可执行文件）及第 5.2.1 节跨平台空白
- **涉及模块**：[internal/serialport/](../internal/serialport/)、[internal/credentials/](../internal/credentials/)、[internal/tray/](../internal/tray/)、[.github/workflows/release.yml](../.github/workflows/release.yml)
- **改造内容**：
  1. 实现 Linux（`termios` + `/sys/class/tty` VID/PID 枚举 + Secret Service / XDG 加密凭据文件仓 + 桌面托盘/无头模式）与 macOS（`termios` + IOKit 串口识别 + macOS Keychain），优先适配统信 UOS / 银河麒麟 x86_64 与 ARM64。
  2. 实现固件 OTA 非对称签名校验（Ed25519 / Secure Boot 兼容密钥验签）与 CI/内网 Authenticode 代码签名流水线，并提供企业内网自签名根证书与 EDR 加白脚本。
- **验收标准**：Linux（Ubuntu / UOS / Kylin）与 macOS 可独立完成扫码/串口探测、配对、联网与代理；签名后 Windows 产物不再触发未署名高危拦截。

#### `WP-P2-2`：无损推理桥接与 Embeddings / Rerank / Gemini 原生接口
- **对应审查项**：第 5.2.2 节「协议生态滞后与有损转译」
- **涉及模块**：[bridge_anthropic.go](../internal/gateway/bridge_anthropic.go)、[gateway.go](../internal/gateway/gateway.go)、[routing.go](../internal/gateway/routing.go)
- **改造内容**：
  1. 升级 `Anthropic ⇄ OpenAI` 桥接器：完整透传 `thinking` 开关、预算及多轮对话历史中的 `thinking` / `signature` 签名块，支持 `document`（PDF）与 `tool_result` 内嵌图片，升级基于内容结构与图片密度的 `/messages/count_tokens` 估算模型。
  2. 支持 `OpenAI Responses API ⇄ Chat Completions` 自动双向降级桥接；新增 `/v1/embeddings`（本地代码库索引与 RAG）、`/v1/rerank` 以及 Gemini 原生接口（`/gemini/v1beta/*`）支持。
- **验收标准**：Claude Code / DeepSeek Harness 调用推理解题模型进行多轮工具调用时思考块不断链；本地 RAG 工具可稳定调用嵌入与重排端点。

#### `WP-P2-3`：声明式客户端适配器引擎与多开发板/团队共享扩展
- **对应审查项**：第 5.2.3 节「硬编码客户端与单板单机拓扑」
- **涉及模块**：[internal/clientconfig/](../internal/clientconfig/)、[internal/device/](../internal/device/)
- **改造内容**：
  1. 将 [adapters.go](../internal/clientconfig/adapters.go) 从硬编码 `codex` / `claude` / `opencode` 三家重构为**声明式配置投影模板引擎**，原生增加 **DeepSeek Harness (`@deepseek-ai/dsh`)**、**Cursor**、**Cline**、**Roo Code**、**Continue** 的安全备份、切换与一键还原。
  2. 探索可选的 **多块 ESP32-S3 并行通道聚合**（多 USB 口叠加提供 `8 × N` 物理通道）以及显式启用、带令牌审计的受控内网小团队共享模式（默认关闭，严格保留默认本机回环隔离属性）。
- **验收标准**：新增一款外部客户端集成仅需声明式模板与单测即可上线；多开发板并发下连接均衡调度正常且可独立拔插容错。

---

## 4. 配套产品文档扩展轨道（Docs Track）

与代码工作包同步推进，建立覆盖普通办公用户、研发工程师与政企运维审计团队的完整文档矩阵：

| 计划文档 / 修订目标 | 交付节点 | 核心读者与覆盖内容 |
| :--- | :--- | :--- |
| [PRD_AND_ROADMAP.md](PRD_AND_ROADMAP.md) | **已落地** | 本文档，确定三阶段工作包、架构红线、技术选型与验收门禁 |
| `` `docs/TROUBLESHOOTING.md` `` | 随 Phase P0 同步 | 图解双 Type-C 接口区分（USB vs UART）、纯充电线 vs 数据线判别、串口被串口助手占用排查、常见 HTTP `401`/`403`/`429`/`502`/`503` 人话解决步骤 |
| `` `docs/ENTERPRISE_DEPLOYMENT_AND_AUDIT.md` `` | 随 Phase P0–P1 | 面向安全保密部门的物理隔离自证检查清单（`ipconfig`/`route print`/抓包核验）；面向 IT 管理员的企业锁板批量烧录 SOP、内网软件加签及杀软加白指南 |
| [GETTING_STARTED.md](GETTING_STARTED.md) & [RELEASE.md](RELEASE.md) | 随 `WP-P0-2` 修订 | 将命令行 `esptool` 刷机降至附录，主流程升级为图形化空板一键刷机向导与智能芯片端口识别说明 |
| [PROVIDERS_AND_CLIENTS.md](PROVIDERS_AND_CLIENTS.md) | 随 `WP-P0-1`/`P0-3`/`P2-3` 修订 | 补充新建自定义上游一键探测引导、多会话办公 AI 对话用法、新增 IDE/Harness 客户端模板教程 |
| [CLI_AND_API.md](CLI_AND_API.md) & [OBSERVABILITY.md](OBSERVABILITY.md) | 随 `WP-P1-1`/`P1-3`/`P2-2` 修订 | 补充新端点（`flash-blank`、Embeddings/Rerank/Gemini）、双轴硬件遥测口径及分片账本存储说明 |

---

## 5. 执行依赖关系与里程碑质量门禁

### 5.1 关键依赖与推荐推进顺序

```mermaid
flowchart LR
    P01["WP-P0-1: 解除探测死锁与错误汉化"] --> P11["WP-P1-1: 清理 UI 债务与 V2 运维补齐"]
    P02["WP-P0-2: 智能串口识别与纯 Go 一键刷机"] --> P11
    P03["WP-P0-3: AI 对话排版与多会话持久化"] --> P11
    P04["WP-P0-4: 4 槽位物理按键 TOFU 与多用户隔离"] --> P12["WP-P1-2: LRU 连接池与 RPC/固件防阻塞"]
    P11 --> P21["WP-P2-1: 统信/麒麟/macOS 与签名体系"]
    P12 --> P13["WP-P1-3: 串口滑动窗口与分片账本扩容"]
    P13 --> P22["WP-P2-2: Thinking/PDF 桥接与 Embeddings"]
    P13 --> P23["WP-P2-3: 声明式客户端与多板聚合"]
```

- **当前推荐执行节奏**：优先并串结合推进 **Phase P0**——可先快速完成逻辑独立的 `WP-P0-1` 与 `WP-P0-3`（纯 Go + 前端快速见效），随后攻关涉及跨端协议与物理按键的 `WP-P0-2` 与 `WP-P0-4`，并在 ESP32-S3（`COM4`）真机实测验收通过后推进 Phase P1。

### 5.2 每阶段强制验收门禁（Definition of Done）

任一工作包标记完成前，必须按实际改动面执行并通过下列全部门禁检查：

1. **前端门禁**：`.\scripts\build-ui.ps1 -SkipInstall`（TypeScript 类型检查、Vite 纯离线打包嵌入 [internal/ui/assets/index.html](../internal/ui/assets/index.html)、Vitest 全量单测与跨端契约测试通过）。
2. **主机 Go 门禁**：`go vet ./...` 与 `go test -count=1 ./...` 全部通过（如修改到串口/安全/网关并发，需附带竞态与边界测试）。
3. **固件与真机门禁**（涉及 `firmware/` 或 `internal/link/` 时必选）：ESP-IDF v6.0.1 同时编译 `UART`（`firmware/build`）与 `Native USB`（`firmware/build-usb`）双固件；运行 `firmware/tests/*.py`；在 `COM4` ESP32-S3 开发板实机验证配对、联网、OTA/烧录及并发流式帧完整性（`invalid_frames == 0`）。
4. **合规与打包门禁**：`python -m unittest discover -s scripts -p "*test*.py"` 与 `python -B scripts/check-source.py` 返回 `"passed": true`（0 断链、0 本地绝对路径、0 敏感信息残留）。
