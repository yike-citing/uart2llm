import React, { useEffect, useRef, useState } from 'react';
import { request, streamRequest } from './api';
import { Obj, bytes, fmt, explainError, imageState, object, portKindLabel, resetReason, sortPortsRecommended } from './model';
import { useUnsavedChanges } from './unsaved';
import { Badge, Banner, Card, CopyButton, EmptyState, Field, KV, Notify, ProgressBar, Segmented, Stepper, ToggleSwitch, UIContext, V2Icon, useConfirm } from './v2-primitives';

/**
 * Splits newline-delimited JSON flash progress. Malformed lines are skipped;
 * the trailing partial line is returned as `rest` for the next chunk.
 */
export function parseFlashLines(buffer: string, final = false): { events: Obj[]; rest: string } {
  const lines = buffer.split('\n');
  const rest = final ? '' : lines.pop() || '';
  const events: Obj[] = [];
  for (const line of lines) {
    if (!line.trim()) continue;
    try {
      const ev = JSON.parse(line);
      if (ev && typeof ev === 'object') events.push(ev as Obj);
    } catch {
      /* skip malformed progress line */
    }
  }
  return { events, rest };
}

type FlashState = { phase: 'idle' | 'running' | 'done' | 'error'; percent: number; detail: string; connected?: boolean };
type LogSource = 'all' | 'host' | 'device';

export function HardwareFirmware({ ui: u, notify }: { ui: UIContext; notify: Notify }) {
  const confirm = useConfirm();
  const [ports, setPorts] = useState<Obj[]>([]);
  const [presets, setPresets] = useState<Obj[]>([]);
  const [flashPort, setFlashPort] = useState('');
  const [flash, setFlash] = useState<FlashState>({ phase: 'idle', percent: 0, detail: '' });
  const [fwFile, setFwFile] = useState<File | undefined>();
  const [diagnostic, setDiagnostic] = useState<Obj | null>(null);
  const [tasks, setTasks] = useState<unknown>(null);
  const [logs, setLogs] = useState<Obj>({});
  const [logSource, setLogSource] = useState<LogSource>('all');
  const [logLevel, setLogLevel] = useState('');
  const [autoLogs, setAutoLogs] = useState(false);
  useUnsavedChanges(flash.phase === 'running');

  const d = object(u.state.device);
  const capDev = object(u.capabilities.device);
  const ready = u.isFresh && Boolean(u.config.device);
  const universal = presets.find((p) => String(p.id) === 'universal') || presets[0];
  const version = universal?.version ? `v${String(universal.version)}` : '';

  const loadPorts = async () => {
    const res = await request('/ports');
    if (!Array.isArray(res)) return;
    const sorted = sortPortsRecommended(res as Obj[]);
    setPorts(sorted);
    const rec = sorted.find((p) => p.recommended) || sorted[0];
    if (rec?.name) setFlashPort((prev) => (prev && sorted.some((p) => String(p.name) === prev) ? prev : String(rec.name)));
  };

  const loadLogs = async (reset = false) => {
    const prev = !reset && logs._session === d.session && Array.isArray(logs.device) ? (logs.device as Obj[]) : [];
    const after = Math.max(0, ...prev.map((x) => Number(x.id) || 0));
    const v = object(await request('/logs?after=' + after));
    const devLogs = Array.isArray(v.device) ? (v.device as Obj[]) : [];
    const merged = new Map([...prev, ...devLogs].map((x) => [x.id, x]));
    setLogs({ ...v, device: [...merged.values()].slice(-128), _session: d.session });
  };

  useEffect(() => {
    void loadPorts().catch(() => {});
    void request('/flash-blank/presets')
      .then((res) => setPresets(Array.isArray(object(res).presets) ? (object(res).presets as Obj[]) : []))
      .catch(() => {});
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    void loadLogs(true).catch(() => {});
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [d.session]);

  // Keep the latest loader in a ref so the interval is not recreated on every render.
  const loadLogsRef = useRef(loadLogs);
  loadLogsRef.current = loadLogs;
  useEffect(() => {
    if (!autoLogs) return;
    const timer = setInterval(() => {
      if (!document.hidden) void loadLogsRef.current().catch(() => {});
    }, 5000);
    return () => clearInterval(timer);
  }, [autoLogs]);

  const startFlash = async () => {
    const ok = await confirm({
      title: `向 ${flashPort} 刷写内置固件？`,
      message: '刷写约需 1–2 分钟，期间请勿拔线或关闭页面。开发板上原有的固件和配置会被覆盖。',
      confirmText: '开始刷写',
      tone: 'danger',
    });
    if (!ok) return;
    setFlash({ phase: 'running', percent: 0, detail: '正在准备串口并切换到下载模式…' });
    let doneEvent: Obj | null = null;
    const success = await u.run(
      async () => {
        const res = await streamRequest('/flash-blank', { port: flashPort, preset: String(universal?.id || 'universal'), auto_connect: true });
        const reader = res.body?.getReader();
        if (!reader) throw new Error('浏览器不支持流式读取刷写进度。');
        const decoder = new TextDecoder();
        let buf = '';
        const handle = (events: Obj[]) => {
          for (const ev of events) {
            if (ev.stage === 'error') throw new Error(String(ev.error || ev.detail || '刷写失败'));
            setFlash({ phase: 'running', percent: Number(ev.percent ?? 0), detail: String(ev.detail || ev.file || '正在刷写…') });
            if (ev.stage === 'done') doneEvent = ev;
          }
        };
        while (true) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += decoder.decode(value, { stream: true });
          const parsed = parseFlashLines(buf);
          buf = parsed.rest;
          handle(parsed.events);
        }
        buf += decoder.decode();
        handle(parseFlashLines(buf, true).events);
        await u.reload();
      },
      '',
      '正在刷写固件',
    );
    const finished = doneEvent as Obj | null;
    if (success) {
      setFlash({ phase: 'done', percent: 100, detail: finished?.connected ? '刷写完成，已自动连接并配对开发板。' : '刷写完成，请稍候或在「连接」中选择端口。', connected: Boolean(finished?.connected) });
      notify('ok', finished?.connected ? '空板刷机完成并已自动连接开发板。' : '固件刷写完成。');
    } else {
      setFlash((f) => ({ ...f, phase: 'error', detail: '刷写未完成，请检查数据线后重试；必要时按住 BOOT 键再插拔开发板。' }));
    }
  };

  const upgradeBuiltin = async () => {
    const ok = await confirm({
      title: `升级到内置固件${version ? ` ${version}` : ''}？`,
      message: '固件会通过当前串口推送到开发板，完成后自动重启并校验新镜像。升级期间代理暂停转发。',
      confirmText: '开始升级',
    });
    if (!ok) return;
    await u.run(
      async () => {
        await request('/firmware/builtin', 'POST');
        await u.reload();
      },
      '固件已推送，开发板正在重启验证。',
      '正在升级固件',
    );
  };

  const uploadCustom = async () => {
    if (!fwFile) return;
    const ok = await confirm({ title: `刷入 ${fwFile.name}？`, message: `文件大小 ${bytes(fwFile.size)}。请确认这是适用于 ESP32-S3 的 uart2llm 固件，错误的固件可能导致开发板需要重新空板刷机。`, confirmText: '上传并升级', tone: 'danger' });
    if (!ok) return;
    const ok2 = await u.run(
      async () => {
        await request('/firmware', 'POST', fwFile);
        await u.reload();
      },
      '固件已上传，等待开发板重启并确认新镜像。',
      '正在上传固件',
    );
    if (ok2) setFwFile(undefined);
  };

  const reboot = async () => {
    const ok = await confirm({ title: '重启 ESP32-S3？', message: '重启约需 5–10 秒，期间正在进行的请求会中断。', confirmText: '重启', tone: 'danger' });
    if (ok) u.action('/device/action', { action: 'reboot' }, '已请求重启开发板。', '正在重启开发板');
  };

  const downloadJSON = (data: unknown, name: string) => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const stepIndex = flash.phase === 'done' ? 2 : flash.phase === 'running' ? 1 : 0;
  const otaActive = Boolean(u.state.host?.firmware_upload || d.ota?.active);
  const otaPct = d.ota?.size ? Math.round((Number(d.ota.offset) / Number(d.ota.size)) * 100) : 0;

  const combined: Obj[] = [
    ...(logSource !== 'device' && Array.isArray(logs.host) ? (logs.host as Obj[]).map((x, i) => ({ ...x, _src: '主机', _key: `h-${x.id ?? x.time ?? i}` })) : []),
    ...(logSource !== 'host' && Array.isArray(logs.device) ? (logs.device as Obj[]).map((x, i) => ({ ...x, _src: 'ESP32', _key: `d-${x.id ?? i}` })) : []),
  ]
    .filter((e: Obj) => !logLevel || String(e.level || e.event || 'info').toLowerCase().includes(logLevel))
    .slice(-80)
    .reverse();

  const levelTone = (lv: string) => (/err|fail/i.test(lv) ? 'bad' : /warn/i.test(lv) ? 'warn' : 'neutral');

  return (
    <>
      <Card title="空板一键刷机" sub="程序已内置通用固件（同时支持原生 USB 与 UART 串口），无需安装 esptool 或 Python。" icon="flash" actions={<Badge tone={universal?.available === false ? 'warn' : 'ok'}>{version ? `内置固件 ${version}` : 'USB + UART 通用'}</Badge>}>
        <Stepper steps={['选择端口', '刷写固件', '完成']} current={stepIndex} />

        {universal?.available === false && <Banner tone="bad">内置固件不可用：{String(universal.missing_reason || '请重新构建程序')}</Banner>}

        {flash.phase === 'idle' || flash.phase === 'error' ? (
          <div className="stack">
            <div className="u2-form-grid">
              <Field label="开发板串口" hint="自动识别芯片与下载时序。" htmlFor="flash-port">
                <div className="u2-input-group">
                  <select id="flash-port" className="u2-select mono" value={flashPort} disabled={u.blocked} onChange={(e) => setFlashPort(e.target.value)}>
                    <option value="">请选择串口…</option>
                    {ports.map((p, idx) => (
                      <option key={String(p.name)} value={String(p.name)}>
                        {String(p.name)} · {portKindLabel(p)}
                        {idx === 0 && p.recommended ? '（推荐）' : ''}
                      </option>
                    ))}
                  </select>
                  <button type="button" className="u2-btn icon-only" aria-label="刷新串口" title="刷新串口" disabled={u.blocked} onClick={() => void u.run(loadPorts, '', '正在扫描串口')}>
                    <V2Icon name="refresh" size={15} />
                  </button>
                </div>
                {ports.filter((p) => p.kind === 'esp32_native_usb').length >= 2 && (
                  <span className="u2-hint">检测到多个原生 USB 口：刷机前不确定哪个是目标板时，请先拔插一下开发板并点击右侧刷新，消失再出现的即为目标端口。</span>
                )}
              </Field>
              <KV
                label="内置固件"
                value={universal?.available === false ? '不可用' : `已就绪${universal?.total_bytes ? ` · ${bytes(universal.total_bytes)}` : ''}`}
              />
            </div>
            {flash.phase === 'error' && <Banner tone="bad">{flash.detail}</Banner>}
            <div className="row wrap">
              <button type="button" className="u2-btn primary" disabled={u.blocked || !flashPort || universal?.available === false} onClick={() => void startFlash()}>
                <V2Icon name="bolt" size={15} />
                {flash.phase === 'error' ? '重新刷写' : '开始刷写'}
              </button>
              <span className="u2-hint">刷写约需 1 分钟，期间请勿拔线；完成后会自动连接并完成加密配对。不确定是否空板？可先到「连接」页试连一次。点击后会弹出确认提示。</span>
            </div>
          </div>
        ) : flash.phase === 'running' ? (
          <div className="u2-flash-progress" role="status">
            <div className="row-between">
              <span className="strong">{flash.detail}</span>
              <span className="mono">{Math.round(flash.percent)}%</span>
            </div>
            <ProgressBar value={flash.percent} label="刷写进度" />
            <span className="u2-hint text-warn">请勿拔线或关闭页面。</span>
          </div>
        ) : (
          <Banner
            tone="ok"
            title="刷写完成"
            actions={
              <button type="button" className="u2-btn sm" onClick={() => setFlash({ phase: 'idle', percent: 0, detail: '' })}>
                完成
              </button>
            }
          >
            {flash.detail}
          </Banner>
        )}
      </Card>

      <section className="grid-2 items-start">
        <Card title="固件升级 (OTA)" sub="通过当前串口为已连接的开发板升级固件。" icon="upload">
          <div className="u2-kv-grid">
            <KV label="当前固件" value={String(capDev.firmware || '—')} mono />
            <KV label="运行分区" value={`${String(d.ota?.running_partition || '—')} · ${imageState(d.ota?.image_state)}`} />
            <KV label="Flash / PSRAM" value={`${bytes(capDev.flash_bytes)} / ${bytes(capDev.psram_bytes)}`} mono />
            <KV label="运行时长" value={u.isFresh ? `${fmt(Number(d.uptime_ms || 0) / 3600000, 1)} 小时 · ${resetReason(d.reset_reason)}` : '—'} />
          </div>
          {otaActive && (
            <div className="stack-xs">
              <span className="u2-hint">正在写入固件… {otaPct ? `${otaPct}%` : ''}</span>
              <ProgressBar value={otaPct} indeterminate={!otaPct} label="OTA 进度" />
            </div>
          )}
          <div className="row wrap">
            <button type="button" className="u2-btn primary" disabled={u.blocked || !ready || u.pending || u.active > 0 || universal?.available === false} onClick={() => void upgradeBuiltin()}>
              <V2Icon name="bolt" size={14} />
              升级到内置固件{version ? ` ${version}` : ''}
            </button>
            {u.active > 0 && <span className="u2-hint">请等待 {u.active} 个进行中的请求结束。</span>}
          </div>
          <details className="u2-advanced">
            <summary>上传自定义 .bin 固件</summary>
            <div className="row wrap">
              <input type="file" accept=".bin,application/octet-stream" aria-label="选择固件 .bin 文件" onChange={(e) => setFwFile(e.target.files?.[0])} />
              <button type="button" className="u2-btn sm" disabled={u.blocked || !ready || u.pending || u.active > 0 || !fwFile} onClick={() => void uploadCustom()}>
                <V2Icon name="upload" size={14} />
                上传并升级
              </button>
            </div>
          </details>
        </Card>

        <Card title="诊断工具" sub="导出脱敏快照或检查运行状态，不包含对话内容和密钥。" icon="terminal">
          <div className="row wrap">
            <button type="button" className="u2-btn sm" disabled={u.blocked || !ready} onClick={() => void u.run(async () => setDiagnostic(object(await request('/diagnostics', 'POST', { action: 'network' }))), '网络诊断完成。', '正在诊断网络')}>
              <V2Icon name="globe" size={14} />
              网络连通检测
            </button>
            <button type="button" className="u2-btn sm" disabled={u.blocked || !ready} onClick={() => void u.run(async () => setTasks(await request('/tasks')), '已读取任务状态。', '正在读取任务栈')}>
              <V2Icon name="cpu" size={14} />
              读取任务栈
            </button>
            <button type="button" className="u2-btn sm" disabled={u.blocked} onClick={() => void u.run(async () => downloadJSON(await request('/diagnostics', 'POST', { action: 'export' }), 'uart2llm-diagnostic.json'), '诊断包已下载。', '正在导出诊断包')}>
              <V2Icon name="download" size={14} />
              导出诊断 JSON
            </button>
          </div>
          {diagnostic && (
            <details className="u2-advanced" open>
              <summary>网络诊断结果</summary>
              <div className="stack-sm">
                <div className="row-end">
                  <CopyButton value={JSON.stringify(diagnostic, null, 2)} notify={notify} />
                </div>
                <pre className="u2-code-block">{JSON.stringify(diagnostic, null, 2)}</pre>
              </div>
            </details>
          )}
          {tasks !== null && (
            <details className="u2-advanced" open>
              <summary>FreeRTOS 任务栈</summary>
              <div className="stack-sm">
                <div className="row-end">
                  <CopyButton value={JSON.stringify(tasks, null, 2)} notify={notify} />
                </div>
                <pre className="u2-code-block">{JSON.stringify(tasks, null, 2)}</pre>
              </div>
            </details>
          )}
          <div className="u2-danger-row">
            <div className="stack-xs">
              <strong className="text-sm">重启开发板</strong>
              <span className="u2-hint">遇到异常时可尝试重启，约 5–10 秒恢复。</span>
            </div>
            <button type="button" className="u2-btn danger sm" disabled={u.blocked || !ready} onClick={() => void reboot()}>
              <V2Icon name="power" size={14} />
              重启 ESP32
            </button>
          </div>
        </Card>
      </section>

      <details className="u2-advanced">
        <summary>展开设备维护日志（完整历史请在「用量与日志 → 运行日志」查看）</summary>
      <Card
        variant="flush"
        title="运行日志"
        sub="主机与开发板最近的运行日志（不含对话内容或密钥）。"
        actions={
          <div className="row wrap">
            <Segmented
              ariaLabel="日志来源"
              value={logSource}
              onChange={setLogSource}
              options={[
                { id: 'all', label: '全部' },
                { id: 'host', label: '主机' },
                { id: 'device', label: 'ESP32' },
              ]}
            />
            <select className="u2-select sm u2-log-level" aria-label="日志级别" value={logLevel} onChange={(e) => setLogLevel(e.target.value)}>
              <option value="">全部级别</option>
              <option value="err">错误</option>
              <option value="warn">警告</option>
              <option value="info">信息</option>
              <option value="debug">调试</option>
            </select>
            <ToggleSwitch label="自动刷新" checked={autoLogs} onChange={setAutoLogs} />
            <button type="button" className="u2-btn sm icon-only" aria-label="刷新日志" title="刷新日志" onClick={() => void loadLogs().catch((e) => notify('bad', explainError(e)))}>
              <V2Icon name="refresh" size={14} />
            </button>
          </div>
        }
      >
        {combined.length === 0 ? (
          <div className="u2-hw-empty">
            <EmptyState compact text="暂无日志。连接开发板后会自动显示最近的运行日志。" />
          </div>
        ) : (
          <div className="u2-table-wrap u2-log-table">
            <table className="u2-table">
              <thead>
                <tr>
                  <th>时间</th>
                  <th>来源</th>
                  <th>级别</th>
                  <th>内容</th>
                </tr>
              </thead>
              <tbody>
                {combined.map((e) => {
                  const lv = String(e.level || e.event || 'info');
                  return (
                    <tr key={String(e._key)}>
                      <td className="mono nowrap">
                        {e.time ? new Date(String(e.time)).toLocaleTimeString('zh-CN') : e.time_ms !== undefined ? `${fmt(Number(e.time_ms) / 1000, 1)}s` : '—'}
                      </td>
                      <td>
                        <Badge tone={e._src === 'ESP32' ? 'accent' : 'neutral'}>{String(e._src)}</Badge>
                      </td>
                      <td>
                        <Badge tone={levelTone(lv)}>
                          {/err|fail/i.test(lv) ? '错误' : /warn/i.test(lv) ? '警告' : /^info$/i.test(lv) ? '信息' : /^debug$/i.test(lv) ? '调试' : lv}
                        </Badge>
                      </td>
                      <td className="break">{String(e.message || e.detail || '—')}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      </details>
    </>
  );
}
