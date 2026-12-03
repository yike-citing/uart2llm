# 管理接口契约

默认 `http://localhost:8766/admin/v1`。只绑定回环，验证 Host、浏览器 Origin 和 Fetch Metadata。Web 自动建立 HttpOnly/SameSite Strict 会话，用户无需密码或 token；CLI/原生客户端仍兼容 `Authorization: Bearer <admin-token>`。API 端口使用独立 token。Web、GUI、CLI 共用本接口。

## 端点

| 方法与路径 | 作用 |
|---|---|
| POST /session、DELETE /session | POST `application/json` 空对象 `{}` 自动建立免密码浏览器会话，DELETE 清除；8 小时到期，网页自动续建。非 JSON 申请返回 415，跨站请求返回 403 |
| GET /state、GET /events | 状态快照；SSE 每秒 `event: state`，变化独立 `event: change`，最多 16 订阅者。状态事件中的 `llm_sampled_at` 是独立统计采样时间，不会被慢设备 RPC 阻塞；设备自身 `sampled_at` 保持不变。 |
| GET /metrics?period=live\|today\|24h\|7d\|month\|custom&bucket=minute\|hour\|day&timezone=IANA | 保留累计网关计数；选择时间序列时返回 usage buckets 及请求结果计数。`today`/`month` 在指定 IANA 时区计算边界，`24h`/`7d` 为滚动窗口；`custom` 需同时传 RFC3339 `start`、`end`，最多保留 31 天。`output_tokens_per_second` 为活动生成的 5 秒输出窗口，`output_rate_basis` 为 `provider_usage`、`text_estimate` 或 `unavailable`；估算永不进入累计桶。 |
| GET /ports、GET /capabilities | Windows 串口列表与主机/设备能力 |
| GET /config/schema、GET /state/schema | 所有公开配置定义与状态目录，后者汇总设备分页 |
| GET /config | 主机设置、设备 desired/effective/persisted、机密设置状态、实际监听器及 restart_required |
| PATCH /config | `{"host":{...}}` 或 `{"device":{"wifi.ssid":"..."}}`，不能跨主机与设备事务 |
| POST /config/confirm、POST /config/rollback | 确认或回滚设备候选配置 |
| POST /connect、POST /disconnect | `{port,baud,flow_control}` 连接，或停止连接及自动重连 |
| POST /pair | `{username,password}` 完成 Security 2；通过后存入 Windows 凭据存储 |
| POST /credentials | `{upstream_key,protocol?}` 写入机密，不回显；普通界面使用 `openai` 或 `anthropic`。`chat`、`responses` 保留为兼容别名；统一模式下都写入当前 OpenAI 凭据槽 |
| GET /models?protocol=NAME | 通过设备查询模型目录；普通界面使用 `openai` 或 `anthropic`。`chat`、`responses` 保留为兼容别名；目录成功不代表生成接口已验证 |
| GET /providers、PUT /providers | 读取或原子替换最多 8 个非秘密 provider 元数据；GET 同一快照返回 `model_mappings` 和 `revision`。每个 provider 仅增加 `credential_set` 布尔值，不回显密钥。空 `credential_ref` 自动成为 `provider-{id}`；引用必须互不相同且不能别名到程序自身机密槽。PUT 可同时带 `model_mappings` 在同一 CAS 中保存（删除/禁用 provider 时使用），也可带 `revision`，冲突返回 409。 |
| GET /model-mappings、PUT /model-mappings | 读取或原子替换 downstream → provider/source model 映射。仅启用映射出现在模型目录；请求按映射路由且未匹配返回 `model_not_found`。 |
| POST /provider-credentials | `{provider_id,key}` 将密钥写入 provider 的 Windows credential reference；响应只返回 saved/provider_id，绝不回显密钥。 |
| POST /provider-models | `{provider_id,revision?}` 通过 ESP32 隧道读取该已保存 provider 的 `/models`，再以读取前配置版本做 CAS 原子追加默认映射。返回 `providers`（含 `credential_set`）、`model_mappings`、`revision`、`discovered_models`、`added`、`catalog_path`；保留已有别名、禁用项和同源映射。 |
| GET /catalog?client=codex\|claude | 已发布目录与配置 revision；省略 client 返回所有启用模型，指定 client 按原生协议和声明的目录能力筛选。 |
| POST /catalog/discover | `{provider_id,revision}` 仅获取候选，返回 `{provider_id,revision,models}`，不修改映射。 |
| POST /catalog/publish | `{provider_id,revision,models}` 以 CAS 发布选中的候选子集，返回与 GET /providers 一致的完整快照；保留旧别名/停用状态。 |
| GET /usage/requests、GET /usage/summary | 有界请求账本明细与汇总，支持 `start,end,provider_id,model,client_id,protocol,outcome,group_by,offset,limit`。缺失 usage 的 `tokens` 为 null。 |
| GET /clients | 已知客户端、检测版本、配置位置和绑定状态，不接受任意路径。 |
| POST /clients/{client}/plan | `{model,version,revision}` 返回脱敏预览、文件指纹关联的计划与兼容性原因；client 为 codex 或 claude。 |
| POST /clients/{client}/apply | `{plan_id}` 应用未过期计划；配置 revision 或文件变化返回 409。 |
| POST /clients/{client}/restore | `{}` 恢复工具拥有字段；外部冲突保持可见，成功后撤销绑定 token。 |
| GET、POST /openai/discovery | GET 读取当前配置版本的有界缓存；POST 使用 `OPTIONS` 请求一次最长 20 秒的刷新。并发刷新可立即返回 `probing`，客户端仅在该状态下有界轮询 GET |
| POST /openai/migrate | 仅旧版冲突配置可用；`{"source":"openai"}` 或 `{"source":"responses"}` 明确选择现有地址与凭据引用并原子统一 |
| GET /api-token | 管理员主动请求时读取本地 API token；不返回上游 key |
| GET /logs?after=N | 主机最近 256 条 + 设备游标分页（每次最多 16 条，每秒最多 2 次） |
| GET /tasks | 汇总设备任务状态、优先级、栈余量 |
| POST /diagnostics | `{action:health\|network\|wifi_scan\|snapshot\|export\|crash_export}` |
| POST /device/action | `{action:reboot\|factory_reset\|clear_crash}`；恢复默认保留配对身份 |
| POST /firmware | application/octet-stream、Content-Length 1..4194304；流式 OTA |
| POST /shutdown | 显式停止独立后台 |
| GET /openapi.json | OpenAPI 3.0.3 描述 |

`crash_export` 返回 `{size,encoding:"base64",data}`，最大 64 KiB 诊断分区；不是任意文件缓存。固件原始 RPC 方法见 firmware.md。所有读取都明确呈现断开/未配对状态，不生成假遥测。

## 配置与恢复

设备事务：校验并暂存 → apply → 30 秒 confirm；确认失败或超时回退。UART 双端切换期间，后台暂停普通设备 RPC；确认前暂停新代理请求。`config.confirm` 同时保存本机已确认串口速率，自动重连先用该速率，再尝试固定 115200/无流控。设备每次启动都用固定恢复速率。

设备配置快照（`GET /config` 中的设备对象，以及 stage/apply 返回的设备快照）包含 `current_time_ms`、`session` 与 `confirm_deadline_ms`。`current_time_ms` 在每次固件配置回复时现算，是 ESP32 开机后的单调毫秒；`session` 是当前串口会话。待确认时的剩余时长为 `max(0, confirm_deadline_ms - current_time_ms)`，界面将该时长锚定于收到该回复时的浏览器单调时钟，再递减。不能与 `Date.now()` 或遥测缓存里的 `sample_time_ms` 直接混算；连接/会话变化后重新读取配置。若旧固件缺少当前时钟，显示剩余时长未知，不制造精确倒计时。传输耗时使显示只是提示，最终是否可确认由设备事务期限判断。

`telemetry.interval_ms` 最长可为 60 秒；配置处于 `pending:true` 的 30 秒窗口内，固件 `state.get` 每次即时采样，避免把应用前的 Wi-Fi 已连接状态用于当前设置的确认提示。非待确认时仍使用配置的采样间隔，但缓存会话与当前 HELLO 不一致时即时采样。硬件 `config.confirm` 的实时联网检查、原子持久化和超时回滚规则不变。

`desired/effective/persisted` 在设备未确认时不同；机密只显示是否设置。`config.secrets.openai_key_set` 表示当前 `openai_key_source` 引用的凭据是否存在；`upstream_key_set` 与 `responses_key_set` 仅供旧客户端和迁移提示兼容，另有 `anthropic_key_set` 和 `api_token_set`。GPIO 是构建配置，不能通过运行 PATCH 改变。主机监听地址为重启生效，超时/上游参数作用于后续请求。`runtime.json` 保存当前监听地址供 CLI 使用，停止后删除；不包含机密。

主机配置用 `upstream_url` 作为统一 OpenAI 基础地址。`openai_unified` 与 `openai_key_source` 是迁移管理的只读状态，不能通过普通 PATCH 修改；`openai_key_source` 只引用固定的 `openai` 或 `responses` 凭据槽。冲突旧安装在显式迁移前保留 `responses_enabled`、`responses_url`、`responses_key_source`，普通界面不编辑这些字段，且此时 `upstream_url` 修改被拒绝。选择迁移来源后，地址与凭据引用一起原子切换，旧密钥不会被复制或删除。

Anthropic 继续使用 `anthropic_enabled`、`anthropic_url`、`anthropic_key_source`；密钥来源只接受 `shared` 或 `dedicated`。`shared` 表示当前 OpenAI 凭据，因此 OpenAI 迁移或替换当前密钥可能同时影响 Anthropic。所有启用的上游地址必须是有效 HTTPS 命名空间。程序分别在统一 OpenAI 地址后选择 Chat Completions 或 Responses 资源路径；Anthropic 在其命名空间后追加 `/messages`。

OpenAI discovery 返回顶层 `status`、`checked_at`、`expires_at`、`config_revision`，以及固定的 `chat`、`responses` 资源。每项包含 `status`、`selected`、`selected_path`、配置路径、候选路径、`advertised`、`verified` 和有界候选列表。状态集合固定为 `idle|probing|legacy|not_configured|advertised|verified|ambiguous|auth|network|unsupported|rate_limited|upstream_error|unknown|busy|paused`。`OPTIONS` 带 `Allow: POST` 只能产生 `advertised`；只有真实客户端生成成功才产生 `verified`。探测不发送生成请求、不重放客户端请求、不跟随重定向，也不计入生成统计。

`GET /state`、`GET /metrics` 和状态 SSE 的 `llm.protocols` 使用固定键 `chat`、`responses`、`anthropic`。每项包含请求结果、生成与用量覆盖、输入（含 fresh、cache read/write）、输出、推理、总 Token、字节、流错误/未完成状态，以及最近状态和模型。`stream_incomplete` 表示观察到明确的未完成终态；`terminal_unobserved` 表示有界观察器未看到所需终态，同时计入 `outcome_unknown`，界面显示为“终态未知”，不计为成功或失败。成功率只以 `succeeded + failed` 的已知结果为分母。非生成探测不计为生成用量；缺失字段保持未知。键集合固定，避免由模型名或外部输入造成无界基数。

统计还报告 `persistence_enabled`、`persistence_loaded`、`persistence_last_saved_at` 和不含敏感信息的 `persistence_error`。持久化是配置目录内有界的 32 天稀疏分钟桶和生命周期计数，后台周期写入并在正常退出时 flush；损坏快照不会自动覆盖。

设备配置、连接、诊断操作和升级通过统一修改锁串行化，冲突立即 409。设备配置/升级要求当前没有活动代理请求。上传不设置整次总时长，但每片设备 RPC 20 秒、等待本地输入 60 秒。逻辑通道为管理 0、TCP 1–4、遥测 5、日志 6、升级 7，各自有界队列；Security 2 的加密消息计数仍统一串行，避免 nonce 次序失配。后台每秒遥测；升级期间跳过设备遥测，以免占用升级带宽。通过串口恢复后重新取完整快照。连接、配对、Wi-Fi 和配置版本变化另存最近 256 条事件，快照的 recent_changes 可供离线诊断；SSE 使用事件 ID 和 Last-Event-ID 接续这个有界窗口。

配置类型和上下界由 `/config/schema` 提供。状态字段单位、来源、有效条件由 `/state/schema` 提供；`sampled_at` 是主机快照时间，设备报告自己的实际采样时间。不采集的硬件数据使用 null 和原因，不用零冒充。

## 错误与边界

管理错误形如 `{"error":{"message":"...","type":"proxy_error","code":"management_error",...}}`，400 表示参数或设备业务失败，401/403 为认证/来源拒绝，409 为事务冲突，503 表示模块或存储暂不可用。普通操作请求 JSON 上限 64 KiB；模型目录发布允许最多 4 MiB 加 64 KiB 封装开销，映射自身仍受 4096 条/4 MiB 限制。诊断只允许已定义动作。串口消息、日志、队列和订阅数量都有限额。

API 代理在进入上游前检查路由、token 和容量；三个协议共用四路容量，第五路立即 503、带 Retry-After。生成/上传/任务创建不重放。SSE 中途失败关闭流并记一条不包含正文的错误；不补造 `[DONE]`。上游状态码、端到端头、压缩字节和事件内容透传，逐跳 HTTP 头由 Go HTTP 实现正确处理。TLS 证书按 Windows 信任根验证。

后台只创建回环监听器和 UART；唯一的上游 Dialer 是串口隧道。模拟测试的 TCP Dialer 不暴露为运行时选项。

Provider 目录刷新与普通请求共用四路容量、暂停/维护门槛、TLS 校验、provider 独立凭据及取消信号。一次刷新总时长最多 20 秒，响应最多 1 MiB/4096 个模型；映射总量最多 4096 且编码后最多 4 MiB。不跟随重定向，也不读写全局 OpenAI discovery。根地址先请求 `/models`，仅在明确 404 后以同一凭据和边界补查安全的 `GET /v1/models`，`catalog_path` 说明最终路径。若刷新期间配置版本变化，返回 409 且不写入任何映射。新模型按名称稳定排序；下游名冲突时默认使用 `provider_id/source_model`，超长名称稳定截短并加内容散列。同一 provider/source_model 已存在时不重复创建，即使原映射是自定义别名或已禁用。
