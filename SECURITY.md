# 安全架构与威胁模型 (Security Policy & Threat Model)

`UART2LLM` 的核心设计目标是在**工作站网卡不联网（或受限于严格企业内网路由策略）**的前提下，借由外部独立硬件 **ESP32-S3** 安全地使用云端大语言模型，并避免引入任何系统级网络攻击面。

---

## 1. 信任域边界

| 区域 | 组件 | 信任假设与控制职责 |
| :--- | :--- | :--- |
| **主机受信任执行区** | 桌面进程 `uart2llm`、操作系统凭据库、本地回环监听器 | 运行在当前登录用户权限下；负责生成所有本地随机令牌、保存上游 API Key、执行 TLS 1.2/1.3 证书校验与协议转换。 |
| **物理隔离总线** | Native USB Serial/JTAG 或物理 UART（TX/RX/RTS/CTS） | 仅传输自定义二进制多路复用帧（`internal/link`）；主机拒绝通过 USB RNDIS、CDC-ECM 或 SLIP/PPP 建立任何主机层 IP 网络接口。 |
| **半信任硬件传输桥** | ESP32-S3 固件（`firmware/main`） | 通过 Protocomm Security-2 与主机双向认证；负责维护外部 Wi-Fi/4G 网络并执行出站 `host:port` 白名单；**无法解密上游 TLS 会话密钥、API Key 与请求明文**。 |
| **外部不可信网络** | 本地 Wi-Fi、蜂窝基站、公网云端大模型上游 | 全程受端到端 HTTPS 保护；设备 IP 不对计算机可见。 |

---

## 2. 七项核心安全不变量

1. **零虚拟网卡与零路由侵入**
   主机只把 ESP32-S3 当作面向指定端口的串行流设备使用，不修改 Windows/macOS/Linux 路由表、DNS 设置或系统全局 HTTP 代理变量。
2. **主机侧终结 TLS 1.2/1.3**
   TCP 套接字在 ESP32 上建立，但 TLS 握手由主机 Go 标准库 `crypto/tls` 通过流控封装的 `net.Conn` 直接完成并验证系统受信根证书。ESP32 内存中永远不会出现明文 `Bearer` / `x-api-key` 或用户提示词。
3. **每设备唯一 Protocomm Security-2 身份**
   开发板配对凭据基于 SRP-3072（RFC 3526 Group 15）与加密通道协商，由 `scripts/provision-device.py` 在部署现场随机生成并烧录到独立 `pairing` 分区（`0x12000`）。仓库源码与预编译固件中**绝不包含**任何通用出厂密钥或后门凭据。
4. **固件级 HTTPS 出站目标白名单**
   ESP32-S3 在执行远端 TCP 连接前必须检查当前配置注入的允许目标列表（单目标兼容模式或最多 32 个已启用供应商的 `host:port` 白名单），默认拒绝所有纯 HTTP 明文端口与未登记地址；已配对后的出站请求只允许连接白名单内地址。
5. **本机回环严格隔离与同源防御**
   - `api_listen`（默认 `localhost:8765`）与 `admin_listen`（默认 `localhost:8766`）在配置校验阶段强制限制为 `localhost`、`127.0.0.1` 或 `[::1]`，拒绝 `0.0.0.0` 或局域网地址监听。
   - Web 管理控制面采用无密码本机同源会话（`POST /admin/v1/session` 颁发 `HttpOnly; SameSite=Strict` 会话 Cookie），所有状态变更请求强制验证 `Host`、`Origin` / `Sec-Fetch-Site` 与 JSON `Content-Type`，阻断跨站请求伪造（CSRF）与 DNS 重绑定攻击。
6. **敏感凭据零明文落盘与零回显**
   - 上游 API Key、本机网关令牌、管理令牌与设备配对密码均保存在操作系统凭据管理器（如 Windows Credential Manager）。
   - `GET /admin/v1/config`、`GET /admin/v1/providers`、诊断导出包与实时遥测快照只返回布尔值状态（如 `openai_key_set: true`），绝不返回完整或前缀截断以外的明文凭据。
   - `scripts/check-source.py` 在 CI 阶段持续扫描常见密钥特征（`sk-...`、私钥头、绝对用户路径）。
7. **生成请求不自动重放 & 抓包默认关闭**
   - 所有模型生成接口（`POST /chat/completions`、`POST /responses`、`POST /messages`）在发生传输失败时不自动重放请求体，防止重复计费与非幂等工具调用重复触发。
   - Live Request Inspector 默认关闭，仅在人工开启后保留最多 100 笔记录并于 15 分钟内自动清理，`Authorization`、`x-api-key`、`Cookie` 等敏感头自动替换为 `[REDACTED]`。
   - 本机 CLI 会话浏览器（`internal/sessions`）拒绝软链接越界、限制读取体积并对疑似密钥文本进行脱敏。

---

## 3. 非安全边界（Out of Scope）

以下场景超出本软件的保护边界：
- **主机本地同权限恶意程序**：同一操作系统用户权限下的恶意进程可直接访问用户凭据库或本地监听端口；
- **物理调试接口未锁定的硬件篡改**：若硬件在物理上被拆解且启用了 JTAG 烧录，攻击者可通过重刷固件破坏设备完整性（但无法从历史离线固件中提取已加密保护的主机侧历史会话）。

---

## 4. 漏洞反馈流程

如果您发现影响以上安全不变量的问题（包括但不限于管理端 CSRF/DNS 重绑定绕过、白名单逃逸、凭据泄漏、串口协议缓冲区越界），请通过 GitHub Security Advisories 私密提交报告，或附加最小可复现步骤与受影响版本号，切勿在公开 Issue 中直接贴出真实密钥或可用利用载荷。
