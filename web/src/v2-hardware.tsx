import React, { useEffect, useState } from 'react';
import { request, streamRequest } from './api';
import { Field, Obj, activeUplinkLabel, buildPatch, bytes, deviceFields, fmt, hostFields, imageState, number, object, passwordEdit, portKindLabel, projectedCellularTransport, resetReason, signalQuality, sortPortsRecommended, wifiConnected } from './model';
import { useUnsavedChanges } from './components';
import { Badge, Segmented, ToggleSwitch, UIContext, V2Icon } from './v2-primitives';

type HwTab = 'link' | 'runtime' | 'firmware';

const getField = (key: string, device = false): Field =>
  (device ? deviceFields : hostFields).find((f) => f.key === key)!;

export function V2Hardware({
  ui: u,
  initialTab = 'link',
  notify,
}: {
  ui: UIContext;
  initialTab?: HwTab;
  notify: (kind: 'ok' | 'bad', text: string) => void;
}) {
  const [tab, setTab] = useState<HwTab>(initialTab);

  // Port & Pairing
  const [port, setPort] = useState(String(u.config.host?.serial_port || ''));
  const [ports, setPorts] = useState<Obj[]>([]);
  const [baud, setBaud] = useState(Number(u.config.host?.baud || 115200));
  const [flow, setFlow] = useState(Boolean(u.config.host?.flow_control));
  const [manualUART, setManualUART] = useState(false);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');

  // Wi-Fi form
  const [scanList, setScanList] = useState<Obj[]>([]);
  const [scanned, setScanned] = useState(false);
  const savedSSID = String(u.deviceConfig['wifi.ssid'] || '');
  const [ssid, setSSID] = useState(savedSSID);
  const [pwMode, setPwMode] = useState<'keep' | 'replace' | 'open'>(savedSSID ? 'keep' : 'replace');
  const [wifiPass, setWifiPass] = useState('');
  const [dhcp, setDhcp] = useState(u.deviceConfig['ip.dhcp'] !== false);
  const [ipAddr, setIpAddr] = useState(String(u.deviceConfig['ip.address'] || ''));
  const [ipGw, setIpGw] = useState(String(u.deviceConfig['ip.gateway'] || ''));
  const [ipMask, setIpMask] = useState(String(u.deviceConfig['ip.netmask'] || ''));
  const [ipDns, setIpDns] = useState(String(u.deviceConfig['ip.dns'] || ''));
  const [hostname, setHostname] = useState(String(u.deviceConfig['wifi.hostname'] || ''));

  // Cellular form
  const [cellEnabled, setCellEnabled] = useState(Boolean(u.deviceConfig['cellular.enabled']));
  const [uplinkPref, setUplinkPref] = useState(String(u.deviceConfig['uplink.preference'] || 'wifi_first'));
  const [cellTransport, setCellTransport] = useState(String(u.deviceConfig['cellular.transport'] || 'auto'));
  const [cellApn, setCellApn] = useState(String(u.deviceConfig['cellular.apn'] || ''));

  // Runtime Host Pool & Listeners
  const hostObj = object(u.config.host);
  const [poolEnabled, setPoolEnabled] = useState(hostObj.pool_enabled !== false);
  const [maxConc, setMaxConc] = useState(Number(hostObj.max_concurrent ?? 8));
  const [queueTimeout, setQueueTimeout] = useState(Number(hostObj.queue_timeout_seconds ?? 15));
  const [connTimeout, setConnTimeout] = useState(Number(hostObj.connect_timeout_seconds ?? 30));
  const [hdrTimeout, setHdrTimeout] = useState(Number(hostObj.header_timeout_seconds ?? 120));
  const [idleTimeout, setIdleTimeout] = useState(Number(hostObj.idle_timeout_seconds ?? 120));
  const [apiListen, setApiListen] = useState(String(hostObj.api_listen || 'localhost:8765'));
  const [adminListen, setAdminListen] = useState(String(hostObj.admin_listen || 'localhost:8766'));

  // Firmware & Blank-Board Wizard
  const [fwFile, setFwFile] = useState<File | undefined>();
  const [logs, setLogs] = useState<Obj>({});
  const [diagnostic, setDiagnostic] = useState<Obj | null>(null);
  const [tasks, setTasks] = useState<unknown>(null);
  const [presets, setPresets] = useState<Obj[]>([]);
  const [flashPort, setFlashPort] = useState('');
  const [flashing, setFlashing] = useState(false);
  const [flashProgress, setFlashProgress] = useState<{ percent: number; detail: string; stage: string } | null>(null);

  useUnsavedChanges(Boolean(password) || Boolean(wifiPass) || (Boolean(savedSSID) && pwMode === 'open'));

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (!port && u.config.host?.serial_port) setPort(String(u.config.host.serial_port));
    setBaud(Number(u.config.host?.baud || 115200));
    setFlow(Boolean(u.config.host?.flow_control));
  }, [u.config.host?.serial_port, u.config.host?.baud, u.config.host?.flow_control]);

  useEffect(() => {
    const nextSSID = String(u.deviceConfig['wifi.ssid'] || '');
    setSSID(nextSSID);
    setPwMode((prev) => (!nextSSID ? (prev === 'open' ? 'open' : 'replace') : 'keep'));
    setDhcp(u.deviceConfig['ip.dhcp'] !== false);
    setIpAddr(String(u.deviceConfig['ip.address'] || ''));
    setIpGw(String(u.deviceConfig['ip.gateway'] || ''));
    setIpMask(String(u.deviceConfig['ip.netmask'] || ''));
    setIpDns(String(u.deviceConfig['ip.dns'] || ''));
    setHostname(String(u.deviceConfig['wifi.hostname'] || ''));
    setCellEnabled(Boolean(u.deviceConfig['cellular.enabled']));
    setUplinkPref(String(u.deviceConfig['uplink.preference'] || 'wifi_first'));
    setCellTransport(String(u.deviceConfig['cellular.transport'] || 'auto'));
    setCellApn(String(u.deviceConfig['cellular.apn'] || ''));
  }, [u.deviceConfig]);

  useEffect(() => {
    const h = object(u.config.host);
    setPoolEnabled(h.pool_enabled !== false);
    setMaxConc(Number(h.max_concurrent ?? 8));
    setQueueTimeout(Number(h.queue_timeout_seconds ?? 15));
    setConnTimeout(Number(h.connect_timeout_seconds ?? 30));
    setHdrTimeout(Number(h.header_timeout_seconds ?? 120));
    setIdleTimeout(Number(h.idle_timeout_seconds ?? 120));
    setApiListen(String(h.api_listen || 'localhost:8765'));
    setAdminListen(String(h.admin_listen || 'localhost:8766'));
  }, [u.config.host]);

  const refreshPorts = async (silent = false) => {
    try {
      const res = await request('/ports');
      if (Array.isArray(res)) {
        const sorted = sortPortsRecommended(res as Obj[]);
        setPorts(sorted);
        const rec = sorted.find((p) => p.recommended) || sorted[0];
        if (rec?.name) {
          setPort((prev) => prev || String(rec.name));
          setFlashPort((prev) => prev || String(rec.name));
        }
      }
      if (!silent) notify('ok', '串口列表已更新');
    } catch (caught) {
      if (!silent) notify('bad', String(caught instanceof Error ? caught.message : caught));
    }
  };

  useEffect(() => {
    let alive = true;
    void request('/ports')
      .then((res) => {
        if (!alive || !Array.isArray(res)) return;
        const sorted = sortPortsRecommended(res as Obj[]);
        setPorts(sorted);
        const rec = sorted.find((p) => p.recommended) || sorted[0];
        if (rec?.name) {
          setPort((prev) => prev || String(rec.name));
          setFlashPort((prev) => prev || String(rec.name));
        }
      })
      .catch(() => {});
    void request('/flash-blank/presets')
      .then((res) => {
        const list = Array.isArray((res as Obj)?.presets) ? ((res as Obj).presets as Obj[]) : [];
        if (alive) setPresets(list);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  const d = object(u.state.device);
  const net = object(d.network);
  const link = object(u.state.connection || u.state.link);
  const usb = u.kind === 'USB';
  const uart = u.kind === 'UART';
  const ready = u.isFresh && Boolean(u.config.device);
  const capDev = object(u.capabilities.device);
  const cellularCap = object(capDev.cellular);
  const hasCellular = Object.prototype.hasOwnProperty.call(capDev, 'cellular');
  const multiTarget = capDev.multi_target === true;

  const saveWiFi = async (e: React.FormEvent) => {
    e.preventDefault();
    const draft: Obj = { 'wifi.ssid': ssid };
    if (pwMode === 'open') draft['wifi.password'] = '';
    else if (pwMode === 'replace') draft['wifi.password'] = wifiPass;
    if (hostname !== String(u.deviceConfig['wifi.hostname'] || '')) draft['wifi.hostname'] = hostname;
    if (dhcp !== (u.deviceConfig['ip.dhcp'] !== false)) draft['ip.dhcp'] = dhcp;
    if (!dhcp) {
      draft['ip.address'] = ipAddr;
      draft['ip.gateway'] = ipGw;
      draft['ip.netmask'] = ipMask;
      draft['ip.dns'] = ipDns;
    }
    const fields = ['wifi.ssid', 'wifi.password', 'wifi.hostname', 'ip.dhcp', 'ip.address', 'ip.gateway', 'ip.netmask', 'ip.dns'].map((k) => getField(k, true));
    const { patch, errors } = buildPatch(fields, draft, u.deviceConfig);
    const pwErr = passwordEdit(pwMode, draft['wifi.password']).error;
    if (pwErr) errors['wifi.password'] = pwErr;
    if (!ssid.trim()) errors['wifi.ssid'] = '请填写 Wi-Fi SSID';
    const firstErr = Object.values(errors).find(Boolean);
    if (firstErr) {
      notify('bad', String(firstErr));
      return;
    }
    if (Object.keys(patch).length === 0) {
      notify('bad', '尚未修改 Wi-Fi 设置。');
      return;
    }
    if (await u.saveDevice(patch)) {
      setPwMode('keep');
      setWifiPass('');
      notify('ok', '网络配置已临时应用，请在顶部倒计时栏验证后确认保存。');
    }
  };

  const loadLogs = async () => {
    const prev = logs._session === d.session && Array.isArray(logs.device) ? (logs.device as Obj[]) : [];
    const after = Math.max(0, ...prev.map((x) => Number(x.id) || 0));
    const v = object(await request('/logs?after=' + after));
    const devLogs = Array.isArray(v.device) ? (v.device as Obj[]) : [];
    const merged = new Map([...prev, ...devLogs].map((x) => [x.id, x]));
    setLogs({ ...v, device: [...merged.values()].slice(-128), _session: d.session });
  };

  useEffect(() => {
    if (tab !== 'firmware') return;
    void request('/logs?after=0')
      .then((res) => {
        const v = object(res);
        setLogs({ ...v, device: Array.isArray(v.device) ? (v.device as Obj[]).slice(-128) : [], _session: d.session });
      })
      .catch(() => {});
  }, [tab, d.session]);

  const activePortName = u.state.connected ? String(link.port || '').trim().toUpperCase() : '';
  const connectToPort = (targetPort: string, overrideBaud?: number, overrideFlow?: boolean) => {
    const clean = targetPort.trim();
    if (!clean) return;
    if (u.active > 0 && !window.confirm(`当前有 ${u.active} 个活动请求，切换或重连串口将中断它们。确定继续？`)) return;
    setPort(clean);
    u.action(
      '/connect',
      {
        port: clean,
        baud: overrideBaud ?? 115200,
        flow_control: overrideFlow ?? false,
      },
      `已切换至 ${clean} 并完成通信连接。`,
    );
  };
  const universalPreset = presets.find((p) => String(p.id) === 'universal') || presets[0];

  const downloadJSON = (data: unknown, name: string) => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>ESP32-S3 硬件与网关设置</h1>
          <p>管理串口连接、Security-2 配对、Wi-Fi / 4G 上行网络、HTTP/2 连接池及固件 OTA 升级。</p>
        </div>
        <div className="u2-page-actions">
          <Segmented
            ariaLabel="硬件与网关分类"
            value={tab}
            onChange={setTab}
            options={[
              { id: 'link', label: '设备连接与网络' },
              { id: 'runtime', label: '连接池与并发' },
              { id: 'firmware', label: '固件升级与诊断' },
            ]}
          />
        </div>
      </header>

      {tab === 'link' && (
        <>
          <section className="u2-grid-2">
            {/* Serial Connect */}
            <div className="u2-panel">
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">
                    开发板串口连接
                    <Badge tone={u.state.connected ? 'ok' : 'warn'} dot>
                      {u.state.connected ? '已连接' : '未连接'}
                    </Badge>
                  </h2>
                  <p className="u2-panel-sub">
                    {usb ? '原生 USB Serial/JTAG（高速无须调整波特率）' : uart ? '外接 UART 串口' : '点击下方检测到的任意端口即可一键连接或切换'} · 当前 {link.port || '—'}
                  </p>
                </div>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={u.blocked}
                  onClick={() => void u.run(() => refreshPorts(true), '端口扫描完成。')}
                >
                  <V2Icon name="refresh" size={14} />
                  扫描端口
                </button>
              </div>

              {!u.state.connected && (
                <div className="u2-alert ok" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                  <span>新拆封或未烧录过固件的 ESP32-S3 开发板，无需安装驱动或命令行：</span>
                  <button type="button" className="u2-btn sm primary" onClick={() => setTab('firmware')}>
                    空板一键刷入内置固件 →
                  </button>
                </div>
              )}

              <div className="u2-field">
                <label>已检测到的串口设备（共 {ports.length} 个 · 支持一键切换）</label>
                {ports.length === 0 ? (
                  <div className="u2-chart-empty" style={{ height: 84 }}>
                    <span>暂未检测到串口设备，请确认 USB 数据线已插稳后点击右上角「扫描端口」。</span>
                  </div>
                ) : (
                  <div className="u2-port-list" role="list">
                    {ports.map((p) => {
                      const pName = String(p.name || '');
                      const isCurrent = Boolean(activePortName) && pName.toUpperCase() === activePortName;
                      return (
                        <div key={pName} className={`u2-port-card ${isCurrent ? 'active' : ''}`} role="listitem">
                          <div className="u2-port-card-info">
                            <div className="u2-port-card-title">
                              <strong className="mono">{pName}</strong>
                              <Badge tone="accent">{portKindLabel(p)}</Badge>
                              {p.recommended && <Badge tone="ok">推荐</Badge>}
                              {isCurrent && (
                                <Badge tone="ok" dot>
                                  当前已连接
                                </Badge>
                              )}
                            </div>
                            <span className="u2-hint" style={{ fontSize: 12 }}>
                              {String(p.friendly_name || p.description || pName)}
                            </span>
                          </div>
                          <button
                            type="button"
                            className={`u2-btn sm ${isCurrent && u.state.paired ? '' : 'primary'}`}
                            disabled={u.blocked}
                            onClick={() => connectToPort(pName)}
                          >
                            {isCurrent ? (u.state.paired ? '重新握手' : '连接并配对') : u.state.connected ? '切换至此端口' : '连接此端口'}
                          </button>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>

              <details className="u2-advanced">
                <summary>高级：手动输入端口路径 / 自定义 UART 波特率与流控</summary>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                  <div className="u2-field">
                    <label>手动指定端口路径</label>
                    <input
                      className="u2-input mono"
                      placeholder="例如 COM5 或 /dev/ttyACM0"
                      value={port}
                      onChange={(e) => setPort(e.target.value)}
                    />
                  </div>
                  <ToggleSwitch
                    label="启用外接 UART 波特率与 RTS/CTS 硬件流控参数"
                    checked={uart || manualUART}
                    onChange={setManualUART}
                  />
                  {(uart || manualUART) && (
                    <div className="u2-form-grid">
                      <div className="u2-field">
                        <label>初始波特率</label>
                        <input
                          className="u2-input mono"
                          type="number"
                          value={baud}
                          onChange={(e) => setBaud(Number(e.target.value))}
                        />
                      </div>
                      <div className="u2-field" style={{ justifyContent: 'flex-end' }}>
                        <ToggleSwitch label="启用 RTS/CTS 硬件流控" checked={flow} onChange={setFlow} />
                      </div>
                    </div>
                  )}
                  <div>
                    <button
                      type="button"
                      className="u2-btn primary sm"
                      disabled={u.blocked || !port.trim()}
                      onClick={() =>
                        connectToPort(
                          port,
                          manualUART || uart ? baud : 115200,
                          manualUART || uart ? flow : false,
                        )
                      }
                    >
                      使用手动参数连接
                    </button>
                  </div>
                </div>
              </details>

              {u.state.connected && (
                <div style={{ display: 'flex', gap: 8 }}>
                  <button
                    type="button"
                    className="u2-btn danger sm"
                    disabled={u.blocked}
                    onClick={() => u.action('/disconnect', undefined, '已断开串口连接。')}
                  >
                    断开当前串口连接
                  </button>
                </div>
              )}
            </div>

            {/* Auto Security-2 Encryption Channel */}
            <div className="u2-panel">
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">
                    自动加密通道绑定
                    <Badge tone={u.state.paired ? 'ok' : 'neutral'} dot>
                      {u.state.paired ? '已自动完成绑定' : '连接后自动完成'}
                    </Badge>
                  </h2>
                  <p className="u2-panel-sub">
                    首次连接开发板时自动协商生成硬件加密配对凭据并保存，无需生成或手动输入配对码。
                  </p>
                </div>
              </div>

              <div className={`u2-alert ${u.state.paired ? 'ok' : 'warn'}`}>
                <span>
                  {u.state.paired
                    ? '当前电脑与 ESP32-S3 小板之间的串口隧道已建立端到端 AES-GCM 加密认证。'
                    : '插上小板并点击左侧「连接开发板」后，后台将全自动完成加密协商。'}
                </span>
              </div>

              <details className="u2-advanced">
                <summary>高级选项：手动输入企业预置配对凭据（锁定固件场景）</summary>
                <form
                  style={{ display: 'flex', flexDirection: 'column', gap: 12 }}
                  onSubmit={(e) => {
                    e.preventDefault();
                    void u.run(async () => {
                      await request('/pair', 'POST', { username, password });
                      setPassword('');
                      await u.reload();
                      notify('ok', '设备配对认证成功');
                    }, '设备已安全配对。');
                  }}
                >
                  <div className="u2-form-grid">
                    <div className="u2-field">
                      <label>配对用户名</label>
                      <input className="u2-input mono" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} />
                    </div>
                    <div className="u2-field">
                      <label>配对密码</label>
                      <input
                        className="u2-input mono"
                        type="password"
                        autoComplete="new-password"
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                      />
                    </div>
                  </div>
                  <div>
                    <button
                      type="submit"
                      className="u2-btn primary sm"
                      disabled={u.blocked || !u.state.connected || !username || !password}
                    >
                      <V2Icon name="shield" size={14} />
                      使用预置凭据配对
                    </button>
                  </div>
                </form>
              </details>
            </div>
          </section>

          {/* Wi-Fi Configuration & Live Network Status */}
          <section className="u2-panel">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">
                  ESP32-S3 Wi-Fi 上行网络
                  <Badge tone={u.isFresh && net.connected && wifiConnected(net) ? 'ok' : u.isFresh && wifiConnected(net) ? 'warn' : 'neutral'} dot>
                    {u.isFresh && net.connected && wifiConnected(net)
                      ? `${net.ssid || '已连接'} · ${fmt(net.rssi_dbm)} dBm`
                      : u.isFresh && wifiConnected(net)
                        ? `${net.ssid || 'Wi-Fi'} · 待获取 IP`
                        : '未连接'}
                  </Badge>
                </h2>
                <p className="u2-panel-sub">提交后将在顶部触发事务确认条；若新网络不可达，开发板将在倒计时结束时自动回滚。</p>
              </div>
              <button
                type="button"
                className="u2-btn sm"
                disabled={u.blocked || !ready || u.pending || u.active > 0}
                onClick={() =>
                  void u.run(async () => {
                    const res = object(await request('/diagnostics', 'POST', { action: 'wifi_scan' }));
                    const rawList = Array.isArray(res.networks) ? (res.networks as Obj[]) : [];
                    const dedup = new Map<string, Obj>();
                    for (const item of rawList) {
                      const s = String(item.ssid || '').trim();
                      if (!s) continue;
                      const prev = dedup.get(s);
                      if (!prev || Number(item.rssi_dbm ?? -999) > Number(prev.rssi_dbm ?? -999)) {
                        dedup.set(s, item);
                      }
                    }
                    setScanList(Array.from(dedup.values()).sort((a, b) => Number(b.rssi_dbm ?? -999) - Number(a.rssi_dbm ?? -999)));
                    setScanned(true);
                  }, 'Wi-Fi 扫描已完成，点击信号即可自动填入。')
                }
              >
                <V2Icon name="wifi" size={14} />
                扫描周边 Wi-Fi
              </button>
            </div>

            <div className="u2-kv-grid">
              <div className="u2-kv">
                <span>活动上行链路</span>
                <strong>{u.isFresh ? activeUplinkLabel(net) : '—'}</strong>
              </div>
              <div className="u2-kv">
                <span>设备 IP / 网关</span>
                <strong className="mono">{u.isFresh ? `${net.address || '—'} / ${net.gateway || '—'}` : '—'}</strong>
              </div>
              <div className="u2-kv">
                <span>DNS 服务器</span>
                <strong className="mono">{u.isFresh ? String(net.dns || '—') : '—'}</strong>
              </div>
              <div className="u2-kv">
                <span>信号质量 / 重连次数</span>
                <strong className="mono">
                  {u.isFresh && wifiConnected(net) ? `${signalQuality(net.rssi_dbm)} · ${fmt(net.reconnects)} 次` : '—'}
                </strong>
              </div>
            </div>

            {scanned && (
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                {scanList.map((n, i) => (
                  <button
                    type="button"
                    key={i}
                    className="u2-btn sm"
                    disabled={!n.ssid}
                    onClick={() => {
                      const picked = String(n.ssid || '');
                      setSSID(picked);
                      if (!savedSSID || picked !== savedSSID) {
                        setPwMode(n.auth === 'open' || n.authmode === 0 ? 'open' : 'replace');
                      }
                    }}
                  >
                    {String(n.ssid || '隐藏网络')} ({fmt(n.rssi_dbm)} dBm)
                  </button>
                ))}
              </div>
            )}

            <form onSubmit={(e) => void saveWiFi(e)} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <div className="u2-form-grid">
                <div className="u2-field">
                  <label>Wi-Fi 名称 (SSID)</label>
                  <input className="u2-input" disabled={u.blocked || !ready || u.pending} value={ssid} onChange={(e) => setSSID(e.target.value)} />
                </div>
                <div className="u2-field">
                  <label>密码策略</label>
                  <select
                    className="u2-select"
                    disabled={u.blocked || !ready || u.pending}
                    value={pwMode}
                    onChange={(e) => setPwMode(e.target.value as 'keep' | 'replace' | 'open')}
                  >
                    {savedSSID && <option value="keep">保持设备已保存密码</option>}
                    <option value="replace">{savedSSID ? '更换新密码' : '输入 Wi-Fi 密码'}</option>
                    <option value="open">开放网络（无密码）</option>
                  </select>
                </div>
                {pwMode === 'replace' && (
                  <div className="u2-field">
                    <label>{savedSSID ? '新 Wi-Fi 密码' : 'Wi-Fi 密码'}</label>
                    <input
                      className="u2-input mono"
                      type="password"
                      autoComplete="new-password"
                      placeholder="至少 8 位 WPA/WPA2 密码"
                      value={wifiPass}
                      onChange={(e) => setWifiPass(e.target.value)}
                    />
                  </div>
                )}
                <div className="u2-field">
                  <label>主机名 (Hostname)</label>
                  <input className="u2-input mono" disabled={u.blocked || !ready || u.pending} value={hostname} onChange={(e) => setHostname(e.target.value)} />
                </div>
              </div>

              <div style={{ display: 'flex', gap: 14, alignItems: 'center', flexWrap: 'wrap' }}>
                <ToggleSwitch label="自动获取 IP (DHCP)" checked={dhcp} disabled={u.blocked || !ready || u.pending} onChange={setDhcp} />
              </div>

              {!dhcp && (
                <div className="u2-form-grid">
                  <div className="u2-field">
                    <label>静态 IP 地址</label>
                    <input className="u2-input mono" value={ipAddr} onChange={(e) => setIpAddr(e.target.value)} />
                  </div>
                  <div className="u2-field">
                    <label>默认网关</label>
                    <input className="u2-input mono" value={ipGw} onChange={(e) => setIpGw(e.target.value)} />
                  </div>
                  <div className="u2-field">
                    <label>子网掩码</label>
                    <input className="u2-input mono" value={ipMask} onChange={(e) => setIpMask(e.target.value)} />
                  </div>
                  <div className="u2-field">
                    <label>DNS 服务器</label>
                    <input className="u2-input mono" value={ipDns} onChange={(e) => setIpDns(e.target.value)} />
                  </div>
                </div>
              )}

              <div>
                <button type="submit" className="u2-btn primary" disabled={u.blocked || !ready || u.pending}>
                  应用 Wi-Fi 设置
                </button>
              </div>
            </form>
          </section>

          {hasCellular && cellularCap.supported === true && (
            <section className="u2-panel">
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">4G 蜂窝上行备份</h2>
                  <p className="u2-panel-sub">固件已启用蜂窝模组驱动（{String(cellularCap.module || '标准模组')}）。</p>
                </div>
              </div>
              <div className="u2-form-grid">
                <div className="u2-field" style={{ justifyContent: 'flex-end' }}>
                  <ToggleSwitch label="启用 4G 蜂窝接入" checked={cellEnabled} disabled={u.blocked || !ready || u.pending} onChange={setCellEnabled} />
                </div>
                <div className="u2-field">
                  <label>上行优先级</label>
                  <select className="u2-select" value={uplinkPref} onChange={(e) => setUplinkPref(e.target.value)}>
                    <option value="wifi_first">Wi-Fi 优先，4G 备份</option>
                    <option value="cellular_first">4G 优先，Wi-Fi 备份</option>
                  </select>
                </div>
                <div className="u2-field">
                  <label>传输模式</label>
                  <select className="u2-select" value={cellTransport} onChange={(e) => setCellTransport(e.target.value)}>
                    <option value="auto">自动选择</option>
                    <option value="uart_ppp">UART PPP</option>
                    <option value="usb_rndis">USB RNDIS</option>
                  </select>
                </div>
                {projectedCellularTransport(cellTransport, cellularCap, u.kind) === 'uart_ppp' && (
                  <div className="u2-field">
                    <label>APN</label>
                    <input className="u2-input mono" value={cellApn} onChange={(e) => setCellApn(e.target.value)} />
                  </div>
                )}
              </div>
              <div>
                <button
                  type="button"
                  className="u2-btn primary"
                  disabled={u.blocked || !ready || u.pending}
                  onClick={() =>
                    void u.saveDevice({
                      'cellular.enabled': cellEnabled,
                      'uplink.preference': uplinkPref,
                      'cellular.transport': cellTransport,
                      'cellular.apn': cellApn,
                    })
                  }
                >
                  应用 4G 设置
                </button>
              </div>
            </section>
          )}
        </>
      )}

      {tab === 'runtime' && (
        <>
          <section className="u2-panel">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">
                  HTTP/2 连接池与并发队列
                  <Badge tone={multiTarget ? 'ok' : 'neutral'}>
                    {multiTarget ? '固件已支持 32 目标白名单' : '单目标兼容模式'}
                  </Badge>
                </h2>
                <p className="u2-panel-sub">开启连接池与 Keep-Alive 复用可大幅减少 ESP32 隧道的 TLS 握手耗时。</p>
              </div>
            </div>
            <div className="u2-form-grid">
              <div className="u2-field" style={{ justifyContent: 'flex-end' }}>
                <ToggleSwitch label="启用 HTTP/2 + Keep-Alive 连接池" checked={poolEnabled} onChange={setPoolEnabled} />
              </div>
              <div className="u2-field">
                <label>最大并发请求数 (1..32)</label>
                <input className="u2-input mono" type="number" min={1} max={32} value={maxConc} onChange={(e) => setMaxConc(Number(e.target.value))} />
              </div>
              <div className="u2-field">
                <label>队列排队等待超时 (秒)</label>
                <input className="u2-input mono" type="number" min={0} max={120} value={queueTimeout} onChange={(e) => setQueueTimeout(Number(e.target.value))} />
              </div>
              <div className="u2-field">
                <label>连接超时 (秒)</label>
                <input className="u2-input mono" type="number" min={1} max={120} value={connTimeout} onChange={(e) => setConnTimeout(Number(e.target.value))} />
              </div>
              <div className="u2-field">
                <label>首包头超时 (秒)</label>
                <input className="u2-input mono" type="number" min={5} max={600} value={hdrTimeout} onChange={(e) => setHdrTimeout(Number(e.target.value))} />
              </div>
              <div className="u2-field">
                <label>空闲超时 (秒)</label>
                <input className="u2-input mono" type="number" min={5} max={600} value={idleTimeout} onChange={(e) => setIdleTimeout(Number(e.target.value))} />
              </div>
            </div>
            <div>
              <button
                type="button"
                className="u2-btn primary"
                disabled={u.blocked}
                onClick={() =>
                  void u.saveHost({
                    pool_enabled: poolEnabled,
                    max_concurrent: maxConc,
                    queue_timeout_seconds: queueTimeout,
                    connect_timeout_seconds: connTimeout,
                    header_timeout_seconds: hdrTimeout,
                    idle_timeout_seconds: idleTimeout,
                  })
                }
              >
                保存连接池与超时设置
              </button>
            </div>
          </section>

          <section className="u2-panel">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">本机回环监听地址</h2>
                <p className="u2-panel-sub">仅允许绑定 localhost / 127.0.0.1 / [::1]，修改后需重启后台服务生效。</p>
              </div>
            </div>
            <div className="u2-form-grid">
              <div className="u2-field">
                <label>大模型 API 代理监听地址</label>
                <input className="u2-input mono" value={apiListen} onChange={(e) => setApiListen(e.target.value)} />
              </div>
              <div className="u2-field">
                <label>Web 管理后台监听地址</label>
                <input className="u2-input mono" value={adminListen} onChange={(e) => setAdminListen(e.target.value)} />
              </div>
            </div>
            {u.config.restart_required && (
              <div className="u2-alert warn">
                <span>
                  新监听地址已写入配置，等待重启后台。当前生效：API {u.config.effective_listeners?.api_listen} · 管理{' '}
                  {u.config.effective_listeners?.admin_listen}
                </span>
              </div>
            )}
            <div>
              <button
                type="button"
                className="u2-btn"
                disabled={u.blocked}
                onClick={() => void u.saveHost({ api_listen: apiListen.trim(), admin_listen: adminListen.trim() })}
              >
                保存监听地址
              </button>
            </div>
          </section>
        </>
      )}

      {tab === 'firmware' && (
        <>
          <section className="u2-panel" aria-label="全新空板一键刷机向导">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">全新空板一键刷机向导（免装 esptool / Python）</h2>
                <p className="u2-panel-sub">
                  程序已内置通用双模 ESP32-S3 固件，插入任意 USB 口或 CH340/CP210x 串口均可直接写入并自动完成加密配对。
                </p>
              </div>
              <Badge tone={universalPreset?.available !== false ? 'ok' : 'warn'}>
                {universalPreset?.version ? `内置通用固件 v${String(universalPreset.version)}` : 'USB + UART 双模合一'}
              </Badge>
            </div>
            <div className="u2-form-grid">
              <div className="u2-field">
                <label>选择开发板串口（自动识别芯片与下载时序）</label>
                <div style={{ display: 'flex', gap: 8 }}>
                  <select
                    className="u2-select mono"
                    style={{ flex: 1 }}
                    value={flashPort}
                    disabled={flashing}
                    onChange={(e) => setFlashPort(e.target.value)}
                  >
                    <option value="">请选择 COM 端口...</option>
                    {ports.map((p) => (
                      <option key={String(p.name)} value={String(p.name)}>
                        {String(p.name)} · {portKindLabel(p)}
                        {p.recommended ? ' [推荐]' : ''} · {String(p.friendly_name || p.description || '')}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    className="u2-btn sm"
                    disabled={flashing}
                    onClick={() => void refreshPorts()}
                  >
                    <V2Icon name="refresh" size={14} />
                    刷新端口
                  </button>
                </div>
              </div>
              <div className="u2-field">
                <label>内置目标固件状态</label>
                <div className={`u2-alert ${universalPreset?.available !== false ? 'ok' : 'warn'}`} style={{ margin: 0 }}>
                  <span>
                    {universalPreset?.available === false
                      ? `内置固件不可用：${String(universalPreset.missing_reason || '请重新构建程序')}`
                      : `内置通用双模固件已就绪${universalPreset?.total_bytes ? ` (${bytes(universalPreset.total_bytes)})` : ''} · 同时支持原生 USB 与 UART 自动识别`}
                  </span>
                </div>
              </div>
            </div>
            {flashProgress && (
              <div style={{ display: 'grid', gap: 6 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12 }}>
                  <span>{flashProgress.detail}</span>
                  <span className="mono">{flashProgress.percent}%</span>
                </div>
                <div className="u2-progress" role="progressbar" aria-valuenow={flashProgress.percent} aria-valuemin={0} aria-valuemax={100}>
                  <div className="u2-progress-fill" style={{ width: `${Math.min(100, Math.max(0, flashProgress.percent))}%` }} />
                </div>
              </div>
            )}
            <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
              <button
                type="button"
                className="u2-btn primary"
                disabled={flashing || !flashPort || universalPreset?.available === false}
                onClick={async () => {
                  setFlashing(true);
                  setFlashProgress({ percent: 0, stage: 'starting', detail: '正在准备串口并切换至下载模式...' });
                  try {
                    const res = await streamRequest('/flash-blank', {
                      port: flashPort,
                      preset: String(universalPreset?.id || 'universal'),
                      auto_connect: true,
                    });
                    const reader = res.body?.getReader();
                    const decoder = new TextDecoder();
                    let buf = '';
                    let doneEvent: Obj | null = null;
                    while (reader) {
                      const { value, done } = await reader.read();
                      if (done) break;
                      buf += decoder.decode(value, { stream: true });
                      const lines = buf.split('\n');
                      buf = lines.pop() || '';
                      for (const line of lines) {
                        if (!line.trim()) continue;
                        const ev = JSON.parse(line) as Obj;
                        if (ev.stage === 'error') {
                          throw new Error(String(ev.error || ev.detail || '烧录失败'));
                        }
                        setFlashProgress({
                          percent: Number(ev.percent ?? 0),
                          stage: String(ev.stage || ''),
                          detail: String(ev.detail || ev.file || '正在烧录...'),
                        });
                        if (ev.stage === 'done') doneEvent = ev;
                      }
                    }
                    notify('ok', doneEvent?.connected ? '空板刷机完成并已自动连接开发板！' : '空板固件烧录完成，请稍候或点击连接。');
                    await u.reload();
                  } catch (caught) {
                    notify('bad', caught instanceof Error ? caught.message : String(caught));
                  } finally {
                    setFlashing(false);
                  }
                }}
              >
                <V2Icon name="bolt" size={15} />
                {flashing ? '正在烧录中，请勿拔线...' : '开始一键刷写内置固件'}
              </button>
              <span className="u2-hint">支持任意 USB 口或 UART 口接入，刷入后无需重启电脑即可立即使用。</span>
            </div>
          </section>

          <section className="u2-grid-2">
            <div className="u2-panel">
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">ESP32-S3 硬件规格与 OTA 升级</h2>
                  <p className="u2-panel-sub">
                    当前固件：{String(capDev.firmware || '—')} · 运行分区：{String(d.ota?.running_partition || '—')} · 镜像状态：
                    {imageState(d.ota?.image_state)}
                  </p>
                </div>
              </div>
              <div className="u2-kv-grid">
                <div className="u2-kv">
                  <span>Flash / PSRAM 总容量</span>
                  <strong className="mono">
                    {bytes(capDev.flash_bytes)} / {bytes(capDev.psram_bytes)}
                  </strong>
                </div>
                <div className="u2-kv">
                  <span>开机运行时长 / 重启原因</span>
                  <strong className="mono">
                    {u.isFresh ? `${fmt(Number(d.uptime_ms || 0) / 3600000, 1)}h · ${resetReason(d.reset_reason)}` : '—'}
                  </strong>
                </div>
              </div>
              <div style={{ display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="u2-btn primary"
                  disabled={u.blocked || !ready || u.pending || u.active > 0 || universalPreset?.available === false}
                  onClick={() => {
                    const verText = universalPreset?.version ? ` v${String(universalPreset.version)}` : '';
                    if (!window.confirm(`确认通过串口向已连接的 ESP32-S3 推送内置通用固件${verText}并自动重启升级吗？`)) return;
                    void u.run(async () => {
                      await request('/firmware/builtin', 'POST');
                      await u.reload();
                    }, '内置固件 OTA 升级已推送，开发板正在重启验证。');
                  }}
                >
                  <V2Icon name="bolt" size={14} />
                  一键升级至内置固件{universalPreset?.version ? ` (v${String(universalPreset.version)})` : ''}
                </button>
              </div>
              <details className="u2-advanced">
                <summary>高级：手动上传本地自定义 .bin 固件文件</summary>
                <div style={{ display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap' }}>
                  <input
                    type="file"
                    accept=".bin,application/octet-stream"
                    aria-label="选择固件 .bin 文件"
                    onChange={(e) => setFwFile(e.target.files?.[0])}
                  />
                  <button
                    type="button"
                    className="u2-btn sm primary"
                    disabled={u.blocked || !ready || u.pending || u.active > 0 || !fwFile}
                    onClick={() => {
                      if (!fwFile) return;
                      if (!window.confirm(`确认将 ${fwFile.name} (${bytes(fwFile.size)}) 刷入 ESP32-S3 并重启吗？`)) return;
                      void u.run(async () => {
                        await request('/firmware', 'POST', fwFile);
                        setFwFile(undefined);
                        await u.reload();
                      }, '固件上传完成，等待开发板重启并确认新镜像。');
                    }}
                  >
                    <V2Icon name="upload" size={14} />
                    上传并升级固件
                  </button>
                </div>
              </details>
              {(u.state.host?.firmware_upload || d.ota?.active) && (
                <div className="u2-bar-track">
                  <div
                    className="u2-bar-fill"
                    style={{ width: d.ota?.size ? `${Math.round((d.ota.offset / d.ota.size) * 100)}%` : '50%' }}
                  />
                </div>
              )}
            </div>

            <div className="u2-panel">
              <div className="u2-panel-head">
                <div>
                  <h2 className="u2-panel-title">快速诊断与危险维护区</h2>
                  <p className="u2-panel-sub">导出脱敏硬件快照、查看任务栈状态或执行设备重启。</p>
                </div>
              </div>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={u.blocked || !ready}
                  onClick={() =>
                    void u.run(async () => setDiagnostic(object(await request('/diagnostics', 'POST', { action: 'network' }))), '网络诊断完成。')
                  }
                >
                  网络连通检测
                </button>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={u.blocked}
                  onClick={() =>
                    void u.run(async () => downloadJSON(await request('/diagnostics', 'POST', { action: 'export' }), 'uart2llm-diagnostic.json'), '诊断包已下载。')
                  }
                >
                  <V2Icon name="download" size={13} />
                  导出诊断 JSON
                </button>
                <button
                  type="button"
                  className="u2-btn sm"
                  disabled={u.blocked || !ready}
                  onClick={() => void u.run(async () => setTasks(await request('/tasks')), 'FreeRTOS 任务状态已读取。')}
                >
                  读取任务栈
                </button>
                <button
                  type="button"
                  className="u2-btn danger sm"
                  disabled={u.blocked || !ready}
                  onClick={() => window.confirm('确认重启 ESP32-S3 吗？') && u.action('/device/action', { action: 'reboot' }, '已请求重启开发板。')}
                >
                  重启 ESP32
                </button>
                <button
                  type="button"
                  className="u2-btn danger sm"
                  disabled={u.blocked}
                  onClick={() =>
                    window.confirm('确认停止本机代理后台吗？') &&
                    void u.run(async () => {
                      await request('/shutdown', 'POST');
                      u.onStop();
                    }, '代理后台正在关闭。')
                  }
                >
                  停止代理后台
                </button>
              </div>
              {diagnostic && <pre className="u2-code-block">{JSON.stringify(diagnostic, null, 2)}</pre>}
              {tasks !== null && <pre className="u2-code-block">{JSON.stringify(tasks, null, 2)}</pre>}
            </div>
          </section>

          <section className="u2-panel">
            <div className="u2-panel-head">
              <div>
                <h2 className="u2-panel-title">主机与设备实时运行日志</h2>
                <p className="u2-panel-sub">分页拉取最近 128 条主机与 ESP32 内部日志，不包含用户对话或密钥。</p>
              </div>
              <button type="button" className="u2-btn sm" disabled={u.blocked} onClick={() => void u.run(loadLogs, '运行日志已刷新。')}>
                读取最新日志
              </button>
            </div>
            <div className="u2-table-wrap">
              <table className="u2-table">
                <thead>
                  <tr>
                    <th>来源 / 时间</th>
                    <th>级别 / 事件</th>
                    <th>消息详情</th>
                  </tr>
                </thead>
                <tbody>
                  {(() => {
                    const combined = [
                      ...(Array.isArray(logs.host) ? logs.host.map((x: Obj) => ({ ...x, _src: '主机' }) as Obj) : []),
                      ...(Array.isArray(logs.device) ? logs.device.map((x: Obj) => ({ ...x, _src: 'ESP32' }) as Obj) : []),
                    ]
                      .slice(-60)
                      .reverse();
                    if (combined.length === 0) {
                      return (
                        <tr>
                          <td colSpan={3} style={{ textAlign: 'center', color: 'var(--text-muted)', padding: 18 }}>
                            暂无运行日志，连接开发板后将自动捕获并展示最近日志。
                          </td>
                        </tr>
                      );
                    }
                    return combined.map((entry: Obj, idx) => (
                      <tr key={idx}>
                        <td className="mono">
                          <Badge tone={entry._src === 'ESP32' ? 'accent' : 'neutral'}>{String(entry._src)}</Badge>{' '}
                          {entry.time ? new Date(String(entry.time)).toLocaleTimeString('zh-CN') : entry.time_ms !== undefined ? `${fmt(Number(entry.time_ms) / 1000, 1)}s` : ''}
                        </td>
                        <td className="mono">{String(entry.level || entry.event || 'info')}</td>
                        <td>{String(entry.message || entry.detail || '—')}</td>
                      </tr>
                    ));
                  })()}
                </tbody>
              </table>
            </div>
          </section>
        </>
      )}
    </>
  );
}
