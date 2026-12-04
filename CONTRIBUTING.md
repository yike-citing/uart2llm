# 开发者与贡献指南 (Contributing Guide)

感谢你帮助改进 `UART2LLM`！无论是一般易用性改进、前端交互优化、新增厂商预设还是固件稳定性增强，都欢迎提交 Pull Request。

---

## 1. 目录结构一览

| 目录 | 说明 |
| :--- | :--- |
| `cmd/uart2llm/` | 桌面 GUI 启动器、系统托盘、后台守护服务与命令行辅助子命令 |
| `internal/device/` & `internal/link/` | 串口帧多路复用、SRP-3072 自动认领与重连、32 目标白名单同步 |
| `internal/gateway/` | 本机网关（`:8765`）、Anthropic⇄OpenAI 桥接器、HTTP/2 连接池与模型目录探测 |
| `internal/presets/` & `internal/catalog/` | 14 个主流服务商预设、模型参数推断与 Codex 目录生成器 |
| `internal/clientconfig/` | Claude Code / Codex / OpenCode 自动配置与备份还原 |
| `internal/pricing/` & `internal/usage/` | USD/CNY 费用计算、持久化账本与会话汇总 |
| `internal/admin/` | 本机管理界面服务（`:8766`）、`/admin/v1/playground/chat` 内置对话代理与 SSE 实时遥测 |
| `firmware/` | ESP-IDF v6.0.1 C 固件工程与宿主机回归校验脚本 |
| `web/` | React + TypeScript + Vite 前端 v2 控制台（离线嵌入 `internal/ui/assets/`） |
| `scripts/` & `packaging/` | 打包脚本、离线烧录工具封装、源码合规扫描 |

---

## 2. 必须遵守的开发原则

1. **普通用户友好优先**：涉及连接、配网、对话或切换客户端的新增功能，应当可在图形界面（Web 控制台 v2）中点选自动完成，尽量避免强迫用户手写配置文件或复制粘贴长令牌。
2. **禁止绕过串口隧道**：主网关与目录探测的所有外部请求必须严格走注入的 `DialContext`。
3. **前端纯离线运行**：禁止引入任何外部 CDN 字体、样式、脚本或图标请求。
4. **状态修订乐观锁 & 事务回滚**：配置修改检查 `revision` 并发冲突；开发板网络参数变更走两阶段生效+确认机制。
5. **源码净洁安全**：不得写入真实密钥或本机个人目录路径。

---

## 3. 提交前验证命令

提交代码前请在根目录运行（详见 [源码编译与自动化测试](docs/BUILDING.md)）：

```powershell
.\scripts\build-ui.ps1 -SkipInstall
go vet ./...
go test -count=1 ./...
python -B scripts/check-source.py
python -m unittest discover -s scripts -p "*test*.py"
```
