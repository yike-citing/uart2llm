import React, { useCallback, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { loginWithToken, request, withDeadline } from './api';

if (typeof document !== 'undefined') {
  try {
    const savedTheme = localStorage.getItem('u2_theme');
    if (savedTheme === 'light' || savedTheme === 'dark') {
      document.documentElement.dataset.theme = savedTheme;
    }
  } catch {
    /* ignore */
  }
}
import { hasUnsavedChanges } from './components';
import {
  Obj,
  Point,
  activeUplinkLabel,
  bytes,
  cellularStatus,
  computerLinkLabel,
  configurationRequiresNetwork,
  configuredProtocols,
  countdown,
  explainError,
  fmt,
  fresh,
  number,
  object,
  sampleHistory,
  transport,
  wifiConnected,
} from './model';
import { EventRecovery } from './recovery';
import './style.css';
import { V2Chat } from './v2-chat';
import { V2Clients } from './v2-clients';
import { V2Dashboard } from './v2-dashboard';
import { V2Hardware } from './v2-hardware';
import { V2Observability } from './v2-observability';
import { Badge, UIContext, V2Icon } from './v2-primitives';
import { V2Providers } from './v2-providers';

export const V2_PAGES = [
  { id: 'dashboard', label: '运行看板', icon: 'dashboard', tag: 'HOME' },
  { id: 'chat', label: 'AI 对话', icon: 'spark' },
  { id: 'clients', label: '软件一键接入', icon: 'route' },
  { id: 'providers', label: '模型与接口', icon: 'layers' },
  { id: 'observability', label: '用量与账单', icon: 'chart' },
  { id: 'hardware', label: '串口与网络', icon: 'cpu' },
] as const;

const HASH_ALIASES: Record<string, string> = {
  overview: 'dashboard',
  home: 'dashboard',
  playground: 'chat',
  switchboard: 'clients',
  apps: 'clients',
  usage: 'observability',
  sessions: 'observability',
  system: 'hardware',
  device: 'hardware',
  settings: 'hardware',
  maintenance: 'hardware',
  firmware: 'hardware',
  'hardware-firmware': 'hardware',
  'hardware-runtime': 'hardware',
};

export function resolveV2Page(raw: string): string {
  const key = raw.replace(/^#/, '');
  if (V2_PAGES.some((p) => p.id === key)) return key;
  return HASH_ALIASES[key] || 'dashboard';
}

export function resolveHardwareTab(raw: string): 'link' | 'runtime' | 'firmware' {
  const key = raw.replace(/^#/, '');
  if (key === 'firmware' || key === 'hardware-firmware') return 'firmware';
  if (key === 'runtime' || key === 'hardware-runtime') return 'runtime';
  return 'link';
}

type Toast = { id: number; kind: 'ok' | 'bad'; text: string };

function App() {
  const [page, setPage] = useState(() => resolveV2Page(location.hash));
  const [hwTab, setHwTab] = useState<'link' | 'runtime' | 'firmware'>(() => resolveHardwareTab(location.hash));
  const [theme, setTheme] = useState<'dark' | 'light'>(() => {
    try {
      const saved = localStorage.getItem('u2_theme');
      if (saved === 'light' || saved === 'dark') return saved;
    } catch {
      /* ignore */
    }
    return 'dark';
  });

  const [state, setState] = useState<Obj>({});
  const [config, setConfig] = useState<Obj>({});
  const [capabilities, setCapabilities] = useState<Obj>({});

  const navigate = useCallback((next: string) => {
    const clean = next.replace(/^#/, '');
    if (clean === 'firmware' || clean === 'hardware-firmware') setHwTab('firmware');
    else if (clean === 'runtime' || clean === 'hardware-runtime') setHwTab('runtime');
    else if (clean === 'hardware') setHwTab('link');
    location.hash = next;
  }, []);

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      localStorage.setItem('u2_theme', theme);
    } catch {
      /* ignore */
    }
  }, [theme]);

  useEffect(() => {
    const change = () => {
      const next = resolveV2Page(location.hash);
      if (next !== page && hasUnsavedChanges() && !window.confirm('当前页面有尚未保存的改动，切换后会丢失这些输入，确认继续吗？')) {
        window.history.replaceState(null, '', '#' + page);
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
  }, [page]);

  const [connected, setConnected] = useState(false);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);
  const [feed, setFeed] = useState('正在建立实时遥测…');
  const [feedExhausted, setFeedExhausted] = useState(false);
  const [now, setNow] = useState(Date.now());
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const [history, setHistory] = useState<Point[]>([]);
  const [checkingTransaction, setCheckingTransaction] = useState(false);
  const [adminToken, setAdminToken] = useState('');
  const [unlocking, setUnlocking] = useState(false);
  const [toasts, setToasts] = useState<Toast[]>([]);
  const toastId = useRef(1);

  const notify = useCallback((kind: 'ok' | 'bad', text: string) => {
    const id = toastId.current++;
    setToasts((prev) => [...prev.slice(-3), { id, kind, text }]);
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 5000);
  }, []);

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
        return {
          ...c,
          device: { ...object(c.device), current_time_ms: prev.device.current_time_ms },
          _receivedAt: prev._receivedAt,
        };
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
    async (fn: () => Promise<unknown>, success = '操作已完成') => {
      if (busyRef.current) return false;
      busyRef.current = true;
      setBusy(true);
      setError('');
      try {
        await fn();
        if (success) notify('ok', success);
        return true;
      } catch (e) {
        const msg = explainError(e);
        setError(msg);
        notify('bad', msg);
        return false;
      } finally {
        busyRef.current = false;
        setBusy(false);
      }
    },
    [notify],
  );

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
        setFeed('实时推送已中断（已重试 5 次）');
      }
    });

    const receive = (e: MessageEvent) => {
      if (!alive) return;
      try {
        accept(JSON.parse(e.data));
      } catch {
        setFeed('遥测格式异常，等待下一次快照');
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
      if (retryNumber !== null) setFeed(`遥测中断，正在重连 (${retryNumber}/5)`);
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
          setFeed('SSE 实时流在线');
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
    let alive = true;
    let running = false;
    const timer = setInterval(() => {
      if (running) return;
      running = true;
      void request('/config')
        .then((v) => {
          if (alive) {
            const c = acceptConfig(v);
            if (!c.device?.pending && c.device) setCheckingTransaction(false);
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
  }, [pending, checkingTransaction, acceptConfig]);

  const d = object(state.device);
  const net = object(d.network);
  const llm = object(state.llm);
  const host = object(state.host);
  const deviceConfig = object(config.device?.effective);
  const active = Number(llm.active || 0);
  const kind = transport(state);
  const isFresh = !feedExhausted && fresh(state, now, Number(deviceConfig['telemetry.interval_ms'] || 1000));
  const left = countdown(config, state, now);
  const maintenance = Boolean(host.firmware_upload);
  const blocked = busy || maintenance;
  const cellStatus = cellularStatus(isFresh ? net : { ...net, connected: false, _stale: true });

  useEffect(() => {
    if (!isFresh) setHistory((h) => sampleHistory(h, feedExhausted ? { ...state, _feedUnavailable: true } : state, Date.now(), sampleInterval.current));
  }, [isFresh, feedExhausted, state]);

  const readyProtocols = configuredProtocols(config);
  const serviceConfigured = readyProtocols.length > 0;
  const statusGood = Boolean(isFresh && net.connected && serviceConfigured && !llm.paused && !maintenance);
  const uplink = activeUplinkLabel(net);
  const psramFree = number(d.memory?.psram_free);
  const actualListen = config.effective_listeners?.api_listen;
  const baseURL = actualListen ? `http://${actualListen}/v1` : '';

  const statusText = llm.paused
    ? '代理已暂停'
    : maintenance
      ? '固件维护中'
      : !state.connected
        ? '设备未连接'
        : !state.paired
          ? '等待配对'
          : !isFresh
            ? '遥测待刷新'
            : !net.connected
              ? '上行网络未就绪'
              : !serviceConfigured
                ? '待配置供应商'
                : '全链路就绪';

  const saveHost = async (patch: Obj) =>
    run(async () => {
      await request('/config', 'PATCH', { host: patch });
      await readConfig();
    }, '网关运行时设置已保存。');

  const saveDevice = async (patch: Obj) => {
    if (active > 0) {
      const text = `仍有 ${active} 个进行中的推理请求，请先暂停新请求并等待完成后修改设备设置。`;
      setError(text);
      notify('bad', text);
      return false;
    }
    return run(async () => {
      setCheckingTransaction(true);
      try {
        await request('/config', 'PATCH', { device: patch });
      } finally {
        await readConfig();
        await refresh();
      }
    }, '设备设置已临时应用，请在倒计时内点击“确认保存”。');
  };

  const action = (path: string, body?: unknown, success?: string) =>
    void run(async () => {
      await request(path, 'POST', body);
      await reload();
    }, success);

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
  };

  return (
    <div className="u2-app">
      {/* Sticky Top Telemetry & Command Bar */}
      <header className="u2-topbar">
        <div className="u2-topbar-left">
          <a
            href="#dashboard"
            className="u2-brand"
            onClick={(e) => {
              e.preventDefault();
              navigate('dashboard');
            }}
          >
            <span className="u2-brand-mark">
              <V2Icon name="bolt" size={18} />
            </span>
            <span>
              UART2LLM
              <span className="u2-brand-sub">Hardware Security LLM Telemetry</span>
            </span>
          </a>

          <div className="u2-topbar-status">
            <button
              type="button"
              className="u2-status-pill-btn"
              title="点击定位对应配置页面"
              onClick={() => navigate(!serviceConfigured ? 'providers' : 'hardware')}
            >
              <Badge tone={statusGood ? 'ok' : llm.paused || !serviceConfigured ? 'warn' : 'bad'} dot>
                {statusText}
              </Badge>
            </button>
            <button
              type="button"
              className="u2-status-pill-btn"
              title="切换或管理开发板串口"
              onClick={() => navigate('hardware')}
            >
              <Badge tone={u2Tone(isFresh && Boolean(state.connected), Boolean(state.paired))}>
                {kind === 'USB' ? '原生 USB' : kind} · {object(state.connection || state.link).port || '未选端口'}
              </Badge>
            </button>
            <button
              type="button"
              className="u2-status-pill-btn"
              title="查看或配置 Wi-Fi / 4G 上行网络"
              onClick={() => navigate('hardware')}
            >
              <Badge tone={isFresh && net.connected ? 'ok' : isFresh && wifiConnected(net) ? 'warn' : 'neutral'}>
                {isFresh && wifiConnected(net) ? `${net.ssid || uplink} (${fmt(net.rssi_dbm)} dBm)` : uplink}
              </Badge>
            </button>
            <button
              type="button"
              className="u2-status-pill-btn"
              title="调整并发与 HTTP/2 连接池"
              onClick={() => navigate('hardware-runtime')}
            >
              <Badge tone="accent">
                并发 <span className="mono">{active}/{Number(config.host?.max_concurrent || 8)}</span>
              </Badge>
            </button>
          </div>
        </div>

        <div className="u2-topbar-right">
          <button
            type="button"
            className="u2-btn sm"
            disabled={blocked || !connected}
            onClick={() =>
              action(
                '/proxy/pause',
                { paused: !llm.paused },
                llm.paused ? '已恢复接收新模型请求。' : '已暂停接收新请求，正在完成的请求会继续输出。',
              )
            }
          >
            <V2Icon name={llm.paused ? 'play' : 'pause'} size={14} />
            {llm.paused ? '恢复代理' : '暂停新请求'}
          </button>
          <button
            type="button"
            className="u2-btn sm icon-only"
            title={theme === 'dark' ? '切换浅色主题' : '切换深色主题'}
            aria-label="切换明暗主题"
            onClick={() => setTheme((t) => (t === 'dark' ? 'light' : 'dark'))}
          >
            <V2Icon name={theme === 'dark' ? 'sun' : 'moon'} size={15} />
          </button>
          <button
            type="button"
            className="u2-btn sm icon-only"
            title="立即刷新全局状态与配置"
            aria-label="刷新全局状态"
            disabled={busy || !connected}
            onClick={() => void run(reload, '全局状态与配置已同步。')}
          >
            <V2Icon name="refresh" size={15} />
          </button>
        </div>
      </header>

      <div className="u2-body">
        {/* Left Navigation Rail */}
        <aside className="u2-rail">
          <div>
            <div className="u2-rail-section">控制台导航</div>
            <nav className="u2-nav" aria-label="主导航">
              {V2_PAGES.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  aria-current={page === item.id ? 'page' : undefined}
                  className={`u2-nav-item ${page === item.id ? 'active' : ''}`}
                  disabled={!connected}
                  onClick={() => navigate(item.id)}
                >
                  <V2Icon name={item.icon} size={17} />
                  <span>{item.label}</span>
                  {'tag' in item && item.tag && <span className="u2-nav-tag mono">{item.tag}</span>}
                </button>
              ))}
            </nav>
          </div>

          <div className="u2-rail-hw">
            <div className="u2-rail-hw-head">
              <span>ESP32-S3 节点状态</span>
              <span className={`u2-dot ${isFresh && state.connected && state.paired ? 'ok' : ''}`} />
            </div>
            <div className="u2-rail-hw-meta mono">
              <div className="u2-rail-hw-row">
                <span>物理链路</span>
                <span>{computerLinkLabel(state)}</span>
              </div>
              <div className="u2-rail-hw-row">
                <span>节点 IP</span>
                <span>{isFresh && net.address ? String(net.address) : '—'}</span>
              </div>
              <div className="u2-rail-hw-row">
                <span>空余 PSRAM</span>
                <span>{isFresh && psramFree !== null ? bytes(psramFree) : '—'}</span>
              </div>
              <div className="u2-rail-hw-row">
                <span>4G 备份</span>
                <span>{cellStatus.label.replace(/^4G /, '')}</span>
              </div>
            </div>
          </div>
        </aside>

        {/* Main Content Viewport */}
        <main className="u2-main">
          {error && (
            <div className="u2-alert bad" role="alert">
              <span>{error}</span>
              <button type="button" className="u2-btn sm ghost" onClick={() => setError('')}>
                关闭
              </button>
            </div>
          )}

          {feedExhausted && connected && (
            <div className="u2-alert warn" role="status">
              <span>实时 SSE 自动恢复已尝试 5 次；当前显示最近一次快照。</span>
              <button type="button" className="u2-btn sm" disabled={loading} onClick={() => setAttempt((a) => a + 1)}>
                重新建立实时流
              </button>
            </div>
          )}

          {!connected ? (
            <section className="u2-panel" style={{ maxWidth: 640, margin: '48px auto', textAlign: 'center', padding: 32 }}>
              <h2 className="u2-panel-title" style={{ justifyContent: 'center' }}>
                {loading ? '正在连接本机管理服务…' : '本机代理后台等待授权或未启动'}
              </h2>
              <p className="u2-panel-sub">请从系统托盘点击「打开控制台」一键登录；如后台已运行，也可在下方输入管理员令牌。</p>
              <form
                style={{ marginTop: 14, display: 'flex', gap: 8, justifyContent: 'center', flexWrap: 'wrap' }}
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (!adminToken.trim()) return;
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
              >
                <input
                  type="password"
                  className="u2-input mono"
                  style={{ maxWidth: 280 }}
                  placeholder="管理员令牌 (uart2llm token admin)"
                  value={adminToken}
                  onChange={(e) => setAdminToken(e.target.value)}
                />
                <button type="submit" className="u2-btn" disabled={unlocking || !adminToken.trim()}>
                  {unlocking ? '验证中…' : '令牌解锁'}
                </button>
                <button type="button" className="u2-btn primary" disabled={loading} onClick={() => setAttempt((a) => a + 1)}>
                  重试连接
                </button>
              </form>
            </section>
          ) : (
            <>
              {(pending || checkingTransaction) && (
                <section className="u2-tx-bar" role="status">
                  <div>
                    <strong>{pending ? '开发板配置处于临时验证窗口' : '正在核对事务状态'}</strong>
                    <div className="u2-hint">
                      {pending
                        ? left === null
                          ? '正在同步剩余确认时间…'
                          : configurationRequiresNetwork(deviceConfig) && !net.connected
                            ? `剩余约 ${left} 秒；若新网络或参数不可达将自动回滚原配置（如确认当前参数无误仍可直接点击保存）。`
                            : `剩余约 ${left} 秒；若新网络或参数不可达将自动回滚原配置。`
                        : '正在读取开发板状态，请勿重复提交。'}
                    </div>
                  </div>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <button
                      type="button"
                      className="u2-btn sm"
                      disabled={blocked}
                      onClick={() =>
                        void run(async () => {
                          await request('/config/rollback', 'POST');
                          setCheckingTransaction(true);
                          await readConfig();
                        }, '已请求恢复原配置。')
                      }
                    >
                      恢复原配置
                    </button>
                    <button
                      type="button"
                      className="u2-btn primary sm"
                      disabled={blocked || !pending || left === 0}
                      onClick={() =>
                        void run(async () => {
                          await request('/config/confirm', 'POST');
                          await readConfig();
                          setCheckingTransaction(false);
                        }, '设置已永久写入开发板存储。')
                      }
                    >
                      确认保存
                    </button>
                  </div>
                </section>
              )}

              {object(state.connection).claim_requires_boot === true && (
                <div className="u2-alert warn" role="alert">
                  <span>
                    此开发板已绑定过其他电脑：请按一下板载 <strong>BOOT</strong> 按钮（30 秒内有效），然后点击「重试自动配对」授权本机。
                  </span>
                  <button
                    type="button"
                    className="u2-btn primary sm"
                    disabled={blocked}
                    onClick={() => {
                      const conn = object(state.connection || state.link);
                      if (!conn.port) {
                        navigate('hardware');
                        return;
                      }
                      void action(
                        '/connect',
                        { port: String(conn.port), baud: Number(conn.baud || 115200), flow_control: Boolean(conn.flow_control) },
                        '开发板物理授权配对成功。',
                      );
                    }}
                  >
                    重试自动配对
                  </button>
                </div>
              )}

              {page === 'dashboard' && <V2Dashboard ui={ui} history={history} notify={notify} onNavigate={navigate} />}
              <div style={{ display: page === 'chat' ? 'contents' : 'none' }} aria-hidden={page !== 'chat'}>
                <V2Chat ui={ui} notify={notify} onNavigate={navigate} />
              </div>
              {page === 'clients' && <V2Clients ui={ui} notify={notify} />}
              {page === 'providers' && <V2Providers ui={ui} notify={notify} />}
              {page === 'observability' && <V2Observability notify={notify} />}
              {page === 'hardware' && <V2Hardware ui={ui} initialTab={hwTab} notify={notify} />}

              <footer className="u2-footer">
                <span>
                  <span className={`u2-dot ${isFresh ? 'ok' : ''}`} style={{ marginRight: 6 }} />
                  {feed} · 快照时间 {state.sampled_at ? new Date(String(state.sampled_at)).toLocaleTimeString('zh-CN') : '—'}
                </span>
                <span>本地回环管理界面 · 关闭网页不影响后台与 ESP32 代理持续运行</span>
              </footer>
            </>
          )}
        </main>
      </div>

      {/* Toast Stack */}
      {toasts.length > 0 && (
        <div className="u2-toast-stack" aria-live="polite">
          {toasts.map((t) => (
            <div key={t.id} className={`u2-toast ${t.kind}`}>
              <span>{t.text}</span>
              <button
                type="button"
                className="u2-btn ghost sm icon-only"
                aria-label="关闭通知"
                onClick={() => setToasts((prev) => prev.filter((x) => x.id !== t.id))}
              >
                <V2Icon name="close" size={13} />
              </button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function u2Tone(connected: boolean, paired: boolean): 'ok' | 'warn' | 'neutral' {
  if (connected && paired) return 'ok';
  if (connected) return 'warn';
  return 'neutral';
}

if (typeof document !== 'undefined') {
  const rootEl = document.getElementById('root');
  if (rootEl) {
    createRoot(rootEl).render(
      <React.StrictMode>
        <App />
      </React.StrictMode>,
    );
  }
}
