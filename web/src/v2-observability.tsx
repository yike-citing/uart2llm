import React, { useCallback, useEffect, useRef, useState } from 'react';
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
  UsageRecord,
  UsageSummary,
  clientDisplayName,
  errorCodeDisplay,
  fillSeriesBuckets,
  formatLatencyMs,
  formatMicrosCost,
  formatSingleCost,
  operationError,
  outcomeLabels,
  usageSuccessRate,
} from './aggregation';
import { Obj, bytes, fmt, formatAdaptiveTokens, object } from './model';
import { MarkdownView } from './markdown';
import {
  AreaChart,
  Badge,
  Card,
  CopyButton,
  Drawer,
  EmptyState,
  Field,
  KV,
  KVRow,
  Notify,
  PageHeader,
  Segmented,
  Spinner,
  Stat,
  Tabs,
  ToggleSwitch,
  V2Icon,
  useConfirm,
} from './v2-primitives';

type ObsTab = 'ledger' | 'sessions' | 'local' | 'logs' | 'inspector';
type RangeKey = 'today' | '24h' | '7d' | '30d';
const PAGE_SIZE = 50;

function queryBounds(range: RangeKey): { start: Date; end: Date; bucket: string } {
  const end = new Date();
  if (range === 'today') {
    const start = new Date(end);
    start.setHours(0, 0, 0, 0);
    return { start, end, bucket: 'hour' };
  }
  const hours = range === '24h' ? 24 : range === '7d' ? 24 * 7 : 24 * 30;
  return { start: new Date(end.getTime() - hours * 3600 * 1000), end, bucket: range === '24h' ? 'hour' : 'day' };
}

/* ---------- Pure helpers (exported for tests) ---------- */

export function outcomeTone(outcome: string): 'ok' | 'bad' | 'warn' {
  if (outcome === 'succeeded') return 'ok';
  if (outcome === 'failed' || outcome === 'rejected') return 'bad';
  return 'warn';
}

export function pageLabel(offset: number, count: number, total: number): string {
  if (total <= 0 || count <= 0) return '共 0 条';
  return `第 ${offset + 1}–${offset + count} 条 / 共 ${total} 条`;
}

export function validatePriceRule(rule: ModelPrice): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!rule.model_pattern.trim()) errors.model_pattern = '请填写模型匹配模式';
  for (const key of ['input_per_m', 'output_per_m', 'cache_read_per_m', 'cache_write_per_m'] as const) {
    const v = rule[key];
    if (v === undefined) continue;
    if (!Number.isFinite(v) || v < 0) errors[key] = '请输入不小于 0 的数字';
  }
  return errors;
}

const emptyRule: ModelPrice = { model_pattern: '', currency: 'USD', input_per_m: 1, output_per_m: 3, cache_read_per_m: 0, cache_write_per_m: 0 };

export function V2Observability({ notify, onNavigate: _onNavigate }: { notify: Notify; onNavigate?: (page: string) => void }) {
  const confirm = useConfirm();
  const [tab, setTab] = useState<ObsTab>('ledger');
  const [loading, setLoading] = useState(false);

  // Ledger
  const [range, setRangeState] = useState<RangeKey>(() => {
    try {
      const saved = localStorage.getItem('u2_range');
      if (saved === 'today' || saved === '24h' || saved === '7d' || saved === '30d') return saved;
    } catch {
      /* ignore */
    }
    return '24h';
  });
  const setRange = (next: RangeKey) => {
    setRangeState(next);
    try {
      localStorage.setItem('u2_range', next);
    } catch {
      /* ignore */
    }
  };
  const [providerFilter, setProviderFilter] = useState('');
  const [modelFilter, setModelFilter] = useState('');
  const [clientFilter, setClientFilter] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState('');
  const [offset, setOffset] = useState(0);
  const [facets, setFacets] = useState<UsageFacets>({ providers: [], models: [], clients: [], protocols: [], outcomes: [] });
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [page, setPage] = useState<UsagePage | null>(null);
  const [record, setRecord] = useState<UsageRecord | null>(null);

  // Pricing
  const [pricingOpen, setPricingOpen] = useState(false);
  const [pricing, setPricing] = useState<PricingResponse | null>(null);
  const [rule, setRule] = useState<ModelPrice>(emptyRule);
  const [ruleErrors, setRuleErrors] = useState<Record<string, string>>({});

  // Gateway sessions
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState('');
  const [sessionDetail, setSessionDetail] = useState<SessionDetail | null>(null);

  // Local CLI history (opt-in scan)
  const [localAuthorized, setLocalAuthorized] = useState(false);
  const [localFilter, setLocalFilter] = useState<'all' | 'claude' | 'codex'>('all');
  const [localList, setLocalList] = useState<LocalSessionSummary[]>([]);
  const [selectedLocalKey, setSelectedLocalKey] = useState('');
  const [localDetail, setLocalDetail] = useState<LocalSessionDetail | null>(null);

  // Runtime logs
  const [runLogs, setRunLogs] = useState<Obj>({});
  const [logSource, setLogSource] = useState<'all' | 'host' | 'device'>('all');
  const [logLevel, setLogLevel] = useState('');
  const [autoLogs, setAutoLogs] = useState(false);
  const [providerNames, setProviderNames] = useState<Record<string, string>>({});

  // Inspector
  const [inspStatus, setInspStatus] = useState<InspectorStatus>({ enabled: false, count: 0, capacity: 100 });
  const [inspItems, setInspItems] = useState<InspectorEntrySummary[]>([]);
  const [inspDetail, setInspDetail] = useState<InspectorEntry | null>(null);
  const reqSeqRef = useRef({ ledger: 0, sessions: 0, local: 0, localDetail: 0, inspector: 0, inspDetail: 0 });

  const loadLedger = useCallback(async () => {
    const seq = ++reqSeqRef.current.ledger;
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
      reqQ.set('limit', String(PAGE_SIZE));
      const serQ = new URLSearchParams(common);
      serQ.set('bucket', bucket);
      const [fRes, sRes, srRes, pRes] = await Promise.all([
        withDeadline((s) => request('/usage/facets?' + common.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/summary?' + common.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/series?' + serQ.toString(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/requests?' + reqQ.toString(), 'GET', undefined, s)),
      ]);
      if (seq !== reqSeqRef.current.ledger) return;
      setFacets(fRes as UsageFacets);
      setSummary(sRes as UsageSummary);
      setSeries(srRes as SeriesResult);
      setPage(pRes as UsagePage);
    } catch (caught) {
      if (seq === reqSeqRef.current.ledger) notify('bad', operationError(caught));
    } finally {
      if (seq === reqSeqRef.current.ledger) setLoading(false);
    }
  }, [range, providerFilter, modelFilter, clientFilter, outcomeFilter, offset, notify]);

  // B3: the list no longer depends on the selection, so clicking a session only loads its detail.
  const loadSessions = useCallback(async () => {
    const seq = ++reqSeqRef.current.sessions;
    setLoading(true);
    try {
      const end = new Date();
      const start = new Date(end.getTime() - 14 * 24 * 3600 * 1000);
      const res = (await withDeadline((s) =>
        request(`/usage/sessions?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}&limit=60`, 'GET', undefined, s),
      )) as SessionsPage;
      if (seq !== reqSeqRef.current.sessions) return;
      const list = Array.isArray(res?.items) ? res.items : [];
      setSessions(list);
      setSelectedSessionId((prev) => (list.some((x) => x.session_id === prev) ? prev : list[0]?.session_id || ''));
    } catch (caught) {
      if (seq === reqSeqRef.current.sessions) notify('bad', operationError(caught));
    } finally {
      if (seq === reqSeqRef.current.sessions) setLoading(false);
    }
  }, [notify]);

  const loadLocal = useCallback(async () => {
    const seq = ++reqSeqRef.current.local;
    setLoading(true);
    try {
      const q = localFilter !== 'all' ? `?client=${localFilter}&limit=80` : '?limit=80';
      const res = (await withDeadline((s) => request(`/local-sessions${q}`, 'GET', undefined, s))) as { items?: LocalSessionSummary[] };
      if (seq !== reqSeqRef.current.local) return;
      const list = Array.isArray(res?.items) ? res.items : [];
      setLocalList(list);
      setSelectedLocalKey((prev) => {
        if (!prev || list.some((s) => `${s.client}:${s.id}` === prev)) return prev;
        setLocalDetail(null);
        return '';
      });
    } catch (caught) {
      if (seq === reqSeqRef.current.local) notify('bad', operationError(caught));
    } finally {
      if (seq === reqSeqRef.current.local) setLoading(false);
    }
  }, [localFilter, notify]);

  const loadInspector = useCallback(
    async (silent = false) => {
      const seq = ++reqSeqRef.current.inspector;
      if (!silent) setLoading(true);
      try {
        const res = (await withDeadline((s) => request('/inspector', 'GET', undefined, s))) as { status?: InspectorStatus; items?: InspectorEntrySummary[] };
        if (seq !== reqSeqRef.current.inspector) return;
        if (res?.status) setInspStatus(res.status);
        setInspItems(Array.isArray(res?.items) ? res.items : []);
      } catch (caught) {
        if (!silent && seq === reqSeqRef.current.inspector) notify('bad', operationError(caught));
      } finally {
        if (!silent && seq === reqSeqRef.current.inspector) setLoading(false);
      }
    },
    [notify],
  );

  const loadRunLogs = useCallback(async () => {
    setLoading(true);
    try {
      const v = object(await withDeadline((s) => request('/logs?after=0', 'GET', undefined, s)));
      setRunLogs(v);
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    if (tab === 'ledger') void loadLedger();
  }, [tab, loadLedger]);
  useEffect(() => {
    if (tab === 'sessions') void loadSessions();
  }, [tab, loadSessions]);
  useEffect(() => {
    if (tab === 'local' && localAuthorized) void loadLocal();
  }, [tab, localAuthorized, loadLocal]);
  useEffect(() => {
    if (tab === 'logs') void loadRunLogs();
  }, [tab, loadRunLogs]);
  useEffect(() => {
    if (tab === 'inspector') void loadInspector();
  }, [tab, loadInspector]);

  useEffect(() => {
    if (tab !== 'sessions' || !selectedSessionId) {
      setSessionDetail(null);
      return;
    }
    let alive = true;
    void withDeadline((s) => request(`/usage/sessions/${encodeURIComponent(selectedSessionId)}`, 'GET', undefined, s))
      .then((res) => {
        if (alive) setSessionDetail(res as SessionDetail);
      })
      .catch(() => {
        if (alive) setSessionDetail(null);
      });
    return () => {
      alive = false;
    };
  }, [tab, selectedSessionId]);

  useEffect(() => {
    let alive = true;
    void request('/providers')
      .then((res) => {
        if (!alive) return;
        const list = Array.isArray(object(res).providers) ? (object(res).providers as Obj[]) : [];
        const map: Record<string, string> = {};
        for (const p of list) {
          const id = String(p.id || '').trim();
          const name = String(p.display_name || id).trim();
          if (id) map[id] = name;
        }
        setProviderNames(map);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  useEffect(() => {
    if (tab !== 'logs' || !autoLogs) return;
    const timer = setInterval(() => {
      if (!document.hidden) void loadRunLogs();
    }, 5000);
    return () => clearInterval(timer);
  }, [tab, autoLogs, loadRunLogs]);

  // Inspector auto-refresh while capture is on and the page is visible.
  const inspectorRef = useRef(loadInspector);
  inspectorRef.current = loadInspector;
  useEffect(() => {
    if (tab !== 'inspector' || !inspStatus.enabled) return;
    const timer = setInterval(() => {
      if (!document.hidden) void inspectorRef.current(true);
    }, 5000);
    return () => clearInterval(timer);
  }, [tab, inspStatus.enabled]);

  const refreshCurrent = () => {
    if (tab === 'ledger') void loadLedger();
    else if (tab === 'sessions') void loadSessions();
    else if (tab === 'local') {
      if (localAuthorized) void loadLocal();
    } else if (tab === 'logs') void loadRunLogs();
    else void loadInspector();
  };

  const openPricing = async () => {
    setPricingOpen(true);
    setRule(emptyRule);
    setRuleErrors({});
    try {
      setPricing((await withDeadline((s) => request('/pricing', 'GET', undefined, s))) as PricingResponse);
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const saveOverrides = async (next: ModelPrice[], success: string) => {
    if (!pricing) return false;
    try {
      setPricing((await withDeadline((s) => request('/pricing', 'PUT', { pricing: next, revision: pricing.revision }, s))) as PricingResponse);
      notify('ok', success);
      return true;
    } catch (caught) {
      notify('bad', operationError(caught));
      return false;
    }
  };

  const submitRule = async () => {
    const errors = validatePriceRule(rule);
    setRuleErrors(errors);
    if (Object.keys(errors).length || !pricing) return;
    const pattern = rule.model_pattern.trim();
    const ok = await saveOverrides([...pricing.overrides.filter((x) => x.model_pattern !== pattern), { ...rule, model_pattern: pattern }], `已保存单价规则 ${pattern}。`);
    if (ok) setRule(emptyRule);
  };

  const removeRule = async (pattern: string) => {
    if (!pricing) return;
    const ok = await confirm({ title: `删除单价规则「${pattern}」？`, message: '删除后该模型将回退到内置价格表计费。', confirmText: '删除', tone: 'danger' });
    if (ok) await saveOverrides(pricing.overrides.filter((x) => x.model_pattern !== pattern), `已删除单价规则 ${pattern}。`);
  };

  const toggleInspector = async (enabled: boolean) => {
    try {
      const res = (await withDeadline((s) => request('/inspector/toggle', 'POST', { enabled, ttl_minutes: 15 }, s))) as { status: InspectorStatus };
      if (res?.status) setInspStatus(res.status);
      await loadInspector(true);
      notify('ok', enabled ? '已开启抓包，15 分钟后自动关闭。' : '已停止抓包。');
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const clearInspector = async () => {
    const ok = await confirm({ title: '清空抓包记录？', message: '内存中已捕获的请求与响应将被立即删除。', confirmText: '清空', tone: 'danger' });
    if (!ok) return;
    try {
      await withDeadline((s) => request('/inspector/clear', 'POST', {}, s));
      setInspItems([]);
      setInspDetail(null);
      await loadInspector(true);
      notify('ok', '抓包记录已清空。');
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const filtersActive = Boolean(providerFilter || modelFilter || clientFilter || outcomeFilter);
  const resetFilters = () => {
    setOffset(0);
    setProviderFilter('');
    setModelFilter('');
    setClientFilter('');
    setOutcomeFilter('');
  };
  const filterSelect = (label: string, value: string, set: (v: string) => void, options: string[], render: (v: string) => string = (v) => v) => (
    <select
      className="u2-select sm u2-obs-filter"
      aria-label={label}
      value={value}
      onChange={(e) => {
        setOffset(0);
        set(e.target.value);
      }}
    >
      <option value="">{label}</option>
      {options.map((o) => (
        <option key={o} value={o}>
          {render(o)}
        </option>
      ))}
    </select>
  );

  const bounds = queryBounds(range);
  const buckets = fillSeriesBuckets(series?.buckets || [], bounds.start, bounds.end, bounds.bucket);
  const serLabels = buckets.map((b) =>
    new Date(b.start).toLocaleString(
      'zh-CN',
      range === 'today' || range === '24h' ? { hour: '2-digit', minute: '2-digit' } : { month: '2-digit', day: '2-digit', timeZone: 'UTC' },
    ),
  );
  const serLines = [
    { id: 'obs-in', label: '输入', color: 'var(--chart-1)', values: buckets.map((b) => b.input_tokens) },
    { id: 'obs-out', label: '输出', color: 'var(--chart-2)', values: buckets.map((b) => b.output_tokens) },
    { id: 'obs-cache', label: '缓存命中', color: 'var(--chart-3)', values: buckets.map((b) => b.cache_read_tokens) },
  ];
  const items = page?.items || [];

  return (
    <div className="stack-lg">
      <PageHeader
        title="用量与日志"
        subtitle="核算每次调用的 Token、延迟与费用，回看会话轨迹，并可临时抓包排查问题。"
        actions={
          <button type="button" className="u2-btn" disabled={loading} onClick={refreshCurrent}>
            {loading ? <Spinner /> : <V2Icon name="refresh" size={15} />}
            刷新
          </button>
        }
      />

      <Tabs
        ariaLabel="用量与日志分区"
        value={tab}
        onChange={setTab}
        options={[
          { id: 'ledger', label: '用量账单', icon: 'coin' },
          { id: 'sessions', label: '网关会话', icon: 'route' },
          { id: 'local', label: '本机 CLI 历史', icon: 'history' },
          { id: 'logs', label: '运行日志', icon: 'terminal' },
          { id: 'inspector', label: '实时抓包', icon: 'eye', badge: inspStatus.enabled ? <span className="u2-dot ok pulse" /> : undefined },
        ]}
      />

      {tab === 'ledger' && (
        <div className="stack-lg" role="tabpanel" aria-labelledby="tab-ledger">
          <div className="u2-obs-toolbar">
            <Segmented
              ariaLabel="时间范围"
              value={range}
              onChange={(r) => {
                setOffset(0);
                setRange(r);
              }}
              options={[
                { id: 'today', label: '今日' },
                { id: '24h', label: '24 小时' },
                { id: '7d', label: '7 天' },
                { id: '30d', label: '30 天' },
              ]}
            />
            <div className="row wrap">
              {filterSelect('全部服务商', providerFilter, setProviderFilter, facets.providers, (id) => providerNames[id] || id)}
              {filterSelect('全部模型', modelFilter, setModelFilter, facets.models)}
              {filterSelect('全部客户端', clientFilter, setClientFilter, facets.clients, (c) => clientDisplayName(c))}
              {filterSelect('全部状态', outcomeFilter, setOutcomeFilter, facets.outcomes, (o) => outcomeLabels[o] || o)}
              {filtersActive && (
                <button type="button" className="u2-btn ghost sm" onClick={resetFilters}>
                  重置筛选
                </button>
              )}
              <button type="button" className="u2-btn sm" onClick={() => void openPricing()}>
                <V2Icon name="sliders" size={14} />
                计费单价
              </button>
            </div>
          </div>

          <section className="grid-4">
            <Stat label="请求数" icon="bolt" value={summary ? fmt(summary.total) : '—'} sub={<span>成功率 {summary && summary.total > 0 ? usageSuccessRate(summary) : '—'}</span>} />
            <Stat
              label="Token 总量"
              icon="token"
              value={summary ? formatAdaptiveTokens(summary.tokens.total) : '—'}
              sub={summary ? <span>入 {formatAdaptiveTokens(summary.tokens.input)} · 缓存 {formatAdaptiveTokens(summary.tokens.cache_read)} · 出 {formatAdaptiveTokens(summary.tokens.output)}</span> : undefined}
            />
            <Stat label="估算费用" icon="coin" value={summary ? formatMicrosCost(summary.cost_by_currency) : '—'} sub={<span>按单价规则自动结算</span>} />
            <Stat label="历史总记录" icon="server" value={summary ? fmt(summary.status.retained) : '—'} unit={summary ? '条' : undefined} sub={summary?.status.truncated ? <span className="text-warn">较早的记录已截断</span> : <span>保存在本机</span>} />
          </section>

          <Card title="Token 趋势">
            <AreaChart
              series={serLines}
              labels={serLabels}
              legendMode="sum"
              formatValue={formatAdaptiveTokens}
              emptyText="当前筛选条件下没有数据。"
              emptyAction={
                range !== '30d' && summary && summary.total === 0 && (summary.status?.retained ?? 0) > 0 && !filtersActive ? (
                  <button type="button" className="u2-btn sm tonal" onClick={() => setRange('30d')}>
                    查看近 30 天历史记录 →
                  </button>
                ) : undefined
              }
              height={200}
            />
          </Card>

          <Card
            variant="flush"
            title="请求明细"
            sub="按完成时间倒序；点击任意行查看完整信息。"
            footer={
              <>
                <span className="u2-hint grow">{pageLabel(offset, items.length, page?.total ?? 0)}</span>
                <button type="button" className="u2-btn sm" disabled={offset === 0} onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}>
                  上一页
                </button>
                <button type="button" className="u2-btn sm" disabled={!page || offset + items.length >= page.total} onClick={() => setOffset((o) => o + PAGE_SIZE)}>
                  下一页
                </button>
              </>
            }
          >
            {items.length === 0 ? (
              <div className="u2-obs-pad">
                <EmptyState
                  compact
                  text={filtersActive ? '没有符合筛选条件的记录。' : '这个时间范围内还没有请求记录。'}
                  action={
                    range !== '30d' && (summary?.status?.retained ?? 0) > 0 && !filtersActive ? (
                      <button type="button" className="u2-btn sm tonal" onClick={() => setRange('30d')}>
                        切到 30 天
                      </button>
                    ) : undefined
                  }
                />
              </div>
            ) : (
              <div className="u2-table-wrap u2-obs-table">
                <table className="u2-table">
                  <thead>
                    <tr>
                      <th>完成时间</th>
                      <th>模型</th>
                      <th>客户端 / 服务商</th>
                      <th>状态</th>
                      <th className="num">耗时 / 首字</th>
                      <th className="num">Token</th>
                      <th className="num">费用</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((r) => (
                      <tr
                        key={r.id}
                        className="clickable"
                        tabIndex={0}
                        onClick={() => setRecord(r)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault();
                            setRecord(r);
                          }
                        }}
                      >
                        <td className="mono nowrap">
                          {new Date(r.finished_at || r.started_at).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })}
                        </td>
                        <td>
                          <div className="row-sm">
                            <span className="mono strong">{r.public_model || r.source_model || '—'}</span>
                            {r.bridged && <Badge tone="accent">桥接</Badge>}
                          </div>
                          <div className="sub mono">{r.endpoint}</div>
                        </td>
                        <td>
                          <div>{clientDisplayName(r.client_id)}</div>
                          <div className="sub">{r.provider_name || r.provider_id || '默认'}</div>
                        </td>
                        <td>
                          <Badge tone={outcomeTone(r.outcome)}>
                            {outcomeLabels[r.outcome] || r.outcome}
                            {r.outcome !== 'cancelled' && r.http_status ? ` ${r.http_status}` : ''}
                          </Badge>
                          {r.error_code && <div className="u2-err-text">{errorCodeDisplay(r.error_code, r.http_status)}</div>}
                        </td>
                        <td className="num mono nowrap">
                          <div>{formatLatencyMs(r.duration_ms)}</div>
                          <div className="sub nowrap">
                            {r.ttft_ms != null ? formatLatencyMs(r.ttft_ms) : '—'} · {r.tps != null ? `${r.tps.toFixed(1)} tok/s` : '—'}
                          </div>
                        </td>
                        <td className="num mono nowrap">
                          {r.tokens ? (
                            <>
                              <div>{formatAdaptiveTokens(r.tokens.total)}</div>
                              <div className="sub nowrap">
                                {formatAdaptiveTokens(r.tokens.input)} / {formatAdaptiveTokens(r.tokens.output)}
                              </div>
                            </>
                          ) : (
                            '—'
                          )}
                        </td>
                        <td className="num mono">{formatSingleCost(r.cost_micros, r.currency)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        </div>
      )}

      {tab === 'sessions' && (
        <div className="u2-split" role="tabpanel" aria-labelledby="tab-sessions">
          <Card title="多轮会话" sub="近 14 天，按会话 ID 聚合。" variant="flush">
            <div className="u2-split-list">
              {sessions.length === 0 ? (
                <EmptyState compact text={loading ? '正在加载…' : '暂无多轮会话记录。'} />
              ) : (
                sessions.map((s) => (
                  <button type="button" key={s.session_id} className={`u2-list-item ${selectedSessionId === s.session_id ? 'active' : ''}`} onClick={() => setSelectedSessionId(s.session_id)}>
                    <span className="row-between">
                      <strong className="mono truncate">{s.primary_model || s.session_id.slice(0, 12)}</strong>
                      <Badge tone={s.error_count > 0 ? 'warn' : 'ok'}>{s.turns} 轮</Badge>
                    </span>
                    <span className="u2-hint mono">
                      {clientDisplayName(s.client_id)} · {formatAdaptiveTokens(s.total_tokens)} tok · {formatMicrosCost(s.cost_by_currency)}
                    </span>
                    <span className="u2-hint">{new Date(s.last_at).toLocaleString('zh-CN')}</span>
                  </button>
                ))
              )}
            </div>
          </Card>
          <div className="stack">
            {!sessionDetail ? (
              <EmptyState icon="route" title="选择一个会话" text="查看每一轮调用的模型、延迟、Token 与费用。" />
            ) : (
              <>
                <div className="u2-kv-grid">
                  <KV label="会话 ID" value={sessionDetail.summary.session_id} mono />
                  <KV label="轮次 / 工具调用" value={`${sessionDetail.summary.turns} 轮 · ${sessionDetail.summary.tool_calls} 次`} />
                  <KV label="Token" value={formatAdaptiveTokens(sessionDetail.summary.total_tokens)} mono />
                  <KV label="总费用" value={formatMicrosCost(sessionDetail.summary.cost_by_currency)} mono />
                </div>
                <Card variant="flush" title="调用明细">
                  <div className="u2-table-wrap">
                    <table className="u2-table">
                      <thead>
                        <tr>
                          <th>时间</th>
                          <th>模型</th>
                          <th className="num">首字 / 速度</th>
                          <th className="num">Token</th>
                          <th>费用 / 状态</th>
                        </tr>
                      </thead>
                      <tbody>
                        {sessionDetail.records.map((r) => (
                          <tr key={r.id} className="clickable" onClick={() => setRecord(r)}>
                            <td className="mono nowrap">{new Date(r.finished_at || r.started_at).toLocaleTimeString('zh-CN')}</td>
                            <td>
                              <span className="mono">{r.public_model || r.source_model}</span> {r.bridged && <Badge tone="accent">桥接</Badge>}
                            </td>
                            <td className="num mono">
                              {formatLatencyMs(r.ttft_ms ?? r.duration_ms)} · {r.tps ? `${r.tps.toFixed(1)} tok/s` : '—'}
                            </td>
                            <td className="num mono">{r.tokens ? formatAdaptiveTokens(r.tokens.total) : '—'}</td>
                            <td>
                              <span className="mono">{formatSingleCost(r.cost_micros, r.currency)}</span> <Badge tone={outcomeTone(r.outcome)}>{outcomeLabels[r.outcome] || r.outcome}</Badge>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </Card>
              </>
            )}
          </div>
        </div>
      )}

      {tab === 'local' && !localAuthorized && (
        <Card title="按需读取本机 CLI 历史" icon="history">
          <EmptyState
            icon="history"
            title="未扫描本机会话目录"
            text="为保护隐私，本机 ~/.claude 与 ~/.codex 历史记录默认不会自动读取。点击下方按钮后将仅在本地浏览器只读展示，不会上传或修改原文件。"
            action={
              <button type="button" className="u2-btn primary" onClick={() => setLocalAuthorized(true)}>
                授权并扫描本机会话
              </button>
            }
          />
        </Card>
      )}

      {tab === 'local' && localAuthorized && (
        <div className="u2-split" role="tabpanel" aria-labelledby="tab-local">
          <Card
            title="本机会话文件"
            sub="只读扫描 ~/.claude 与 ~/.codex，敏感令牌已过滤。"
            variant="flush"
            actions={
              <Segmented
                ariaLabel="客户端"
                value={localFilter}
                onChange={(next) => {
                  setLocalFilter(next);
                  setSelectedLocalKey('');
                  setLocalDetail(null);
                  reqSeqRef.current.localDetail++;
                }}
                options={[
                  { id: 'all', label: '全部' },
                  { id: 'claude', label: 'Claude' },
                  { id: 'codex', label: 'Codex' },
                ]}
              />
            }
          >
            <div className="u2-split-list">
              {localList.length === 0 ? (
                <EmptyState compact text={loading ? '正在加载…' : '本机没有可读取的会话文件。'} />
              ) : (
                localList.map((s) => {
                  const key = `${s.client}:${s.id}`;
                  return (
                    <button
                      type="button"
                      key={key}
                      className={`u2-list-item ${selectedLocalKey === key ? 'active' : ''}`}
                      onClick={() => {
                        const seq = ++reqSeqRef.current.localDetail;
                        setSelectedLocalKey(key);
                        setLocalDetail(null);
                        void withDeadline((sig) => request(`/local-sessions/${s.client}/${encodeURIComponent(s.id)}`, 'GET', undefined, sig))
                          .then((res) => {
                            if (seq === reqSeqRef.current.localDetail) setLocalDetail(res as LocalSessionDetail);
                          })
                          .catch((e) => {
                            if (seq === reqSeqRef.current.localDetail) notify('bad', operationError(e));
                          });
                      }}
                    >
                      <span className="row-between">
                        <Badge tone="accent">{s.client}</Badge>
                        <span className="u2-hint mono">{s.message_count} 条</span>
                      </span>
                      <strong className="truncate">{s.title || s.id}</strong>
                      <span className="u2-hint mono">
                        {bytes(s.size_bytes)} · {new Date(s.updated_at).toLocaleString('zh-CN')}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </Card>
          <div className="stack">
            {!selectedLocalKey ? (
              <EmptyState icon="history" title="选择一个本机会话" text="查看 Claude Code / Codex 的历史对话内容。" />
            ) : !localDetail ? (
              <div className="u2-empty">
                <Spinner />
                <span>正在读取…</span>
              </div>
            ) : (
              <div className="u2-local-messages">
                {localDetail.messages.map((m, idx) => {
                  const isContextBlob =
                    m.role === 'developer' ||
                    m.role === 'system' ||
                    /^\s*<(environment_context|app-context|permissions|user_instructions|collaboration_mode|system-reminder)\b/i.test(m.content || '');
                  if (isContextBlob) {
                    return (
                      <details className="u2-advanced" key={`${idx}-${m.timestamp || ''}`}>
                        <summary>系统与环境上下文（已折叠 · {m.role}）</summary>
                        <pre className="u2-code-block">{m.content}</pre>
                      </details>
                    );
                  }
                  return (
                    <div className={`u2-local-msg ${m.role === 'user' ? 'user' : ''}`} key={`${idx}-${m.timestamp || ''}`}>
                      <div className="row-between">
                        <Badge tone={m.role === 'user' ? 'accent' : 'ok'}>{m.role === 'user' ? '用户' : m.role === 'assistant' ? '助手' : m.role}</Badge>
                        <span className="u2-hint mono">{m.model || ''}</span>
                      </div>
                      {m.role === 'assistant' ? (
                        <div className="u2-local-md">
                          <MarkdownView content={m.content} />
                        </div>
                      ) : (
                        <pre className="u2-code-block">{m.content}</pre>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      )}

      {tab === 'logs' && (() => {
        const hostLogs: Obj[] = logSource !== 'device' && Array.isArray(runLogs.host) ? (runLogs.host as Obj[]).map((x, i) => ({ ...x, _src: '主机', _key: `h-${x.id ?? x.time ?? i}` })) : [];
        const devLogs: Obj[] = logSource !== 'host' && Array.isArray(runLogs.device) ? (runLogs.device as Obj[]).map((x, i) => ({ ...x, _src: 'ESP32', _key: `d-${x.id ?? i}` })) : [];
        const rows: Obj[] = [...hostLogs, ...devLogs]
          .filter((e: Obj) => !logLevel || String(e.level || e.event || 'info').toLowerCase().includes(logLevel))
          .slice(-160)
          .reverse();
        const lvTone = (lv: string) => (/err|fail/i.test(lv) ? 'bad' : /warn/i.test(lv) ? 'warn' : 'neutral');
        const lvLabel = (lv: string) => (/err|fail/i.test(lv) ? '错误' : /warn/i.test(lv) ? '警告' : /^info$/i.test(lv) ? '信息' : /^debug$/i.test(lv) ? '调试' : lv);
        const formatRuntimeLog = (raw: string) => {
          const s = raw.trim();
          if (s === 'daemon ready') return '后台代理已就绪（daemon ready）';
          const okConn = s.match(/^serial connected:\s*(.+)$/i);
          if (okConn) return `串口已连接：${okConn[1]}`;
          const failConn = s.match(/^serial connect (\S+) failed:\s*(.+)$/i);
          if (failConn) {
            let reason = failConn[2];
            if (/uart session closed/i.test(reason)) reason = `串口会话已关闭，未收到开发板固件应答（${reason}）`;
            else if (/uart hello timed out/i.test(reason)) reason = `等待开发板握手响应超时（${reason}）`;
            return `串口 ${failConn[1]} 连接失败：${reason}`;
          }
          return raw;
        };
        const logCopyText = rows
          .map((e) => {
            const ts = e.time ? new Date(String(e.time)).toLocaleString('zh-CN') : e.time_ms !== undefined ? `${fmt(Number(e.time_ms) / 1000, 1)}s` : '—';
            const lv = String(e.level || e.event || 'info');
            return `[${ts}] [${String(e._src)}] [${lv}] ${formatRuntimeLog(String(e.message || e.detail || '—'))}`;
          })
          .join('\n');
        return (
          <Card
            variant="flush"
            title="运行日志"
            sub="主机代理、串口连接与 ESP32-S3 最近的运行事件（不含对话内容或密钥）。"
            actions={
              <div className="row wrap">
                <Segmented
                  ariaLabel="日志来源"
                  value={logSource}
                  onChange={setLogSource}
                  options={[
                    { id: 'all', label: '全部' },
                    { id: 'host', label: '主机' },
                    { id: 'device', label: 'ESP32' },
                  ]}
                />
                <select className="u2-select sm u2-log-level" aria-label="日志级别" value={logLevel} onChange={(e) => setLogLevel(e.target.value)}>
                  <option value="">全部级别</option>
                  <option value="err">错误</option>
                  <option value="warn">警告</option>
                  <option value="info">信息</option>
                  <option value="debug">调试</option>
                </select>
                <ToggleSwitch label="自动刷新" checked={autoLogs} onChange={setAutoLogs} />
                <CopyButton value={logCopyText} label="复制日志" notify={notify} />
              </div>
            }
          >
            {rows.length === 0 ? (
              <div className="u2-obs-pad">
                <EmptyState compact text={loading ? '正在加载日志…' : '暂无符合条件的运行日志。'} />
              </div>
            ) : (
              <div className="u2-table-wrap u2-log-table">
                <table className="u2-table">
                  <thead>
                    <tr>
                      <th>时间</th>
                      <th>来源</th>
                      <th>级别</th>
                      <th>内容</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((e) => {
                      const lv = String(e.level || e.event || 'info');
                      return (
                        <tr key={String(e._key)}>
                          <td className="mono nowrap">
                            {e.time ? new Date(String(e.time)).toLocaleString('zh-CN') : e.time_ms !== undefined ? `${fmt(Number(e.time_ms) / 1000, 1)}s` : '—'}
                          </td>
                          <td>
                            <Badge tone={e._src === 'ESP32' ? 'accent' : 'neutral'}>{String(e._src)}</Badge>
                          </td>
                          <td>
                            <Badge tone={lvTone(lv)}>{lvLabel(lv)}</Badge>
                          </td>
                          <td className="break">{formatRuntimeLog(String(e.message || e.detail || '—'))}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        );
      })()}

      {tab === 'inspector' && (
        <div className="stack-lg" role="tabpanel" aria-labelledby="tab-inspector">
          <Card
            title="实时抓包"
            sub={`开启后在内存中记录最近 ${inspStatus.capacity} 次请求的脱敏请求头与正文，15 分钟后自动关闭并清空。`}
            icon="eye"
            tone={inspStatus.enabled ? 'accent' : undefined}
            actions={
              <div className="row wrap">
                <Badge tone={inspStatus.enabled ? 'ok' : 'neutral'} dot>
                  {inspStatus.enabled ? `捕获中 ${inspStatus.count}/${inspStatus.capacity}` : '未开启'}
                </Badge>
                <ToggleSwitch label="开启 15 分钟抓包" checked={inspStatus.enabled} onChange={(v) => void toggleInspector(v)} />
                <button type="button" className="u2-btn sm" disabled={inspItems.length === 0} onClick={() => void clearInspector()}>
                  <V2Icon name="trash" size={14} />
                  清空
                </button>
              </div>
            }
          />
          <div className="u2-split">
            <Card variant="flush" title="捕获的请求" sub={inspStatus.enabled ? '每 5 秒自动刷新' : undefined}>
              <div className="u2-split-list">
                {inspItems.length === 0 ? (
                  <EmptyState compact text={inspStatus.enabled ? '已就绪，发起模型请求后会自动出现在这里。' : '请先打开「开启 15 分钟抓包」。'} />
                ) : (
                  inspItems.map((item) => (
                    <button
                      type="button"
                      key={item.id}
                      className={`u2-list-item ${inspDetail?.id === item.id ? 'active' : ''}`}
                      onClick={() => {
                        const seq = ++reqSeqRef.current.inspDetail;
                        void withDeadline((s) => request(`/inspector/${encodeURIComponent(item.id)}`, 'GET', undefined, s))
                          .then((res) => {
                            if (seq === reqSeqRef.current.inspDetail) setInspDetail(res as InspectorEntry);
                          })
                          .catch((e) => {
                            if (seq === reqSeqRef.current.inspDetail) notify('bad', operationError(e));
                          });
                      }}
                    >
                      <span className="row-between">
                        <strong className="mono truncate">
                          {item.method} {item.path}
                        </strong>
                        <Badge tone={item.status >= 200 && item.status < 300 ? 'ok' : 'bad'}>{item.status}</Badge>
                      </span>
                      <span className="u2-hint mono">
                        {item.public_model || item.source_model || '—'} · {item.duration_ms} ms · {bytes(item.req_bytes)} → {bytes(item.resp_bytes)}
                      </span>
                    </button>
                  ))
                )}
              </div>
            </Card>
            <div className="stack">
              {!inspDetail ? (
                <EmptyState icon="eye" title="选择一条捕获记录" text="查看脱敏后的请求 / 响应头与正文。" />
              ) : (
                <>
                  <div className="grid-2">
                    <div className="stack-xs">
                      <span className="u2-section-label">请求头（已脱敏）</span>
                      <pre className="u2-code-block">{JSON.stringify(inspDetail.req_headers || {}, null, 2)}</pre>
                    </div>
                    <div className="stack-xs">
                      <span className="u2-section-label">响应头</span>
                      <pre className="u2-code-block">{JSON.stringify(inspDetail.resp_headers || {}, null, 2)}</pre>
                    </div>
                  </div>
                  {(
                    [
                      ['请求正文', inspDetail.req_body, inspDetail.req_truncated],
                      ['响应正文', inspDetail.resp_body, inspDetail.resp_truncated],
                    ] as [string, string | undefined, boolean | undefined][]
                  ).map(([label, body, truncated]) => (
                    <div className="stack-xs" key={label}>
                      <div className="row-between">
                        <span className="u2-section-label">
                          {label}
                          {truncated ? '（已截断）' : ''}
                        </span>
                        <CopyButton value={body || ''} notify={notify} />
                      </div>
                      <pre className="u2-code-block">{body || '（空）'}</pre>
                    </div>
                  ))}
                </>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Request detail */}
      <Drawer open={Boolean(record)} title="请求详情" subtitle={record ? new Date(record.finished_at || record.started_at).toLocaleString('zh-CN') : ''} onClose={() => setRecord(null)}>
        {record && (
          <>
            <div className="row wrap">
              <Badge tone={outcomeTone(record.outcome)}>
                {outcomeLabels[record.outcome] || record.outcome}
                {record.outcome !== 'cancelled' && record.http_status ? ` ${record.http_status}` : ''}
              </Badge>
              {record.bridged && <Badge tone="accent">协议桥接</Badge>}
              {record.streaming && <Badge>流式</Badge>}
            </div>
            <div className="u2-kv-list">
              <KVRow label="对外模型" value={record.public_model || '—'} mono />
              <KVRow label="上游模型" value={record.source_model || '—'} mono />
              {record.response_model && <KVRow label="响应模型" value={record.response_model} mono />}
              <KVRow label="服务商" value={record.provider_name || record.provider_id || '—'} />
              <KVRow label="客户端" value={clientDisplayName(record.client_id)} />
              <KVRow label="接口" value={`${record.protocol} · ${record.endpoint}`} mono />
              {record.error_code && <KVRow label="错误说明" value={<span className="text-bad">{errorCodeDisplay(record.error_code, record.http_status)}（{record.error_code}）</span>} />}
              <KVRow label="总耗时" value={formatLatencyMs(record.duration_ms)} mono />
              <KVRow label="首字延迟" value={record.ttft_ms != null ? formatLatencyMs(record.ttft_ms) : '—'} mono />
              <KVRow label="输出速度" value={record.tps != null ? `${record.tps.toFixed(1)} tok/s` : '—'} mono />
              {record.tokens && (
                <>
                  <KVRow label="输入 Token" value={`${fmt(record.tokens.input)}（新 ${fmt(record.tokens.fresh_input)} · 缓存 ${fmt(record.tokens.cache_read)}）`} mono />
                  {record.tokens.cache_write > 0 && <KVRow label="缓存写入" value={fmt(record.tokens.cache_write)} mono />}
                  <KVRow label="输出 Token" value={fmt(record.tokens.output)} mono />
                  {record.tokens.reasoning > 0 && <KVRow label="推理 Token" value={fmt(record.tokens.reasoning)} mono />}
                </>
              )}
              {!record.tokens && <KVRow label="Token" value="上游未提供用量" />}
              <KVRow label="费用" value={formatSingleCost(record.cost_micros, record.currency)} mono />
              {record.tool_calls ? <KVRow label="工具调用" value={`${record.tool_calls} 次`} /> : null}
              <KVRow
                label="请求 ID"
                value={
                  <span className="row-sm">
                    <span>{record.id}</span>
                    <CopyButton value={record.id} label="复制请求 ID" notify={notify} iconOnly />
                  </span>
                }
                mono
              />
              {record.session_id && (
                <KVRow
                  label="会话 ID"
                  value={
                    <span className="row-sm">
                      <span>{record.session_id}</span>
                      <CopyButton value={record.session_id} label="复制会话 ID" notify={notify} iconOnly />
                    </span>
                  }
                  mono
                />
              )}
              <KVRow label="配置版本" value={record.config_revision > 0 ? `r${record.config_revision}` : '本地初始配置'} mono={record.config_revision > 0} />
            </div>
          </>
        )}
      </Drawer>

      {/* Pricing */}
      <Drawer open={pricingOpen} title="计费单价（每百万 Token）" subtitle="自定义规则优先于内置价格表；支持前缀通配，例如 gpt-4*、deepseek*。" width={680} onClose={() => setPricingOpen(false)}>
        <Card variant="inset" title="添加 / 覆盖规则">
          <div className="u2-form-grid">
            <Field label="模型匹配模式" error={ruleErrors.model_pattern} htmlFor="price-pattern">
              <input
                id="price-pattern"
                className={`u2-input mono ${ruleErrors.model_pattern ? 'invalid' : ''}`}
                placeholder="例如 claude-sonnet-4*"
                value={rule.model_pattern}
                onChange={(e) => setRule((r) => ({ ...r, model_pattern: e.target.value }))}
              />
            </Field>
            <Field label="币种" htmlFor="price-currency">
              <select id="price-currency" className="u2-select" value={rule.currency} onChange={(e) => setRule((r) => ({ ...r, currency: e.target.value === 'CNY' ? 'CNY' : 'USD' }))}>
                <option value="USD">USD ($)</option>
                <option value="CNY">CNY (¥)</option>
              </select>
            </Field>
            {(
              [
                ['input_per_m', '输入'],
                ['output_per_m', '输出'],
                ['cache_read_per_m', '缓存读取'],
                ['cache_write_per_m', '缓存写入'],
              ] as [keyof ModelPrice, string][]
            ).map(([key, label]) => (
              <Field key={key} label={`${label} / 1M`} error={ruleErrors[key]} htmlFor={`price-${key}`}>
                <input
                  id={`price-${key}`}
                  className={`u2-input mono ${ruleErrors[key] ? 'invalid' : ''}`}
                  type="number"
                  step="0.01"
                  min={0}
                  value={rule[key] === undefined ? '' : String(rule[key])}
                  onChange={(e) => setRule((r) => ({ ...r, [key]: e.target.value === '' ? undefined : Number(e.target.value) }))}
                />
              </Field>
            ))}
          </div>
          <div>
            <button type="button" className="u2-btn primary sm" disabled={!pricing} onClick={() => void submitRule()}>
              保存规则
            </button>
          </div>
        </Card>
        <Card variant="flush" title="当前价格表">
          <div className="u2-table-wrap">
            <table className="u2-table">
              <thead>
                <tr>
                  <th>模式</th>
                  <th>来源</th>
                  <th className="num">输入 / 输出</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {(pricing?.catalog || []).length === 0 ? (
                  <tr>
                    <td colSpan={4} className="u2-table-empty">
                      {pricing ? '暂无价格条目。' : '正在加载…'}
                    </td>
                  </tr>
                ) : (
                  pricing!.catalog.map((entry) => (
                    <tr key={entry.model_pattern}>
                      <td className="mono">{entry.model_pattern}</td>
                      <td>
                        <Badge tone={entry.built_in ? 'neutral' : 'accent'}>{entry.built_in ? '内置' : '自定义'}</Badge>
                      </td>
                      <td className="num mono">
                        {entry.currency === 'CNY' ? '¥' : '$'}
                        {fmt(entry.input_per_m, 2)} / {fmt(entry.output_per_m, 2)}
                      </td>
                      <td className="num">
                        {!entry.built_in && (
                          <button type="button" className="u2-btn ghost sm icon-only u2-danger-icon" aria-label={`删除规则 ${entry.model_pattern}`} onClick={() => void removeRule(entry.model_pattern)}>
                            <V2Icon name="trash" size={14} />
                          </button>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </Card>
      </Drawer>
    </div>
  );
}
