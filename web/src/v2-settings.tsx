import React, { useEffect, useMemo, useState } from 'react';
import { request } from './api';
import { Obj, buildPatch, hostFields, object } from './model';
import type { ThemeId } from './theme';
import { useUnsavedChanges } from './unsaved';
import { Banner, Card, Field, KVRow, Notify, PageHeader, ToggleSwitch, UIContext, V2Icon, useConfirm } from './v2-primitives';
import { ThemeGrid } from './v2-shell';

export const POOL_KEYS = ['max_concurrent', 'queue_timeout_seconds', 'connect_timeout_seconds', 'header_timeout_seconds', 'idle_timeout_seconds'] as const;
const LISTEN_KEYS = ['api_listen', 'admin_listen'] as const;

const fieldOf = (key: string) => hostFields.find((f) => f.key === key)!;

/**
 * Converts string drafts into a validated host patch containing only changed
 * keys. An empty numeric input is an error, never a silent 0.
 */
export function hostDraftPatch(drafts: Obj, baseline: Obj): { patch: Obj; errors: Obj } {
  const typed: Obj = {};
  for (const [key, raw] of Object.entries(drafts)) {
    const f = fieldOf(key);
    if (!f) continue;
    if (f.type === 'number') typed[key] = String(raw).trim() === '' ? null : Number(raw);
    else if (f.type === 'boolean') typed[key] = Boolean(raw);
    else typed[key] = String(raw).trim();
  }
  const fields = Object.keys(typed).map(fieldOf);
  const result = buildPatch(fields, typed, baseline);
  if (typed.api_listen && typed.admin_listen && typed.api_listen === typed.admin_listen) {
    result.errors.admin_listen = '管理页面和 API 必须使用不同的地址';
  }
  return result;
}

function poolDrafts(host: Obj): Obj {
  const out: Obj = { pool_enabled: host.pool_enabled !== false };
  for (const k of POOL_KEYS) out[k] = host[k] === undefined || host[k] === null ? '' : String(host[k]);
  return out;
}

export function V2Settings({
  ui: u,
  theme,
  onTheme,
  notify: _notify,
  onNavigate: _onNavigate,
}: {
  ui: UIContext;
  theme: ThemeId;
  onTheme: (id: ThemeId) => void;
  notify: Notify;
  onNavigate: (page: string) => void;
}) {
  const confirm = useConfirm();
  const host = object(u.config.host);
  const [pool, setPool] = useState<Obj>(() => poolDrafts(host));
  const [listen, setListen] = useState<Obj>(() => ({ api_listen: String(host.api_listen || ''), admin_listen: String(host.admin_listen || '') }));
  const [poolErrors, setPoolErrors] = useState<Obj>({});
  const [listenErrors, setListenErrors] = useState<Obj>({});

  // Re-sync drafts when the saved configuration changes.
  const hostKey = JSON.stringify([host.pool_enabled, ...POOL_KEYS.map((k) => host[k]), host.api_listen, host.admin_listen]);
  useEffect(() => {
    setPool(poolDrafts(host));
    setListen({ api_listen: String(host.api_listen || ''), admin_listen: String(host.admin_listen || '') });
    setPoolErrors({});
    setListenErrors({});
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hostKey]);

  const poolResult = useMemo(() => hostDraftPatch(pool, host), [pool, host]);
  const listenResult = useMemo(() => hostDraftPatch(listen, host), [listen, host]);
  const poolDirty = Object.keys(poolResult.patch).length > 0 || Object.keys(poolResult.errors).length > 0;
  const listenDirty = Object.keys(listenResult.patch).length > 0 || Object.keys(listenResult.errors).length > 0;
  useUnsavedChanges(poolDirty || listenDirty);

  const savePool = async () => {
    setPoolErrors(poolResult.errors);
    if (Object.keys(poolResult.errors).length || !Object.keys(poolResult.patch).length) return;
    await u.saveHost(poolResult.patch);
  };

  const saveListen = async () => {
    setListenErrors(listenResult.errors);
    if (Object.keys(listenResult.errors).length || !Object.keys(listenResult.patch).length) return;
    await u.saveHost(listenResult.patch);
  };

  const stopBackend = async () => {
    const ok = await confirm({
      title: '停止本机代理后台？',
      message: '停止后 AI 对话与所有编程工具都无法访问模型；需要从开始菜单或托盘重新启动程序才能恢复。',
      confirmText: '停止后台',
      tone: 'danger',
    });
    if (!ok) return;
    await u.run(
      async () => {
        await request('/shutdown', 'POST');
        u.onStop();
      },
      '代理后台正在关闭。',
      '正在停止后台',
    );
  };

  const capDev = object(u.capabilities.device);
  const eff = object(u.config.effective_listeners);

  const numberField = (key: (typeof POOL_KEYS)[number]) => {
    const f = fieldOf(key);
    const err = poolErrors[key];
    return (
      <Field key={key} label={`${f.label}${f.unit ? `（${f.unit}）` : ''}`} hint={f.hint} error={err} htmlFor={`set-${key}`}>
        <input
          id={`set-${key}`}
          className={`u2-input mono ${err ? 'invalid' : ''}`}
          inputMode="numeric"
          disabled={u.blocked}
          value={String(pool[key] ?? '')}
          onChange={(e) => {
            setPool((p) => ({ ...p, [key]: e.target.value }));
            setPoolErrors((er) => ({ ...er, [key]: '' }));
          }}
        />
      </Field>
    );
  };

  return (
    <div className="stack-lg">
      <PageHeader title="系统设置" subtitle="界面外观、本机代理的并发与超时、监听地址，以及后台进程管理。" />

      <Card title="外观" sub="除深色 / 浅色外，还提供 Material You（深海、极光、晨雾）与 Apple 毛玻璃（冰川、星云）风格的冷色调主题。" icon="palette">
        <ThemeGrid value={theme} onChange={onTheme} />
      </Card>

      <details className="u2-advanced" open={Boolean(u.config.restart_required || poolDirty || listenDirty)}>
        <summary>高级代理与网络设置（普通办公用户无需修改）</summary>
        <div className="stack-lg">
          <Card
            title="连接池与并发"
            sub="开启连接池可复用上游 TLS 连接，显著减少经串口建立连接的耗时。"
            icon="gauge"
            footer={
              <>
                {poolDirty && <span className="u2-hint grow">有未保存的修改</span>}
                <button
                  type="button"
                  className="u2-btn ghost sm"
                  disabled={!poolDirty || u.blocked}
                  onClick={() => {
                    setPool(poolDrafts(host));
                    setPoolErrors({});
                  }}
                >
                  还原
                </button>
                <button type="button" className="u2-btn primary sm" disabled={!poolDirty || u.blocked} onClick={() => void savePool()}>
                  保存
                </button>
              </>
            }
          >
            <ToggleSwitch label={fieldOf('pool_enabled').label} checked={Boolean(pool.pool_enabled)} disabled={u.blocked} onChange={(v) => setPool((p) => ({ ...p, pool_enabled: v }))} />
            <div className="u2-settings-pool-grid">{POOL_KEYS.map(numberField)}</div>
          </Card>

          <Card
            title="本机监听地址"
            sub="只允许绑定 localhost / 127.0.0.1 / [::1]；修改后需重启后台才会生效。"
            icon="server"
            footer={
              <>
                {listenDirty && <span className="u2-hint grow">有未保存的修改</span>}
                <button
                  type="button"
                  className="u2-btn ghost sm"
                  disabled={!listenDirty || u.blocked}
                  onClick={() => {
                    setListen({ api_listen: String(host.api_listen || ''), admin_listen: String(host.admin_listen || '') });
                    setListenErrors({});
                  }}
                >
                  还原
                </button>
                <button type="button" className="u2-btn primary sm" disabled={!listenDirty || u.blocked} onClick={() => void saveListen()}>
                  保存
                </button>
              </>
            }
          >
            {u.config.restart_required && (
              <Banner tone="warn" title="需要重启后台">
                新地址已保存，重启后生效。当前生效：API {String(eff.api_listen || '—')} · 管理 {String(eff.admin_listen || '—')}
              </Banner>
            )}
            <div className="u2-form-grid">
              {LISTEN_KEYS.map((key) => {
                const f = fieldOf(key);
                const err = listenErrors[key];
                return (
                  <Field key={key} label={f.label} hint={f.hint} error={err} htmlFor={`set-${key}`}>
                    <input
                      id={`set-${key}`}
                      className={`u2-input mono ${err ? 'invalid' : ''}`}
                      disabled={u.blocked}
                      value={String(listen[key] ?? '')}
                      onChange={(e) => {
                        setListen((l) => ({ ...l, [key]: e.target.value }));
                        setListenErrors((er) => ({ ...er, [key]: '' }));
                      }}
                    />
                  </Field>
                );
              })}
            </div>
          </Card>
        </div>
      </details>

      <section className="grid-2 items-start">
        <Card title="关于" icon="info">
          <div className="u2-kv-list">
            <KVRow label="桌面程序版本" value={`v${String(u.capabilities.host?.version || '0.6.1')}`} mono />
            <KVRow label="API 地址" value={String(eff.api_listen || '—')} mono />
            <KVRow label="管理页面" value={String(eff.admin_listen || '—')} mono />
            <KVRow label="开发板固件" value={String(capDev.firmware || '—')} mono />
            <KVRow
              label="多目标白名单"
              value={!u.state.paired ? '待连接开发板后读取' : capDev.multi_target === true ? '已支持（32 个目标）' : '单目标兼容模式'}
            />
            <KVRow
              label="配置版本"
              value={
                u.config.revision === undefined
                  ? '—'
                  : Number(u.config.revision) > 0
                    ? `r${String(u.config.revision)}`
                    : Array.isArray(object(u.config.provider_catalog).providers) && (object(u.config.provider_catalog).providers as unknown[]).length > 0
                      ? '本地配置（待同步设备）'
                      : '初始状态'
              }
              mono={Number(u.config.revision || 0) > 0}
            />
          </div>
          <div className="row wrap">
            <button
              type="button"
              className="u2-btn sm"
              disabled={u.blocked}
              onClick={() =>
                void u.run(
                  async () => {
                    const data = await request('/diagnostics', 'POST', { action: 'export' });
                    const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }));
                    const a = document.createElement('a');
                    a.href = url;
                    a.download = 'uart2llm-diagnostic.json';
                    a.click();
                    setTimeout(() => URL.revokeObjectURL(url), 1000);
                  },
                  '诊断包已导出。',
                  '正在导出诊断包',
                )
              }
            >
              <V2Icon name="download" size={14} />
              导出诊断 JSON
            </button>
          </div>
          <p className="u2-hint">
            快速排障：1. 双口开发板优先插板载「USB」口；2. 全新空板在「设备与网络 → 固件与维护」执行空板一键刷机；3. 在「模型服务」填入 API Key 后即可开始 AI 对话或接管编程工具。
          </p>
        </Card>

        <Card title="危险操作" icon="alert" tone="bad">
          <div className="u2-danger-row">
            <div className="stack-xs">
              <strong className="text-sm">停止代理后台</strong>
              <span className="u2-hint">关闭本机代理进程。关闭网页本身不会停止后台。</span>
            </div>
            <button type="button" className="u2-btn danger sm" disabled={u.blocked} onClick={() => void stopBackend()}>
              <V2Icon name="power" size={14} />
              停止后台
            </button>
          </div>
        </Card>
      </section>
    </div>
  );
}
