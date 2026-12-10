import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import { formatMicrosCost, formatSingleCost } from './aggregation';
import { resolveHardwareTab, resolveV2Page } from './main';
import { V2Chat } from './v2-chat';
import { V2Clients } from './v2-clients';
import { V2Dashboard } from './v2-dashboard';
import { V2Hardware } from './v2-hardware';
import { V2Observability } from './v2-observability';
import { UIContext } from './v2-primitives';
import { V2Providers } from './v2-providers';

const stubUI: UIContext = {
  state: {
    connected: true,
    paired: true,
    sampled_at: new Date().toISOString(),
    connection: { port: 'COM4' },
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
    host: { pool_enabled: true, max_concurrent: 8, queue_timeout_seconds: 15 },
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

const noopNotify = vi.fn();

describe('v2 Telemetry Dashboard & Hardware Workbench', () => {
  it('defaults root route to the telemetry dashboard and maps legacy hashes', () => {
    expect(resolveV2Page('')).toBe('dashboard');
    expect(resolveV2Page('#overview')).toBe('dashboard');
    expect(resolveV2Page('#chat')).toBe('chat');
    expect(resolveV2Page('#playground')).toBe('chat');
    expect(resolveV2Page('#switchboard')).toBe('clients');
    expect(resolveV2Page('#usage')).toBe('observability');
    expect(resolveV2Page('#sessions')).toBe('observability');
    expect(resolveV2Page('#system')).toBe('hardware');
    expect(resolveV2Page('#firmware')).toBe('hardware');
    expect(resolveV2Page('#hardware-firmware')).toBe('hardware');
    expect(resolveV2Page('#hardware-runtime')).toBe('hardware');
    expect(resolveV2Page('#providers')).toBe('providers');
    expect(resolveHardwareTab('#firmware')).toBe('firmware');
    expect(resolveHardwareTab('#hardware-runtime')).toBe('runtime');
    expect(resolveHardwareTab('#hardware')).toBe('link');
  });

  it('formats USD and CNY micro costs cleanly', () => {
    expect(formatSingleCost(6495, 'USD')).toBe('$0.0065');
    expect(formatSingleCost(250000, 'CNY')).toBe('¥0.250');
    expect(formatMicrosCost({ USD: 12000, CNY: 50000 })).toBe('$0.012 + ¥0.050');
    expect(formatMicrosCost({})).toBe('—');
  });

  it('renders v2 Dashboard home and all 4 workspaces cleanly', () => {
    const now = Date.now();
    const dash = renderToStaticMarkup(
      <V2Dashboard
        ui={stubUI}
        history={[
          {
            time: now - 1000,
            sourceTime: now - 1000,
            session: 7,
            sample: 1000,
            tx: 2048,
            rx: 4096,
            down: 12.4,
            up: 28.6,
            memory: 131072,
            psram: 8388608,
            cpu: 18,
            temperature: 42,
            requests: 12,
          },
        ]}
        notify={noopNotify}
        onNavigate={() => {}}
      />,
    );
    expect(dash).toContain('运行总览与遥测看板');
    expect(dash).toContain('ESP32-S3 硬件网桥');
    expect(dash).toContain('COM4');
    expect(dash).toContain('快捷客户端切换台');
    expect(dash).toContain('实时请求流水');

    const chat = renderToStaticMarkup(<V2Chat ui={stubUI} notify={noopNotify} onNavigate={() => {}} />);
    expect(chat).toContain('AI 对话助手');
    expect(chat).toContain('免复制密钥');

    const cli = renderToStaticMarkup(<V2Clients ui={stubUI} notify={noopNotify} />);
    expect(cli).toContain('软件一键接入');
    expect(cli).toContain('第三方工具 &amp; SDK 本地入口参数');

    const prov = renderToStaticMarkup(<V2Providers ui={stubUI} notify={noopNotify} />);
    expect(prov).toContain('上游供应商与模型目录');
    expect(prov).toContain('14 个预设向导');

    const obs = renderToStaticMarkup(<V2Observability notify={noopNotify} />);
    expect(obs).toContain('用量账单、会话与实时抓包');
    expect(obs).toContain('计费单价设置');

    const hwLink = renderToStaticMarkup(<V2Hardware ui={stubUI} notify={noopNotify} />);
    expect(hwLink).toContain('ESP32-S3 硬件与网关设置');
    expect(hwLink).toContain('自动加密通道绑定');
    expect(hwLink).not.toContain('<datalist');
    expect(hwLink).toContain('扫描端口');
    expect(hwLink).toContain('输入 Wi-Fi 密码');

    const hwRuntime = renderToStaticMarkup(<V2Hardware ui={stubUI} initialTab="runtime" notify={noopNotify} />);
    expect(hwRuntime).toContain('HTTP/2 连接池与并发队列');
    expect(hwRuntime).toContain('32 目标白名单');

    const hwFirmware = renderToStaticMarkup(<V2Hardware ui={stubUI} initialTab="firmware" notify={noopNotify} />);
    expect(hwFirmware).toContain('全新空板一键刷机向导');
    expect(hwFirmware).toContain('内置通用双模固件已就绪');
    expect(hwFirmware).toContain('开始一键刷写内置固件');
    expect(hwFirmware).toContain('一键升级至内置固件');
    expect(hwFirmware).not.toContain('未找到构建产物');
  });
});
