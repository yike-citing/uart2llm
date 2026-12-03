import React, { useState } from 'react';
import { Card, ConfigForm } from './components';
import { DevicePage, MaintenancePage, UIContext } from './pages';
import { deviceFields, hostFields, object } from './model';

const pickFields = (keys: string[], device = false) => (device ? deviceFields : hostFields).filter((f) => keys.includes(f.key));

export function SystemWorkbench({ ui: u, initialSub = 'device' }: { ui: UIContext; initialSub?: 'device' | 'gateway' | 'maintenance' }) {
  const [sub, setSub] = useState<'device' | 'gateway' | 'maintenance'>(initialSub);
  const multiTarget = Boolean(object(u.capabilities.device).multi_target);

  return (
    <div className="workbench-stack">
      <div className="tabs" role="tablist" aria-label="硬件与系统分类">
        <button role="tab" aria-selected={sub === 'device'} className={sub === 'device' ? 'active' : ''} onClick={() => setSub('device')}>
          ESP32-S3 设备与网络
        </button>
        <button role="tab" aria-selected={sub === 'gateway'} className={sub === 'gateway' ? 'active' : ''} onClick={() => setSub('gateway')}>
          网关并发与连接池
        </button>
        <button role="tab" aria-selected={sub === 'maintenance'} className={sub === 'maintenance' ? 'active' : ''} onClick={() => setSub('maintenance')}>
          固件升级与诊断
        </button>
      </div>

      {sub === 'device' && <DevicePage ui={u} />}

      {sub === 'gateway' && (
        <>
          <Card
            title="传输连接池与并发排队"
            description="开启 HTTP/2 + Keep-Alive 复用可显著减少 ESP32 串口代理下的 TLS 握手次数，并允许 1..32 路并发请求。"
            action={<span className={`badge ${multiTarget ? 'badge-good' : 'badge-muted'}`}>{multiTarget ? '固件已支持多目标白名单' : '单目标兼容模式'}</span>}
          >
            <ConfigForm
              fields={pickFields(['pool_enabled', 'max_concurrent', 'queue_timeout_seconds', 'connect_timeout_seconds', 'header_timeout_seconds', 'idle_timeout_seconds'])}
              baseline={object(u.config.host)}
              onSave={u.saveHost}
              disabled={u.blocked || !u.config.host}
            />
          </Card>
          <Card title="本机监听地址" description="仅允许回环地址。修改后需停止并重启后台进程生效。">
            <ConfigForm
              fields={pickFields(['api_listen', 'admin_listen'])}
              baseline={object(u.config.host)}
              onSave={u.saveHost}
              disabled={u.blocked || !u.config.host}
            />
            {u.config.restart_required && (
              <div className="notice warning">
                新地址已保存，重启后台后生效。当前 API：{u.config.effective_listeners?.api_listen}；管理：{u.config.effective_listeners?.admin_listen}。
              </div>
            )}
          </Card>
          <Card title="设备侧 TCP 与遥测调优" description="修改后需要倒计时确认保存">
            <ConfigForm
              fields={pickFields(['tcp.connect_timeout_ms', 'tcp.idle_timeout_ms', 'telemetry.interval_ms', 'logs.level'], true)}
              baseline={u.deviceConfig}
              onSave={u.saveDevice}
              disabled={u.blocked || !u.isFresh || !u.config.device || u.pending}
              device
            />
          </Card>
        </>
      )}

      {sub === 'maintenance' && <MaintenancePage ui={u} />}
    </div>
  );
}
