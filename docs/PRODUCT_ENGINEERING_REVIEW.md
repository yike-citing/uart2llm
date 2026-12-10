# UART2LLM 产品级工程审查报告与后续开发/文档扩展基线

> **文档用途**：本报告从**商业化产品级工程**视角对 `UART2LLM` 全栈代码（前端控制台、Go 桌面服务与网关、ESP32-S3 固件、Native/打包及 CI 发布链路）进行系统性审查，面向**后续开发代理（Coding Agent）与产品文档代理（Docs Agent）**，明确架构合规红线、现存 P0/P1/P2 级工程缺陷、容量扩展瓶颈、分阶段开发工作包以及产品文档体系扩展蓝图。
>
> **审查基线**：基于仓库当前主线代码静态与结构化审计整理。

---

## 1. 项目定位、核心合规不变量与八维综合评估

### 1.1 产品定位总结

`UART2LLM` 面向**政企/军工/金融/研发隔离内网**场景——工作电脑受终端安全管控，**严禁直接连接外网、禁用随身 Wi-Fi/USB 网卡（RNDIS/CDC-ECM/TUN）、禁止修改主机路由表与系统全局代理**，但允许接入普通 USB `COM` 串口外设。系统通过一根 USB 数据线连接几十元级 **ESP32-S3 开发板**（由小板连接手机热点、外部 Wi-Fi 或 4G 模组），在不破坏主机网络隔离边界的前提下，为非技术办公人员提供开箱即用的网页「AI 对话」，同时为开发人员提供 **Claude Code / Codex / OpenCode** 等主流 AI 编程工具的一键接管与统一计费账本。

### 1.2 后续开发严禁破坏的架构红线（Non-Negotiable Invariants）

任何后续功能开发、性能优化或界面重构，都必须严格遵守以下四条核心不变量：

1. **零虚拟网卡、零路由修改、零系统代理侵入**
   - 主机端严禁通过 RNDIS、CDC-ECM、NCM 或 TUN/TAP 建立操作系统级网卡或修改系统路由表与全局 `HTTP_PROXY`/`HTTPS_PROXY` 环境变量；ESP32-S3 分配的外部无线/蜂窝 IP 与主机完全隔离。
2. **本机端到端 TLS 终结与密钥隔离**
   - 上游 API Key 仅存储于主机受信任的系统凭据库（如 Windows Credential Manager），TLS 1.2/1.3 握手与系统根证书校验必须在主机 Go 进程内完成（经 `DialContext` 借道串口字节流）；ESP32-S3 仅转发密文 TCP 字节流并强制校验 32 目标 `host:port` 白名单，硬件丢失不得泄露明文或 API Key。
3. **100% 离线前端自包含**
   - Web 控制台（见 [package.json](../web/package.json#L1)、[style.css](../web/src/style.css#L66-L85)）必须纯离线自包含，严禁引入任何依赖外网 CDN 的字体、图标、脚本或统计探针。
4. **最小依赖与源码合规扫描**
   - 保持极简第三方依赖边界（参考 [go.mod](../go.mod#L1-L6) 仅保留必要依赖），所有新增源码与文档必须通过 `python scripts/check-source.py` 与 `python scripts/test_source_manifest.py`（禁止包含本地绝对用户路径、疑似密钥字符串或失效相对链接）。

### 1.3 八维产品级综合评估

| 审查维度 | 现状评级 | 核心工程亮点 | 距离「成熟产品级」的核心短板 |
| :--- | :---: | :--- | :--- |
| **1. 用户友好度** | ★★★☆☆ | 托盘常驻、首页三步引导卡、客户端一键切换自动备份 | 自定义上游存在「探测模型」按钮死锁；内置 AI 对话切页即丢历史记录 |
| **2. 上手难度** | ★★★☆☆ | 刷完固件后免生成配对码、内置 14 个主流供应商预设向导 | **第 0 步空板刷机仍需手敲多段地址命令行**；双 Type-C 插错口缺乏主动诊断 |
| **3. 无技术者友好度** | ★★☆☆☆ | 全中文控制台、内置办公提示词预设、Wi-Fi 防断网 30s 回滚 | 未签名 EXE 触发 SmartScreen 高危拦截；所有 COM 口显示同一英文名；对话无排版渲染 |
| **4. 界面美观度** | ★★★★☆ | 深/浅双主题高对比度硬件遥测风、等宽对齐、离线图标自洽 | 抽屉与表格局部内联样式较多；原生 `window.confirm` 弹窗破坏整体质感 |
| **5. 界面专业度** | ★★★☆☆ | 实时 SSE 状态流、微美元/人民币双币核算、两阶段事务横幅 | 仪表盘单 Y 轴混画 `KiB/s` 与 `%` 且上下行语义反写；V2 遗漏出厂重置与高波特率设置 |
| **6. 技术可靠性** | ★★★☆☆ | 主机端到端 TLS、120s OTA 自检回滚、原子文件落盘 | TOFU 可被未认证新会话静默覆写；RPC 超时连坐切断数据流；固件缺少业务看门狗 |
| **7. 承载业务量** | ★★☆☆☆ | 单人文本流式问答低延迟、同域名 HTTP/2 连接池复用 | 单帧停等协议 + 仅 4 路 TCP 隧道 + 2 MiB 请求体上限 + 2 万条全量重写账本 |
| **8. 可扩展性** | ★★☆☆☆ | Anthropic⇄OpenAI 双向桥接、多供应商模型目录路由 | **强绑定 Windows（macOS/Linux 不可用）**；缺 Embeddings/多模态/长思考签名透传 |

### 1.4 三类核心目标用户画像（Personas）

- **画像 A · 受控内网非技术办公人员**：使用日常办公软件，无命令行与单片机概念，只希望「插上线、连热点、在网页里写周报/润色公文/翻译文件」，对专业术语（波特率、SRP、上游/下游、NVS）零感知。
- **画像 B · 隔离网软件研发工程师**：重度使用 Claude Code、Codex CLI、OpenCode 或其他 IDE 插件，单次提问携带数万 Token 代码上下文，关注吞吐延迟、Tool Use / Thinking 完整性、长会话稳定性与模型快速切换。
- **画像 C · 政企安全保密与 IT 运维管理员**：关注无网卡物理隔离证明、终端 EDR/SmartScreen 零告警、企业锁板防私接、批量设备预置烧录 SOP，以及国产信创桌面（统信 UOS / 银河麒麟）兼容性。

---

## 2. 体验层深度审查（用户友好度 · 上手难度 · 无技术者友好度）

### UX-01（P0）：第 0 步「空板首次刷机」体验断崖
- **现状证据**：[RELEASE.md](RELEASE.md#L27-L34) 要求首次拿到开发板的用户手动打开 PowerShell、在设备管理器查找 `COM` 端口号、辨别双 Type-C 接口（[GETTING_STARTED.md](GETTING_STARTED.md#L15-L17)），并手工输入带 `0x0`、`0x8000`、`0xf000`、`0x20000` 四段十六进制闪存偏移量的 `esptool.exe` 命令。
- **影响**：主程序 `uart2llm` 与 Web 控制台仅提供「已刷机在线设备的 OTA 升级」，完全缺失面向空白开发板的图形化一键初始化/烧录向导，无技术背景用户在第 0 步即被直接劝退。

### UX-02（P0）：首次添加「自定义上游」触发探测模型按钮死锁
- **根因链路**：
  1. 用户按 [GETTING_STARTED.md](GETTING_STARTED.md#L43-L44) 指引在「模型与接口」点击「自定义上游」，填写 HTTPS 地址和 API Key 保存（[v2-providers.tsx](../web/src/v2-providers.tsx#L260-L278)），此时新建供应商尚未发布任何模型（`mappings` 为空数组 `[]`）。
  2. [model.ts](../web/src/model.ts#L194-L203) 中的 `configuredProtocols()` 仅在供应商处于启用状态 **且至少存在一条已启用的 `mappings`** 时才认为协议就绪。
  3. [main.tsx](../web/src/main.tsx#L368-L370) 据此计算 `u.statusGood = false`。
  4. 供应商卡片上的 **「探测模型」** 按钮绑定了 `disabled={saving || u.blocked || !u.statusGood}`（[v2-providers.tsx](../web/src/v2-providers.tsx#L479-L480)），且 `title` 提示误导用户「请先连接设备并启用上行网络」。
- **影响**：形成「没有模型映射就不能点探测模型，不点探测模型就没有模型映射」的交互死锁，新用户只能被迫自己摸索「手动加模型」。

### UX-03（P0）：内置「AI 对话」未达到日常办公交付标准
- **现状证据**：
  1. **纯文本渲染，无 Markdown/表格/代码排版**：[v2-chat.tsx](../web/src/v2-chat.tsx#L298) 直接使用 `<div className="u2-chat-text">{m.content}</div>` 渲染助手输出。用户进行公文排版、对比表格、技术问答时满屏充斥原始 `###`、`**`、`|---|` 与裸代码块。
  2. **切页即清空，未接入会话持久化**：聊天记录仅存放在局部 `useState`（[v2-chat.tsx](../web/src/v2-chat.tsx#L35)），而 [main.tsx](../web/src/main.tsx#L649) 按路由条件卸载 `<V2Chat />`。用户只要切去「用量与账单」看一眼花费再切回，整场对话（含流式输出）瞬间清零，也无法调取历史对话列表（后端 [local.go](../internal/sessions/local.go) 尚未与 `V2Chat` 打通读写）。
  3. **中文输入法（IME）选词回车误发送**：输入框 `onKeyDown`（[v2-chat.tsx](../web/src/v2-chat.tsx#L320-L325)）未判断 `!e.nativeEvent.isComposing`，在中文输入法组合状态下按 `Enter` 上屏英文或确认选词会直接发送残缺内容。
  4. **裸用 `fetch` 绕过会话续期与无上下文裁剪**：[v2-chat.tsx](../web/src/v2-chat.tsx#L92) 直接调用原生 `fetch('/admin/v1/playground/chat')`，未复用 [api.ts](../web/src/api.ts) 的 401 自动重建会话机制，后台挂机满 8 小时后直接报 401；同时缺少文件/图片上传与长上下文自动滑动裁剪（超限即被后端拒收）。

### UX-04（P1）：Windows 串口盲选与硬件插错无主动诊断
- **现状证据**：[windows.go](../internal/serialport/windows.go#L176-L203) 仅调用 `QueryDosDeviceW` 枚举 `COMx`，对所有串口统一硬编码描述为 `"Windows serial port"`，未读取 USB 设备友好名称或 VID/PID（例如 Espressif USB JTAG/Serial `0x303A`、CH343、CP2102）。
- **影响**：台式机主板串口、蓝牙串口与 ESP32-S3 串口混杂在一起时，用户只能逐个盲试；若刷了原生 USB 固件却插在 `UART` 口（或反之），软件仅报通用超时，缺乏定向的「请检查是否插在板载 USB/UART 口或更换非纯充电数据线」诊断引导。

### UX-05（P1）：未签名安装包触发安全拦截与打包脚本脱节
- **现状证据**：
  - [build-agent.ps1](../scripts/build-agent.ps1#L14) 产出的无 Authenticode 数字签名 `-H=windowsgui` 单文件，以及使用 PyInstaller 打包（[offline-tools-requirements.txt](../packaging/offline-tools-requirements.txt#L18)）运行时向临时目录释放二进制的独立烧录工具，在政企受控终端极易触发 Windows SmartScreen 全屏拦截或 EDR 启发式误报。
  - [windows.nsi](../packaging/windows.nsi#L47-L73) 与 [package.ps1](../scripts/package.ps1#L14-L25) 仍引用历史桌面程序文件名 `uart2llm-gui.exe` 与窗口标题，与现行 CI 产物 `uart2llm-agent-windows-x64.exe`（[release.yml](../.github/workflows/release.yml#L179)）脱节。

### UX-06（P1）：后端英文报错直接透出与术语泄露
- **现状证据**：[server.go](../internal/admin/server.go#L1360-L1700) 与 [gateway.go](../internal/gateway/gateway.go#L121-L360) 返回数十种英文错误文本，前端 [model.ts](../web/src/model.ts#L275) 的 `explainError()` 仅翻译了 3 条固定英文子串，其余错误（如 `configuration revision conflict`、`device RPC`、`unsupported_endpoint`）直接以英文原样弹窗，且界面文案仍残留 `SRP-3072`、`CAS`、`NVS`、`Endpoint` 等底层工程术语。

---

## 3. 视觉与交互工程审查（界面美观度 · 界面专业度）

### 3.1 应延续的视觉规范
- **色彩与字体系统**：[style.css](../web/src/style.css#L1-L86) 的深/浅双主题 CSS 变量、语义状态色（`ok`/`warn`/`bad`/`accent`）、`tabular-nums` 等宽数字防抖动、以及全套内联 SVG 矢量图标（[v2-primitives.tsx](../web/src/v2-primitives.tsx#L33-L81)）设计克制且离线可用。

### 3.2 界面专业度与代码债务问题

- **UI-01（P1）：实时硬件遥测图表量纲混用、上下行反写与 SVG ID 冲突**
  - [v2-dashboard.tsx](../web/src/v2-dashboard.tsx#L221-L225) 将 `串口下行 KiB/s`、`串口上行 KiB/s` 与 `CPU 负载 %` 同时传入单 Y 轴组件 `AreaChart`（[v2-primitives.tsx](../web/src/v2-primitives.tsx#L229-L243)），当吞吐达到 `200+ KiB/s` 时，`0–100%` 的 CPU 曲线被压扁贴底且纵轴单位失真。
  - 同处代码中，`rx`（串口下行）绑定了 `p.up`，`tx`（串口上行）绑定了 `p.down`；而 [model.ts](../web/src/model.ts#L109-L116) 中 `up` 取自设备端 `rx_bytes`（主机上行写入），导致主机视角上下行语义颠倒。
  - `AreaChart` 线性渐变 `<linearGradient id="u2-grad-${s.id}">`（[v2-primitives.tsx](../web/src/v2-primitives.tsx#L302)）未使用 `useId()` 做实例隔离，同页渲染多个图表时会发生渐变 ID 冲突。

- **UI-02（P1）：三代 UI 并存债务与 V2 核心运维能力退化**
  - 当前仓库并存三套前端代码：已弃用的旧版 Web 页面（[pages.tsx](../web/src/pages.tsx)、[dashboard.tsx](../web/src/dashboard.tsx)、[providers.tsx](../web/src/providers.tsx)、[clients.tsx](../web/src/clients.tsx)、[usage.tsx](../web/src/usage.tsx)）、主力 `v2-*.tsx` 页面，以及功能滞后的 C++ wxWidgets 桌面窗口（[main.cpp](../native/src/main.cpp#L1-L84)）。
  - 新版 V2 在迁移过程中丢失了旧版已实现的专业控制能力：
    - [v2-hardware.tsx](../web/src/v2-hardware.tsx#L663-L788) 缺失 **恢复出厂默认设置（`factory_reset`）、CoreDump 崩溃记录导出与清理、设备端 UART 高波特率切换（`uart.baud` 最高 3 Mbps）、OTA 上传前端体积上限前置校验**；
    - [v2-hardware.tsx](../web/src/v2-hardware.tsx#L785-L786) 将网络诊断与 FreeRTOS 任务栈状态直接 `JSON.stringify` 裸打在 `<pre>` 代码块中，缺乏结构化表格展示；
    - [v2-providers.tsx](../web/src/v2-providers.tsx) 缺失 **自定义 HTTP 请求头（`headers`）编辑、供应商优先级调整、定价规则中的缓存读写单价表单项**。

- **UI-03（P2）：交互状态一致性与无障碍细节**
  - `Drawer`（[v2-primitives.tsx](../web/src/v2-primitives.tsx#L156-L207)）缺少 Focus Trap（焦点锁定）与打开时背景滚动锁定；
  - 全局单一 `busyRef` 互斥锁（[main.tsx](../web/src/main.tsx#L183-L204)）会导致任意后台操作期间全站操作按钮联动阻塞；
  - 供应商开关与映射表内联编辑后，保存按钮位于卡片顶部（[v2-providers.tsx](../web/src/v2-providers.tsx#L414-L428)），列表较长时极易漏保存，且供应商卡片未直观展示「API Key 已配置/未配置」徽章。

---

## 4. 底层架构、技术可靠性与安全合规审查

### REL-01（P0）：TOFU 自动认领机制可被未认证会话静默覆写，且主机侧会误覆盖企业凭据
- **固件侧逻辑漏洞**：[management.c](../firmware/main/management.c#L1404-L1413) 中 `sec-claim` 的拦截条件为 `if (u2_authenticated || (provisioned && !auto_claimed))`。由于零配置首次认领会写入 `auto = 1`（`auto_claimed = true`），任何另一台主机插上该开发板并发送 `HELLO` 开启新会话（固件随即将 `u2_authenticated` 置为 `false`）后，**无需任何物理按键确认即可重新发起 `sec-claim` 静默覆盖原有 SRP-3072 盐值与验证器**。这既会导致用户在两台电脑间切换使用时原有电脑凭据失效，也使物理接触设备者可绕过认证静默接管板卡。
- **主机侧误覆写与半连接死锁**：[manager.go](../internal/device/manager.go#L163-L182) 的 `AutoPair` 在既有凭据握手失败后自动调用 `autoClaim`，成功时直接覆写系统凭据库中的 `device-username` 和 `device-password`（第 125–127 行）——若开发机曾绑定过企业锁板凭据，临时插上一块空白开发板会导致本地保存的企业凭据被覆盖丢失。若 `autoClaim` 中途失败，串口保持 `connected: true, paired: false` 状态，导致后台恢复循环因检测到 `connected == true` 而不再触发自动重连配对，设备陷入不可自愈的半配对死锁态。

### REL-02（P0）：Windows 多用户/共享主机环境下的本机免密管理端越权与未签名 OTA
- **管理会话免密签发**：[server.go](../internal/admin/server.go#L964-L980) 中 `POST /admin/v1/session` 不校验请求体中的 `Token`，直接下发有效管理员 Cookie；而 `Origin` 校验仅防御浏览器跨站攻击。在 Windows Server 远程桌面多用户主机或存在不可信本地进程的终端上，同机任意其他用户只需构造带 `Origin: http://localhost:8766` 的本地 HTTP 请求即可获取管理员权限，进而通过 `GET /admin/v1/api-token`（[server.go](../internal/admin/server.go#L1522-L1525)）窃取本地网关凭据、拉取他人对话日志、开启明文抓包或刷入任意固件。
- **OTA 仅校验完整性而非来源真实性**：[management.c](../firmware/main/management.c#L1206-L1258) 对上传固件执行 SHA-256 哈希核验与 ESP-IDF 镜像头校验，但未启用非对称签名验证（如 Secure Boot / Ed25519/ECDSA 固件签名）。

### REL-03（P1）：控制面超时连坐中断数据面、固件阻塞锁与配置窗口冲突
- **RPC 超时连坐关闭全链路**：[link.go](../internal/link/link.go#L519-L521) 中 `Link.RPC` 一旦遇到 `ctx.Done()`（超时或调用方取消）会直接调用 `l.Close()` 销毁整条串口多路复用会话，瞬间切断所有并行流式推理连接。
- **固件全局锁同步阻塞**：[network.c](../firmware/main/network.c#L884-L910) 中 `u2_wifi_scan` 在持有全局递归锁 `lock`（[management.c](../firmware/main/management.c#L1291-L1293)）期间同步阻塞扫描周边 Wi-Fi 数秒，冻结所有遥测与管理 RPC，极易诱发主机 `state.get` 4 秒超时并触发 `l.Close()` 断连。此外 TCP 拨号同步调用 `getaddrinfo` 无独立超时，且固件未将 `management`、`uart-rx`、`uplink-manager` 等业务任务注册到 ESP-IDF 硬件 Task Watchdog，死锁时无法触发看门狗复位。
- **4G 入网时间窗与 30 秒回滚冲突**：两阶段配置确认超时硬编码为 30 秒（[management.c](../firmware/main/management.c#L1477-L1479)），而 4G 蜂窝冷启动附着与拨号注册周期最长可达 60 秒，导致弱信号下启用 4G 极易在连网成功前被系统强制回滚并关闭蜂窝模块。
- **其他可靠性与安全细节**：
  - `inspector` 抓包缓冲仅在后续读写时惰性清理过期记录，系统空闲期间已过期的敏感请求/响应抓包仍会滞留内存；
  - `pool_enabled = false` 时网关未剥离下游带入的 `Accept-Encoding` 请求头，可能导致上游返回 `gzip`/`br` 压缩体从而跳过流式 Token 用量解析；
  - [manager.go](../internal/device/manager.go#L214) 已实现批量白名单同步 `SyncTargets`，但网关生产链路未调用，仍依赖按请求逐个注册。

---

## 5. 承载业务量与可扩展性深度评估

### 5.1 承载业务量与性能上限分析（Capacity & Throughput）

| 瓶颈环节 | 代码依据 | 实测/理论上限与业务影响 |
| :--- | :--- | :--- |
| **串口停等帧协议** | [frame.go](../internal/link/frame.go#L10-L11)、[link.c](../firmware/main/link.c#L358-L374) | 每通道仅支持窗口=1 的停等确认（`DataPayload = 1024B`）。115200 UART 下有效吞吐仅 **7–9 KiB/s**（发送 80 KB 代码上下文需 9–11 秒）；原生 USB 下因每帧等待 ACK 往返及 [windows.go](../internal/serialport/windows.go#L116-L120) 每次读写反复 `CreateEventW`/`CloseHandle`，上限约 **150–400 KiB/s**。 |
| **4 路物理 TCP 通道与池饥饿** | [link.go](../internal/link/link.go#L539-L549)、[network.c](../firmware/main/network.c#L37)、[pool.go](../internal/gateway/pool.go#L106-L137) | 固件仅提供 Channel 1..4 四个并发 TCP 槽位。开启连接池后若先后访问 4 家不同域名供应商，4 条空闲长连接会占满全部物理通道；第 5 家供应商拨号时连接池不会淘汰异域空闲连接，直接排队超时报 `503`。 |
| **2 MiB 请求体上限与内存拷贝** | [gateway.go](../internal/gateway/gateway.go#L31)、[bridge_anthropic.go](../internal/gateway/bridge_anthropic.go#L78) | 路由映射与桥接路径硬限制请求体不超过 **2 MiB**（`2097152` 字节），且单次请求内存在多次 JSON 反序列化与路由配置深拷贝，无法承载高清多图/PDF 文档输入或超大型仓库级 Agent 上下文。 |
| **2 万条全量重写账本** | [types.go](../internal/usage/types.go#L11-L15)、[store.go](../internal/usage/store.go#L74-L115) | 账本采用内存数组 + 每 5 秒整文件重写 JSON 快照，硬上限 **20,000 条**（`32 MiB`）。高频 AI 编程用户（1,000–2,000 次/日）约 10–15 天即触发旧记录淘汰，造成 30 天统计账单失真；并发查询时存在全局锁线性遍历开销。 |
| **无索引全量扫描本地会话** | [local.go](../internal/sessions/local.go) | 列出会话列表时每次遍历磁盘并逐行解码 JSONL 提取元数据，长历史对话积累后产生明显磁盘 I/O 延迟。 |

**容量定位结论**：当前架构适合**单人单桌面、以文本问答及中小型上下文编程辅助为主（推荐原生 USB 固件、日均 ≤ 1,500 次请求）**；尚不具备支撑重度多模态、超大上下文 Agent 高并发或多人共享网关的能力。

### 5.2 可扩展性评估（Extensibility）

1. **跨操作系统能力空白**
   - [serialport/unsupported.go](../internal/serialport/unsupported.go#L1-L10)、[credentials/unsupported.go](../internal/credentials/unsupported.go)、[tray_other.go](../internal/tray/tray_other.go) 在非 Windows 平台均为空桩或直接报错。对于政企普遍部署的**国产信创 Linux（统信 UOS、银河麒麟）**以及开发者常用的 **macOS**，当前完全不可用。
2. **协议生态与模型新特性滞后**
   - [bridge_anthropic.go](../internal/gateway/bridge_anthropic.go#L197-L350) 存在有损转译：丢弃请求侧 `thinking` 参数以及多轮对话历史中的 `thinking` / `signature` 块，忽略 `document`（PDF）块和 `tool_result` 内嵌图片；`/messages/count_tokens`（第 87–97 行）仅按字节数除以 4 粗估（含 Base64 图片时误差极大）。
   - `Responses API` 仅支持原生透传，不支持自动降级桥接至普通 `/chat/completions` 上游；完全缺失 **Gemini 原生接口、`/v1/embeddings`（IDE 本地代码索引/RAG 必备）、`/v1/rerank`**。
3. **客户端适配器与部署拓扑硬编码**
   - `codex` / `claude` / `opencode` 三家配置写入逻辑在后端与前端多处硬编码，缺乏声明式模板配置，难以快速扩展接入 Cursor、Cline、Roo Code、Continue 等主流客户端；单实例锁与回环强绑定也限制了多开发板带宽聚合或受控团队局域网共享能力。

---

## 6. 面向开发代理的分阶段实施路线图与文档扩展蓝图

### 6.1 分阶段开发工作包（Work Packages）

#### Phase P0：体验破局与致命缺陷修复（必选优先）

| 工作包 | 目标模块 | 核心改造内容 | 验收标准（Acceptance Criteria） |
| :--- | :--- | :--- | :--- |
| **WP-P0-1**<br>解除配置死锁与报错汉化 | [v2-providers.tsx](../web/src/v2-providers.tsx)<br>[model.ts](../web/src/model.ts) | 1. 将供应商「探测模型」按钮禁用条件改为仅校验设备在线且外部上行连通，解除自定义上游首次添加后的按钮死锁；<br>2. 在 `explainError()` 中建立完整的后端错误码→友好中文排障提示映射表。 | 新建自定义上游且 `mappings` 为空时可直接点击「探测模型」拉取并发布模型；所有已知后端 4xx/5xx 报错均展示中文建议。 |
| **WP-P0-2**<br>空板图形化刷机与串口识别 | [windows.go](../internal/serialport/windows.go)<br>[v2-hardware.tsx](../web/src/v2-hardware.tsx)<br>[scripts/](../scripts/) | 1. 通过 Windows SetupAPI/注册表提取 COM 口友好描述及 USB VID/PID（高亮标注 ESP32-S3 设备与桥接芯片）；<br>2. 在桌面端/离线包提供自动探测端口、免手敲十六进制地址的「全新空板一键刷机向导」，并针对 USB/UART 插错口给出定向检测提示。 | 插入全新未刷机 ESP32-S3 时，用户可通过图形向导选定固件类型后一键完成首次烧录；串口下拉列表清晰显示芯片型号而非泛用名称。 |
| **WP-P0-3**<br>升级内置「AI 对话」至办公可用 | [v2-chat.tsx](../web/src/v2-chat.tsx)<br>[api.ts](../web/src/api.ts)<br>[local.go](../internal/sessions/local.go) | 1. 集成纯离线轻量 Markdown/表格/代码块高亮渲染与单段代码复制；<br>2. 修复 IME 输入法组合态 `isComposing` 回车误发送；<br>3. 复用 `api.ts` 401 自动续期请求封装；<br>4. 将 `V2Chat` 会话持久化到后端或前端状态提升，支持左侧多历史会话切换且切换菜单页不丢记录。 | 切换导航页后再返回「AI 对话」内容完整保留；支持 Markdown 表格与代码高亮；搜狗/微软拼音按 Enter 选词不误发；挂机超 8 小时对话自动续期成功。 |
| **WP-P0-4**<br>TOFU 安全边界与多用户隔离 | [management.c](../firmware/main/management.c)<br>[manager.go](../internal/device/manager.go)<br>[server.go](../internal/admin/server.go) | 1. 已 `auto_claimed` 的板卡在未通过认证前拒绝新 `sec-claim`（需长按板载 `BOOT` 键物理授权或显式出厂重置才允许换绑），阻止无授权覆写；<br>2. `AutoPair` 握手失败时不覆写既有的企业锁板凭据；修复 `autoClaim` 失败后 `connected && !paired` 无法自动重试的死锁；<br>3. 为本机管理会话增加用户级随机启动令牌或文件 ACL 校验，防止同机多用户越权访问。 | A 电脑自动认领后插入 B 电脑不会静默覆盖凭据；企业锁板凭据不会被空白板意外洗掉；同机低权限账户无法免密读取 `GET /admin/v1/api-token`。 |

#### Phase P1：架构加固、UI 债务清理与吞吐扩容

| 工作包 | 目标模块 | 核心改造内容 | 验收标准（Acceptance Criteria） |
| :--- | :--- | :--- | :--- |
| **WP-P1-1**<br>清理 UI 债务与补齐专业运维项 | [web/src/](../web/src/)<br>[native/](../native/)<br>[windows.nsi](../packaging/windows.nsi)<br>[package.ps1](../scripts/package.ps1) | 1. 清理未使用的旧版 v1 组件与过时的 `native/` wxWidgets 代码，修复 `windows.nsi` 与 `package.ps1` 指向 `uart2llm-agent-windows-x64.exe`；<br>2. 修复 `v2-dashboard.tsx` 遥测图表双 Y 轴/独立图表展示、修正上下行标签语义、`AreaChart` 使用 `useId()`；<br>3. 在 `V2Hardware`/`V2Providers` 补回 `factory_reset`、CoreDump 导出、设备端 2 Mbps 波特率切换、供应商自定义请求头及表格化诊断视图。 | 前端 `npm run build && npm test` 全绿；NSIS 安装包快捷方式与卸载流程正常；V2 页面完整覆盖旧版所有设备与供应商控制项。 |
| **WP-P1-2**<br>连接池淘汰、RPC 隔离与固件防阻塞 | [pool.go](../internal/gateway/pool.go)<br>[link.go](../internal/link/link.go)<br>[network.c](../firmware/main/network.c)<br>[management.c](../firmware/main/management.c) | 1. `upstreamPool` 占满 4 路通道且新域名拨号时，按 LRU 主动关闭最久空闲的异域连接；<br>2. `Link.RPC` 超时按请求 ID 独立取消，不再直接 `l.Close()` 连坐掐断所有数据流；网关接入 `SyncTargets` 批量白名单同步；<br>3. 固件 `u2_wifi_scan` 改为异步事件触发（不持全局锁阻塞），将核心任务接入 Task Watchdog，启用 4G 时动态延长配置确认窗口至 ≥ 75s，且 `pool_enabled=false` 时强制剥离或透明解压响应体。 | 轮流请求 6 个不同域名供应商不报 503；Wi-Fi 扫描期间并发流式问答零断流；弱网启用 4G 不会在 30 秒被误回滚。 |
| **WP-P1-3**<br>串口滑动窗口与账本扩容 | [frame.go](../internal/link/frame.go)<br>[link.c](../firmware/main/link.c)<br>[windows.go](../internal/serialport/windows.go)<br>[usage/](../internal/usage/) | 1. 将数据通道从单帧停等升级为多帧滑动窗口（如 4–8 帧）并复用 Windows Overlapped Event 句柄；<br>2. 将网关请求体上限提升至可配置（如 16–32 MiB）并减少中间 JSON 重复拷贝；<br>3. 将用量账本从 2 万条全量 JSON 快照升级为按天分片追加日志或 SQLite WAL，并为 `sessions/local.go` 增加元数据索引缓存。 | `link-bench` 实测原生 USB 吞吐明显提升；账本支持 10 万+ 条历史记录无卡顿查询；支持 Claude Code 多图与长上下文请求。 |

#### Phase P2：跨平台信创适配与协议生态扩展

| 工作包 | 目标模块 | 核心改造内容 | 验收标准（Acceptance Criteria） |
| :--- | :--- | :--- | :--- |
| **WP-P2-1**<br>Linux / macOS 适配与代码签名 | [serialport/](../internal/serialport/)<br>[credentials/](../internal/credentials/)<br>[tray/](../internal/tray/)<br>[release.yml](../.github/workflows/release.yml) | 1. 实现 Linux（`termios` + Secret Service/文件加密密钥环，重点验证统信 UOS / 银河麒麟）与 macOS（`IOKit`/`termios` + Keychain）运行能力；<br>2. 为 Windows 发布流程引入 Authenticode 签名机制（或提供企业内网自签名脚本指南）。 | Linux x64/ARM64 与 macOS 二进制可完成串口发现、配对、联网与代理；Windows 签名版不再触发基础拦截。 |
| **WP-P2-2**<br>多协议与前沿特性补全 | [bridge_anthropic.go](../internal/gateway/bridge_anthropic.go)<br>[gateway.go](../internal/gateway/gateway.go)<br>[routing.go](../internal/gateway/routing.go) | 1. 完善 Anthropic 桥接：`thinking` 参数与签名块透传、`document` (PDF) 与 `tool_result` 多模态支持、精确 Token 估算；<br>2. 新增 `/v1/embeddings`、`/v1/rerank`、Gemini 原生协议适配以及 OpenAI Responses ⇄ Chat 双向桥接。 | 支持主流推理模型多轮工具调用不断链；本地 RAG / IDE 向量检索工具可直接调用嵌入与重排接口。 |
| **WP-P2-3**<br>声明式客户端扩展与多板聚合 | [clientconfig/](../internal/clientconfig/)<br>[device/](../internal/device/) | 1. 将硬编码的 3 家客户端重构为声明式配置适配器（支持快捷扩展 Cursor、Cline、Roo Code、Continue 等）；<br>2. 探索多块 ESP32-S3 并发绑定调度或受控内网团队共享模式（需独立开关与权限审计）。 | 新增一款 AI 编程工具接入仅需新增声明式配置模板与单元测试，无需修改多处业务硬编码。 |

---

### 6.2 产品文档体系扩展蓝图（交由文档代理执行）

当前 [docs/README.md](README.md) 已建立了清晰的主次分层目录，但面对**非技术终端用户、企业安全审计团队与二次开发生态**仍有明显留白。建议后续文档代理按以下蓝图扩展：

1. **新增 `docs/PRD_AND_ROADMAP.md`（产品需求规格书与版本路线图）**
   - 沉淀本报告中的用户画像、产品边界红线、P0–P2 需求规格与验收准则，作为后续功能迭代的单一事实来源（Single Source of Truth）。
2. **新增 `docs/ENTERPRISE_DEPLOYMENT_AND_AUDIT.md`（政企安全合规白皮书与批量部署手册）**
   - **面向安全保密/IT 审计部门**：提供可验证的网络零侵入自查清单（如何通过 `ipconfig`/`route print`/Wireshark 验证零新增网卡、零外网路由与全量密文串口帧）；
   - **面向 IT 管理员**：编写企业锁板固件批量烧录 SOP、离线内网软件分发白名单加签指南（消除 EDR/SmartScreen 拦截）以及多设备凭据运维规范。
3. **新增 `docs/TROUBLESHOOTING.md`（零基础图文排障与常见问题速查手册）**
   - 补齐物理层高频踩坑指南：双 Type-C 接口实物辨别图解、「纯充电线 vs 数据线」判断、CH343/CP2102/USB-JTAG 驱动安装、端口占用（如串口助手未关闭）排查，以及常见大模型 HTTP 状态码（401/403/429/502/503）的人话解释与处理步骤。
4. **同步升级现有主线文档（随 P0/P1 代码落地同步修订）**
   - [GETTING_STARTED.md](GETTING_STARTED.md) & [RELEASE.md](RELEASE.md)：将命令行 `esptool` 刷机步骤降级为备选附录，主线改为图形化一键刷机向导与智能端口识别说明；
   - [PROVIDERS_AND_CLIENTS.md](PROVIDERS_AND_CLIENTS.md)：补充自定义上游探测指南、内置办公 AI 对话历史会话用法、新增客户端接入模板说明；
   - [CLI_AND_API.md](CLI_AND_API.md) & [OBSERVABILITY.md](OBSERVABILITY.md)：补充新增协议端点（Embeddings/Rerank/Gemini）、账本存储规格变更及双轴硬件遥测指标口径说明；
   - [docs/README.md](README.md)：在总索引中挂载上述新增文档链接，并确保全仓库执行 `python scripts/check-source.py` 100% 通过。
