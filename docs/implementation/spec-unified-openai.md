---
title: Unified OpenAI configuration and discovery
type: feature
created: 2026-09-17
status: in-review
baseline_commit: 0d703d5
review_loop_iteration: 0
context: []
---

<frozen-after-approval reason="User authorized technical planning followed by GPT-5.6 Sol high subagent implementation">

## Intent

Expose one OpenAI service configuration covering Chat Completions and Responses. Automatically identify incoming standard resource paths and discover upstream path availability without asking ordinary users to choose a protocol. Preserve native passthrough and Anthropic operation.

## Boundaries & Constraints

Always: one OpenAI base/key/local SDK URL; native bodies and SSE; PC TLS through ESP32 only; four shared slots; bounded memory, cancellation, no request replay. Preserve existing private research, credentials and running user configuration. All implementation uses GPT-5.6 Sol high subagents.

Ask First: protocol translation, removal of working legacy credentials, replacement of global IDE settings, or a new general internet proxy.

Never: retry a client generation on another path; probe with a generation POST; infer Responses support from model lists; equate authentication/network errors with unsupported; follow probe redirects or change origin. No firmware or WebSocket changes.

## I/O & Edge-Case Matrix

| Situation | Expected behavior |
|---|---|
| Unified OpenAI configured | Both standard API families available through one key; select by incoming path |
| Root base / explicit versioned base | Preserve current root Chat `/v1/chat/completions`, root Responses `/responses`; `/v1` base joins both without duplication |
| Upstream advertises another path | At most two same-origin candidates, preserving preceding path prefixes; switch only with decisive evidence before a later request |
| Ambiguous OPTIONS / auth / network failure | Retain deterministic configured route and distinguish unknown/auth/network/rate/upstream errors |
| Actual generation fails | Preserve upstream result; zero fallback/replay within that request |
| Old split settings conflict | Preserve old Responses route/key until explicit migration; show a warning within the single OpenAI card |
| Configuration/key changes during discovery | Cancel or discard stale result; never install it for the new configuration |
| Four active requests / maintenance | Probe cannot exceed capacity or bypass pause; no unbounded waiters |

</frozen-after-approval>

## Code Map

- `internal/config/config.go`: canonical settings, migration detection, schema and atomic persistence.
- `internal/gateway/{routing,gateway}.go`, new discovery file: unified selection, bounded probes and passive observations.
- `internal/admin/server.go`, `openapi.json`, `cmd/uart2llm/main.go`: management contracts and credential aliases.
- `web/src/{model,pages,main}.tsx` / `model.ts`: unified card, migration notice, discovery and grouped telemetry.
- `scripts/`, `integrations/`, documentation: existing client fixtures and user guidance.

## Tasks & Acceptance

- [x] Backend: unify settings/credential selection, safely load legacy files, expose migration and discovery API, and retain compatibility aliases.
- [x] Tests: migration matrix, probe classification/bounds/cache invalidation, exact paths, four-slot admission and single-send generation using existing TLS/tunnel fixtures.
- [x] UI: one OpenAI card, one Anthropic card, coherent save/migration/discovery state and grouped OpenAI statistics with resource details. Automated checks pass; browser visual QA remains blocked.
- [x] Integration: update CLI/OpenAPI/docs/fixtures, build embedded single EXE, run regressions and actual Harness/Codex matrix.
- [ ] Independently review; record development, test evidence and runtime restoration. Do not declare complete when required checks are blocked.

Given one saved OpenAI configuration, when Chat and Responses clients connect, then both use the same configured credential and the matching native resource path without protocol selection.
Given a legacy distinct Responses configuration, when upgraded, then its working route is retained and an explicit unified migration choice appears; a failed migration does not silently discard its credential.
Given ambiguous probe responses or failed authentication, when discovery completes, then the UI does not claim verified generation support or replay any real request.
Given a probe plus client load, when capacity reaches four, then active upstream TCP connections never exceed four and maintenance retains its admission barrier.
Given frozen source and installed clients, when acceptance runs, then actual tools, skill, subagent, Plan, cancellation and Harness search establish success; reports retain failed attempts and limitations.

## Design Notes

`upstream_url` stays canonical. Add `openai_unified` and a restricted internal credential-slot reference (existing `upstream-key` or `responses-key`; no arbitrary secret name). New/default configurations are unified. Legacy disabled Responses or identical base with shared key unify automatically. Conflicting enabled settings stay in legacy mode internally; deprecated Responses fields are not ordinary editable settings. Explicit migration atomically selects a base plus an existing credential reference in config; do not copy or delete secrets unnecessarily. User-entered key replacement keeps accurate partial-save reporting. Anthropic shared credentials mean the currently selected OpenAI credential; explain that migration can affect shared consumers.

Management contracts: `GET /admin/v1/openai/discovery` returns bounded cached state; `POST` requests a bounded refresh. `POST /admin/v1/openai/migrate` accepts a fixed source (`openai` or `responses`) and validates the selected existing settings/credential before atomic commit. Normal unified saves use the single card; legacy mode must be explicitly resolved. Credential/model APIs accept `openai`; old `chat` and `responses` names remain compatibility aliases in unified mode. Backend wire-format metrics remain stable; default UI groups them under OpenAI with expandable details, deriving rates from summed counts.

Discovery uses OPTIONS only, plus passive success/error evidence from the single actual request. Candidates are the entered base and its trailing `/v1` alternate; preserve other prefixes and never escape origin. An OPTIONS success with `Allow: POST` is only advertised availability, not verified generation. Verify from actual successful generation. Do not switch when both candidates are equally plausible, on generic HTML/errors, or only because OPTIONS is rejected. A route change requires explicit evidence that the current path is unsupported and the alternative is advertised. Never convert between APIs.

Use a bounded single-flight probe round, fresh non-retrying transports, no redirects, at most one shared slot, bounded response reads and deadlines (maximum 20 seconds per round, 5 seconds per operation). Prefer idle opportunity and no automatic polling loop. Cache at most the current configuration/credential identity with a short TTL; stale results cannot overwrite current state. First-use/background discovery must not consume or buffer client request bodies. Public state excludes secrets, fingerprints, response bodies and raw errors. Expose fixed status categories, timestamps and selected paths; leave unsupported subresources unverified.

## Verification

Run Go test/vet and relevant race checks, Web tests/build, Python fixture regression, source scan and native build if changed. Use isolated candidate ports/data for actual COM4 testing, preserve original credentials privately, run the existing Harness required stages and frozen Codex `all`, then restore the original runtime. Record application-control blocks honestly rather than changing system policy. No remote push or release in this task.

## Spec Change Log

- Supersedes the previous independent OpenAI Responses configuration/UI, while retaining its native wire-format and no-replay contract.
- Optional clarification offered; proceeding with the stated full discovery scope under the user's authorization to plan then implement.
- Review clarification: preempting a scheduled/background probe must leave it eligible at a later idle opportunity; only a completed round consumes the per-identity automatic attempt. Client cancellation must not install a partial probe result or erase prior evidence. UI probe deadline must exceed the server's bounded round by enough time to receive its response. Successful native non-streaming Chat completion also provides verification evidence. Preserve strict no-replay and four-slot limits while fixing these cases.
