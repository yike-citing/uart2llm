import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import {
  CatalogModel,
  Client,
  Plan,
  bindingResult,
  canApplyPlan,
  operationError,
  planKey,
} from './aggregation';
import { localProtocolURLs, object } from './model';
import { Badge, Drawer, Segmented, UIContext, V2Icon, copyText } from './v2-primitives';

const clientMeta: Record<string, { title: string; subtitle: string; pathHint: string }> = {
  claude: {
    title: 'Claude Code',
    subtitle: '写入 ~/.claude/settings.json（自动支持原生 Anthropic 与 OpenAI 协议无缝桥接）',
    pathHint: '~/.claude/settings.json',
  },
  codex: {
    title: 'Codex CLI',
    subtitle: '写入 ~/.codex/config.toml 与 uart2llm-models.json，支持 Responses / Chat 切换',
    pathHint: '~/.codex/config.toml',
  },
  opencode: {
    title: 'OpenCode',
    subtitle: '同步 ~/.config/opencode/opencode.json 中的 provider.uart2llm 与主/快模型',
    pathHint: '~/.config/opencode/opencode.json',
  },
};

export function V2Clients({
  ui: u,
  notify,
}: {
  ui: UIContext;
  notify: (kind: 'ok' | 'bad', text: string) => void;
}) {
  const [clients, setClients] = useState<Client[]>([]);
  const [catalogByClient, setCatalogByClient] = useState<Record<string, CatalogModel[]>>({});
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
      const [cliRes, codexCat, claudeCat, openCat] = await Promise.all([
        withDeadline((s) => request('/clients', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=codex&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=claude&switchboard=1', 'GET', undefined, s)),
        withDeadline((s) => request('/catalog?client=opencode&switchboard=1', 'GET', undefined, s)),
      ]);
      const cliList = Array.isArray((cliRes as { clients?: Client[] })?.clients)
        ? (cliRes as { clients: Client[] }).clients
        : [];
      const cats: Record<string, CatalogModel[]> = {
        codex: Array.isArray((codexCat as { models?: CatalogModel[] })?.models) ? (codexCat as { models: CatalogModel[] }).models : [],
        claude: Array.isArray((claudeCat as { models?: CatalogModel[] })?.models) ? (claudeCat as { models: CatalogModel[] }).models : [],
        opencode: Array.isArray((openCat as { models?: CatalogModel[] })?.models) ? (openCat as { models: CatalogModel[] }).models : [],
      };
      setClients(cliList);
      setCatalogByClient(cats);
      setRevision(Number((claudeCat as { revision?: number })?.revision ?? (codexCat as { revision?: number })?.revision ?? 0));
      setModelSel((prev) => {
        const next = { ...prev };
        for (const c of cliList) {
          const list = cats[c.id] || [];
          const bound = c.binding?.model;
          if (bound && list.some((m) => m.public_model === bound)) next[c.id] = bound;
          else if (!next[c.id] || !list.some((m) => m.public_model === next[c.id])) next[c.id] = list[0]?.public_model || '';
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

  const liveSwitch = async (c: Client) => {
    const model = modelSel[c.id];
    if (!model) return;
    setBusyClient(c.id);
    try {
      const body: Record<string, string> = { model };
      if ((c.id === 'claude' || c.id === 'opencode') && fastSel[c.id]) body.fast_model = fastSel[c.id];
      if (c.id === 'codex' && wireSel[c.id]) body.wire_api = wireSel[c.id];
      const res = (await withDeadline((s) => request(`/clients/${c.id}/switch`, 'POST', body, s))) as {
        binding?: Client['binding'];
      };
      const outcome = res?.binding ? bindingResult(res.binding) : { ok: true, text: '客户端配置已应用。' };
      notify(outcome.ok ? 'ok' : 'bad', `${c.name || c.id}：${outcome.text}`);
      setPlan(null);
      await loadAll();
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const previewPlan = async (c: Client) => {
    const model = modelSel[c.id];
    if (!model) return;
    setBusyClient(c.id);
    try {
      const body: Record<string, unknown> = {
        model,
        revision,
        version: c.version || '',
        switchboard: true,
      };
      if ((c.id === 'claude' || c.id === 'opencode') && fastSel[c.id]) body.fast_model = fastSel[c.id];
      if (c.id === 'codex' && wireSel[c.id]) body.wire_api = wireSel[c.id];
      const result = (await withDeadline((s) => request(`/clients/${c.id}/plan`, 'POST', body, s))) as Plan;
      setPlan(result);
      setPlanExpected(planKey(c.id, model, c.version || '', revision));
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const applyPlan = async () => {
    if (!plan) return;
    setBusyClient(plan.client_id);
    try {
      const res = (await withDeadline((s) =>
        request(`/clients/${plan.client_id}/apply`, 'POST', { plan_id: plan.plan_id, revision: plan.revision }, s),
      )) as { binding?: Client['binding'] };
      const outcome = res?.binding ? bindingResult(res.binding) : { ok: true, text: '客户端配置已写入。' };
      notify(outcome.ok ? 'ok' : 'bad', outcome.text);
      setPlan(null);
      await loadAll();
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const restoreClient = async (c: Client) => {
    setBusyClient(c.id);
    try {
      const res = (await withDeadline((s) => request(`/clients/${c.id}/restore`, 'POST', {}, s))) as {
        binding?: Client['binding'];
      };
      const outcome = res?.binding ? bindingResult(res.binding, true) : { ok: true, text: '已恢复接入前配置。' };
      notify(outcome.ok ? 'ok' : 'bad', outcome.text);
      await loadAll();
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setBusyClient('');
    }
  };

  const urls = localProtocolURLs(u.config.effective_listeners?.api_listen);
  const canApply = plan
    ? canApplyPlan(
        plan,
        planKey(
          plan.client_id,
          modelSel[plan.client_id] || plan.model,
          clients.find((x) => x.id === plan.client_id)?.version || '',
          revision,
        ),
        planExpected,
        revision,
      )
    : false;

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>软件一键接入（自动完成凭据配置）</h1>
          <p>全自动为 Claude Code / Codex / OpenCode 写入配置并生成专属安全令牌，无需手动生成或复制任何密钥。</p>
        </div>
        <div className="u2-page-actions">
          <button type="button" className="u2-btn" disabled={loading} onClick={() => void loadAll()}>
            <V2Icon name="refresh" size={15} />
            重新检测本机客户端
          </button>
        </div>
      </header>

      <section className="u2-grid-3">
        {clients.map((c) => {
          const meta = clientMeta[c.id] || { title: c.name || c.id, subtitle: c.config_path, pathHint: c.config_path };
          const models = catalogByClient[c.id] || [];
          const isBound = c.binding?.state === 'active';
          const selected = modelSel[c.id] || '';
          const selectedObj = models.find((m) => m.public_model === selected);
          const busy = busyClient === c.id || u.blocked;

          return (
            <article className={`u2-client-card ${isBound ? 'bound' : ''}`} key={c.id}>
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">
                    {meta.title}
                    <Badge tone={isBound ? 'ok' : c.available ? 'neutral' : 'warn'} dot>
                      {isBound ? '已接管' : c.available ? '未接管' : '未安装 CLI'}
                    </Badge>
                  </h2>
                  <p className="u2-panel-sub">{meta.subtitle}</p>
                </div>
              </div>

              <div className="u2-kv-grid">
                <div className="u2-kv">
                  <span>配置文件路径</span>
                  <strong className="mono">{c.config_path || meta.pathHint}</strong>
                </div>
                <div className="u2-kv">
                  <span>当前模型 / 状态</span>
                  <strong className="mono">{c.binding?.model || (c.state === 'unconfigured' ? '尚未绑定' : c.state) || '尚未绑定'}</strong>
                </div>
              </div>

              <div className="u2-field">
                <label>
                  <span>主模型 (Primary Model)</span>
                  {selectedObj?.bridged && <Badge tone="accent">OpenAI ➔ Anthropic 桥接</Badge>}
                </label>
                <select
                  className="u2-select mono"
                  value={selected}
                  disabled={busy || models.length === 0}
                  onChange={(e) => setModelSel((p) => ({ ...p, [c.id]: e.target.value }))}
                >
                  {models.length === 0 ? (
                    <option value="">请先在「上游与模型」中发布模型</option>
                  ) : (
                    models.map((m) => (
                      <option key={m.id} value={m.public_model}>
                        {m.public_model} — {m.provider_name}
                        {m.bridged ? ' [自动桥接]' : ' [原生协议]'}
                      </option>
                    ))
                  )}
                </select>
              </div>

              {(c.id === 'claude' || c.id === 'opencode') && (
                <div className="u2-field">
                  <label>快速轻量模型 (Fast / Haiku 模型，可选)</label>
                  <select
                    className="u2-select mono"
                    value={fastSel[c.id] || ''}
                    disabled={busy || models.length === 0}
                    onChange={(e) => setFastSel((p) => ({ ...p, [c.id]: e.target.value }))}
                  >
                    <option value="">跟随主模型</option>
                    {models.map((m) => (
                      <option key={m.id} value={m.public_model}>
                        {m.public_model} ({m.provider_name})
                      </option>
                    ))}
                  </select>
                </div>
              )}

              {c.id === 'codex' && (
                <div className="u2-field">
                  <label>Codex Wire API 协议模式</label>
                  <Segmented
                    ariaLabel="Codex wire_api 模式"
                    value={(wireSel.codex || 'responses') as 'responses' | 'chat'}
                    onChange={(v) => setWireSel((p) => ({ ...p, codex: v }))}
                    options={[
                      { id: 'responses', label: 'Responses (推荐)' },
                      { id: 'chat', label: 'Chat Completions' },
                    ]}
                  />
                </div>
              )}

              {c.binding?.warnings?.length ? (
                <div className="u2-alert warn">
                  <span>{Array.from(new Set(c.binding.warnings)).join('；')}</span>
                </div>
              ) : null}

              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 'auto' }}>
                <button
                  type="button"
                  className="u2-btn primary"
                  disabled={busy || !selected}
                  onClick={() => void liveSwitch(c)}
                >
                  <V2Icon name="bolt" size={14} />
                  {busyClient === c.id ? '写入中…' : '一键热切换'}
                </button>
                <button type="button" className="u2-btn" disabled={busy || !selected} onClick={() => void previewPlan(c)}>
                  预览 Diff
                </button>
                <button
                  type="button"
                  className="u2-btn ghost"
                  disabled={busy || c.state === 'unconfigured'}
                  onClick={() => void restoreClient(c)}
                >
                  恢复原配置
                </button>
              </div>
            </article>
          );
        })}
      </section>

      {/* Manual SDK / Custom App Endpoints & Token */}
      <details className="u2-advanced">
        <summary>进阶：接入 Cherry Studio / Chatbox / Cursor 或 Python SDK（手动填写入口与令牌）</summary>
        <section className="u2-panel" style={{ border: 'none', padding: '6px 0 0', boxShadow: 'none', background: 'transparent' }}>
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">第三方工具 &amp; SDK 本地入口参数</h2>
              <p className="u2-panel-sub">如果使用除 Claude Code / Codex / OpenCode 以外的工具，可将下方本机入口与自动生成的令牌填入软件的自定义接口栏。</p>
            </div>
            <div style={{ display: 'flex', gap: 8 }}>
              <button
                type="button"
                className="u2-btn primary sm"
                disabled={u.blocked}
                onClick={() =>
                  void u.run(async () => {
                    const res = object(await request('/api-token'));
                    await copyText(String(res.token || ''));
                    notify('ok', '本机 API Key 已复制到剪贴板');
                  }, '本机 API Key 已复制。')
                }
              >
                <V2Icon name="copy" size={14} />
                复制本机 API Key
              </button>
              <button
                type="button"
                className="u2-btn sm"
                disabled={u.blocked}
                onClick={() =>
                  void u.run(async () => {
                    const res = object(await request('/api-token'));
                    setToken(String(res.token || ''));
                  }, '令牌将在 30 秒后自动隐藏。')
                }
              >
                <V2Icon name="eye" size={14} />
                临时显示 30s
              </button>
            </div>
          </div>

          {token && (
            <div className="u2-alert ok">
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, flex: 1, minWidth: 0 }}>
                <span className="u2-hint">本机 API Key：</span>
                <code className="mono" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                  {token}
                </code>
              </div>
              <button type="button" className="u2-btn sm" onClick={() => setToken('')}>
                隐藏
              </button>
            </div>
          )}

          <div className="u2-grid-3">
            {[
              { label: 'OpenAI 统一入口 (/v1)', val: urls.openai, hint: '自动分流 Chat Completions 与 Responses' },
              { label: 'Anthropic SDK Base URL', val: urls.anthropicSDK, hint: 'Claude SDK / Cursor 填入此处（不含 /v1）' },
              { label: 'Anthropic HTTP 完整前缀', val: urls.anthropicHTTP, hint: '直接调用 /messages 等 REST 端点' },
            ].map((item) => (
              <div className="u2-kv" key={item.label}>
                <span>{item.label}</span>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginTop: 4 }}>
                  <code className="mono" style={{ fontSize: 12, wordBreak: 'break-all' }}>
                    {item.val || '等待监听地址…'}
                  </code>
                  <button
                    type="button"
                    className="u2-btn sm icon-only"
                    aria-label={`复制 ${item.label}`}
                    disabled={!item.val}
                    onClick={() =>
                      void copyText(item.val)
                        .then(() => notify('ok', `已复制 ${item.label}`))
                        .catch((e) => notify('bad', operationError(e)))
                    }
                  >
                    <V2Icon name="copy" size={14} />
                  </button>
                </div>
                <span style={{ marginTop: 4 }}>{item.hint}</span>
              </div>
            ))}
          </div>
        </section>
      </details>

      <Drawer
        open={Boolean(plan)}
        title={`配置写入预览 · ${plan?.client_id || ''}`}
        subtitle={plan ? `目标模型：${plan.model} · 配置版本 r${plan.revision}` : ''}
        onClose={() => setPlan(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setPlan(null)}>
              取消
            </button>
            <button type="button" className="u2-btn primary" disabled={!canApply || Boolean(busyClient)} onClick={() => void applyPlan()}>
              确认写入配置并自动备份
            </button>
          </>
        }
      >
        {plan && (
          <>
            {plan.warnings?.length ? (
              <div className="u2-alert warn">
                <span>{Array.from(new Set(plan.warnings)).join('；')}</span>
              </div>
            ) : null}
            {plan.files.map((f) => (
              <div className="u2-panel" key={f.path} style={{ padding: 12 }}>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                  <code className="mono" style={{ fontSize: 12 }}>
                    {f.path}
                  </code>
                  <Badge tone="accent">{f.action}</Badge>
                </div>
                {f.changes.length === 0 ? (
                  <span className="u2-hint">内容无需变更或全量生成。</span>
                ) : (
                  <div className="u2-table-wrap">
                    <table className="u2-table">
                      <thead>
                        <tr>
                          <th>字段</th>
                          <th>原值</th>
                          <th>新值（脱敏）</th>
                        </tr>
                      </thead>
                      <tbody>
                        {f.changes.map((ch, idx) => (
                          <tr key={idx}>
                            <td className="mono">{ch.field}</td>
                            <td className="mono">{ch.before || '—'}</td>
                            <td className="mono" style={{ color: 'var(--accent)' }}>
                              {ch.after}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            ))}
          </>
        )}
      </Drawer>
    </>
  );
}
