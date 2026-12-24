# 补充说明：命令行 (CLI) 与本地 HTTP 接口参考

> **提示**：日常桌面使用全部操作均可在双击启动的 **Web 控制台 v2（`http://localhost:8766`）** 中纯鼠标完成。本文档作为**补充说明**，主要面向需要在服务器后台无界面运行、编写自动化脚本或开发第三方扩展的用户。

---

## 一、命令行（CLI）使用补充

Windows 发行目录（`dist\release\`）同时提供两个可执行文件：
- **`uart2llm-agent-windows-x64.exe`**：无黑框托盘桌面程序（`WINDOWS_GUI`），日常请直接双击它；
- **`uart2llm-cli.exe`**：带标准控制台输出的命令行工具（`WINDOWS_CUI`），请在 PowerShell / 终端中使用它执行下列命令。

数据默认保存在 `%APPDATA%\uart2llm`，可通过设置环境变量 `UART2LLM_DATA_DIR` 指定独立隔离目录。

| 命令 | 说明 |
| :--- | :--- |
| `uart2llm-agent-windows-x64.exe`（双击无参数） | 以桌面托盘模式后台启动服务，并自动用浏览器打开控制台首页 |
| `.\uart2llm-cli.exe init` | 初始化配置目录与本机随机 API / 管理令牌 |
| `.\uart2llm-cli.exe serve` / `start` / `stop` | 前台输出日志运行 / 后台无窗启动守护 / 优雅停止服务 |
| `.\uart2llm-cli.exe status` / `ports` | 输出 JSON 格式设备状态或列出当前可用串口端口 |
| `.\uart2llm-cli.exe connect --port COM4 --baud 115200` | 命令连接指定 COM 口并自动执行加密绑定 / 认领协商 |
| `.\uart2llm-cli.exe pair <pairing.json>` | （仅企业锁板场景）提交预置配对文件手动验证 |
| `.\uart2llm-cli.exe token api\|admin` | 查看本机网关调用令牌（API）或脚本管理令牌（Admin） |
| `.\uart2llm-cli.exe firmware <uart2llm.bin>` | 经串口通道推送 OTA 固件更新并重启开发板 |
| `.\uart2llm-cli.exe admin <METHOD> <PATH> [json]` | 调用本机管理接口（自动补全 `/admin/v1` 前缀，兼容 `/state` 与 `/admin/v1/state`，例如 `admin GET /state` 或 `admin GET "/usage/facets?start=2026-12-01T00:00:00Z&end=2026-12-24T00:00:00Z"`） |

---

## 二、本地大模型网关 HTTP API（默认 `http://localhost:8765`）

数据面强制仅允许绑定本地回环地址（`localhost` / `127.0.0.1` / `[::1]`），支持下列标准协议端点：

- **鉴权方式**：OpenAI 接口携带 `Authorization: Bearer <token>`；Anthropic 接口携带 `x-api-key: <token>` 或 Bearer Token（可使用全局本机令牌或某客户端专属绑定令牌）。
- **OpenAI Chat**：`POST /v1/chat/completions`、`GET /v1/models`、`GET /v1/models/{id}`。
- **OpenAI Responses**：`POST /v1/responses`、`POST /v1/responses/compact`、`POST /v1/responses/input_tokens`、`GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel`、`GET /v1/responses/{id}/input_items`。
- **Anthropic Messages（原生与 OpenAI 自动桥接）**：`POST /anthropic/v1/messages`（及别名 `POST /v1/messages`）、`POST /anthropic/v1/messages/count_tokens`、`GET /anthropic/v1/models`、`GET/POST /anthropic/v1/files` 等。

常见返回码：`401` 本地令牌错误、`404` 模型未发布/未启用、`502` 串口或远端建链失败、`503` 网关处于暂停/维护/排队满载、`504` 上游响应超时。

---

## 三、管理控制面 HTTP API（默认 `http://localhost:8766/admin/v1`）

### 鉴权模式
管理控制面强制要求鉴权与同源校验（`Origin` / `Sec-Fetch-Site` 与本机回环 `Host`）：
- **托盘一键启动票据（推荐，免输命令）**：桌面托盘启动时生成一次性随机 `webui.ticket`，点击托盘 **「打开控制台」** 会打开 `http://localhost:8766/#boot=<ticket>`，前端自动调用 `POST /admin/v1/session`（`{"ticket": "..."}`）换取 `HttpOnly; SameSite=Strict` 会话 Cookie（有效期 8 小时）；
- **管理员令牌（CLI / 手动解锁）**：在 `POST /admin/v1/session` 提交 `{"token": "<admin_token>"}`，或直接在请求头携带 `Authorization: Bearer <admin_token>`（通过 `.\uart2llm-cli.exe token admin` 查看）。未提供有效票据或令牌返回 `401`（`bootstrap_required` / `invalid_admin_token`）。

### 核心接口清单
- **内置网页对话与实时流**：
  - `POST /admin/v1/playground/chat`：受管理端同源保护的内置流式对话代理（供「AI 对话」界面零令牌直连网关）；
  - `GET /admin/v1/state` · `GET /admin/v1/events` (SSE) · `GET /admin/v1/capabilities` · `POST /admin/v1/proxy/pause` · `POST /admin/v1/shutdown`。
- **串口与事务性网络配置**：
  - `GET /admin/v1/ports` · `POST /admin/v1/connect` · `POST /admin/v1/disconnect` · `POST /admin/v1/pair`；
  - `GET/PATCH /admin/v1/config` · `POST /admin/v1/config/confirm` · `POST /admin/v1/config/rollback`。
- **供应商与模型目录**：
  - `GET /admin/v1/presets` · `GET/PUT /admin/v1/providers` · `POST /admin/v1/provider-credentials` · `POST /admin/v1/providers/import-legacy`；
  - `GET /admin/v1/catalog` · `POST /admin/v1/catalog/discover` · `POST /admin/v1/catalog/publish`。
- **客户端一键接管**：
  - `GET /admin/v1/clients` · `POST /admin/v1/clients/{claude|codex|opencode}/{switch|plan|apply|restore}` · `GET /admin/v1/api-token`。
- **用量、计费与调试**：
  - `GET/PUT /admin/v1/pricing` · `GET /admin/v1/usage/{summary|series|facets|requests|sessions}`；
  - `GET /admin/v1/local-sessions` · `GET /admin/v1/inspector` · `POST /admin/v1/inspector/{toggle|clear}`。
- **硬件维护与固件**：
  - `POST /admin/v1/diagnostics` · `GET /admin/v1/logs` · `GET /admin/v1/tasks` · `POST /admin/v1/firmware` · `POST /admin/v1/device/action`。
