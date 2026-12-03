# P0 开发与交叉验证记录

日期：2026-10-23。基线 `bac9f1f320c5fc5954d75404474b3af189726ac1`。开发分支 `codex/model-aggregation-p0`。

本文件跟踪实际结果；尚未执行的检查不能据此声明通过。目标与接口分别见 `spec-model-aggregation-p0.md`、`model-aggregation-p0-contract.md`。

## 实现分工

所有实现子代理均配置为 `gpt-6.1-sol`、`high`。各模块直接在共享工作区操作不重叠文件，禁止修改其他代理未完成改动。

| 模块 | 代理 | 状态 |
|---|---|---|
| 工具链/基线 | Russell | 已完成，详见下方基线 |
| A 目录/配置模型 | Lorentz | 已完成；config/catalog测试与vet通过 |
| B 请求账本 | Rawls / Boole | 已完成；独立发现已修复并复测，usage包通过 |
| C 客户端配置引擎 | Linnaeus + Maxwell + Boyle | 已完成；Manager/storage、解析补丁、适配器及恢复边界测试通过 |
| D 网关集成 | Volta → Wegener | 已完成；协议、认证、账本、取消和不重放回归通过 |
| E API/启动装配 | Archimedes | 已完成；实现、查询、OpenAPI、启动/关闭装配通过 |
| F Web流程 | Mill | 已完成；独立发现已修复，Web、TS、构建通过 |

## 交叉检查与实际结果

基线（改动前）已通过 Go 测试、vet、Web 145 项测试、TypeScript 检查、生产构建及调度器 11 项测试。Go 1.27.1、Node 24.18.0、npm 11.16.0；并非 CI 的精确 Go 版本。为避免写入真实系统凭据，跳过既有 `TestWindowsCredentialRoundTrip`。隔离环境、命令与日志位于本地忽略目录 `.local/p0-baseline.md`、`.local/p0-baseline/`；基线通过不代表本轮改动已通过。

| 检查角度 | 独立检查内容 | 结果 |
|---|---|---|
| 路由/API | 两服务商同名模型、三协议、认证双头、容量、取消、不重放、revision；补充已认证方法拒绝结算 | 通过；真实 TLS httptest 上游只收到指定的一次请求，新增拒绝结算回归通过 |
| 账本/数据 | 明细与分组对账、时间边界、缺usage、重启/损坏、分页上限、过期/截断 | 通过；usage 包及网关账本回归通过，缺失 usage 保持未知，损坏快照不覆盖 |
| 配置/恢复 | 保留无关字段、脱敏、冲突、只读、部分写失败、多文件恢复、解除绑定、token 生命周期 | 通过；补充后仅 active 绑定可认证，error/drifted 绑定保持未授权 |
| Web/契约 | 候选勾选发布、能力编辑、计划失效、错误/空态、筛选分页、TS/API 字段一致 | 通过；9 个测试文件 203/203，TypeScript 与生产构建通过 |
| 规格盲审 | 独立检查目标与实现差距，不预先暗示实现者结论 | 通过；发现的账本入口、绑定状态和客户端可用性问题已修复或记录边界 |

## 集成门槛

- Go 模块测试、全量测试、vet：通过；`go test -mod=readonly -count=1 -skip '^TestWindowsCredentialRoundTrip$' -timeout 5m ./...`，`go vet -mod=readonly ./...`。
- Web 测试、类型检查与生产构建：通过；9 个测试文件 203/203，`npm run build` 通过，产物引用 `index-BPIjk1zf.js` 与 `index-CHfnw6Ak.css`。
- Windows x64、CGO=0 Agent 编译：通过；`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -mod=readonly -trimpath -ldflags '-s -w'` 生成 `dist/release/uart2llm-agent-windows-x64.exe`。
- 本地 UI 检查：浏览器在合成 HTTP 夹具中完成 Codex 模型选择、脱敏预览、应用、409 冲突、恢复、统计缺失/零用量、第二页与保存异常展示。观察到对应状态变化；此项不是实际 Go 后端或客户端 E2E。
- 源码链接与敏感模式检查：通过；`scripts/check-source.py` 检查 327 个 allowlisted 源文件，无错误；`git diff --check` 退出码为 0。
- 真实 ESP32/断网出口/实际客户端会话：本轮自动测试不覆盖，保留明确人工验收边界。

## 问题闭环

实现问题与独立发现按“复现 → 原模块修复 → 独立复测”记录；未解决的重要问题不得标记为完成。

- Web 独立代理 Locke 新增 19 项交叉测试，发现“应用请求无响应导致客户端卡片永久 busy”：18通过、1失败。已交回 Mill 修复有界等待及不确定结果提示，禁止自动重放。独立报告与合成浏览器夹具位于 `.local/p0-ui-qa/`；夹具 23 项冒烟通过，不能据此宣称实际后端 E2E。
- Mill 修复后原独立测试19/19通过，交叉测试文件未改；最终全量203项通过。plan/apply/restore及后续检测各限时10秒，无自动重放；两阶段均挂起时约20秒结束等待。真实身份 unknown 保留原值，仅空分组键显示未知归属。
- Boole 独立发现合法 unknown 身份与缺失归属合并，以及记录/Token 的歧义 JSON 被宽松读取后覆盖损坏文件。Rawls 修复实现，Boole 按修订契约调整空键矩阵并保留失败复现；完整usage包34项顶层测试通过（8.570秒）。
- 独立网关审查发现已认证但方法/路径拒绝请求未进入账本；已将观测与账本初始化移到认证之后、早期拒绝之前，并新增 `TestP0RouteCrossAuthenticatedMethodRejectionIsSettled`，全量网关测试通过。
- 独立客户端审查发现 `error/drifted` 绑定仍可认证；`ResolveToken` 现仅接受 `active`，故障恢复测试断言已同步，clientconfig 包通过。客户端 `Available` 现要求配置目录实际存在，避免把仅检测到 CLI 的状态误报为可操作。
- Chandrasekhar 负责代码盲审，Newton 负责客户端恢复边界，Nash 对照规格验收；Popper 独立验证TLS测试上游和真实临时客户端绑定闭环。均为gpt-6.1-sol/high，报告完成前不标记通过。

## 验收边界

浏览器验证使用合成 HTTP 夹具，只证明页面交互、超时释放 busy、错误提示和统计展示；不证明真实后端、真实客户端或串口链路 E2E。真实 Codex/Claude 启动、真实用户配置目录、Windows 系统凭据、ESP32 硬件、断网出口、设备重启和长时间负载仍未执行，不能据本记录宣称这些环境已验收。`TestWindowsCredentialRoundTrip` 因会写入系统凭据管理器继续跳过。
