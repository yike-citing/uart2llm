# `link-bench` · 串口 TCP 隧道吞吐与完整性压测工具

`cmd/link-bench` 独立于大模型上游与推理过程，专门用于实测计算机与 ESP32-S3 之间串口多路复用通道的**双工吞吐率、多并发完整性、遥测采样延迟以及半途取消恢复能力**。

---

## 1. 运行前准备

1. **停止主守护进程**：`link-bench` 需要独占开发板串口，运行前请先执行 `uart2llm stop` 或退出系统托盘。
2. **确认设备已完成配对与入网**：主机凭据库中需存有对应 ESP32-S3 的 Security-2 配对凭据，且开发板已连上 Wi-Fi（或 4G）。
3. **启动局域网回显服务端**：在开发板无线网可达的同局域网机器上运行 [scripts/link-echo.py](../../scripts/link-echo.py)：
   ```bash
   python scripts/link-echo.py --host 0.0.0.0 --port 19000
   ```

---

## 2. 运行基准测试

```powershell
# 构建并执行（以 COM4 与回显端 192.168.1.100:19000 为例）
go build -o dist/link-bench.exe ./cmd/link-bench
.\dist\link-bench.exe --port COM4 --target 192.168.1.100:19000 --bytes 262144 --parallel 4 --report .local/link-bench-report.json
```

### 支持参数

| 参数 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `--port` | `COM4` | 物理串口设备名称（运行前需释放主后台占用） |
| `--target` | （必填） | ESP32-S3 可访问的局域网 TCP 回显服务端 `host:port` |
| `--bytes` | `262144` | 每路并发流发送/接收的确定性伪随机字节数（范围 `1..4 GiB`） |
| `--parallel` | `4` | 并发 TCP 隧道数（范围 `1..4`） |
| `--report` | `link-bench-report.json` | 压测结构化 JSON 报告输出路径 |
| `--timeout` | `30m` | 整套基准测试与取消恢复阶段的总超时时间 |

---

## 3. 输出与校验指标

标准输出摘要包含 `passed`、`echo_payload`（有效载荷速率，bytes/s）与 `duplex`（双向总速率，bytes/s），JSON 报告文件记录：
- `streams[]`：每条并发流的发送/接收 SHA-256 哈希比对结果（必须严格一致）与耗时；
- `telemetry`：高负载并发传输期间每秒发起一次 `state.get` Security-2 RPC 的最大响应耗时及 ESP32 最小可用内部 RAM / PSRAM；
- `cancellation`：中途取消某路活动 TCP 流后关闭屏障响应时间、阻塞读解除确认及同一会话紧接着新建流的自恢复完整性。
