import React, { useEffect, useState } from 'react';
import { request } from './api';
import { Obj, computerLinkLabel, explainError, object, portKindLabel, sortPortsRecommended } from './model';
import { useUnsavedChanges } from './unsaved';
import { Badge, Banner, Card, EmptyState, Field, KV, Notify, ToggleSwitch, UIContext, V2Icon, useConfirm } from './v2-primitives';
import type { HwTab } from './v2-hardware';

export function HardwareLink({ ui: u, notify: _notify, onGoTab }: { ui: UIContext; notify: Notify; onGoTab: (t: HwTab) => void }) {
  const confirm = useConfirm();
  const [ports, setPorts] = useState<Obj[]>([]);
  const [manualPort, setManualPort] = useState(String(u.config.host?.serial_port || ''));
  const [baud, setBaud] = useState(String(u.config.host?.baud || 115200));
  const [flow, setFlow] = useState(Boolean(u.config.host?.flow_control));
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [connectDiag, setConnectDiag] = useState<{ port: string; kind: string; vid: string; raw: string; friendly: string } | null>(null);
  useUnsavedChanges(Boolean(password));

  const loadPorts = async () => {
    const res = await request('/ports');
    if (Array.isArray(res)) setPorts(sortPortsRecommended(res as Obj[]));
  };

  useEffect(() => {
    void loadPorts().catch(() => {});
  }, [u.state.connected]);

  useEffect(() => {
    if (!manualPort && u.config.host?.serial_port) setManualPort(String(u.config.host.serial_port));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [u.config.host?.serial_port]);

  const conn = object(u.state.connection || u.state.link);
  const capDev = object(u.capabilities.device);
  const connected = Boolean(u.state.connected);
  const paired = Boolean(u.state.paired);
  const activePort = connected ? String(conn.port || '').trim().toUpperCase() : '';

  const defaultBaud = Number(u.config.host?.baud) > 0 ? Number(u.config.host?.baud) : 115200;
  const defaultFlow = Boolean(u.config.host?.flow_control);

  const connectTo = async (port: string, baudRate = defaultBaud, flowControl = defaultFlow) => {
    const clean = port.trim();
    if (!clean) return;
    if (u.active > 0) {
      const ok = await confirm({
        title: `切换到 ${clean}？`,
        message: `当前有 ${u.active} 个请求正在进行，切换或重连串口会中断它们。`,
        confirmText: '中断并切换',
        tone: 'danger',
      });
      if (!ok) return;
    }
    const meta = ports.find((p) => String(p.name || '').toUpperCase() === clean.toUpperCase());
    const kind = String(meta?.kind || '');
    const vid = String(meta?.vid || '').toUpperCase();
    setConnectDiag(null);
    await u.run(
      async () => {
        try {
          const res = object(await request('/connect', 'POST', { port: clean, baud: baudRate, flow_control: flowControl }));
          await u.reload();
          if (res.connected !== true) {
            const raw = String(res.last_error || '未收到开发板响应');
            setConnectDiag({ port: clean, kind, vid, raw, friendly: explainError(raw) });
            throw new Error(raw);
          }
          setConnectDiag(null);
        } catch (err) {
          const raw = err instanceof Error ? err.message : String(err);
          setConnectDiag({ port: clean, kind, vid, raw, friendly: explainError(err) });
          throw err;
        }
      },
      `已连接 ${clean}。`,
      `正在连接 ${clean}`,
    );
  };

  const disconnect = async () => {
    const ok = await confirm({
      title: '断开开发板？',
      message: u.active > 0 ? `当前有 ${u.active} 个请求正在进行，断开会立即中断它们。` : '断开后 AI 对话与编程工具将无法访问模型，直到重新连接。',
      confirmText: '断开',
      tone: 'danger',
    });
    if (ok) u.action('/disconnect', undefined, '已断开串口连接。', '正在断开');
  };

  return (
    <>
      <Card
        title="当前连接"
        icon="usb"
        tone={connected && paired ? 'ok' : connected ? 'warn' : undefined}
        actions={
          connected && (
            <>
              <button type="button" className="u2-btn sm" disabled={u.blocked} onClick={() => void connectTo(String(conn.port || ''), Number(conn.baud || 115200), Boolean(conn.flow_control))}>
                <V2Icon name="refresh" size={14} />
                重新握手
              </button>
              <button type="button" className="u2-btn danger sm" disabled={u.blocked} onClick={() => void disconnect()}>
                断开
              </button>
            </>
          )
        }
      >
        {connected ? (
          <div className="u2-kv-grid">
            <KV label="端口" value={String(conn.port || '—')} mono />
            <KV label="连接方式" value={computerLinkLabel(u.state)} />
            <KV
              label="加密配对"
              value={
                paired ? (
                  <span className="text-ok">已加密 · SRP + AES-GCM</span>
                ) : conn.claim_requires_boot === true ? (
                  <span className="text-warn">需按 BOOT 键授权</span>
                ) : (
                  <span className="text-warn">正在协商…</span>
                )
              }
            />
            <KV label="固件版本" value={String(capDev.firmware || '—')} mono />
          </div>
        ) : (
          <div className="stack">
            <EmptyState
              icon="usb"
              title="开发板未连接"
              text="用数据线把 ESP32-S3 插到电脑上，然后在下方选择对应的串口；首次连接会自动完成加密配对。"
            />
            {(() => {
              const fallbackPort = String(conn.port || '').trim();
              const fallbackMeta = ports.find((p) => String(p.name || '').toUpperCase() === fallbackPort.toUpperCase());
              const diag =
                connectDiag ||
                (conn.last_error
                  ? {
                      port: fallbackPort || '当前串口',
                      kind: String(fallbackMeta?.kind || ''),
                      vid: String(fallbackMeta?.vid || '').toUpperCase(),
                      raw: String(conn.last_error),
                      friendly: explainError(conn.last_error),
                    }
                  : null);
              if (!diag) return null;
              const looksBlankEsp32 =
                diag.kind === 'esp32_native_usb' ||
                diag.vid === '303A' ||
                /uart hello timed out|uart session closed/i.test(diag.raw);
              return (
                <Banner
                  tone="bad"
                  icon="alert"
                  title={`未能完成固件握手（${diag.port}）`}
                  actions={
                    <>
                      {looksBlankEsp32 && (
                        <button type="button" className="u2-btn primary sm" onClick={() => onGoTab('firmware')}>
                          去空板一键刷机
                        </button>
                      )}
                      <button type="button" className="u2-btn sm" onClick={() => { window.location.hash = '#observability'; }}>
                        查看运行日志
                      </button>
                    </>
                  }
                >
                  <div className="stack-xs">
                    <span>{diag.friendly}</span>
                    {looksBlankEsp32 && (
                      <span className="u2-hint">
                        排查建议：已识别到 ESP32-S3 芯片，但未收到本程序固件握手。如果是全新开发板（或刷过其他程序），请点击「去空板一键刷机」写入内置固件；若已刷入固件，请重新插拔数据线后再试。
                      </span>
                    )}
                    <span className="u2-hint mono">原始信息：{diag.raw}</span>
                  </div>
                </Banner>
              );
            })()}
          </div>
        )}
      </Card>

      {!connected && (
        <Banner
          tone="accent"
          icon="flash"
          title="新开发板还没有刷过固件？"
          actions={
            <button type="button" className="u2-btn sm primary" onClick={() => onGoTab('firmware')}>
              空板一键刷机
            </button>
          }
        >
          程序内置通用固件，可通过原生 USB 口一键写入；若使用板载 UART/COM 桥接口，离线电脑可能需预装 CH340/CP210x 驱动。
        </Banner>
      )}

      <Card
        title="可用串口"
        sub={`检测到 ${ports.length} 个串口；双口开发板请优先连接板面印有「USB」字样的接口（免驱、高速直连）。`}
        actions={
          <button type="button" className="u2-btn sm" disabled={u.blocked} onClick={() => void u.run(loadPorts, '串口列表已更新。', '正在扫描串口')}>
            <V2Icon name="refresh" size={14} />
            扫描
          </button>
        }
      >
        {ports.length === 0 ? (
          <EmptyState compact text="暂未检测到串口设备，请确认 USB 数据线已插稳后点击「扫描」。" />
        ) : (
          <div className="stack-sm" role="list">
            {ports.map((p) => {
              const name = String(p.name || '');
              const current = Boolean(activePort) && name.toUpperCase() === activePort;
              return (
                <div key={name} role="listitem" className={`u2-row-item ${current ? 'active' : ''}`}>
                  <div className="u2-row-item-main">
                    <span className="u2-row-item-icon">
                      <V2Icon name="usb" size={17} />
                    </span>
                    <div className="stack-xs" style={{ minWidth: 0 }}>
                      <span className="u2-row-item-title">
                        <span className="mono">{name}</span>
                        <Badge tone="accent">{portKindLabel(p)}</Badge>
                        {p.recommended && <Badge tone="ok">推荐</Badge>}
                        {current && (
                          <Badge tone="ok" dot>
                            当前
                          </Badge>
                        )}
                      </span>
                      <span className="u2-hint truncate">{String(p.friendly_name || p.description || name)}</span>
                    </div>
                  </div>
                  <div className="u2-row-item-actions">
                    <button type="button" className={`u2-btn sm ${current ? '' : 'primary'}`} disabled={u.blocked} onClick={() => void connectTo(name)}>
                      {current ? '重新连接' : connected ? '切换到此端口' : '连接'}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        <details className="u2-advanced">
          <summary>手动指定端口与 UART 参数</summary>
          <div className="stack">
            <div className="u2-form-grid">
              <Field label="端口路径" htmlFor="hw-manual-port">
                <input id="hw-manual-port" className="u2-input mono" placeholder="例如 COM5 或 /dev/ttyACM0" value={manualPort} onChange={(e) => setManualPort(e.target.value)} />
              </Field>
              <Field label="初始波特率" hint="仅外接 UART 串口需要；原生 USB 忽略此项。" htmlFor="hw-baud">
                <input id="hw-baud" className="u2-input mono" inputMode="numeric" value={baud} onChange={(e) => setBaud(e.target.value)} />
              </Field>
            </div>
            <ToggleSwitch label="启用 RTS/CTS 硬件流控" checked={flow} onChange={setFlow} />
            <div>
              <button
                type="button"
                className="u2-btn sm primary"
                disabled={u.blocked || !manualPort.trim() || !(Number(baud) > 0)}
                onClick={() => void connectTo(manualPort, Number(baud) || 115200, flow)}
              >
                使用以上参数连接
              </button>
            </div>
          </div>
        </details>

        <details className="u2-advanced">
          <summary>企业预置配对凭据（锁板模式）</summary>
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              void u
                .run(
                  async () => {
                    await request('/pair', 'POST', { username, password });
                    await u.reload();
                  },
                  '开发板已完成配对。',
                  '正在配对',
                )
                .then((ok) => {
                  if (ok) setPassword('');
                });
            }}
          >
            <p className="u2-hint">仅当管理员为开发板启用了锁板模式时需要；普通开发板会在连接时自动配对。</p>
            <div className="u2-form-grid">
              <Field label="配对用户名" htmlFor="hw-pair-user">
                <input id="hw-pair-user" className="u2-input mono" autoComplete="off" value={username} onChange={(e) => setUsername(e.target.value)} />
              </Field>
              <Field label="配对密码" htmlFor="hw-pair-pass">
                <input id="hw-pair-pass" className="u2-input mono" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
              </Field>
            </div>
            <div>
              <button type="submit" className="u2-btn sm primary" disabled={u.blocked || !connected || !username || !password}>
                <V2Icon name="shield" size={14} />
                使用凭据配对
              </button>
            </div>
          </form>
        </details>
      </Card>
    </>
  );
}
