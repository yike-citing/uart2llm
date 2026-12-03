# 模型聚合、统计与客户端自动配置：改动调查

调查日期：2026-10-23。范围：当前 uart2llm 工程与 CC Switch 官方源码对照；本文是改动建议，不代表功能已实现或实机验收通过。

## 结论

现有工程已经具备多服务商、原生协议分流、模型别名、目录发现、实时 Token 指标和历史统计。下一步应补齐三条链路：

1. **模型目录 → 客户端模型选择器 → 确定的上游路由**。
2. **一次请求 → 服务商/模型/客户端归属 → 用量、耗时和费用记录 → 可查询报表**。
3. **检测客户端 → 生成配置变更预览 → 备份与应用 → 检测漂移 → 恢复**。

主要改动集中在 Go Agent 与 Web 管理端。以原生协议聚合、统计和配置管理为首期范围，预计不需要修改 ESP32 固件或串口协议。四路容量、本机 TLS、上游凭据留在主机、请求不自动重放继续作为设计约束。[L1–L7]

**关键区分：CC Switch 的聚合模式按模型选择服务商，不提供故障转移；故障转移是另一种路由模式。** 不应把“参考 CC Switch 聚合”直接解释成增加轮询、跨协议转换或失败重试。[C1–C2]

## 调查依据与限制

- 本项目基线：`bac9f1f320c5fc5954d75404474b3af189726ac1`，调查开始时工作区干净。
- CC Switch：从官方仓库 `main` 下载源码归档，ZIP 提交注释为 `79ba7982aa3980b001c0b68efde05505884c1f8b`，归档内 `package.json` 版本为 `4.0.18`。这是本次源码快照，不是“已验证的最新稳定发行版”。
- 归档 SHA-256：`73d1deddcd5874e2c98c1526f979e2ba6b13bf0ef430935a67e437cf726d5e72`。
- 参考快照保存在被 Git 忽略的 `.local/references/cc-switch-source/cc-switch-main/`。未运行其安装程序或源码。
- 同时取得 OpenAI Codex 配置参考、Claude Code settings/model-config 官方页面，核对客户端字段及配置覆盖规则。[O1–O3]
- 本次做静态源码与文档调查，未运行产品测试、未做串口实机验收、未读取或修改用户实际客户端配置及凭据。
- 客户端版本兼容、文件系统故障恢复、请求成本计算需要在实施中验证；以下建议没有用未执行的测试作背书。
- 仓库没有 `_bmad` 项目配置，采用已有 `docs/implementation` 保存调查结果。技术研究按用户已明确的三个目标推进。

## 能力差距表

| 能力 | 当前工程 | 需要修改的内容 | 建议阶段 |
|---|---|---|---|
| 服务商管理 | 独立凭据、启停、原生协议、最多 8 家 | 完善就绪状态、能力展示、目录预览与按需发布；确认是否确需提高数量上限 | P0/P1 |
| 聚合路由 | 一个公开模型名对应一个服务商和源模型 | 稳定模型身份、客户端可用目录、删除/改名影响提示、模型能力元数据 | P0 |
| 优先级 | 表单和配置有 `priority`，查找路由未使用 | 移除误导性路由含义，或明确仅作展示排序；自动选路另行定义 | P0 |
| 模型可见性 | 提供标准模型列表与别名 | Codex 原生模型目录、Claude Code 模型选择器配置及版本检测 | P0 |
| 用量统计 | 总体/协议累计、分钟历史、缓存/推理 Token | 服务商、公开模型、实际模型、客户端维度和逐请求记录 | P0 |
| 性能统计 | 平均耗时、首字节耗时、实时输出速率 | 首个有效输出时间、生成窗口、P50/P95、错误分类、指标覆盖率 | P1 |
| 费用统计 | 未发现计价实现 | 版本化价格表、缓存计价、倍率、币种、缺价/估算标记 | P1 |
| 历史存储 | JSON 快照；32 天分钟桶；自定义查询近 31 天 | 请求明细、索引查询、保留策略、历史迁移与导出 | P0/P1 |
| 客户端配置 | Codex 文档；Harness 调度器安装脚本 | 通用适配器、配置预览、备份、增量写入、冲突检测、恢复 | P0 |
| 客户端归属 | 一个本地 API token | 按客户端绑定发放本地凭据，可信归属、撤销及兼容旧 token | P0 |
| 账户额度 | 未发现余额/套餐查询实现 | 单独的提供方适配器，经串口查询，缓存与限频 | P2 |
| 本地会话导入 | 未发现实现 | 增量解析、去重、来源标记；仅在需要补历史时增加 | P2 |

证据：模型管理与路由 [L1–L3]；统计 [L4–L5]；客户端接入 [L6]；CC Switch 对照 [C1–C8]。

## 一、模型聚合应改哪里

### 1. 保留现有 Provider/ModelMapping，扩展模型目录层

`internal/config/providers.go` 已定义 `Provider` 和 `ModelMapping`，有独立凭据引用、上下游模型名和自由形式的 `capabilities` 标签；启用的公开模型名要求全局唯一。`FindModelMappingForProtocol` 按映射顺序找到对应服务商，并按原生协议过滤。[L1]

建议增加独立的模型目录记录，而不是继续往映射表里塞所有信息：

- 稳定 `model_id`/`mapping_id`，公开别名，服务商 ID，源模型 ID，显示名称。
- 精确能力：Chat、Responses、Messages、工具调用、图片输入、上下文窗口、最大输出、推理档位。
- 能力来源和状态：手工声明、目录返回、非生成探测、真实请求验证、更新时间。
- 客户端发布策略：哪些模型显示、默认模型、客户端形态与最低兼容版本。
- 映射身份与显示名称分离；删除/重新创建服务商不得让旧客户端模型 ID 静默指向另一家。

当前 OpenAI provider 同时覆盖 Chat 与 Responses，但不代表每个模型支持两者。现有 `OPTIONS` 发现主要是接口路径级证据，不能直接推导模型级工具、视觉或上下文能力。[L1–L3]

CC Switch 的稳定前缀登记与失效 ID 拒绝回退值得借鉴；保留本项目已有公开别名，避免为模仿它的字符串格式破坏兼容。[C2]

### 2. 把“发现模型”和“发布模型”拆开

当前 `POST /provider-models` 获取目录后直接通过 `MergeProviderModels` 追加映射；新增条目随服务商状态启用，已有别名和停用状态保留。Web 已有搜索和分页，但没有先勾选再发布的完整流程。[L1–L3]

建议提供“获取候选目录 → 勾选/补充能力 → 预览差异 → 保存发布”流程。目录刷新应报告新增、消失、能力变更；上游暂时少返回模型时不直接删除用户映射。保留现有配置 revision 冲突检测。

`priority` 当前仅存储和校验，没有参与 `FindModelMappingForProtocol` 或网关请求选路。首期应明确其展示排序语义，或从界面移除；不要让用户误以为已具备主备切换。[L1–L3]

### 3. 明确有状态资源的归属

`routeUsesModelMapping` 只覆盖带模型的指定生成/计数端点。文件、任务、已有 response ID 等资源仍通过默认/兼容服务处理；当前文档也说明了这一边界。[L2、L7]

完善聚合后，必须明确处理：`previous_response_id`、响应查询/取消、文件 ID、任务 ID、压缩后的服务商专有状态。建议先提供显式归属限制与错误提示，再按需要建立有界的资源归属索引。资源 ID 无法确定归属时不能猜测另一家服务商。

同一会话跨服务商切换、跨服务商子代理应作为后续专项兼容问题；公开模型列表可见不等于会话状态可跨服务商迁移。

### 4. 首期聚合不引入协议转换

Codex 首期发布已验证可用的 Responses 模型；Claude Code 首期发布 Messages 模型。若要求“Codex 使用只有 Chat 接口的服务商”或“Claude Code 使用只有 Responses 的模型”，需要新建协议转换层及工具调用、SSE、取消、usage、压缩等一致性测试，工作量应单列。[L2、C1、O1]

## 二、统计应从协议计数升级为请求账本

### 1. 现有统计应保留的正确行为

已有缓存/推理 Token 解析、累计 usage 去重、流终态判断、取消与未知结果区分、时区范围查询和损坏快照保护。估算输出只服务实时速率，不冒充实际累计用量。这些都应沿用。[L4–L5]

当前缺口在于：`observation` 没有 `provider_id`、`client_id`、请求 ID；总体只保留最近模型和三个协议的计数；`UsageBucket`、`UsageQuery` 没有模型/服务商筛选维度。[L4]

### 2. 在路由时保存不可变的请求归属

建议每次请求建立以下记录，再由现有流观察器填充结果：

```text
request_id, started_at, finished_at, config_revision
provider_id, provider_name_snapshot, client_id, client_binding_id
protocol, endpoint_family, mapping_id
public_model, routed_source_model, response_model
outcome, http_status, error_category, cancellation_reason
usage_source, usage_complete, input/fresh/cache_read/cache_write/output/reasoning
first_byte_ms, first_output_ms, total_duration_ms, streaming
pricing_revision, currency, cost_status, cost_breakdown
```

当前上游响应中的 `model` 会更新 `observation.model`；因此必须拆开“选路时的源模型”和“响应宣告的模型”，不能事后依靠 `last_model` 猜测费用或服务商。[L2、L4]

客户端维度建议由每个接入绑定的本地 token 确定。只用 User-Agent 或任意自报请求头会产生不可信归属；旧 token 继续支持，但归到 `legacy/unknown`。新 token 的认证入口需同时覆盖普通请求、模型列表和 Anthropic 头部认证。[L2]

### 3. 首字节、首个输出和平均速度分别计量

`observedWriter.Write` 当前在首次写出响应体时记录 `firstByte`。这个数据可能对应 SSE 元信息，而非第一个文本/推理/工具参数增量。[L4]

建议在已支持的协议事件解析中增加首个有效输出时间，并明确计量起点；首字节指标继续保留。模型速度按可观察的生成时间窗计算，并显示样本数与缺失率。短输出、缓冲突发、压缩响应或无法观察的流应显示不可用/低覆盖，不用零值填补。

P50/P95 需要请求明细或有界直方图；不能从现有平均值反推。保持“终态未知不计为成功/失败”的现有口径。[L4、C5]

### 4. 新增计价模块

建议新增 `internal/pricing`，支持按服务商和源模型配置输入、输出、缓存读、缓存写价格，并记录币种、生效时间、版本和倍率。金额采用定点数/十进制定点计算，不能以浮点累计作为账本依据。[C4]

计价必须读取规范化后的 Token 语义：本项目已将 Anthropic fresh input 与缓存读取/写入合成总输入；不能再次把缓存费用重复计入。缓存 TTL、长上下文阶梯价及其他未完整观察的计费项需显式标记未覆盖。[L4]

缺价、缺 usage 与免费价格是三种不同状态。估算费用应显示为估算，不能称为供应商账单。历史记录使用当时的价格版本；修改单价是否重算历史必须显式选择。不同币种分别汇总。

首期使用手工价格和离线导入即可。models.dev 等在线价格源仅作可选资料来源，不能让 Agent 为价格刷新新增电脑直连出口。[L7、C7]

### 5. 存储设计需要独立决策

当前 JSON 快照版本为 1，每 5 秒尝试保存；分钟环形桶覆盖 32 天，读取/写入受 32 MiB 上限约束。[L5]

不能简单为每个模型复制一份完整分钟桶。4096 个映射再乘以服务商/客户端会迅速放大内存与快照体积。

建议评估本地 SQLite 存储请求明细、稀疏聚合、价格版本和客户端绑定状态，实时速率仍保留内存窗口。CC Switch 已采用请求日志表、索引与日汇总/清理事务，适合参考数据分层。[C3、C5–C6]

实施前应验证驱动与当前 `CGO_ENABLED=0`、Windows 单 EXE 的构建要求；此处不指定尚未验证的驱动版本。若坚持零新增数据库依赖，可评估追加日志加索引，但需要承担恢复、查询和压缩实现成本。[L8]

需要规定写入队列上限、磁盘满/数据库损坏时的行为、丢失记录可见性、明细保留天数与导出限制。不要让数据库阻塞无限拖慢模型流。

迁移旧 JSON 时只能保留已有总体/协议历史，标记为 `legacy_unattributed`；不能补造服务商、模型、客户端和历史费用。导入需可重复执行且不能重复计数。

## 三、自动配置应成为独立服务

### 1. 当前已有内容不足以通用化

`integrations/codex/README.md` 只说明手工接入。Harness `install.mjs` 已有文件锁、备份、修改前复读和原子写入，但只插入调度器插件，不负责配置模型服务商、API 地址或 token，也没有通用恢复工作流。[L6]

建议新增 `internal/clientconfig`，统一适配器接口：

```text
Detect → Read → Plan → Validate → Backup/Stage → Apply → Verify
                                            ↘ Recover / Restore
```

每个绑定保存客户端类型、版本、配置根目录、作用域、目标模型、配置 revision、写入字段集合及原值、修改前后指纹、操作状态、备份 ID、是否需要重载。

这里的“自动”首先指用户选择接入后自动生成并修改配置；持续文件监听和自动覆盖外部修改不作为首期默认行为。

### 2. 首批适配器建议

| 客户端 | 自动配置目标 | 必须处理的边界 |
|---|---|---|
| Codex CLI | `config.toml` 中项目专用 provider、本地 `/v1` 地址、默认模型、Responses 传输；兼容版本的原生模型目录 | 配置根目录/profile、登录与 provider 凭据分离、模型目录加载时机、旧版本、重启提示 |
| Claude Code | 用户级 `settings.json` 的本地 Anthropic 地址、本地认证、默认模型；版本支持的 `modelPicker` | 环境变量/项目/managed settings 覆盖、后台模型别名、模型选择限制、认证冲突 |
| DeepSeek Harness | 保留现有调度器安装；另加服务商与模型配置适配 | 实际安装版本/profile 格式、YAML 语义、声明式配置与可执行配置区分 |

OpenCode 等其他客户端作为后续适配；Gemini 原生协议当前不在项目路由支持范围内，不因 CC Switch 支持它就宣称可自动接入。[L2、L6、C1]

**Codex 的重点：** 官方参考已列出 `model_catalog_json`（启动加载的本地目录）、`model_providers.<id>.model_catalog_url`（Codex 原生目录 URL）和 `wire_api = responses`。因此标准 `/v1/models` 不能替代原生目录适配。按检测到的客户端版本选择目录方案，并对模型能力字段做兼容验证。[O1、C8]

本项目只支持 HTTP/SSE，应在支持该字段的 Codex provider 中明确 `supports_websockets = false`。认证优先评估已有 `uart2llm token api` 命令与官方 `auth.command` 的配合，或使用受控环境变量；直接写 token 仅写本地网关 token。单独处理客户端自身重试配置，不能把 Agent 不重放等同于客户端永不重试。[O1、L2]

不要套用“统一覆盖 `auth.json`”的旧式接入方案。官方登录、系统凭据存储、provider 专用认证及配置优先级需要独立判断；CLI、桌面版、编辑器插件应分别验收，首期不承诺三者完全等价。[O1、C8]

Claude Code 应检查目标版本及 `modelPicker`/模型限制的实际支持情况。若项目配置或 managed settings 覆盖用户配置，报告未生效的原因；不擅自修改权限、沙箱、MCP、插件或组织管理设置。[O2–O3]

### 3. 配置写入引擎的必要要求

- 先产生脱敏 diff；解析失败不覆盖文件，不对未知格式做字符串替换。
- 只修改自身负责的字段；TOML 保留注释、表位置与无关值，JSON 保留语义及键顺序。不要承诺所有格式字节不变；CC Switch 的 JSON 补丁器本身也说明首次可能规范化空白/转义。[C9]
- 首次备份原始字节，后续操作保留可定位的恢复点；权限沿用 Windows 用户边界，备份中可能含已有秘密，不能暴露给普通预览或日志。
- 同进程写入串行；应用前复读指纹，外部文件变化时重新预览或报冲突。复读加 rename 不能保证与不配合的外部进程完全无竞争。[C9]
- 多文件写入采用持久化操作日志和恢复状态；不能把依次 `os.Rename` 宣称为整组原子事务。[C10]
- 恢复按字段所有权与最后写入值比对，保留用户后续修改；不能无条件整文件回滚。
- 重复应用幂等；中文/空格路径、BOM、CRLF、只读文件、目录重定向、符号链接/重解析点需要测试。
- 用户主动解除绑定时恢复原配置；Agent 停止运行时默认保持本地端点，让客户端明确失败。不要照搬 CC Switch 退出后写回直连配置的行为，否则会改变项目的出口约束。[L7、C1]

## 四、后端、前端与 API 的修改地图

以下新增目录与端点是建议，不是当前已存在的接口。

| 区域 | 文件/目录 | 修改内容 |
|---|---|---|
| 聚合数据 | `internal/config/providers.go`、`config.go`；新增 `internal/catalog` | 稳定身份、能力、发布范围、默认模型、版本迁移 |
| 路由 | `internal/gateway/gateway.go`、`routing.go`、`provider_catalog.go`、`discovery.go` | 请求归属、目录投影、资源归属限制、能力状态；保持单次转发 |
| 统计采集 | `internal/gateway/statistics.go`、`statistics_persistence.go` | 请求记录出口、首个输出事件、现有快照迁移 |
| 统计查询 | 新增 `internal/usage` | 持久化、分组/筛选、明细、分位数、保留与导出 |
| 计价 | 新增 `internal/pricing` | 价格版本、规范化计费、币种及费用覆盖率 |
| 客户端认证 | `internal/credentials`、网关认证入口、`cmd/uart2llm` | 每绑定本地 token、旧 token 兼容、CLI 取 token 与撤销 |
| 自动配置 | 新增 `internal/clientconfig` | Codex/Claude/Harness 适配、字段补丁、预览、事务、恢复 |
| 管理 API | `internal/admin/server.go`、`openapi.json` | 新模块独立处理器，复用认证/origin 校验和 revision 机制 |
| Web | `providers.tsx`、`provider-flow.ts`、`dashboard.tsx`、`pages.tsx`、`main.tsx`、`api.ts`、`model.ts` | 模型发布、统计筛选、请求明细、价格设置、客户端接入页 |
| 发布与文档 | 构建/打包脚本、许可证清单、接入说明 | 新依赖单 EXE 验证、配置/统计迁移说明与客户端版本矩阵 |

管理 API 建议增加：

```text
GET/POST /catalog/...                 候选发现、发布目录与能力状态
GET      /usage/summary               provider/model/client/protocol/timezone 筛选
GET      /usage/requests              有界分页、请求结果与用量/费用来源
GET      /usage/series                分组时间序列与覆盖率
GET/PUT  /pricing                     版本化价格设置
GET      /clients                    已检测的客户端、版本与绑定状态
POST     /clients/{id}/plan           生成脱敏变更计划
POST     /clients/{id}/apply          按计划 ID、文件指纹、配置 revision 应用
POST     /clients/{id}/restore        恢复本工具拥有的字段
```

继续兼容现有 `/metrics` 和 SSE 总览。明细查询使用独立分页接口，不把全部账本推入每秒状态事件。客户端配置写入入口不能变成接受任意路径和任意内容的通用文件写接口。

## 五、建议实施顺序与验收

| 阶段 | 工作项 | 完成标准 |
|---|---|---|
| P0-1 | 统一目录、稳定 ID、能力与客户端绑定数据契约 | 原映射可迁移；同名/删除/停用不误路由；修正无效优先级语义 |
| P0-2 | 请求归属与统计存储基础 | 请求可追溯到服务商、公开/源/响应模型；旧数据不重复导入 |
| P0-3 | 配置引擎与 Codex/Claude Code 接入 | 能检测、预览、应用、校验、恢复；模型选择器可见且真实请求走正确服务商 |
| P0-4 | Web 闭环 | 新增服务商 → 选择发布模型 → 客户端接入 → 请求 → 统计可查 |
| P1-1 | 费用、明细、性能分析 | 缓存/缺价语义正确；按服务商/模型/客户端筛选；首字节与首输出区分 |
| P1-2 | 长历史、导出、Harness 自动配置、漂移提示 | 重启与清理后汇总一致；外部修改保留；客户端版本差异可解释 |
| P2 | 余额/套餐、本地会话导入、额外客户端、可选路由策略 | 每项独立立项与验收，不扩大核心串口网关的不透明行为 |

必要验收场景：

1. 聚合：同名模型、协议不匹配、目录部分失败、模型删除、配置 revision 冲突、旧会话引用失效模型、四路容量与请求不重放。
2. 统计：三种协议、流式/非流式、重复累计 usage、缺 usage、流截断、取消、压缩/超大事件、改名/删除后历史保留；分组和总体能对账。
3. 计价：输入含缓存与不含缓存、缓存写入类型、缺价、零价、变价、币种、倍率、长上下文未覆盖项；不能重复计算 reasoning/output 或 cache/input。
4. 配置：无文件/损坏文件/只读文件、注释和非 ASCII 路径、环境变量覆盖、profile、并发外部修改、第二个文件写入失败、崩溃恢复、重复应用、用户改动后的解除绑定。
5. 实机：断开电脑公网出口，分别从目标客户端调用两个服务商；核对模型、usage、工具调用与取消后的资源释放。客户端模型列表可见、真实生成成功和完整工具流程分别报告。

本轮建议优先完成 P0 的端到端闭环。成本与性能分析建立在可靠请求归属之上；轮询/故障转移、跨协议转换和自动导入历史会话可独立评估，不作为聚合能力的隐含前提。

## 六、参考来源索引

### 本项目源码

- **L1**：`internal/config/providers.go:22,38,145,213,318`；`internal/config/config.go`。服务商、映射、容量限制、目录合并、revision。
- **L2**：`internal/gateway/gateway.go:173,319,388,574,638,657`；`internal/gateway/routing.go`。选路、凭据、模型目录、传输与映射范围。
- **L3**：`internal/admin/server.go:1028,1089,1474`；`internal/gateway/provider_catalog.go`、`discovery.go`；`web/src/providers.tsx`、`provider-flow.ts`。
- **L4**：`internal/gateway/statistics.go:51,105,181,357,682,1218,1278`。维度、请求观察、结算、首字节与 usage 解析。
- **L5**：`internal/gateway/statistics_persistence.go`；`internal/gateway/statistics_completion_test.go`、`usage_period_test.go`。持久化与已有回归测试（本次未执行）。
- **L6**：`integrations/codex/README.md`；`integrations/deepseek-harness/install.mjs:14`、`install.test.mjs`；`cmd/uart2llm/main.go`。
- **L7**：`docs/ARCHITECTURE.md`、`docs/GETTING_STARTED.md`、`docs/implementation/management-api.md`、`CONTRIBUTING.md`。
- **L8**：`go.mod`；`scripts/build-agent.ps1`；`docs/BUILDING.md`。

### CC Switch 官方源码快照

以下路径均相对于提交 `79ba7982aa3980b001c0b68efde05505884c1f8b` 的仓库根目录。固定提交源码入口：

```text
https://github.com/farion1231/cc-switch/tree/79ba7982aa3980b001c0b68efde05505884c1f8b
```

- **C1**：`README_ZH.md`；`docs/user-manual/zh/4-proxy/4.6-aggregation.md`。聚合、路由、配置写入、用量来源的产品边界。
- **C2**：`src-tauri/src/mode/stack.rs`、`mode/controller.rs`。稳定 ID、默认供应商、无故障转移与失效模型拒绝回退。
- **C3**：`src-tauri/src/proxy/usage/logger.rs`。请求账本、请求/响应/计价模型、来源去重。
- **C4**：`src-tauri/src/proxy/usage/calculator.rs`。Decimal、缓存语义与费用分项。
- **C5**：`src-tauri/src/services/usage_stats.rs`。服务商维度、速度样本口径、首输出统计。
- **C6**：`src-tauri/src/database/dao/usage_rollup.rs`、`services/session_usage.rs`。日汇总、清理事务、增量导入与去重。
- **C7**：`src-tauri/src/services/model_pricing.rs`。定价文件、覆盖与外部价格来源。
- **C8**：`src-tauri/src/live/project/codex.rs`、`live/project/claude.rs`、`services/provider/codex_client_catalog.rs`。配置投影、认证与客户端目录。
- **C9**：`src-tauri/src/live/engine.rs`、`live/patch/json.rs`、`live/patch/toml.rs`。计划、指纹、备份、格式保留边界。
- **C10**：`src-tauri/src/mode/operation.rs`、`mode/contract.rs`。多文件操作日志、恢复与客户端契约。

### 客户端官方资料

本次抓取了以下官方页面；原始 HTML 与文本快照位于 `.local/references/`，客户端字段需在实施时按目标版本再次验证。

```text
O1  https://developers.openai.com/codex/config-reference/
O2  https://code.claude.com/docs/en/settings
O3  https://code.claude.com/docs/en/model-config
```

CC Switch 文档与源码可能并不同步；例如本次手册主要描述 Claude Code/Codex 聚合，而 `mode/stack.rs` 还含 Claude Desktop 分支。本文只以已检查到的实现说明参考设计，不据此承诺本项目支持所有客户端。
