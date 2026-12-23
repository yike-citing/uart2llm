import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { SeriesResult, UsagePage, UsageSummary, clientDisplayName, formatMicrosCost, formatSingleCost, outcomeLabels, usageSuccessRate } from './aggregation';
import { Obj, Point, bytes, deviceTelemetryValue, fmt, formatAdaptiveTokens, number, object, portKindLabel, resetReason, sortPortsRecommended } from './model';
import { ChainSegment, LinkStatus } from './status';
import { AreaChart, Badge, Card, ChartSeries, EmptyState, KVRow, Meter, Notify, PageHeader, Segmented, Stat, StatusDot, UIContext, V2Icon } from './v2-primitives';

type DashRange = 'today' | '24h' | '7d' | '30d';
type ChartMode = 'tokens' | 'serial';

function rangeBounds(range: DashRange): { start: Date; end: Date; bucket: string } {
  const end = new Date();
  if (range === 'today') {
    const start = new Date(end);
    start.setHours(0, 0, 0, 0);
    return { start, end, bucket: 'hour' };
  }
  const hours = range === '24h' ? 24 : range === '7d' ? 24 * 7 : 24 * 30;
  return { start: new Date(end.getTime() - hours * 3600 * 1000), end, bucket: range === '24h' ? 'hour' : 'day' };
}

/**
 * Serial throughput series. In model.ts sampleHistory, `down` is the device TX
 * counter rate (device → PC, i.e. download) and `up` is the device RX rate
 * (PC → device, i.e. upload). The old dashboard had these labels swapped.
 */
export function serialSeries(points: Point[]): ChartSeries[] {
  const round = (v: number | null) => (v === null ? null : Number(v.toFixed(1)));
  const series: ChartSeries[] = [
    { id: 'down', label: '下行 (设备→电脑) KiB/s', color: 'var(--chart-1)', values: points.map((p) => round(p.down)) },
    { id: 'up', label: '上行 (电脑→设备) KiB/s', color: 'var(--chart-2)', values: points.map((p) => round(p.up)) },
  ];
  if (points.some((p) => p.cpu !== null && p.cpu !== undefined)) {
    series.push({ id: 'cpu', label: 'CPU %', color: 'var(--chart-4)', values: points.map((p) => p.cpu) });
  }
  return series;
}

export type SetupStep = { id: 'device' | 'network' | 'models'; title: string; done: boolean; tone: ChainSegment['tone']; detail: string };

/** The three user-facing onboarding steps, derived from the shared link status. */
export function setupSteps(status: LinkStatus): SetupStep[] {
  const seg = Object.fromEntries(status.segments.map((s) => [s.id, s])) as Record<ChainSegment['id'], ChainSegment>;
  const deviceDone = seg.serial.tone === 'ok' && seg.pairing.tone === 'ok';
  return [
    {
      id: 'device',
      title: '连接开发板',
      done: deviceDone,
      tone: deviceDone ? 'ok' : seg.serial.tone === 'ok' ? seg.pairing.tone : seg.serial.tone,
      detail: deviceDone ? seg.serial.detail : seg.serial.tone === 'ok' ? seg.pairing.detail : seg.serial.detail,
    },
    { id: 'network', title: '连接外网', done: seg.uplink.tone === 'ok', tone: seg.uplink.tone, detail: seg.uplink.detail },
    { id: 'models', title: '添加模型服务', done: seg.models.tone === 'ok', tone: seg.models.tone, detail: seg.models.detail },
  ];
}

function outcomeTone(outcome: string): 'ok' | 'bad' | 'warn' {
  if (outcome === 'succeeded') return 'ok';
  if (outcome === 'failed' || outcome === 'rejected') return 'bad';
  return 'warn';
}

function useDocumentVisible(): boolean {
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || !document.hidden);
  useEffect(() => {
    const onChange = () => setVisible(!document.hidden);
    document.addEventListener('visibilitychange', onChange);
    return () => document.removeEventListener('visibilitychange', onChange);
  }, []);
  return visible;
}

export function V2Dashboard({
  ui: u,
  history,
  status,
  notify: _notify,
  onNavigate,
}: {
  ui: UIContext;
  history: Point[];
  status: LinkStatus;
  notify: Notify;
  onNavigate: (page: string) => void;
}) {
  const [range, setRange] = useState<DashRange>('24h');
  const [chartMode, setChartMode] = useState<ChartMode>('tokens');
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [recent, setRecent] = useState<UsagePage | null>(null);
  const [ports, setPorts] = useState<Obj[]>([]);
  const [modelCount, setModelCount] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);
  const visible = useDocumentVisible();

  const loadUsage = useCallback(async () => {
    setLoading(true);
    try {
      const { start, end, bucket } = rangeBounds(range);
      const q = `start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}`;
      const [sumRes, serRes, recRes] = await Promise.all([
        withDeadline((s) => request(`/usage/summary?${q}`, 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request(`/usage/series?${q}&bucket=${bucket}`, 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request(`/usage/requests?${q}&limit=6&offset=0`, 'GET', undefined, s)).catch(() => null),
      ]);
      if (sumRes && typeof sumRes === 'object') setSummary(sumRes as UsageSummary);
      if (serRes && typeof serRes === 'object') setSeries(serRes as SeriesResult);
      if (recRes && typeof recRes === 'object') setRecent(recRes as UsagePage);
    } finally {
      setLoading(false);
    }
  }, [range]);

  // Usage polling: immediate on range change, every 10 s while the tab is visible.
  useEffect(() => {
    if (!visible) return;
    void loadUsage();
    const timer = setInterval(() => void loadUsage(), 10000);
    return () => clearInterval(timer);
  }, [loadUsage, visible]);

  // Slow-changing data: only on config revision / connection changes.
  useEffect(() => {
    let alive = true;
    void request('/ports')
      .then((res) => {
        if (alive && Array.isArray(res)) setPorts(sortPortsRecommended(res as Obj[]));
      })
      .catch(() => {});
    void request('/providers')
      .then((res) => {
        if (!alive) return;
        const maps = Array.isArray(object(res).model_mappings) ? (object(res).model_mappings as Obj[]) : [];
        setModelCount(maps.filter((m) => m.enabled !== false).length);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [u.config.revision, u.state.connected]);

  const d = object(u.state.device);
  const capDev = object(u.capabilities.device);
  const conn = object(u.state.connection || u.state.link);
  const maxConcurrent = Math.max(1, Number(u.config.host?.max_concurrent || 8));

  const psramFree = number(deviceTelemetryValue(d, 'psram_free', 'psram_free_bytes')) ?? number(d.memory?.psram_free);
  const psramTotal = number(deviceTelemetryValue(d, 'psram_total', 'psram_total_bytes')) ?? number(capDev.psram_bytes);
  const internalFree = number(deviceTelemetryValue(d, 'internal_free', 'internal_free_bytes')) ?? number(d.memory?.internal_free);
  const tempC = number(deviceTelemetryValue(d, 'chip_temperature_c', 'temperature_celsius')) ?? number(d.temperature_celsius);
  const cpuPct = number(deviceTelemetryValue(d, 'cpu_load_percent'));
  const psramUsedPct = psramFree !== null && psramTotal && psramTotal > 0 ? ((psramTotal - psramFree) / psramTotal) * 100 : null;
  const latest = history.at(-1);
  const serialRate = latest && (latest.down !== null || latest.up !== null) ? (latest.down || 0) + (latest.up || 0) : null;

  const recentItems = recent?.items || [];
  const ttftList = recentItems.map((r) => r.ttft_ms).filter((v): v is number => typeof v === 'number' && v > 0);
  const tpsList = recentItems.map((r) => r.tps).filter((v): v is number => typeof v === 'number' && v > 0);
  const avgTTFT = ttftList.length ? Math.round(ttftList.reduce((a, b) => a + b, 0) / ttftList.length) : null;
  const avgTPS = tpsList.length ? tpsList.reduce((a, b) => a + b, 0) / tpsList.length : null;

  const tokens = summary?.tokens;
  const cacheRatio = tokens && tokens.input > 0 ? `${((tokens.cache_read / tokens.input) * 100).toFixed(0)}%` : '—';

  const buckets = series?.buckets || [];
  const tokenLabels = buckets.map((b) =>
    new Date(b.start).toLocaleString(
      'zh-CN',
      range === 'today' || range === '24h' ? { hour: '2-digit', minute: '2-digit' } : { month: '2-digit', day: '2-digit', timeZone: 'UTC' },
    ),
  );
  const tokenSeries: ChartSeries[] = [
    { id: 'in', label: '输入', color: 'var(--chart-1)', values: buckets.map((b) => b.input_tokens) },
    { id: 'out', label: '输出', color: 'var(--chart-2)', values: buckets.map((b) => b.output_tokens) },
    { id: 'cache', label: '缓存命中', color: 'var(--chart-3)', values: buckets.map((b) => b.cache_read_tokens) },
  ];
  const hwPoints = history.slice(-60);
  const hwLabels = hwPoints.map((p) => new Date(p.time).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' }));

  const steps = setupSteps(status);
  const doneCount = steps.filter((s) => s.done).length;
  const fresh = (v: React.ReactNode) => (u.isFresh ? v : '—');

  const connectPort = (name: string) => {
    const savedBaud = Number(u.config.host?.baud) > 0 ? Number(u.config.host?.baud) : 115200;
    const savedFlow = Boolean(u.config.host?.flow_control);
    u.action('/connect', { port: name, baud: savedBaud, flow_control: savedFlow }, `已连接 ${name} 并完成加密配对。`, `正在连接 ${name}`);
  };

  const stepBody = (step: SetupStep) => {
    if (step.id === 'device') {
      if (step.done) return null;
      if (conn.claim_requires_boot === true) {
        return <p className="u2-hint">此开发板绑定过其他电脑：按一下板载 BOOT 键后，使用页面顶部的「重试配对」。</p>;
      }
      return (
        <div className="stack-xs">
          <div className="row wrap">
            {ports.slice(0, 3).map((p) => (
              <button
                type="button"
                key={String(p.name)}
                className={`u2-btn sm ${p.recommended ? 'primary' : ''}`}
                disabled={u.blocked}
                title={String(p.friendly_name || p.description || p.name)}
                onClick={() => connectPort(String(p.name))}
              >
                连接 {String(p.name)}
                <span className="u2-dash-port-kind">
                  {portKindLabel(p)}
                  {p.recommended ? ' · 推荐' : ''}
                </span>
              </button>
            ))}
            {ports.length === 0 && <span className="u2-hint">未检测到串口，请确认数据线已插好。</span>}
            <button type="button" className="u2-btn ghost sm" onClick={() => onNavigate('hardware')}>
              查看全部串口
            </button>
            <button type="button" className="u2-btn ghost sm" onClick={() => onNavigate('hardware-firmware')}>
              空板刷机
            </button>
          </div>
          {ports.some((p) => p.kind === 'esp32_native_usb') && ports.some((p) => p.kind === 'usb_uart_bridge') && (
            <span className="u2-hint">双口开发板请优先插板面印有「USB」字样的接口（免驱、高速直连）；UART/COM 口在离线电脑上可能需预装驱动。</span>
          )}
        </div>
      );
    }
    if (step.id === 'network') {
      return step.done ? null : (
        <div className="row wrap">
          <button type="button" className="u2-btn sm tonal" disabled={!steps[0].done} onClick={() => onNavigate('hardware-network')}>
            <V2Icon name="wifi" size={14} />
            选择 Wi-Fi
          </button>
        </div>
      );
    }
    return step.done ? null : (
      <div className="row wrap">
        <button type="button" className="u2-btn sm tonal" onClick={() => onNavigate('providers')}>
          <V2Icon name="plus" size={14} />
          添加模型服务
        </button>
        {modelCount !== null && <span className="u2-hint">已发布 {modelCount} 个模型</span>}
      </div>
    );
  };

  const nodeLabels: Record<string, string> = { proxy: '本机代理', serial: '串口', pairing: 'ESP32-S3', uplink: '外网', models: '模型' };
  const pathOrder: ChainSegment['id'][] = ['proxy', 'serial', 'pairing', 'uplink', 'models'];

  return (
    <div className="stack-lg">
      <PageHeader
        title="概览"
        subtitle="链路状态、关键指标与最近请求一览。"
        actions={
          <>
            {status.ready && (
              <>
                <button type="button" className="u2-btn primary sm" onClick={() => onNavigate('chat')}>
                  <V2Icon name="chat" size={14} />
                  开始对话
                </button>
                <button type="button" className="u2-btn sm" onClick={() => onNavigate('clients')}>
                  <V2Icon name="plug" size={14} />
                  接入编程工具
                </button>
              </>
            )}
            <Segmented
              ariaLabel="统计时间区间"
              value={range}
              onChange={setRange}
              options={[
                { id: 'today', label: '今日' },
                { id: '24h', label: '24 小时' },
                { id: '7d', label: '7 天' },
                { id: '30d', label: '30 天' },
              ]}
            />
          </>
        }
      />

      {!status.ready ? (
        <Card
          title="开始使用"
          sub="完成以下 3 步即可在浏览器对话或接入编程工具；电脑本身无需联网。"
          icon="spark"
          tone="accent"
          actions={<Badge tone={doneCount === 3 ? 'ok' : 'accent'}>已完成 {doneCount}/3</Badge>}
          ariaLabel="开始使用"
        >
          <ol className="u2-setup-steps">
            {steps.map((step, i) => (
              <li key={step.id} className={`u2-setup-step ${step.done ? 'done' : ''} ${!step.done && steps.slice(0, i).every((s) => s.done) ? 'current' : ''}`}>
                <span className="u2-setup-index" aria-hidden="true">
                  {step.done ? <V2Icon name="check" size={14} /> : i + 1}
                </span>
                <div className="stack-sm grow">
                  <div className="row-between">
                    <strong>{step.title}</strong>
                    <Badge tone={step.done ? 'ok' : step.tone === 'bad' ? 'bad' : step.tone === 'warn' ? 'warn' : 'neutral'}>{step.done ? '已完成' : '待完成'}</Badge>
                  </div>
                  <span className="u2-hint">{step.detail}</span>
                  {stepBody(step)}
                </div>
              </li>
            ))}
          </ol>
        </Card>
      ) : (
        <section className="u2-card u2-linkpath-card" aria-label="链路状态">
          <div className="u2-linkpath">
            {pathOrder.map((id, i) => {
              const seg = status.segments.find((s) => s.id === id)!;
              return (
                <React.Fragment key={id}>
                  {i > 0 && <span className="u2-linkpath-sep" aria-hidden="true" />}
                  <button type="button" className="u2-linkpath-node" onClick={() => onNavigate(seg.target)} title={seg.detail}>
                    <span className="row-sm">
                      <StatusDot tone={seg.tone === 'neutral' ? 'neutral' : seg.tone} />
                      <strong>{nodeLabels[id]}</strong>
                    </span>
                    <span className="u2-linkpath-detail">{seg.detail}</span>
                  </button>
                </React.Fragment>
              );
            })}
          </div>
        </section>
      )}

      <section className="grid-4" aria-label="关键指标">
        <Stat
          label="请求数"
          icon="bolt"
          value={summary ? fmt(summary.total) : '—'}
          sub={
            <>
              <span>成功率 {summary && summary.total > 0 ? usageSuccessRate(summary) : '—'}</span>
              {summary && summary.failed > 0 && <span className="text-bad">失败 {summary.failed}</span>}
            </>
          }
        />
        <Stat
          label="Token 用量"
          icon="token"
          value={formatAdaptiveTokens(tokens?.total ?? 0)}
          sub={
            <>
              <span>
                入 {formatAdaptiveTokens(tokens?.input ?? 0)} · 出 {formatAdaptiveTokens(tokens?.output ?? 0)}
              </span>
              <span>缓存 {cacheRatio}</span>
            </>
          }
        />
        <Stat
          label="估算费用"
          icon="coin"
          value={formatMicrosCost(summary?.cost_by_currency)}
          sub={
            <button type="button" className="u2-link-btn" onClick={() => onNavigate('observability')}>
              查看账单明细 →
            </button>
          }
        />
        <Stat
          label="首字延迟"
          icon="clock"
          value={avgTTFT !== null ? fmt(avgTTFT) : '—'}
          unit={avgTTFT !== null ? 'ms' : undefined}
          sub={
            <>
              <span>输出 {avgTPS !== null ? `${avgTPS.toFixed(1)} tok/s` : '—'}</span>
              <span>近 {recentItems.length} 次均值</span>
            </>
          }
        />
      </section>

      <section className="grid-sidebar">
        <Card
          title={chartMode === 'tokens' ? 'Token 趋势' : '串口吞吐（最近 60 个采样）'}
          sub={chartMode === 'tokens' ? '按时间统计输入、输出与缓存命中 Token。' : '开发板与电脑之间的实时数据速率。'}
          actions={
            <Segmented
              ariaLabel="图表视图"
              value={chartMode}
              onChange={setChartMode}
              options={[
                { id: 'tokens', label: 'Token 趋势' },
                { id: 'serial', label: '串口吞吐' },
              ]}
            />
          }
        >
          {chartMode === 'tokens' ? (
            <AreaChart series={tokenSeries} labels={tokenLabels} legendMode="sum" formatValue={formatAdaptiveTokens} emptyText="当前时间范围内还没有请求记录。" height={220} />
          ) : (
            <AreaChart series={serialSeries(hwPoints)} labels={hwLabels} emptyText="连接并配对开发板后每秒采样。" height={220} />
          )}
        </Card>

        <Card title="设备健康" sub={u.isFresh ? `ESP32-S3 · 固件 ${String(capDev.firmware || '—')}` : '等待开发板实时数据'} icon="cpu">
          <div className="stack">
            <Meter
              label="PSRAM 使用"
              value={fresh(psramUsedPct !== null ? `${psramUsedPct.toFixed(0)}% · 空闲 ${bytes(psramFree)}` : psramFree !== null ? `空闲 ${bytes(psramFree)}` : '—')}
              percent={u.isFresh ? psramUsedPct : null}
            />
            <Meter label="CPU 负载" value={fresh(cpuPct !== null ? `${fmt(cpuPct, 0)}%` : '—')} percent={u.isFresh ? cpuPct : null} />
            <Meter
              label="并发槽位"
              value={u.state.connected ? `${u.active} / ${maxConcurrent}` : '—'}
              percent={u.state.connected ? (u.active / maxConcurrent) * 100 : null}
            />
          </div>
          <div className="u2-kv-list">
            <KVRow label="内部 RAM 空闲" value={fresh(internalFree !== null ? bytes(internalFree) : '—')} mono />
            <KVRow label="芯片温度" value={fresh(tempC !== null ? `${fmt(tempC, 1)} °C` : '—')} mono />
            <KVRow label="串口速率" value={serialRate !== null ? `${serialRate.toFixed(1)} KiB/s` : '—'} mono />
            <KVRow
              label="运行时长"
              value={fresh(d.uptime_ms !== undefined ? `${fmt(Number(d.uptime_ms || 0) / 3600000, 1)} 小时 · ${resetReason(d.reset_reason)}` : '—')}
            />
          </div>
        </Card>
      </section>

      <Card
        variant="flush"
        title="最近请求"
        sub="经开发板转发的最新 6 次模型调用。"
        actions={
          <button type="button" className="u2-btn sm ghost" onClick={() => onNavigate('observability')}>
            全部记录
            <V2Icon name="chevron-right" size={14} />
          </button>
        }
      >
        {recentItems.length === 0 ? (
          <div className="u2-dash-empty">
            <EmptyState
              icon="pulse"
              title="还没有请求记录"
              text={
                <>
                  在「AI 对话」中提问，或让编程工具访问 <code className="u2-inline-code">{u.baseURL || 'http://localhost:8765/v1'}</code> 后，这里会实时显示。
                </>
              }
              action={
                <button type="button" className="u2-btn sm tonal" onClick={() => onNavigate('chat')}>
                  去对话
                </button>
              }
            />
          </div>
        ) : (
          <div className="u2-table-wrap">
            <table className="u2-table">
              <thead>
                <tr>
                  <th>时间</th>
                  <th>模型 / 客户端</th>
                  <th>状态</th>
                  <th className="num">首字 / 速度</th>
                  <th className="num">Token / 费用</th>
                </tr>
              </thead>
              <tbody>
                {recentItems.map((r) => (
                  <tr key={r.id}>
                    <td className="mono nowrap">
                      {new Date(r.finished_at || r.started_at).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })}
                    </td>
                    <td>
                      <div className="row-sm">
                        <span className="mono strong">{r.public_model || r.source_model || '—'}</span>
                        {r.bridged && <Badge tone="accent">桥接</Badge>}
                      </div>
                      <div className="sub">
                        {clientDisplayName(r.client_id)} · {r.provider_name || r.provider_id || '默认'}
                      </div>
                    </td>
                    <td>
                      <Badge tone={outcomeTone(r.outcome)}>
                        {outcomeLabels[r.outcome] || r.outcome}
                        {r.outcome !== 'cancelled' && r.http_status ? ` ${r.http_status}` : ''}
                      </Badge>
                    </td>
                    <td className="num mono">
                      <div>{r.ttft_ms != null ? `${Math.round(r.ttft_ms)} ms` : `${Math.round(r.duration_ms)} ms`}</div>
                      <div className="sub">{r.tps != null ? `${r.tps.toFixed(1)} tok/s` : '—'}</div>
                    </td>
                    <td className="num mono">
                      <div>{r.tokens ? formatAdaptiveTokens(r.tokens.total) : '—'}</div>
                      <div className="sub">{formatSingleCost(r.cost_micros, r.currency)}</div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  );
}
