import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { Card, Icon } from './components';
import type { UIContext } from './pages';
import {
  Binding,
  CatalogModel,
  Client,
  Plan,
  bindingResult,
  canApplyPlan,
  formatMicrosCost,
  operationError,
  planKey,
  UsageSummary,
} from './aggregation';
import { activeUplinkLabel, bytes, fmt, localProtocolURLs, number, object } from './model';

const clientMeta: Record<string, { badge: string; desc: string; pathHint: string }> = {
  claude: { badge: 'Anthropic / Bridge', desc: '自动写入 settings.json 与模型选择器，支持原生 Anthropic 与 OpenAI 桥接', pathHint: '~/.claude/settings.json' },
  codex: { badge: 'Responses / Chat', desc: '自动生成 config.toml 与 uart2llm-models.json，智能切换 wire_api', pathHint: '~/.codex/config.toml' },
  opencode: { badge: 'OpenCode JSON', desc: '自动同步 provider.uart2llm 与主/快模型到 opencode.json', pathHint: '~/.config/opencode/opencode.json' },
};

async function copyText(value: string) {
  if (!navigator.clipboard) throw new Error('浏览器不支持自动复制，请手工选中复制。');
  await navigator.clipboard.writeText(value);
}

export function SwitchboardWorkspace({
  ui: u,
  onNavigate,
}: {
  ui: UIContext;
  onNavigate: (page: string) => void;
}) {
  const [clients, setClients] = useState<Client[]>([]);
  const [catalogByClient, setCatalogByClient] = useState<Record<string, CatalogModel[]>>({});
  const [catalogRev, setCatalogRev] = useState<number>(0);
  const [selectedModel, setSelectedModel] = useState<Record<string, string>>({});
  const [selectedFast, setSelectedFast] = useState<Record<string, string>>({});
  const [selectedWire, setSelectedWire] = useState<Record<string, string>>({});
  const [plan, setPlan] = useState<Plan | null>(null);
  const [planExpectedKey, setPlanExpectedKey] = useState('');
  const [lastResult, setLastResult] = useState<{ ok: boolean; text: string; binding?: Binding } | null>(null);
  const [todaySummary, setTodaySummary] = useState<UsageSummary | null>(null);
  const [tokenReveal, setTokenReveal] = useState('');
  const [busyClient, setBusyClient] = useState('');
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState('');

  const loadAll = useCallback(async () => {
    setLoading(true);
    setErr('');
    try {
      const end = new Date();
      const start = new Date(end.getTime() - 24 * 3600 * 1000);
      const [clientsRes, codexCat, claudeCat, openCat, sumRes] = await Promise.all([
        withDeadline((s) => request('/clients', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=codex&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=claude&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=opencode&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) =>
          request(
            `/usage/summary?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}`,
            'GET',
            undefined,
            s,
          ),
        ).catch(() => null),
      ]);
      const clientList = Array.isArray((clientsRes as { clients?: Client[] })?.clients)
        ? (clientsRes as { clients: Client[] }).clients
        : [];
      const cats: Record<string, CatalogModel[]> = {
        codex: Array.isArray((codexCat as { models?: CatalogModel[] })?.models) ? (codexCat as { models: CatalogModel[] }).models : [],
        claude: Array.isArray((claudeCat as { models?: CatalogModel[] })?.models) ? (claudeCat as { models: CatalogModel[] }).models : [],
        opencode: Array.isArray((openCat as { models?: CatalogModel[] })?.models) ? (openCat as { models: CatalogModel[] }).models : [],
      };
      setCatalogRev(Number((claudeCat as { revision?: number })?.revision ?? (codexCat as { revision?: number })?.revision ?? 0));
      setCatalogByClient(cats);
      setClients(clientList);
      setSelectedModel((prev) => {
        const next = { ...prev };
        for (const c of clientList) {
          const list = cats[c.id] || [];
          const bound = c.binding?.model;
          if (bound && list.some((m) => m.public_model === bound)) next[c.id] = bound;
          else if (!next[c.id] || !list.some((m) => m.public_model === next[c.id])) next[c.id] = list[0]?.public_model || '';
        }
        return next;
      });
      setSelectedFast((prev) => {
        const next = { ...prev };
        for (const c of clientList) {
          if (c.binding?.fast_model) next[c.id] = c.binding.fast_model;
          else if (next[c.id] === undefined) next[c.id] = '';
        }
        return next;
      });
      setSelectedWire((prev) => {
        const next = { ...prev };
        for (const c of clientList) {
          if (c.binding?.wire_api) next[c.id] = c.binding.wire_api;
          else if (next[c.id] === undefined) next[c.id] = '';
        }
        return next;
      });
      if (sumRes && typeof sumRes === 'object') setTodaySummary(sumRes as UsageSummary);
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll, u.config.revision]);

  useEffect(() => {
    if (!tokenReveal) return;
    const t = setTimeout(() => setTokenReveal(''), 30000);
    return () => clearTimeout(t);
  }, [tokenReveal]);

  const liveSwitch = async (client: Client) => {
    const model = selectedModel[client.id] || '';
    if (!model) return;
    setBusyClient(client.id);
    setErr('');
    try {
      const body: Record<string, string> = { model };
      if ((client.id === 'claude' || client.id === 'opencode') && selectedFast[client.id]) {
        body.fast_model = selectedFast[client.id];
      }
      if (client.id === 'codex' && selectedWire[client.id]) {
        body.wire_api = selectedWire[client.id];
      }
      const res = (await withDeadline((s) => request(`/clients/${client.id}/switch`, 'POST', body, s), undefined, 15000)) as Binding;
      setPlan(null);
      setLastResult({ ...bindingResult(res), binding: res });
      await loadAll();
      await u.readConfig();
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const previewPlan = async (client: Client) => {
    const model = selectedModel[client.id] || '';
    if (!model) return;
    setBusyClient(client.id);
    setErr('');
    try {
      const rev = Number(u.config.revision ?? catalogRev);
      const body: Record<string, unknown> = {
        model,
        version: client.version || '',
        revision: rev,
        switchboard: true,
      };
      if ((client.id === 'claude' || client.id === 'opencode') && selectedFast[client.id]) body.fast_model = selectedFast[client.id];
      if (client.id === 'codex' && selectedWire[client.id]) body.wire_api = selectedWire[client.id];
      const preview = (await withDeadline((s) => request(`/clients/${client.id}/plan`, 'POST', body, s))) as Plan;
      setPlan(preview);
      setPlanExpectedKey(planKey(client.id, model, client.version || '', rev));
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const applyPreview = async () => {
    if (!plan) return;
    setBusyClient(plan.client_id);
    setErr('');
    try {
      const res = (await withDeadline((s) => request(`/clients/${plan.client_id}/apply`, 'POST', { plan_id: plan.plan_id }, s))) as Binding;
      setPlan(null);
      setLastResult({ ...bindingResult(res), binding: res });
      await loadAll();
      await u.readConfig();
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const restoreClient = async (client: Client) => {
    setBusyClient(client.id);
    setErr('');
    try {
      const res = (await withDeadline((s) => request(`/clients/${client.id}/restore`, 'POST', {}, s))) as Binding;
      setPlan(null);
      setLastResult({ ...bindingResult(res, true), binding: res });
      await loadAll();
      await u.readConfig();
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const importLegacy = () =>
    void u.run(async () => {
      await request('/providers/import-legacy', 'POST', { revision: Number(u.config.revision ?? 0) });
      await u.readConfig();
      await loadAll();
    }, '已从旧版单上游设置导入服务商。');

  const d = object(u.state.device);
  const net = object(d.network);
  const llm = object(u.state.llm);
  const host = object(u.config.host);
  const totalPublished = Object.values(catalogByClient).reduce((acc, list) => Math.max(acc, list.length), 0);
  const urls = localProtocolURLs(u.config.effective_listeners?.api_listen);
  const poolOn = host.pool_enabled !== false;

  return (
    <div className="workbench-stack">
      <section className="health-strip" aria-label="系统实时运行概览">
        <div>
          <span>硬件链路</span>
          <strong>{u.state.connected ? `${u.kind === 'USB' ? '原生 USB' : u.kind} · ${u.state.connection?.port || '—'}` : '未连接设备'}</strong>
          <small>{u.state.paired ? (u.isFresh ? `PSRAM 空闲 ${bytes(d.memory?.psram_free)}` : '等待遥测刷新') : '等待配对'}</small>
        </div>
        <div>
          <span>上行网络</span>
          <strong>{u.isFresh ? activeUplinkLabel(net) : '—'}</strong>
          <small>{u.isFresh && net.address ? `设备 IP ${net.address}` : '连接后显示 IP 与信号'}</small>
        </div>
        <div>
          <span>网关并发与连接池</span>
          <strong>{`${u.active} / ${fmt(host.max_concurrent ?? 8)} 路`}</strong>
          <small>{poolOn ? `HTTP/2 + TLS 复用 · 排队 ${fmt(host.queue_timeout_seconds ?? 15)}s` : '直连模式（未启用连接池）'}</small>
        </div>
        <div>
          <span>近 24 小时用量</span>
          <strong>{todaySummary ? `${fmt(todaySummary.total)} 请求` : '—'}</strong>
          <small>{todaySummary ? `${fmt(todaySummary.tokens.total)} tokens · ${formatMicrosCost(todaySummary.cost_by_currency)}` : '暂无记录'}</small>
        </div>
      </section>

      {err && <div className="notice error" role="alert"><span>{err}</span><button onClick={() => setErr('')}>×</button></div>}
      {lastResult && (
        <div className={'notice ' + (lastResult.ok ? 'success' : 'warning')} role="status">
          <span>{lastResult.text}</span>
          <button onClick={() => setLastResult(null)}>×</button>
        </div>
      )}

      {!loading && totalPublished === 0 && (
        <Card
          className="onboarding-card"
          title="欢迎使用 uart2llm 一键切换工作台"
          description="像 CC Switch 一样，只需配置好上游服务商并发布模型，即可一键切换 Claude Code / Codex / OpenCode 到硬件安全通道。"
        >
          <div className="actions">
            <button className="primary" onClick={() => onNavigate('providers')}>
              <Icon name="sparkles" /> 从 14 个主流预设快速添加服务商
            </button>
            <button disabled={u.blocked} onClick={importLegacy}>
              导入旧版单上游配置
            </button>
            {!u.state.paired && (
              <button onClick={() => onNavigate('system')}>前往设备配对与 Wi-Fi</button>
            )}
          </div>
        </Card>
      )}

      <Card
        title="客户端一键切换台 (Live Switch)"
        description="选择每个 CLI 客户端要使用的公开模型并立即生效；Claude Code 支持直接桥接 DeepSeek / OpenAI 模型，Codex 支持 Responses 与 Chat 双模式。"
        action={
          <button disabled={loading || u.blocked} onClick={() => void loadAll()}>
            <Icon name="refresh" /> 刷新目录
          </button>
        }
      >
        <div className="switch-grid">
          {clients.map((client) => {
            const meta = clientMeta[client.id] || { badge: 'Client', desc: '', pathHint: client.config_path };
            const models = catalogByClient[client.id] || [];
            const selModel = selectedModel[client.id] || '';
            const currentModelObj = models.find((m) => m.public_model === selModel);
            const stateTone =
              client.state === 'active'
                ? 'badge-good'
                : client.state === 'drifted' || client.state === 'error'
                  ? 'badge-warn'
                  : 'badge-muted';
            const stateLabel =
              client.state === 'active'
                ? '已接管 Active'
                : client.state === 'drifted'
                  ? '外部已改动 Drifted'
                  : client.state === 'error'
                    ? '状态异常 Error'
                    : '未绑定 Unconfigured';
            const canSwitch = Boolean(selModel) && !u.blocked && busyClient !== client.id && (client.state === 'active' || client.state === 'unconfigured');
            const canRestore = Boolean(client.binding) && !u.blocked && busyClient !== client.id;

            return (
              <article className="client-card" key={client.id}>
                <div className="client-card-head">
                  <div>
                    <div className="client-title-row">
                      <h3>{client.name}</h3>
                      <span className={`badge ${stateTone}`}>{stateLabel}</span>
                    </div>
                    <small>{meta.desc}</small>
                  </div>
                  <span className="pill">{client.version ? `v${client.version}` : meta.badge}</span>
                </div>

                {client.binding && (
                  <div className="current-binding-box">
                    <span>当前路由模型</span>
                    <strong>{client.binding.model}</strong>
                    {client.binding.fast_model && <small>Fast: {client.binding.fast_model}</small>}
                    {client.binding.wire_api && <small>wire_api: {client.binding.wire_api}</small>}
                  </div>
                )}

                <div className="client-controls">
                  <label className="field">
                    主模型 (Primary Model)
                    <select
                      aria-label={`${client.name} 主模型`}
                      value={selModel}
                      disabled={models.length === 0 || busyClient === client.id}
                      onChange={(e) => setSelectedModel((prev) => ({ ...prev, [client.id]: e.target.value }))}
                    >
                      {!models.length && <option value="">暂无已发布的可用模型（请先在供应商页发布）</option>}
                      {models.map((m) => (
                        <option key={m.id || m.public_model} value={m.public_model}>
                          {m.public_model} · {m.provider_name || m.provider_id}
                          {m.bridged ? ' [桥接 OpenAI→Anthropic]' : m.wire_api ? ` [${m.wire_api}]` : ''}
                        </option>
                      ))}
                    </select>
                    {currentModelObj && (
                      <small className="tag-row">
                        <span className={`badge ${currentModelObj.bridged ? 'badge-bridged' : 'badge-native'}`}>
                          {currentModelObj.bridged ? '协议桥接 Anthropic→OpenAI' : `原生 ${currentModelObj.protocol.toUpperCase()}`}
                        </span>
                        {currentModelObj.metadata?.context_window ? (
                          <span className="badge badge-muted">{Math.round(currentModelObj.metadata.context_window / 1000)}K ctx</span>
                        ) : null}
                      </small>
                    )}
                  </label>

                  {(client.id === 'claude' || client.id === 'opencode') && (
                    <label className="field">
                      轻量 / 快速模型 (Haiku / small_model，可选)
                      <select
                        aria-label={`${client.name} 快速模型`}
                        value={selectedFast[client.id] || ''}
                        disabled={models.length === 0 || busyClient === client.id}
                        onChange={(e) => setSelectedFast((prev) => ({ ...prev, [client.id]: e.target.value }))}
                      >
                        <option value="">跟随主模型</option>
                        {models.map((m) => (
                          <option key={m.id || m.public_model} value={m.public_model}>
                            {m.public_model}
                          </option>
                        ))}
                      </select>
                    </label>
                  )}

                  {client.id === 'codex' && (
                    <label className="field">
                      Codex 接口模式 (wire_api)
                      <select
                        aria-label="Codex wire_api"
                        value={selectedWire[client.id] || ''}
                        disabled={busyClient === client.id}
                        onChange={(e) => setSelectedWire((prev) => ({ ...prev, [client.id]: e.target.value }))}
                      >
                        <option value="">自动识别（推荐：{currentModelObj?.wire_api || 'responses'}）</option>
                        <option value="responses">responses（OpenAI Responses API）</option>
                        <option value="chat">chat（Chat Completions 兼容，适合 DeepSeek/GLM/Qwen）</option>
                      </select>
                    </label>
                  )}
                </div>

                <small className="path-line">配置文件：{client.config_path || meta.pathHint}</small>
                {(client.state === 'drifted' || client.state === 'error') && (
                  <p className="field-error">检测到文件被外部改动或上次写入未完成，请先还原原配置再重新切换。</p>
                )}

                <div className="actions">
                  <button
                    className="primary"
                    disabled={!canSwitch}
                    onClick={() => void liveSwitch(client)}
                  >
                    <Icon name="zap" />
                    {busyClient === client.id ? '正在写入…' : client.state === 'active' ? '切换模型' : '一键接管'}
                  </button>
                  <button
                    disabled={!canSwitch}
                    onClick={() => void previewPlan(client)}
                  >
                    预览 Diff
                  </button>
                  {canRestore && (
                    <button
                      disabled={!canRestore}
                      onClick={() => void restoreClient(client)}
                    >
                      还原原配置
                    </button>
                  )}
                </div>
              </article>
            );
          })}
        </div>

        {plan && (
          <div className="client-preview" role="region" aria-label="变更预览">
            <div className="card-heading">
              <div>
                <h3>变更预览：{plan.client_id} → {plan.model}</h3>
                <small>有效期至 {new Date(plan.expires_at).toLocaleTimeString('zh-CN')} · 修改前已创建私有恢复备份</small>
              </div>
              <button onClick={() => setPlan(null)}>关闭预览</button>
            </div>
            {plan.warnings.length > 0 && (
              <ul className="warning-list">
                {plan.warnings.map((w, i) => (
                  <li key={i}>{w}</li>
                ))}
              </ul>
            )}
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>文件 / 动作</th>
                    <th>字段</th>
                    <th>原值</th>
                    <th>写入后</th>
                  </tr>
                </thead>
                <tbody>
                  {plan.files.flatMap((file) =>
                    file.changes.map((ch, idx) => (
                      <tr key={`${file.path}-${idx}`}>
                        <td><code>{file.path}</code><small>{file.action}</small></td>
                        <td><code>{ch.field}</code></td>
                        <td>{ch.before}</td>
                        <td><strong>{ch.after}</strong></td>
                      </tr>
                    )),
                  )}
                </tbody>
              </table>
            </div>
            <div className="actions">
              <button
                className="primary"
                disabled={
                  busyClient === plan.client_id ||
                  !canApplyPlan(plan, planKey(plan.client_id, plan.model, clients.find((c) => c.id === plan.client_id)?.version || '', plan.revision), planExpectedKey, Number(u.config.revision ?? plan.revision))
                }
                onClick={() => void applyPreview()}
              >
                确认应用到客户端
              </button>
            </div>
          </div>
        )}
      </Card>

      <Card
        title="通用本地接入地址 & API Token"
        description="Cursor / Cline / Cherry Studio 等其他工具可直接连接以下本机代理入口，所有上游请求仍严格经由 ESP32 发出。"
      >
        <div className="endpoint-grid">
          <div className="endpoint-item">
            <div>
              <strong>OpenAI 兼容入口</strong>
              <small>同时支持 Chat Completions 与 Responses API</small>
            </div>
            <div className="copy-box">
              <code>{urls.openai || '—'}</code>
              <button disabled={!urls.openai} onClick={() => void u.run(() => copyText(urls.openai), 'OpenAI 地址已复制。')}>
                <Icon name="copy" />
              </button>
            </div>
          </div>
          <div className="endpoint-item">
            <div>
              <strong>Anthropic Messages 入口</strong>
              <small>原生透传 Anthropic 或自动桥接到 OpenAI 服务商</small>
            </div>
            <div className="copy-box">
              <code>{urls.anthropicSDK || '—'}</code>
              <button disabled={!urls.anthropicSDK} onClick={() => void u.run(() => copyText(urls.anthropicSDK), 'Anthropic 地址已复制。')}>
                <Icon name="copy" />
              </button>
            </div>
          </div>
        </div>
        <div className="actions">
          <button
            className="primary"
            disabled={u.blocked}
            onClick={() =>
              void u.run(async () => {
                const v = object(await request('/api-token'));
                await copyText(String(v.token || ''));
              }, '本地 API Key 已复制到剪贴板。')
            }
          >
            复制本地 API Key
          </button>
          <button
            disabled={u.blocked}
            onClick={() =>
              void u.run(async () => {
                const v = object(await request('/api-token'));
                setTokenReveal(String(v.token || ''));
              }, '本地 API Key 将临时显示 30 秒。')
            }
          >
            <Icon name="eye" /> 临时查看
          </button>
        </div>
        {tokenReveal && (
          <div className="secret-box">
            <input readOnly value={tokenReveal} aria-label="本地 API Key" onFocus={(e) => e.currentTarget.select()} />
            <button onClick={() => setTokenReveal('')}>隐藏</button>
          </div>
        )}
      </Card>
    </div>
  );
}
