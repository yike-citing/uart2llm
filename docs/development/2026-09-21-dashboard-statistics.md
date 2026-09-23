# 2026-09-21 统计面板与多供应商配置开发记录

> 后续审查修正：本记录保留当时的构建与冒烟结果，不代表功能完整验收。后续发现统计窗口、供应商凭据与映射工作流等缺陷，详见[审查与修正记录](2026-09-21-dashboard-review.md)。CPU/温度只有界面占位和不可用状态，固件采样尚未实现；旧单上游的自动兼容映射视图也尚未完成。

## 目标

完善总览页的用量统计、ESP32 设备遥测、电脑与 4G 链路状态，并增加多供应商上游和下游模型映射。界面保持本地免登录管理方式，不把 API key 回显到页面或日志。

## 已实现

- `/metrics` 支持实时、今日、24 小时、7 天、本月和自定义时间范围，并按分钟、小时或天返回有界时间桶；总 Token 显示为 M/B，实时 Token/s 使用服务端滑动窗口计算。
- 总览新增请求/Token 趋势图、时间范围选择、请求/Token/速率摘要，以及 ESP32 CPU 负载、内部空闲内存、PSRAM 空闲、芯片温度和 4G 状态卡片。固件未提供的遥测显示“未提供”，不会伪造 0。
- 左下状态区域显示电脑链路（Native USB、UART 或 SPI）和 4G 在线/降级/断开状态。只有连接、上行选择和 `ip_ready` 同时成立时才显示 4G 在线。
- 管理 API 增加 Providers、Model mappings 和 provider credential 写入接口；服务商凭据只写入 Windows 凭据存储，接口响应仅返回设置状态。网关按下游模型映射到源服务商和源模型，保留原始流式响应语义，并兼容单上游配置。
- 设置页增加服务商与模型映射编辑卡、凭据设置输入和状态提示；总览采用响应式双列/单列卡片布局，窄窗口下自动折叠为单列。

## 验证

- `npm.cmd --prefix web test -- --run`：3 个测试文件，111/111 通过。
- `npm.cmd --prefix web run build`：TypeScript 检查和 Vite 生产构建通过。
- `go test ./internal/config ./internal/gateway ./internal/admin ./cmd/uart2llm`：通过。
- `go vet ./internal/config ./internal/gateway ./internal/admin ./cmd/uart2llm`：通过。
- `go build -o dist/dashboard-check/uart2llm-agent-windows-x64.exe ./cmd/uart2llm`：通过，生成 Windows agent 可执行文件。
- `scripts/build-ui.ps1 -SkipInstall` 后重新编译：新总览页已嵌入 `internal/ui/assets`，agent 不依赖运行时网络或外部 Web 资源。
- `scripts/check-source.py`：allowlist 内 295 个源文件扫描通过。
- `git diff --check`：代码差异无空白错误；仅保留换行格式提示。
- 本地新 agent 冒烟：`POST /admin/v1/session`、`GET /state`、`GET /metrics?period=live&bucket=minute`、`GET /providers` 和 OpenAPI 均返回 200；嵌入的 JS/CSS 资源均返回 200。
- 真实上游验证：通过本地 `/v1/models` 获取 2 个模型；非流式 Chat Completions 返回 200、`stop` 和 usage；SSE 返回 200、`text/event-stream`、11 个 data 事件、`[DONE]` 和 usage。随后 `/metrics` 观测到 2 次请求、30 个 Token 和 `tokens_per_second=0.5`。
- 当前开发板状态确认：内部内存和 PSRAM 遥测有效；CPU 与芯片温度由固件明确标记 `valid:false`/`not_provided_by_firmware`，页面应显示“未提供”，没有伪造数值。

全量 `go test ./...` 的业务包均通过，但 Windows Application Control 阻止 Go 临时目录中的 `link-bench.test.exe` 和 `tray.test.exe` 启动，因此这两个测试包无法在当前机器完成执行。该环境限制不改变已通过的定向测试结果。

## 已知限制

当前开发板固件如果尚未上报 CPU、PSRAM 或芯片温度字段，页面会明确显示不可用；需要后续固件遥测版本提供对应字段后才显示实时值。4G 状态目前完成协议与 UI 判定，仍需连接实际 PPP/RNDIS 模块做硬件联调。
