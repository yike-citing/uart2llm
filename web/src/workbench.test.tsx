import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import { formatMicrosCost, formatSingleCost } from './aggregation';
import { resolveHardwareTab, resolveV2Page } from './main';
import { Point } from './model';
import { buildLinkStatus, navTones } from './status';
import { THEMES, isThemeId, resolveTheme } from './theme';
import { V2Chat, groupThreads, matchPreset, PROMPT_PRESETS, relativeTime, trimContextMessages } from './v2-chat';
import { V2Clients, clientPendingChange } from './v2-clients';
import { V2Dashboard, serialSeries, setupSteps } from './v2-dashboard';
import { V2Hardware } from './v2-hardware';
import { parseFlashLines } from './v2-hardware-firmware';
import { changedKeys, dedupeScan } from './v2-hardware-network';
import { V2Observability, outcomeTone, pageLabel, validatePriceRule } from './v2-observability';
import { AreaChart, UIContext } from './v2-primitives';
import { V2Providers, countPendingChanges, mappingKey, stripLocalKeys } from './v2-providers';
import { V2Settings, hostDraftPatch } from './v2-settings';
import { NavRail, TopBar } from './v2-shell';

const sampledAt = new Date().toISOString();

const stubUI: UIContext = {
  state: {
    connected: true,
    paired: true,
    sampled_at: sampledAt,
    connection: { port: 'COM4', link: { session: 7 } },
    device: {
      transport: 'usb_serial_jtag_validation',
      session: 7,
      memory: { psram_free: 8388608, internal_free: 131072 },
      uart: { rx_bytes: 4096, tx_bytes: 2048, frame_errors: 0 },
      network: { connected: true, active_uplink: 'wifi', ssid: 'lab-wifi', address: '192.168.1.50', rssi_dbm: -48 },
    },
    llm: { active: 1, paused: false, requests: 12, total_tokens: 4500 },
  },
  config: {
    revision: 3,
    effective_listeners: { api_listen: 'localhost:8765', admin_listen: 'localhost:8766' },
    host: { pool_enabled: true, max_concurrent: 8, queue_timeout_seconds: 15, connect_timeout_seconds: 30, header_timeout_seconds: 120, idle_timeout_seconds: 120, api_listen: 'localhost:8765', admin_listen: 'localhost:8766' },
    device: { effective: {} },
  },
  capabilities: { device: { multi_target: true, firmware: 'v2-usb', flash_bytes: 16777216, psram_bytes: 8388608 } },
  deviceConfig: {},
  isFresh: true,
  kind: 'USB',
  blocked: false,
  pending: false,
  active: 1,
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

const noop = vi.fn();
const point = (down: number | null, up: number | null, cpu: number | null = null): Point => ({
  time: 1,
  sourceTime: 1,
  session: 7,
  sample: 1,
  tx: 0,
  rx: 0,
  down,
  up,
  memory: null,
  psram: null,
  cpu,
  temperature: null,
  requests: null,
});

const readyStatus = buildLinkStatus({ state: stubUI.state, isFresh: true, serviceConfigured: true, readyProtocols: ['openai'], maintenance: false });

describe('routing', () => {
  it('maps current and legacy hashes to the regrouped pages', () => {
    expect(resolveV2Page('')).toBe('dashboard');
    expect(resolveV2Page('#overview')).toBe('dashboard');
    expect(resolveV2Page('#playground')).toBe('chat');
    expect(resolveV2Page('#switchboard')).toBe('clients');
    expect(resolveV2Page('#usage')).toBe('observability');
    expect(resolveV2Page('#system')).toBe('hardware');
    expect(resolveV2Page('#firmware')).toBe('hardware');
    expect(resolveV2Page('#hardware-network')).toBe('hardware');
    expect(resolveV2Page('#settings')).toBe('settings');
    expect(resolveV2Page('#hardware-runtime')).toBe('settings');
    expect(resolveV2Page('#nonsense')).toBe('dashboard');
    expect(resolveHardwareTab('#firmware')).toBe('firmware');
    expect(resolveHardwareTab('#hardware-network')).toBe('network');
    expect(resolveHardwareTab('#hardware')).toBe('link');
  });
});

describe('link status (single source of truth)', () => {
  it('reports ready only when every segment is ok', () => {
    expect(readyStatus.ready).toBe(true);
    expect(readyStatus.label).toBe('全链路就绪');
    expect(navTones(readyStatus)).toEqual({ hardware: 'ok', providers: 'ok' });
  });

  it('points at the first broken segment', () => {
    const offline = buildLinkStatus({ state: { connected: false }, isFresh: false, serviceConfigured: false, maintenance: false });
    expect(offline.label).toBe('设备未连接');
    expect(offline.target).toBe('hardware');
    expect(offline.tone).toBe('bad');
    const noModels = buildLinkStatus({ state: stubUI.state, isFresh: true, serviceConfigured: false, maintenance: false });
    expect(noModels.label).toBe('待配置模型');
    expect(noModels.target).toBe('providers');
    expect(navTones(noModels).providers).toBe('warn');
  });

  it('asks for the BOOT button when the board is claimed by another PC', () => {
    const s = buildLinkStatus({ state: { connected: true, paired: false, connection: { port: 'COM4', claim_requires_boot: true } }, isFresh: false, serviceConfigured: true, maintenance: false });
    expect(s.label).toBe('需按 BOOT 授权');
    expect(s.segments.find((x) => x.id === 'pairing')?.detail).toContain('BOOT');
  });
});

describe('themes', () => {
  it('offers dark, light and five cool-toned Material / Apple themes', () => {
    const ids = THEMES.map((t) => t.id);
    expect(ids).toEqual(expect.arrayContaining(['dark', 'light', 'ocean', 'aurora', 'mist', 'glacier', 'nebula', 'auto']));
    expect(THEMES.filter((t) => t.family === 'material').length).toBe(3);
    expect(THEMES.filter((t) => t.family === 'cupertino').length).toBe(2);
    expect(isThemeId('nebula')).toBe(true);
    expect(isThemeId('pink')).toBe(false);
    expect(resolveTheme('glacier')).toBe('glacier');
  });
});

describe('overview', () => {
  it('labels serial throughput in the correct direction (B2)', () => {
    const series = serialSeries([point(12, 3)]);
    expect(series[0].label).toContain('下行');
    expect(series[0].values).toEqual([12]);
    expect(series[1].label).toContain('上行');
    expect(series[1].values).toEqual([3]);
    expect(series).toHaveLength(2);
    expect(serialSeries([point(1, 1, 40)])).toHaveLength(3);
  });

  it('derives the three onboarding steps from the link status', () => {
    const offline = buildLinkStatus({ state: { connected: false }, isFresh: false, serviceConfigured: false, maintenance: false });
    expect(setupSteps(offline).map((s) => s.done)).toEqual([false, false, false]);
    expect(setupSteps(readyStatus).every((s) => s.done)).toBe(true);
  });
});

describe('chat helpers (B5)', () => {
  it('restores presets from saved system prompts', () => {
    expect(matchPreset(PROMPT_PRESETS[2].system)).toBe('summarize');
    expect(matchPreset('my own prompt')).toBe('custom');
    expect(matchPreset(undefined)).toBe('general');
  });

  it('groups threads by day and formats relative time', () => {
    const now = Date.parse('2026-12-11T12:00:00');
    const groups = groupThreads(
      [
        { id: 'a', updated_at: '2026-12-11T09:00:00' },
        { id: 'b', updated_at: '2026-12-10T09:00:00' },
        { id: 'c', updated_at: '2026-11-01T09:00:00' },
      ],
      now,
    );
    expect(groups.map((g) => g.label)).toEqual(['今天', '昨天', '更早']);
    expect(relativeTime('2026-12-11T11:59:30', now)).toBe('刚刚');
    expect(relativeTime('2026-12-11T11:00:00', now)).toBe('1 小时前');
  });

  it('keeps the newest context when trimming', () => {
    const msgs = Array.from({ length: 10 }, (_, i) => ({ role: 'user' as const, content: 'x'.repeat(500) + i }));
    const { payload, trimmed } = trimContextMessages(msgs, '', 1200);
    expect(trimmed).toBe(true);
    expect(payload.at(-1)?.content.endsWith('9')).toBe(true);
  });
});

describe('integrations & model services', () => {
  it('describes the pending client change (only when something differs)', () => {
    const bound = { id: 'claude', binding: { client_id: 'claude', model: 'm1', fast_model: '', state: 'active', updated_at: '', restart_required: false, warnings: [] } };
    expect(clientPendingChange(bound, { model: 'm1', fast: '', wire: '' }).changed).toBe(false);
    expect(clientPendingChange(bound, { model: 'm2', fast: '', wire: '' }).items[0]).toContain('m1 → m2');
    expect(clientPendingChange({ id: 'codex', binding: null }, { model: 'm1', fast: '', wire: 'responses' }).changed).toBe(true);
  });

  it('counts staged provider/mapping edits and strips local keys (B4)', () => {
    const providers = [{ id: 'p1', enabled: true, credential_set: true }];
    const mappings = [{ _k: 'm0', source_provider: 'p1', source_model: 'a', downstream_model: 'a', enabled: true }];
    expect(countPendingChanges(providers, mappings, providers, mappings)).toBe(0);
    // credential flag refreshes are not user edits
    expect(countPendingChanges(providers, mappings, [{ ...providers[0], credential_set: false }], mappings)).toBe(0);
    const edited = [{ ...mappings[0], downstream_model: 'renamed' }];
    expect(countPendingChanges(providers, mappings, [{ ...providers[0], enabled: false }], edited)).toBe(2);
    expect(countPendingChanges(providers, mappings, providers, [])).toBe(1);
    expect(mappingKey(edited[0], 5)).toBe('m0');
    expect(stripLocalKeys(edited)[0]).not.toHaveProperty('_k');
  });
});

describe('device & settings helpers', () => {
  it('parses flash progress lines, skipping malformed ones and keeping the tail (B6)', () => {
    const { events, rest } = parseFlashLines('{"percent":10}\nnot-json\n{"percent":20}\n{"perc');
    expect(events.map((e) => e.percent)).toEqual([10, 20]);
    expect(rest).toBe('{"perc');
    expect(parseFlashLines('{"stage":"done"}', true).events[0].stage).toBe('done');
  });

  it('dedupes Wi-Fi scans and diffs cellular settings (B8)', () => {
    const list = dedupeScan([
      { ssid: 'a', rssi_dbm: -70 },
      { ssid: 'a', rssi_dbm: -40 },
      { ssid: 'b', rssi_dbm: -50 },
      { ssid: '' },
    ]);
    expect(list.map((n) => `${n.ssid}${n.rssi_dbm}`)).toEqual(['a-40', 'b-50']);
    expect(changedKeys({ x: 1, y: 'same' }, { x: 2, y: 'same' })).toEqual({ x: 1 });
  });

  it('never turns an empty number into 0 and only patches changed host keys (B8)', () => {
    const base = { max_concurrent: 8, queue_timeout_seconds: 15, api_listen: 'localhost:8765', admin_listen: 'localhost:8766' };
    expect(hostDraftPatch({ max_concurrent: '8', queue_timeout_seconds: '15' }, base)).toEqual({ patch: {}, errors: {} });
    expect(hostDraftPatch({ max_concurrent: '' }, base).errors.max_concurrent).toBeTruthy();
    expect(hostDraftPatch({ max_concurrent: '12' }, base).patch).toEqual({ max_concurrent: 12 });
    expect(hostDraftPatch({ api_listen: 'localhost:9000', admin_listen: 'localhost:9000' }, base).errors.admin_listen).toBeTruthy();
  });

  it('formats usage helpers', () => {
    expect(outcomeTone('succeeded')).toBe('ok');
    expect(outcomeTone('rejected')).toBe('bad');
    expect(outcomeTone('unknown')).toBe('warn');
    expect(pageLabel(50, 20, 70)).toBe('第 51–70 条 / 共 70 条');
    expect(pageLabel(0, 0, 0)).toBe('共 0 条');
    expect(validatePriceRule({ model_pattern: '', currency: 'USD', input_per_m: -1, output_per_m: 1 })).toEqual({ model_pattern: expect.any(String), input_per_m: expect.any(String) });
  });

  it('formats USD and CNY micro costs cleanly', () => {
    expect(formatSingleCost(6495, 'USD')).toBe('$0.0065');
    expect(formatSingleCost(250000, 'CNY')).toBe('¥0.250');
    expect(formatMicrosCost({ USD: 12000, CNY: 50000 })).toBe('$0.012 + ¥0.050');
    expect(formatMicrosCost({})).toBe('—');
  });
});

describe('page rendering smoke test', () => {
  it('renders the shell', () => {
    const top = renderToStaticMarkup(
      <TopBar status={readyStatus} busyLabel="正在连接 COM4" paused={false} canControl busy={false} theme="dark" onTheme={noop} onNavigate={noop} onTogglePause={noop} onRefresh={noop} />,
    );
    expect(top).toContain('全链路就绪');
    expect(top).toContain('正在连接 COM4');
    expect(top).toContain('暂停新请求');
    const rail = renderToStaticMarkup(<NavRail page="chat" disabled={false} tones={{ hardware: 'bad' }} device={{ tone: 'ok', title: 'ESP32-S3 · COM4', rows: [['链路', '原生 USB']] }} onNavigate={noop} />);
    for (const label of ['概览', 'AI 对话', '编程工具接入', '模型服务', '设备与网络', '用量与日志', '系统设置']) expect(rail).toContain(label);
    expect(rail).toContain('aria-current="page"');
  });

  it('renders every page', () => {
    const dash = renderToStaticMarkup(<V2Dashboard ui={stubUI} history={[point(12.4, 28.6, 18)]} status={readyStatus} notify={noop} onNavigate={noop} />);
    expect(dash).toContain('概览');
    expect(dash).toContain('开始对话');
    expect(dash).toContain('设备健康');
    expect(dash).toContain('最近请求');
    expect(dash).not.toContain('快捷客户端切换台');

    const notReady = buildLinkStatus({ state: { connected: false }, isFresh: false, serviceConfigured: false, maintenance: false });
    const onboarding = renderToStaticMarkup(<V2Dashboard ui={stubUI} history={[]} status={notReady} notify={noop} onNavigate={noop} />);
    expect(onboarding).toContain('开始使用');
    expect(onboarding).toContain('已完成 0/3');

    const chat = renderToStaticMarkup(<V2Chat ui={stubUI} notify={noop} onNavigate={noop} />);
    expect(chat).toContain('AI 对话');
    expect(chat).toContain('新建对话');
    expect(chat).toContain('今天想处理什么工作？');

    const cli = renderToStaticMarkup(<V2Clients ui={stubUI} notify={noop} onNavigate={noop} />);
    expect(cli).toContain('编程工具接入');
    expect(cli).toContain('其他工具 / SDK 手动接入');
    expect(cli).toContain('http://localhost:8765/v1');

    const prov = renderToStaticMarkup(<V2Providers ui={stubUI} notify={noop} onNavigate={noop} />);
    expect(prov).toContain('模型服务');
    expect(prov).toContain('从预设添加');

    const obs = renderToStaticMarkup(<V2Observability notify={noop} />);
    expect(obs).toContain('用量与日志');
    expect(obs).toContain('用量账单');
    expect(obs).toContain('计费单价');

    const hwLink = renderToStaticMarkup(<V2Hardware ui={stubUI} notify={noop} onNavigate={noop} />);
    expect(hwLink).toContain('设备与网络');
    expect(hwLink).toContain('当前连接');
    expect(hwLink).toContain('可用串口');
    expect(hwLink).toContain('COM4');

    const hwNet = renderToStaticMarkup(<V2Hardware ui={stubUI} initialTab="network" notify={noop} onNavigate={noop} />);
    expect(hwNet).toContain('当前网络');
    expect(hwNet).toContain('lab-wifi');
    expect(hwNet).toContain('添加网络');
    expect(hwNet).toContain('输入密码');

    const hwFw = renderToStaticMarkup(<V2Hardware ui={stubUI} initialTab="firmware" notify={noop} onNavigate={noop} />);
    expect(hwFw).toContain('空板一键刷机');
    expect(hwFw).toContain('开始刷写');
    expect(hwFw).toContain('升级到内置固件');
    expect(hwFw).toContain('运行日志');

    const settings = renderToStaticMarkup(<V2Settings ui={stubUI} theme="ocean" onTheme={noop} notify={noop} onNavigate={noop} />);
    expect(settings).toContain('系统设置');
    expect(settings).toContain('深海');
    expect(settings).toContain('星云');
    expect(settings).toContain('连接池与并发');
    expect(settings).toContain('停止后台');
  });

  it('coalesces consecutive user turns, drops leading assistant turn on trim, preserves exact SSIDs, and renders single-point AreaChart', () => {
    const trimmed = trimContextMessages(
      [
        { role: 'user', content: 'A'.repeat(1200) },
        { role: 'assistant', content: 'B'.repeat(400) },
        { role: 'user', content: '第一次提问失败后' },
        { role: 'user', content: '第二次继续提问' },
      ],
      '',
      1100,
    );
    expect(trimmed.trimmed).toBe(true);
    expect(trimmed.payload[0]?.role).toBe('user');
    expect(trimmed.payload).toHaveLength(1);
    expect(trimmed.payload[0]?.content).toContain('第一次提问失败后');
    expect(trimmed.payload[0]?.content).toContain('第二次继续提问');

    const deduped = dedupeScan([
      { ssid: 'LabNet ', rssi_dbm: -55 },
      { ssid: 'LabNet', rssi_dbm: -60 },
    ]);
    expect(deduped).toHaveLength(2);

    const singleChart = renderToStaticMarkup(
      <AreaChart series={[{ id: 'in', label: '输入', color: 'var(--chart-1)', values: [128] }]} labels={['12:00']} />,
    );
    expect(singleChart).toContain('<circle');
    expect((singleChart.match(/12:00/g) || []).length).toBe(1);
  });
});
