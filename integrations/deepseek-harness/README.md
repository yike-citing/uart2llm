# DeepSeek Harness (`@deepseek-ai/dsh`) 并发调度器集成

本目录为本地安装的 `@deepseek-ai/dsh` 提供轻量化进程内排队与并发上限控制器，避免 Agent 多任务并发超出经由 ESP32 串口隧道配置的网关槽位。

---

## 1. 文件构成

- [scheduler.mjs](scheduler.mjs)：导出并发受控调度器，默认限制同时活动请求数 `maxActive: 8`（对应 ESP32 8 路物理数据通道）、最大排队请求 `maxQueued: 16`、最长排队等待 `waitMs: 120000`；
- [scheduler.test.mjs](scheduler.test.mjs)：基于 `node:test` 的并发、队列溢出拒绝与超时行为单元测试；
- [install.mjs](install.mjs) 与 [install.test.mjs](install.test.mjs)：以原子文件锁（`withFileLock` + `writeFileAtomic`）将 `uart2llm-llm-scheduler` 安全插入 `~/.dsh/profiles/web/cordis.patch.yml`，写入前在本地应用数据目录自动备份原文件并保持幂等校验。

---

## 2. 安装与测试

```powershell
# 运行调度器测试
node --test integrations/deepseek-harness/scheduler.test.mjs

# 运行安装器（需本机已通过 npm 全局安装 @deepseek-ai/dsh）
node integrations/deepseek-harness/install.mjs
```

> 说明：当网关已启用 HTTP/2 + Keep-Alive 连接池且上调并发上限（如 `max_concurrent: 8`..`32`）时，网关自身也提供请求级突发队列保护；此调度器作为额外的 Harness 侧友邻限流插件使用。
