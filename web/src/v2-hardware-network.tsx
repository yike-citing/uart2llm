import React, { useEffect, useMemo, useState } from 'react';
import { request } from './api';
import { Field, Obj, activeUplinkLabel, buildPatch, deviceFields, explainError, fmt, number, object, passwordEdit, projectedCellularTransport, signalQuality, validateField, wifiConnected } from './model';
import { useUnsavedChanges } from './unsaved';
import { Badge, Banner, Card, EmptyState, Field as FormField, KV, Notify, SignalBars, Spinner, ToggleSwitch, UIContext, V2Icon, useConfirm } from './v2-primitives';
import type { HwTab } from './v2-hardware';

const field = (key: string): Field => deviceFields.find((f) => f.key === key)!;

/** Deduplicates a Wi-Fi scan by exact SSID keeping the strongest signal, strongest first. */
export function dedupeScan(list: Obj[]): Obj[] {
  const best = new Map<string, Obj>();
  for (const item of list) {
    const rawSsid = String(item.ssid ?? '');
    if (!rawSsid.trim()) continue;
    const prev = best.get(rawSsid);
    if (!prev || Number(item.rssi_dbm ?? -999) > Number(prev.rssi_dbm ?? -999)) best.set(rawSsid, item);
  }
  return [...best.values()].sort((a, b) => Number(b.rssi_dbm ?? -999) - Number(a.rssi_dbm ?? -999));
}

/** Only the keys whose value differs from the device baseline. */
export function changedKeys(draft: Obj, baseline: Obj): Obj {
  const out: Obj = {};
  for (const [k, v] of Object.entries(draft)) if (!Object.is(v, baseline[k])) out[k] = v;
  return out;
}

export function HardwareNetwork({ ui: u, notify, onGoTab }: { ui: UIContext; notify: Notify; onGoTab: (t: HwTab) => void }) {
  const confirm = useConfirm();
  const [profiles, setProfiles] = useState<Obj[]>([]);
  const [targetSSID, setTargetSSID] = useState('');
  const [legacyFW, setLegacyFW] = useState(false);
  const [probeInfo, setProbeInfo] = useState<Obj | null>(null);
  const [probing, setProbing] = useState(false);
  const [scanList, setScanList] = useState<Obj[] | null>(null);
  const [scanning, setScanning] = useState(false);

  // Add-network form
  const [ssid, setSSID] = useState('');
  const [pwMode, setPwMode] = useState<'keep' | 'replace' | 'open'>('replace');
  const [wifiPass, setWifiPass] = useState('');
  const [autoConnect, setAutoConnect] = useState(true);
  const [formError, setFormError] = useState('');

  // Advanced IPv4
  const dc = u.deviceConfig;
  const [hostname, setHostname] = useState(String(dc['wifi.hostname'] || ''));
  const [dhcp, setDhcp] = useState(dc['ip.dhcp'] !== false);
  const [ipAddr, setIpAddr] = useState(String(dc['ip.address'] || ''));
  const [ipGw, setIpGw] = useState(String(dc['ip.gateway'] || ''));
  const [ipMask, setIpMask] = useState(String(dc['ip.netmask'] || ''));
  const [ipDns, setIpDns] = useState(String(dc['ip.dns'] || ''));
  const [ipErrors, setIpErrors] = useState<Obj>({});

  // Cellular
  const [cellEnabled, setCellEnabled] = useState(Boolean(dc['cellular.enabled']));
  const [uplinkPref, setUplinkPref] = useState(String(dc['uplink.preference'] || 'wifi_first'));
  const [cellTransport, setCellTransport] = useState(String(dc['cellular.transport'] || 'auto'));
  const [cellApn, setCellApn] = useState(String(dc['cellular.apn'] || ''));
  const [cellApnErr, setCellApnErr] = useState('');

  useEffect(() => {
    setHostname(String(dc['wifi.hostname'] || ''));
    setDhcp(dc['ip.dhcp'] !== false);
    setIpAddr(String(dc['ip.address'] || ''));
    setIpGw(String(dc['ip.gateway'] || ''));
    setIpMask(String(dc['ip.netmask'] || ''));
    setIpDns(String(dc['ip.dns'] || ''));
    setCellEnabled(Boolean(dc['cellular.enabled']));
    setUplinkPref(String(dc['uplink.preference'] || 'wifi_first'));
    setCellTransport(String(dc['cellular.transport'] || 'auto'));
    setCellApn(String(dc['cellular.apn'] || ''));
  }, [dc]);

  const d = object(u.state.device);
  const net = object(d.network);
  const capDev = object(u.capabilities.device);
  const cellularCap = object(capDev.cellular);
  const ready = u.isFresh && Boolean(u.config.device);
  const locked = u.blocked || !ready;

  const applyProfiles = (raw: unknown) => {
    const res = object(raw);
    setProfiles(Array.isArray(res.profiles) ? (res.profiles as Obj[]) : []);
    setTargetSSID(String(res.target_ssid || ''));
    setLegacyFW(res.legacy_firmware === true);
    if (res.probe && typeof res.probe === 'object') setProbeInfo(object(res.probe));
  };

  useEffect(() => {
    if (!u.state.paired) {
      setProfiles([]);
      return;
    }
    let alive = true;
    void request('/wifi/profiles')
      .then((res) => {
        if (alive) applyProfiles(res);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [u.state.paired, d.session, d.revision, net.ssid]);

  const baiduMs = number(net.baidu_ms ?? probeInfo?.baidu_ms);
  const ustcMs = number(net.ustc_ms ?? probeInfo?.ustc_ms);
  const hasPing = baiduMs !== null || ustcMs !== null;
  const reachable = (baiduMs !== null && baiduMs >= 0) || (ustcMs !== null && ustcMs >= 0);
  const scanBySSID = useMemo(() => new Map((scanList || []).map((n) => [String(n.ssid || ''), n])), [scanList]);
  const savedSet = new Set(profiles.map((p) => String(p.ssid || '')));
  const savedProfile = profiles.find((p) => String(p.ssid || '') === ssid);
  const editingSaved = savedSet.has(ssid);
  const editingSavedWithPw = Boolean(savedProfile?.has_password);
  const onWifi = u.isFresh && wifiConnected(net);

  const rtt = (ms: number | null) =>
    ms === null ? <Badge>待检测</Badge> : ms >= 0 ? <Badge tone="ok">{Math.round(ms)} ms</Badge> : <Badge tone="bad">超时</Badge>;

  const runProbe = async () => {
    setProbing(true);
    try {
      await u.run(
        async () => {
          const res = object(await request('/wifi/probe', 'POST', {}));
          setProbeInfo(res);
          await u.reload();
          notify(res.ok ? 'ok' : 'bad', res.ok ? '外网连通性检测通过。' : '百度与 test.ustc.edu.cn 均不可达。');
        },
        '',
        '正在检测外网连通性',
      );
    } finally {
      setProbing(false);
    }
  };

  const scan = async () => {
    setScanning(true);
    await u.run(
      async () => {
        const res = object(await request('/diagnostics', 'POST', { action: 'wifi_scan' }));
        setScanList(dedupeScan(Array.isArray(res.networks) ? (res.networks as Obj[]) : []));
      },
      '',
      '正在扫描周边 Wi-Fi',
    );
    setScanning(false);
  };

  const pickNetwork = (n: Obj) => {
    const s = String(n.ssid || '');
    setSSID(s);
    setFormError('');
    const saved = profiles.find((p) => String(p.ssid || '') === s);
    if (saved) {
      setPwMode(saved.has_password ? 'keep' : 'open');
      setAutoConnect(saved.auto_connect !== false);
    } else {
      setPwMode(n.auth === 'open' || n.authmode === 0 ? 'open' : 'replace');
      setAutoConnect(true);
    }
  };

  const saveWiFi = async (e: React.FormEvent) => {
    e.preventDefault();
    const name = ssid;
    if (!name.trim()) {
      setFormError('请填写或选择 Wi-Fi 名称。');
      return;
    }
    if (new TextEncoder().encode(name).length > 32) {
      setFormError('Wi-Fi 名称不能超过 32 字节（约 10 个汉字）。');
      return;
    }
    if (pwMode === 'replace') {
      const err = passwordEdit('replace', wifiPass).error;
      const len = new TextEncoder().encode(wifiPass).length;
      if (err || len < 8 || len > 64) {
        setFormError(err ? String(err) : 'Wi-Fi 密码需为 8–64 字节。');
        return;
      }
    }
    setFormError('');
    const ok = await u.run(
      async () => {
        applyProfiles(
          await request('/wifi/profiles', 'POST', { ssid: name, password_mode: pwMode, password: pwMode === 'replace' ? wifiPass : '', auto_connect: autoConnect, connect_now: true }),
        );
        await u.reload();
      },
      `已保存「${name}」并开始连接。`,
      `正在连接 ${name}`,
    );
    if (ok) {
      setSSID('');
      setWifiPass('');
      setPwMode('replace');
      setAutoConnect(true);
    }
  };

  const toggleAuto = async (name: string, next: boolean) => {
    const prof = profiles.find((p) => String(p.ssid) === name);
    const keepMode = prof && prof.has_password === false ? 'open' : 'keep';
    setProfiles((prev) => prev.map((p) => (String(p.ssid) === name ? { ...p, auto_connect: next } : p)));
    const ok = await u.run(
      async () => applyProfiles(await request('/wifi/profiles', 'POST', { ssid: name, password_mode: keepMode, auto_connect: next, connect_now: false })),
      next ? `已开启「${name}」自动连接。` : `已关闭「${name}」自动连接。`,
      '正在更新 Wi-Fi 设置',
    );
    if (!ok) void request('/wifi/profiles').then(applyProfiles).catch(() => {});
  };

  const switchTo = (name: string) =>
    void u.run(
      async () => {
        applyProfiles(await request('/wifi/switch', 'POST', { ssid: name }));
        await u.reload();
      },
      `正在切换到「${name}」…`,
      `正在切换到 ${name}`,
    );

  const removeProfile = async (name: string) => {
    const ok = await confirm({ title: `删除已保存的网络「${name}」？`, message: '开发板将不再自动连接此网络；如当前正连接它，可能会断开外网。', confirmText: '删除', tone: 'danger' });
    if (!ok) return;
    await u.run(
      async () => {
        applyProfiles(await request('/wifi/profiles', 'DELETE', { ssid: name }));
        await u.reload();
      },
      `已删除「${name}」。`,
      '正在删除网络',
    );
  };

  const saveAdvancedIP = async () => {
    const draft: Obj = { 'wifi.hostname': hostname, 'ip.dhcp': dhcp };
    if (!dhcp) Object.assign(draft, { 'ip.address': ipAddr, 'ip.gateway': ipGw, 'ip.netmask': ipMask, 'ip.dns': ipDns });
    const fields = ['wifi.hostname', 'ip.dhcp', 'ip.address', 'ip.gateway', 'ip.netmask', 'ip.dns'].map(field);
    const { patch, errors } = buildPatch(fields, draft, dc);
    setIpErrors(errors);
    if (Object.values(errors).some(Boolean)) return;
    if (Object.keys(patch).length === 0) {
      notify('bad', '尚未修改高级网络参数。');
      return;
    }
    await u.saveDevice(patch);
  };

  const ipDraftNow: Obj = { 'wifi.hostname': hostname, 'ip.dhcp': dhcp, ...(!dhcp ? { 'ip.address': ipAddr, 'ip.gateway': ipGw, 'ip.netmask': ipMask, 'ip.dns': ipDns } : {}) };
  const ipDirty =
    Object.keys(
      changedKeys(ipDraftNow, {
        'wifi.hostname': String(dc['wifi.hostname'] || ''),
        'ip.dhcp': dc['ip.dhcp'] !== false,
        ...(!dhcp
          ? {
              'ip.address': String(dc['ip.address'] || ''),
              'ip.gateway': String(dc['ip.gateway'] || ''),
              'ip.netmask': String(dc['ip.netmask'] || ''),
              'ip.dns': String(dc['ip.dns'] || ''),
            }
          : {}),
      }),
    ).length > 0;

  const cellDraft: Obj = { 'cellular.enabled': cellEnabled, 'uplink.preference': uplinkPref, 'cellular.transport': cellTransport, 'cellular.apn': cellApn };
  const cellPatch = changedKeys(cellDraft, {
    'cellular.enabled': Boolean(dc['cellular.enabled']),
    'uplink.preference': String(dc['uplink.preference'] || 'wifi_first'),
    'cellular.transport': String(dc['cellular.transport'] || 'auto'),
    'cellular.apn': String(dc['cellular.apn'] || ''),
  });
  useUnsavedChanges(Boolean(wifiPass) || ipDirty || Object.keys(cellPatch).length > 0);
  const cellLocked = u.blocked || !ready || u.pending;
  const ipLocked = u.blocked || !ready || u.pending;

  const saveCellular = async () => {
    const apnField = deviceFields.find((f) => f.key === 'cellular.apn');
    const apnErr = apnField && 'cellular.apn' in cellPatch ? validateField(apnField, cellApn) : '';
    setCellApnErr(apnErr || '');
    if (apnErr) {
      notify('bad', explainError(apnErr));
      return;
    }
    await u.saveDevice(cellPatch);
  };

  return (
    <>
      <Card
        title="当前网络"
        icon="wifi"
        tone={u.isFresh && net.connected ? 'ok' : onWifi ? 'warn' : undefined}
        actions={
          <button type="button" className="u2-btn sm" disabled={locked || probing} onClick={() => void runProbe()}>
            {probing ? <Spinner /> : <V2Icon name="globe" size={14} />}
            {probing ? '检测中…' : '检测外网'}
          </button>
        }
      >
        {!u.state.paired ? (
          <EmptyState
            compact
            text="开发板连接并完成配对后，这里会显示网络状态。"
            action={
              <button type="button" className="u2-btn sm primary" onClick={() => onGoTab('link')}>
                前往「连接」页面
              </button>
            }
          />
        ) : (
          <>
            <div className="u2-net-hero">
              <span className="u2-net-hero-icon">
                <V2Icon name={net.active_uplink === 'cellular' ? 'pulse' : 'wifi'} size={22} />
              </span>
              <div className="stack-xs grow" style={{ minWidth: 0 }}>
                <div className="row wrap">
                  <strong className="u2-net-ssid">{u.isFresh ? (onWifi ? String(net.ssid || 'Wi-Fi') : activeUplinkLabel(net)) : '遥测待刷新'}</strong>
                  {onWifi && <SignalBars rssi={net.rssi_dbm} />}
                  <Badge tone={u.isFresh && net.connected ? 'ok' : onWifi ? 'warn' : 'bad'} dot>
                    {u.isFresh && net.connected
                      ? '外网可用'
                      : onWifi && net.wifi_ip_ready
                        ? hasPing
                          ? '外网不可达'
                          : '正在检测外网…'
                        : onWifi
                          ? '正在获取 IP…'
                          : '未联网'}
                  </Badge>
                </div>
                <span className="u2-hint">
                  {onWifi ? `${signalQuality(net.rssi_dbm)} · ${fmt(net.rssi_dbm)} dBm · 重连 ${fmt(net.reconnects ?? 0)} 次` : '在下方选择一个 Wi-Fi 或手机热点'}
                </span>
              </div>
            </div>
            <div className="u2-kv-grid">
              <KV label="设备 IP" value={u.isFresh ? String(net.address || '—') : '—'} mono />
              <KV label="网关" value={u.isFresh ? String(net.gateway || '—') : '—'} mono />
              <KV label="DNS" value={u.isFresh ? String(net.dns || '—') : '—'} mono />
            </div>
            <div className="u2-ping-strip">
              <span className="strong text-sm">外网连通性</span>
              <span className="row-sm text-sm">
                百度 {rtt(baiduMs)}
              </span>
              <span className="row-sm text-sm">
                中科大镜像 {rtt(ustcMs)}
              </span>
              <span className="ml-auto">
                <Badge tone={reachable ? 'ok' : hasPing ? 'bad' : 'warn'}>{reachable ? '综合判定：可用' : hasPing ? '综合判定：不可达' : net.wifi_ip_ready ? '检测中…' : '等待获取 IP'}</Badge>
              </span>
            </div>
          </>
        )}
      </Card>

      <Card title="已保存的网络" sub="开机时优先连接已开启「自动连接」的网络。" icon="history">
        {legacyFW && (
          <Banner
            tone="warn"
            actions={
              <button type="button" className="u2-btn sm primary" onClick={() => onGoTab('firmware')}>
                升级固件
              </button>
            }
          >
            当前固件不支持保存多个 Wi-Fi 与外网检测，请升级到内置固件。
          </Banner>
        )}
        {profiles.length === 0 ? (
          <EmptyState compact text={u.state.paired ? '还没有保存的网络，在下方「添加网络」中连接一个吧。' : '连接并配对开发板后即可读取已保存的 Wi-Fi 网络。'} />
        ) : (
          <div className="stack-sm">
            {profiles.map((p) => {
              const name = String(p.ssid || '');
              const current = onWifi && String(net.ssid || '') === name;
              const connecting = !current && targetSSID === name;
              const live = scanBySSID.get(name);
              const rowLocked = locked || legacyFW;
              return (
                <div key={name} className={`u2-row-item ${current ? 'active' : ''}`}>
                  <div className="u2-row-item-main">
                    <span className="u2-row-item-icon">
                      <V2Icon name="wifi" size={17} />
                    </span>
                    <div className="stack-xs" style={{ minWidth: 0 }}>
                      <span className="u2-row-item-title">
                        <span className="truncate">{name}</span>
                        {current && (
                          <Badge tone={net.connected ? 'ok' : 'warn'} dot>
                            {net.connected ? '当前' : '已关联 · 待确认外网'}
                          </Badge>
                        )}
                        {connecting && <Badge tone="warn">连接中…</Badge>}
                      </span>
                      <span className="u2-hint row-sm">
                        {p.has_password ? '已保存密码' : '开放网络'}
                        {live && (
                          <>
                            {' · '}
                            <SignalBars rssi={live.rssi_dbm} /> {fmt(live.rssi_dbm)} dBm
                          </>
                        )}
                      </span>
                    </div>
                  </div>
                  <div className="u2-row-item-actions">
                    <ToggleSwitch label="自动连接" checked={p.auto_connect !== false} disabled={rowLocked} onChange={(v) => void toggleAuto(name, v)} />
                    <button type="button" className={`u2-btn sm ${current ? '' : 'primary'}`} disabled={rowLocked} onClick={() => switchTo(name)}>
                      {current ? '重新连接' : '切换'}
                    </button>
                    <button type="button" className="u2-btn ghost sm icon-only u2-danger-icon" aria-label={`删除 ${name}`} disabled={rowLocked} onClick={() => void removeProfile(name)}>
                      <V2Icon name="trash" size={14} />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      <Card
        title="添加网络"
        sub="连接后立即生效并保存到开发板，下次开机自动连接。"
        icon="plus"
        actions={
          <button type="button" className="u2-btn sm" disabled={locked || u.active > 0 || scanning} title={u.active > 0 ? '请等待进行中的请求结束后再扫描' : ''} onClick={() => void scan()}>
            {scanning ? <Spinner /> : <V2Icon name="search" size={14} />}
            扫描周边网络
          </button>
        }
      >
        {scanList !== null &&
          (scanList.length === 0 ? (
            <EmptyState compact text="没有扫描到可用的 Wi-Fi，请靠近路由器或打开手机热点后重试。" />
          ) : (
            <div className="u2-scan-list" role="listbox" aria-label="扫描到的网络">
              {scanList.map((n) => {
                const s = String(n.ssid || '');
                return (
                  <button key={s} type="button" role="option" aria-selected={ssid === s} className={`u2-scan-item ${ssid === s ? 'selected' : ''}`} onClick={() => pickNetwork(n)}>
                    <SignalBars rssi={n.rssi_dbm} />
                    <span className="grow truncate">{s}</span>
                    {(n.auth === 'open' || n.authmode === 0) && <span className="u2-hint">开放</span>}
                    {savedSet.has(s) && <Badge tone="ok">已保存</Badge>}
                    <span className="u2-hint mono">{fmt(n.rssi_dbm)} dBm</span>
                  </button>
                );
              })}
            </div>
          ))}

        <form className="stack" style={locked ? { opacity: 0.55 } : undefined} onSubmit={(e) => void saveWiFi(e)}>
          <div className="u2-form-grid">
            <FormField label="网络名称 (SSID)" htmlFor="wifi-ssid">
              <input
                id="wifi-ssid"
                className="u2-input"
                placeholder={locked ? '请先连接开发板后再扫描或输入 Wi-Fi 名称' : '输入名称，或点击上方扫描结果'}
                disabled={locked}
                value={ssid}
                onChange={(e) => {
                  const v = e.target.value;
                  setSSID(v);
                  const matched = profiles.find((p) => String(p.ssid || '') === v);
                  if (matched) setPwMode(matched.has_password ? 'keep' : 'open');
                  else if (pwMode === 'keep') setPwMode('replace');
                }}
              />
            </FormField>
            <FormField label="加密与密码方式" htmlFor="wifi-pwmode">
              <select id="wifi-pwmode" className="u2-select" disabled={locked} value={pwMode} onChange={(e) => setPwMode(e.target.value as 'keep' | 'replace' | 'open')}>
                {editingSavedWithPw && <option value="keep">使用已保存的密码</option>}
                <option value="replace">{editingSavedWithPw ? '更换为新密码' : '输入密码'}</option>
                <option value="open">开放网络（无密码）</option>
              </select>
            </FormField>
            {pwMode === 'replace' && (
              <FormField label={editingSaved ? '新密码' : 'Wi-Fi 密码'} htmlFor="wifi-pass" hint="8–64 位 WPA/WPA2 密码">
                <input id="wifi-pass" className="u2-input mono" type="password" autoComplete="new-password" disabled={locked} value={wifiPass} onChange={(e) => setWifiPass(e.target.value)} />
              </FormField>
            )}
          </div>
          {formError && <span className="u2-field-error">{formError}</span>}
          <div className="row-between wrap">
            <label className="u2-check-inline">
              <input type="checkbox" checked={autoConnect} disabled={locked} onChange={(e) => setAutoConnect(e.target.checked)} />
              <span>自动连接此网络</span>
            </label>
            <button type="submit" className="u2-btn primary" disabled={locked || !ssid.trim()}>
              连接并保存
            </button>
          </div>
        </form>

        <details
          className="u2-advanced"
          open={locked ? false : undefined}
          style={locked ? { opacity: 0.52, pointerEvents: 'none' } : undefined}
          onToggle={(e) => {
            if (locked) e.currentTarget.open = false;
          }}
        >
          <summary>高级 IPv4 设置（主机名 / DHCP / 静态地址）</summary>
          <div className="stack">
            <div className="u2-form-grid">
              <FormField label={field('wifi.hostname').label} hint={field('wifi.hostname').hint} error={ipErrors['wifi.hostname']} htmlFor="ip-host">
                <input id="ip-host" className="u2-input mono" disabled={ipLocked} value={hostname} onChange={(e) => setHostname(e.target.value)} />
              </FormField>
              <div className="u2-field" style={{ justifyContent: 'flex-end' }}>
                <ToggleSwitch label="自动获取 IP 地址 (DHCP)" checked={dhcp} disabled={ipLocked} onChange={setDhcp} />
              </div>
            </div>
            {!dhcp && (
              <div className="u2-form-grid">
                {(
                  [
                    ['ip.address', ipAddr, setIpAddr],
                    ['ip.gateway', ipGw, setIpGw],
                    ['ip.netmask', ipMask, setIpMask],
                    ['ip.dns', ipDns, setIpDns],
                  ] as [string, string, (v: string) => void][]
                ).map(([key, value, set]) => (
                  <FormField key={key} label={field(key).label} error={ipErrors[key]} htmlFor={`ip-${key}`}>
                    <input id={`ip-${key}`} className={`u2-input mono ${ipErrors[key] ? 'invalid' : ''}`} disabled={ipLocked} value={value} onChange={(e) => set(e.target.value)} />
                  </FormField>
                ))}
              </div>
            )}
            <div className="row wrap">
              <button type="button" className="u2-btn sm primary" disabled={ipLocked} onClick={() => void saveAdvancedIP()}>
                应用高级设置
              </button>
              <span className="u2-hint">应用后需在顶部横幅的倒计时内确认保存，否则自动回滚。</span>
            </div>
          </div>
        </details>
      </Card>

      {cellularCap.supported === true && (
        <Card title="4G 蜂窝备份" sub={`固件已启用蜂窝模组驱动（${String(cellularCap.module || '标准模组')}）。`} icon="pulse">
          <div className="u2-form-grid">
            <div className="u2-field" style={{ justifyContent: 'flex-end' }}>
              <ToggleSwitch label="启用 4G 蜂窝接入" checked={cellEnabled} disabled={cellLocked} onChange={setCellEnabled} />
            </div>
            <FormField label="上行优先级" htmlFor="cell-pref">
              <select id="cell-pref" className="u2-select" disabled={cellLocked} value={uplinkPref} onChange={(e) => setUplinkPref(e.target.value)}>
                <option value="wifi_first">Wi-Fi 优先，4G 备份</option>
                <option value="cellular_first">4G 优先，Wi-Fi 备份</option>
                <option value="wifi_only">仅使用 Wi-Fi</option>
                <option value="cellular_only">仅使用 4G 蜂窝</option>
              </select>
            </FormField>
            <FormField label="传输方式" htmlFor="cell-transport">
              <select id="cell-transport" className="u2-select" disabled={cellLocked} value={cellTransport} onChange={(e) => setCellTransport(e.target.value)}>
                <option value="auto">自动选择</option>
                <option value="uart_ppp">UART PPP</option>
                <option value="usb_rndis">USB RNDIS</option>
              </select>
            </FormField>
            {projectedCellularTransport(cellTransport, cellularCap, u.kind) === 'uart_ppp' && (
              <FormField label="APN" error={cellApnErr} htmlFor="cell-apn">
                <input id="cell-apn" className={`u2-input mono ${cellApnErr ? 'invalid' : ''}`} disabled={cellLocked} value={cellApn} onChange={(e) => setCellApn(e.target.value)} />
              </FormField>
            )}
          </div>
          <div className="row wrap">
            <button type="button" className="u2-btn primary sm" disabled={cellLocked || Object.keys(cellPatch).length === 0} onClick={() => void saveCellular()}>
              应用 4G 设置
            </button>
            {Object.keys(cellPatch).length > 0 && <span className="u2-hint">{Object.keys(cellPatch).length} 项改动待应用</span>}
          </div>
        </Card>
      )}
    </>
  );
}
