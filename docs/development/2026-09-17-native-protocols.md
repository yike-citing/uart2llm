# Anthropic / Responses 开发记录

## 已确认范围

用户确认原协议 HTTP/SSE 透传，优先通过 DeepSeek Harness 与 Codex 验收。开发由 GPT-5.6 Sol、high 推理强度子代理完成，主代理负责技术契约、集成、复核和验证。未通过指定客户端的必要测试，不标记开发完成。

不包含协议转换、Responses WebSocket、Anthropic Batches/云端 Skills 管理、任意网页抓取代理。客户端本地 skill、plan 和 subagent 仍须测试。

## 技术与分工

技术契约：[原生协议实施规格](../implementation/spec-native-protocols.md)。开发分支 `feature/native-protocols`，基线 `81dd2d7`。

| 工作 | 负责范围 |
|---|---|
| 后台子代理 | 路由、认证、上游选择、原生错误、流式观察、配置/管理 API/CLI、Go 测试 |
| 界面子代理 | 协议配置、接入指导、状态与 Token 看板、Web 测试和使用文档 |
| 客户端子代理 | 隔离 Harness/Codex 配置、真实任务、可复用验收脚本和脱敏报告 |
| 主代理 | 合并契约、资源协调、独立检查、管理界面检查和最终验收 |

新增协议默认关闭；启用时明确指定 API 命名空间地址及共享/独立密钥来源。客户端只使用本地 token。三种协议共享四路容量，继续只通过 ESP32 的 DNS/TCP 通道建立 TLS 上游连接。

## 基线检查

- 本机 Go 1.27.1，`go vet ./...` 与 `go test ./...` 通过。
- 已运行后台连接 COM4，配对成功，检查时无活动请求。
- 通过现有代理与 ESP32 取得实际模型列表：`deepseek-flash`、`deepseek-v4-pro`。
- 本机客户端为 DeepSeek Harness 0.1.5-rc.1、Codex CLI 0.155.0-alpha.2.6。
- 本地 `research/` 为已有未提交资料，保留，不纳入本次源码改动。

## 验收原则

先运行可控上游及串口隧道回归，核对认证替换、请求/响应字节、SSE 事件、失败状态、取消和四路容量；再运行实际 ESP32 与 DeepSeek 模型负载。用独立客户端配置和任务目录验证多轮、工具、文件修改、skill、plan、subagent、取消及 Harness 原生搜索。记录事件和结果散列，不记录密钥、Cookie、思考正文或私有提示内容。

设备交接只在空闲时进行，原后台与测试后台不同时占用 COM4；完成后恢复原连接。测试不得修改当前 Codex 任务使用的全局配置。

## 当前结论

功能实现与指定客户端必要矩阵已经通过：DeepSeek Harness 覆盖真实工作流和原生搜索，Codex 冻结版 `all` 七阶段通过。最终全量 Go 回归及竞态复跑仍受 Windows 应用控制阻塞，因此规格保持 `in-review`，不声明全部验收完成。原后台已恢复，详细结果见测试报告。

## 集成检查记录

- 使用隔离配置及本地端口 18765/18766 启动测试后台；原后台仅在活动请求为零时正常停止。COM4 自动重连、配对及真实模型列表查询正常。
- Web 最终 92 项测试通过，TypeScript 与生产构建通过；浏览器已检查窄窗口下的协议卡片、接入地址、实时看板及未保存配置的交互。
- `go vet ./...`、源码边界检查、Harness 调度器 11 项回归通过。
- Python 基础解释器缺少 ESP-IDF NVS 依赖；使用已有 ESP-IDF 环境，并为测试进程补充基础解释器中已安装的 websocket 包后，最新 58 项回归通过，其中 1 项为原有跳过；未改变全局依赖环境。
- Windows 应用控制曾阻止运行部分新生成的测试程序（Code Integrity 事件 3077，企业签名策略）。保留阻塞记录，未修改或绕过系统策略。V4 普通回归中 link-bench 和 admin 仍被拦截，其余包通过；V2 网关和管理接口竞态检查通过，后续竞态复跑受策略拦截，不宣称最终全量通过。OpenAPI 字段遗漏已修复并完成解析检查。
- 实际 Codex Responses 首轮响应已收到预期标记和上游用量；初始失败来自嵌套 CLI 继承桌面专用环境变量，测试运行器现使用隔离环境。该单轮结果不代表完整客户端验收通过。
- 实机发现客户端收到终态后立即关闭连接可能被误记为取消；现已按实际转发的终态字节位置结算，并保留真正的中途取消和异常流分类。V2 实际 Codex 单轮验证为 1 成功、0 失败、0 取消。
- Harness Web 原生搜索实测通过：返回 8 个结构化来源，最终引用其中 2 个；没有使用网页抓取或命令行替代；临时配置已恢复。
- 独立缺陷审查和边界审查均由无前文的 GPT-5.6 Sol high 子代理执行；客户端完整工作流继续验证。
- 最终上游截断流回归将故障归类为流错误，避免误记为用户取消；本地校验和双工初始化失败不计为上游生成。
- Harness V3/V4 实际必要阶段通过；临时 skill 根识别问题修复后，明确执行 skill 工具及随机标记验证。图像失败及后续成功均保留。
- Codex V4 真实 Plan 模式通过本机 app-server 验证，产生 plan 项且未改动工作区；子代理、多轮和取消恢复继续复验。
- V4 单 EXE 候选版本查询成功；保持原有发布文件和用户配置不变。
- 候选 EXE 实际后台启动通过：设备已连接并配对、内置页面和静态资源可用、通过设备获得两个模型、活动请求归零。最终 Codex 组合测试切换到此候选文件运行。
- 可选 wxWidgets 原生窗口完整编译通过，CTest 1/1（9 项请求边界检查）通过。修复原有 LLVM-MinGW 工具链对 Windows `.exe` 后缀和环境路径分隔符的处理；未运行 GUI 交互，不影响单 EXE 候选散列。
- 最终验收脚本接受额外独立复核，修复空路由证据、父代理转述、精确消息判定、后台任务退出和配置提交响应丢失时的恢复；受影响的实际客户端阶段重新运行。
- Codex v2 的命令行 JSON 没有完整投影 spawn 事件，不能仅凭该输出认定创建失败。精确安装版本的[官方 spawn 实现](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/tools/handlers/multi_agents_v2/spawn.rs#L199-L260)在实际创建成功后返回任务标识；[独立 CLI/Exec 也支持 v2](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/session/multi_agents.rs#L79-L88)。验收改为关联真实调用与工具结果，再核对随机文件结果；保留参数调用失败与后续修正的记录，不改写模型协议。

详细结果见[本轮测试报告](2026-09-17-native-protocols-test-report.md)。

## Codex 子代理兼容性调查

候选版本首轮组合验收中，子代理创建成功但没有完成独立文件任务。按安装版本 `rust-v0.155.0-alpha.2.6` 的源码调查，子线程继承父线程已经解析的提供方、模型目录及权限配置，独立 CLI 本身支持子代理，因此不能直接归因于未连接桌面守护进程。

该版本的 v2 子代理消息采用特殊投递规则：[工具路由](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/tools/router.rs#L33-L56)仅在 `encrypted_function_args` 明确为空数组时选择明文消息；缺失或其他取值进入加密路径。[消息处理](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/tools/handlers/multi_agents_v2.rs#L53-L79)进一步决定子线程接收的任务形式。这提供了兼容性故障的源码解释，但实际响应字段是否符合该条件仍须由脱敏观测确认，不能仅凭超时就认定。

后续验证使用客户端自身保留的 v1 子代理配置：模型目录声明 `multi_agent_version=v1`，开启 `multi_agent`，明确关闭 `multi_agent_v2` 并开启 agents。必须遵守[配置优先级](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/config/mod.rs#L1441-L1465)，仅修改模型目录不足以关闭 v2。代理不补写加密参数、不翻译工具调用；兼容配置仅作用于隔离测试客户端。

V1 子代理首轮单项报告通过，随机文件结果匹配，Responses 请求均正常结束且活动请求归零。但独立审查发现判据尚需严格绑定创建与等待的同一子代理、限定 V1 工具命名空间，并校验实际关闭上下文继承；此首轮结果暂不作为最终验收结论，修复后须重新执行。完整组合验收同样待重跑。本轮观测未采集 `encrypted_function_args` 字段，因此对 v2 投递原因保留为源码与行为一致的推断，不表述为响应字段实证。

## Codex Plan 模式配置调查

精确版本的[官方集成测试](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/app-server/tests/suite/v2/plan_item.rs#L33-L128)明确：正式 `plan` 项来自 Plan 模式最终文本的 `<proposed_plan>` 块；`update_plan` 则是另一种待办工具，且在 Plan 模式被禁止。计划项的 `completed` 表示输出项完成，不表示计划中的开发步骤已经执行。

测试最初在自定义模型目录下传入 `developer_instructions=None`，没有提供普通客户端 Plan 预设会携带的格式指令，导致同一任务有时只产生普通文本。[上下文构建逻辑](https://github.com/openai/codex/blob/rust-v0.155.0-alpha.2.6/codex-rs/core/src/context/world_state/collaboration_mode.rs#L23-L45)支持这一原因。验收补齐隔离客户端的 Plan 指令，并继续要求真实模式、正式计划项、对应回合完成及无文件改动；不能用待办工具或普通文本替代正式计划项。

## 最终客户端结果与恢复

验收器阶段范围和快照问题修复后，经独立审查无阻塞，冻结版 Codex `all` 重新完整执行通过。七个阶段为单轮、推理、skill/文件工具、V1 子代理、多轮、取消恢复和真实 Plan 模式。19 个 Responses 请求中 18 次成功、1 次预期取消，没有未知终态、拒绝或流错误，活动请求归零。此前失败报告全部保留。

最终测试进程退出后，候选后台正常停止，原后台使用原发布文件和原用户配置恢复；COM4 连接与配对、页面资源和真实模型列表正常，活动请求归零。未替换用户的全局 IDE 配置。因最终 Go 检查仍有系统执行策略阻塞，未将项目标记为全部验收完成。
