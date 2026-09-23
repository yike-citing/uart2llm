# Dashboard statistics backend completion

日期：2026-09-21

本阶段完成统计后端的边界实现：

- `today`/`month` 查询接受 IANA `timezone`（兼容 `tz`），自然日/月边界在该时区计算后以 UTC 返回；`24h`/`7d` 仍为滚动窗口。月边界为本地时间时，服务端保留 32 天环形分钟桶以覆盖 DST，`custom` 仍限制 31 天。
- 生命周期计数和 32 天稀疏分钟桶保存到配置目录 `statistics.json`。每 5 秒后台原子写入，退出时 flush；快照限制 32 MiB，写入前 `Sync`，替换失败保留旧文件。损坏或未知版本会报告 `persistence_error` 并阻止自动覆盖。
- SSE 每秒重新取 gateway `Statistics()`，事件中的 `llm_sampled_at` 独立于设备快照的 `sampled_at`，慢设备 RPC 不会冻结统计采样。
- 活跃流输出速率单独暴露 `output_tokens_per_second`、`output_rate_basis`、`output_rate_estimated` 和 5 秒窗口。供应商中间 usage 使用精确 delta；缺少中间 usage 时只对识别到的文本、推理文本和工具参数增量使用明确标记的 UTF-8/CJK 启发式。估算不会进入任何累计或选定期间 token 桶，最终供应商 usage 仍只结算一次。
- 选定期间桶增加完成/成功/失败/未知/取消/拒绝计数，供管理界面范围卡片使用；API 始终保留原始 token 计数，M/B 展示由界面格式化。

已执行通过：`go test ./internal/gateway` 和 `go test ./internal/admin` 曾在 Go 1.24 工具链上通过，`go vet ./internal/gateway ./internal/admin ./cmd/uart2llm` 在本次修复后通过。新增测试覆盖 timezone/DST 边界、UTF-8/CJK、Responses/Anthropic reasoning 增量、真实 SSE usageBody 结算、缺终态未知结果、持久化重启恢复和损坏文件阻断。被阻止：后续强制 `go test ./internal/gateway -count=1` 及 `go test ./cmd/uart2llm -count=1` 被本机 Windows Application Control 阻止执行临时测试二进制；未绕过或重复改变路径，缓存运行只作为先前编译证据。未切换或重启运行中的后台；未修改 web、firmware、provider routing 或 `research/`。

统计持久化是有界的，周期写入存在最多约 5 秒的崩溃丢失窗口；未报告 usage 的请求仍显示为未知，不按 SSE 事件数推算 token。

Responses `response.reasoning_text.delta` 与 Anthropic `delta.thinking` 仅作为可见增量启发式速率来源，签名、加密内容和隐藏计费 token 不纳入估算。协议字段参考 [OpenAI Responses streaming events](https://developers.openai.com/api/reference/resources/responses/streaming-events) 与 [Anthropic streaming](https://platform.claude.com/docs/en/build-with-claude/streaming)。
