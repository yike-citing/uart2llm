# 多供应商聚合、协议桥接与客户端路由

`UART2LLM` 将上游接口接入与下游本地 AI 编程客户端的配置收拢到同一套安全控制流中，实现"上游配置一次、下游一键切换、全协议透明兼容"。

---

## 1. 多供应商与模型目录设计

### 上游配置模型
- **容量上限**：单个节点支持最多 **64 个上游供应商** 与 **1024 条模型路由映射**，均受版本修订号 `revision`（乐观锁 CAS）保护。
- **隔离凭据引用**：每个供应商拥有独立 ID 与 `credential_ref`（例如 `provider-p1`），其上游密钥单独通过 `POST /admin/v1/provider-credentials` 写入系统凭据库，绝不和配置文件一起写入 JSON。
- **硬件白名单自动同步**：每当已启用的供应商列表更新或连接重建时，`device.Manager` 会提取全部启用供应商的 `hostname:port`，下发到 ESP32-S3 的允许目标表（支持多目标白名单的固件上限为 **32 个并发允许目标**；旧版单目标固件会自动提示兼容性降级）。

### 模型路由与别名
每一条 `ModelMapping` 包含：
- `source_provider`：关联的上游供应商 ID；
- `source_model`：实际发送给上游请求体 JSON 中的真实模型名；
- `downstream_model`：对外暴露给 Claude Code / Codex / OpenCode / SDK 的模型名（多个上游若出现同名模型，自动按 `<provider_id>/<model>` 去重避免冲突）。

---

## 2. 14 个内置预设与兼容模型探测

### 内置预设目录（`internal/presets`）
系统内建 **14 个开箱即用的主流厂商与聚合平台预设**，覆盖：
- **官方直连**：OpenAI、Anthropic；
- **国内主流大模型**：DeepSeek、智谱 BigModel (GLM)、阿里云百炼 (DashScope/Qwen)、Moonshot AI (Kimi)、MiniMax、火山方舟 (Doubao)、百度千帆；
- **聚合与高速推理平台**：OpenRouter、硅基流动 (SiliconFlow)、Groq、Together AI、Custom OpenAI/Anthropic 兼容端点。

选中任意预设后，系统同时自动填充默认模型列表与推断能力元数据（`context_window`、`max_output_tokens`、`supports_tools`、`reasoning_efforts`）。

### 自定义端口与根地址模型探测
很多私有中转或 NewAPI / OneAPI 网关使用独立端口号且不带 `/v1` 前缀（例如 `https://gateway.example:3002`）。当调用 `/catalog/discover` 通过 ESP32-S3 拉取模型列表时，`internal/gateway/provider_catalog.go` 执行智能兼容策略：
1. 若上游原生为 OpenAI 且配置的是无路径根地址，首先尝试请求 `/models`；
2. 当 `/models` 返回 `404`/`405`、返回 `200 text/html`（前端控制台 SPA 页面）或缺少合法 `"data"` JSON 数组时，**自动无缝回退至 `GET /v1/models`**；
3. 若上游为 Anthropic 协议，严格附加 `x-api-key`、`anthropic-version: 2023-06-01` 并支持游标分页拉取（`after_id`）。

---

## 3. Anthropic ⇄ OpenAI 实时协议桥接

为了让 **Claude Code** 等仅讲 Anthropic Messages 协议的客户端也能直接调用 DeepSeek、Qwen、OpenAI、MiniMax 等 OpenAI 兼容模型，网关在 `internal/gateway/bridge_anthropic.go` 内置了零配置协议桥接器：

| 桥接维度 | Anthropic 请求 ➔ OpenAI 上游 | OpenAI 响应 ➔ Anthropic 客户端 |
| :--- | :--- | :--- |
| **端点映射** | `POST /anthropic/v1/messages`（及 `/v1/messages`） | `POST <base>/v1/chat/completions`（自动补全 `/v1`） |
| **身份头转换** | 提取 `x-api-key` 并使用本机网关鉴权 | 替换为上游供应商的 `Authorization: Bearer <provider_key>` |
| **消息与多模态** | 转换 `system` 提示词、文本块、`image`（base64/URL）为 OpenAI `messages` | 重组文本与工具返回块返回客户端 |
| **工具与函数调用** | 将 Anthropic `tools` & `tool_choice`、`tool_use` & `tool_result` 转为 OpenAI `tool_calls` / `tool` 角色消息 | 实时聚合分片 `delta.tool_calls` 转为标准 `content_block_start/delta` 事件 |
| **思维链与推理** | 将 `thinking.budget_tokens` 映射为上游推理控制 | 将上游 `reasoning_content` / `reasoning` 转为标准 Anthropic `thinking_delta` |
| **SSE 事件状态机** | 请求开启 `stream: true` 且注入 `stream_options.include_usage` | 严格合成 `message_start` ➔ `content_block_start` ➔ `content_block_delta` ➔ `content_block_stop` ➔ `message_delta` ➔ `message_stop` |

---

## 4. 三大客户端一键接管适配器

在 Web 控制台「运行看板」的 **快捷客户端切换台** 或 **「客户端路由」** 页面即可一键管理三大客户端，系统也会为每个已接管客户端在操作系统凭据库中创建独立绑定令牌，不直接暴露全局共享令牌。

| 客户端 | 修改配置文件 | 注入关键字段 | 支持能力与切换特性 |
| :--- | :--- | :--- | :--- |
| **Claude Code** | `~/.claude/settings.json` | `ANTHROPIC_BASE_URL`（指向 `/anthropic`）、`ANTHROPIC_AUTH_TOKEN`、`ANTHROPIC_MODEL`、`ANTHROPIC_SMALL_FAST_MODEL` | 同时兼容原生 Anthropic 供应商与 OpenAI 桥接模型；可分别指定主模型与轻量 Fast 模型 |
| **Codex CLI** | `~/.codex/config.toml`<br>`~/.codex/uart2llm-models.json` | `[model_providers.uart2llm]`（指向 `/v1`）、`model`、`wire_api`（`responses` 或 `chat`）、模型能力 JSON | 自动生成符合当前发布模型的 `model_catalog_json`（合成安全上下文与输出限制），一键切换 `responses` / `chat` 协议 |
| **OpenCode** | `~/.config/opencode/opencode.json` | `provider.uart2llm`、`model`、`small_model` | 同步写入自定义 Provider Base URL、本机密钥与主/小模型选择 |

### 安全写入与备份恢复流程
- **一键切换（`Switch`）**：原子完成 `Plan` 预检、校验版本号与写入文件，适合日常高频切模型；
- **先预览后应用（`Plan` ➔ `Apply`）**：在侧滑抽屉展示即将改动的每一个字段旧值与脱敏新值，确认后才落盘；
- **无损恢复（`Restore`）**：首次接管任何客户端时均会创建接入前原始配置文件的原子备份，点击 **「恢复原配置」** 即可一键还原并吊销对应客户端令牌。
