# Codex CLI 可选集成

`scripts/codex-check.py` 使用临时 `CODEX_HOME` 验证已安装的 Codex CLI，不读取或修改用户的 Codex 配置，也不连接正在运行的 Codex 桌面守护进程。临时配置把自定义提供方指向 uart2llm 统一 OpenAI Base URL `http://127.0.0.1:8765/v1`；Codex 发出的 Responses HTTP/SSE 路径由 Agent 自动识别。脚本从本机运行时读取本地客户端 token；报告不保存 token、提示正文或模型正文。

为了让合成文件工具试验在 Windows 上真正执行，临时 Codex 子进程使用 `danger-full-access` 和 `approval_policy=never`。这个设置只作用于脚本启动的临时进程，不代表安全沙盒。试验工作区只放置合成文件，提示和独立哈希检查限制可修改范围；脚本不会改变系统权限或用户 Codex 配置。

验收脚本支持选择 `deepseek-flash` 和 `deepseek-v4-pro`；各能力的当前结果见[原生协议测试报告](../../docs/development/2026-09-17-native-protocols-test-report.md)。模型目录按 DeepSeek 官方 Codex 配置声明 Responses、freeform `apply_patch`、`shell_command` 和并行工具。普通阶段使用官方 v2 元数据；子代理阶段为安装的 Codex CLI 单独生成 v1 目录，并启用 `features.multi_agent` 与 `agents.enabled`，同时保持 `features.multi_agent_v2=false`。原因是此 CLI 的 v2 子任务正文依赖 Codex 专用的加密参数标记，而 DeepSeek 原生 Responses 工具调用没有声明该标记；这是源码与实际无任务执行行为一致的兼容性推断，并非脚本采集到该字段的直接证据。v1 路径已验证真实创建、目标一致的终态等待以及子线程文件操作。

WebSocket 与 Responses hosted search 不在此集成范围内；后者由上游 DeepSeek Responses API 当前能力决定。Harness 的原生搜索使用 Anthropic Messages 路径单独验证。

`suite` 运行 CLI 可直接覆盖的聊天、推理、技能与文件工具、子代理、多轮和取消阶段。技能与文件工具、子代理是两个独立阶段，避免一个能力掩盖另一个能力的结果。子代理、`suite` 和 `all` 会自动启用本地流式 Responses 元数据观察器；它只保留工具 schema、固定结果类别、布尔关联和调用 ID 哈希。`all` 还通过 Codex app-server 的 `turn/start` JSON-RPC 请求设置 `collaborationMode.mode=plan`，并显式提供该版本要求的 `<proposed_plan>...</proposed_plan>` Plan preset 指令。判定要求唯一完成的 `plan` 项包含随机标记、同一 turn 完成、没有执行工具且工作区未改变。只有 `all` 的全部阶段及网关结果检查通过时，报告中的 `full_feature_acceptance` 才为 `true`。

示例使用独立报告路径；模型测试会产生真实上游调用：

```powershell
python scripts/codex-check.py --phase all `
  --gateway-base http://127.0.0.1:8765 `
  --admin-base http://127.0.0.1:8766 `
  --report .local/codex-all.json
```

测试要求开始时网关没有活动请求。取消阶段只终止脚本自己启动的 Codex 子进程；脚本不会批量终止 `codex.exe`、PowerShell 或其他用户进程。
