# Codex CLI 集成说明

`UART2LLM` 内置了对 **Codex CLI** 的全自动接入与模型目录生成支持，可直接将 Codex 流量安全路由至运行在本机 `http://localhost:8765/v1` 的硬件隧道网关。

---

## 1. 一键接入方式（推荐）

无需手工编辑 TOML 配置：
1. 在 Web 控制台 v2（`http://localhost:8766`）➔ **「上游与模型」** 发布任意兼容 OpenAI 的模型；
2. 进入首页 **「运行看板」** 快捷切换台，或前往 **「客户端路由」** 的 Codex CLI 卡片：
   - 选择主模型与协议模式（`Responses` 或 `Chat Completions`）；
   - 点击 **一键热切换**（或先点击 **预览 Diff** 核对改动文件后再确认写入）。

---

## 2. 自动维护的配置文件

执行热切换后，`internal/clientconfig` 适配器会自动同步并管理下列文件，并在首次修改前保存原始配置备份：
- `~/.codex/config.toml`：注册 `[model_providers.uart2llm]`、设置 `model` 与 `wire_api`（`responses` / `chat`）、并写入为 Codex 单独签发的受控本地 API 令牌环境变量/凭据项；
- `~/.codex/uart2llm-models.json`：通过 `catalog.BuildCodexSwitchboard` 自动合成合规的 `model_catalog_json`（包含上下文窗口、最大输出与工具调用能力声明），无需等待 Codex 云端校验模型元信息。

如需退出托管，点击控制台中的 **「恢复原配置」** 即可原子还原接入前的原始配置文件并吊销对应的专属令牌。详情参阅 [多供应商与客户端路由](../../docs/PROVIDERS_AND_CLIENTS.md)。
