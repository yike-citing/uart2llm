# 设备遥测卡片修正与验证记录

后续进展：用户授权重试后，完整固件构建、COM4 烧录、新后台启动、CPU/温度实测及应用内有线 OTA 已通过；详见 [烧录重试报告](2026-09-21-flash-retry.md)。以下为本轮界面修正时的历史记录，旧阻碍状态不代表最新情况。

## 问题与现场证据

用户反馈 CPU/芯片温度未提供、内部 RAM/PSRAM 曲线比例错误，并要求删除来源与采样诊断。

2026-09-21 16:55（Asia/Shanghai），主代理只读检查管理端口 8766：

| 项目 | 实际返回 |
|---|---|
| 设备 | 已连接、已配对，USB Serial/JTAG 验证传输 |
| 固件能力版本 | 0.2.0-dev |
| CPU | null；not_provided_by_firmware；valid=false |
| 芯片温度 | null；invalid_firmware_value；valid=false |
| 内部 RAM 空余 | 92231 bytes，约 90.07 KiB |
| PSRAM 空余 | 8010776 bytes，约 7.64 MiB |
| 内存总容量 | 当前状态未报告 |
| 新硬件采样结构 | hardware_telemetry 未提供 |
| 后台进程 | dist/dashboard-completion/uart2llm-agent-windows-x64.exe |

本轮发现上一轮候选后台已由外部启动；本轮没有切换进程。此前报告的“候选未运行”是当时事实，不应套用于此次现场。设备仍缺少新遥测数据。

## 根因和技术决策

- 固件源代码已经包含每秒采样任务、每核 idle runtime CPU 计算、温度传感器和内存真实总量；默认配置打开运行时统计，main 调用初始化。上一轮完整固件链接被 AppControl 阻止，未烧录；页面无法从旧固件空值中恢复读数。
- 健康卡片把两种内存都转换为 MiB，而 Chart 最小纵轴固定 1，导致不足 100 KiB 的内部 RAM 被压缩。数值与曲线单位也不一致。
- 52px 高度压缩完整 SVG 刻度，不利阅读；改为健康卡片专用紧凑图形尺寸。
- 普通使用者不需要源字段、采样诊断折叠区；移除这些界面元素，保留后台有效性和时间元数据。异常展示简明中文状态。

主代理负责规划、分析和独立审查；GPT-5.6 Sol high 子代理实现本次生产代码及回归用例。规范见 [修正契约](../implementation/telemetry-card-fix.md)。

## 验证与产物

源码已冻结。主代理在最终代码上独立执行：

| 检查 | 结果 |
|---|---|
| scripts/build-ui.ps1 -SkipInstall | TypeScript/Vite 构建通过，5 文件 / 142 项测试全部通过（17:07） |
| 新增回归 | 实际 RAM/PSRAM 样本与轴刻度、无总量不画容量条、已知容量边界、异常历史裁剪、小于 1 MiB 的 PSRAM、断线隐藏每核读数、旧固件/故障/预热/过期分类、诊断移除、负温度、零值与断点 |
| 主代理代码审查 | 健康图使用 320 宽视口；CPU 固定 0..100；真实总量或有效样本决定内存轴；旧 52px 限制删除；桌面四列、普通窗口两列、窄屏单列 |
| Go 单 EXE 构建 | windows/amd64，CGO=0、trimpath，成功；没有执行新 EXE |
| 内嵌资源 | index.html、index-BExJJ2Or.js、index-Sm9DhIAr.css 与 web/dist 散列逐项一致 |
| git diff --check | web、internal/ui 及本轮两份文档范围通过 |

生产代码改动：web/src/components.tsx、dashboard.tsx、style.css；回归位于 dashboard.test.tsx。其他现有脏变更保留。本轮没有后端行为或固件源码改动，不重复执行此前受阻的网关测试/完整固件链接。

单 EXE 候选：

- 版本：0.3.0-dev.6-telemetry-ui。
- 路径：dist/telemetry-card-fix/uart2llm-agent-windows-x64.exe。
- 大小：15,252,480 bytes。
- SHA-256：3076924FBEE03559F759C483E01292CEC85E3E44E86621C20C0DFC8FD1E217FC。
- 同目录附 SHA256SUMS.txt；未覆盖或替换当前运行的 dashboard-completion EXE。

界面修正的代码、自动化与打包完成；本候选尚未在浏览器运行验收，CPU/温度实机验收仍未完成。

## 验收边界

CPU/温度真实读数仍需完成新固件构建、烧录及实机验证。此前完整链接受系统 AppControl 阻止，后台停止/启动切换曾被自动审批返回 blocked by policy；本轮不通过替代工具、路径或启动方式绕过限制。浏览器控制此前不可用，SSR 与图形参数检查不代表真实窗口验收。当前正在运行的 EXE 不会被覆盖。
