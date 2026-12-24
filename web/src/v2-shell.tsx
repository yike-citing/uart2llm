import React from 'react';
import { THEMES, ThemeId, resolveTheme } from './theme';
import { LinkStatus, Tone } from './status';
import { Badge, Banner, CopyButton, Spinner, StatusDot, V2Icon } from './v2-primitives';

/* ==========================================================================
   Navigation model
   ========================================================================== */

export type NavItem = { id: string; label: string; icon: string };
export type NavGroup = { group: string | null; items: NavItem[] };

export const NAV_GROUPS: NavGroup[] = [
  { group: null, items: [{ id: 'dashboard', label: '概览', icon: 'home' }] },
  {
    group: '使用',
    items: [
      { id: 'chat', label: 'AI 对话', icon: 'chat' },
      { id: 'clients', label: '编程工具接入', icon: 'plug' },
    ],
  },
  {
    group: '配置',
    items: [
      { id: 'providers', label: '模型服务', icon: 'layers' },
      { id: 'hardware', label: '设备与网络', icon: 'cpu' },
    ],
  },
  { group: '洞察', items: [{ id: 'observability', label: '用量与日志', icon: 'chart' }] },
  { group: '系统', items: [{ id: 'settings', label: '系统设置', icon: 'settings' }] },
];

const toneToBadge = (t: Tone) => (t === 'neutral' ? 'neutral' : t);

/* ==========================================================================
   Top bar
   ========================================================================== */

export function StatusChip({
  status,
  open,
  onToggle,
  onClose,
  onNavigate,
}: {
  status: LinkStatus;
  open: boolean;
  onToggle: () => void;
  onClose: () => void;
  onNavigate: (to: string) => void;
}) {
  return (
    <div className="u2-popover-anchor">
      <button
        type="button"
        className={`u2-status-chip ${status.tone}`}
        aria-haspopup="dialog"
        aria-expanded={open}
        title="查看完整链路状态"
        onClick={onToggle}
      >
        <StatusDot tone={toneToBadge(status.tone)} pulse={status.tone !== 'ok'} />
        <span>{status.label}</span>
        <span className="chevron">
          <V2Icon name="chevron-down" size={14} />
        </span>
      </button>
      {open && (
        <div className="u2-popover u2-chain-pop" role="dialog" aria-label="链路状态">
          <div className="u2-chain-head">
            <span className="u2-section-label">端到端链路</span>
            <Badge tone={status.ready ? 'ok' : 'warn'}>{status.ready ? '全部就绪' : '需要处理'}</Badge>
          </div>
          <div className="u2-chain-list">
            {status.segments.map((s) => (
              <button
                key={s.id}
                type="button"
                className={`u2-chain-item ${s.tone}`}
                onClick={() => {
                  onClose();
                  onNavigate(s.target);
                }}
              >
                <span className="u2-chain-marker">
                  <V2Icon name={s.tone === 'ok' ? 'check' : s.tone === 'bad' ? 'close' : s.tone === 'warn' ? 'alert' : 'minus'} size={12} />
                </span>
                <span style={{ minWidth: 0 }}>
                  <div className="u2-chain-label">{s.label}</div>
                  <div className="u2-chain-detail">{s.detail}</div>
                </span>
                <V2Icon name="chevron-right" size={14} />
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

export function ThemeGrid({ value, onChange }: { value: ThemeId; onChange: (id: ThemeId) => void }) {
  return (
    <div className="u2-theme-grid" role="radiogroup" aria-label="界面主题">
      {THEMES.map((t) => {
        const [canvas, card, accent] = t.swatch;
        return (
          <button
            key={t.id}
            type="button"
            role="radio"
            aria-checked={value === t.id}
            className="u2-theme-option"
            onClick={() => onChange(t.id)}
          >
            <span
              className="u2-theme-swatch"
              style={{ background: t.id === 'auto' ? `linear-gradient(135deg, ${canvas} 50%, ${card} 50%)` : canvas }}
            >
              {t.id !== 'auto' && <span className="card" style={{ background: card }} />}
              <span className="accent" style={{ background: accent }} />
            </span>
            <span>
              <div className="u2-theme-name">{t.label}</div>
              <div className="u2-theme-desc">{t.description}</div>
            </span>
          </button>
        );
      })}
    </div>
  );
}

export function ThemePicker({
  value,
  open,
  onToggle,
  onChange,
}: {
  value: ThemeId;
  open: boolean;
  onToggle: () => void;
  onChange: (id: ThemeId) => void;
}) {
  const scheme = resolveTheme(value);
  return (
    <div className="u2-popover-anchor">
      <button
        type="button"
        className="u2-btn ghost icon-only"
        title="切换界面主题"
        aria-label="切换界面主题"
        aria-expanded={open}
        onClick={onToggle}
      >
        <V2Icon name={scheme === 'light' || scheme === 'mist' || scheme === 'glacier' ? 'sun' : 'palette'} size={17} />
      </button>
      {open && (
        <div className="u2-popover u2-theme-pop" role="dialog" aria-label="选择主题">
          <div className="row-between" style={{ padding: '2px 2px 10px' }}>
            <span className="u2-section-label">界面主题</span>
            <span className="u2-hint">也可在「系统设置」中修改</span>
          </div>
          <ThemeGrid
            value={value}
            onChange={(id) => {
              onChange(id);
            }}
          />
        </div>
      )}
    </div>
  );
}

export function TopBar({
  status,
  routeKey,
  busyLabel,
  paused,
  canControl,
  busy,
  theme,
  onTheme,
  onNavigate,
  onTogglePause,
  onRefresh,
}: {
  status: LinkStatus | null;
  routeKey?: string;
  busyLabel: string;
  paused: boolean;
  canControl: boolean;
  busy: boolean;
  theme: ThemeId;
  onTheme: (id: ThemeId) => void;
  onNavigate: (to: string) => void;
  onTogglePause: () => void;
  onRefresh: () => void;
}) {
  const [openPop, setOpenPop] = React.useState<'status' | 'theme' | null>(null);
  const barRef = React.useRef<HTMLElement | null>(null);
  React.useEffect(() => {
    setOpenPop(null);
  }, [routeKey]);
  React.useEffect(() => {
    if (!openPop) return;
    const onDown = (e: Event) => {
      const target = e.target as Node | null;
      if (barRef.current && target && !barRef.current.contains(target)) setOpenPop(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpenPop(null);
    };
    document.addEventListener('pointerdown', onDown, true);
    document.addEventListener('mousedown', onDown, true);
    window.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('pointerdown', onDown, true);
      document.removeEventListener('mousedown', onDown, true);
      window.removeEventListener('keydown', onKey);
    };
  }, [openPop]);

  return (
    <header className="u2-topbar" ref={barRef}>
      <div className="u2-topbar-left">
        <a
          href="#dashboard"
          className="u2-brand"
          onClick={(e) => {
            e.preventDefault();
            onNavigate('dashboard');
          }}
        >
          <span className="u2-brand-mark">
            <V2Icon name="bolt" size={17} />
          </span>
          <span>
            <span className="u2-brand-name">UART2LLM</span>
            <span className="u2-brand-sub">串口安全大模型代理</span>
          </span>
        </a>
        {status && !(busyLabel.startsWith('正在连接 ') && !status.ready) && (
          <StatusChip
            status={status}
            open={openPop === 'status'}
            onToggle={() => setOpenPop((p) => (p === 'status' ? null : 'status'))}
            onClose={() => setOpenPop(null)}
            onNavigate={onNavigate}
          />
        )}
        {busyLabel && (
          <span className="u2-busy-indicator" role="status">
            <Spinner />
            {busyLabel}
          </span>
        )}
      </div>
      <div className="u2-topbar-right">
        {canControl && (status?.ready || paused) && (
          <button
            type="button"
            className={`u2-btn sm ${paused ? 'tonal' : 'ghost'}`}
            disabled={!canControl || busy}
            title={paused ? '恢复接收新的模型请求' : '暂停接收新请求，进行中的请求会继续完成'}
            onClick={onTogglePause}
          >
            <V2Icon name={paused ? 'play' : 'pause'} size={14} />
            {paused ? '恢复代理' : '暂停新请求'}
          </button>
        )}
        <ThemePicker
          value={theme}
          open={openPop === 'theme'}
          onToggle={() => setOpenPop((p) => (p === 'theme' ? null : 'theme'))}
          onChange={onTheme}
        />
        {canControl && (
          <button
            type="button"
            className="u2-btn ghost icon-only"
            title="立即刷新状态与配置"
            aria-label="刷新全局状态"
            disabled={busy}
            onClick={onRefresh}
          >
            <V2Icon name="refresh" size={16} />
          </button>
        )}
      </div>
    </header>
  );
}

/* ==========================================================================
   Navigation rail
   ========================================================================== */

export function NavRail({
  page,
  disabled,
  tones,
  device,
  onNavigate,
}: {
  page: string;
  disabled: boolean;
  tones: Record<string, Tone>;
  device: { tone: Tone; title: string; rows: [string, string][] };
  onNavigate: (to: string) => void;
}) {
  return (
    <aside className="u2-rail">
      <nav className="u2-nav" aria-label="主导航">
        {NAV_GROUPS.map((g, gi) => (
          <React.Fragment key={g.group || gi}>
            {g.group && <div className="u2-nav-group">{g.group}</div>}
            {g.items.map((item) => {
              const tone = tones[item.id];
              return (
                <button
                  key={item.id}
                  type="button"
                  aria-current={page === item.id ? 'page' : undefined}
                  className={`u2-nav-item ${page === item.id ? 'active' : ''}`}
                  disabled={disabled}
                  onClick={() => onNavigate(item.id)}
                >
                  <V2Icon name={item.icon} size={18} />
                  <span>{item.label}</span>
                  {tone && tone !== 'ok' && <StatusDot tone={toneToBadge(tone)} label={tone === 'bad' ? '需要处理' : '有待完成事项'} />}
                </button>
              );
            })}
          </React.Fragment>
        ))}
      </nav>

      {!disabled && (
        <button type="button" className="u2-rail-device" onClick={() => onNavigate('hardware')}>
          <span className="u2-rail-device-head">
            <span>{device.title}</span>
            <StatusDot tone={toneToBadge(device.tone)} />
          </span>
          {device.rows.map(([k, v]) => (
            <span className="u2-rail-device-row" key={k}>
              <span>{k}</span>
              <span>{v}</span>
            </span>
          ))}
        </button>
      )}
    </aside>
  );
}

/* ==========================================================================
   Toasts
   ========================================================================== */

export type Toast = { id: number; kind: 'ok' | 'bad'; text: string };

export function ToastStack({ toasts, noRail = false, onDismiss }: { toasts: Toast[]; noRail?: boolean; onDismiss: (id: number) => void }) {
  if (!toasts.length) return null;
  return (
    <div className={`u2-toast-stack${noRail ? ' u2-toast-stack--no-rail' : ''}`} aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} className={`u2-toast ${t.kind}`} role={t.kind === 'bad' ? 'alert' : 'status'}>
          <span className="u2-toast-icon">
            <V2Icon name={t.kind === 'ok' ? 'check-circle' : 'x-circle'} size={17} />
          </span>
          <span className="u2-toast-text">{t.text}</span>
          <button type="button" className="u2-btn ghost sm icon-only" aria-label="关闭通知" onClick={() => onDismiss(t.id)}>
            <V2Icon name="close" size={13} />
          </button>
        </div>
      ))}
    </div>
  );
}

/* ==========================================================================
   Gate: shown while the local admin service is unreachable / unauthorised
   ========================================================================== */

export function ServiceGate({
  loading,
  isAuthError,
  error,
  token,
  unlocking,
  onToken,
  onUnlock,
  onRetry,
}: {
  loading: boolean;
  isAuthError?: boolean;
  error?: string;
  token: string;
  unlocking: boolean;
  onToken: (v: string) => void;
  onUnlock: () => void;
  onRetry: () => void;
}) {
  const [showToken, setShowToken] = React.useState(false);
  const hasToken = token.trim().length > 0;
  const isWrongToken = Boolean(error && /无效|过期|rejected|invalid_admin_token/i.test(error));
  const submitUnlock = () => {
    if (hasToken) onUnlock();
  };
  return (
    <section className="u2-card u2-gate">
      <span className="u2-gate-icon">{loading ? <Spinner /> : <V2Icon name={isAuthError ? 'lock' : 'alert'} size={26} />}</span>
      <div className="stack-xs">
        <h2 style={{ fontSize: 'var(--fs-xl)' }}>
          {loading ? '正在连接本机管理服务…' : isAuthError ? '欢迎使用 UART2LLM' : '无法连接本机管理服务'}
        </h2>
        <p className="secondary">
          {isAuthError
            ? '为保护本机配置安全，请右键电脑右下角系统托盘中的蓝色闪电图标，点击「打开控制台」即可免输令牌直接进入。'
            : '请确认 uart2llm 后台程序正在运行（双击 uart2llm-agent-windows-x64.exe 或从开始菜单启动）。'}
        </p>
      </div>
      {error && !loading && (
        <Banner tone={isAuthError ? (isWrongToken ? 'bad' : 'accent') : 'bad'} title={isAuthError ? (isWrongToken ? '管理员令牌无效' : '尚未解锁当前浏览器') : '连接失败'}>
          {isAuthError && isWrongToken ? '请核对令牌是否完整、首尾无多余空格，或改从托盘免密进入。' : error}
        </Banner>
      )}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (hasToken) onUnlock();
        }}
      >
        <div className="u2-gate-pass-wrap">
          <input
            type={showToken ? 'text' : 'password'}
            className="u2-input mono"
            placeholder="或在此粘贴本机管理员令牌"
            aria-label="管理员令牌"
            value={token}
            onChange={(e) => onToken(e.target.value)}
          />
          <button
            type="button"
            className="u2-btn ghost sm icon-only u2-gate-eye"
            aria-label={showToken ? '隐藏令牌' : '显示令牌'}
            title={showToken ? '隐藏令牌' : '显示令牌'}
            onClick={() => setShowToken((v) => !v)}
          >
            <V2Icon name={showToken ? 'eye-off' : 'eye'} size={14} />
          </button>
        </div>
        <button type="submit" className="u2-btn primary" disabled={unlocking || !hasToken}>
          {unlocking ? '验证中…' : '令牌解锁'}
        </button>
        <button
          type="button"
          className={`u2-btn ${isAuthError ? 'ghost' : 'outline'}`}
          style={isAuthError ? { color: 'var(--text-muted)' } : undefined}
          disabled={loading || unlocking}
          onClick={() => (hasToken ? submitUnlock() : onRetry())}
        >
          {isAuthError ? '重新检测状态' : '重试连接'}
        </button>
      </form>
      {isAuthError && (
        <details className="u2-advanced" style={{ width: '100%', textAlign: 'left' }}>
          <summary>开发者：使用命令行获取管理员令牌</summary>
          <div className="u2-gate-cli-hint">
            <span>
              终端运行：<code className="u2-inline-code">.\uart2llm-cli.exe token admin</code>
            </span>
            <CopyButton value=".\uart2llm-cli.exe token admin" label="复制命令" size="sm" />
          </div>
          <p className="u2-hint" style={{ marginTop: 8 }}>若右下角未见蓝色闪电托盘图标，请关闭命令行窗口并直接双击 uart2llm-agent-windows-x64.exe 启动桌面端。</p>
        </details>
      )}
    </section>
  );
}

export { Banner };
