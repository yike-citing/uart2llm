import React, { useEffect } from 'react';
import { Obj, fmt } from './model';

export type UIContext = {
  state: Obj;
  config: Obj;
  capabilities: Obj;
  deviceConfig: Obj;
  isFresh: boolean;
  kind: string;
  blocked: boolean;
  pending: boolean;
  active: number;
  baseURL: string;
  statusGood: boolean;
  run: (action: () => Promise<unknown>, success?: string) => Promise<boolean>;
  reload: () => Promise<void>;
  readConfig: () => Promise<Obj>;
  saveHost: (patch: Obj) => Promise<boolean>;
  saveDevice: (patch: Obj) => Promise<boolean>;
  action: (path: string, body?: unknown, success?: string) => void;
  setError: (s: string) => void;
  onStop: () => void;
};

export async function copyText(value: string) {
  if (!navigator.clipboard) {
    throw new Error('当前浏览器环境不支持自动复制，请手动选择复制。');
  }
  await navigator.clipboard.writeText(value);
}

const ICON_PATHS: Record<string, string> = {
  dashboard: 'M3 3h8v8H3zM13 3h8v5h-8zM13 10h8v11h-8zM3 13h8v8H3z',
  route: 'M6 3v12M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM18 9a9 9 0 0 1-9 9',
  layers: 'M12 2L2 7l10 5 10-5-10-5zM2 17l10 5 10-5M2 12l10 5 10-5',
  chart: 'M3 3v18h18M7 14l4-4 4 3 5-6',
  cpu: 'M6 6h12v12H6zM9 1v5M15 1v5M9 18v5M15 18v5M1 9h5M1 15h5M18 9h5M18 15h5',
  wifi: 'M5 12.55a11 11 0 0 1 14.08 0M1.42 9a16 16 0 0 1 21.16 0M8.53 16.11a6 6 0 0 1 6.95 0M12 20h.01',
  usb: 'M10 7v4m4-4v4M6 11h12v2a6 6 0 0 1-12 0v-2m6 8v3',
  shield: 'M12 2l7 4v6c0 5-3.5 9-7 10-3.5-1-7-5-7-10V6l7-4z',
  bolt: 'M13 2L3 14h9l-1 8 10-12h-9l1-8z',
  play: 'M6 4l14 8-14 8z',
  pause: 'M6 4h4v16H6zM14 4h4v16h-4z',
  sun: 'M12 1v2M12 21v2M4.22 4.22l1.42 1.42M18.36 18.36l1.42 1.42M1 12h2M21 12h2M4.22 19.78l1.42-1.42M18.36 5.64l1.42-1.42M12 7a5 5 0 1 0 0 10 5 5 0 0 0 0-10z',
  moon: 'M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z',
  plus: 'M12 5v14M5 12h14',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM21 21l-4.35-4.35',
  sliders: 'M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6',
  eye: 'M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  copy: 'M9 8h11v13H9z M5 16H3V3h11v2',
  check: 'M5 12l4 4L19 6',
  close: 'M18 6L6 18M6 6l12 12',
  refresh: 'M20 7V3l-3 3a8 8 0 1 0 3 9M20 7h-5',
  trash: 'M3 6h18M8 6V4h8v2M6 6l1 14h10l1-14',
  upload: 'M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M17 8l-5-5-5 5M12 3v12',
  download: 'M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M7 10l5 5 5-5M12 15V3',
  terminal: 'M4 17l6-6-6-6M12 19h8',
  key: 'M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0l3 3L22 7l-3-3m-3.5 3.5L19 4',
  spark: 'M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z',
  arrow: 'M5 12h14m-6-6 6 6-6 6',
  pulse: 'M2 12h5l3-8 4 16 3-8h5',
};

export function V2Icon({ name = 'dashboard', size = 17 }: { name?: string; size?: number }) {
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
    >
      <path d={ICON_PATHS[name] || ICON_PATHS.dashboard} />
    </svg>
  );
}

export function Badge({
  tone = 'neutral',
  dot = false,
  children,
}: {
  tone?: 'neutral' | 'ok' | 'warn' | 'bad' | 'accent';
  dot?: boolean;
  children: React.ReactNode;
}) {
  return (
    <span className={`u2-badge ${tone === 'neutral' ? '' : tone}`}>
      {dot && <span className={`u2-dot ${tone === 'neutral' ? '' : tone}`} />}
      {children}
    </span>
  );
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
  label?: string;
  ariaLabel?: string;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="u2-switch">
      <input
        type="checkbox"
        aria-label={ariaLabel || label}
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
      {label && <span>{label}</span>}
    </label>
  );
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
  ariaLabel,
}: {
  options: { id: T; label: string }[];
  value: T;
  onChange: (id: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div className="u2-segmented" role="tablist" aria-label={ariaLabel}>
      {options.map((opt) => (
        <button
          key={opt.id}
          type="button"
          role="tab"
          aria-selected={value === opt.id}
          className={value === opt.id ? 'active' : ''}
          onClick={() => onChange(opt.id)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  );
}

export function Drawer({
  open,
  title,
  subtitle,
  onClose,
  footer,
  children,
}: {
  open: boolean;
  title: string;
  subtitle?: string;
  onClose: () => void;
  footer?: React.ReactNode;
  children: React.ReactNode;
}) {
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  return (
    <div
      className="u2-drawer-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={title}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="u2-drawer">
        <div className="u2-drawer-head">
          <div>
            <h2>{title}</h2>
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

export type ChartSeries = {
  id: string;
  label: string;
  color: string;
  values: (number | null)[];
};

export function AreaChart({
  series,
  labels,
  unit = '',
  emptyText = '暂无样本数据，发起请求或连接设备后自动绘制。',
  height = 200,
}: {
  series: ChartSeries[];
  labels?: string[];
  unit?: string;
  emptyText?: string;
  height?: number;
}) {
  const flat = series.flatMap((s) => s.values).filter((v): v is number => v !== null && Number.isFinite(v));
  const maxVal = Math.max(1, ...flat);
  const minVal = Math.min(0, ...flat);
  const span = maxVal - minVal || 1;
  const count = Math.max(2, ...series.map((s) => s.values.length));

  const left = 46;
  const right = 620;
  const top = 18;
  const bottom = height - 28;
  const plotW = right - left;
  const plotH = bottom - top;

  const coordX = (i: number) => left + (i / (count - 1)) * plotW;
  const coordY = (v: number) => bottom - ((Math.min(maxVal, Math.max(minVal, v)) - minVal) / span) * plotH;

  const buildPaths = (values: (number | null)[]) => {
    const lineSegments: string[] = [];
    const areaSegments: string[] = [];
    let currentPts: [number, number][] = [];

    const flush = () => {
      if (currentPts.length === 0) return;
      const line = currentPts.map(([x, y], idx) => `${idx === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
      lineSegments.push(line);
      if (currentPts.length >= 2) {
        const firstX = currentPts[0][0].toFixed(1);
        const lastX = currentPts[currentPts.length - 1][0].toFixed(1);
        areaSegments.push(`${line} L${lastX},${bottom.toFixed(1)} L${firstX},${bottom.toFixed(1)} Z`);
      }
      currentPts = [];
    };

    values.forEach((v, i) => {
      if (v === null || !Number.isFinite(v)) {
        flush();
        return;
      }
      currentPts.push([coordX(i), coordY(v)]);
    });
    flush();
    return { line: lineSegments.join(' '), area: areaSegments.join(' ') };
  };

  const firstLabel = labels?.[0] || '较早';
  const midLabel = labels && labels.length > 2 ? labels[Math.floor(labels.length / 2)] : '';
  const lastLabel = labels?.at(-1) || '最新';

  return (
    <div className="u2-chart-wrap">
      <div className="u2-chart-legend">
        {series.map((s) => {
          const valid = s.values.filter((v): v is number => v !== null && Number.isFinite(v));
          const last = valid.at(-1);
          return (
            <span className="u2-chart-legend-item" key={s.id}>
              <span className="u2-chart-swatch" style={{ background: s.color }} />
              <span>{s.label}</span>
              <strong className="mono">{last !== undefined ? `${fmt(last, last % 1 === 0 ? 0 : 1)} ${unit}`.trim() : '—'}</strong>
            </span>
          );
        })}
      </div>

      {!flat.length ? (
        <div className="u2-chart-empty">
          <V2Icon name="pulse" size={22} />
          <span>{emptyText}</span>
        </div>
      ) : (
        <svg viewBox={`0 0 640 ${height}`} width="100%" role="img" aria-label={series.map((s) => s.label).join(' / ')}>
          <defs>
            {series.map((s) => (
              <linearGradient key={s.id} id={`u2-grad-${s.id}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={s.color} stopOpacity="0.28" />
                <stop offset="100%" stopColor={s.color} stopOpacity="0.01" />
              </linearGradient>
            ))}
          </defs>
          {[0, 0.5, 1].map((t) => {
            const y = bottom - t * plotH;
            const val = minVal + t * span;
            return (
              <g key={t}>
                <line x1={left} x2={right} y1={y} y2={y} stroke="var(--grid-line)" strokeDasharray={t === 0 ? undefined : '4 4'} />
                <text x={left - 8} y={y + 4} textAnchor="end" fill="var(--text-muted)" fontSize="10.5" className="mono">
                  {val >= 1000 ? `${(val / 1000).toFixed(1)}K` : fmt(val, val % 1 === 0 ? 0 : 1)}
                </text>
              </g>
            );
          })}
          {series.map((s) => {
            const { line, area } = buildPaths(s.values);
            return (
              <g key={s.id}>
                {area && <path d={area} fill={`url(#u2-grad-${s.id})`} />}
                {line && <path d={line} fill="none" stroke={s.color} strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" />}
              </g>
            );
          })}
          <text x={left} y={height - 6} fill="var(--text-muted)" fontSize="10.5" className="mono">
            {firstLabel}
          </text>
          {midLabel && (
            <text x={(left + right) / 2} y={height - 6} textAnchor="middle" fill="var(--text-muted)" fontSize="10.5" className="mono">
              {midLabel}
            </text>
          )}
          <text x={right} y={height - 6} textAnchor="end" fill="var(--text-muted)" fontSize="10.5" className="mono">
            {lastLabel}
          </text>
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

export function RankBars({
  items,
  emptyText = '当前区间暂无记录。',
}: {
  items: RankItem[];
  emptyText?: string;
}) {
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
              <span className="mono" style={{ color: 'var(--text-secondary)', fontSize: 12 }}>
                {item.formatted}
              </span>
            </div>
            <div className="u2-bar-track">
              <div
                className="u2-bar-fill"
                style={{
                  width: `${pct.toFixed(1)}%`,
                  background: item.color || 'linear-gradient(90deg, var(--accent), var(--accent-indigo))',
                }}
              />
            </div>
            {item.sub && (
              <span className="u2-hint" style={{ fontSize: 11 }}>
                {item.sub}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}
