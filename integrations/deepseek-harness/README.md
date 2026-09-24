# DeepSeek Harness 可选接入

在 Harness 中添加指向 `http://127.0.0.1:8765/v1` 的 OpenAI 兼容提供方，API key 使用 Agent 的 `token api` 命令输出。模型名称使用 Agent 管理页面中的公开映射；上游密钥留在 Agent 中。Harness 原生 Anthropic Messages 客户端应使用 `http://127.0.0.1:8765/anthropic/v1`。可用资源取决于上游，客户端的任意网页读取不会自动经过 ESP32。

## 可选并发调度

Harness 同时发出的会话与自动标题请求可能超过 Agent 的四路上限。本目录的 `scheduler.mjs` 只调度提供方 ID `uart2llm`，最多四个活动请求、16 个等待请求，取消在发送前会从队列移除。安装时先确认 Harness 已正常安装且没有活动任务：

```powershell
python scripts/harness-install.py
```

安装器使用 Harness 自身的 YAML 解析器与原子写入组件，备份现有配置，不读取账号或复制会话。安装后重启 Harness；插件配置引用本目录的绝对路径，移动仓库后需重新配置。卸载时只移除 `uart2llm-llm-scheduler` 条目，不用旧备份覆盖后续个人设置。

可以独立运行调度器的自动化检查：

```powershell
node --test integrations/deepseek-harness/scheduler.test.mjs
```

真实客户端工作流的已验证范围和未通过项见[验证状态](../../docs/VALIDATION.md)。
