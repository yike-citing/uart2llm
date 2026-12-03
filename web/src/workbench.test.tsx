import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import { formatMicrosCost, formatSingleCost } from './aggregation';
import { SwitchboardWorkspace } from './switchboard';
import { ProvidersWorkbench } from './providers-workbench';
import { UsageWorkbench } from './usage-workbench';
import { SessionsWorkbench } from './sessions-workbench';
import { SystemWorkbench } from './system-workbench';
import type { UIContext } from './pages';

const stubUI: UIContext = {
  state: {
    connected: true,
    paired: true,
    connection: { port: 'COM4' },
    device: {
      transport: 'usb_serial_jtag_validation',
      session: 7,
      memory: { psram_free: 8388608 },
      network: { connected: true, active_uplink: 'wifi', ssid: 'lab-wifi', address: '192.168.1.50' },
    },
    llm: { active: 0, paused: false },
  },
  config: {
    revision: 3,
    effective_listeners: { api_listen: 'localhost:8765', admin_listen: 'localhost:8766' },
    host: { pool_enabled: true, max_concurrent: 8, queue_timeout_seconds: 15 },
    device: { effective: {} },
  },
  capabilities: { device: { multi_target: true } },
  deviceConfig: {},
  isFresh: true,
  kind: 'USB',
  blocked: false,
  pending: false,
  active: 0,
  baseURL: 'http://localhost:8765/v1',
  statusGood: true,
  run: vi.fn(async () => true),
  reload: vi.fn(async () => {}),
  readConfig: vi.fn(async () => ({})),
  saveHost: vi.fn(async () => true),
  saveDevice: vi.fn(async () => true),
  action: vi.fn(),
  setError: vi.fn(),
  onStop: vi.fn(),
};

describe('M4 CC-Switch 5-workspace workbench', () => {
  it('formats USD and CNY micro costs cleanly', () => {
    expect(formatSingleCost(6495, 'USD')).toBe('$0.0065');
    expect(formatSingleCost(250000, 'CNY')).toBe('¥0.250');
    expect(formatMicrosCost({ USD: 12000, CNY: 50000 })).toBe('$0.012 + ¥0.050');
    expect(formatMicrosCost({})).toBe('—');
  });

  it('renders Switchboard, Providers, Usage, Sessions and System workspaces without throwing', () => {
    const sw = renderToStaticMarkup(<SwitchboardWorkspace ui={stubUI} onNavigate={() => {}} />);
    expect(sw).toContain('Live Switch');
    expect(sw).toContain('HTTP/2 + TLS');

    const pv = renderToStaticMarkup(<ProvidersWorkbench ui={stubUI} />);
    expect(pv).toContain('14 个内置预设');
    expect(pv).toContain('导入旧版单上游配置');

    const us = renderToStaticMarkup(<UsageWorkbench />);
    expect(us).toContain('用量与计费分析');
    expect(us).toContain('计费单价');

    const ss = renderToStaticMarkup(<SessionsWorkbench />);
    expect(ss).toContain('网关会话流');
    expect(ss).toContain('实时抓包调试');

    const sy = renderToStaticMarkup(<SystemWorkbench ui={stubUI} />);
    expect(sy).toContain('ESP32-S3 设备与网络');
    const gw = renderToStaticMarkup(<SystemWorkbench ui={stubUI} initialSub="gateway" />);
    expect(gw).toContain('固件已支持多目标白名单');
    expect(gw).toContain('HTTP/2 + Keep-Alive');
  });
});
