import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { ModelMetadata, ProviderPreset, operationError } from './aggregation';
import { useUnsavedChanges } from './components';
import { Obj, number, object, providerIdentity, validateNamespaceURL } from './model';
import { providerSnapshot, saveProviderFlow } from './provider-flow';
import { Badge, Drawer, Segmented, ToggleSwitch, UIContext, V2Icon } from './v2-primitives';

const CATEGORY_OPTIONS: { id: string; label: string }[] = [
  { id: 'all', label: '全部预设' },
  { id: 'cn', label: '国内厂商' },
  { id: 'official', label: '官方直连' },
  { id: 'aggregator', label: '聚合与推理' },
  { id: 'custom', label: '自定义' },
];

export function V2Providers({
  ui: u,
  notify,
}: {
  ui: UIContext;
  notify: (kind: 'ok' | 'bad', text: string) => void;
}) {
  const [providers, setProviders] = useState<Obj[]>([]);
  const [mappings, setMappings] = useState<Obj[]>([]);
  const [baselineProviders, setBaselineProviders] = useState<Obj[]>([]);
  const [revision, setRevision] = useState(0);
  const [dirty, setDirty] = useState(false);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [presets, setPresets] = useState<ProviderPreset[]>([]);

  // Filters
  const [modelSearch, setModelSearch] = useState('');
  const [providerFilter, setProviderFilter] = useState('');

  // Preset Wizard Drawer
  const [presetOpen, setPresetOpen] = useState(false);
  const [presetCat, setPresetCat] = useState('all');
  const [presetSearch, setPresetSearch] = useState('');
  const [activePreset, setActivePreset] = useState<ProviderPreset | null>(null);
  const [wizName, setWizName] = useState('');
  const [wizURL, setWizURL] = useState('');
  const [wizProto, setWizProto] = useState<'openai' | 'anthropic'>('openai');
  const [wizKey, setWizKey] = useState('');
  const [wizModels, setWizModels] = useState<string[]>([]);
  const [wizCustomModel, setWizCustomModel] = useState('');

  // Custom Provider Edit/Create Drawer
  const [provDrawerOpen, setProvDrawerOpen] = useState(false);
  const [editProvId, setEditProvId] = useState<string | null>(null);
  const [pName, setPName] = useState('');
  const [pURL, setPURL] = useState('');
  const [pProto, setPProto] = useState<'openai' | 'anthropic'>('openai');
  const [pTimeout, setPTimeout] = useState(60);
  const [pKey, setPKey] = useState('');

  // Quick Key Update Drawer
  const [keyTarget, setKeyTarget] = useState<Obj | null>(null);
  const [keyValue, setKeyValue] = useState('');

  // Discover Drawer
  const [discOpen, setDiscOpen] = useState(false);
  const [discProvider, setDiscProvider] = useState<Obj | null>(null);
  const [discLoading, setDiscLoading] = useState(false);
  const [discCandidates, setDiscCandidates] = useState<string[]>([]);
  const [discSelected, setDiscSelected] = useState<string[]>([]);
  const [discSearch, setDiscSearch] = useState('');
  const [discPath, setDiscPath] = useState('');

  // Metadata Edit Drawer
  const [metaIndex, setMetaIndex] = useState<number | null>(null);
  const [metaDraft, setMetaDraft] = useState<ModelMetadata>({});

  // Manual Model Mapping Drawer
  const [manualOpen, setManualOpen] = useState(false);
  const [manProvider, setManProvider] = useState('');
  const [manSource, setManSource] = useState('');
  const [manAlias, setManAlias] = useState('');

  useUnsavedChanges(dirty);

  const loadProviders = useCallback(async (): Promise<number> => {
    setLoading(true);
    try {
      const [provRes, preRes] = await Promise.all([
        withDeadline((s) => request('/providers', 'GET', undefined, s)),
        withDeadline((s) => request('/presets', 'GET', undefined, s)).catch(() => null),
      ]);
      const snap = providerSnapshot(provRes);
      const rev = Number(snap.revision || 0);
      setProviders(snap.providers);
      setBaselineProviders(snap.providers);
      setMappings(snap.model_mappings);
      setRevision(rev);
      setDirty(false);
      if (preRes && Array.isArray((preRes as { presets?: ProviderPreset[] }).presets)) {
        setPresets((preRes as { presets: ProviderPreset[] }).presets);
      }
      return rev;
    } catch (caught) {
      notify('bad', operationError(caught));
      return revision;
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  const commitProviders = async (
    nextProviders: Obj[],
    nextMappings: Obj[],
    credDraft: Record<string, string> = {},
    successText = '配置已保存并同步至 ESP32 多目标白名单',
  ): Promise<{ ok: boolean; revision: number }> => {
    setSaving(true);
    try {
      const result = await saveProviderFlow({
        request: (p, m, b) => withDeadline((s) => request(p, m, b, s)),
        providers: nextProviders,
        mappings: nextMappings,
        baselineProviders,
        credentialDraft: credDraft,
        revision,
        refreshParent: async () => {
          await u.readConfig();
        },
      });
      if (result.credentialFailures.length) {
        notify('bad', `配置已保存，但密钥保存失败：${result.credentialFailures.join('；')}`);
      } else {
        notify('ok', successText);
      }
      const nextRev = await loadProviders();
      return { ok: true, revision: nextRev };
    } catch (caught) {
      notify('bad', operationError(caught));
      return { ok: false, revision };
    } finally {
      setSaving(false);
    }
  };

  const openPresetWizard = (preset?: ProviderPreset) => {
    const picked = preset || presets[0] || null;
    setActivePreset(picked);
    if (picked) {
      setWizName(picked.name);
      setWizURL(picked.base_url);
      setWizProto(picked.protocol);
      setWizModels(picked.models.map((m) => m.id));
    } else {
      setWizName('');
      setWizURL('https://');
      setWizProto('openai');
      setWizModels([]);
    }
    setWizKey('');
    setWizCustomModel('');
    setPresetOpen(true);
  };

  const submitPresetWizard = async () => {
    const urlErr = validateNamespaceURL(wizURL);
    if (urlErr) {
      notify('bad', urlErr);
      return;
    }
    if (!wizName.trim()) {
      notify('bad', '请填写供应商名称');
      return;
    }
    const identity = providerIdentity(providers);
    const nextProvider: Obj = {
      ...identity,
      display_name: wizName.trim(),
      protocol: wizProto,
      base_url: wizURL.trim(),
      enabled: true,
      priority: providers.length,
      timeout_seconds: 120,
      headers: {},
    };
    const modelIds = [...wizModels];
    if (wizCustomModel.trim() && !modelIds.includes(wizCustomModel.trim())) {
      modelIds.push(wizCustomModel.trim());
    }
    const usedAliases = new Set(mappings.filter((m) => m.enabled !== false).map((m) => String(m.downstream_model)));
    const newMappings: Obj[] = modelIds.map((src, idx) => {
      const pm = activePreset?.models.find((m) => m.id === src);
      let downstream = src;
      if (usedAliases.has(downstream)) downstream = `${identity.id}/${src}`;
      usedAliases.add(downstream);
      return {
        source_provider: identity.id,
        source_model: src,
        downstream_model: downstream,
        enabled: true,
        order: mappings.length + idx,
        ...(pm?.metadata ? { metadata: pm.metadata } : {}),
      };
    });
    const { ok } = await commitProviders(
      [...providers, nextProvider],
      [...mappings, ...newMappings],
      wizKey.trim() ? { [identity.id]: wizKey.trim() } : {},
      `已接入「${wizName.trim()}」并发布 ${newMappings.length} 个模型`,
    );
    if (ok) setPresetOpen(false);
  };

  const openProviderDrawer = (p?: Obj) => {
    if (p) {
      setEditProvId(String(p.id));
      setPName(String(p.display_name || ''));
      setPURL(String(p.base_url || ''));
      setPProto(p.protocol === 'anthropic' ? 'anthropic' : 'openai');
      setPTimeout(Number(p.timeout_seconds || 60));
    } else {
      setEditProvId(null);
      setPName('');
      setPURL('https://');
      setPProto('openai');
      setPTimeout(60);
    }
    setPKey('');
    setProvDrawerOpen(true);
  };

  const submitProviderDrawer = async (andDiscover = false) => {
    const urlErr = validateNamespaceURL(pURL);
    if (urlErr) {
      notify('bad', urlErr);
      return;
    }
    if (!pName.trim()) {
      notify('bad', '请填写供应商显示名称');
      return;
    }
    if (editProvId) {
      const updatedProv = {
        ...providers.find((p) => p.id === editProvId),
        id: editProvId,
        display_name: pName.trim(),
        base_url: pURL.trim(),
        protocol: pProto,
        timeout_seconds: Math.max(5, Math.min(600, pTimeout || 60)),
      };
      const next = providers.map((p) => (p.id === editProvId ? updatedProv : p));
      const { ok, revision: freshRev } = await commitProviders(
        next,
        mappings,
        pKey.trim() ? { [editProvId]: pKey.trim() } : {},
        `供应商「${pName.trim()}」已更新`,
      );
      if (ok) {
        setProvDrawerOpen(false);
        if (andDiscover) void discoverModels(updatedProv, freshRev);
      }
    } else {
      const identity = providerIdentity(providers);
      const created: Obj = {
        ...identity,
        display_name: pName.trim(),
        base_url: pURL.trim(),
        protocol: pProto,
        enabled: true,
        priority: providers.length,
        timeout_seconds: Math.max(5, Math.min(600, pTimeout || 60)),
        headers: {},
      };
      const { ok, revision: freshRev } = await commitProviders(
        [...providers, created],
        mappings,
        pKey.trim() ? { [identity.id]: pKey.trim() } : {},
        `已创建供应商「${pName.trim()}」`,
      );
      if (ok) {
        setProvDrawerOpen(false);
        if (andDiscover) void discoverModels(created, freshRev);
      }
    }
  };

  const discoverModels = async (p: Obj, revOverride?: number) => {
    setDiscProvider(p);
    setDiscCandidates([]);
    setDiscSelected([]);
    setDiscSearch('');
    setDiscPath('');
    setDiscLoading(true);
    setDiscOpen(true);
    try {
      const res = object(
        await withDeadline(
          (s) => request('/catalog/discover', 'POST', { provider_id: p.id, revision: revOverride ?? revision }, s),
          undefined,
          25000,
        ),
      );
      const models = Array.isArray(res.models) ? res.models.map(String) : [];
      setDiscCandidates(models);
      setDiscPath(String(res.path || ''));
      const existingSrc = new Set(
        mappings.filter((m) => m.source_provider === p.id).map((m) => String(m.source_model)),
      );
      setDiscSelected(models.filter((id) => !existingSrc.has(id)).slice(0, 12));
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setDiscLoading(false);
    }
  };

  const publishDiscovered = async () => {
    if (!discProvider || discSelected.length === 0) return;
    setSaving(true);
    try {
      const res = object(
        await withDeadline((s) =>
          request(
            '/catalog/publish',
            'POST',
            { provider_id: discProvider.id, revision, models: discSelected },
            s,
          ),
        ),
      );
      notify('ok', `已成功发布 ${Number(res.added ?? discSelected.length)} 个新模型`);
      setDiscOpen(false);
      await loadProviders();
      await u.readConfig();
    } catch (caught) {
      notify('bad', operationError(caught));
    } finally {
      setSaving(false);
    }
  };

  const removeProvider = async (p: Obj) => {
    if (!window.confirm(`确认删除供应商「${p.display_name || p.id}」及其关联的模型映射与密钥吗？`)) return;
    const nextProviders = providers.filter((x) => x.id !== p.id);
    const nextMappings = mappings.filter((m) => m.source_provider !== p.id);
    await commitProviders(nextProviders, nextMappings, {}, `已移除供应商「${p.display_name || p.id}」`);
  };

  const filteredPresets = presets.filter((p) => {
    if (presetCat !== 'all' && p.category !== presetCat) return false;
    if (presetSearch.trim()) {
      const q = presetSearch.trim().toLowerCase();
      return (
        p.name.toLowerCase().includes(q) ||
        p.description.toLowerCase().includes(q) ||
        p.base_url.toLowerCase().includes(q)
      );
    }
    return true;
  });

  const filteredMappings = mappings
    .map((m, idx) => ({ m, idx }))
    .filter(({ m }) => {
      if (providerFilter && m.source_provider !== providerFilter) return false;
      if (modelSearch.trim()) {
        const q = modelSearch.trim().toLowerCase();
        return (
          String(m.downstream_model || '').toLowerCase().includes(q) ||
          String(m.source_model || '').toLowerCase().includes(q)
        );
      }
      return true;
    });

  const filteredCandidates = discCandidates.filter((id) =>
    discSearch.trim() ? id.toLowerCase().includes(discSearch.trim().toLowerCase()) : true,
  );

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>上游供应商与模型目录</h1>
          <p>支持 14 个主流预设向导、自定义 HTTPS 端口与根地址接入，并通过 ESP32-S3 实时探测上游模型列表。</p>
        </div>
        <div className="u2-page-actions">
          <button type="button" className="u2-btn primary" disabled={saving || u.blocked} onClick={() => openPresetWizard()}>
            <V2Icon name="spark" size={15} />
            14 个预设向导
          </button>
          <button type="button" className="u2-btn" disabled={saving || u.blocked} onClick={() => openProviderDrawer()}>
            <V2Icon name="plus" size={15} />
            自定义上游
          </button>
          <button
            type="button"
            className="u2-btn ghost"
            disabled={saving || u.blocked}
            onClick={() =>
              void u.run(async () => {
                const res = object(await request('/providers/import-legacy', 'POST', { revision }));
                notify('ok', `已导入旧版配置，新增 ${Number(res.added_providers || 0)} 个供应商`);
                await loadProviders();
                await u.readConfig();
              }, '旧版单上游配置已导入。')
            }
          >
            导入旧版配置
          </button>
        </div>
      </header>

      {/* Providers Cards Grid */}
      <section className="u2-panel">
        <div className="u2-panel-head">
          <div>
            <h2 className="u2-panel-title">
              已接入供应商
              <Badge tone="accent">{providers.length} / 64</Badge>
            </h2>
            <p className="u2-panel-sub">修改或启用供应商后自动同步至 ESP32 开发板多目标 HTTPS 白名单。</p>
          </div>
          {dirty && (
            <div style={{ display: 'flex', gap: 8 }}>
              <button type="button" className="u2-btn ghost sm" disabled={saving} onClick={() => void loadProviders()}>
                放弃修改
              </button>
              <button
                type="button"
                className="u2-btn primary sm"
                disabled={saving}
                onClick={() => void commitProviders(providers, mappings)}
              >
                {saving ? '保存中…' : '保存全部改动'}
              </button>
            </div>
          )}
        </div>

        {loading && providers.length === 0 ? (
          <div className="u2-chart-empty" style={{ height: 140 }}>
            <span>正在加载供应商配置…</span>
          </div>
        ) : providers.length === 0 ? (
          <div className="u2-chart-empty" style={{ height: 150 }}>
            <span>尚未接入任何大模型供应商。点击右上角「14 个预设向导」或「自定义上游」开始。</span>
          </div>
        ) : (
          <div className="u2-provider-grid">
            {providers.map((p) => {
              const pid = String(p.id);
              const count = mappings.filter((m) => m.source_provider === pid).length;
              const enabled = p.enabled !== false;
              const isAnthropic = p.protocol === 'anthropic';
              const hasCred = Boolean(p.credential_set || p.ready);
              const deviceOnline = Boolean(u.state.connected && u.state.paired && u.state.device?.network?.connected);
              return (
                <div className={`u2-provider-card ${enabled ? '' : 'disabled'}`} key={pid}>
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                    <div style={{ minWidth: 0 }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <strong style={{ fontSize: 14 }}>{String(p.display_name || pid)}</strong>
                        <Badge tone={isAnthropic ? 'accent' : 'ok'}>{isAnthropic ? 'Anthropic' : 'OpenAI'}</Badge>
                        <Badge tone={hasCred ? 'ok' : 'warn'}>{hasCred ? '密钥已配置' : '待配置密钥'}</Badge>
                      </div>
                      <div className="u2-hint mono" style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {String(p.base_url || '')}
                      </div>
                    </div>
                    <ToggleSwitch
                      ariaLabel={`启用 ${p.display_name || pid}`}
                      checked={enabled}
                      onChange={(checked) => {
                        setProviders((prev) => prev.map((x) => (x.id === pid ? { ...x, enabled: checked } : x)));
                        setDirty(true);
                      }}
                    />
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', fontSize: 12, color: 'var(--text-secondary)' }}>
                    <span>
                      模型映射：<strong className="mono">{count}</strong> 个
                    </span>
                    <span className="mono">超时 {Number(p.timeout_seconds || 120)}s</span>
                  </div>

                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className="u2-btn primary sm"
                      disabled={saving || u.blocked || !deviceOnline || !hasCred}
                      title={
                        !deviceOnline
                          ? '请先连接开发板并确保外网已接通'
                          : !hasCred
                            ? '请先点击右侧「密钥」保存该供应商 API Key'
                            : '通过 ESP32 串口隧道自动拉取上游可用模型列表'
                      }
                      onClick={() => void discoverModels(p)}
                    >
                      <V2Icon name="search" size={13} />
                      探测模型
                    </button>
                    <button
                      type="button"
                      className="u2-btn sm"
                      onClick={() => {
                        setKeyTarget(p);
                        setKeyValue('');
                      }}
                    >
                      <V2Icon name="key" size={13} />
                      密钥
                    </button>
                    <button type="button" className="u2-btn sm" onClick={() => openProviderDrawer(p)}>
                      编辑
                    </button>
                    <button type="button" className="u2-btn danger sm" onClick={() => void removeProvider(p)}>
                      <V2Icon name="trash" size={13} />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Model Mappings Table */}
      <section className="u2-panel">
        <div className="u2-panel-head">
          <div>
            <h2 className="u2-panel-title">
              模型路由映射表
              <Badge>{mappings.length} 条</Badge>
            </h2>
            <p className="u2-panel-sub">OpenAI 上游模型自动兼容 Chat / Responses，并可零配置桥接给 Claude Code 使用。</p>
          </div>
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
            <input
              className="u2-input sm"
              style={{ width: 190 }}
              placeholder="筛选模型别名 / 原名…"
              value={modelSearch}
              onChange={(e) => setModelSearch(e.target.value)}
            />
            <select
              className="u2-select sm"
              style={{ width: 160 }}
              value={providerFilter}
              onChange={(e) => setProviderFilter(e.target.value)}
            >
              <option value="">全部供应商</option>
              {providers.map((p) => (
                <option key={String(p.id)} value={String(p.id)}>
                  {String(p.display_name || p.id)}
                </option>
              ))}
            </select>
            <button
              type="button"
              className="u2-btn sm"
              disabled={providers.length === 0}
              onClick={() => {
                setManProvider(String(providers[0]?.id || ''));
                setManSource('');
                setManAlias('');
                setManualOpen(true);
              }}
            >
              <V2Icon name="plus" size={13} />
              手动加模型
            </button>
          </div>
        </div>

        {filteredMappings.length === 0 ? (
          <div className="u2-chart-empty" style={{ height: 140 }}>
            <span>暂无匹配的模型映射。使用「探测模型」或「手动加模型」发布模型到切换台。</span>
          </div>
        ) : (
          <div className="u2-table-wrap">
            <table className="u2-table">
              <thead>
                <tr>
                  <th>启用</th>
                  <th>对外模型名 (Clients 使用)</th>
                  <th>上游原模型名</th>
                  <th>供应商</th>
                  <th>协议与能力</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredMappings.map(({ m, idx }) => {
                  const prov = providers.find((p) => p.id === m.source_provider);
                  const meta = object(m.metadata);
                  return (
                    <tr key={String(m.id || idx)}>
                      <td>
                        <ToggleSwitch
                          ariaLabel={`启用模型 ${m.downstream_model}`}
                          checked={m.enabled !== false}
                          onChange={(checked) => {
                            setMappings((prev) => prev.map((x, i) => (i === idx ? { ...x, enabled: checked } : x)));
                            setDirty(true);
                          }}
                        />
                      </td>
                      <td>
                        <input
                          className="u2-input sm mono"
                          value={String(m.downstream_model || '')}
                          onChange={(e) => {
                            const v = e.target.value;
                            setMappings((prev) => prev.map((x, i) => (i === idx ? { ...x, downstream_model: v } : x)));
                            setDirty(true);
                          }}
                        />
                      </td>
                      <td>
                        <input
                          className="u2-input sm mono"
                          value={String(m.source_model || '')}
                          onChange={(e) => {
                            const v = e.target.value;
                            setMappings((prev) => prev.map((x, i) => (i === idx ? { ...x, source_model: v } : x)));
                            setDirty(true);
                          }}
                        />
                      </td>
                      <td>{String(prov?.display_name || m.source_provider || '—')}</td>
                      <td>
                        <div style={{ display: 'flex', gap: 5, flexWrap: 'wrap', alignItems: 'center' }}>
                          <Badge tone={prov?.protocol === 'anthropic' ? 'accent' : 'ok'}>
                            {prov?.protocol === 'anthropic' ? 'Anthropic 原生' : 'OpenAI + Claude桥接'}
                          </Badge>
                          {number(meta.context_window) && (
                            <span className="u2-hint mono">{Math.round(Number(meta.context_window) / 1000)}K ctx</span>
                          )}
                        </div>
                      </td>
                      <td>
                        <div style={{ display: 'flex', gap: 6 }}>
                          <button
                            type="button"
                            className="u2-btn sm"
                            onClick={() => {
                              setMetaIndex(idx);
                              setMetaDraft({ ...(m.metadata || {}) });
                            }}
                          >
                            元数据
                          </button>
                          <button
                            type="button"
                            className="u2-btn danger sm"
                            onClick={() => {
                              setMappings((prev) => prev.filter((_, i) => i !== idx));
                              setDirty(true);
                            }}
                          >
                            删除
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Preset Wizard Drawer */}
      <Drawer
        open={presetOpen}
        title="14 个主流服务商快速接入向导"
        subtitle="选择预设或修改地址与端口，一步保存 API Key、写入白名单并发布默认模型。"
        onClose={() => setPresetOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setPresetOpen(false)}>
              取消
            </button>
            <button type="button" className="u2-btn primary" disabled={saving} onClick={() => void submitPresetWizard()}>
              {saving ? '正在保存…' : '保存并发布供应商'}
            </button>
          </>
        }
      >
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between' }}>
          <Segmented ariaLabel="预设分类" value={presetCat} onChange={setPresetCat} options={CATEGORY_OPTIONS} />
          <input
            className="u2-input sm"
            style={{ width: 170 }}
            placeholder="搜索预设名称…"
            value={presetSearch}
            onChange={(e) => setPresetSearch(e.target.value)}
          />
        </div>

        <div className="u2-preset-grid">
          {filteredPresets.map((p) => (
            <button
              type="button"
              key={p.id}
              className={`u2-preset-tile ${activePreset?.id === p.id ? 'active' : ''}`}
              onClick={() => openPresetWizard(p)}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 6 }}>
                <strong style={{ fontSize: 13 }}>{p.name}</strong>
                <Badge tone={p.protocol === 'anthropic' ? 'accent' : 'ok'}>{p.protocol}</Badge>
              </div>
              <span className="u2-hint" style={{ fontSize: 11 }}>
                {p.description}
              </span>
            </button>
          ))}
        </div>

        <div className="u2-form-grid">
          <div className="u2-field">
            <label>供应商名称</label>
            <input className="u2-input" value={wizName} onChange={(e) => setWizName(e.target.value)} />
          </div>
          <div className="u2-field">
            <label>原生协议</label>
            <select
              className="u2-select"
              value={wizProto}
              onChange={(e) => setWizProto(e.target.value === 'anthropic' ? 'anthropic' : 'openai')}
            >
              <option value="openai">OpenAI 兼容（自动支持 Claude 桥接）</option>
              <option value="anthropic">Anthropic 原生</option>
            </select>
          </div>
        </div>

        <div className="u2-field">
          <label>HTTPS Base URL（支持自定义端口与根地址）</label>
          <input className="u2-input mono" value={wizURL} onChange={(e) => setWizURL(e.target.value)} />
        </div>

        <div className="u2-field">
          <label>上游 API Key（仅存系统凭据库，绝不写入本地明文文件）</label>
          <input
            className="u2-input mono"
            type="password"
            autoComplete="new-password"
            placeholder="sk-..."
            value={wizKey}
            onChange={(e) => setWizKey(e.target.value)}
          />
        </div>

        {activePreset && activePreset.models.length > 0 && (
          <div className="u2-field">
            <label>选择默认发布的模型</label>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              {activePreset.models.map((m) => {
                const picked = wizModels.includes(m.id);
                return (
                  <button
                    type="button"
                    key={m.id}
                    className={`u2-btn sm ${picked ? 'primary' : ''}`}
                    onClick={() =>
                      setWizModels((prev) => (prev.includes(m.id) ? prev.filter((x) => x !== m.id) : [...prev, m.id]))
                    }
                  >
                    {m.id}
                  </button>
                );
              })}
            </div>
          </div>
        )}

        <div className="u2-field">
          <label>追加自定义模型 ID（可选）</label>
          <input
            className="u2-input mono"
            placeholder="例如 gpt-4.1 或 deepseek-r1"
            value={wizCustomModel}
            onChange={(e) => setWizCustomModel(e.target.value)}
          />
        </div>
      </Drawer>

      {/* Custom Provider Create/Edit Drawer */}
      <Drawer
        open={provDrawerOpen}
        title={editProvId ? '编辑上游供应商' : '添加自定义上游供应商'}
        subtitle="支持任意标准 HTTPS 域名或带端口号的中转/NewAPI 地址。"
        onClose={() => setProvDrawerOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setProvDrawerOpen(false)}>
              取消
            </button>
            <button type="button" className="u2-btn" disabled={saving} onClick={() => void submitProviderDrawer(false)}>
              {saving ? '保存中…' : '仅保存配置'}
            </button>
            <button type="button" className="u2-btn primary" disabled={saving} onClick={() => void submitProviderDrawer(true)}>
              {saving ? '保存中…' : '保存并探测模型'}
            </button>
          </>
        }
      >
        <div className="u2-field">
          <label>显示名称</label>
          <input className="u2-input" placeholder="例如 Azure Gateway" value={pName} onChange={(e) => setPName(e.target.value)} />
        </div>
        <div className="u2-field">
          <label>HTTPS Base URL</label>
          <input className="u2-input mono" placeholder="https://api.example.com/v1" value={pURL} onChange={(e) => setPURL(e.target.value)} />
          <span className="u2-hint">例如 https://host:3002 或 https://api.openai.com/v1（探测模型时会自动兼容根路径与 /v1）。</span>
        </div>
        <div className="u2-form-grid">
          <div className="u2-field">
            <label>上游协议</label>
            <select className="u2-select" value={pProto} onChange={(e) => setPProto(e.target.value === 'anthropic' ? 'anthropic' : 'openai')}>
              <option value="openai">OpenAI 兼容</option>
              <option value="anthropic">Anthropic 原生</option>
            </select>
          </div>
          <div className="u2-field">
            <label>响应超时（秒）</label>
            <input className="u2-input mono" type="number" min={5} max={600} value={pTimeout} onChange={(e) => setPTimeout(Number(e.target.value))} />
          </div>
        </div>
        <div className="u2-field">
          <label>{editProvId ? '更新 API Key（留空表示保留原密钥）' : 'API Key'}</label>
          <input className="u2-input mono" type="password" autoComplete="new-password" value={pKey} onChange={(e) => setPKey(e.target.value)} />
        </div>
      </Drawer>

      {/* Update Key Drawer */}
      <Drawer
        open={Boolean(keyTarget)}
        title={`更新密钥 · ${keyTarget?.display_name || ''}`}
        subtitle="密钥通过系统凭据管理器加密保管，写入后不会明文回显。"
        onClose={() => setKeyTarget(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setKeyTarget(null)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              disabled={saving || !keyValue.trim()}
              onClick={async () => {
                if (!keyTarget) return;
                setSaving(true);
                try {
                  await withDeadline((s) =>
                    request('/provider-credentials', 'POST', { provider_id: keyTarget.id, key: keyValue.trim() }, s),
                  );
                  await Promise.all([loadProviders(), u.readConfig()]);
                  notify('ok', `已更新「${keyTarget.display_name || keyTarget.id}」的上游密钥`);
                  setKeyTarget(null);
                  setKeyValue('');
                } catch (caught) {
                  notify('bad', operationError(caught));
                } finally {
                  setSaving(false);
                }
              }}
            >
              写入系统凭据库
            </button>
          </>
        }
      >
        <div className="u2-field">
          <label>新的上游 API Key</label>
          <input className="u2-input mono" type="password" autoComplete="new-password" value={keyValue} onChange={(e) => setKeyValue(e.target.value)} />
        </div>
      </Drawer>

      {/* Discover Models Drawer */}
      <Drawer
        open={discOpen}
        title={`通过 ESP32 探测模型 · ${discProvider?.display_name || ''}`}
        subtitle={discPath ? `实际命中的上游目录路径：${discPath}` : '所有探测流量严格经过开发板串口隧道'}
        onClose={() => setDiscOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setDiscOpen(false)}>
              关闭
            </button>
            <button type="button" className="u2-btn primary" disabled={saving || discSelected.length === 0} onClick={() => void publishDiscovered()}>
              发布选中的 {discSelected.length} 个模型
            </button>
          </>
        }
      >
        {discLoading ? (
          <div className="u2-chart-empty" style={{ height: 220 }}>
            <span>正在经 ESP32-S3 发起 HTTPS 目录拉取，请稍候…</span>
          </div>
        ) : discCandidates.length === 0 ? (
          <div className="u2-chart-empty" style={{ height: 220 }}>
            <span>未从上游获取到可用模型，或地址/密钥校验未通过。</span>
          </div>
        ) : (
          <>
            <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
              <input
                className="u2-input sm"
                placeholder={`过滤共 ${discCandidates.length} 个上游模型…`}
                value={discSearch}
                onChange={(e) => setDiscSearch(e.target.value)}
              />
              <button type="button" className="u2-btn sm" onClick={() => setDiscSelected(filteredCandidates)}>
                全选当前
              </button>
              <button type="button" className="u2-btn sm ghost" onClick={() => setDiscSelected([])}>
                清空
              </button>
            </div>
            <div className="u2-list-scroll" style={{ maxHeight: 460 }}>
              {filteredCandidates.map((id) => {
                const checked = discSelected.includes(id);
                return (
                  <label className={`u2-list-item ${checked ? 'active' : ''}`} key={id} style={{ flexDirection: 'row', alignItems: 'center', gap: 10 }}>
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={(e) =>
                        setDiscSelected((prev) => (e.target.checked ? [...prev, id] : prev.filter((x) => x !== id)))
                      }
                    />
                    <span className="mono">{id}</span>
                  </label>
                );
              })}
            </div>
          </>
        )}
      </Drawer>

      {/* Manual Mapping Drawer */}
      <Drawer
        open={manualOpen}
        title="手动添加模型映射"
        subtitle="适用于不上报 /models 列表或需要自定义对外别名的私有部署模型。"
        onClose={() => setManualOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setManualOpen(false)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              disabled={!manProvider || !manSource.trim()}
              onClick={async () => {
                const src = manSource.trim();
                const alias = manAlias.trim() || src;
                const next = [
                  ...mappings,
                  {
                    source_provider: manProvider,
                    source_model: src,
                    downstream_model: alias,
                    enabled: true,
                    order: mappings.length,
                  },
                ];
                const { ok } = await commitProviders(providers, next, {}, `已添加模型映射 ${alias}`);
                if (ok) setManualOpen(false);
              }}
            >
              添加并保存
            </button>
          </>
        }
      >
        <div className="u2-field">
          <label>所属供应商</label>
          <select className="u2-select" value={manProvider} onChange={(e) => setManProvider(e.target.value)}>
            {providers.map((p) => (
              <option key={String(p.id)} value={String(p.id)}>
                {String(p.display_name || p.id)} ({String(p.protocol)})
              </option>
            ))}
          </select>
        </div>
        <div className="u2-field">
          <label>上游原模型名 (source_model)</label>
          <input className="u2-input mono" placeholder="例如 gpt-4.1" value={manSource} onChange={(e) => setManSource(e.target.value)} />
        </div>
        <div className="u2-field">
          <label>对外模型别名 (downstream_model，可选)</label>
          <input className="u2-input mono" placeholder="默认与上游原模型名一致" value={manAlias} onChange={(e) => setManAlias(e.target.value)} />
        </div>
      </Drawer>

      {/* Model Metadata Drawer */}
      <Drawer
        open={metaIndex !== null}
        title="编辑模型能力元数据"
        subtitle="同步生成 Codex model_catalog_json 时的上下文与输出上限。"
        onClose={() => setMetaIndex(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setMetaIndex(null)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              onClick={() => {
                if (metaIndex === null) return;
                setMappings((prev) => prev.map((x, i) => (i === metaIndex ? { ...x, metadata: metaDraft } : x)));
                setDirty(true);
                setMetaIndex(null);
                notify('ok', '已暂存模型元数据修改，请点击「保存全部改动」提交。');
              }}
            >
              应用暂存
            </button>
          </>
        }
      >
        <div className="u2-form-grid">
          <div className="u2-field">
            <label>上下文窗口 (Context Window)</label>
            <input
              className="u2-input mono"
              type="number"
              value={metaDraft.context_window ?? ''}
              onChange={(e) => setMetaDraft((d) => ({ ...d, context_window: Number(e.target.value) || undefined }))}
            />
          </div>
          <div className="u2-field">
            <label>最大输出 (Max Output Tokens)</label>
            <input
              className="u2-input mono"
              type="number"
              value={metaDraft.max_output_tokens ?? ''}
              onChange={(e) => setMetaDraft((d) => ({ ...d, max_output_tokens: Number(e.target.value) || undefined }))}
            />
          </div>
        </div>
        <ToggleSwitch
          label="支持函数工具调用 (supports_tools)"
          checked={metaDraft.supports_tools !== false}
          onChange={(v) => setMetaDraft((d) => ({ ...d, supports_tools: v }))}
        />
      </Drawer>
    </>
  );
}
