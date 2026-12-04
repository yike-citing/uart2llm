# 系统架构与数据流

`UART2LLM` 将整个系统严格拆分为三个彼此解耦的运行平面：**数据转发面（Data Plane）**、**本地管控面（Control Plane）** 和 **硬件串口隧道面（Serial Mux Plane）**。

---

## 1. 三平面设计总览

```mermaid
flowchart TB
    subgraph Host["主机受信任执行区 (Go 进程)"]
        DP["数据转发面 :8765\nGateway · Bridge · HTTP/2 Pool · Usage/Inspector"]
        CP["管理控制面 :8766\nAdmin Server · SSE Telemetry · ClientConfig · Pricing"]
        DM["设备会话管理器 (device.Manager)\nAutoPair · Two-Phase Config · Targets Sync · DialContext"]
        MUX["串口帧多路复用器 (internal/link)\nCRC 帧 · Sliding Window Credit · Cancel Barrier"]
        CRED["操作系统凭据库 (Windows Credential Manager)"]
    end

    subgraph Wire["物理串口隔离边界"]
        SER["Native USB Serial/JTAG 或 UART (RTS/CTS)"]
    end

    subgraph Board["ESP32-S3 硬件网桥 (FreeRTOS)"]
        SEC["Protocomm Security-2 (SRP-3072 + AES-GCM)"]
        WL["32 目标 HTTPS 白名单检查器"]
        NET["LwIP TCP Sockets + Wi-Fi / 4G PPP/RNDIS"]
    end

    DP -->|"DialContext(target)"| DM
    CP -->|"RPC / OTA / Logs"| DM
    CP --> CRED
    DP --> CRED
    DM <--> MUX
    MUX <--> SER
    SER <--> SEC
    SEC --> WL --> NET
```

---

## 2. 一次模型请求的完整生命周期

当客户端（如 Claude Code、Codex 或第三方 SDK）向 `http://localhost:8765` 发起一次请求时，数据链路依次经历以下阶段：

1. **端点识别与本地令牌校验**
   `internal/gateway/routing.go` 严格白名单匹配 OpenAI Chat（`/v1/chat/completions`、`/v1/models`）、OpenAI Responses（`/v1/responses` 等）与 Anthropic Messages（`/anthropic/v1/messages`、`/v1/messages` 等）。校验 `Authorization: Bearer` 或 `x-api-key` 为有效的本机全局令牌或客户端独立绑定令牌（常量时间比对）。
2. **并发槽位与突发排队准入（`acquireSlot`）**
   - 检查全局人工暂停标志（`UserPaused`）与固件/网络维护锁（`maintenance`）；
   - 从配置读取 `max_concurrent`（默认 `8`，范围 `1..32`）；若全部槽位占满，进入最多 16 个等待者的条件队列等待至多 `queue_timeout_seconds`（默认 `15s`），若同时有后台自动路径探测运行则优先抢占释放。
3. **多供应商模型路由与协议桥接判定（`providerRoute`）**
   - 根据请求 JSON 中的 `model` 字段匹配已启用的 `model_mappings`（将对外别名替换为上游 `source_model`）及目标供应商 `Provider`。
   - 若客户端调用 Anthropic 接口而选中的目标供应商原生协议为 `openai`，自动触发 `internal/gateway/bridge_anthropic.go` 实时协议桥接。
4. **连接池调度或独立建链**
   - 当 `pool_enabled: true` 时，`internal/gateway/pool.go` 按 `scheme + host + timeouts + TLSConfig` 维护可复用 HTTP/2 / Keep-Alive `http.Transport`（单 Host 连接池复用与透明 `gzip` 解压支持，大幅减少 ESP32 隧道上的高频 TLS 握手开销）；
   - 关闭连接池时则回退为单请求生命周期连接并在传输退出时触发序列化 `Close()` 屏障，确保串口句柄先释放再让出并发槽位。
5. **串口隧道建立与白名单校验**
   `Gateway` 仅使用注入的 `DialContext`（即 `device.Manager.DialContext`）。主机向 ESP32-S3 发送带目标 `host:port` 的开流指令，固件核验其是否在已同步的允许目标表内；通过后在设备侧建立 LwIP TCP Socket 并返回成功确认。随后主机 `crypto/tls` 通过该字节流完成 TLS 握手与 HTTP 发送。
6. **流式转发、指标采样与抓包**
   - 响应期间通过 `idleBody` 与 `idleWriter` 动态刷新读取/写入截止期；
   - `usageBody` / 桥接事件流实时解析首字节（记录首字延迟 `ttft_ms`）、统计流式 chunk Token 速率（`tps`）、解析供应商返回的 `usage`（含 `cache_read`、`reasoning` 等），并调用 `internal/pricing` 计算 `cost_micros`；
   - 若用户开启了 Live Inspector，同时写入脱敏环形缓冲区。
7. **账本持久化结算**
   请求结束后通过 `gateway/ledger.go` 将记录异步安全提交至 `internal/usage.Store`（原子落盘到配置目录，重启保留完整历史）。

---

## 3. 核心代码模块职责表

| 包路径 | 核心职责 |
| :--- | :--- |
| `internal/config` | 主机配置与设备配置模型、URL/监听/限额校验、乐观锁 `UpdateAtRevision`、`AddProviderModelsAtRevision` |
| `internal/credentials` | 跨平台安全凭据存储抽象（Windows 依托 `advapi32.dll` `CredReadW`/`CredWriteW`/`CredDeleteW`） |
| `internal/link` | 串口帧分界、CRC32 校验、滑动窗口流控、序列号确认与异常中断自动复位 |
| `internal/device` | ESP32 连接器、`AutoPair`、RPC 调度、`DialContext`、`targets.set` 32 目标白名单同步 |
| `internal/gateway` | HTTP 数据面、Anthropic⇄OpenAI 双向桥接、`FetchProviderModels`（兼容 HTML SPA 回退）、连接池 |
| `internal/presets` & `internal/catalog` | 14 个主流服务商模板预设、上下文/输出/工具能力推断、`BuildCodexSwitchboard` |
| `internal/clientconfig` | Claude / Codex / OpenCode 原生与桥接配置投影、`Plan`/`Apply`/`Switch`/`Restore` 事务锁 |
| `internal/pricing` & `internal/usage` | USD/CNY 单价目录与通配符覆盖、请求/汇总/时序/Facet/多轮 Session 持久化查询引擎 |
| `internal/sessions` & `internal/inspector` | `~/.claude` 与 `~/.codex` JSONL 安全只读扫描器、15 分钟自动清理实时抓包环形队列 |
| `internal/admin` | 管理接口 HTTP 服务（`:8766`）、同源 Cookie 会话、SSE 事件总线与嵌入式 Web UI 静态托管 |
| `internal/tray` | Windows 原生系统托盘菜单、状态轮询与客户端快速入口 |

---

## 4. 前端 v2 架构（`web/src/`）

- **状态同步**：`web/src/main.tsx` 启动时拉取 `/state`、`/config`、`/capabilities`，随后建立 `/admin/v1/events` SSE 持久连接（断线后由 `recovery.ts` 指数退避自动重连最多 5 次），并每秒按 `sampleHistory()` 生成串口 RX/TX KiB/s 与硬件趋势点。
- **视图隔离**：`v2-primitives.tsx`（通用抽屉/图表/分段控件/设计令牌）与五大独立页面模块（`v2-dashboard.tsx`、`v2-clients.tsx`、`v2-providers.tsx`、`v2-observability.tsx`、`v2-hardware.tsx`）与底层纯函数/API 契约（`api.ts`、`model.ts`、`aggregation.ts`、`provider-flow.ts`）解耦。
- **未保存防护**：所有编辑态通过 `useUnsavedChanges` 注册全局脏状态守卫，切换路由或关闭窗口前给予确认提醒。

---

## 5. 设备配置两阶段事务回滚机制

修改开发板侧网络参数（Wi-Fi SSID/密码、静态 IPv4、4G 开关或 UART 波特率）采用安全的两阶段提交，防止误配失联：

```mermaid
sequenceDiagram
    participant UI as Web 控制台
    participant Host as 主机 Admin Server
    participant Dev as ESP32-S3 固件

    UI->>Host: PATCH /config {"device": {...}}
    Host->>Dev: RPC config.stage (写入临时区并重载网络)
    Dev-->>Host: 返回 pending=true, rollback_deadline_ms
    Host-->>UI: 顶部显示黄色倒计时事务条
    alt 验证联网成功且用户确认
        UI->>Host: POST /config/confirm
        Host->>Dev: RPC config.confirm (固化至 NVS)
    else 用户取消或超时未确认
        UI->>Host: POST /config/rollback (或设备计时到期)
        Dev->>Dev: 自动恢复上一版 NVS 网络参数
    end
```
