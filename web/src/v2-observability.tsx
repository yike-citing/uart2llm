import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import {
  InspectorEntry,
  InspectorEntrySummary,
  InspectorStatus,
  LocalSessionDetail,
  LocalSessionSummary,
  ModelPrice,
  PricingResponse,
  SeriesResult,
  SessionDetail,
  SessionSummary,
  SessionsPage,
  UsageFacets,
  UsagePage,
  UsageSummary,
  formatMicrosCost,
  formatSingleCost,
  operationError,
  outcomeLabels,
  usageSuccessRate,
} from './aggregation';
import { bytes, fmt, formatTokenCount } from './model';
import { AreaChart, Badge, Drawer, Segmented, ToggleSwitch, V2Icon } from './v2-primitives';

type ObsTab = 'ledger' | 'sessions' | 'local' | 'inspector';
type RangeKey = 'today' | '24h' | '7d' | '30d';

function queryBounds(range: RangeKey): { start: Date; end: Date; bucket: string } {
  const end = new Date();
  if (range === 'today') {
    const start = new Date(end);
    start.setHours(0, 0, 0, 0);
    return { start, end, bucket: 'hour' };
  }
  const hours = range === '24h' ? 24 : range === '7d' ? 24 * 7 : 24 * 30;
  return {
    start: new Date(end.getTime() - hours * 3600 * 1000),
    end,
    bucket: range === '24h' ? 'hour' : 'day',
  };
}

export function V2Observability({
  notify,
}: {
  notify: (kind: 'ok' | 'bad', text: string) => void;
}) {
  const [tab, setTab] = useState<ObsTab>('ledger');

  // Ledger state
  const [range, setRange] = useState<RangeKey>('24h');
  const [providerFilter, setProviderFilter] = useState('');
  const [modelFilter, setModelFilter] = useState('');
  const [clientFilter, setClientFilter] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState('');
  const [offset, setOffset] = useState(0);
  const [facets, setFacets] = useState<UsageFacets>({
    providers: [],
    models: [],
    clients: [],
    protocols: [],
    outcomes: [],
  });
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [page, setPage] = useState<UsagePage | null>(null);

  // Pricing Drawer state
  const [pricingOpen, setPricingOpen] = useState(false);
  const [pricing, setPricing] = useState<PricingResponse | null>(null);
  const [rule, setRule] = useState<ModelPrice>({
    model_pattern: '',
    currency: 'USD',
    input_per_m: 1,
    output_per_m: 3,
    cache_read_per_m: 0,
    cache_write_per_m: 0,
  });

  // Gateway multi-turn sessions
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState('');
  const [sessionDetail, setSessionDetail] = useState<SessionDetail | null>(null);

  // Local CLI sessions
  const [localFilter, setLocalFilter] = useState('');
  const [localList, setLocalList] = useState<LocalSessionSummary[]>([]);
  const [selectedLocalKey, setSelectedLocalKey] = useState('');
  const [localDetail, setLocalDetail] = useState<LocalSessionDetail | null>(null);

  // Live Request Inspector
  const [inspStatus, setInspStatus] = useState<InspectorStatus>({ enabled: false, count: 0, capacity: 100 });
  const [inspItems, setInspItems] = useState<InspectorEntrySummary[]>([]);
  const [inspDetail, setInspDetail] = useState<InspectorEntry | null>(null);

  const [loading, setLoading] = useState(false);

  const loadLedger = useCallback(async () => {
    setLoading(true);
    try {
      const { start, end, bucket } = queryBounds(range);
      const common = new URLSearchParams({ start: start.toISOString(), end: end.toISOString() });
      if (providerFilter) common.set('provider_id', providerFilter);
      if (modelFilter) common.set('model', modelFilter);
      if (clientFilter) common.set('client_id', clientFilter);
      if (outcomeFilter) common.set('outcome', outcomeFilter);

      const reqQ = new URLSearchParams(common);
      reqQ.set('offset', String(offset));
      reqQ.set('limit', '50');
      const serQ = new URLSearchParams(common);
      serQ.set('bucket', bucket);

      const [fRes, sRes, srRes, pRes] = await Promise.all([
        withDeadline((s) => request('/usage/facets?' + common.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/summary?' + common.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/series?' + serQ.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/requests?' + reqQ.toString(), 'GET', undefined, s)),
      ]);
      setFacets(fRes as UsageFacets);
      setSummary(sRes as UsageSummary);
      setSeries(srRes as SeriesResult);
      setPage(pRes as UsagePage);
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [range, providerFilter, modelFilter, clientFilter, outcomeFilter, offset, notify]);

  const loadSessions = useCallback(async () => {
    setLoading(true);
    try {
      const end = new Date();
      const start = new Date(end.getTime() - 14 * 24 * 3600 * 1000);
      const res = (await withDeadline((s) =>
        request(`/usage/sessions?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}&limit=60`, 'GET', undefined, s),
      )) as SessionsPage;
      const list = Array.isArray(res?.items) ? res.items : [];
      setSessions(list);
      if (list.length > 0 && !list.some((x) => x.session_id === selectedSessionId)) {
        setSelectedSessionId(list[0].session_id);
      }
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [selectedSessionId, notify]);

  const loadLocal = useCallback(async () => {
    setLoading(true);
    try {
      const q = localFilter ? `?client=${localFilter}&limit=80` : '?limit=80';
      const res = (await withDeadline((s) => request(`/local-sessions${q}`, 'GET', undefined, s))) as {
        items?: LocalSessionSummary[];
      };
      setLocalList(Array.isArray(res?.items) ? res.items : []);
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [localFilter, notify]);

  const loadInspector = useCallback(async () => {
    setLoading(true);
    try {
      const res = (await withDeadline((s) => request('/inspector', 'GET', undefined, s))) as {
        status?: InspectorStatus;
        items?: InspectorEntrySummary[];
      };
      if (res?.status) setInspStatus(res.status);
      setInspItems(Array.isArray(res?.items) ? res.items : []);
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    if (tab === 'ledger') void loadLedger();
    else if (tab === 'sessions') void loadSessions();
    else if (tab === 'local') void loadLocal();
    else void loadInspector();
  }, [tab, loadLedger, loadSessions, loadLocal, loadInspector]);

  useEffect(() => {
    if (tab !== 'sessions' || !selectedSessionId) {
      setSessionDetail(null);
      return;
    }
    void withDeadline((s) => request(`/usage/sessions/${encodeURIComponent(selectedSessionId)}`, 'GET', undefined, s))
      .then((res) => setSessionDetail(res as SessionDetail))
      .catch(() => setSessionDetail(null));
  }, [tab, selectedSessionId]);

  const openPricing = async () => {
    setPricingOpen(true);
    try {
      const res = (await withDeadline((s) => request('/pricing', 'GET', undefined, s))) as PricingResponse;
      setPricing(res);
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const saveOverrides = async (nextOverrides: ModelPrice[]) => {
    if (!pricing) return;
    try {
      const res = (await withDeadline((s) =>
        request('/pricing', 'PUT', { pricing: nextOverrides, revision: pricing.revision }, s),
      )) as PricingResponse;
      setPricing(res);
      notify('ok', '计费单价覆盖规则已保存');
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const buckets = series?.buckets || [];
  const serLabels = buckets.map((b) =>
    new Date(b.start).toLocaleString('zh-CN', range === 'today' || range === '24h' ? { hour: '2-digit', minute: '2-digit' } : { month: '2-digit', day: '2-digit' }),
  );
  const serLines = [
    { id: 'obs-in', label: '输入 Token', color: '#22d3ee', values: buckets.map((b) => b.input_tokens) },
    { id: 'obs-out', label: '输出 Token', color: '#818cf8', values: buckets.map((b) => b.output_tokens) },
    { id: 'obs-cache', label: '缓存命中', color: '#10b981', values: buckets.map((b) => b.cache_read_tokens) },
  ];

  const items = page?.items || [];

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>用量账单、会话与实时抓包</h1>
          <p>精确核算每次推理的 Token、首字延迟 TTFT、吞吐 TPS 与估算费用，支持本地 CLI 历史回溯与实时载荷调试。</p>
        </div>
        <div className="u2-page-actions">
          <Segmented
            ariaLabel="可观测性工作区"
            value={tab}
            onChange={setTab}
            options={[
              { id: 'ledger', label: '用量与计费' },
              { id: 'sessions', label: '网关多轮会话' },
              { id: 'local', label: '本机 CLI 历史' },
              { id: 'inspector', label: '实时抓包调试' },
            ]}
          />
          <button
            type="button"
            className="u2-btn"
            disabled={loading}
            onClick={() => {
              if (tab === 'ledger') void loadLedger();
              else if (tab === 'sessions') void loadSessions();
              else if (tab === 'local') void loadLocal();
              else void loadInspector();
            }}
          >
            <V2Icon name="refresh" size={15} />
            刷新
          </button>
        </div>
      </header>

      {tab === 'ledger' && (
        <>
          <section className="u2-panel">
            <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between' }}>
              <Segmented
                ariaLabel="时间区间"
                value={range}
                onChange={(r) => {
                  setOffset(0);
                  setRange(r);
                }}
                options={[
                  { id: 'today', label: '今日' },
                  { id: '24h', label: '近 24 小时' },
                  { id: '7d', label: '近 7 天' },
                  { id: '30d', label: '近 30 天' },
                ]}
              />

              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
                <select
                  className="u2-select sm"
                  style={{ width: 145 }}
                  aria-label="按供应商筛选"
                  value={providerFilter}
                  onChange={(e) => {
                    setOffset(0);
                    setProviderFilter(e.target.value);
                  }}
                >
                  <option value="">全部供应商</option>
                  {facets.providers.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </select>
                <select
                  className="u2-select sm"
                  style={{ width: 170 }}
                  aria-label="按模型筛选"
                  value={modelFilter}
                  onChange={(e) => {
                    setOffset(0);
                    setModelFilter(e.target.value);
                  }}
                >
                  <option value="">全部模型</option>
                  {facets.models.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
                <select
                  className="u2-select sm"
                  style={{ width: 130 }}
                  aria-label="按客户端筛选"
                  value={clientFilter}
                  onChange={(e) => {
                    setOffset(0);
                    setClientFilter(e.target.value);
                  }}
                >
                  <option value="">全部客户端</option>
                  {facets.clients.map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </select>
                <select
                  className="u2-select sm"
                  style={{ width: 110 }}
                  aria-label="按结果筛选"
                  value={outcomeFilter}
                  onChange={(e) => {
                    setOffset(0);
                    setOutcomeFilter(e.target.value);
                  }}
                >
                  <option value="">全部状态</option>
                  {facets.outcomes.map((o) => (
                    <option key={o} value={o}>
                      {outcomeLabels[o] || o}
                    </option>
                  ))}
                </select>
                <button type="button" className="u2-btn primary sm" onClick={() => void openPricing()}>
                  <V2Icon name="sliders" size={14} />
                  计费单价设置
                </button>
              </div>
            </div>

            <div className="u2-kv-grid">
              <div className="u2-kv">
                <span>请求总数 / 成功率</span>
                <strong className="mono">
                  {summary ? `${summary.total} 次 (${summary.total > 0 ? usageSuccessRate(summary) : '—'})` : '—'}
                </strong>
              </div>
              <div className="u2-kv">
                <span>总 Token（输入 / 缓存 / 输出）</span>
                <strong className="mono">
                  {summary
                    ? `${formatTokenCount(summary.tokens.total)} (${formatTokenCount(summary.tokens.input)} / ${formatTokenCount(summary.tokens.cache_read)} / ${formatTokenCount(summary.tokens.output)})`
                    : '—'}
                </strong>
              </div>
              <div className="u2-kv">
                <span>区间估算总费用</span>
                <strong className="mono">{summary ? formatMicrosCost(summary.cost_by_currency) : '—'}</strong>
              </div>
              <div className="u2-kv">
                <span>本地持久化库记录数</span>
                <strong className="mono">{summary ? `${summary.status.retained} 条` : '—'}</strong>
              </div>
            </div>

            <AreaChart series={serLines} labels={serLabels} emptyText="当前筛选条件下尚无时序样本。" height={185} />
          </section>

          <section className="u2-panel">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">请求账单明细</h2>
                <p className="u2-panel-sub">共 {page?.total ?? 0} 条记录，按结束时间倒序排列。</p>
              </div>
              <div style={{ display: 'flex', gap: 8 }}>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={offset === 0}
                  onClick={() => setOffset((o) => Math.max(0, o - 50))}
                >
                  上一页
                </button>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={!page || offset + items.length >= page.total}
                  onClick={() => setOffset((o) => o + 50)}
                >
                  下一页
                </button>
              </div>
            </div>
            <div className="u2-table-wrap">
              <table className="u2-table">
                <thead>
                  <tr>
                    <th>完成时间</th>
                    <th>客户端 / 供应商</th>
                    <th>模型 / 路由方式</th>
                    <th>状态</th>
                    <th>耗时 / TTFT / TPS</th>
                    <th>Token (入 / 缓 / 出)</th>
                    <th>费用</th>
                  </tr>
                </thead>
                <tbody>
                  {items.length === 0 ? (
                    <tr>
                      <td colSpan={7} style={{ textAlign: 'center', color: 'var(--text-muted)', padding: 24 }}>
                        当前筛选条件下无记录。
                      </td>
                    </tr>
                  ) : (
                    items.map((r) => (
                      <tr key={r.id}>
                        <td className="mono">{new Date(r.finished_at || r.started_at).toLocaleString('zh-CN')}</td>
                        <td>
                          <div>{r.client_id || 'api'}</div>
                          <div className="u2-hint">{r.provider_name || r.provider_id || 'default'}</div>
                        </td>
                        <td className="mono">
                          <div>
                            {r.public_model || r.source_model || '—'}
                            {r.bridged && (
                              <span style={{ marginLeft: 6 }}>
                                <Badge tone="accent">桥接</Badge>
                              </span>
                            )}
                          </div>
                          <div className="u2-hint">{r.endpoint}</div>
                        </td>
                        <td>
                          <Badge tone={r.outcome === 'succeeded' ? 'ok' : r.outcome === 'failed' || r.outcome === 'rejected' ? 'bad' : 'warn'}>
                            {outcomeLabels[r.outcome] || r.outcome} {r.http_status || ''}
                          </Badge>
                          {r.error_code && <div className="u2-err-text">{r.error_code}</div>}
                        </td>
                        <td className="mono">
                          <div>{Math.round(r.duration_ms)} ms</div>
                          <div className="u2-hint">
                            TTFT {r.ttft_ms != null ? `${Math.round(r.ttft_ms)}ms` : '—'} ·{' '}
                            {r.tps != null ? `${r.tps.toFixed(1)}/s` : '—'}
                          </div>
                        </td>
                        <td className="mono">
                          {r.tokens
                            ? `${formatTokenCount(r.tokens.input)} / ${formatTokenCount(r.tokens.cache_read)} / ${formatTokenCount(r.tokens.output)}`
                            : '—'}
                        </td>
                        <td className="mono">{formatSingleCost(r.cost_micros, r.currency)}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </section>
        </>
      )}

      {tab === 'sessions' && (
        <section className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">网关多轮会话流</h2>
              <p className="u2-panel-sub">按客户端 Session ID 自动聚合多轮对话轨迹、工具调用次数、延迟与累计花费。</p>
            </div>
          </div>
          <div className="u2-split-detail">
            <div className="u2-list-scroll">
              {sessions.length === 0 ? (
                <div className="u2-chart-empty">暂无多轮会话记录。</div>
              ) : (
                sessions.map((s) => (
                  <button
                    type="button"
                    key={s.session_id}
                    className={`u2-list-item ${selectedSessionId === s.session_id ? 'active' : ''}`}
                    onClick={() => setSelectedSessionId(s.session_id)}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                      <strong className="mono">{s.primary_model || s.session_id.slice(0, 12)}</strong>
                      <Badge tone={s.error_count > 0 ? 'warn' : 'ok'}>{s.turns} 轮</Badge>
                    </div>
                    <div className="u2-hint mono" style={{ fontSize: 11 }}>
                      {s.client_id} · {formatTokenCount(s.total_tokens)} tok · {formatMicrosCost(s.cost_by_currency)}
                    </div>
                    <div className="u2-hint" style={{ fontSize: 11 }}>
                      {new Date(s.last_at).toLocaleString('zh-CN')}
                    </div>
                  </button>
                ))
              )}
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {!sessionDetail ? (
                <div className="u2-chart-empty" style={{ height: 320 }}>
                  请选择左侧会话查看每轮调用瀑布流。
                </div>
              ) : (
                <>
                  <div className="u2-kv-grid">
                    <div className="u2-kv">
                      <span>Session ID</span>
                      <strong className="mono">{sessionDetail.summary.session_id}</strong>
                    </div>
                    <div className="u2-kv">
                      <span>轮次 / 工具调用</span>
                      <strong className="mono">
                        {sessionDetail.summary.turns} 轮 / {sessionDetail.summary.tool_calls} 次工具
                      </strong>
                    </div>
                    <div className="u2-kv">
                      <span>会话总费用</span>
                      <strong className="mono">{formatMicrosCost(sessionDetail.summary.cost_by_currency)}</strong>
                    </div>
                  </div>
                  <div className="u2-table-wrap">
                    <table className="u2-table">
                      <thead>
                        <tr>
                          <th>时间</th>
                          <th>模型</th>
                          <th>TTFT / TPS</th>
                          <th>Tokens</th>
                          <th>费用 / 状态</th>
                        </tr>
                      </thead>
                      <tbody>
                        {sessionDetail.records.map((r) => (
                          <tr key={r.id}>
                            <td className="mono">{new Date(r.finished_at || r.started_at).toLocaleTimeString('zh-CN')}</td>
                            <td className="mono">
                              {r.public_model || r.source_model}
                              {r.bridged && (
                                <span style={{ marginLeft: 5 }}>
                                  <Badge tone="accent">桥接</Badge>
                                </span>
                              )}
                            </td>
                            <td className="mono">
                              {Math.round(r.ttft_ms ?? r.duration_ms)}ms · {r.tps ? `${r.tps.toFixed(1)}/s` : '—'}
                            </td>
                            <td className="mono">{r.tokens ? formatTokenCount(r.tokens.total) : '—'}</td>
                            <td className="mono">
                              {formatSingleCost(r.cost_micros, r.currency)} · {outcomeLabels[r.outcome] || r.outcome}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
            </div>
          </div>
        </section>
      )}

      {tab === 'local' && (
        <section className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">本机 Claude / Codex 会话记录</h2>
              <p className="u2-panel-sub">只读扫描 ~/.claude 与 ~/.codex 本地对话轨迹，仅展示脱敏正文并过滤敏感令牌。</p>
            </div>
            <Segmented
              ariaLabel="本地历史筛选"
              value={(localFilter || 'all') as 'all' | 'claude' | 'codex'}
              onChange={(v) => setLocalFilter(v === 'all' ? '' : v)}
              options={[
                { id: 'all', label: '全部客户端' },
                { id: 'claude', label: 'Claude Code' },
                { id: 'codex', label: 'Codex' },
              ]}
            />
          </div>
          <div className="u2-split-detail">
            <div className="u2-list-scroll">
              {localList.length === 0 ? (
                <div className="u2-chart-empty">本机暂无可读的 ~/.claude 或 ~/.codex 会话文件。</div>
              ) : (
                localList.map((s) => {
                  const key = `${s.client}:${s.id}`;
                  return (
                    <button
                      type="button"
                      key={key}
                      className={`u2-list-item ${selectedLocalKey === key ? 'active' : ''}`}
                      onClick={() => {
                        setSelectedLocalKey(key);
                        void withDeadline((sig) =>
                          request(`/local-sessions/${s.client}/${encodeURIComponent(s.id)}`, 'GET', undefined, sig),
                        )
                          .then((res) => setLocalDetail(res as LocalSessionDetail))
                          .catch((e) => notify('bad', operationError(e)));
                      }}
                    >
                      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                        <Badge tone="accent">{s.client}</Badge>
                        <span className="u2-hint mono">{s.message_count} 条消息</span>
                      </div>
                      <strong style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {s.title || s.id}
                      </strong>
                      <span className="u2-hint mono" style={{ fontSize: 11 }}>
                        {bytes(s.size_bytes)} · {new Date(s.updated_at).toLocaleString('zh-CN')}
                      </span>
                    </button>
                  );
                })
              )}
            </div>

            <div className="u2-list-scroll">
              {!localDetail ? (
                <div className="u2-chart-empty" style={{ height: 320 }}>
                  选择左侧任意本机对话查看记录。
                </div>
              ) : (
                localDetail.messages.map((m, idx) => (
                  <div className="u2-panel" key={idx} style={{ padding: 12 }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <Badge tone={m.role === 'user' ? 'accent' : 'ok'}>{m.role}</Badge>
                      <span className="u2-hint mono">{m.model || ''}</span>
                    </div>
                    <pre className="u2-code-block" style={{ maxHeight: 220 }}>
                      {m.content}
                    </pre>
                  </div>
                ))
              )}
            </div>
          </div>
        </section>
      )}

      {tab === 'inspector' && (
        <section className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">
                实时抓包调试（按需 15 分钟内存环形缓冲区）
                <Badge tone={inspStatus.enabled ? 'ok' : 'neutral'} dot>
                  {inspStatus.enabled ? `捕获开启 (${inspStatus.count}/${inspStatus.capacity})` : '已关闭'}
                </Badge>
              </h2>
              <p className="u2-panel-sub">
                开启后记录最近 {inspStatus.capacity} 笔请求的完整脱敏 Headers 与 Body，到期自动清空。
              </p>
            </div>
            <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
              <ToggleSwitch
                label={inspStatus.enabled ? '抓包已启用' : '开启 15 分钟抓包'}
                checked={inspStatus.enabled}
                onChange={async (enabled) => {
                  try {
                    const res = (await withDeadline((s) =>
                      request('/inspector/toggle', 'POST', { enabled, ttl_minutes: 15 }, s),
                    )) as { status: InspectorStatus };
                    if (res?.status) setInspStatus(res.status);
                    await loadInspector();
                    notify('ok', enabled ? '已开启实时抓包（15 分钟后自动过期）' : '已停止抓包');
                  } catch (caught) {
                    notify('bad', operationError(caught));
                  }
                }}
              />
              <button
                type="button"
                className="u2-btn sm"
                disabled={inspItems.length === 0}
                onClick={async () => {
                  await withDeadline((s) => request('/inspector/clear', 'POST', {}, s));
                  setInspItems([]);
                  setInspDetail(null);
                  await loadInspector();
                }}
              >
                清空缓存
              </button>
            </div>
          </div>

          <div className="u2-split-detail">
            <div className="u2-list-scroll">
              {inspItems.length === 0 ? (
                <div className="u2-chart-empty">
                  {inspStatus.enabled ? '已就绪，发起模型请求后点击右上角「刷新」即可查看载荷。' : '请先打开「开启 15 分钟抓包」开关。'}
                </div>
              ) : (
                inspItems.map((item) => (
                  <button
                    type="button"
                    key={item.id}
                    className={`u2-list-item ${inspDetail?.id === item.id ? 'active' : ''}`}
                    onClick={() => {
                      void withDeadline((s) => request(`/inspector/${encodeURIComponent(item.id)}`, 'GET', undefined, s))
                        .then((res) => setInspDetail(res as InspectorEntry))
                        .catch((e) => notify('bad', operationError(e)));
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                      <strong className="mono">
                        {item.method} {item.path}
                      </strong>
                      <Badge tone={item.status >= 200 && item.status < 300 ? 'ok' : 'bad'}>{item.status}</Badge>
                    </div>
                    <div className="u2-hint mono" style={{ fontSize: 11 }}>
                      {item.public_model || item.source_model || '—'} · {item.duration_ms}ms · {bytes(item.req_bytes)} ➔{' '}
                      {bytes(item.resp_bytes)}
                    </div>
                  </button>
                ))
              )}
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {!inspDetail ? (
                <div className="u2-chart-empty" style={{ height: 320 }}>
                  点击左侧抓包条目检查脱敏请求/响应头与荷载。
                </div>
              ) : (
                <>
                  <div className="u2-grid-2">
                    <div>
                      <div className="u2-hint" style={{ marginBottom: 4 }}>
                        Request Headers（已脱敏）
                      </div>
                      <pre className="u2-code-block">{JSON.stringify(inspDetail.req_headers || {}, null, 2)}</pre>
                    </div>
                    <div>
                      <div className="u2-hint" style={{ marginBottom: 4 }}>
                        Response Headers
                      </div>
                      <pre className="u2-code-block">{JSON.stringify(inspDetail.resp_headers || {}, null, 2)}</pre>
                    </div>
                  </div>
                  <div>
                    <div className="u2-hint" style={{ marginBottom: 4 }}>
                      Request Payload {inspDetail.req_truncated ? '（已截断）' : ''}
                    </div>
                    <pre className="u2-code-block">{inspDetail.req_body || '（空）'}</pre>
                  </div>
                  <div>
                    <div className="u2-hint" style={{ marginBottom: 4 }}>
                      Response Payload {inspDetail.resp_truncated ? '（已截断）' : ''}
                    </div>
                    <pre className="u2-code-block">{inspDetail.resp_body || '（空）'}</pre>
                  </div>
                </>
              )}
            </div>
          </div>
        </section>
      )}

      {/* Pricing Override Drawer */}
      <Drawer
        open={pricingOpen}
        title="模型单价覆盖规则（每百万 Token）"
        subtitle="自定义模式会优先于内置价格表生效，支持通配符前缀（如 gpt-4*、deepseek*）。"
        onClose={() => setPricingOpen(false)}
      >
        <div className="u2-form-grid">
          <div className="u2-field">
            <label>模型匹配模式</label>
            <input
              className="u2-input mono"
              placeholder="例如 claude-sonnet-4* 或 gpt-4.1"
              value={rule.model_pattern}
              onChange={(e) => setRule((r) => ({ ...r, model_pattern: e.target.value }))}
            />
          </div>
          <div className="u2-field">
            <label>计价币种</label>
            <select
              className="u2-select"
              value={rule.currency}
              onChange={(e) => setRule((r) => ({ ...r, currency: e.target.value === 'CNY' ? 'CNY' : 'USD' }))}
            >
              <option value="USD">USD ($)</option>
              <option value="CNY">CNY (¥)</option>
            </select>
          </div>
          <div className="u2-field">
            <label>输入单价 / 1M</label>
            <input
              className="u2-input mono"
              type="number"
              step="0.01"
              value={rule.input_per_m}
              onChange={(e) => setRule((r) => ({ ...r, input_per_m: Number(e.target.value) }))}
            />
          </div>
          <div className="u2-field">
            <label>输出单价 / 1M</label>
            <input
              className="u2-input mono"
              type="number"
              step="0.01"
              value={rule.output_per_m}
              onChange={(e) => setRule((r) => ({ ...r, output_per_m: Number(e.target.value) }))}
            />
          </div>
        </div>
        <div>
          <button
            type="button"
            className="u2-btn primary sm"
            disabled={!rule.model_pattern.trim() || !pricing}
            onClick={() => {
              if (!pricing) return;
              const next = [...pricing.overrides.filter((x) => x.model_pattern !== rule.model_pattern.trim()), { ...rule, model_pattern: rule.model_pattern.trim() }];
              void saveOverrides(next);
            }}
          >
            保存 / 覆盖此规则
          </button>
        </div>

        <div className="u2-table-wrap">
          <table className="u2-table">
            <thead>
              <tr>
                <th>模式</th>
                <th>来源</th>
                <th>输入 / 输出 (/1M)</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {(pricing?.catalog || []).map((entry) => (
                <tr key={entry.model_pattern}>
                  <td className="mono">{entry.model_pattern}</td>
                  <td>
                    <Badge tone={entry.built_in ? 'neutral' : 'accent'}>{entry.built_in ? '内置' : '自定义'}</Badge>
                  </td>
                  <td className="mono">
                    {entry.currency === 'CNY' ? '¥' : '$'}
                    {fmt(entry.input_per_m, 2)} / {fmt(entry.output_per_m, 2)}
                  </td>
                  <td>
                    {!entry.built_in && pricing && (
                      <button
                        type="button"
                        className="u2-btn danger sm"
                        onClick={() => void saveOverrides(pricing.overrides.filter((x) => x.model_pattern !== entry.model_pattern))}
                      >
                        移除
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Drawer>
    </>
  );
}
