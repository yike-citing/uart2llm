import { Obj, activeUplinkLabel, computerLinkLabel, object, wifiConnected } from './model';

export type Tone = 'ok' | 'warn' | 'bad' | 'neutral';

export type ChainSegment = {
  id: 'serial' | 'pairing' | 'uplink' | 'models' | 'proxy';
  label: string;
  tone: Tone;
  detail: string;
  /** Hash route that fixes or explains this segment. */
  target: string;
};

export type LinkStatus = {
  tone: Tone;
  label: string;
  target: string;
  segments: ChainSegment[];
  ready: boolean;
};

export type LinkStatusInput = {
  state: Obj;
  isFresh: boolean;
  serviceConfigured: boolean;
  readyProtocols?: string[];
  providerSummary?: string;
  maintenance: boolean;
  maxConcurrent?: number;
  connectingPort?: string;
};

const toneRank: Record<Tone, number> = { ok: 0, neutral: 1, warn: 2, bad: 3 };

export function worstTone(tones: Tone[]): Tone {
  return tones.reduce<Tone>((worst, t) => (toneRank[t] > toneRank[worst] ? t : worst), 'ok');
}

/**
 * Single source of truth for "is the whole path usable?". The top bar chip,
 * its popover, the navigation dots and the overview checklist all read this,
 * so the console never shows four different wordings for the same state.
 */
export function buildLinkStatus({ state, isFresh, serviceConfigured, readyProtocols = [], providerSummary, maintenance, maxConcurrent = 8, connectingPort = '' }: LinkStatusInput): LinkStatus {
  const device = object(state.device);
  const net = object(device.network);
  const llm = object(state.llm);
  const conn = object(state.connection || state.link);
  const connected = Boolean(state.connected);
  const paired = Boolean(state.paired);
  const port = String(conn.port || '').trim();
  const lastErr = String(conn.last_error || '');
  const portMissing = /the system cannot find the file specified|cannot find the file|no such file/i.test(lastErr);
  const needsBoot = conn.claim_requires_boot === true;

  const serial: ChainSegment = connected
    ? { id: 'serial', label: '开发板串口', tone: 'ok', detail: `${port || '已连接'} · ${computerLinkLabel(state)}`, target: 'hardware' }
    : connectingPort
      ? { id: 'serial', label: '开发板串口', tone: 'neutral', detail: `正在尝试与 ${connectingPort} 建立加密握手…`, target: 'hardware' }
      : {
          id: 'serial',
          label: '开发板串口',
          tone: portMissing ? 'warn' : 'bad',
          detail: port ? (portMissing ? `上次使用的 ${port} 未插入，请选择当前端口` : `${port} 未响应，请检查固件或重试`) : '未连接开发板',
          target: 'hardware',
        };

  const pairing: ChainSegment = paired
    ? { id: 'pairing', label: '加密配对', tone: 'ok', detail: 'SRP + AES-GCM 端到端加密', target: 'hardware' }
    : needsBoot
      ? { id: 'pairing', label: '加密配对', tone: 'warn', detail: '请按板载 BOOT 键授权本机', target: 'hardware' }
      : connected
        ? { id: 'pairing', label: '加密配对', tone: 'warn', detail: '正在协商加密通道…', target: 'hardware' }
        : { id: 'pairing', label: '加密配对', tone: 'neutral', detail: '连接开发板后自动完成', target: 'hardware' };

  let uplink: ChainSegment;
  if (!paired) {
    uplink = { id: 'uplink', label: '外网连接', tone: 'neutral', detail: '等待开发板就绪', target: 'hardware-network' };
  } else if (!isFresh) {
    uplink = { id: 'uplink', label: '外网连接', tone: 'warn', detail: '遥测待刷新', target: 'hardware-network' };
  } else if (net.connected) {
    uplink = {
      id: 'uplink',
      label: '外网连接',
      tone: 'ok',
      detail: `${activeUplinkLabel(net)}${net.address ? ` · ${String(net.address)}` : ''}`,
      target: 'hardware-network',
    };
  } else if (wifiConnected(net) && net.wifi_ip_ready) {
    uplink = { id: 'uplink', label: '外网连接', tone: 'warn', detail: `${String(net.ssid || 'Wi-Fi')} 已获 IP，外网不可达`, target: 'hardware-network' };
  } else if (wifiConnected(net)) {
    uplink = { id: 'uplink', label: '外网连接', tone: 'warn', detail: `${String(net.ssid || 'Wi-Fi')} 正在获取 IP…`, target: 'hardware-network' };
  } else {
    uplink = { id: 'uplink', label: '外网连接', tone: 'bad', detail: '开发板尚未连接 Wi-Fi / 4G', target: 'hardware-network' };
  }

  const models: ChainSegment = serviceConfigured
    ? {
        id: 'models',
        label: '模型服务',
        tone: 'ok',
        detail: providerSummary || (readyProtocols.length ? `${readyProtocols.map((p) => (p === 'anthropic' ? 'Anthropic 协议' : 'OpenAI 兼容')).join(' + ')} 已就绪` : '已就绪'),
        target: 'providers',
      }
    : { id: 'models', label: '模型服务', tone: 'warn', detail: '尚未配置可用模型', target: 'providers' };

  const active = Number(llm.active || 0);
  const proxy: ChainSegment = maintenance
    ? { id: 'proxy', label: '本机代理', tone: 'warn', detail: '固件维护中，暂停转发', target: 'hardware-firmware' }
    : llm.paused
      ? { id: 'proxy', label: '本机代理', tone: 'warn', detail: '已暂停接收新请求', target: 'settings' }
      : { id: 'proxy', label: '本机代理', tone: 'ok', detail: `接收请求中 · 并发 ${active}/${maxConcurrent}`, target: 'settings' };

  const segments = [serial, pairing, uplink, models, proxy];

  const label = llm.paused
    ? '代理已暂停'
    : maintenance
      ? '固件维护中'
      : !connected
        ? '设备未连接'
        : !paired
          ? needsBoot
            ? '需按 BOOT 授权'
            : '等待配对'
          : !isFresh
            ? '遥测待刷新'
            : !net.connected
              ? '外网未就绪'
              : !serviceConfigured
                ? '待配置模型'
                : '全链路就绪';

  const firstIssue = segments.find((s) => s.tone !== 'ok');
  const tone = worstTone(segments.map((s) => (s.tone === 'neutral' ? 'warn' : s.tone)));
  return { tone, label, target: firstIssue?.target || 'dashboard', segments, ready: !firstIssue };
}

/** Navigation badge tone for each page id. 'ok' means "no dot". */
export function navTones(status: LinkStatus): Record<string, Tone> {
  const by = Object.fromEntries(status.segments.map((s) => [s.id, s.tone])) as Record<ChainSegment['id'], Tone>;
  const hw = worstTone([by.serial, by.pairing === 'neutral' ? 'ok' : by.pairing, by.uplink === 'neutral' ? 'ok' : by.uplink]);
  return { hardware: hw, providers: by.models === 'ok' ? 'ok' : 'warn' };
}
