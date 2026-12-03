# 模型聚合、客户端配置与请求账本

管理页提供 CC-Switch 风格工作台，支持“预设快速添加 / 迁移旧配置 → 拉取或选择发布模型 → 一键 Live Switch（Claude Code / Codex / OpenCode）→ 用量计费、会话与抓包分析”的完整流程。

## 预设、发布与协议桥接

可通过 14 个内置服务商预设（DeepSeek、Anthropic、OpenAI、OpenRouter、SiliconFlow、百炼/DashScope、智谱 GLM、Moonshot Kimi、火山方舟、MiniMax、自定义等）或旧版迁移端点快速添加最多 64 个命名服务商。发布模型或生成 Switchboard 目录时会自动推断上下文窗口、最大输出与支持接口（`inferred`），无需手工逐条填写。

- **Anthropic → OpenAI 协议桥接**：当 Claude Code 或 `/anthropic/v1/messages` 调用映射到 OpenAI 原生服务商的模型（如 `deepseek-chat`）时，网关自动将 Messages JSON 与 SSE 流式响应双向转换为 OpenAI Chat Completions，并支持 `/messages/count_tokens` 估算。
- **Codex 双模式与切换台目录**：支持 `wire_api = "responses"` 与 `"chat"` 自动识别及切换，并为 OpenAI 映射合成安全的 `uart2llm-models.json` 目录。

## 一键切换 (Live Switch)、预览与恢复

在切换台选择主模型（以及 Claude/OpenCode 的快速模型或 Codex 的 `wire_api`）后，既可直接点击 **一键切换 (`POST /clients/{client}/switch`)**，也可先预览 Diff 计划再应用。适配器会针对未知/空 CLI 版本给出非阻断式提醒，并自动创建缺失的用户配置目录（如 `~/.config/opencode`），同时继续使用独立本地绑定 token 与可恢复备份机制。

- **Codex**：写入 `~/.codex/config.toml` 与 `uart2llm-models.json`（2 个托管文件）。
- **Claude Code**：写入 `~/.claude/settings.json`（含 `modelPicker` 与 Haiku/Sonnet/Opus/Fast 别名）。
- **OpenCode**：写入 `~/.config/opencode/opencode.json`（含 `model`、`small_model` 与 `provider.uart2llm`）。

## 用量计费、会话日志与实时调试

- **计费引擎与多维分析**：保留请求记录同时记录 `session_id`、`ttft_ms`、`tps`、`tool_calls`、`message_turns`、`bridged` 与按 1M Token 单价估算的 `cost_micros`/`currency`（支持 USD/CNY 自定义覆盖），并提供 `/usage/facets`、`/usage/series` 与 `/usage/sessions`。
- **只读本机 CLI 历史**：安全扫描 `~/.claude/projects` 与 `~/.codex/sessions` 中的 JSONL 记录，拒绝符号链接、限制单文件体积并自动脱敏 `sk-*` 与 Bearer 凭据。
- **实时抓包调试 (Live Inspector)**：默认关闭、仅存内存环形缓冲区（100 条、单条正文上限 32 KiB、默认 15 分钟自动过期），所有敏感请求头/密钥自动替换为 `[REDACTED]`。

配置目录下的 `usage.json` 为账本，`clients/` 保存绑定日志及恢复备份。日志不保存原始 token，但私有备份包含原客户端文件，可能含原有机密；不应纳入公开源码或发行包。损坏状态文件不会被静默重置，启动会返回可见错误。

接口字段详见[管理 API](implementation/management-api.md)与 [P0 契约](implementation/model-aggregation-p0-contract.md)。
