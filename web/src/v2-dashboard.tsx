import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import {
  CatalogModel,
  Client,
  SeriesResult,
  UsagePage,
  UsageSummary,
  formatMicrosCost,
  formatSingleCost,
  operationError,
  outcomeLabels,
  usageSuccessRate,
} from './aggregation';
import {
  Obj,
  Point,
  activeUplinkLabel,
  bytes,
  computerLinkLabel,
  deviceTelemetryValue,
  fmt,
  formatTokenCount,
  number,
  object,
  portKindLabel,
  sortPortsRecommended,
  wifiConnected,
} from './model';
import { AreaChart, Badge, RankBars, Segmented, UIContext, V2Icon } from './v2-primitives';

type DashRange = 'today' | '24h' | '7d' | '30d';
type ChartMode = 'tokens' | 'hardware';
type RankMode = 'model' | 'provider' | 'client';

function rangeBounds(range: DashRange): { start: Date; end: Date; bucket: string } {
  const end = new Date();
  if (range === 'today') {
    const start = new Date(end);
    start.setHours(0, 0, 0, 0);
    return { start, end, bucket: 'hour' };
  }
  if (range === '24h') {
    return { start: new Date(end.getTime() - 24 * 3600 * 1000), end, bucket: 'hour' };
  }
  if (range === '7d') {
    return { start: new Date(end.getTime() - 7 * 24 * 3600 * 1000), end, bucket: 'day' };
  }
  return { start: new Date(end.getTime() - 30 * 24 * 3600 * 1000), end, bucket: 'day' };
}

export function V2Dashboard({
  ui: u,
  history,
  notify,
  onNavigate,
}: {
  ui: UIContext;
  history: Point[];
  notify: (kind: 'ok' | 'bad', text: string) => void;
  onNavigate: (page: string) => void;
}) {
  const [range, setRange] = useState<DashRange>('24h');
  const [chartMode, setChartMode] = useState<ChartMode>('tokens');
  const [rankMode, setRankMode] = useState<RankMode>('model');
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [series, setSeries] = useState<SeriesResult | null>(null);
  const [recent, setRecent] = useState<UsagePage | null>(null);
  const [clients, setClients] = useState<Client[]>([]);
  const [catalogByClient, setCatalogByClient] = useState<Record<string, CatalogModel[]>>({});
  const [providerCount, setProviderCount] = useState<{ enabled: number; total: number; models: number }>({
    enabled: 0,
    total: 0,
    models: 0,
  });
  const [selectedModel, setSelectedModel] = useState<Record<string, string>>({});
  const [switchingClient, setSwitchingClient] = useState('');
  const [ports, setPorts] = useState<Obj[]>([]);
  const [loading, setLoading] = useState(false);

  const loadTelemetry = useCallback(async () => {
    setLoading(true);
    try {
      const { start, end, bucket } = rangeBounds(range);
      const q = `start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}`;
      const [sumRes, serRes, recRes, cliRes, provRes, codexCat, claudeCat, openCat] = await Promise.all([
        withDeadline((s) => request(`/usage/summary?${q}&group_by=${rankMode}`, 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request(`/usage/series?${q}&bucket=${bucket}`, 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request(`/usage/requests?${q}&limit=8&offset=0`, 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request('/clients', 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request('/providers', 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request('/catalog?client=codex&switchboard=1', 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request('/catalog?client=claude&switchboard=1', 'GET', undefined, s)).catch(() => null),
        withDeadline((s) => request('/catalog?client=opencode&switchboard=1', 'GET', undefined, s)).catch(() => null),
      ]);

      if (sumRes && typeof sumRes === 'object') setSummary(sumRes as UsageSummary);
      if (serRes && typeof serRes === 'object') setSeries(serRes as SeriesResult);
      if (recRes && typeof recRes === 'object') setRecent(recRes as UsagePage);

      const cliList = Array.isArray((cliRes as { clients?: Client[] })?.clients)
        ? (cliRes as { clients: Client[] }).clients
        : [];
      setClients(cliList);

      const cats: Record<string, CatalogModel[]> = {
        codex: Array.isArray((codexCat as { models?: CatalogModel[] })?.models)
          ? (codexCat as { models: CatalogModel[] }).models
          : [],
        claude: Array.isArray((claudeCat as { models?: CatalogModel[] })?.models)
          ? (claudeCat as { models: CatalogModel[] }).models
          : [],
        opencode: Array.isArray((openCat as { models?: CatalogModel[] })?.models)
          ? (openCat as { models: CatalogModel[] }).models
          : [],
      };
      setCatalogByClient(cats);

      if (provRes && typeof provRes === 'object') {
        const provObj = object(provRes);
        const list = Array.isArray(provObj.providers) ? provObj.providers : [];
        const maps = Array.isArray(provObj.model_mappings) ? provObj.model_mappings : [];
        setProviderCount({
          enabled: list.filter((p: Obj) => p.enabled !== false).length,
          total: list.length,
          models: maps.filter((m: Obj) => m.enabled !== false).length,
        });
      }

      setSelectedModel((prev) => {
        const next = { ...prev };
        for (const c of cliList) {
          const models = cats[c.id] || [];
          const bound = c.binding?.model;
          if (bound && models.some((m) => m.public_model === bound)) {
            next[c.id] = bound;
          } else if (!next[c.id] || !models.some((m) => m.public_model === next[c.id])) {
            next[c.id] = models[0]?.public_model || '';
          }
        }
        return next;
      });
    } finally {
      setLoading(false);
    }
  }, [range, rankMode]);

  useEffect(() => {
    void loadTelemetry();
    const timer = setInterval(() => {
      void loadTelemetry();
    }, 8000);
    return () => clearInterval(timer);
  }, [loadTelemetry, u.config.revision]);

  useEffect(() => {
    let alive = true;
    void request('/ports')
      .then((res) => {
        if (alive && Array.isArray(res)) setPorts(res as Obj[]);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [u.state.connected, u.state.connection?.port]);

  const d = object(u.state.device);
  const net = object(d.network);
  const llm = object(u.state.llm);
  const hostCfg = object(u.config.host);
  const capDev = object(u.capabilities.device);
  const uart = object(d.uart);
  const link = object(u.state.connection || u.state.link);

  const boundCount = clients.filter((c) => c.binding?.state === 'active').length;
  const maxConcurrent = Math.max(1, Number(hostCfg.max_concurrent || 8));
  const poolEnabled = hostCfg.pool_enabled !== false;
  const multiTarget = capDev.multi_target === true;

  const psramFree = number(deviceTelemetryValue(d, 'psram_free', 'psram_free_bytes')) ?? number(d.memory?.psram_free);
  const psramTotal = number(deviceTelemetryValue(d, 'psram_total', 'psram_total_bytes')) ?? number(capDev.psram_bytes);
  const internalFree =
    number(deviceTelemetryValue(d, 'internal_free', 'internal_free_bytes')) ?? number(d.memory?.internal_free);
  const tempC = number(deviceTelemetryValue(d, 'chip_temperature_c', 'temperature_celsius')) ?? number(d.temperature_celsius);
  const cpuPct = number(deviceTelemetryValue(d, 'cpu_load_percent'));
  const psramUsedPct =
    psramFree !== null && psramTotal && psramTotal > 0 ? Math.max(0, Math.min(100, ((psramTotal - psramFree) / psramTotal) * 100)) : null;

  const recentItems = recent?.items || [];
  const ttftList = recentItems.map((r) => r.ttft_ms).filter((v): v is number => typeof v === 'number' && v > 0);
  const tpsList = recentItems.map((r) => r.tps).filter((v): v is number => typeof v === 'number' && v > 0);
  const avgTTFT = ttftList.length ? Math.round(ttftList.reduce((a, b) => a + b, 0) / ttftList.length) : null;
  const avgTPS = tpsList.length
    ? tpsList.reduce((a, b) => a + b, 0) / tpsList.length
    : number(llm.output_tokens_per_second) || null;

  const totalTokens = summary?.tokens?.total ?? number(llm.total_tokens) ?? 0;
  const cacheRead = summary?.tokens?.cache_read ?? 0;
  const cacheRatio =
    summary?.tokens && summary.tokens.input > 0 ? `${((cacheRead / summary.tokens.input) * 100).toFixed(0)}%` : '—';
  const latestPoint = history.at(-1);
  const serialRateKiB =
    latestPoint && (latestPoint.down !== null || latestPoint.up !== null)
      ? (latestPoint.down || 0) + (latestPoint.up || 0)
      : null;

  const wireActive = Boolean(u.statusGood);

  const buckets = series?.buckets || [];
  const seriesLabels = buckets.map((b) =>
    new Date(b.start).toLocaleString('zh-CN', range === 'today' || range === '24h' ? { hour: '2-digit', minute: '2-digit' } : { month: '2-digit', day: '2-digit' }),
  );
  const tokenSeries = [
    { id: 'in', label: '输入 Token', color: '#22d3ee', values: buckets.map((b) => b.input_tokens) },
    { id: 'out', label: '输出 Token', color: '#818cf8', values: buckets.map((b) => b.output_tokens) },
    { id: 'cache', label: '缓存命中', color: '#10b981', values: buckets.map((b) => b.cache_read_tokens) },
  ];

  const hwPoints = history.slice(-60);
  const hwLabels = hwPoints.map((p) => new Date(p.time).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' }));
  const hwSeries = [
    { id: 'rx', label: '串口下行 KiB/s', color: '#22d3ee', values: hwPoints.map((p) => (p.up !== null ? Number(p.up.toFixed(1)) : null)) },
    { id: 'tx', label: '串口上行 KiB/s', color: '#818cf8', values: hwPoints.map((p) => (p.down !== null ? Number(p.down.toFixed(1)) : null)) },
    { id: 'cpu', label: 'CPU 负载 %', color: '#f59e0b', values: hwPoints.map((p) => p.cpu) },
  ];

  const rankGroups = [...(summary?.groups || [])]
    .sort((a, b) => b.tokens.total - a.tokens.total || b.total - a.total)
    .slice(0, 6);
  const rankItems = rankGroups.map((g, i) => ({
    key: g.key || `empty-${i}`,
    label: g.key || '未归因 / 默认',
    value: g.tokens.total > 0 ? g.tokens.total : g.total,
    formatted: `${formatTokenCount(g.tokens.total)} · ${formatMicrosCost(g.cost_by_currency)}`,
    sub: `${g.total} 次请求 · 成功率 ${usageSuccessRate(g)}`,
  }));

  const handleQuickSwitch = async (clientId: string) => {
    const model = selectedModel[clientId];
    if (!model) return;
    setSwitchingClient(clientId);
    try {
      await withDeadline((s) => request(`/clients/${clientId}/switch`, 'POST', { model }, s));
      notify('ok', `已将 ${clientId} 切换至 ${model}`);
      await loadTelemetry();
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setSwitchingClient('');
    }
  };

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>运行总览与遥测看板</h1>
          <p>端到端硬件安全链路状态、ESP32-S3 实时硬件健康、Token 消耗与费用全景监控。</p>
        </div>
        <div className="u2-page-actions">
          <Segmented
            ariaLabel="统计时间区间"
            value={range}
            onChange={setRange}
            options={[
              { id: 'today', label: '今日' },
              { id: '24h', label: '24h' },
              { id: '7d', label: '7d' },
              { id: '30d', label: '30d' },
            ]}
          />
          <button type="button" className="u2-btn" disabled={loading} onClick={() => void loadTelemetry()}>
            <V2Icon name="refresh" size={15} />
            {loading ? '同步中' : '刷新看板'}
          </button>
          <button type="button" className="u2-btn" onClick={() => onNavigate('chat')}>
            <V2Icon name="spark" size={15} />
            打开 AI 对话
          </button>
          <button type="button" className="u2-btn primary" onClick={() => onNavigate('providers')}>
            <V2Icon name="plus" size={15} />
            配置大模型
          </button>
        </div>
      </header>

      {!u.statusGood && (
        <section className="u2-panel" aria-label="三步快速开始">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">三步快速开始（全自动协商加密，无需手动复制密钥）</h2>
              <p className="u2-panel-sub">面向办公电脑联网隔离环境：仅使用 USB 串口驱动外部 ESP32-S3 小板联网，不安装虚拟网卡或修改代理。</p>
            </div>
          </div>
          <div className="u2-onboarding-grid">
            <div className={`u2-step-card ${u.state.connected && u.state.paired ? 'done' : ''}`}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                <strong>① 插上串口小板并连接</strong>
                <Badge tone={u.state.connected && u.state.paired ? 'ok' : 'warn'}>
                  {u.state.connected && u.state.paired ? '已连接并加密绑定' : '待连接'}
                </Badge>
              </div>
              <span className="u2-hint">点击下方端口即自动握手并协商加密密钥，无需手动输入配对码。</span>
              {!u.state.connected || !u.state.paired ? (
                <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                  {sortPortsRecommended(ports).slice(0, 4).map((p) => (
                    <button
                      type="button"
                      key={String(p.name)}
                      className={`u2-btn sm ${p.recommended ? 'primary' : ''}`}
                      disabled={u.blocked}
                      title={String(p.friendly_name || p.description || p.name)}
                      onClick={() =>
                        u.action(
                          '/connect',
                          { port: String(p.name), baud: 115200, flow_control: false },
                          `已连接 ${String(p.name)} 并自动完成安全绑定。`,
                        )
                      }
                    >
                      连接 {String(p.name)}（{portKindLabel(p)}）
                    </button>
                  ))}
                  <button type="button" className="u2-btn sm" onClick={() => onNavigate('hardware')}>
                    查看全部串口 / 切换端口
                  </button>
                  <button type="button" className="u2-btn sm" onClick={() => onNavigate('firmware')}>
                    空板一键刷机 →
                  </button>
                </div>
              ) : (
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                  <span className="mono" style={{ fontSize: 12 }}>
                    当前端口：{String(link.port || 'COM')}
                  </span>
                  <button type="button" className="u2-btn sm" onClick={() => onNavigate('hardware')}>
                    切换其他端口
                  </button>
                </div>
              )}
            </div>

            <div className={`u2-step-card ${u.isFresh && net.connected ? 'done' : ''}`}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                <strong>② 连接 Wi-Fi / 手机热点</strong>
                <Badge tone={u.isFresh && net.connected ? 'ok' : 'neutral'}>
                  {u.isFresh && net.connected ? '已联网' : '未联网'}
                </Badge>
              </div>
              <span className="u2-hint">让桌面外的 ESP32-S3 小板独立连上 Wi-Fi 或手机热点，计算机保持完全隔离。</span>
              <div>
                <button type="button" className="u2-btn sm" onClick={() => onNavigate('hardware')}>
                  {u.isFresh && net.connected ? `已连接 ${String(net.ssid || activeUplinkLabel(net))}` : '去选择 Wi-Fi 网络 →'}
                </button>
              </div>
            </div>

            <div className={`u2-step-card ${providerCount.models > 0 ? 'done' : ''}`}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                <strong>③ 添加模型服务商并对话</strong>
                <Badge tone={providerCount.models > 0 ? 'ok' : 'neutral'}>
                  {providerCount.models > 0 ? `${providerCount.models} 个可用模型` : '待添加'}
                </Badge>
              </div>
              <span className="u2-hint">选用内置 14 个预设之一填入 API Key，即可在网页「AI 对话」或编程软件中使用。</span>
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                <button type="button" className="u2-btn primary sm" onClick={() => onNavigate('providers')}>
                  {providerCount.models > 0 ? '管理模型' : '选择预设 / 添加模型 →'}
                </button>
                {providerCount.models > 0 && (
                  <button type="button" className="u2-btn sm" onClick={() => onNavigate('chat')}>
                    开始 AI 对话
                  </button>
                )}
              </div>
            </div>
          </div>
        </section>
      )}

      {/* Row 1: 5-Stage End-to-End Pipeline Topology */}
      <section className="u2-topology" aria-label="硬件安全代理全链路拓扑">
        <button type="button" className={`u2-topo-node ${boundCount > 0 ? 'ok' : ''}`} onClick={() => onNavigate('clients')}>
          <div className="u2-topo-head">
            <span>1. AI 终端客户端</span>
            <Badge tone={boundCount > 0 ? 'ok' : 'neutral'}>{boundCount} / 3 已接管</Badge>
          </div>
          <div className="u2-topo-value">{boundCount > 0 ? '配置已同步至本地网关' : '等待绑定 Claude / Codex'}</div>
          <div className="u2-topo-sub">
            {clients.length
              ? clients.map((c) => `${c.id}:${c.binding?.state === 'active' ? c.binding.model : '未接管'}`).join(' · ')
              : '点击进入客户端路由'}
          </div>
        </button>

        <div className={`u2-topo-wire ${wireActive ? 'active' : ''}`} aria-hidden="true">
          <V2Icon name="arrow" size={16} />
        </div>

        <button type="button" className={`u2-topo-node ${!llm.paused ? 'ok' : 'warn'}`} onClick={() => onNavigate('hardware')}>
          <div className="u2-topo-head">
            <span>2. 本机 TLS & 桥接网关</span>
            <Badge tone={llm.paused ? 'warn' : 'accent'}>{llm.paused ? '已暂停' : poolEnabled ? 'HTTP/2 池' : '直连'}</Badge>
          </div>
          <div className="u2-topo-value mono">{u.config.effective_listeners?.api_listen || 'localhost:8765'}</div>
          <div className="u2-topo-sub">
            并发 {u.active}/{maxConcurrent} · Anthropic ⇄ OpenAI 桥接就绪
          </div>
        </button>

        <div className={`u2-topo-wire ${wireActive ? 'active' : ''}`} aria-hidden="true">
          <V2Icon name="arrow" size={16} />
        </div>

        <button type="button" className={`u2-topo-node ${u.state.connected ? 'ok' : 'warn'}`} onClick={() => onNavigate('hardware')}>
          <div className="u2-topo-head">
            <span>3. 物理串口数据通道</span>
            <Badge tone={u.state.connected ? 'ok' : 'warn'}>{u.kind === 'USB' ? '原生 USB' : u.kind}</Badge>
          </div>
          <div className="u2-topo-value mono">{link.port ? `${link.port} · ${u.state.paired ? 'Sec-2 已认证' : '待配对'}` : '未连接开发板'}</div>
          <div className="u2-topo-sub mono">
            RX {bytes(uart.rx_bytes)} · TX {bytes(uart.tx_bytes)} · 错帧 {fmt(uart.frame_errors ?? 0)}
          </div>
        </button>

        <div className={`u2-topo-wire ${u.isFresh && net.connected ? 'active' : ''}`} aria-hidden="true">
          <V2Icon name="arrow" size={16} />
        </div>

        <button type="button" className={`u2-topo-node ${u.isFresh && net.connected ? 'ok' : 'warn'}`} onClick={() => onNavigate('hardware')}>
          <div className="u2-topo-head">
            <span>4. ESP32-S3 硬件网桥</span>
            <Badge tone={net.connected ? 'ok' : 'warn'}>{multiTarget ? '32 目标白名单' : '单目标'}</Badge>
          </div>
          <div className="u2-topo-value">
            {u.isFresh && net.connected
              ? `${activeUplinkLabel(net)} · ${net.address || 'IP 就绪'}`
              : u.isFresh && wifiConnected(net) && net.wifi_ip_ready
                ? `已获 IP (${net.address || ''}) · 校验外网中`
                : '等待开发板上行网络'}
          </div>
          <div className="u2-topo-sub">
            {u.isFresh && wifiConnected(net) ? `${net.ssid || 'Wi-Fi'} (${fmt(net.rssi_dbm)} dBm)` : `固件 ${capDev.firmware || '—'}`}
          </div>
        </button>

        <div className={`u2-topo-wire ${providerCount.models > 0 && wireActive ? 'active' : ''}`} aria-hidden="true">
          <V2Icon name="arrow" size={16} />
        </div>

        <button type="button" className={`u2-topo-node ${providerCount.models > 0 ? 'ok' : ''}`} onClick={() => onNavigate('providers')}>
          <div className="u2-topo-head">
            <span>5. 云端大模型上游</span>
            <Badge tone={providerCount.models > 0 ? 'accent' : 'neutral'}>{providerCount.enabled} 供应商</Badge>
          </div>
          <div className="u2-topo-value">
            {providerCount.models > 0 ? `${providerCount.models} 个模型已发布` : `${providerCount.total} 个上游配置`}
          </div>
          <div className="u2-topo-sub">点此添加预设或通过 ESP32 探测模型目录</div>
        </button>
      </section>

      {/* Row 2: 6 KPI Telemetry Tiles */}
      <section className="u2-kpi-grid" aria-label="核心运行指标">
        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>区间请求 / 成功率</span>
            <V2Icon name="bolt" size={15} />
          </div>
          <div className="u2-kpi-value mono">{summary ? `${summary.total}` : fmt(llm.requests)}</div>
          <div className="u2-kpi-sub">
            <span>成功 {summary && summary.total > 0 ? usageSuccessRate(summary) : '—'}</span>
            <span className="mono">{summary ? `失败 ${summary.failed}` : ''}</span>
          </div>
        </div>

        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>Token 总吞吐</span>
            <V2Icon name="spark" size={15} />
          </div>
          <div className="u2-kpi-value mono">{formatTokenCount(totalTokens)}</div>
          <div className="u2-kpi-sub">
            <span>输入 {formatTokenCount(summary?.tokens?.input ?? 0)} / 输出 {formatTokenCount(summary?.tokens?.output ?? 0)}</span>
            <span>缓存 {cacheRatio}</span>
          </div>
        </div>

        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>估算费用支出</span>
            <V2Icon name="chart" size={15} />
          </div>
          <div className="u2-kpi-value mono">{formatMicrosCost(summary?.cost_by_currency)}</div>
          <div className="u2-kpi-sub">
            <span>按单价规则自动结算</span>
            <button type="button" className="u2-btn ghost sm" style={{ height: 22, padding: '0 6px' }} onClick={() => onNavigate('observability')}>
              明细 →
            </button>
          </div>
        </div>

        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>首字延迟 & 吞吐</span>
            <V2Icon name="pulse" size={15} />
          </div>
          <div className="u2-kpi-value mono">{avgTTFT !== null ? `${avgTTFT} ms` : '—'}</div>
          <div className="u2-kpi-sub">
            <span>输出速度 {avgTPS !== null ? `${avgTPS.toFixed(1)} tok/s` : '—'}</span>
            <span>近 {recentItems.length} 次均值</span>
          </div>
        </div>

        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>ESP32-S3 内存与温度</span>
            <V2Icon name="cpu" size={15} />
          </div>
          <div className="u2-kpi-value mono">{u.isFresh && psramFree !== null ? bytes(psramFree) : '—'}</div>
          <div className="u2-kpi-sub">
            <span>内部 RAM {u.isFresh && internalFree !== null ? bytes(internalFree) : '—'}</span>
            <span>{u.isFresh && tempC !== null ? `${fmt(tempC, 1)} °C` : cpuPct !== null && u.isFresh ? `CPU ${fmt(cpuPct, 0)}%` : '待采样'}</span>
          </div>
          {psramUsedPct !== null && u.isFresh && (
            <div className="u2-bar-track" title={`PSRAM 已用 ${psramUsedPct.toFixed(1)}%`}>
              <div className="u2-bar-fill" style={{ width: `${psramUsedPct.toFixed(1)}%` }} />
            </div>
          )}
        </div>

        <div className="u2-kpi">
          <div className="u2-kpi-label">
            <span>并发槽位 & 串口速率</span>
            <V2Icon name="usb" size={15} />
          </div>
          <div className="u2-kpi-value mono">
            {u.active} / {maxConcurrent}
          </div>
          <div className="u2-kpi-sub">
            <span>串口速率 {serialRateKiB !== null ? `${serialRateKiB.toFixed(1)} KiB/s` : '待流量'}</span>
            <span>{llm.paused ? '已暂停' : '就绪'}</span>
          </div>
          <div className="u2-bar-track">
            <div className="u2-bar-fill" style={{ width: `${Math.min(100, (u.active / maxConcurrent) * 100).toFixed(0)}%` }} />
          </div>
        </div>
      </section>

      {/* Row 3: Bento Analytics Charts */}
      <section className="u2-bento">
        <div className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">
                {chartMode === 'tokens' ? 'Token 消耗与吞吐趋势' : 'ESP32-S3 实时硬件曲线（最近 60 秒）'}
              </h2>
              <p className="u2-panel-sub">
                {chartMode === 'tokens'
                  ? '实时统计输入、缓存命中与输出 Token 时间分布。'
                  : '来自主机 SSE 的串口收发速率（KiB/s）与芯片 CPU 负载。'}
              </p>
            </div>
            <Segmented
              ariaLabel="图表视图切换"
              value={chartMode}
              onChange={setChartMode}
              options={[
                { id: 'tokens', label: 'Token 趋势' },
                { id: 'hardware', label: '硬件遥测' },
              ]}
            />
          </div>
          {chartMode === 'tokens' ? (
            <AreaChart
              series={tokenSeries}
              labels={seriesLabels}
              emptyText="当前时间窗口尚无对话 Token 记录，完成任意调用后自动绘制趋势图。"
            />
          ) : (
            <AreaChart
              series={hwSeries}
              labels={hwLabels}
              emptyText="连接并配对 ESP32-S3 后每秒实时采样硬件指标。"
            />
          )}
        </div>

        <div className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">用量与费用分布排行</h2>
              <p className="u2-panel-sub">按模型、供应商或接入客户端汇总占比。</p>
            </div>
            <Segmented
              ariaLabel="分布聚合维度"
              value={rankMode}
              onChange={setRankMode}
              options={[
                { id: 'model', label: '模型' },
                { id: 'provider', label: '供应商' },
                { id: 'client', label: '客户端' },
              ]}
            />
          </div>
          <RankBars items={rankItems} emptyText="该时间范围内尚无用量记录。" />
        </div>
      </section>

      {/* Row 4: Quick Client Switch & Recent Live Request Feed */}
      <section className="u2-grid-2">
        <div className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">快捷客户端切换台</h2>
              <p className="u2-panel-sub">直接切换 Claude Code / Codex / OpenCode 当前激活模型，无需离开看板。</p>
            </div>
            <button type="button" className="u2-btn sm" onClick={() => onNavigate('clients')}>
              详细配置与预览 →
            </button>
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            {clients.length === 0 ? (
              <div className="u2-chart-empty" style={{ height: 140 }}>
                <span>正在读取客户端接入状态…</span>
              </div>
            ) : (
              clients.map((c) => {
                const models = catalogByClient[c.id] || [];
                const isBound = c.binding?.state === 'active';
                return (
                  <div className="u2-client-row" key={c.id}>
                    <div>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                        <strong>{c.name || c.id}</strong>
                        <Badge tone={isBound ? 'ok' : 'neutral'}>{isBound ? '已接管' : '未绑定'}</Badge>
                      </div>
                      <span className="u2-hint mono" style={{ fontSize: 11 }}>
                        {isBound ? c.binding?.model : c.version || '未写入代理配置'}
                      </span>
                    </div>
                    <select
                      className="u2-select sm mono"
                      aria-label={`选择 ${c.id} 模型`}
                      value={selectedModel[c.id] || ''}
                      onChange={(e) => setSelectedModel((p) => ({ ...p, [c.id]: e.target.value }))}
                      disabled={models.length === 0}
                    >
                      {models.length === 0 ? (
                        <option value="">请先添加供应商并发布模型</option>
                      ) : (
                        models.map((m) => (
                          <option key={m.id} value={m.public_model}>
                            {m.public_model} ({m.provider_name}
                            {m.bridged ? ' · 桥接' : ''})
                          </option>
                        ))
                      )}
                    </select>
                    <button
                      type="button"
                      className="u2-btn primary sm"
                      disabled={!selectedModel[c.id] || switchingClient === c.id || u.blocked}
                      onClick={() => void handleQuickSwitch(c.id)}
                    >
                      {switchingClient === c.id ? '切换中…' : '立即切换'}
                    </button>
                  </div>
                );
              })
            )}
          </div>
        </div>

        <div className="u2-panel">
          <div className="u2-panel-head">
            <div>
              <h2 className="u2-panel-title">实时请求流水（最新 8 笔）</h2>
              <p className="u2-panel-sub">展示经过 ESP32 串口隧道的真实推理延迟、TTFT 与费用结算。</p>
            </div>
            <button type="button" className="u2-btn sm" onClick={() => onNavigate('observability')}>
              账单与实时抓包 →
            </button>
          </div>
          {recentItems.length === 0 ? (
            <div className="u2-chart-empty" style={{ height: 156 }}>
              <span>尚无历史请求，向 {u.baseURL || 'localhost:8765/v1'} 发起请求后将在此实时滚动展示。</span>
            </div>
          ) : (
            <div className="u2-table-wrap">
              <table className="u2-table">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>模型 / 客户端</th>
                    <th>状态</th>
                    <th>TTFT / TPS</th>
                    <th>Token / 费用</th>
                  </tr>
                </thead>
                <tbody>
                  {recentItems.map((r) => (
                    <tr key={r.id}>
                      <td className="mono" style={{ whiteSpace: 'nowrap' }}>
                        {new Date(r.finished_at || r.started_at).toLocaleTimeString('zh-CN')}
                      </td>
                      <td>
                        <div className="mono" style={{ fontWeight: 600 }}>
                          {r.public_model || r.source_model || '—'}
                          {r.bridged && (
                            <span style={{ marginLeft: 6 }}>
                              <Badge tone="accent">桥接</Badge>
                            </span>
                          )}
                        </div>
                        <div className="u2-hint">
                          {r.client_id || 'api'} · {r.provider_name || r.provider_id || 'default'}
                        </div>
                      </td>
                      <td>
                        <Badge tone={r.outcome === 'succeeded' ? 'ok' : r.outcome === 'failed' || r.outcome === 'rejected' ? 'bad' : 'warn'}>
                          {outcomeLabels[r.outcome] || r.outcome} {r.http_status ? `(${r.http_status})` : ''}
                        </Badge>
                      </td>
                      <td className="mono">
                        <div>{r.ttft_ms != null ? `${Math.round(r.ttft_ms)} ms` : `${Math.round(r.duration_ms)} ms`}</div>
                        <div className="u2-hint">{r.tps != null ? `${r.tps.toFixed(1)} tok/s` : '—'}</div>
                      </td>
                      <td className="mono">
                        <div>{r.tokens ? formatTokenCount(r.tokens.total) : '—'}</div>
                        <div className="u2-hint">{formatSingleCost(r.cost_micros, r.currency)}</div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </section>
    </>
  );
}
