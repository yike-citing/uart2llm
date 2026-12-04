# 补充说明：串口过网原理与系统安全架构

本篇作为架构补充材料，解释 `UART2LLM` 如何实现"受控电脑零网卡接入、即插自动加密协商、断网防卡死配置回滚"的内部运行机制。

---

## 1. 三平面解耦设计

系统由严格分离的三部分构成：

```mermaid
flowchart TB
    subgraph Host["本机受信任主机 (Go 桌面服务 + Web 控制台 v2)"]
        UI["内置 AI 对话 & 遥测看板"] --> ADMIN["管理控制面 :8766\n同源免密 Cookie · 配置版本 CAS"]
        CLI["Claude / Codex / OpenCode / SDK"] --> GW["数据转发面 :8765\nTLS 终结 · Anthropic⇄OpenAI 桥接 · HTTP/2 池 · 计费账本"]
        GW --> DM["设备管理器 (device.Manager)\nAutoPair / 自动认领 · 32 目标白名单同步"]
        ADMIN --> DM
        DM <--> MUX["串口多路复用帧 (internal/link)\nCRC 帧校验 · 窗口流控"]
    end

    MUX <-->|"普通 COM 串口 (USB / UART)"| BOARD["ESP32-S3 硬件网桥\nSRP-3072 认证 · 白名单检查 · Wi-Fi / 4G Sockets"]
```

---

## 2. 零配置自动加密协商流程（Zero-Touch Claim & Pair）

为了让一般用户无需理解或输入任何配对密码，固件和主机共同实现了安全的 **Trust-On-First-Use（首次接入自动协商认领）**：

1. **连接握手**：用户点击 **一键连接 COMx** 后，主机打开串口并与开发板建立二进制会话。
2. **尝试既有凭据**：`device.Manager.AutoPair` 首先读取本机操作系统凭据库是否已保存该设备的配对身份；如果存在且与开发板匹配，直接完成 Protocomm Security-2（SRP-3072 + AES-GCM）握手。
3. **自动协商认领（`sec-claim`）**：
   - 若本机暂无该板凭据，且开发板处于**未配对或上一次自动认领状态**（非企业手工锁定模式），主机会在内存现场调用 `security.GenerateCredentials()` 随机生成一组高强度 SRP-3072 用户名、高熵密码、16 字节盐与 384 字节验证器；
   - 主机经串口管理信道发起 `sec-claim`，固件将盐值、验证器与 `auto=1` 标记持久化写入独立 `pairing` 分区，主机立即随后执行完整 SRP-3072 + AES-GCM 双向验证并将凭据安全存入 Windows Credential Manager。
4. **企业防抢占保护**：一旦企业管理员烧录了预置锁定凭据（无 `auto` 标记），或者当前链接已经完成一次会话认证（`u2_authenticated == true`），固件会硬性拒绝一切 `sec-claim` 请求。

---

## 3. 一次请求通过串口时的流转链路

1. **准入与并发排队**：主机网关按配置的 `max_concurrent`（1..32）与突发等待时间（`queue_timeout_seconds`）控制同时在线的流数量，防止串口并发拥塞。
2. **模型路由与桥接**：匹配启用中的模型映射（`downstream_model` -> `source_model`），若为 Anthropic 接口调用 OpenAI 供应商则实时启动 `bridge_anthropic.go` 双向转译。
3. **连接池复用**：启用 `pool_enabled` 时自动复用 HTTP/2 / Keep-Alive 长连接并开启透明 `gzip` 解压，使串口侧 TLS 握手频率与流量体积极大降低。
4. **隧道拨号与本机加密**：网关通过 `DialContext` 请求开发板打开白名单允许的目标 `host:port` TCP 通道，随后主机 Go `crypto/tls` 直接在这条串口字节流上执行系统根证书核验与 HTTPS 通信，ESP32-S3 全程无法解开明文内容。
5. **指标回写**：实测首字延迟 `ttft_ms`、流式输出速率 `tps` 与完整 Token 用量在响应结束时写入本机账本。

---

## 4. 两阶段防失联网络事务机制

在 Web 控制台修改开发板 Wi-Fi、静态 IP 或 4G 开关时：
- **阶段一（临时生效）**：先下发 `config.stage` + `config.apply`，开发板按新参数重连无线网并启动 **30 秒回滚计时器**，网页顶部弹出黄色倒计时条；
- **阶段二（确认固化 / 超时自恢复）**：待面板上确认已显示新取得的设备 IP 后点击 **确认保存**（调用 `POST /config/confirm`），小板将设置永久写入 NVS；若新密码错误或断网，30 秒后小板自动退回旧的可用 Wi-Fi 配置。
