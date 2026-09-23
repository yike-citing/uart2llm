# S4 provider and public model completion

本批完成供应商原生协议、公开模型目录和管理快照的后端契约。`config.Provider.protocol` 支持 `openai` 和 `anthropic`，省略值继续按 OpenAI 解释。OpenAI Chat 与 Responses 共用同一声明；Anthropic 请求保持原生 `/messages` 和 `/messages/count_tokens` 外壳、`x-api-key` 及 `anthropic-version: 2023-06-01`，不做跨协议格式转换或失败重放。

`model_mappings == nil` 仍表示旧单上游兼容模式。显式空数组是权威空目录：公开模型列表为空，带模型的生成和 token 查询返回 `model_not_found`，不会回退到旧上游。启用映射按请求协议过滤，公开别名（包括含 `/` 的别名）用于客户端选择；请求转发前仅把请求体中的 `model` 改为源名，响应和 SSE 字节保持上游原样。公开别名模型的单资源 GET 返回对应协议外壳；映射模式下其余单资源写操作明确拒绝，文件、任务和既有 response ID 仍使用默认 legacy 服务。

目录刷新由 `POST /admin/v1/provider-models` 完成。OpenAI 目录接受 `/models`，仅在明确 404 时尝试 `/v1/models`。Anthropic 使用原生分页游标，整个发现受 20 秒、1 MiB 和 4096 项限制；任意页失败或游标循环都不提交部分默认映射。Merge 保留手工别名、禁用行和源映射，新增冲突别名使用 `provider/model`。

命名 OpenAI 供应商的能力探测使用独立的 provider-id/base URL/credential/revision 身份缓存，最多保留 8 个当前任务；保存目录后以短延迟后台执行有界安全 OPTIONS，使用供应商自定义非机密 headers，取消旧 revision 后回收连接。它不发送生成探测、不因生成失败跨地址重放，也不把 `/v1/models` 成功推断为所有 API 家族可用；正常请求可抢占探测的单一路径 admission。

`GET /admin/v1/providers` 与 `GET /admin/v1/config` 的 `provider_catalog` 返回同一快照：`providers`（`credential_set`、`protocol`、`source/config_source`、本地 `configured`/`ready`、`enabled_mapping_count`）、`model_mappings`、`revision`、`mode`（`legacy` 或 `mapped`）以及只读 `legacy_providers`。`configured` 表示地址为 HTTPS 且本地凭据已设置；`ready` 还要求供应商启用，并在 mapped 模式至少有一条启用映射。二者都不代表上游网络探测已验证。legacy 视图保留默认 OpenAI、Anthropic，以及存在时的独立 Responses 服务，不迁移密钥或覆盖命名供应商。

统计补丁将最终带 usage 的 Chat/Anthropic 终止事件视为结算事件，同时保留同一事件的文本估算用于实时输出速率，避免最终 usage 突增伪装成实时速度。未知活跃流与已有可观测流并发时，速率继续报告已知贡献并设置 `output_rate_partial=true`；只有无任何可观测贡献的未知活跃流才报告 `unavailable`。

## 接口给 UI

- `GET /admin/v1/providers`：读取供应商目录、凭据设置状态、协议、映射和 revision。
- `PUT /admin/v1/providers`：原子替换供应商；可同时提交 `model_mappings`，空数组具有权威语义。
- `PUT /admin/v1/model-mappings`：原子替换映射并保留手工别名。
- `POST /admin/v1/provider-models`：按 provider id 和可选 revision 刷新目录并 Merge 默认映射。
- `GET /admin/v1/config`：在既有脱敏配置中读取同一 `provider_catalog` 快照。

快照的 `revision` 同时用于写入 CAS 和目录刷新：刷新开始时提交可选 revision，完整目录获取后只有 revision 未改变才 Merge；冲突返回 409，分页失败返回 502 且不提交部分映射。

验证记录：`go test ./internal/config ./internal/admin -count=1` 通过（admin 1.767s，config 0.130s）；此前允许执行的 Gateway 定向命令通过：`TestNamedProviderDiscoveryKeepsResponsesSuffix`、`TestProviderDiscoveryIdentityIncludesHeadersAndRevision`、`TestProviderDiscoveryPreemptionCoalescesCloseBarrier`、`TestNamedProviderIgnoresLegacyDiscoveryAlternate`（3.020s）。`go vet ./internal/gateway ./internal/admin ./internal/config ./cmd/uart2llm` 通过。随后补充的源码回归 fixture（双 TLS 供应商隔离与缓存路径、500 不重放、空/禁用 HTTP、SSE 原字节、Anthropic 分页失败/cursor loop、8 项替换）只完成 gofmt/diff 检查，未执行；Gateway 全量测试仍受 Windows Application Control 约束，不能据此宣称完整回归通过。
