# P0 模块接口契约 v1

日期：2026-10-23。以本文件为六个并行模块的共同依据。所有新 Go 字段必须带明确 snake_case JSON tag。原有接口兼容。遇到契约无法实现时报告主代理，不能擅自改变共享接口。

## 模块所有权

| 模块 | 独占写范围 |
|---|---|
| A catalog | `internal/config/**`、新增 `internal/catalog/**` |
| B usage | 新增 `internal/usage/**` |
| C clients | 新增 `internal/clientconfig/**`；依赖需求报告 E，不写 go.mod |
| D gateway | `internal/gateway/**` |
| E integration | `internal/admin/**`、`cmd/uart2llm/**`、`go.mod`、`go.sum` |
| F web | `web/src/**`；依赖/锁文件变更先报告 |
| coordinator | 本轮规格、接口、验证记录；协调代码修复由原模块代理执行 |

## A：配置与目录

`config.ModelMapping` 增加 `ID string`（`id,omitempty`）与 `Metadata *ModelMetadata`（`metadata,omitempty`）。`ModelMetadata`：

```go
type ModelMetadata struct {
 DisplayName string
 APIs []string // chat, responses, anthropic
 ContextWindow int
 MaxOutputTokens int
 InputModalities []string // text,image
 ReasoningEfforts []string
 SupportsTools *bool
 Source string // manual, provider; empty is unknown
}
```

旧映射无 ID 时规范化生成稳定 ID，后续编辑别名保留 ID；复制快照时深拷贝新增切片。客户端提交不可悄悄将现有 ID 绑定另一 provider/source；明确删除后新增产生新 ID。原公开模型名兼容。

新包 `catalog`：

```go
type Model struct {
 ID string `json:"id"`
 ProviderID string `json:"provider_id"`
 ProviderName string `json:"provider_name"`
 SourceModel string `json:"source_model"`
 PublicModel string `json:"public_model"`
 Protocol string `json:"protocol"` // openai or anthropic
 Metadata *config.ModelMetadata `json:"metadata,omitempty"`
}
func Models(h config.Host, client string) []Model
func BuildCodex(models []Model) ([]byte,error)
```

`Models(h, "")` 返回全部启用映射；`codex` 只返回声明 APIs 包含 responses 且所需目录元数据有效的模型；`claude` 返回原生 anthropic 模型。未知能力不冒充已验证；目录无可用模型时客户端计划拒绝应用并说明。BuildCodex 生成原生目录，不是标准 `/v1/models`。目录所需字段参照本地已抓取官方资料和 CC Switch 快照，附合成兼容 fixture 测试。

选择发布使用现有 `AddProviderModelsAtRevision`/`MergeProviderModels` 传入选中的模型子集；生成新映射默认不伪造能力，可在模型表单补充元数据。优先级仅展示排序，不加入重试/负载均衡。

## B：有界请求账本

新包 `usage`，标准库实现独立有界快照，避免首期驱动依赖改变单 EXE 构建。最多 20,000 条、31 天、文件 32 MiB。异步周期持久化，Flush/Close 可测试；解析损坏返回错误并保留文件。查询有界扫描，不复制整个固定分钟数组。数据起点为新版本运行时间，旧 `/metrics` 独立保留。

```go
type Tokens struct {
 Input uint64 `json:"input"`
 FreshInput uint64 `json:"fresh_input"`
 CacheRead uint64 `json:"cache_read"`
 CacheWrite uint64 `json:"cache_write"`
 Output uint64 `json:"output"`
 Reasoning uint64 `json:"reasoning"`
 Total uint64 `json:"total"`
}
type Record struct {
 ID string `json:"id"`
 StartedAt time.Time `json:"started_at"`
 FinishedAt time.Time `json:"finished_at"`
 ConfigRevision uint64 `json:"config_revision"`
 ProviderID string `json:"provider_id"`
 ProviderName string `json:"provider_name"`
 ClientID string `json:"client_id"`
 Protocol string `json:"protocol"`
 Endpoint string `json:"endpoint"`
 MappingID string `json:"mapping_id"`
 PublicModel string `json:"public_model"`
 SourceModel string `json:"source_model"`
 ResponseModel string `json:"response_model"`
 Outcome string `json:"outcome"` // succeeded, failed, unknown, cancelled, rejected
 HTTPStatus int `json:"http_status"`
 Streaming bool `json:"streaming"`
 DurationMS float64 `json:"duration_ms"`
 FirstByteMS *float64 `json:"first_byte_ms"`
 Tokens *Tokens `json:"tokens"` // nil = missing/unknown, not zero
 ErrorCode string `json:"error_code,omitempty"` // bounded local category only
}
type Query struct {
 Start, End time.Time
 ProviderID, PublicModel, ClientID, Protocol, Outcome, GroupBy string
 Offset, Limit int
}
func Open(path string) (*Store,error)
func (s *Store) Append(record Record) bool
func (s *Store) Records(q Query) Page
func (s *Store) Summary(q Query) Summary
func (s *Store) Flush() error
func (s *Store) Close() error
```

`Page` JSON：`items:Record[]`, `total:int`, `offset:int`, `limit:int`, `status:Status`。
`Summary` JSON：`total,succeeded,failed,unknown,cancelled,rejected,usage_reported,usage_missing`（uint64）；`tokens:Tokens`；`groups:Group[]`；`status:Status`。
`Group` 包含 `key:string` 和相同计数/`tokens` 字段（无递归 groups/status）。分组仅接受 provider/model/client/protocol，默认 provider。`Status`：`since:time`, `oldest:time|null`, `retained:int`, `truncated:bool`, `last_saved_at:time|null`, `persistence_error:string`, `dropped:uint64`。JSON 空列表输出 []。

ID 唯一，重复 Append 幂等。字段长度与 enum 校验，非法/超限记录不膨胀内存且 dropped 可见。按 finished_at 范围过滤，start 包含/end 不包含，默认最近24小时；记录倒序，稳定次序。路由前拒绝记录可有 provider/model 空值，分组输出空字符串 key，由 UI 显示“未知归属”；真实字符串 unknown 是合法身份，不能与缺失归属合并。查询过滤不能仅依赖未来可变配置推导归属。持久化记录须严格校验自身写出的字段形状，拒绝重复/大小写别名字段、缺失或 null 的 Token 计数与非法 Unicode，避免损坏文件被宽松解析后覆盖。

## C：客户端配置、恢复和身份

新包 `clientconfig`，只处理 `codex` 和 `claude`，每种一个用户级绑定。支持测试用 Roots 覆盖；运行时由已知用户目录或 CODEX_HOME/CLAUDE_CONFIG_DIR 解析，HTTP 不接受任意路径。不得在开发验收中操作真实用户配置。

```go
type Options struct {
 StateDir string
 Secrets credentials.Store
 Snapshot func() (config.Host,uint64)
 APIBaseURL func() string // http://127.0.0.1:<actual-port>, no /v1
 Roots map[string]string // tests; production nil
}
func Open(options Options) (*Manager,error)
func (m *Manager) List() ([]Client,error)
func (m *Manager) Plan(client string, request PlanRequest) (Plan,error)
func (m *Manager) Apply(client string, request ApplyRequest) (Binding,error)
func (m *Manager) Restore(client string) (Binding,error)
func (m *Manager) ResolveToken(token string) (string,bool)
```

`PlanRequest`：`model:string`（公开模型）、`version:string`（检测无法确定时由用户提供）、`revision:uint64`。
`ApplyRequest`：`plan_id:string`。
`Client` JSON：`id,name,config_path,version,state`（unconfigured/active/drifted/error）, `available:bool`, `message:string`, `binding:Binding|null`。
`Binding` JSON：`client_id,model,state,updated_at,restart_required:bool,warnings:string[]`。不含 token/原文件内容。
`Plan` JSON：`plan_id,client_id,model,revision,expires_at,restart_required:bool,can_apply:bool,warnings:string[],files:FilePreview[]`。
`FilePreview` JSON：`path,action,changes:Change[]`。`Change`：`field,before,after`（字符串，秘密用 [redacted]）。只返回被改字段，不回显无关文件内容。

错误通过包导出 `ErrConflict`、`ErrInvalid`、`ErrUnavailable`（errors.Is 可判定）。计划最多16个、5分钟过期；文件上限1MiB，目录文件可以单独有界4MiB。记录配置 revision 与文件指纹，应用前双重比对。版本支持以显式兼容范围判定，未知/不支持时 can_apply=false 并解释，避免假成功。

Codex 使用专用 `model_providers.uart2llm`、`wire_api="responses"`、本地 /v1、`supports_websockets=false`、本地 token，并通过本工具拥有的 JSON 目录文件提供模型列表。不要改 auth.json、官方登录、permissions、MCP。需要保留 TOML 注释/无关表；必要第三方 TOML parser 由 E 管理 go.mod。

Claude 使用 settings.json 的本地 Anthropic 地址（默认 /anthropic；SDK追加/v1）、本地认证与默认模型，兼容版本 modelPicker。保留无关配置与值；配置作用域覆盖可见。计划必须在无兼容模型时拒绝。

绑定 token 由 credentials.Store 保存为本工具专用条目，引用使用保留前缀 `client-binding-`；A 的 Provider.Validate 拒绝此前缀以免与上游凭据槽混用。客户端文件只写本地 token，记录文件只保存引用。ResolveToken 仅认可活跃绑定并返回 client ID，常量时间比较；恢复成功撤销 token。旧全局 API token 仍由网关接受。

写入采用字段级补丁、私有备份、同目录临时文件、持久化操作状态及恢复；部分失败可见且可恢复。外部修改冲突保持原文；Restore 仅撤销当前仍等于本工具写入值的自有字段，冲突时不盲覆盖、不错误撤销仍需使用的 token。原文件不存在的恢复应明确处理；无关新内容必须保留。

## D：网关集成

`Gateway` 增加 `UsageLedger *usage.Store` 和 `ResolveClientToken func(string)(string,bool)`，二者为 nil 时旧行为完全可用。使用 UsageLedger 字段名以保留既有 `Usage(UsageQuery)` 方法；`admin.Server.Usage` 字段名不变。认证同时处理 Bearer 和 Anthropic x-api-key；两者同时存在须身份/凭据一致，不接受一个合法一个非法。旧 token 标为 legacy，绑定 token 标为 codex/claude。所有认证入口包括标准与管理代转的 models 路由需要兼容。

每个已认证且进入观测的请求结算一次 Record；记录 config revision、路由时不可变 provider/public/source/mapping，以及响应宣告模型。只有现有观察器实际收到完整 input/output usage 时记录 Tokens；实时估算不写入账本。成功/未知继续使用现有终态判断；取消/rejected 单独 outcome。无 secrets/body/query/header 写入账本。保持现有 /metrics 字段、流透传、不重放和容量测试。

## E：HTTP 与启动装配

`admin.Server` 增加 `Usage *usage.Store`、`Clients *clientconfig.Manager`；旧 New 签名不变。新路由必须在现有 origin/session/auth/写锁保护之后处理。测试未装配模块时返回503，不 panic。`cmd/uart2llm` 初始化 stateDir 下 usage.json 和 clients/，绑定对象到 Gateway/Server；关闭 Flush/Close。存储初始化异常应阻止覆盖坏文件并清晰报告，不静默删数据。

| 方法/路径（/admin/v1 下） | 请求/响应 |
|---|---|
| GET /catalog?client=codex|claude | `{models:catalog.Model[],revision:uint64}`；无client返回全部 |
| POST /catalog/discover | `{provider_id,revision}` → `{provider_id,revision,models:string[]}`；仅获取不修改映射 |
| POST /catalog/publish | `{provider_id,revision,models:string[]}` → 与 GET /providers 相同完整快照；使用CAS |
| GET /usage/requests | query → usage.Page |
| GET /usage/summary | query → usage.Summary |
| GET /clients | `{clients:Client[]}` |
| POST /clients/{codex|claude}/plan | PlanRequest → Plan |
| POST /clients/{id}/apply | ApplyRequest → Binding |
| POST /clients/{id}/restore | 空JSON → Binding |

usage query 支持 `start,end` RFC3339 UTC、`provider_id,model,client_id,protocol,outcome,group_by,offset,limit`。非法值400；limit默认50上限100；自定义范围最多31天。未指定范围最近24h。HTTP400 invalid、409 conflict、503 unavailable，沿用现有 error envelope。不接收任意文件路径。更新 OpenAPI。

## F：Web

新增 `usage.tsx`、`clients.tsx` 与必要纯逻辑测试，融入现有中文风格。增加“请求统计”入口，支持时间、provider/model/client/protocol/outcome 筛选、summary分组、明细分页、缺失/保存状态。旧总览保留。

接入应用页提供检测、选择模型、版本提示、脱敏预览、应用、恢复、重启提示；can_apply=false禁用应用。更换模型/版本/配置后清掉旧计划。未知结果和失败不能用成功提示掩盖。

服务商保存不再自动把全部发现模型发布；UI 显式获取候选、勾选后发布。保留已有配置流程 CAS、凭据保存失败提示及映射编辑；能力表单至少可声明 APIs/context_window/max_output_tokens。默认不把 OpenAI 当成已验证 Responses。将“优先级”说明为显示排序。

## 独立测试与交叉审查

实现者先运行模块测试；合并后独立代理分别负责：1）真实 httptest 上游的网关/API对账与无重放；2）配置故障/恢复/秘密边界；3）UI/契约和回归；4）整体规格与代码盲审。审查写入测试可以增加独立 *_cross_test.go / *.cross.test.ts 文件，不碰实现者尚在编辑的文件。所有发现须复现、修复、复测并记入最终验收记录。
