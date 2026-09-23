# Dashboard UI completion

本批完成 S5 Web 面板与供应商入口收口，未修改 backend、firmware 或真实设备连接流程。

## 已实现

- 新增 `web/src/dashboard.tsx`：全局范围（默认今日、24 小时、7 天、本月、自定义）与浏览器 IANA 时区，六项 KPI，Token/请求趋势、错误过期标识和连接状态三行摘要。
- 实时输出卡使用 `output_tokens_per_second`、`output_rate_basis`、`output_rate_estimated`、`output_rate_partial`；不可用显示未知，估算显示“约”，部分请求显示待计量。累计 Token 与所选范围统计保持独立。
- 健康卡读取正规化 telemetry 的有效性、独立采样时间、来源和原因；CPU、每核负载、内部 RAM/PSRAM 空余与容量比例、芯片温度均有图形或短时曲线。无效/过期值不造零。
- 侧栏设备在线只依赖配对、会话和新鲜链路；电脑连接只显示已确认的原生 USB、UART、SPI；4G 判定支持 Wi-Fi 主用时仍在线、明确降级原因和 stale/断开状态，屏蔽 `none` 原始值。
- 统计请求每秒串行刷新，范围变化取消旧请求并阻止过期结果覆盖；失败保留上一份数据并标注过期。查询携带 IANA timezone，自定义范围限制 31 天。图表提示覆盖范围、持久化状态与保留窗口。
- Settings 将旧 OpenAI/Anthropic 协议卡放入同一“默认服务 / 兼容既有配置”入口；本批仅保留 provider 目录加载的草稿版本保护，以及 provider 写入时保留原生 protocol 字段并剥离只读凭据元数据。供应商表单的完整交互由后续批次继续。

## 验证

- `web/npm test`：119 tests passed。
- `web/npm run build`：TypeScript 检查与 Vite production build passed。

浏览器自动化在本环境不可用，未宣称目标窗口尺寸或缩放的视觉验收；实际硬件、4G、模型请求与 gateway 流程按项目约束保持未运行。
