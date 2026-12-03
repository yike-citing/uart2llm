import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { Card, Icon } from './components';
import {
  ModelPrice,
  PricingResponse,
  SeriesResult,
  UsageFacets,
  UsagePage,
  UsageSummary,
  formatMicrosCost,
  formatSingleCost,
  operationError,
  outcomeLabels,
  usageSuccessRate,
} from './aggregation';
import { fmt } from './model';

type RangeKey = '1h' | '24h' | '7d' | '30d';

const rangeHours: Record<RangeKey, number> = {
  '1h': 1,
  '24h': 24,
  '7d': 24 * 7,
  '30d': 24 * 30,
};

export function UsageWorkbench() {
  const [range, setRange] = useState<RangeKey>('24h');
  const [providerFilter, setProviderFilter] = useState('');
  const [modelFilter, setModelFilter] = useState('');
  const [clientFilter, setClientFilter] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState('');
  const [groupBy, setGroupBy] = useState('provider');
  const [offset, setOffset] = useState(0);

  const [facets, setFacets] = useState<UsageFacets>({ providers: [], models: [], clients: [], protocols: [], outcomes: [] });
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [page, setPage] = useState<UsagePage | null>(null);
  const [pricingOpen, setPricingOpen] = useState(false);
  const [pricing, setPricing] = useState<PricingResponse | null>(null);
  const [newRule, setNewRule] = useState<ModelPrice>({
    model_pattern: '',
    currency: 'USD',
    input_per_m: 1,
    output_per_m: 2,
    cache_read_per_m: 0,
    cache_write_per_m: 0,
  });
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState('');
  const [msg, setMsg] = useState('');

  const buildParams = useCallback(
    (extra: Record<string, string> = {}) => {
      const end = new Date();
      const start = new Date(end.getTime() - rangeHours[range] * 3600 * 1000);
      const q = new URLSearchParams({
        start: start.toISOString(),
        end: end.toISOString(),
      });
      if (providerFilter) q.set('provider_id', providerFilter);
      if (modelFilter) q.set('model', modelFilter);
      if (clientFilter) q.set('client_id', clientFilter);
      if (outcomeFilter) q.set('outcome', outcomeFilter);
      if (groupBy) q.set('group_by', groupBy);
      for (const [k, v] of Object.entries(extra)) q.set(k, v);
      return '?' + q.toString();
    },
    [range, providerFilter, modelFilter, clientFilter, outcomeFilter, groupBy],
  );

  const loadAnalytics = useCallback(async () => {
    setLoading(true);
    setErr('');
    try {
      const bucket = range === '1h' ? 'minute' : range === '24h' ? 'hour' : 'day';
      const baseQ = buildParams({ offset: String(offset), limit: '50' });
      const seriesQ = buildParams({ bucket });
      const [fRes, sRes, srRes, pRes] = await Promise.all([
        withDeadline((s) => request('/usage/facets' + buildParams(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/summary' + buildParams(), 'GET', undefined, s)),
        withDeadline((s) => request('/usage/series' + seriesQ, 'GET', undefined, s)),
        withDeadline((s) => request('/usage/requests' + baseQ, 'GET', undefined, s)),
      ]);
      setFacets(fRes as UsageFacets);
      setSummary(sRes as UsageSummary);
      setSeries(srRes as SeriesResult);
      setPage(pRes as UsagePage);
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [buildParams, offset, range]);

  const loadPricing = useCallback(async () => {
    try {
      const res = (await withDeadline((s) => request('/pricing', 'GET', undefined, s))) as PricingResponse;
      setPricing(res);
    } catch (caught) {
      setErr(operationError(caught));
    }
  }, []);

  useEffect(() => {
    void loadAnalytics();
  }, [loadAnalytics]);

  const saveOverrides = async (nextOverrides: ModelPrice[]) => {
    if (!pricing) return;
    setErr('');
    setMsg('');
    try {
      const res = (await withDeadline((s) =>
        request('/pricing', 'PUT', { pricing: nextOverrides, revision: pricing.revision }, s),
      )) as PricingResponse;
      setPricing(res);
      setMsg('模型单价覆盖规则已保存，后续请求将按新费率估算费用。');
    } catch (caught) {
      setErr(operationError(caught));
    }
  };

  const addPricingRule = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newRule.model_pattern.trim() || !pricing) return;
    const filtered = pricing.overrides.filter((o) => o.model_pattern !== newRule.model_pattern.trim());
    await saveOverrides([...filtered, { ...newRule, model_pattern: newRule.model_pattern.trim() }]);
    setNewRule((prev) => ({ ...prev, model_pattern: '' }));
  };

  const cacheRate =
    summary && summary.tokens.input > 0
      ? `${((summary.tokens.cache_read / summary.tokens.input) * 100).toFixed(1)}%`
      : '—';

  const ttftVals = (page?.items || []).map((r) => r.ttft_ms ?? r.first_byte_ms).filter((v): v is number => typeof v === 'number');
  const avgTTFT = ttftVals.length ? `${(ttftVals.reduce((a, b) => a + b, 0) / ttftVals.length).toFixed(0)} ms` : '—';

  const maxBucketTokens = Math.max(1, ...(series?.buckets || []).map((b) => b.total_tokens || 1));

  return (
    <div className="workbench-stack">
      <div className="dashboard-toolbar">
        <div>
          <strong>用量与计费分析</strong>
          <span>{summary ? `累计保留 ${summary.status.retained} 条记录` : '正在加载…'}</span>
        </div>
        <div className="toolbar-controls">
          <select aria-label="时间范围" value={range} onChange={(e) => { setOffset(0); setRange(e.target.value as RangeKey); }}>
            <option value="1h">最近 1 小时</option>
            <option value="24h">最近 24 小时</option>
            <option value="7d">最近 7 天</option>
            <option value="30d">最近 30 天</option>
          </select>
          <select aria-label="客户端筛选" value={clientFilter} onChange={(e) => { setOffset(0); setClientFilter(e.target.value); }}>
            <option value="">全部客户端</option>
            {facets.clients.map((c) => <option key={c} value={c}>{c}</option>)}
          </select>
          <select aria-label="服务商筛选" value={providerFilter} onChange={(e) => { setOffset(0); setProviderFilter(e.target.value); }}>
            <option value="">全部服务商</option>
            {facets.providers.map((p) => <option key={p} value={p}>{p}</option>)}
          </select>
          <select aria-label="模型筛选" value={modelFilter} onChange={(e) => { setOffset(0); setModelFilter(e.target.value); }}>
            <option value="">全部模型</option>
            {facets.models.map((m) => <option key={m} value={m}>{m}</option>)}
          </select>
          <select aria-label="结果筛选" value={outcomeFilter} onChange={(e) => { setOffset(0); setOutcomeFilter(e.target.value); }}>
            <option value="">全部状态</option>
            {facets.outcomes.map((o) => <option key={o} value={o}>{outcomeLabels[o] || o}</option>)}
          </select>
          <button onClick={() => { setPricingOpen((v) => !v); if (!pricingOpen && !pricing) void loadPricing(); }}>
            <Icon name="dollar" /> 计费单价
          </button>
          <button disabled={loading} onClick={() => void loadAnalytics()}>
            <Icon name="refresh" />
          </button>
        </div>
      </div>

      {err && <div className="notice error" role="alert"><span>{err}</span><button onClick={() => setErr('')}>×</button></div>}
      {msg && <div className="notice success" role="status"><span>{msg}</span><button onClick={() => setMsg('')}>×</button></div>}

      <div className="kpi-grid kpi-5">
        <div className="kpi-card">
          <span>请求总数 / 成功率</span>
          <strong>{summary ? fmt(summary.total) : '—'}</strong>
          <small>{summary ? `成功率 ${usageSuccessRate(summary)} · 失败 ${fmt(summary.failed)}` : '—'}</small>
        </div>
        <div className="kpi-card">
          <span>累计 Token</span>
          <strong>{summary ? fmt(summary.tokens.total) : '—'}</strong>
          <small>{summary ? `输入 ${fmt(summary.tokens.input)} · 输出 ${fmt(summary.tokens.output)}` : '—'}</small>
        </div>
        <div className="kpi-card">
          <span>缓存命中率</span>
          <strong>{cacheRate}</strong>
          <small>{summary ? `Cache Read ${fmt(summary.tokens.cache_read)}` : '—'}</small>
        </div>
        <div className="kpi-card">
          <span>估算费用</span>
          <strong>{summary ? formatMicrosCost(summary.cost_by_currency) : '—'}</strong>
          <small>按模型 Token 单价与缓存折扣估算</small>
        </div>
        <div className="kpi-card">
          <span>平均首字延迟 (TTFT)</span>
          <strong>{avgTTFT}</strong>
          <small>基于已采样响应计算</small>
        </div>
      </div>

      {pricingOpen && (
        <Card
          title="模型单价配置（每 100 万 Token）"
          description="用户自定义覆盖规则优先级高于内置价格表；支持 exact 匹配或通配符前缀（如 deepseek-*）。"
          action={<button onClick={() => setPricingOpen(false)}>收起</button>}
        >
          <form className="pricing-form" onSubmit={(e) => void addPricingRule(e)}>
            <input
              placeholder="模型匹配模式（如 claude-sonnet-4*）"
              value={newRule.model_pattern}
              onChange={(e) => setNewRule({ ...newRule, model_pattern: e.target.value })}
              required
            />
            <select value={newRule.currency} onChange={(e) => setNewRule({ ...newRule, currency: e.target.value as 'USD' | 'CNY' })}>
              <option value="USD">USD ($)</option>
              <option value="CNY">CNY (¥)</option>
            </select>
            <input type="number" step="0.01" min="0" value={newRule.input_per_m} onChange={(e) => setNewRule({ ...newRule, input_per_m: Number(e.target.value) })} title="输入 /1M" />
            <input type="number" step="0.01" min="0" value={newRule.output_per_m} onChange={(e) => setNewRule({ ...newRule, output_per_m: Number(e.target.value) })} title="输出 /1M" />
            <input type="number" step="0.01" min="0" value={newRule.cache_read_per_m ?? 0} onChange={(e) => setNewRule({ ...newRule, cache_read_per_m: Number(e.target.value) })} title="缓存读 /1M" />
            <button className="primary" type="submit">保存覆盖</button>
          </form>
          {pricing && (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>来源</th>
                    <th>模式</th>
                    <th>币种</th>
                    <th>输入 /1M</th>
                    <th>输出 /1M</th>
                    <th>缓存读 /1M</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {pricing.catalog.map((r) => (
                    <tr key={`${r.built_in ? 'b' : 'u'}-${r.model_pattern}`}>
                      <td><span className={`badge ${r.built_in ? 'badge-muted' : 'badge-good'}`}>{r.built_in ? '内置' : '自定义'}</span></td>
                      <td><code>{r.model_pattern}</code></td>
                      <td>{r.currency}</td>
                      <td>{r.input_per_m}</td>
                      <td>{r.output_per_m}</td>
                      <td>{r.cache_read_per_m ?? 0}</td>
                      <td>
                        {!r.built_in && (
                          <button onClick={() => void saveOverrides(pricing.overrides.filter((o) => o.model_pattern !== r.model_pattern))}>
                            删除
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      )}

      <div className="split">
        <Card title="Token 吞吐趋势" description={`粒度：${series?.bucket || 'hour'} · 蓝=输入，绿=输出`}>
          {!series?.buckets.length ? (
            <div className="chart-empty"><Icon name="pulse" /><p>当前时间段暂无已结算请求。</p></div>
          ) : (
            <div className="bar-chart">
              {series.buckets.map((b) => {
                const inPct = Math.max(2, (b.input_tokens / maxBucketTokens) * 100);
                const outPct = Math.max(1, (b.output_tokens / maxBucketTokens) * 100);
                return (
                  <div className="bar-col" key={b.start} title={`${new Date(b.start).toLocaleString('zh-CN')} · 总计 ${b.total_tokens} tokens · ${b.requests} 请求`}>
                    <div className="bar-stack">
                      <i className="bar-in" style={{ height: `${Math.min(100, inPct)}%` }} />
                      <i className="bar-out" style={{ height: `${Math.min(100, outPct)}%` }} />
                    </div>
                    <small>{new Date(b.start).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })}</small>
                  </div>
                );
              })}
            </div>
          )}
        </Card>

        <Card
          title="分组构成"
          action={
            <select aria-label="分组维度" value={groupBy} onChange={(e) => setGroupBy(e.target.value)}>
              <option value="provider">按服务商</option>
              <option value="model">按公开模型</option>
              <option value="client">按客户端</option>
              <option value="protocol">按协议</option>
            </select>
          }
        >
          {!summary?.groups.length ? (
            <p className="empty-copy">暂无分组统计。</p>
          ) : (
            <div className="group-bars">
              {summary.groups.map((g) => {
                const share = summary.tokens.total > 0 ? (g.tokens.total / summary.tokens.total) * 100 : 0;
                return (
                  <div className="group-row" key={g.key || 'unknown'}>
                    <div className="group-row-top">
                      <strong>{g.key || '未归因 / Legacy'}</strong>
                      <span>{fmt(g.total)} 次 · {fmt(g.tokens.total)} tokens · {formatMicrosCost(g.cost_by_currency)}</span>
                    </div>
                    <div className="group-track">
                      <i style={{ width: `${Math.max(4, share)}%` }} />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </Card>
      </div>

      <Card title="请求明细账本" description="记录每次调用的真实模型路由、首字耗时、生成速率、工具调用次数与估算费用">
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>时间 / 客户端</th>
                <th>模型 / 路由</th>
                <th>结果</th>
                <th>TTFT / 总耗时 / TPS</th>
                <th>Token (入 / 缓存 / 出)</th>
                <th>费用 / 工具</th>
              </tr>
            </thead>
            <tbody>
              {(page?.items || []).map((r) => (
                <tr key={r.id}>
                  <td>
                    {new Date(r.finished_at).toLocaleTimeString('zh-CN')}
                    <small>{r.client_id || '—'}</small>
                  </td>
                  <td>
                    <strong>{r.public_model || r.response_model || '—'}</strong>
                    <small>
                      {r.provider_name || r.provider_id || r.protocol}
                      {r.bridged ? ' · 桥接' : ''}
                    </small>
                  </td>
                  <td>
                    <span className={`badge ${r.outcome === 'succeeded' ? 'badge-good' : 'badge-warn'}`}>
                      {outcomeLabels[r.outcome] || r.outcome} {r.http_status || ''}
                    </span>
                    {r.error_code && <small>{r.error_code}</small>}
                  </td>
                  <td>
                    {r.ttft_ms != null ? `${r.ttft_ms.toFixed(0)}ms` : '—'} / {r.duration_ms.toFixed(0)}ms
                    <small>{r.tps != null ? `${r.tps.toFixed(1)} tok/s` : '—'}</small>
                  </td>
                  <td>
                    {r.tokens ? `${fmt(r.tokens.input)} / ${fmt(r.tokens.cache_read)} / ${fmt(r.tokens.output)}` : '未报告'}
                  </td>
                  <td>
                    {formatSingleCost(r.cost_micros, r.currency)}
                    <small>{r.tool_calls ? `${r.tool_calls} tool calls` : r.message_turns ? `${r.message_turns} msgs` : ''}</small>
                  </td>
                </tr>
              ))}
              {!page?.items.length && (
                <tr>
                  <td colSpan={6} className="empty-copy">暂无请求记录。</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        {page && page.total > page.limit && (
          <div className="actions">
            <button disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 50))}>上一页</button>
            <span>共 {page.total} 条 · 偏移 {offset}</span>
            <button disabled={offset + page.limit >= page.total} onClick={() => setOffset(offset + 50)}>下一页</button>
          </div>
        )}
      </Card>
    </div>
  );
}
