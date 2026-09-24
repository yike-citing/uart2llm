# Codex CLI 可选接入

uart2llm 接收 Codex 发出的 OpenAI Responses 请求并保持 HTTP/SSE 原协议。先在 Agent 管理页面配置支持 Responses 的上游和模型映射，确认 ESP32 已联网。Codex 的自定义模型提供方填写本地 Base URL `http://127.0.0.1:8765/v1`，API key 填 Agent 的 `token api` 命令输出；不要填上游密钥或设备配对凭据。

Codex 的模型能力声明应与上游实际支持的工具格式、推理及上下文限制一致。模型目录返回成功不代表所有 Responses 资源或客户端功能已经验证。当前完整客户端验收边界见[验证状态](../../docs/VALIDATION.md)。
