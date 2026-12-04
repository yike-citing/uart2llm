# HTTP API 参考手册

`UART2LLM` 在本机回环地址提供两个独立 HTTP 服务：
1. **模型网关数据面**（默认 `http://localhost:8765`）—— 面向本地 AI 客户端与 SDK；
2. **管理控制面**（默认 `http://localhost:8766/admin/v1`）—— 面向嵌入式 Web 控制台 v2 与自动化 CLI。

两者均严禁监听非回环网卡地址。

---

## 1. 数据面网关 API（默认 `:8765`）

### 认证方式
- **OpenAI 端点**：`Authorization: Bearer <api_token>`
- **Anthropic 端点**：`x-api-key: <api_token>` 或 `Authorization: Bearer <api_token>`
- `<api_token>` 可使用全局本机令牌（`uart2llm token api`）或系统为 Claude Code / Codex / OpenCode 自动生成的独立绑定令牌。

### 支持接口端点

| 协议家族 | 方法与路径 | 说明 |
| :--- | :--- | :--- |
| **OpenAI Chat** | `POST /v1/chat/completions` | 原生转发或自动触发模型别名替换，支持流式 SSE 与 `stream_options.include_usage` |
| | `GET /v1/models`、`GET /v1/models/{id}` | 返回当前已发布并启用的本地可用模型目录 |
| **OpenAI Responses** | `POST /v1/responses` | 支持推理模型 Responses 接口，供 Codex 等终端直接接入 |
| | `POST /v1/responses/compact` | 上下文压缩请求转发 |
| | `POST /v1/responses/input_tokens` | 输入 Token 预估计数 |
| | `GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel`、`GET /v1/responses/{id}/input_items` | 已有响应状态查询、取消与输入项拉取 |
| **Anthropic Messages** | `POST /anthropic/v1/messages`（及兼容别名 `POST /v1/messages`） | 目标为原生 Anthropic 供应商时直接转发；**目标为 OpenAI 供应商时自动实时桥接为 Chat Completions 并转译回标准 Anthropic JSON/SSE 事件流** |
| | `POST /anthropic/v1/messages/count_tokens` | 消息 Token 统计接口 |
| | `GET /anthropic/v1/models`、`GET /anthropic/v1/models/{id}` | 返回本地可供 Claude 系列客户端使用的模型目录 |
| | `GET/POST /anthropic/v1/files`、`GET/DELETE /anthropic/v1/files/{id}`、`GET /anthropic/v1/files/{id}/content` | Anthropic 文件管理路由 |

### 常见网关错误响应
- `401 unauthorized`：缺少或无效的本机 API Token；
- `404 model_not_found` / `protocol_disabled`：请求模型未在启用映射表中或对应协议被停用；
- `502 upstream_transport_error`：ESP32-S3 隧道建链或上游 HTTPS 传输层异常；
- `503 proxy_paused` / `maintenance` / `capacity_exceeded`：代理处于人工暂停、OTA/配网维护状态或排队超时并发槽位已满；
- `504 upstream_timeout`：上游超过设定的首包头超时或空闲超时时间。

---

## 2. 管理控制面 API（默认 `:8766/admin/v1`）

### 安全鉴权机制
- **浏览器同源免密会话**：页面加载后调用 `POST /admin/v1/session`（需匹配本机 `Host` 及同源 `Origin` / `Sec-Fetch-Site`），服务端颁发 `HttpOnly; SameSite=Strict` 会话 Cookie，免除手动输入密码且防御 CSRF；
- **CLI / 脚本调用**：携带 `Authorization: Bearer <admin_token>`（可通过 `uart2llm token admin` 读取）。

### 端点全览

#### A. 系统状态与实时流
- `POST /admin/v1/session`：建立本机管理 Cookie 会话
- `GET /admin/v1/state`：获取当前串口连接、Security-2 配对、设备网络/CPU/内存/串口字节统计与网关负载快照
- `GET /admin/v1/events`：SSE（`text/event-stream`）实时状态与硬件遥测流
- `GET /admin/v1/capabilities`：读取主机能力、设备构建特性（多目标支持、OTA 最大尺寸、4G 驱动能力、GPIO 能力）
- `POST /admin/v1/proxy/pause`：接收 `{"paused": true|false}` 暂停或恢复接收新推理请求
- `POST /admin/v1/shutdown`：优雅停机本机守护进程

#### B. 设备连接与两阶段配置事务
- `GET /admin/v1/ports`：枚举主机当前可用串口清单
- `POST /admin/v1/connect`：连接指定端口（`{"port": "COM4", "baud": 115200, "flow_control": false}`）
- `POST /admin/v1/disconnect`：断开设备并暂停自动重连
- `POST /admin/v1/pair`：提交配对用户名与密码完成 Security-2 验证并持久保存
- `GET /admin/v1/config` · `PATCH /admin/v1/config`：读取与修改主机运行时或设备侧参数（含有效监听地址、配置修订号 `revision` 与设备事务倒计时状态）
- `POST /admin/v1/config/confirm` / `POST /admin/v1/config/rollback`：确认固化或主动回滚设备配置
- `GET /admin/v1/config/schema` · `GET /admin/v1/state/schema` · `GET /admin/v1/openapi.json`：读取结构化配置描述、遥测字段说明与 OpenAPI 契约

#### C. 供应商、模型目录与密钥管理
- `GET /admin/v1/presets`：列出 14 个内置供应商预设模板
- `GET /admin/v1/providers` · `PUT /admin/v1/providers`：读取或受乐观锁 `revision` 保护的原子保存所有供应商（最多 64 个）与模型映射（最多 1024 条）
- `POST /admin/v1/provider-credentials`：为指定供应商写入上游 API Key（`{"provider_id": "...", "key": "..."}`，成功后会递增 `revision`）
- `POST /admin/v1/providers/import-legacy`：将旧版单上游设置一键迁移为命名供应商条目
- `GET /admin/v1/catalog?client={claude|codex|opencode}&switchboard={1|0}`：读取按目标客户端可用性与桥接规则过滤后的模型列表
- `POST /admin/v1/catalog/discover`：经 ESP32-S3 隧道向指定供应商实时拉取最新模型列表（兼容根 URL 自动回退 `/v1/models`）
- `POST /admin/v1/catalog/publish`：批量发布选中源模型（`{"provider_id": "...", "revision": N, "models": [...]}`），自动生成不冲突的对外模型别名并推断能力元数据

#### D. 客户端自动接入与热切换
- `GET /admin/v1/clients`：检测本机 Claude Code、Codex、OpenCode 安装状态、文件路径与当前绑定状态
- `POST /admin/v1/clients/{client}/switch`：一步完成安全计划生成并原子写入客户端配置（`{"model": "...", "fast_model": "...", "wire_api": "responses|chat"}`）
- `POST /admin/v1/clients/{client}/plan`：生成带时效 `plan_id` 的脱敏配置更改预览
- `POST /admin/v1/clients/{client}/apply`：提交并应用已预览的 `plan_id`
- `POST /admin/v1/clients/{client}/restore`：从首次接管备份无损还原客户端配置并清理专属令牌
- `GET /admin/v1/api-token`：显式读取全局本机 API 调用令牌

#### E. 用量统计、计价、会话与实时抓包
- `GET /admin/v1/pricing` · `PUT /admin/v1/pricing`：读取有效计费价格目录并保存自定义模型前缀单价覆盖（受 `revision` CAS 保护）
- `GET /admin/v1/usage/summary` · `GET /admin/v1/usage/series` · `GET /admin/v1/usage/facets` · `GET /admin/v1/usage/requests`：支持按 `start`、`end`、`provider_id`、`model`、`client_id`、`protocol`、`outcome`、`group_by` 及 `bucket=minute|hour|day` 查询汇总、时序、筛选维度及分页请求明细
- `GET /admin/v1/usage/sessions` · `GET /admin/v1/usage/sessions/{id}`：网关按 `session_id` 聚合的多轮会话列表与逐轮详情
- `GET /admin/v1/local-sessions` · `GET /admin/v1/local-sessions/{claude|codex}/{id}`：只读查看本机 CLI 脱敏会话
- `GET /admin/v1/inspector` · `GET /admin/v1/inspector/{id}` · `POST /admin/v1/inspector/toggle` · `POST /admin/v1/inspector/clear`：按需开启 15 分钟内（最多 100 条）的实时脱敏报文抓包器

#### F. 诊断、日志与设备维护
- `POST /admin/v1/diagnostics`：支持 `wifi_scan`、`wifi_reconnect`、`network`、`export`（脱敏诊断包）、`crash_export`
- `GET /admin/v1/logs?after=ID`：读取主机日志与 ESP32 环形设备日志
- `GET /admin/v1/tasks`：读取 ESP32 FreeRTOS 任务运行时栈水线与 CPU 占用详情
- `POST /admin/v1/firmware` · `POST /admin/v1/device/action`：上传 `.bin` 执行安全 OTA，或执行 `reboot` / `clear_crash` / `factory_reset`
