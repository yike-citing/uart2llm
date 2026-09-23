---
title: Native Anthropic and Responses through ESP32
type: feature
created: 2026-09-17
status: in-review
baseline_commit: 81dd2d7
review_loop_iteration: 0
context: []
---

<frozen-after-approval reason="Scope approved in conversation; user requested Sol high subagent implementation">

## Intent

Add native Anthropic and OpenAI Responses HTTP/SSE forwarding to the existing offline Windows gateway. Validate real DeepSeek Harness and Codex operation through ESP32; implementation alone is not completion.

## Boundaries & Constraints

Always: TLS and credentials stay on the PC; DNS/TCP uses the ESP32 dialer only. Preserve payloads, query parameters, unknown fields, native errors and SSE events. Share four admission slots with existing APIs, bounded buffering, cancellation and no automatic replay. Preserve old configuration and private research/runtime data. Use GPT-5.6 Sol high implementation subagents.

Ask First: scope expansion to protocol conversion, general network proxy or replacement of user-wide IDE configuration. Existing approval covers isolated integration configuration and scheduled test runtime/device handoff.

Never: translate protocols, fabricate upstream capabilities/usage/search results, store conversation history, implement WebSocket, Anthropic Batches/cloud Skills management or arbitrary web fetching in this change. No firmware change anticipated.

## I/O & Edge-Case Matrix

| Scenario | Input/state | Expected behavior | Error handling |
|---|---|---|---|
| Existing installation | Legacy config/credential | Chat/files/models/jobs unchanged | No implicit new protocol enablement |
| New protocol | Enabled route and configured key | Native HTTP/SSE via device | Native upstream status/body |
| Auth conflict | Bearer and x-api-key disagree | Reject locally | Neither credential forwarded |
| Saturation | Four active requests | Fifth returns 503 immediately | Retry-After; no queue/replay |
| Interrupted stream | Serial loss, cancellation, SSE error | Release capacity, preserve error semantics | No fake completion; failure observable |
| Unsupported upstream feature | Compact/count/search/storage unsupported | Report upstream limitation | Never claim end-to-end pass |

</frozen-after-approval>

## Code Map

- `internal/gateway/`: routes, authentication, device transport, SSE observations and integration fixtures.
- `internal/config/`, `internal/admin/`, `cmd/uart2llm/`: configuration, schema, credentials, CLI and API wiring.
- `web/src/`, `native/src/`: settings, onboarding, dashboard and management access.
- `scripts/`, `integrations/deepseek-harness/`: regression drivers and isolated client integration.

## Tasks & Acceptance

- [x] Backend: implement method/path registry, independent protocol configuration and native credential replacement.
- [x] Telemetry: bounded protocol observers; cumulative usage counted once; stream failure/incomplete distinguished.
- [x] Interfaces: protocol settings, validation, local connection examples, CLI/admin schema and dashboard.
- [ ] Tests: deterministic protocol and tunnel cases, old-suite regression, real-model and client acceptance.
- [x] Review, build single EXE, document development and test evidence; specified client matrix passed.

Current gate: the frozen Codex seven-phase `all` and required Harness matrix passed. Final Go tests for `cmd/link-bench` and `internal/admin`, plus final race reruns, remain blocked by Windows Application Control. Keep this spec `in-review`; historical passes are not final regression passes.

Given an old configuration, when the new daemon starts, then prior API behavior remains available without reconfiguration.
Given native protocol requests, when sent through the gateway, then upstream receives equivalent bytes/headers except explicit routing/auth sanitation.
Given fragmented, oversized or unknown SSE events, when forwarded, then output remains unchanged and observation memory bounded.
Given isolated Harness and Codex sessions, when the approved task matrix runs, then actual tools/files/events establish success, not model claims.
Given any required client test is failed or unavailable, when reporting status, then this feature remains incomplete with concrete evidence.

## Design Notes

### Configuration contract

Keep `upstream_url` and `upstream-key` as Chat defaults. Add flat host fields:
`responses_enabled`, `responses_url`, `responses_key_source`, `anthropic_enabled`, `anthropic_url`, `anthropic_key_source`.
New protocols default disabled; URL empty; key source `shared`. Allowed key sources: `shared` or `dedicated`; dedicated credential names are `responses-key` and `anthropic-key`. Enabled protocols require a valid HTTPS URL. Key material never enters config or state.

New URL fields mean the EXACT API namespace base, without a resource name. Responses joins `/responses` onto it: DeepSeek `https://api.deepseek.com`, OpenAI `https://api.openai.com/v1`. Anthropic joins `/messages`: DeepSeek `https://api.deepseek.com/anthropic/v1`, official `https://api.anthropic.com/v1`. Preserve existing Chat URL rules; no provider hostname guessing. Snapshot route/config once per request.

### Routes and credentials

Responses: POST `/v1/responses`, `/v1/responses/compact`, `/v1/responses/input_tokens`; GET/DELETE `/v1/responses/{id}`; POST `/{id}/cancel`; GET `/{id}/input_items`.
Anthropic canonical prefix `/anthropic/v1`: POST `/messages` and `/messages/count_tokens`; GET `/models` and `/models/{id}`; POST/GET `/files`, GET/DELETE `/files/{id}`, GET `/files/{id}/content`. Alias ONLY `/v1/messages` and `/v1/messages/count_tokens`. Unsupported methods/resources rejected explicitly.

OpenAI paths accept local Bearer; Anthropic accepts local Bearer or x-api-key; when both present both must authenticate. Strip both incoming auth forms before injecting provider credential (Bearer for Responses, x-api-key for Anthropic). Preserve anthropic-version/beta and end-to-end headers, sanitize proxy/cookie credentials. Local Anthropic failures use Anthropic error envelope; upstream errors unchanged.

Admin `POST /credentials` accepts optional `protocol` (`chat`, `responses`, `anthropic`, default chat) plus existing `upstream_key`. `/config.secrets` adds `responses_key_set`, `anthropic_key_set` for dedicated slots. `GET /models?protocol=` selects a fixed configured protocol only; no arbitrary target. CLI adds `credentials set-upstream --protocol NAME` with stdin only. `/capabilities` separates implemented routes/enabled configuration from unverified upstream support.

### Observations and UI

Keep legacy aggregate fields; add bounded fixed-key `protocols` statistics for chat/responses/anthropic. Account only generating operations as LLM usage; model lists/files/token-count probes are not generations. Parse Responses nested final response usage and terminal status; merge Anthropic message_start/message_delta cumulative usage without summing chunks. Distinguish fresh input, cache read/write, output and reasoning subsets; absent values remain unknown. SSE errors and incomplete results cannot count as normal success. Preserve all forwarded bytes even when observation limits are exceeded.

Settings use three protocol cards, explicit enable switch, namespace URL, shared/dedicated key selector, password input and saved status. Provide presets, explanatory URL examples and separate model-list checks. Codex uses Responses over HTTP/SSE; Harness chat and native search use their respective local endpoints. Do not silently alter client retry/model metadata or global defaults.

## Verification

Run Go tests/vet, Web tests/build, Python regression and Harness scheduler tests. Add deterministic real-TLS-over-tunnel cases for both new protocols and mixed four-slot load. Actual COM4 test runtime is coordinated by root; credentials read privately, reports redact secrets/bodies. Live acceptance covers multi-turn, SSE, reasoning, actual file/tool changes, skill, plan, subagent and cancellation; Harness native search is a required empirical check. Codex hosted search unsupported by DeepSeek and arbitrary web_fetch are explicitly outside approved HTTP protocol scope, not reported as passes. Record installed client/model versions, per-test result, evidence and restrictions. Test credentials and model calls must never use desktop network fallback.

## Spec Change Log

- Scope approved by user before this technical breakdown; no new scope approvals required.
- Implementation and two independent backend/UI reviews completed. Actual client acceptance remains a separate gate; see the dated development report.
- Installed Codex uses app-server `collaborationMode=plan` for actual Plan mode. Acceptance uses that native contract, not a removed planning-tool name.

## Suggested Review Order

**Routing and transport**

- 明确协议边界、操作和旧接口兼容行为。
  [routing.go:26](../../internal/gateway/routing.go#L26)
- 共用设备通道和容量，替换凭据并保留原生响应。
  [gateway.go:121](../../internal/gateway/gateway.go#L121)
- 检查流结束、取消及用量分类，避免把未知结果算成功。
  [statistics.go:1](../../internal/gateway/statistics.go#L1)

**Configuration and user experience**

- 新协议默认关闭，配置命名空间与密钥来源分离。
  [config.go:16](../../internal/config/config.go#L16)
- 管理接口复用实际网关，模型检查不绕过容量限制。
  [server.go:295](../../internal/admin/server.go#L295)
- 设置卡片与看板按协议显示就绪状态及用量。
  [pages.tsx:1](../../web/src/pages.tsx#L1)

**Verification and evidence**

- 原生请求经过真实 TLS 和帧隧道的可控上游验证。
  [native_protocols_test.go:1](../../internal/gateway/native_protocols_test.go#L1)
- 客户端用实际工具、文件和事件判定，保留失败证据。
  [codex-check.py:1](../../scripts/codex-check.py#L1)
- 最终结论以此报告为准，未通过项不能标记完成。
  [测试报告](../development/2026-09-17-native-protocols-test-report.md)
