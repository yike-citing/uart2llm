import React, { useEffect, useState } from 'react';
import { HardwareFirmware } from './v2-hardware-firmware';
import { HardwareLink } from './v2-hardware-link';
import { HardwareNetwork } from './v2-hardware-network';
import { Notify, PageHeader, StatusDot, Tabs, UIContext } from './v2-primitives';
import { object, wifiConnected } from './model';

export type HwTab = 'link' | 'network' | 'firmware';

export const HW_TAB_ROUTES: Record<HwTab, string> = { link: 'hardware', network: 'hardware-network', firmware: 'hardware-firmware' };

export function V2Hardware({
  ui: u,
  initialTab = 'link',
  notify,
  onNavigate,
}: {
  ui: UIContext;
  initialTab?: HwTab;
  notify: Notify;
  onNavigate?: (page: string) => void;
}) {
  const [tab, setTab] = useState<HwTab>(initialTab);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  const goTab = (next: HwTab) => {
    setTab(next);
    onNavigate?.(HW_TAB_ROUTES[next]);
  };

  const net = object(u.state.device?.network);
  const conn = object(u.state.connection || u.state.link);
  const isConnecting = Boolean(u.busyLabel && u.busyLabel.startsWith('正在连接 '));
  const portMissing = /the system cannot find the file specified|cannot find the file|no such file/i.test(String(conn.last_error || ''));
  const linkTone = u.state.connected && u.state.paired ? 'ok' : isConnecting ? 'neutral' : u.state.connected || portMissing ? 'warn' : 'bad';
  const netTone = !u.state.paired ? 'neutral' : u.isFresh && net.connected ? 'ok' : u.isFresh && wifiConnected(net) ? 'warn' : 'bad';

  return (
    <div className="stack-lg">
      <PageHeader title="设备与网络" subtitle="管理 ESP32-S3 开发板的串口连接、加密配对、Wi-Fi / 4G 上行网络与固件。" />

      <Tabs
        ariaLabel="设备与网络分区"
        value={tab}
        onChange={goTab}
        options={[
          { id: 'link', label: '连接', icon: 'usb', badge: <StatusDot tone={linkTone} /> },
          { id: 'network', label: '网络', icon: 'wifi', badge: <StatusDot tone={netTone} /> },
          { id: 'firmware', label: '固件与维护', icon: 'flash' },
        ]}
      />

      <div role="tabpanel" aria-labelledby={`tab-${tab}`} className="stack-lg">
        {tab === 'link' && <HardwareLink ui={u} notify={notify} onGoTab={goTab} />}
        {tab === 'network' && <HardwareNetwork ui={u} notify={notify} onGoTab={goTab} />}
        {tab === 'firmware' && <HardwareFirmware ui={u} notify={notify} />}
      </div>
    </div>
  );
}
