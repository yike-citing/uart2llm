import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { SeriesResult, UsagePage, UsageSummary, clientDisplayName, fillSeriesBuckets, formatLatencyMs, formatMicrosCost, formatSingleCost, outcomeLabels, usageSuccessRate } from './aggregation';
import { Obj, Point, bytes, deviceTelemetryValue, explainError, fmt, formatAdaptiveTokens, number, object, portKindLabel, resetReason, sortPortsRecommended } from './model';
import { ChainSegment, LinkStatus } from './status';
import { AreaChart, Badge, Banner, Card, ChartSeries, EmptyState, KVRow, Meter, Notify, PageHeader, Segmented, Stat, StatusDot, UIContext, V2Icon } from './v2-primitives';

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
  const [range, setRangeState] = useState<DashRange>(() => {
    try {
      const saved = localStorage.getItem('u2_range');
      if (saved === 'today' || saved === '24h' || saved === '7d' || saved === '30d') return saved;
    } catch {
      /* ignore */
    }
    return '24h';
  });
  const setRange = (next: DashRange) => {
    setRangeState(next);
    try {
      localStorage.setItem('u2_range', next);
    } catch {
      /* ignore */
    }
  };
  const [chartMode, setChartMode] = useState<ChartMode>('tokens');
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [recent, setRecent] = useState<UsagePage | null>(null);
  const [ports, setPorts] = useState<Obj[]>([]);
  const [modelCount, setModelCount] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);
  const [connectingPort, setConnectingPort] = useState('');
  const globalConnecting = u.busyLabel?.startsWith('正在连接 ') ? u.busyLabel.slice('正在连接 '.length).trim() : '';
  const activeConnPort = connectingPort || globalConnecting;
  const [connectDiag, setConnectDiag] = useState<{ port: string; kind: string; vid: string; raw: string; friendly: string } | null>(null);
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
  const succeededRecent = recentItems.filter((r) => r.outcome === 'succeeded');
  const ttftList = succeededRecent.map((r) => r.ttft_ms).filter((v): v is number => typeof v === 'number' && v > 0);
  const tpsList = succeededRecent.map((r) => r.tps).filter((v): v is number => typeof v === 'number' && v > 0);
  const avgTTFT = ttftList.length ? Math.round(ttftList.reduce((a, b) => a + b, 0) / ttftList.length) : null;
  const avgTPS = tpsList.length ? tpsList.reduce((a, b) => a + b, 0) / tpsList.length : null;

  const tokens = summary?.tokens;
  const cacheRatio = tokens && tokens.input > 0 ? `${((tokens.cache_read / tokens.input) * 100).toFixed(0)}%` : '—';

  const bounds = rangeBounds(range);
  const buckets = fillSeriesBuckets(series?.buckets || [], bounds.start, bounds.end, bounds.bucket);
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

  useEffect(() => {
    if (u.state.connected && u.state.paired) setConnectDiag(null);
  }, [u.state.connected, u.state.paired]);

  useEffect(() => {
    const backendPort = String(conn.port || '').trim().toUpperCase();
    if (connectDiag && backendPort && backendPort !== connectDiag.port.toUpperCase()) {
      setConnectDiag(null);
    }
  }, [conn.port, connectDiag]);

  const connectPort = (name: string) => {
    const clean = name.trim();
    if (!clean) return;
    const savedBaud = Number(u.config.host?.baud) > 0 ? Number(u.config.host?.baud) : 115200;
    const savedFlow = Boolean(u.config.host?.flow_control);
    const meta = ports.find((p) => String(p.name || '').toUpperCase() === clean.toUpperCase());
    const kind = String(meta?.kind || '');
    const vid = String(meta?.vid || '').toUpperCase();
    setConnectDiag(null);
    setConnectingPort(clean);
    void u
      .run(
        async () => {
          try {
            const res = object(await request('/connect', 'POST', { port: clean, baud: savedBaud, flow_control: savedFlow }));
            await u.reload();
            if (res.connected !== true) {
              const raw = String(res.last_error || '未收到开发板响应');
              setConnectDiag({ port: clean, kind, vid, raw, friendly: explainError(raw) });
              return;
            }
            setConnectDiag(null);
            _notify('ok', `已连接 ${clean} 并完成加密配对。`);
          } catch (err) {
            const raw = err instanceof Error ? err.message : String(err);
            setConnectDiag({ port: clean, kind, vid, raw, friendly: explainError(err) });
            await u.reload().catch(() => {});
          }
        },
        '',
        `正在连接 ${clean}`,
      )
      .finally(() => setConnectingPort(''));
  };

  const renderConnectDiag = () => {
    if (activeConnPort) return null;
    const fallbackPort = String(conn.port || u.config.host?.serial_port || '').trim();
    const fallbackMeta = ports.find((p) => String(p.name || '').toUpperCase() === fallbackPort.toUpperCase());
    const diag =
      connectDiag ||
      (!u.state.connected && conn.last_error
        ? {
            port: fallbackPort || '上次串口',
            kind: String(fallbackMeta?.kind || ''),
            vid: String(fallbackMeta?.vid || '').toUpperCase(),
            raw: String(conn.last_error),
            friendly: explainError(conn.last_error),
          }
        : null);
    if (!diag) return null;
    let cleanRaw = diag.raw;
    try {
      const parsed = JSON.parse(diag.raw);
      if (parsed?.error?.message) cleanRaw = String(parsed.error.message);
    } catch {
      /* keep raw */
    }
    const isMissingOldPort = /the system cannot find the file specified|cannot find the file/i.test(cleanRaw);
    if (isMissingOldPort) {
      return (
        <Banner tone="warn" icon="info" title={`上次使用的 ${diag.port} 当前未插入`}>
          请确认数据线已插稳，直接点击上方当前检测到的端口连接。
        </Banner>
      );
    }
    const isNativeEsp32 = diag.kind === 'esp32_native_usb' || diag.vid === '303A';
    const isBridgePort = diag.kind === 'usb_uart_bridge';
    const nativeAlt = ports.find(
      (p) => (p.kind === 'esp32_native_usb' || String(p.vid || '').toUpperCase() === '303A') && String(p.name || '').toUpperCase() !== diag.port.toUpperCase(),
    );
    const looksBlankEsp32 = isNativeEsp32 || /uart hello timed out|uart session closed/i.test(cleanRaw);
    return (
      <Banner
        tone={isBridgePort && nativeAlt ? 'warn' : 'bad'}
        icon="alert"
        title={`未能完成固件握手（${diag.port}）`}
        actions={
          <>
            {nativeAlt && isBridgePort && (
              <button type="button" className="u2-btn primary sm" disabled={u.blocked} onClick={() => connectPort(String(nativeAlt.name))}>
                改连 {String(nativeAlt.name)}（原生 USB）
              </button>
            )}
            {looksBlankEsp32 && !(nativeAlt && isBridgePort) && (
              <button type="button" className="u2-btn primary sm" onClick={() => onNavigate('hardware-firmware')}>
                去空板一键刷机
              </button>
            )}
            <button type="button" className="u2-btn sm" onClick={() => onNavigate('hardware')}>
              查看连接详情
            </button>
          </>
        }
      >
        <div className="stack-xs">
          <span>
            {isNativeEsp32
              ? '已识别到 ESP32-S3 原生 USB 芯片，但未收到本程序固件握手。若是全新开发板，请直接点击「去空板一键刷机」写入内置固件；若已刷入固件，请重新插拔数据线。'
              : isBridgePort && nativeAlt
                ? `当前端口为通用 USB 转串口桥接口，检测到板载原生 USB 口 ${String(nativeAlt.name)}，建议优先改连原生 USB 口。`
                : diag.friendly}
          </span>
        </div>
      </Banner>
    );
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
            {ports.slice(0, 2).map((p, idx) => {
              const pName = String(p.name);
              const isThisConnecting = Boolean(activeConnPort) && activeConnPort.toUpperCase() === pName.toUpperCase();
              const isTopRecommended = idx === 0 && Boolean(p.recommended);
              return (
                <button
                  type="button"
                  key={pName}
                  className={`u2-btn sm ${isTopRecommended ? 'primary' : ''}`}
                  disabled={u.blocked || Boolean(activeConnPort)}
                  title={String(p.friendly_name || p.description || p.name)}
                  onClick={() => connectPort(pName)}
                >
                  {isThisConnecting ? '连接中…' : `连接 ${pName}`}
                  <span className="u2-dash-port-kind">
                    {isThisConnecting ? '' : `${portKindLabel(p)}${isTopRecommended ? ' · 推荐' : ''}`}
                  </span>
                </button>
              );
            })}
            {ports.length === 0 && <span className="u2-hint">未检测到串口，请确认数据线已插好。</span>}
            <button type="button" className="u2-btn sm" disabled={Boolean(activeConnPort)} onClick={() => onNavigate('hardware')}>
              查看全部串口
            </button>
            <button type="button" className="u2-btn sm" disabled={u.blocked || Boolean(activeConnPort)} onClick={() => onNavigate('hardware-firmware')}>
              空板刷机
            </button>
          </div>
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
          {modelCount !== null && modelCount > 0 ? '去填写 API Key' : '添加模型服务'}
        </button>
        {modelCount !== null && modelCount > 0 && <span className="u2-hint">已发布 {modelCount} 个模型，待补充 API Key</span>}
      </div>
    );
  };

  const nodeLabels: Record<string, string> = { proxy: '本机代理', serial: '串口', pairing: 'ESP32-S3', uplink: '外网', models: '模型' };
  const pathOrder: ChainSegment['id'][] = ['proxy', 'serial', 'pairing', 'uplink', 'models'];
  const retainedTotal = summary?.status?.retained ?? 0;
  const isBrandNewEmpty = !status.ready && summary !== null && retainedTotal === 0 && (recent?.items?.length ?? 0) === 0;
  const rangeSelector = (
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
  );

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
            {!isBrandNewEmpty && rangeSelector}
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
                    {step.done ? (
                      <Badge tone="ok">已完成</Badge>
                    ) : step.id === 'device' ? (
                      activeConnPort ? (
                        <Badge tone="accent">连接中</Badge>
                      ) : (
                        <Badge tone={step.tone === 'bad' ? 'bad' : 'warn'}>需优先连接</Badge>
                      )
                    ) : step.id === 'network' ? (
                      <Badge tone={!steps[0].done ? 'neutral' : step.tone === 'bad' ? 'bad' : 'warn'}>{!steps[0].done ? '等待连板' : '待连接'}</Badge>
                    ) : (
                      <Badge tone={step.tone === 'bad' ? 'bad' : 'accent'}>可提前配置</Badge>
                    )}
                  </div>
                  <span className="u2-hint">
                    {step.id === 'device' && activeConnPort
                      ? `正在尝试与 ${activeConnPort} 建立加密握手…`
                      : step.id === 'models' && !step.done && modelCount !== null && modelCount > 0
                        ? `已发布 ${modelCount} 个模型，所属服务商尚未填写 API Key`
                        : step.detail}
                  </span>
                  {stepBody(step)}
                </div>
              </li>
            ))}
          </ol>
          {!steps[0].done && (ports.some((p) => p.kind === 'esp32_native_usb') && ports.some((p) => p.kind === 'usb_uart_bridge') || ports.filter((p) => p.kind === 'esp32_native_usb').length >= 2) && (
            <div className="stack-xs">
              {ports.some((p) => p.kind === 'esp32_native_usb') && ports.some((p) => p.kind === 'usb_uart_bridge') && (
                <span className="u2-hint">双口开发板请优先插板面印有「USB」字样的接口（免驱、高速直连）；UART/COM 口在离线电脑上可能需预装驱动。</span>
              )}
              {ports.filter((p) => p.kind === 'esp32_native_usb').length >= 2 && (
                <span className="u2-hint">检测到多个原生 USB 口：不确定哪个是目标板时，可拔插一下开发板并点「查看全部串口 → 扫描」，消失再出现的即为目标端口。</span>
              )}
            </div>
          )}
          {renderConnectDiag()}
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

      <section className="stack-lg">
        {(() => {
          const metricsBody = (
            <div className="stack-lg">
              {isBrandNewEmpty && <div className="row-end">{rangeSelector}</div>}
      <section className="grid-4" aria-label="关键指标">
        <Stat
          label="请求数"
          icon="bolt"
          value={summary ? fmt(summary.total) : '—'}
          sub={
            <>
              <span title="成功率按已完成请求计算（不含主动取消）">成功率 {summary && summary.total > 0 ? usageSuccessRate(summary) : '—'}</span>
              {summary && summary.failed > 0 && <span className="text-bad">失败 {summary.failed}</span>}
              {summary && summary.cancelled > 0 && <span>取消 {summary.cancelled}</span>}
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
            <button type="button" className="u2-link-btn" style={{ color: 'var(--text-secondary)', textDecoration: 'none' }} onClick={() => onNavigate('observability')}>
              查看账单明细 →
            </button>
          }
        />
        <Stat
          label="响应延迟"
          icon="clock"
          value={avgTTFT !== null ? formatLatencyMs(avgTTFT) : '—'}
          sub={
            <>
              <span>输出 {avgTPS !== null ? `${avgTPS.toFixed(1)} tok/s` : '—'}</span>
              <span title="近 N 次包含流式首字测速数据 (TTFT) 的成功请求均值；非流式请求不计入此指标。">
                {ttftList.length > 0 ? `近 ${ttftList.length} 次含测速数据均值` : '暂无测速样本'}
              </span>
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
            <>
              <AreaChart series={tokenSeries} labels={tokenLabels} legendMode="sum" formatValue={formatAdaptiveTokens} emptyText="当前时间范围内还没有请求记录。" height={220} />
              {range !== '30d' && summary && summary.total === 0 && (summary.status?.retained ?? 0) > 0 && (
                <div className="row-center" style={{ marginTop: -8 }}>
                  <button type="button" className="u2-btn ghost sm" onClick={() => setRange('30d')}>
                    查看近 30 天历史记录
                  </button>
                </div>
              )}
            </>
          ) : (
            <AreaChart series={serialSeries(hwPoints)} labels={hwLabels} emptyText="连接并配对开发板后每秒采样。" height={220} />
          )}
        </Card>

        <Card title="设备健康" sub={u.isFresh ? `ESP32-S3 · 固件 ${String(capDev.firmware || '—')}` : '等待开发板实时数据'} icon="cpu">
          <div className="stack">
            <Meter
              label="开发板内存"
              value={fresh(psramUsedPct !== null ? `${psramUsedPct.toFixed(0)}% · 空闲 ${bytes(psramFree)}` : psramFree !== null ? `空闲 ${bytes(psramFree)}` : '—')}
              percent={u.isFresh ? psramUsedPct : null}
            />
            <Meter label="CPU 负载" value={fresh(cpuPct !== null ? `${fmt(cpuPct, 0)}%` : '—')} percent={u.isFresh ? cpuPct : null} />
            <Meter
              label="同时对话通道"
              value={u.state.connected ? `${u.active} / ${maxConcurrent}` : '—'}
              percent={u.state.connected ? (u.active / maxConcurrent) * 100 : null}
            />
          </div>
          <div className="u2-kv-list">
            <KVRow label="内部内存空闲" value={fresh(internalFree !== null ? bytes(internalFree) : '—')} mono />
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
                  在「AI 对话」中提问，或接入编程工具（<code className="u2-inline-code">{u.baseURL || 'http://localhost:8765/v1'}</code>）发起请求即可在此查看。
                </>
              }
              action={
                <div className="row wrap">
                  <button type="button" className="u2-btn sm tonal" onClick={() => onNavigate('chat')}>
                    去对话
                  </button>
                  {range !== '30d' && (summary?.status?.retained ?? 0) > 0 && (
                    <button type="button" className="u2-btn sm ghost" onClick={() => setRange('30d')}>
                      切到 30 天
                    </button>
                  )}
                </div>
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
                      <div>{r.ttft_ms != null ? formatLatencyMs(r.ttft_ms) : formatLatencyMs(r.duration_ms)}</div>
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
          if (isBrandNewEmpty) {
            return (
              <details className="u2-advanced">
                <summary>查看运行统计与最近请求（完成上方 3 步后自动填充数据）</summary>
                {metricsBody}
              </details>
            );
          }
          return metricsBody;
        })()}
      </section>
    </div>
  );
}
