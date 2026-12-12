# UART2LLM Web 控制台 · 设计系统与交互规范

本文档约束 `web/src` 中所有页面的视觉与交互实现。新增或修改页面前请先阅读。

## 1. 文件结构

| 文件 | 职责 |
| :--- | :--- |
| `main.tsx` | 应用外壳：路由（hash）、实时遥测订阅、全局锁 `run()`、系统横幅、Toast、`ConfirmProvider` |
| `v2-shell.tsx` | 顶栏（综合状态芯片 + 链路弹层、忙碌指示、暂停、主题、刷新）、分组导航栏、Toast 栈、授权门 |
| `v2-primitives.tsx` | 组件库与 `UIContext` 类型 |
| `status.ts` | **唯一的链路状态来源** `buildLinkStatus()`：串口 → 配对 → 外网 → 模型 → 代理 |
| `theme.ts` | 主题清单与切换（`data-theme` + `data-family`） |
| `unsaved.ts` | `useUnsavedChanges(dirty)`：离开页面前提示未保存的输入 |
| `v2-<page>.tsx` | 各页面；页面专属样式写在 `styles/pages/<page>.css` |
| `model.ts` / `aggregation.ts` / `provider-flow.ts` / `api.ts` | 纯逻辑与接口层，**页面重构时不要修改其行为** |

## 2. 主题与令牌

- 主题：`dark`（默认）、`light`、`ocean` 深海、`aurora` 极光、`mist` 晨雾（Material You 形态），`glacier` 冰川、`nebula` 星云（Apple 毛玻璃形态），以及 `auto` 跟随系统。
- **禁止硬编码颜色、圆角、阴影**。只使用 `styles/tokens.css` 中的变量：
  - 背景：`--bg-canvas` `--bg-surface` `--bg-card` `--bg-elevated` `--bg-inset` `--bg-hover` `--bg-active`
  - 文字：`--text-primary` `--text-secondary` `--text-muted`
  - 强调：`--accent` `--accent-strong` `--on-accent` `--accent-soft` `--accent-line` `--nav-active-bg/fg`
  - 语义：`--ok` `--warn` `--bad` 及其 `-soft`
  - 图表：`--chart-1..4`（传给 `AreaChart` 的 `color: 'var(--chart-1)'`）
  - 形状：`--radius-xs/sm/md/lg/xl` `--radius-btn` `--radius-pill` `--control-h` `--control-h-sm`
  - 间距：`--sp-1..8`（4px 网格）；字号：`--fs-xs..3xl`
- 形态差异（Material 胶囊按钮、Cupertino 毛玻璃等）由 `html[data-family]` 选择器统一处理，页面无需判断主题。

## 3. 布局与工具类（`styles/base.css`）

`stack` / `stack-sm` / `stack-lg`（纵向）、`row` / `row-between` / `row-end` / `wrap` / `grow`（横向）、`grid-2/3/4/auto`、`grid-sidebar`（主栏 + 340px 侧栏）、`muted` `secondary` `mono` `truncate` `text-sm` `text-xs` `strong` `text-ok/warn/bad/accent`。

**尽量用工具类代替内联 `style={{…}}`**；只有动态数值（宽度百分比等）才使用内联样式。

## 4. 组件（`v2-primitives.tsx`）

| 组件 | 用途 |
| :--- | :--- |
| `PageHeader({title, subtitle, actions})` | 每页顶部标题区 |
| `Card({title, sub, icon, actions, footer, tone, variant:'flush'|'inset'})` | 内容分组；表格类内容用 `variant="flush"` |
| `Stat({label, value, unit, sub, icon})` | 指标卡 |
| `KV` / `KVRow` | 键值展示（网格 / 列表） |
| `EmptyState({icon, title, text, action, compact})` | 所有空状态 |
| `Banner({tone, title, actions, icon})` | 页面内需要用户处理的提示 |
| `Field({label, hint, error, aside})` | 表单项（包裹 `u2-input` / `u2-select` / `u2-textarea`） |
| `Tabs` | 页面内分区切换（键盘可用）；`Segmented` 只用于筛选/视图模式 |
| `ToggleSwitch` `Badge` `StatusDot` `Spinner` `SignalBars` `Meter` `ProgressBar` `Stepper` `CopyButton` | 原子组件 |
| `Drawer` / `Modal` | 叠加层（自带焦点管理、Esc 关闭） |
| `useConfirm()` | **替代 `window.confirm`**：`if (await confirm({title, message, confirmText, tone:'danger'})) …` |
| `usePopover()` | 点击外部/ Esc 自动关闭的弹层 |
| `AreaChart` `RankBars` | 图表（支持悬停读数） |
| `V2Icon` | 图标；可用名称见 `ICON_PATHS` |

按钮：`u2-btn` + `primary`（每个区域最多 1 个主操作）/ `tonal` / `ghost` / `danger` / `danger solid` / `sm` / `icon-only`。

列表行：`u2-row-item`（`-main` `-icon` `-title` `-actions`，状态 `active` / `selected`）。

## 5. 交互规则

1. **全局锁**：所有会修改后台或设备状态的操作都通过 `ui.run(fn, successText, label)` 执行。`label` 会显示在顶栏（例如「正在连接 COM4」）。锁定期间用 `ui.blocked` 禁用按钮。长时间操作（刷机、OTA）也必须放在 `run` 里。
2. **反馈**：结果只用 Toast（`notify`）；页面内 `Banner` 只用于需要用户继续处理的状态。不要同时弹 Toast 又渲染错误横幅。
3. **危险操作**（删除、重启、停止后台、刷写、切换有活动请求的串口）一律用 `useConfirm()`，说明后果，确认按钮用 `tone:'danger'`。
4. **保存模型**：
   - 单项开关和小表单 → 即时保存。
   - 多字段批量编辑 → 使用页面级吸底 `u2-savebar`（「N 项未保存 · 放弃 · 保存」），并调用 `useUnsavedChanges(dirty)`。
   - 有未保存改动时触发另一个提交动作 → 先用 `confirm` 询问「一并保存」。
5. **只提交改动过的字段**；数字输入用字符串草稿 + 校验（复用 `model.ts` 的 `hostFields`/`deviceFields` + `validateField`/`buildPatch`），清空不得变成 0。
6. **空状态必须给出下一步**（按钮跳转到能解决问题的页面）。
7. **轮询**：`document.hidden` 时暂停；目录类数据只在 `ui.config.revision` 变化时重新拉取。
8. **文案**：面向普通办公用户，避免内部术语（如 `Sec-2`）；状态用词与 `status.ts` 保持一致。
9. **可访问性**：可点击元素必须是 `<button>`/`<a>`；图标按钮带 `aria-label`；表单控件有可见标签或 `aria-label`。

## 6. 路由

`#dashboard` `#chat` `#clients` `#providers` `#hardware`（子标签：`#hardware` 连接 / `#hardware-network` 网络 / `#hardware-firmware` 固件与维护）`#observability` `#settings`。旧 hash 由 `main.tsx` 的 `HASH_ALIASES` 映射。

## 7. 测试

每个页面在 `v2-<page>.test.tsx` 中用 `renderToStaticMarkup` 做渲染断言，并对新增的纯函数做单元测试。`npm run build` 与 `npx vitest run` 必须通过。
