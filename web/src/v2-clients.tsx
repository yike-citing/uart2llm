import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { CatalogModel, Client, Plan, bindingResult, canApplyPlan, operationError, planKey } from './aggregation';
import { localProtocolURLs, object } from './model';
import { Badge, Banner, Card, CopyButton, Drawer, EmptyState, Notify, PageHeader, Segmented, UIContext, V2Icon, copyText, useConfirm } from './v2-primitives';

const clientMeta: Record<string, { title: string; blurb: string; pathHint: string }> = {
  claude: { title: 'Claude Code', blurb: '写入 settings.json，OpenAI 兼容模型自动桥接为 Anthropic 协议', pathHint: '~/.claude/settings.json' },
  codex: { title: 'Codex CLI', blurb: '写入 config.toml 与模型目录，支持 Responses / Chat 两种协议', pathHint: '~/.codex/config.toml' },
  opencode: { title: 'OpenCode', blurb: '同步 opencode.json 中的 provider.uart2llm 与主/快模型', pathHint: '~/.config/opencode/opencode.json' },
};

export function localizeClientWarning(w: string): string {
  const s = w.trim();
  if (/^Codex 0\.159\.0 matches/i.test(s)) return 'Codex 0.159.0 与已验证的配置模板一致，重启后请确认实际运行正常。';
  if (/^Codex CLI version was not detected/i.test(s)) return '未在系统 PATH 中检测到 Codex 命令行（已发现配置目录），仍可直接写入用户级 config.toml 与模型目录。';
  if (/^Codex .+ has not been separately verified/i.test(s)) return '当前 Codex 版本未经单独模板验证，如遇行为差异请查看配置预览。';
  if (/^Claude Code 2\.1\.243 matches/i.test(s)) return 'Claude Code 2.1.243 与已验证的模型列表模板一致，重启后请确认实际效果。';
  if (/^Claude Code CLI version was not detected/i.test(s)) return '未在系统 PATH 中检测到 Claude Code CLI，将直接写入用户级 settings.json。';
  if (/^Claude Code .+ has not been separately verified/i.test(s)) return '当前 Claude Code 版本未经单独模板验证，必要时请检查 settings.json。';
  if (/^OpenCode CLI version was not detected/i.test(s)) return '未在系统 PATH 中检测到 OpenCode CLI，将直接写入用户级 opencode.json。';
  if (/^OpenCode .+ configured/i.test(s)) return '已按本地 uart2llm 服务商方式配置 OpenCode。';
  if (/Codex profiles, per-profile config files/i.test(s)) return '项目级配置、profile 或命令行参数可能会覆盖用户级设置，重启客户端后请确认实际生效配置。';
  if (/The dedicated provider uses a local binding token/i.test(s)) return '专用 uart2llm 服务商使用本机绑定令牌；其他服务商与官方登录不受影响。';
  if (/Claude project, local, managed/i.test(s)) return '项目级、本地级或命令行设置可能覆盖用户级模型与环境变量，应用后请核对生效配置。';
  if (/Claude model aliases/i.test(s)) return 'Claude 的默认/快速模型别名已指向所选模型，跨服务商时请留意模型能力差异。';
  if (/Inherited environment variables/i.test(s)) return '已存在的系统环境变量、apiKeyHelper 或自定义认证头可能会影响鉴权，重启后请确认登录状态。';
  if (/ANTHROPIC_AUTH_TOKEN and ANTHROPIC_API_KEY/i.test(s)) return '为保持身份一致，已同时写入本机绑定令牌到 ANTHROPIC_AUTH_TOKEN 与 ANTHROPIC_API_KEY；官方登录与其他设置保持不变。';
  if (/Selected model routes through Anthropic-to-OpenAI/i.test(s)) return '当前模型会通过本机代理自动进行 Anthropic → OpenAI 协议桥接。';
  if (/OpenCode workspace-level/i.test(s)) return '工作区级 opencode.json 或环境变量可能会覆盖用户级配置。';
  if (/Restart the client and its background/i.test(s)) return '修改完成后请重启对应客户端（及其后台服务）以加载新配置；多文件将逐个写入并自动备份原文件。';
  return s;
}

function localizeDiffValue(v: string | undefined): string {
  if (!v) return '—';
  if (v === '[absent]') return '无（新增）';
  if (v === '[redacted]') return '已脱敏隐藏';
  if (v === '[value omitted: large field]') return '已省略长字段';
  if (v === '[native model catalog]') return '自动生成模型目录';
  return v;
}

function localizeFileAction(action: string): string {
  if (action === 'create') return '新建文件';
  if (action === 'update') return '更新文件';
  return action;
}

function renderDiffAfter(field: string, raw: string | undefined): React.ReactNode {
  if (!raw || raw === '[redacted]' || raw === '[absent]' || raw === '[value omitted: large field]' || raw === '[native model catalog]') {
    return localizeDiffValue(raw);
  }
  const trimmed = raw.trim();
  if (trimmed.length > 80 && trimmed.startsWith('{') && trimmed.endsWith('}')) {
    try {
      const parsed = JSON.parse(trimmed);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        const count = Object.keys(parsed as Record<string, unknown>).length;
        const summary = field.endsWith('.models') ? `已包含 ${count} 个模型定义（点击展开 / 收起 JSON）` : `已包含 ${count} 项配置（点击展开 / 收起 JSON）`;
        return (
          <details className="u2-advanced" style={{ textAlign: 'left' }}>
            <summary style={{ padding: '6px 10px', fontSize: 'var(--fs-xs)' }}>{summary}</summary>
            <pre className="u2-code-block" style={{ maxHeight: 240, fontSize: 11 }}>{JSON.stringify(parsed, null, 2)}</pre>
          </details>
        );
      }
    } catch {
      /* fallback to plain string */
    }
  }
  return localizeDiffValue(raw).replace(/([\\/])/g, '$1\u200b');
}

export type ClientSelection = { model: string; fast: string; wire: string };

/** Describes what "应用" would change compared with the currently bound configuration. */
export function clientPendingChange(client: Pick<Client, 'id' | 'binding'>, sel: ClientSelection): { changed: boolean; items: string[] } {
  const b = client.binding;
  const bound = b?.state === 'active';
  const items: string[] = [];
  if (!bound) {
    if (sel.model) items.push(`接管并使用 ${sel.model}`);
    return { changed: Boolean(sel.model), items };
  }
  if (sel.model && sel.model !== b?.model) items.push(`主模型 ${b?.model || '—'} → ${sel.model}`);
  if ((client.id === 'claude' || client.id === 'opencode') && sel.fast !== (b?.fast_model || '')) {
    items.push(`快速模型 ${b?.fast_model || '跟随主模型'} → ${sel.fast || '跟随主模型'}`);
  }
  if (client.id === 'codex' && sel.wire && sel.wire !== (b?.wire_api || 'responses')) {
    items.push(`协议 ${b?.wire_api || 'responses'} → ${sel.wire}`);
  }
  return { changed: items.length > 0, items };
}

export function V2Clients({ ui: u, notify, onNavigate }: { ui: UIContext; notify: Notify; onNavigate?: (page: string) => void }) {
  const confirm = useConfirm();
  const [clients, setClients] = useState<Client[]>([]);
  const [catalogByClient, setCatalogByClient] = useState<Record<string, CatalogModel[]>>({});
  const [providerReadyMap, setProviderReadyMap] = useState<Record<string, boolean>>({});
  const [revision, setRevision] = useState(0);
  const [modelSel, setModelSel] = useState<Record<string, string>>({});
  const [fastSel, setFastSel] = useState<Record<string, string>>({});
  const [wireSel, setWireSel] = useState<Record<string, string>>({});
  const [busyClient, setBusyClient] = useState('');
  const [loading, setLoading] = useState(true);
  const [plan, setPlan] = useState<Plan | null>(null);
  const [planExpected, setPlanExpected] = useState('');
  const [token, setToken] = useState('');

  useEffect(() => {
    if (!token) return;
    const t = setTimeout(() => setToken(''), 30000);
    return () => clearTimeout(t);
  }, [token]);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cliRes, codexCat, claudeCat, openCat, provRes] = await Promise.all([
        withDeadline((s) => request('/clients', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=codex&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=claude&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=opencode&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/providers', 'GET', undefined, s)).catch(() => null),
      ]);
      if (provRes) {
        const provList = Array.isArray(object(provRes).providers) ? (object(provRes).providers as Record<string, unknown>[]) : [];
        const pMap: Record<string, boolean> = {};
        for (const p of provList) {
          const pid = String(p.id || '').trim();
          if (pid) pMap[pid] = Boolean(p.credential_set || p.ready);
        }
        setProviderReadyMap(pMap);
      }
      const list = (v: unknown) => (Array.isArray((v as { models?: CatalogModel[] })?.models) ? (v as { models: CatalogModel[] }).models : []);
      const cliList = Array.isArray((cliRes as { clients?: Client[] })?.clients) ? (cliRes as { clients: Client[] }).clients : [];
      const cats: Record<string, CatalogModel[]> = { codex: list(codexCat), claude: list(claudeCat), opencode: list(openCat) };
      setClients(cliList);
      setCatalogByClient(cats);
      setRevision(Number((claudeCat as { revision?: number })?.revision ?? (codexCat as { revision?: number })?.revision ?? 0));
      setModelSel((prev) => {
        const next = { ...prev };
        for (const c of cliList) {
          const models = cats[c.id] || [];
          const bound = c.binding?.model;
          if (bound && models.some((m) => m.public_model === bound)) next[c.id] = bound;
          else if (!next[c.id] || !models.some((m) => m.public_model === next[c.id])) next[c.id] = models[0]?.public_model || '';
        }
        return next;
      });
      setFastSel((prev) => {
        const next = { ...prev };
        for (const c of cliList) {
          if (c.binding?.fast_model !== undefined) next[c.id] = c.binding.fast_model || '';
          else if (next[c.id] === undefined) next[c.id] = '';
        }
        return next;
      });
      setWireSel((prev) => {
        const next = { ...prev };
        for (const c of cliList) {
          if (c.binding?.wire_api) next[c.id] = c.binding.wire_api;
          else if (next[c.id] === undefined) next[c.id] = c.id === 'codex' ? 'responses' : '';
        }
        return next;
      });
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void loadAll();
  }, [loadAll, u.config.revision]);

  const titleOf = (c: Client) => clientMeta[c.id]?.title || c.name || c.id;

  const withClientLock = async (c: { id: string }, label: string, fn: () => Promise<void>) => {
    setBusyClient(c.id);
    try {
      await u.run(
        async () => {
          try {
            await fn();
          } catch (caught) {
            // Keep the integration-specific wording (e.g. 409 "重新检测并预览").
            throw new Error(operationError(caught));
          }
        },
        '',
        label,
      );
    } finally {
      setBusyClient('');
    }
  };

  const bodyFor = (c: Client, extra: Record<string, unknown> = {}) => {
    const body: Record<string, unknown> = { model: modelSel[c.id], ...extra };
    if ((c.id === 'claude' || c.id === 'opencode') && fastSel[c.id]) body.fast_model = fastSel[c.id];
    if (c.id === 'codex' && wireSel[c.id]) body.wire_api = wireSel[c.id];
    return body;
  };

  const extractBinding = (res: unknown): NonNullable<Client['binding']> | null => {
    if (!res || typeof res !== 'object') return null;
    const obj = res as Record<string, unknown>;
    if (obj.binding && typeof obj.binding === 'object') return obj.binding as NonNullable<Client['binding']>;
    if (typeof obj.state === 'string') return obj as unknown as NonNullable<Client['binding']>;
    return null;
  };

  const applySwitch = async (c: Client) => {
    const devNet = object(u.state.device?.network);
    const deviceReady = Boolean(u.state.connected && u.state.paired && u.isFresh && devNet.connected);
    const selModel = (catalogByClient[c.id] || []).find((m) => m.public_model === modelSel[c.id]);
    const missingKey = Boolean(selModel?.provider_id && providerReadyMap[selModel.provider_id] === false);
    if (!deviceReady || !c.available || missingKey) {
      const reasons: string[] = [];
      if (missingKey) reasons.push(`所选模型所属服务商「${selModel?.provider_name || selModel?.provider_id}」尚未配置 API Key，接管后暂时无法调用模型。`);
      if (!deviceReady) reasons.push('当前开发板尚未连接或未连上外网，此时接管会导致该工具暂时无法调用大模型（可随时点击「恢复原配置」还原）。');
      if (!c.available) reasons.push(`未在系统 PATH 中检测到 ${titleOf(c)} 命令，仍可提前写入本地配置文件。`);
      const ok = await confirm({
        title: `确认现在接管 ${titleOf(c)}？`,
        message: reasons.join('\n'),
        confirmText: '仍要接管',
        cancelText: '暂不接管',
        tone: 'danger',
      });
      if (!ok) return;
    }
    await withClientLock(c, `正在写入 ${titleOf(c)} 配置`, async () => {
      const res = await withDeadline((s) => request(`/clients/${c.id}/switch`, 'POST', bodyFor(c), s));
      const binding = extractBinding(res);
      const outcome = binding ? bindingResult(binding) : { ok: true, text: '客户端配置已应用。' };
      notify(outcome.ok ? 'ok' : 'bad', `${titleOf(c)}：${outcome.text}`);
      setPlan(null);
      await loadAll();
    });
  };

  const previewPlan = (c: Client) =>
    withClientLock(c, `正在生成 ${titleOf(c)} 改动预览`, async () => {
      const result = (await withDeadline((s) =>
        request(`/clients/${c.id}/plan`, 'POST', bodyFor(c, { revision, version: c.version || '', switchboard: true }), s),
      )) as Plan;
      setPlan(result);
      setPlanExpected(planKey(c.id, modelSel[c.id], c.version || '', revision));
    });

  const applyPlan = () => {
    if (!plan) return;
    void withClientLock({ id: plan.client_id }, '正在写入配置', async () => {
      const res = await withDeadline((s) => request(`/clients/${plan.client_id}/apply`, 'POST', { plan_id: plan.plan_id }, s));
      const binding = extractBinding(res);
      const outcome = binding ? bindingResult(binding) : { ok: true, text: '客户端配置已写入。' };
      notify(outcome.ok ? 'ok' : 'bad', outcome.text);
      setPlan(null);
      await loadAll();
    });
  };

  const restoreClient = async (c: Client) => {
    const ok = await confirm({
      title: `恢复 ${titleOf(c)} 的原配置？`,
      message: '将用接入前自动备份的配置文件覆盖当前配置，该客户端将不再经过本机代理。',
      confirmText: '恢复原配置',
      tone: 'danger',
    });
    if (!ok) return;
    await withClientLock(c, `正在恢复 ${titleOf(c)} 配置`, async () => {
      const res = await withDeadline((s) => request(`/clients/${c.id}/restore`, 'POST', {}, s));
      const binding = extractBinding(res);
      const outcome = binding ? bindingResult(binding, true) : { ok: true, text: '已恢复接入前配置。' };
      notify(outcome.ok ? 'ok' : 'bad', outcome.text);
      await loadAll();
    });
  };

  const urls = localProtocolURLs(u.config.effective_listeners?.api_listen);
  const canApply = plan
    ? canApplyPlan(
        plan,
        planKey(plan.client_id, modelSel[plan.client_id] || plan.model, clients.find((x) => x.id === plan.client_id)?.version || '', revision),
        planExpected,
        revision,
      )
    : false;

  return (
    <div className="stack-lg">
      <PageHeader
        title="编程工具接入"
        subtitle="一键为 Claude Code / Codex / OpenCode 写入本机代理配置，无需手动复制密钥。"
        actions={
          <button type="button" className="u2-btn" disabled={loading} onClick={() => void loadAll()}>
            <V2Icon name="refresh" size={15} />
            重新检测
          </button>
        }
      />

      {loading && clients.length === 0 ? (
        <div className="grid-3">
          {[0, 1, 2].map((i) => (
            <div key={i} className="u2-card">
              <div className="u2-skeleton" style={{ height: 20, width: '40%' }} />
              <div className="u2-skeleton" style={{ height: 14 }} />
              <div className="u2-skeleton" style={{ height: 36 }} />
            </div>
          ))}
        </div>
      ) : clients.length === 0 ? (
        <EmptyState icon="plug" title="未检测到可接入的客户端" text="请确认本机已安装 Claude Code、Codex 或 OpenCode 后点击「重新检测」。" />
      ) : (
        <section className="grid-3 u2-client-grid">
          {clients.map((c) => {
            const meta = clientMeta[c.id] || { title: c.name || c.id, blurb: c.config_path, pathHint: c.config_path };
            const models = catalogByClient[c.id] || [];
            const bound = c.binding?.state === 'active';
            const stateError = c.state === 'error' || c.binding?.state === 'error';
            const stateDrifted = c.state === 'drifted' || c.binding?.state === 'drifted';
            const canRestore = Boolean(c.binding && c.binding.state !== 'unconfigured' && c.binding.state !== 'restored');
            const badgeTone = stateError ? 'bad' : stateDrifted ? 'warn' : bound ? 'ok' : c.available ? 'neutral' : 'warn';
            const badgeLabel = stateError ? '配置异常' : stateDrifted ? '外部已改动' : bound ? '已接管' : !c.available ? '未安装' : '未接管';
            const sel: ClientSelection = { model: modelSel[c.id] || '', fast: fastSel[c.id] || '', wire: wireSel[c.id] || '' };
            const pending = clientPendingChange(c, sel);
            const selectedObj = models.find((m) => m.public_model === sel.model);
            const busy = busyClient === c.id;
            const disabled = busy || u.blocked;
            return (
              <article key={c.id} className={`u2-card u2-client-card ${bound ? 'bound' : ''}`}>
                <div className="u2-card-head">
                  <div className="u2-card-heading">
                    <span className="u2-card-icon">
                      <V2Icon name="terminal" size={18} />
                    </span>
                    <div style={{ minWidth: 0 }}>
                      <h2 className="u2-card-title">{meta.title}</h2>
                      <p className="u2-card-sub">{meta.blurb}</p>
                    </div>
                  </div>
                  <Badge tone={badgeTone} dot>
                    {badgeLabel}
                  </Badge>
                </div>

                <div className="u2-client-path-wrap">
                  <div className="u2-client-path mono" title={c.config_path || meta.pathHint}>
                    <V2Icon name="logs" size={13} />
                    <span className="truncate">{c.config_path || meta.pathHint}</span>
                  </div>
                  {c.available && !c.version && !bound ? (
                    <span className="u2-hint">已检测到配置目录（未在 PATH 检测到命令行）</span>
                  ) : !c.available && !bound ? (
                    <span className="u2-hint">未检测到配置目录与命令行（可提前新建用户级配置）</span>
                  ) : null}
                </div>

                <div className="u2-client-state">
                  <span className="u2-hint">当前生效</span>
                  <strong className="mono truncate">{bound ? c.binding?.model : '未经过本机代理'}</strong>
                  {pending.changed && bound && (
                    <div className="u2-client-pending">
                      {pending.items.map((t) => (
                        <span key={t}>
                          <V2Icon name="arrow" size={12} /> {t}
                        </span>
                      ))}
                    </div>
                  )}
                </div>

                {models.length === 0 ? (
                  <EmptyState
                    compact
                    text="还没有可供此工具使用的模型。"
                    action={
                      onNavigate && (
                        <button type="button" className="u2-btn sm tonal" onClick={() => onNavigate('providers')}>
                          去添加模型
                        </button>
                      )
                    }
                  />
                ) : (
                  <div className="stack-sm">
                    <div className="u2-field">
                      <label htmlFor={`model-${c.id}`}>
                        <span>主模型</span>
                        {selectedObj?.bridged && <Badge tone="accent">协议桥接</Badge>}
                      </label>
                      <select
                        id={`model-${c.id}`}
                        className="u2-select mono"
                        value={sel.model}
                        disabled={disabled}
                        onChange={(e) => setModelSel((p) => ({ ...p, [c.id]: e.target.value }))}
                      >
                        {models.map((m) => (
                          <option key={m.id} value={m.public_model}>
                            {m.public_model} — {m.provider_name}
                          </option>
                        ))}
                      </select>
                    </div>
                    {(c.id === 'claude' || c.id === 'opencode') && (
                      <div className="u2-field">
                        <label htmlFor={`fast-${c.id}`}>快速模型（可选）</label>
                        <select
                          id={`fast-${c.id}`}
                          className="u2-select mono"
                          value={sel.fast}
                          disabled={disabled}
                          onChange={(e) => setFastSel((p) => ({ ...p, [c.id]: e.target.value }))}
                        >
                          <option value="">跟随主模型</option>
                          {models.map((m) => (
                            <option key={m.id} value={m.public_model}>
                              {m.public_model} — {m.provider_name}
                            </option>
                          ))}
                        </select>
                      </div>
                    )}
                    {c.id === 'codex' && (
                      <div className="u2-field">
                        <span className="u2-field-label">接口协议</span>
                        <Segmented
                          ariaLabel="Codex 接口协议"
                          value={(sel.wire || 'responses') as 'responses' | 'chat'}
                          disabled={disabled}
                          onChange={(v) => setWireSel((p) => ({ ...p, codex: v }))}
                          options={[
                            { id: 'responses', label: 'Responses（推荐）' },
                            { id: 'chat', label: 'Chat Completions' },
                          ]}
                        />
                      </div>
                    )}
                  </div>
                )}

                {selectedObj?.provider_id && providerReadyMap[selectedObj.provider_id] === false ? (
                  <Banner tone="warn">
                    所选模型所属服务商「{selectedObj.provider_name || selectedObj.provider_id}」尚未配置 API Key，请先前往「模型服务」补充密钥。
                  </Banner>
                ) : null}
                {c.message && (stateError || stateDrifted) ? <Banner tone={stateError ? 'bad' : 'warn'}>{c.message}</Banner> : null}
                {c.binding?.warnings?.length ? (
                  <Banner tone="warn" title="注意事项">
                    <ul style={{ margin: 0, paddingLeft: 18 }}>
                      {Array.from(new Set(c.binding.warnings.map(localizeClientWarning))).map((w) => (
                        <li key={w}>{w}</li>
                      ))}
                    </ul>
                  </Banner>
                ) : null}

                <div className="u2-card-foot u2-client-actions">
                  <button type="button" className="u2-btn ghost sm" disabled={disabled || !canRestore} onClick={() => void restoreClient(c)}>
                    恢复原配置
                  </button>
                  <span className="grow" />
                  <button type="button" className="u2-btn sm" disabled={disabled || !sel.model} onClick={() => void previewPlan(c)}>
                    预览改动
                  </button>
                  <button
                    type="button"
                    className={`u2-btn ${c.available || bound ? 'primary ' : ''}sm`}
                    disabled={disabled || !sel.model || !pending.changed}
                    title={!c.available && !bound ? '未检测到命令行安装，点击可提前写入配置文件' : undefined}
                    onClick={() => void applySwitch(c)}
                  >
                    {busy ? '写入中…' : bound ? '应用' : '一键接管'}
                  </button>
                </div>
              </article>
            );
          })}
        </section>
      )}

      <Card title="其他工具 / SDK 手动接入" sub="Cherry Studio、Chatbox、Cursor 或 Python SDK 等：把下面的地址和本机 API Key 填入软件的自定义接口设置。" icon="link">
        <div className="u2-endpoint-list">
          {[
            { label: 'OpenAI 兼容地址', val: urls.openai, hint: '同时支持 Chat Completions 与 Responses' },
            { label: 'Anthropic SDK Base URL', val: urls.anthropicSDK, hint: 'Claude SDK / Cursor 等填写此地址（不含 /v1）' },
            { label: 'Anthropic HTTP 前缀', val: urls.anthropicHTTP, hint: '直接调用 /messages 等 REST 接口' },
          ].map((item) => (
            <div className="u2-endpoint-row" key={item.label}>
              <div className="stack-xs grow">
                <span className="strong text-sm">{item.label}</span>
                <span className="u2-hint">{item.hint}</span>
              </div>
              <code className="u2-inline-code u2-endpoint-value">{item.val || '等待监听地址…'}</code>
              <CopyButton value={item.val} label={`复制 ${item.label}`} notify={notify} iconOnly />
            </div>
          ))}
          <div className="u2-endpoint-row">
            <div className="stack-xs grow">
              <span className="strong text-sm">本机 API Key</span>
              <span className="u2-hint">仅对本机代理有效，不是上游服务商的密钥。</span>
            </div>
            <code className="u2-inline-code u2-endpoint-value">{token || '••••••••••••••••'}</code>
            <button
              type="button"
              className="u2-btn ghost sm"
              disabled={u.blocked}
              onClick={() =>
                void u.run(
                  async () => {
                    if (token) {
                      setToken('');
                      return;
                    }
                    const res = object(await request('/api-token'));
                    setToken(String(res.token || ''));
                  },
                  '',
                  '正在读取本机 API Key',
                )
              }
            >
              <V2Icon name="eye" size={14} />
              {token ? '隐藏' : '显示 30 秒'}
            </button>
            <button
              type="button"
              className="u2-btn ghost sm icon-only"
              aria-label="复制本机 API Key"
              title="复制本机 API Key"
              disabled={u.blocked}
              onClick={() =>
                void u.run(
                  async () => {
                    const res = object(await request('/api-token'));
                    await copyText(String(res.token || ''));
                  },
                  '本机 API Key 已复制。',
                  '正在复制本机 API Key',
                )
              }
            >
              <V2Icon name="copy" size={14} />
            </button>
          </div>
        </div>
      </Card>

      <Drawer
        open={Boolean(plan)}
        title={`改动预览 · ${plan ? clientMeta[plan.client_id]?.title || plan.client_id : ''}`}
        subtitle={plan ? `目标模型 ${plan.model}${plan.revision > 0 ? ` · 配置版本 r${plan.revision}` : ''}${plan.restart_required ? ' · 需重启客户端生效' : ''}` : ''}
        width={780}
        onClose={() => setPlan(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setPlan(null)}>
              取消
            </button>
            <button type="button" className="u2-btn primary" disabled={!canApply || Boolean(busyClient) || u.blocked} onClick={applyPlan}>
              确认写入（自动备份原文件）
            </button>
          </>
        }
      >
        {plan && (
          <>
            {!plan.can_apply && <Banner tone="bad">当前预览不可应用，请重新检测后再试。</Banner>}
            {plan.warnings?.length ? (
              <Banner tone="warn" title="配置变更注意事项">
                <ul style={{ margin: 0, paddingLeft: 18 }}>
                  {Array.from(new Set(plan.warnings.map(localizeClientWarning))).map((w) => (
                    <li key={w}>{w}</li>
                  ))}
                </ul>
              </Banner>
            ) : null}
            {plan.files.map((f) => {
              const isCatalogOnly = f.changes.length === 1 && f.changes[0].after === '[native model catalog]';
              return (
                <Card key={f.path} variant="flush" title={<span className="mono text-sm break">{f.path}</span>} actions={<Badge tone="accent">{localizeFileAction(f.action)}</Badge>}>
                  {f.changes.length === 0 ? (
                    <p className="u2-hint" style={{ padding: '0 20px 16px' }}>
                      内容无需变更或将完整生成。
                    </p>
                  ) : isCatalogOnly ? (
                    <p className="u2-hint" style={{ padding: '0 20px 16px', lineHeight: 1.6 }}>
                      将自动生成原生模型能力目录文件（包含已发布模型的上下文窗口、输出上限与工具调用支持），不会修改你的其他配置。
                    </p>
                  ) : (
                    <div className="u2-table-wrap">
                      <table className="u2-table">
                        <thead>
                          <tr>
                            <th>字段</th>
                            <th className="u2-diff-nowrap">原值</th>
                            <th>新值（已脱敏）</th>
                          </tr>
                        </thead>
                        <tbody>
                          {f.changes.map((ch, idx) => (
                            <tr key={`${ch.field}-${idx}`}>
                              <td className="mono" style={{ verticalAlign: 'top', wordBreak: 'normal', overflowWrap: 'break-word', minWidth: 200 }}>
                                {ch.field.replace(/([._])/g, '$1\u200b')}
                              </td>
                              <td className={`mono muted ${ch.before === '[absent]' || ch.before === '[redacted]' ? 'u2-diff-nowrap' : ''}`} style={{ verticalAlign: 'top' }}>
                                {localizeDiffValue(ch.before)}
                              </td>
                              <td className={`mono text-accent ${ch.after === '[redacted]' ? 'u2-diff-nowrap' : ''}`} style={{ verticalAlign: 'top', wordBreak: 'normal', overflowWrap: 'break-word' }}>
                                {renderDiffAfter(ch.field, ch.after)}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </Card>
              );
            })}
          </>
        )}
      </Drawer>
    </div>
  );
}
