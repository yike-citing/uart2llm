import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { consumeBootstrapHash, loginWithToken, onAuthRequired, request, withDeadline } from './api';
import { applyTheme, loadTheme, useTheme } from './theme';

// Apply the saved theme before the first paint to avoid a flash.
if (typeof document !== 'undefined') applyTheme(loadTheme());

import {
  Obj,
  Point,
  bytes,
  cellularStatus,
  configurationRequiresNetwork,
  configuredProtocols,
  countdown,
  explainError,
  fresh,
  number,
  object,
  sampleHistory,
  transport,
} from './model';
import { EventRecovery } from './recovery';
import { buildLinkStatus, navTones, worstTone } from './status';
import './style.css';
import { hasUnsavedChanges } from './unsaved';
import { V2Chat } from './v2-chat';
import { V2Clients } from './v2-clients';
import { V2Dashboard } from './v2-dashboard';
import { V2Hardware } from './v2-hardware';
import { V2Observability } from './v2-observability';
import { Banner, ConfirmProvider, UIContext, useConfirm } from './v2-primitives';
import { V2Providers } from './v2-providers';
import { V2Settings } from './v2-settings';
import { NavRail, ServiceGate, Toast, ToastStack, TopBar } from './v2-shell';

export const V2_PAGES = [
  { id: 'dashboard', label: '概览' },
  { id: 'chat', label: 'AI 对话' },
  { id: 'clients', label: '编程工具接入' },
  { id: 'providers', label: '模型服务' },
  { id: 'hardware', label: '设备与网络' },
  { id: 'observability', label: '用量与日志' },
  { id: 'settings', label: '系统设置' },
] as const;

const HASH_ALIASES: Record<string, string> = {
  overview: 'dashboard',
  home: 'dashboard',
  playground: 'chat',
  switchboard: 'clients',
  apps: 'clients',
  usage: 'observability',
  sessions: 'observability',
  logs: 'observability',
  system: 'hardware',
  device: 'hardware',
  maintenance: 'hardware',
  firmware: 'hardware',
  network: 'hardware',
  wifi: 'hardware',
  'hardware-link': 'hardware',
  'hardware-network': 'hardware',
  'hardware-firmware': 'hardware',
  runtime: 'settings',
  'hardware-runtime': 'settings',
  appearance: 'settings',
};

export type HardwareTab = 'link' | 'network' | 'firmware';

export function resolveV2Page(raw: string): string {
  const key = raw.replace(/^#/, '');
  if (V2_PAGES.some((p) => p.id === key)) return key;
  return HASH_ALIASES[key] || 'dashboard';
}

export function resolveHardwareTab(raw: string): HardwareTab {
  const key = raw.replace(/^#/, '');
  if (key === 'firmware' || key === 'hardware-firmware' || key === 'maintenance') return 'firmware';
  if (key === 'network' || key === 'wifi' || key === 'hardware-network') return 'network';
  return 'link';
}

function App() {
  const [page, setPage] = useState(() => resolveV2Page(location.hash));
  const [hwTab, setHwTab] = useState<HardwareTab>(() => resolveHardwareTab(location.hash));
  const [theme, setTheme] = useTheme();
  const confirm = useConfirm();

  const [state, setState] = useState<Obj>({});
  const [config, setConfig] = useState<Obj>({});
  const [capabilities, setCapabilities] = useState<Obj>({});

  const navigate = useCallback((next: string) => {
    const clean = next.replace(/^#/, '');
    // Re-selecting the same hash does not fire hashchange; apply the tab directly.
    if (resolveV2Page(clean) === 'hardware') setHwTab(resolveHardwareTab(clean));
    location.hash = clean;
  }, []);

  const pageRef = useRef(page);
  pageRef.current = page;

  useEffect(() => {
    const change = () => {
      if (location.hash.startsWith('#boot=')) {
        if (consumeBootstrapHash()) setAttempt((a) => a + 1);
        return;
      }
      const next = resolveV2Page(location.hash);
      if (next !== pageRef.current && hasUnsavedChanges()) {
        void confirm({
          title: '离开当前页面？',
          message: '当前页面有尚未保存的改动，切换后这些输入会丢失。',
          confirmText: '放弃改动并离开',
          tone: 'danger',
        }).then((ok) => {
          if (ok) {
            setHwTab(resolveHardwareTab(location.hash));
            setPage(next);
          } else {
            window.history.replaceState(null, '', '#' + pageRef.current);
          }
        });
        return;
      }
      setHwTab(resolveHardwareTab(location.hash));
      setPage(next);
    };
    const unload = (e: BeforeUnloadEvent) => {
      if (hasUnsavedChanges()) {
        e.preventDefault();
        e.returnValue = '';
      }
    };
    window.addEventListener('hashchange', change);
    window.addEventListener('beforeunload', unload);
    return () => {
      window.removeEventListener('hashchange', change);
      window.removeEventListener('beforeunload', unload);
    };
  }, [confirm]);

  const [connected, setConnected] = useState(false);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);
  const [feed, setFeed] = useState('正在连接后台服务…');
  const [feedExhausted, setFeedExhausted] = useState(false);
  const [now, setNow] = useState(Date.now());
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [busyLabel, setBusyLabel] = useState('');
  const busyRef = useRef(false);
  const [history, setHistory] = useState<Point[]>([]);
  const [checkingTransaction, setCheckingTransaction] = useState(false);
  const [adminToken, setAdminToken] = useState('');
  const [unlocking, setUnlocking] = useState(false);
  const [toasts, setToasts] = useState<Toast[]>([]);
  const toastId = useRef(1);
  const toastTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const notify = useCallback((kind: 'ok' | 'bad', text: string) => {
    const id = toastId.current++;
    if (toastTimer.current) clearTimeout(toastTimer.current);
    setToasts([{ id, kind, text }]);
    toastTimer.current = setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
      toastTimer.current = null;
    }, kind === 'bad' ? 4200 : 3200);
  }, []);

  useEffect(() => {
    if (toastTimer.current) {
      clearTimeout(toastTimer.current);
      toastTimer.current = null;
    }
    setToasts([]);
  }, [page]);

  const lastState = useRef<Obj>({});
  const sampleInterval = useRef(1000);
  sampleInterval.current = Number(config.device?.effective?.['telemetry.interval_ms'] || 1000);

  const accept = useCallback((v: unknown) => {
    const s = object(v);
    if (!('connected' in s)) throw new Error('管理服务未返回有效的设备状态。');
    const p = lastState.current;
    const received = Date.now();
    const sampled = Date.parse(String(s.sampled_at || ''));
    s._deviceObservedAt =
      s.device && p.device && s.device.session === p.device.session && s.device.sample_time_ms === p.device.sample_time_ms
        ? p._deviceObservedAt
        : received;
    if (s.device) {
      s.device = {
        ...object(s.device),
        sampled_at: s.sampled_at,
        _legacyFresh: Number.isFinite(sampled) && received - sampled >= 0 && received - sampled <= 5000,
      };
    }
    lastState.current = s;
    setState(s);
    setHistory((h) => sampleHistory(h, s, received, sampleInterval.current));
  }, []);

  const refresh = useCallback(async () => {
    accept(await request('/state'));
  }, [accept]);

  const acceptConfig = useCallback((v: unknown) => {
    const c = object(v);
    const ts = Date.now();
    setNow(ts);
    setConfig((prev) => {
      if (
        prev?.device?.pending &&
        c?.device?.pending &&
        prev.device.session === c.device.session &&
        prev.device.confirm_deadline_ms === c.device.confirm_deadline_ms &&
        prev._receivedAt
      ) {
        return { ...c, device: { ...object(c.device), current_time_ms: prev.device.current_time_ms }, _receivedAt: prev._receivedAt };
      }
      return { ...c, _receivedAt: ts };
    });
    return c;
  }, []);

  const readConfig = useCallback(async () => acceptConfig(await request('/config')), [acceptConfig]);

  const reload = useCallback(async () => {
    await refresh();
    await readConfig();
    setCapabilities(object(await request('/capabilities')));
  }, [refresh, readConfig]);

  const run = useCallback(
    async (fn: () => Promise<unknown>, success = '操作已完成', label = '') => {
      if (busyRef.current) return false;
      busyRef.current = true;
      setBusy(true);
      setBusyLabel(label || '正在处理…');
      try {
        await fn();
        if (success) notify('ok', success);
        return true;
      } catch (e) {
        notify('bad', explainError(e));
        return false;
      } finally {
        busyRef.current = false;
        setBusy(false);
        setBusyLabel('');
      }
    },
    [notify],
  );

  useEffect(() => {
    return onAuthRequired(() => {
      setConnected(false);
      setLoading(false);
      setError('本机管理会话已过期，请从系统托盘重新打开控制台或输入管理员令牌。');
    });
  }, []);

  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);

  useEffect(() => {
    let alive = true;
    let stream: EventSource | undefined;
    const controller = new AbortController();
    setLoading(true);
    setError('');
    setFeedExhausted(false);

    const recovery = new EventRecovery(() => {
      if (alive) {
        setFeedExhausted(true);
        setFeed('实时状态更新已中断');
      }
    });

    const receive = (e: MessageEvent) => {
      if (!alive) return;
      try {
        accept(JSON.parse(e.data));
      } catch {
        setFeed('等待下一次状态更新');
      }
    };

    const closeStream = () => {
      if (!stream) return;
      stream.onerror = null;
      stream.onopen = null;
      stream.onmessage = null;
      stream.removeEventListener('state', receive as EventListener);
      stream.removeEventListener('snapshot', receive as EventListener);
      stream.close();
      stream = undefined;
    };

    const recover = () => {
      if (!alive) return;
      closeStream();
      const retryNumber = recovery.schedule(() => {
        void withDeadline((signal) => request('/state', 'GET', undefined, signal), controller.signal)
          .then((v) => {
            if (!alive) return;
            accept(v);
            subscribe();
          })
          .catch(recover);
      });
      if (retryNumber !== null) setFeed(`后台连接中断，正在重连 (${retryNumber}/5)`);
    };

    const subscribe = () => {
      if (!alive) return;
      closeStream();
      stream = new EventSource('/admin/v1/events');
      stream.addEventListener('state', receive as EventListener);
      stream.addEventListener('snapshot', receive as EventListener);
      stream.onmessage = receive;
      stream.onopen = () => {
        if (alive) {
          setFeed('后台运行正常');
          recovery.opened();
        }
      };
      stream.onerror = recover;
    };

    void withDeadline((signal) => request('/state', 'GET', undefined, signal), controller.signal)
      .then(async (v) => {
        if (!alive) return;
        accept(v);
        setConnected(true);
        subscribe();
        const results = await Promise.allSettled([request('/config'), request('/capabilities')]);
        if (!alive) return;
        const c = results[0];
        if (c.status === 'fulfilled') acceptConfig(c.value);
        else setError('配置读取失败，请点击右上角刷新。');
        const cp = results[1];
        if (cp.status === 'fulfilled') setCapabilities(object(cp.value));
      })
      .catch((e) => {
        if (alive) {
          setConnected(false);
          setError(explainError(e));
        }
      })
      .finally(() => {
        if (alive) setLoading(false);
      });

    return () => {
      alive = false;
      controller.abort();
      closeStream();
      recovery.dispose();
    };
  }, [attempt, accept, acceptConfig]);

  const pending = Boolean(config.device?.pending);
  useEffect(() => {
    if (!state.paired || !state.device) return;
    let alive = true;
    void Promise.all([request('/config'), request('/capabilities')])
      .then(([c, cp]) => {
        if (alive) {
          acceptConfig(c);
          setCapabilities(object(cp));
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [state.device?.session, state.device?.revision, state.paired, acceptConfig]);

  useEffect(() => {
    if (!pending && !checkingTransaction) return;
    if (checkingTransaction && (!state.connected || !state.paired)) {
      setCheckingTransaction(false);
      return;
    }
    let alive = true;
    let running = false;
    const startedAt = Date.now();
    const timer = setInterval(() => {
      if (running) return;
      if (checkingTransaction && !pending && Date.now() - startedAt > 35000) {
        setCheckingTransaction(false);
        return;
      }
      running = true;
      void request('/config')
        .then((v) => {
          if (alive) {
            const c = acceptConfig(v);
            if (!c.device?.pending) setCheckingTransaction(false);
          }
        })
        .catch(() => {})
        .finally(() => {
          running = false;
        });
    }, 2000);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, [pending, checkingTransaction, state.connected, state.paired, acceptConfig]);

  const d = object(state.device);
  const net = object(d.network);
  const llm = object(state.llm);
  const host = object(state.host);
  const conn = object(state.connection || state.link);
  const deviceConfig = object(config.device?.effective);
  const active = Number(llm.active || 0);
  const kind = transport(state);
  const isFresh = !feedExhausted && fresh(state, now, Number(deviceConfig['telemetry.interval_ms'] || 1000));
  const left = countdown(config, state, now);
  const maintenance = Boolean(host.firmware_upload);
  const blocked = busy || maintenance;
  const cellStatus = cellularStatus(isFresh ? net : { ...net, connected: false, _stale: true });
  const maxConcurrent = Number(config.host?.max_concurrent || 8);

  useEffect(() => {
    if (!isFresh) setHistory((h) => sampleHistory(h, feedExhausted ? { ...state, _feedUnavailable: true } : state, Date.now(), sampleInterval.current));
  }, [isFresh, feedExhausted, state]);

  const readyProtocols = configuredProtocols(config);
  const serviceConfigured = readyProtocols.length > 0;
  const statusGood = Boolean(isFresh && net.connected && serviceConfigured && !llm.paused && !maintenance);
  const actualListen = config.effective_listeners?.api_listen;
  const baseURL = actualListen ? `http://${actualListen}/v1` : '';

  const catalogObj = object(config.provider_catalog);
  const catProviders = Array.isArray(catalogObj.providers) ? (catalogObj.providers as Obj[]) : [];
  const catMappings = Array.isArray(catalogObj.model_mappings) ? (catalogObj.model_mappings as Obj[]) : [];
  const readyProviderCount = catProviders.filter((p) => p.enabled !== false && p.ready === true).length;
  const enabledModelCount = catMappings.filter((m) => m.enabled !== false).length;
  const providerSummary =
    catalogObj.mode === 'mapped' && (readyProviderCount > 0 || enabledModelCount > 0)
      ? `已启用 ${readyProviderCount} 家服务商 · ${enabledModelCount} 个模型`
      : undefined;

  const connectingPort = busyLabel.startsWith('正在连接 ') ? busyLabel.slice('正在连接 '.length).trim() : '';
  const linkStatus = useMemo(
    () => buildLinkStatus({ state, isFresh, serviceConfigured, readyProtocols, providerSummary, maintenance, maxConcurrent, connectingPort }),
    // readyProtocols is derived from config; join keeps the memo key stable.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [state, isFresh, serviceConfigured, readyProtocols.join(','), providerSummary, maintenance, maxConcurrent, connectingPort],
  );
  const tones = navTones(linkStatus);
  const psramFree = number(d.memory?.psram_free);

  const saveHost = async (patch: Obj) =>
    run(
      async () => {
        await request('/config', 'PATCH', { host: patch });
        await readConfig();
      },
      '设置已保存。',
      '正在保存设置',
    );

  const saveDevice = async (patch: Obj) => {
    if (active > 0) {
      notify('bad', `仍有 ${active} 个进行中的推理请求，请先暂停新请求并等待完成后再修改设备设置。`);
      return false;
    }
    return run(
      async () => {
        setCheckingTransaction(true);
        let patchFailed = false;
        try {
          await request('/config', 'PATCH', { device: patch });
        } catch (err) {
          patchFailed = true;
          throw err;
        } finally {
          const latestCfg = await readConfig().catch(() => null);
          await refresh().catch(() => {});
          if (patchFailed && !latestCfg?.device?.pending) {
            setCheckingTransaction(false);
          }
        }
      },
      '设备设置已临时应用，请在倒计时内确认保存。',
      '正在写入开发板',
    );
  };

  const action = (path: string, body?: unknown, success?: string, label?: string) =>
    void run(
      async () => {
        await request(path, 'POST', body);
        await reload();
      },
      success,
      label,
    );

  const ui: UIContext = {
    state,
    config,
    capabilities,
    deviceConfig,
    isFresh,
    kind,
    blocked,
    pending,
    active,
    baseURL,
    statusGood,
    run,
    reload,
    readConfig,
    saveHost,
    saveDevice,
    action,
    setError,
    onStop: () => setConnected(false),
    busyLabel,
  };

  const deviceTone = !state.connected && connectingPort
    ? 'neutral'
    : worstTone(linkStatus.segments.filter((s) => s.id === 'serial' || s.id === 'pairing' || s.id === 'uplink').map((s) => (s.tone === 'neutral' ? 'warn' : s.tone)));
  const showCellularRow = Boolean(state.connected && (Boolean(deviceConfig['cellular.enabled']) || capabilities.device?.cellular?.supported === true));
  const deviceCard = {
    tone: deviceTone,
    title: state.connected ? `ESP32-S3 · ${conn.port || '已连接'}` : connectingPort ? `正在连接 ${connectingPort}…` : 'ESP32-S3 未连接',
    rows: [
      ['链路', state.connected ? (kind === 'USB' ? '原生 USB' : kind) : '—'],
      ['设备 IP', isFresh && net.address ? String(net.address) : '—'],
      ['板载内存空闲', isFresh && psramFree !== null ? bytes(psramFree) : '—'],
      ...(showCellularRow ? ([['4G 备份', cellStatus.label.replace(/^4G /, '')]] as [string, string][]) : []),
    ] as [string, string][],
  };
  const isAuthLockError = /需要授权|访问令牌|管理员令牌|会话已过期|bootstrap_required|authentication required|invalid_admin_token|invalid_bootstrap_ticket/i.test(error);

  const togglePause = () =>
    action(
      '/proxy/pause',
      { paused: !llm.paused },
      llm.paused ? '已恢复接收新模型请求。' : '已暂停接收新请求，正在进行的请求会继续输出。',
      llm.paused ? '正在恢复代理' : '正在暂停代理',
    );

  const retryPairing = () => {
    if (!conn.port) {
      navigate('hardware');
      return;
    }
    action(
      '/connect',
      { port: String(conn.port), baud: Number(conn.baud || 115200), flow_control: Boolean(conn.flow_control) },
      '开发板已授权并完成加密配对。',
      `正在重新配对 ${String(conn.port)}`,
    );
  };

  return (
    <div className="u2-app">
      <TopBar
        status={connected ? linkStatus : null}
        routeKey={page}
        busyLabel={busyLabel}
        paused={Boolean(llm.paused)}
        canControl={connected}
        busy={blocked}
        theme={theme}
        onTheme={setTheme}
        onNavigate={navigate}
        onTogglePause={togglePause}
        onRefresh={() => void run(reload, '状态与配置已同步。', '正在同步状态')}
      />

      <div className={`u2-body${!connected ? ' u2-body--gate' : ''}`}>
        {connected && <NavRail page={page} disabled={false} tones={tones} device={deviceCard} onNavigate={navigate} />}

        <main className="u2-main">
          {!connected ? (
            <ServiceGate
              loading={loading}
              isAuthError={isAuthLockError || !error}
              error={error}
              token={adminToken}
              unlocking={unlocking}
              onToken={setAdminToken}
              onRetry={() => setAttempt((a) => a + 1)}
              onUnlock={async () => {
                setUnlocking(true);
                try {
                  await loginWithToken(adminToken);
                  setAdminToken('');
                  setError('');
                  setAttempt((a) => a + 1);
                } catch (caught) {
                  setError(explainError(caught));
                } finally {
                  setUnlocking(false);
                }
              }}
            />
          ) : (
            <>
              <div className="u2-banners">
                {(pending || checkingTransaction) && (
                  <Banner
                    tone="warn"
                    icon="clock"
                    title={pending ? '开发板正在试用新配置' : '正在核对开发板配置状态'}
                    actions={
                      <>
                        <button
                          type="button"
                          className="u2-btn sm"
                          disabled={blocked}
                          onClick={() =>
                            void run(
                              async () => {
                                await request('/config/rollback', 'POST');
                                setCheckingTransaction(true);
                                await readConfig();
                              },
                              '已请求恢复原配置。',
                              '正在恢复原配置',
                            )
                          }
                        >
                          恢复原配置
                        </button>
                        <button
                          type="button"
                          className="u2-btn primary sm"
                          disabled={blocked || checkingTransaction || !pending || left === 0}
                          onClick={() =>
                            void run(
                              async () => {
                                await request('/config/confirm', 'POST');
                                await readConfig();
                                setCheckingTransaction(false);
                              },
                              '设置已永久写入开发板。',
                              '正在确认保存',
                            )
                          }
                        >
                          确认保存
                        </button>
                      </>
                    }
                  >
                    {pending ? (
                      left === null ? (
                        '正在同步剩余确认时间…'
                      ) : (
                        <>
                          剩余 <span className="u2-countdown">{left}</span> 秒；超时未确认会自动回滚到原配置。
                          {configurationRequiresNetwork(deviceConfig) && !net.connected ? '新网络暂未连通，如确认参数无误仍可直接保存。' : ''}
                        </>
                      )
                    ) : (
                      '正在读取开发板状态，请勿重复提交。'
                    )}
                  </Banner>
                )}

                {conn.claim_requires_boot === true && (
                  <Banner
                    tone="warn"
                    icon="shield"
                    title="这块开发板已绑定过其他电脑"
                    actions={
                      <button type="button" className="u2-btn primary sm" disabled={blocked} onClick={retryPairing}>
                        已按下 BOOT，重试配对
                      </button>
                    }
                  >
                    请按一下板载 <strong>BOOT</strong> 键（30 秒内有效），然后点击右侧按钮授权本机。
                  </Banner>
                )}

                {feedExhausted && (
                  <Banner
                    tone="warn"
                    icon="pulse"
                    title="实时状态更新已中断"
                    actions={
                      <button type="button" className="u2-btn sm" disabled={loading} onClick={() => setAttempt((a) => a + 1)}>
                        重新连接
                      </button>
                    }
                  >
                    已自动重试 5 次，当前显示的是最后一次状态。
                  </Banner>
                )}

                {error && (
                  <Banner
                    tone="bad"
                    actions={
                      <button type="button" className="u2-btn ghost sm" onClick={() => setError('')}>
                        关闭
                      </button>
                    }
                  >
                    {error}
                  </Banner>
                )}
              </div>

              {page === 'dashboard' && <V2Dashboard ui={ui} history={history} status={linkStatus} notify={notify} onNavigate={navigate} />}
              {/* Chat stays mounted so an in-flight stream survives navigation. */}
              <div style={{ display: page === 'chat' ? 'contents' : 'none' }} aria-hidden={page !== 'chat'}>
                <V2Chat ui={ui} notify={notify} onNavigate={navigate} active={page === 'chat'} />
              </div>
              {page === 'clients' && <V2Clients ui={ui} notify={notify} onNavigate={navigate} />}
              {page === 'providers' && <V2Providers ui={ui} notify={notify} onNavigate={navigate} />}
              {/* Hardware stays mounted so an active blank-board ROM flash survives navigation. */}
              <div style={{ display: page === 'hardware' ? 'contents' : 'none' }} aria-hidden={page !== 'hardware'}>
                <V2Hardware ui={ui} initialTab={hwTab} notify={notify} onNavigate={navigate} />
              </div>
              {page === 'observability' && <V2Observability notify={notify} onNavigate={navigate} />}
              {page === 'settings' && <V2Settings ui={ui} theme={theme} onTheme={setTheme} notify={notify} onNavigate={navigate} />}

              <footer className="u2-footer">
                <span className="row">
                  <span className={`u2-dot ${isFresh ? 'ok' : ''}`} />
                  {feed} · 更新于 {state.sampled_at ? new Date(String(state.sampled_at)).toLocaleTimeString('zh-CN') : '—'}
                </span>
                <span>仅本机可访问 · 关闭网页不影响后台运行</span>
              </footer>
            </>
          )}
        </main>
      </div>

      <ToastStack toasts={toasts} noRail={!connected} onDismiss={(id) => setToasts((prev) => prev.filter((x) => x.id !== id))} />
    </div>
  );
}

if (typeof document !== 'undefined') {
  const rootEl = document.getElementById('root');
  if (rootEl) {
    createRoot(rootEl).render(
      <React.StrictMode>
        <ConfirmProvider>
          <App />
        </ConfirmProvider>
      </React.StrictMode>,
    );
  }
}
