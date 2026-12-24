import React, { createContext, useCallback, useContext, useEffect, useId, useRef, useState } from 'react';
import { Obj, fmt } from './model';

/* ==========================================================================
   Shared UI context passed from the shell to every page.
   ========================================================================== */

export type UIContext = {
  state: Obj;
  config: Obj;
  capabilities: Obj;
  deviceConfig: Obj;
  isFresh: boolean;
  kind: string;
  /** True while any mutating action (or firmware maintenance) is running. */
  blocked: boolean;
  pending: boolean;
  active: number;
  baseURL: string;
  statusGood: boolean;
  /**
   * Runs one mutating action under the global lock. `success` is toasted on
   * success ('' = silent); `label` is shown in the top bar while running.
   */
  run: (action: () => Promise<unknown>, success?: string, label?: string) => Promise<boolean>;
  reload: () => Promise<void>;
  readConfig: () => Promise<Obj>;
  saveHost: (patch: Obj) => Promise<boolean>;
  saveDevice: (patch: Obj) => Promise<boolean>;
  action: (path: string, body?: unknown, success?: string, label?: string) => void;
  setError: (s: string) => void;
  onStop: () => void;
  /** Label of the action currently holding the lock ('' when idle). */
  busyLabel?: string;
};

export type Notify = (kind: 'ok' | 'bad', text: string) => void;

export async function copyText(value: string) {
  if (typeof navigator !== 'undefined' && navigator.clipboard && window.isSecureContext !== false) {
    try {
      await navigator.clipboard.writeText(value);
      return;
    } catch {
      // Fallback to execCommand when clipboard API fails (e.g. unfocused document).
    }
  }
  if (typeof document === 'undefined') throw new Error('复制失败，请手动选中复制。');
  const area = document.createElement('textarea');
  area.value = value;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  document.body.appendChild(area);
  area.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  } finally {
    document.body.removeChild(area);
  }
  if (!ok) throw new Error('复制失败，请手动选中复制。');
}

/* ==========================================================================
   Icons (24px grid, stroke based)
   ========================================================================== */

const ICON_PATHS: Record<string, string> = {
  dashboard: 'M3 3h8v8H3zM13 3h8v5h-8zM13 10h8v11h-8zM3 13h8v8H3z',
  home: 'M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6h-6v6H4a1 1 0 0 1-1-1z',
  chat: 'M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z',
  plug: 'M9 2v6M15 2v6M6 8h12v4a6 6 0 0 1-12 0zM12 18v4',
  route: 'M6 3v12M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM18 9a9 9 0 0 1-9 9',
  layers: 'M12 2 2 7l10 5 10-5-10-5zM2 17l10 5 10-5M2 12l10 5 10-5',
  chart: 'M3 3v18h18M7 14l4-4 4 3 5-6',
  cpu: 'M6 6h12v12H6zM9 9h6v6H9zM9 1v5M15 1v5M9 18v5M15 18v5M1 9h5M1 15h5M18 9h5M18 15h5',
  settings:
    'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z',
  wifi: 'M5 12.55a11 11 0 0 1 14.08 0M1.42 9a16 16 0 0 1 21.16 0M8.53 16.11a6 6 0 0 1 6.95 0M12 20h.01',
  usb: 'M10 7v4m4-4v4M6 11h12v2a6 6 0 0 1-12 0v-2m6 8v3',
  shield: 'M12 2l7 4v6c0 5-3.5 9-7 10-3.5-1-7-5-7-10V6l7-4z',
  lock: 'M5 11h14v10H5zM8 11V7a4 4 0 0 1 8 0v4',
  bolt: 'M13 2 3 14h9l-1 8 10-12h-9l1-8z',
  play: 'M6 4l14 8-14 8z',
  pause: 'M6 4h4v16H6zM14 4h4v16h-4z',
  stop: 'M6 6h12v12H6z',
  sun: 'M12 1v2M12 21v2M4.22 4.22l1.42 1.42M18.36 18.36l1.42 1.42M1 12h2M21 12h2M4.22 19.78l1.42-1.42M18.36 5.64l1.42-1.42M12 7a5 5 0 1 0 0 10 5 5 0 0 0 0-10z',
  moon: 'M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z',
  palette: 'M12 22a10 10 0 1 1 10-10c0 2.8-2.2 4-4 4h-2a2 2 0 0 0-1.4 3.4A1.6 1.6 0 0 1 12 22zM7.5 11.5h.01M10.5 7.5h.01M15.5 7.5h.01M17.5 11.5h.01',
  plus: 'M12 5v14M5 12h14',
  minus: 'M5 12h14',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM21 21l-4.35-4.35',
  sliders: 'M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6',
  eye: 'M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8zM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  'eye-off': 'M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24M1 1l22 22',
  copy: 'M9 8h11v13H9zM5 16H3V3h11v2',
  check: 'M5 12l4 4L19 6',
  close: 'M18 6 6 18M6 6l12 12',
  refresh: 'M20 7V3l-3 3a8 8 0 1 0 3 9M20 7h-5',
  trash: 'M3 6h18M8 6V4h8v2M6 6l1 14h10l1-14',
  edit: 'M4 20h4L19 9l-4-4L4 16zM14 6l4 4',
  upload: 'M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M17 8l-5-5-5 5M12 3v12',
  download: 'M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M7 10l5 5 5-5M12 15V3',
  terminal: 'M4 17l6-6-6-6M12 19h8',
  key: 'M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0 3 3L22 7l-3-3m-3.5 3.5L19 4',
  spark: 'M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z',
  arrow: 'M5 12h14m-6-6 6 6-6 6',
  'arrow-down': 'M12 5v14m-6-6 6 6 6-6',
  'arrow-up': 'M12 19V5m-6 6 6-6 6 6',
  'chevron-down': 'M6 9l6 6 6-6',
  'chevron-right': 'M9 6l6 6-6 6',
  pulse: 'M2 12h5l3-8 4 16 3-8h5',
  info: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 16v-5M12 8h.01',
  alert: 'M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0zM12 9v4M12 17h.01',
  'check-circle': 'M22 11.1V12a10 10 0 1 1-5.9-9.1M22 4 12 14l-3-3',
  'x-circle': 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM15 9l-6 6M9 9l6 6',
  clock: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 6v6l4 2',
  globe: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM2 12h20M12 2a15 15 0 0 1 0 20M12 2a15 15 0 0 0 0 20',
  server: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h.01M7 17h.01',
  logs: 'M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01',
  power: 'M18.4 6.6a9 9 0 1 1-12.8 0M12 2v10',
  send: 'M22 2 11 13M22 2l-7 20-4-9-9-4z',
  user: 'M20 21a8 8 0 0 0-16 0M12 13a5 5 0 1 0 0-10 5 5 0 0 0 0 10z',
  robot: 'M5 9h14v11H5zM12 3v6M9 14h.01M15 14h.01M2 13v3M22 13v3',
  history: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5M12 7v5l3 2',
  filter: 'M22 3H2l8 9.5V19l4 2v-8.5z',
  link: 'M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7',
  external: 'M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6M15 3h6v6M10 14 21 3',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  menu: 'M3 6h18M3 12h18M3 18h18',
  gauge: 'M12 14l4-4M3.3 19a10 10 0 1 1 17.4 0',
  memory: 'M4 6h16v12H4zM8 10v4M12 10v4M16 10v4M4 18v3M20 18v3M9 18v3M15 18v3',
  thermometer: 'M14 14.8V4a2 2 0 0 0-4 0v10.8a4 4 0 1 0 4 0z',
  coin: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM15 9.5c-.5-1-1.6-1.5-3-1.5-1.7 0-3 .9-3 2s1 1.7 3 2 3 .9 3 2-1.3 2-3 2c-1.4 0-2.5-.5-3-1.5M12 6v2M12 16v2',
  token: 'M4 7h16M4 12h10M4 17h7',
  flash: 'M4 4h16v16H4zM9 9l2 3-2 3M13 15h3',
};

export function V2Icon({ name = 'dashboard', size = 17, className }: { name?: string; size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <path d={ICON_PATHS[name] || ICON_PATHS.dashboard} />
    </svg>
  );
}

/* ==========================================================================
   Atoms
   ========================================================================== */

export type BadgeTone = 'neutral' | 'ok' | 'warn' | 'bad' | 'accent';

export function Badge({ tone = 'neutral', dot = false, children, title }: { tone?: BadgeTone; dot?: boolean; children: React.ReactNode; title?: string }) {
  return (
    <span className={`u2-badge ${tone === 'neutral' ? '' : tone}`} title={title}>
      {dot && <span className={`u2-dot ${tone === 'neutral' ? '' : tone}`} />}
      {children}
    </span>
  );
}

export function StatusDot({ tone = 'neutral', pulse = false, label }: { tone?: BadgeTone; pulse?: boolean; label?: string }) {
  return (
    <span
      className={`u2-dot ${tone === 'neutral' ? '' : tone} ${pulse ? 'pulse' : ''}`}
      role={label ? 'img' : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
    />
  );
}

export function Spinner({ label }: { label?: string }) {
  return <span className="u2-spinner" role={label ? 'status' : undefined} aria-label={label} />;
}

export function ToggleSwitch({
  checked,
  disabled = false,
  label,
  ariaLabel,
  onChange,
}: {
  checked: boolean;
  disabled?: boolean;
  label?: React.ReactNode;
  ariaLabel?: string;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="u2-switch">
      <input
        type="checkbox"
        role="switch"
        aria-label={ariaLabel || (typeof label === 'string' ? label : undefined)}
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
      {label && <span>{label}</span>}
    </label>
  );
}

/** Compact segmented control for filters / view modes (not page sections). */
export function Segmented<T extends string>({
  options,
  value,
  onChange,
  ariaLabel,
  disabled = false,
}: {
  options: { id: T; label: string }[];
  value: T;
  onChange: (id: T) => void;
  ariaLabel?: string;
  disabled?: boolean;
}) {
  return (
    <div className="u2-segmented" role="radiogroup" aria-label={ariaLabel}>
      {options.map((opt) => (
        <button
          key={opt.id}
          type="button"
          role="radio"
          aria-checked={value === opt.id}
          className={value === opt.id ? 'active' : ''}
          disabled={disabled}
          onClick={() => onChange(opt.id)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  );
}

/** Underlined tabs for switching between sections of a page. */
export function Tabs<T extends string>({
  options,
  value,
  onChange,
  ariaLabel,
}: {
  options: { id: T; label: string; icon?: string; badge?: React.ReactNode }[];
  value: T;
  onChange: (id: T) => void;
  ariaLabel?: string;
}) {
  const refs = useRef<(HTMLButtonElement | null)[]>([]);
  const onKey = (e: React.KeyboardEvent, idx: number) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
    e.preventDefault();
    const next = (idx + (e.key === 'ArrowRight' ? 1 : -1) + options.length) % options.length;
    onChange(options[next].id);
    refs.current[next]?.focus();
  };
  return (
    <div className="u2-tabs" role="tablist" aria-label={ariaLabel}>
      {options.map((opt, idx) => (
        <button
          key={opt.id}
          ref={(el) => {
            refs.current[idx] = el;
          }}
          type="button"
          role="tab"
          id={`tab-${opt.id}`}
          aria-selected={value === opt.id}
          tabIndex={value === opt.id ? 0 : -1}
          className="u2-tab"
          onClick={() => onChange(opt.id)}
          onKeyDown={(e) => onKey(e, idx)}
        >
          {opt.icon && <V2Icon name={opt.icon} size={15} />}
          {opt.label}
          {opt.badge}
        </button>
      ))}
    </div>
  );
}

/* ==========================================================================
   Layout molecules
   ========================================================================== */

export function PageHeader({ title, subtitle, actions }: { title: React.ReactNode; subtitle?: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <header className="u2-page-head">
      <div>
        <h1>{title}</h1>
        {subtitle && <p>{subtitle}</p>}
      </div>
      {actions && <div className="u2-page-actions">{actions}</div>}
    </header>
  );
}

export function Card({
  title,
  sub,
  icon,
  actions,
  footer,
  tone,
  variant,
  className = '',
  children,
  ariaLabel,
}: {
  title?: React.ReactNode;
  sub?: React.ReactNode;
  icon?: string;
  actions?: React.ReactNode;
  footer?: React.ReactNode;
  tone?: 'ok' | 'warn' | 'bad' | 'accent';
  variant?: 'flush' | 'inset';
  className?: string;
  children?: React.ReactNode;
  ariaLabel?: string;
}) {
  return (
    <section className={`u2-card ${variant || ''} ${tone ? `tone-${tone}` : ''} ${className}`.trim()} aria-label={ariaLabel}>
      {(title || actions) && (
        <div className="u2-card-head">
          <div className="u2-card-heading">
            {icon && (
              <span className="u2-card-icon">
                <V2Icon name={icon} size={18} />
              </span>
            )}
            <div style={{ minWidth: 0 }}>
              {title && <h2 className="u2-card-title">{title}</h2>}
              {sub && <p className="u2-card-sub">{sub}</p>}
            </div>
          </div>
          {actions && <div className="u2-card-actions">{actions}</div>}
        </div>
      )}
      {children}
      {footer && <div className="u2-card-foot">{footer}</div>}
    </section>
  );
}

export function Stat({
  label,
  value,
  unit,
  sub,
  icon,
  children,
}: {
  label: React.ReactNode;
  value: React.ReactNode;
  unit?: string;
  sub?: React.ReactNode;
  icon?: string;
  children?: React.ReactNode;
}) {
  return (
    <div className="u2-stat">
      <div className="u2-stat-label">
        <span>{label}</span>
        {icon && <V2Icon name={icon} size={16} />}
      </div>
      <div className="u2-stat-value">
        {value}
        {unit && <small>{unit}</small>}
      </div>
      {sub && <div className="u2-stat-sub">{sub}</div>}
      {children}
    </div>
  );
}

export function KV({ label, value, mono = false }: { label: React.ReactNode; value: React.ReactNode; mono?: boolean }) {
  return (
    <div className="u2-kv">
      <span>{label}</span>
      <strong className={mono ? 'mono' : undefined}>{value}</strong>
    </div>
  );
}

export function KVRow({ label, value, mono = false }: { label: React.ReactNode; value: React.ReactNode; mono?: boolean }) {
  return (
    <div className="u2-kv-row">
      <span>{label}</span>
      <span className={mono ? 'mono' : undefined}>{value}</span>
    </div>
  );
}

export function EmptyState({
  icon = 'info',
  title,
  text,
  action,
  compact = false,
}: {
  icon?: string;
  title?: React.ReactNode;
  text?: React.ReactNode;
  action?: React.ReactNode;
  compact?: boolean;
}) {
  return (
    <div className="u2-empty" style={compact ? { minHeight: 0, padding: '18px 14px' } : undefined}>
      {!compact && (
        <span className="u2-empty-icon">
          <V2Icon name={icon} size={20} />
        </span>
      )}
      {title && <div className="u2-empty-title">{title}</div>}
      {text && <div className="u2-empty-text">{text}</div>}
      {action && <div className="row wrap" style={{ justifyContent: 'center', marginTop: 4 }}>{action}</div>}
    </div>
  );
}

const BANNER_ICON: Record<string, string> = { ok: 'check-circle', warn: 'alert', bad: 'x-circle', accent: 'info' };

export function Banner({
  tone = 'accent',
  title,
  children,
  actions,
  icon,
  role,
}: {
  tone?: 'ok' | 'warn' | 'bad' | 'accent';
  title?: React.ReactNode;
  children?: React.ReactNode;
  actions?: React.ReactNode;
  icon?: string;
  role?: 'alert' | 'status';
}) {
  return (
    <div className={`u2-banner ${tone}`} role={role || (tone === 'bad' ? 'alert' : 'status')}>
      <div className="u2-banner-body">
        <span className="u2-banner-icon">
          <V2Icon name={icon || BANNER_ICON[tone]} size={18} />
        </span>
        <div style={{ minWidth: 0 }}>
          {title && <div className="u2-banner-title">{title}</div>}
          {children && <div className={title ? 'u2-banner-text' : undefined}>{children}</div>}
        </div>
      </div>
      {actions && <div className="u2-banner-actions">{actions}</div>}
    </div>
  );
}

export function Field({
  label,
  hint,
  error,
  children,
  htmlFor,
  aside,
}: {
  label?: React.ReactNode;
  hint?: React.ReactNode;
  error?: React.ReactNode;
  children: React.ReactNode;
  htmlFor?: string;
  aside?: React.ReactNode;
}) {
  return (
    <div className="u2-field">
      {(label || aside) && (
        <label htmlFor={htmlFor}>
          <span>{label}</span>
          {aside}
        </label>
      )}
      {children}
      {error ? <span className="u2-field-error">{error}</span> : hint ? <span className="u2-hint">{hint}</span> : null}
    </div>
  );
}

export function Meter({
  label,
  value,
  percent,
  tone,
}: {
  label: React.ReactNode;
  value: React.ReactNode;
  percent: number | null;
  tone?: 'ok' | 'warn' | 'bad';
}) {
  const pct = percent === null ? 0 : Math.max(0, Math.min(100, percent));
  const autoTone = tone || (pct >= 90 ? 'bad' : pct >= 75 ? 'warn' : undefined);
  return (
    <div className="u2-meter">
      <div className="u2-meter-head">
        <span>{label}</span>
        <strong>{value}</strong>
      </div>
      <div className="u2-bar-track" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent === null ? undefined : Math.round(pct)}>
        <div className={`u2-bar-fill ${autoTone || ''}`} style={{ width: `${pct.toFixed(1)}%` }} />
      </div>
    </div>
  );
}

export function ProgressBar({ value, indeterminate = false, label }: { value: number; indeterminate?: boolean; label?: string }) {
  const pct = Math.max(0, Math.min(100, value));
  return (
    <div
      className={`u2-progress ${indeterminate ? 'indeterminate' : ''}`}
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={indeterminate ? undefined : Math.round(pct)}
    >
      <div className="u2-progress-fill" style={{ width: `${pct}%` }} />
    </div>
  );
}

/** Four-bar signal indicator; RSSI in dBm. */
export function SignalBars({ rssi }: { rssi: unknown }) {
  const v = typeof rssi === 'number' ? rssi : Number(rssi);
  const level = !Number.isFinite(v) ? 0 : v >= -55 ? 4 : v >= -65 ? 3 : v >= -75 ? 2 : 1;
  return (
    <span className={`u2-signal ${level <= 1 ? 'weak' : ''}`} role="img" aria-label={Number.isFinite(v) ? `信号 ${v} dBm` : '信号未知'} title={Number.isFinite(v) ? `${v} dBm` : '未知'}>
      {[1, 2, 3, 4].map((i) => (
        <i key={i} className={i <= level ? 'on' : ''} />
      ))}
    </span>
  );
}

export function Stepper({ steps, current }: { steps: string[]; current: number }) {
  return (
    <ol className="u2-stepper" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
      {steps.map((s, i) => (
        <React.Fragment key={s}>
          {i > 0 && <li className="u2-step-sep" aria-hidden="true" />}
          <li className={`u2-step ${i < current ? 'done' : i === current ? 'current' : ''}`} aria-current={i === current ? 'step' : undefined}>
            <span className="u2-step-num">{i < current ? <V2Icon name="check" size={13} /> : i + 1}</span>
            {s}
          </li>
        </React.Fragment>
      ))}
    </ol>
  );
}

export function CopyButton({ value, label = '复制', notify, size = 'sm', iconOnly = false }: { value: string; label?: string; notify?: Notify; size?: 'sm' | 'md'; iconOnly?: boolean }) {
  const [done, setDone] = useState(false);
  useEffect(() => {
    if (!done) return;
    const t = setTimeout(() => setDone(false), 1500);
    return () => clearTimeout(t);
  }, [done]);
  return (
    <button
      type="button"
      className={`u2-btn ghost ${size === 'sm' ? 'sm' : ''} ${iconOnly ? 'icon-only' : ''}`}
      aria-label={iconOnly ? label : undefined}
      title={label}
      disabled={!value}
      onClick={() =>
        void copyText(value)
          .then(() => {
            setDone(true);
            notify?.('ok', '已复制到剪贴板');
          })
          .catch((e) => notify?.('bad', e instanceof Error ? e.message : String(e)))
      }
    >
      <V2Icon name={done ? 'check' : 'copy'} size={14} />
      {!iconOnly && (done ? '已复制' : label)}
    </button>
  );
}

/* ==========================================================================
   Overlays
   ========================================================================== */

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
const activeOverlayStack: symbol[] = [];

/** Moves focus into an overlay, traps Tab, closes topmost overlay on Escape, restores focus. */
function useOverlayFocus(open: boolean, onClose: () => void) {
  const ref = useRef<HTMLDivElement | null>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    if (!open) return;
    const token = Symbol('overlay');
    activeOverlayStack.push(token);
    const previous = document.activeElement as HTMLElement | null;
    const node = ref.current;
    const first = node?.querySelector<HTMLElement>('[data-autofocus]') || node?.querySelector<HTMLElement>(FOCUSABLE);
    first?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (activeOverlayStack[activeOverlayStack.length - 1] !== token) return;
      if (e.key === 'Escape') {
        e.stopPropagation();
        closeRef.current();
        return;
      }
      if (e.key !== 'Tab' || !node) return;
      const items = Array.from(node.querySelectorAll<HTMLElement>(FOCUSABLE));
      if (!items.length) return;
      const firstEl = items[0];
      const lastEl = items[items.length - 1];
      if (e.shiftKey && document.activeElement === firstEl) {
        e.preventDefault();
        lastEl.focus();
      } else if (!e.shiftKey && document.activeElement === lastEl) {
        e.preventDefault();
        firstEl.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
      const idx = activeOverlayStack.lastIndexOf(token);
      if (idx >= 0) activeOverlayStack.splice(idx, 1);
      previous?.focus?.();
    };
  }, [open]);
  return ref;
}

export function Drawer({
  open,
  title,
  subtitle,
  onClose,
  footer,
  children,
  width,
}: {
  open: boolean;
  title: string;
  subtitle?: string;
  onClose: () => void;
  footer?: React.ReactNode;
  children: React.ReactNode;
  width?: number;
}) {
  const ref = useOverlayFocus(open, onClose);
  const titleId = useId();
  if (!open) return null;
  return (
    <div
      className="u2-drawer-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="u2-drawer" role="dialog" aria-modal="true" aria-labelledby={titleId} ref={ref} style={width ? { width: `min(${width}px, 100vw)` } : undefined}>
        <div className="u2-drawer-head">
          <div style={{ minWidth: 0 }}>
            <h2 id={titleId}>{title}</h2>
            {subtitle && <p>{subtitle}</p>}
          </div>
          <button type="button" className="u2-btn ghost icon-only" aria-label="关闭面板" onClick={onClose}>
            <V2Icon name="close" />
          </button>
        </div>
        <div className="u2-drawer-body">{children}</div>
        {footer && <div className="u2-drawer-foot">{footer}</div>}
      </div>
    </div>
  );
}

export function Modal({
  open,
  title,
  icon,
  children,
  actions,
  onClose,
}: {
  open: boolean;
  title: React.ReactNode;
  icon?: React.ReactNode;
  children?: React.ReactNode;
  actions?: React.ReactNode;
  onClose: () => void;
}) {
  const ref = useOverlayFocus(open, onClose);
  const titleId = useId();
  if (!open) return null;
  return (
    <div
      className="u2-modal-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="u2-modal" role="alertdialog" aria-modal="true" aria-labelledby={titleId} ref={ref}>
        <h2 className="u2-modal-title" id={titleId}>
          {icon}
          {title}
        </h2>
        {children}
        {actions && <div className="u2-modal-actions">{actions}</div>}
      </div>
    </div>
  );
}

export type ConfirmOptions = {
  title: string;
  message?: React.ReactNode;
  confirmText?: string;
  cancelText?: string;
  tone?: 'danger' | 'primary';
};

type ConfirmFn = (options: ConfirmOptions) => Promise<boolean>;

const fallbackConfirm: ConfirmFn = async (o) => {
  if (typeof window === 'undefined' || typeof window.confirm !== 'function') return false;
  return window.confirm(typeof o.message === 'string' ? `${o.title}\n\n${o.message}` : o.title);
};

const ConfirmContext = createContext<ConfirmFn>(fallbackConfirm);

/** Styled replacement for window.confirm. Use: `if (await confirm({...})) …` */
export function useConfirm(): ConfirmFn {
  return useContext(ConfirmContext);
}

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const [request, setRequest] = useState<(ConfirmOptions & { resolve: (v: boolean) => void }) | null>(null);
  const confirm = useCallback<ConfirmFn>(
    (options) =>
      new Promise<boolean>((resolve) => {
        setRequest((prev) => {
          prev?.resolve(false);
          return { ...options, resolve };
        });
      }),
    [],
  );
  const settle = useCallback((value: boolean) => {
    setRequest((prev) => {
      prev?.resolve(value);
      return null;
    });
  }, []);
  useEffect(() => {
    const onHash = () => settle(false);
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, [settle]);
  const danger = request?.tone === 'danger';
  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Modal
        open={Boolean(request)}
        title={request?.title || ''}
        icon={danger ? <span className="text-bad"><V2Icon name="alert" size={20} /></span> : undefined}
        onClose={() => settle(false)}
        actions={
          <>
            <button type="button" className="u2-btn" onClick={() => settle(false)}>
              {request?.cancelText || '取消'}
            </button>
            <button type="button" data-autofocus className={`u2-btn ${danger ? 'danger solid' : 'primary'}`} onClick={() => settle(true)}>
              {request?.confirmText || '确认'}
            </button>
          </>
        }
      >
        {request?.message && <div className="u2-modal-text">{request.message}</div>}
      </Modal>
    </ConfirmContext.Provider>
  );
}

/** Popover open state that closes on outside click, Escape, and route changes. */
export function usePopover(closeKey?: string) {
  const [open, setOpen] = useState(false);
  const anchorRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    setOpen(false);
  }, [closeKey]);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: Event) => {
      if (anchorRef.current && !anchorRef.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('pointerdown', onDown, true);
    document.addEventListener('mousedown', onDown, true);
    window.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('pointerdown', onDown, true);
      document.removeEventListener('mousedown', onDown, true);
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);
  return { open, setOpen, anchorRef };
}

/* ==========================================================================
   Charts
   ========================================================================== */

export type ChartSeries = {
  id: string;
  label: string;
  /** Any CSS colour, including theme tokens such as 'var(--chart-1)'. */
  color: string;
  values: (number | null)[];
};

function compactNumber(val: number): string {
  const abs = Math.abs(val);
  if (abs >= 1_000_000) return `${(val / 1_000_000).toFixed(1)}M`;
  if (abs >= 1000) return `${(val / 1000).toFixed(1)}K`;
  return fmt(val, val % 1 === 0 ? 0 : 1);
}

export function AreaChart({
  series,
  labels,
  unit = '',
  emptyText = '暂无样本数据，发起请求或连接设备后自动绘制。',
  emptyAction,
  height = 200,
  legendMode = 'last',
  formatValue,
}: {
  series: ChartSeries[];
  labels?: string[];
  unit?: string;
  emptyText?: string;
  emptyAction?: React.ReactNode;
  height?: number;
  legendMode?: 'last' | 'sum';
  formatValue?: (v: number) => string;
}) {
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '');
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const [measuredW, setMeasuredW] = useState(640);
  const [hover, setHover] = useState<number | null>(null);

  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const sync = () => {
      const w = Math.round(el.getBoundingClientRect().width);
      if (w >= 240) setMeasuredW(w);
    };
    sync();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(sync);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const chartW = Math.max(360, measuredW);
  const flat = series.flatMap((s) => s.values).filter((v): v is number => v !== null && Number.isFinite(v));
  const maxVal = Math.max(1, ...flat);
  const minVal = Math.min(0, ...flat);
  const span = maxVal - minVal || 1;
  const rawCount = Math.max(0, ...series.map((s) => s.values.length));
  const count = Math.max(1, rawCount);

  const left = 48;
  const right = chartW - 14;
  const top = 12;
  const bottom = height - 26;
  const plotW = Math.max(1, right - left);
  const plotH = bottom - top;

  const coordX = (i: number) => (count <= 1 ? left + plotW / 2 : left + (i / (count - 1)) * plotW);
  const coordY = (v: number) => bottom - ((Math.min(maxVal, Math.max(minVal, v)) - minVal) / span) * plotH;

  const buildPaths = (values: (number | null)[]) => {
    const lineSegments: string[] = [];
    const areaSegments: string[] = [];
    const singlePoints: [number, number][] = [];
    let pts: [number, number][] = [];
    const flush = () => {
      if (!pts.length) return;
      if (pts.length === 1) {
        singlePoints.push(pts[0]);
      } else {
        const line = pts.map(([x, y], idx) => `${idx === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
        lineSegments.push(line);
        areaSegments.push(`${line} L${pts[pts.length - 1][0].toFixed(1)},${bottom.toFixed(1)} L${pts[0][0].toFixed(1)},${bottom.toFixed(1)} Z`);
      }
      pts = [];
    };
    values.forEach((v, i) => {
      if (v === null || !Number.isFinite(v)) {
        flush();
        return;
      }
      pts.push([coordX(i), coordY(v)]);
    });
    flush();
    return { line: lineSegments.join(' '), area: areaSegments.join(' '), dots: singlePoints };
  };

  const singleBucket = count <= 1 && (labels?.length ?? 0) <= 1;
  const firstLabel = labels?.[0] || '较早';
  const midLabel = labels && labels.length > 2 ? labels[Math.floor(labels.length / 2)] : '';
  const lastLabel = singleBucket ? '' : labels?.at(-1) || '最新';

  const onMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    if (count <= 1) {
      setHover(0);
      return;
    }
    const x = ((e.clientX - rect.left) / rect.width) * chartW;
    const idx = Math.round(((x - left) / plotW) * (count - 1));
    setHover(idx >= 0 && idx < count ? idx : null);
  };

  return (
    <div className="u2-chart-wrap" ref={wrapRef}>
      <div className="u2-chart-legend">
        {series.map((s) => {
          const valid = s.values.filter((v): v is number => v !== null && Number.isFinite(v));
          const shown = hover !== null ? s.values[hover] : legendMode === 'sum' ? valid.reduce((a, b) => a + b, 0) : valid.at(-1);
          const rendered =
            shown !== undefined && shown !== null
              ? `${formatValue ? formatValue(shown) : fmt(shown, shown % 1 === 0 ? 0 : 1)} ${unit}`.trim()
              : '—';
          return (
            <span className="u2-chart-legend-item" key={s.id}>
              <span className="u2-chart-swatch" style={{ background: s.color }} />
              <span>{s.label}</span>
              <strong className="mono">{rendered}</strong>
            </span>
          );
        })}
        {hover !== null && labels?.[hover] ? (
          <span className="muted mono ml-auto">{labels[hover]}</span>
        ) : legendMode === 'sum' && flat.length > 0 ? (
          <span className="muted ml-auto">当前区间累计</span>
        ) : null}
      </div>

      {!flat.length ? (
        <div className="u2-chart-empty" style={{ height }}>
          <V2Icon name="pulse" size={22} />
          <span>{emptyText}</span>
          {emptyAction}
        </div>
      ) : (
        <svg
          viewBox={`0 0 ${chartW} ${height}`}
          width="100%"
          height={height}
          role="img"
          aria-label={series.map((s) => s.label).join(' / ')}
          onMouseMove={onMove}
          onMouseLeave={() => setHover(null)}
        >
          <defs>
            {series.map((s) => (
              <linearGradient key={s.id} id={`u2-grad-${uid}-${s.id}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" style={{ stopColor: s.color, stopOpacity: 0.26 }} />
                <stop offset="100%" style={{ stopColor: s.color, stopOpacity: 0 }} />
              </linearGradient>
            ))}
          </defs>
          {[0, 0.5, 1].map((t) => {
            const y = bottom - t * plotH;
            const val = minVal + t * span;
            return (
              <g key={t}>
                <line x1={left} x2={right} y1={y} y2={y} style={{ stroke: 'var(--grid-line)' }} strokeDasharray={t === 0 ? undefined : '3 4'} />
                <text x={left - 8} y={y + 4} textAnchor="end" style={{ fill: 'var(--text-muted)' }} fontSize="11" className="mono">
                  {compactNumber(val)}
                </text>
              </g>
            );
          })}
          {series.map((s) => {
            const { line, area, dots } = buildPaths(s.values);
            return (
              <g key={s.id}>
                {area && <path d={area} fill={`url(#u2-grad-${uid}-${s.id})`} />}
                {line && <path d={line} fill="none" style={{ stroke: s.color }} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />}
                {dots.map(([cx, cy], idx) => (
                  <circle key={idx} cx={cx} cy={cy} r="4" style={{ fill: s.color, stroke: 'var(--bg-card)' }} strokeWidth="1.5" />
                ))}
              </g>
            );
          })}
          {hover !== null && (
            <g>
              <line x1={coordX(hover)} x2={coordX(hover)} y1={top} y2={bottom} style={{ stroke: 'var(--border-strong)' }} />
              {series.map((s) => {
                const v = s.values[hover];
                return v !== null && v !== undefined && Number.isFinite(v) ? (
                  <circle key={s.id} cx={coordX(hover)} cy={coordY(v)} r="3.5" style={{ fill: 'var(--bg-card)', stroke: s.color }} strokeWidth="2" />
                ) : null;
              })}
            </g>
          )}
          <text x={singleBucket ? left + plotW / 2 : left} y={height - 6} textAnchor={singleBucket ? 'middle' : 'start'} style={{ fill: 'var(--text-muted)' }} fontSize="11" className="mono">
            {firstLabel}
          </text>
          {midLabel && (
            <text x={(left + right) / 2} y={height - 6} textAnchor="middle" style={{ fill: 'var(--text-muted)' }} fontSize="11" className="mono">
              {midLabel}
            </text>
          )}
          {lastLabel && (
            <text x={right} y={height - 6} textAnchor="end" style={{ fill: 'var(--text-muted)' }} fontSize="11" className="mono">
              {lastLabel}
            </text>
          )}
        </svg>
      )}
    </div>
  );
}

export type RankItem = {
  key: string;
  label: string;
  sub?: string;
  value: number;
  formatted: string;
  color?: string;
};

export function RankBars({ items, emptyText = '当前区间暂无记录。' }: { items: RankItem[]; emptyText?: string }) {
  if (!items.length) {
    return (
      <div className="u2-chart-empty" style={{ height: 180 }}>
        <span>{emptyText}</span>
      </div>
    );
  }
  const peak = Math.max(1, ...items.map((item) => item.value));
  return (
    <div className="u2-rank-list">
      {items.map((item) => {
        const pct = Math.max(3, Math.min(100, (item.value / peak) * 100));
        return (
          <div className="u2-rank-item" key={item.key}>
            <div className="u2-rank-row">
              <span className="u2-rank-name mono" title={item.label}>
                {item.label}
              </span>
              <span className="mono secondary text-sm">{item.formatted}</span>
            </div>
            <div className="u2-bar-track">
              <div className="u2-bar-fill" style={{ width: `${pct.toFixed(1)}%`, background: item.color }} />
            </div>
            {item.sub && <span className="u2-hint">{item.sub}</span>}
          </div>
        );
      })}
    </div>
  );
}
