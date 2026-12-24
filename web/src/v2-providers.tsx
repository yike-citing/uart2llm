import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { request, withDeadline } from './api';
import { ModelMetadata, ProviderPreset, operationError } from './aggregation';
import { Obj, number, object, providerIdentity, validateNamespaceURL } from './model';
import { mappingValidation, providerSnapshot, saveProviderFlow } from './provider-flow';
import { useUnsavedChanges } from './unsaved';
import {
  Badge,
  Banner,
  Card,
  Drawer,
  EmptyState,
  Field,
  Notify,
  PageHeader,
  Segmented,
  Spinner,
  ToggleSwitch,
  UIContext,
  V2Icon,
  useConfirm,
} from './v2-primitives';

const CATEGORY_OPTIONS: { id: string; label: string }[] = [
  { id: 'all', label: '全部' },
  { id: 'cn', label: '国内厂商' },
  { id: 'official', label: '官方直连' },
  { id: 'aggregator', label: '聚合与推理' },
  { id: 'custom', label: '自定义' },
];

/* ---------- Pure helpers (exported for tests) ---------- */

const VOLATILE_KEYS = new Set(['credential_set', 'ready']);

function comparable(x: Obj): string {
  const out: Obj = {};
  for (const k of Object.keys(x).sort()) {
    if (k.startsWith('_') || VOLATILE_KEYS.has(k)) continue;
    out[k] = x[k];
  }
  return JSON.stringify(out);
}

function diffCount(before: Obj[], after: Obj[], keyOf: (x: Obj, i: number) => string): number {
  const base = new Map(before.map((x, i) => [keyOf(x, i), comparable(x)]));
  const next = new Map(after.map((x, i) => [keyOf(x, i), comparable(x)]));
  let n = 0;
  for (const [k, v] of next) if (!base.has(k) || base.get(k) !== v) n++;
  for (const k of base.keys()) if (!next.has(k)) n++;
  return n;
}

/** Local-only key that survives edits to a mapping's visible fields. */
export const mappingKey = (m: Obj, i: number) => String(m._k ?? m.id ?? `idx-${i}`);

/** Number of staged (unsaved) provider + mapping changes relative to the loaded baseline. */
export function countPendingChanges(baselineProviders: Obj[], baselineMappings: Obj[], providers: Obj[], mappings: Obj[]): number {
  return diffCount(baselineProviders, providers, (p, i) => String(p.id ?? `p-${i}`)) + diffCount(baselineMappings, mappings, mappingKey);
}

/** Removes local bookkeeping fields before mappings are sent to the backend. */
export function stripLocalKeys(mappings: Obj[]): Obj[] {
  return mappings.map((m) => {
    const out: Obj = {};
    for (const k of Object.keys(m)) if (!k.startsWith('_')) out[k] = m[k];
    return out;
  });
}

function tagMappings(list: Obj[]): Obj[] {
  return list.map((m, i) => ({ ...m, _k: String(m.id ?? `m${i}`) }));
}

export function V2Providers({ ui: u, notify, onNavigate: _onNavigate }: { ui: UIContext; notify: Notify; onNavigate?: (page: string) => void }) {
  const confirm = useConfirm();
  const [providers, setProviders] = useState<Obj[]>([]);
  const [mappings, setMappings] = useState<Obj[]>([]);
  const [baselineProviders, setBaselineProviders] = useState<Obj[]>([]);
  const [baselineMappings, setBaselineMappings] = useState<Obj[]>([]);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [presets, setPresets] = useState<ProviderPreset[]>([]);

  const [modelSearch, setModelSearch] = useState('');
  const [providerFilter, setProviderFilter] = useState('');

  // Preset wizard
  const [presetOpen, setPresetOpen] = useState(false);
  const [presetCat, setPresetCat] = useState('all');
  const [presetSearch, setPresetSearch] = useState('');
  const [activePreset, setActivePreset] = useState<ProviderPreset | null>(null);
  const [wizName, setWizName] = useState('');
  const [wizURL, setWizURL] = useState('');
  const [wizProto, setWizProto] = useState<'openai' | 'anthropic'>('openai');
  const [wizKey, setWizKey] = useState('');
  const [showWizKey, setShowWizKey] = useState(false);
  const [wizModels, setWizModels] = useState<string[]>([]);
  const [wizCustomModel, setWizCustomModel] = useState('');
  const [wizErrors, setWizErrors] = useState<Record<string, string>>({});
  const wizKeyRef = useRef<HTMLInputElement | null>(null);

  // Provider create / edit
  const [provDrawerOpen, setProvDrawerOpen] = useState(false);
  const [editProvId, setEditProvId] = useState<string | null>(null);
  const [pName, setPName] = useState('');
  const [pURL, setPURL] = useState('');
  const [pProto, setPProto] = useState<'openai' | 'anthropic'>('openai');
  const [pTimeout, setPTimeout] = useState('60');
  const [pKey, setPKey] = useState('');
  const [showProvKey, setShowProvKey] = useState(false);
  const [pErrors, setPErrors] = useState<Record<string, string>>({});

  // Credential
  const [keyTarget, setKeyTarget] = useState<Obj | null>(null);
  const [keyValue, setKeyValue] = useState('');
  const [showCredKey, setShowCredKey] = useState(false);

  // Discovery
  const [discOpen, setDiscOpen] = useState(false);
  const [discProvider, setDiscProvider] = useState<Obj | null>(null);
  const [discLoading, setDiscLoading] = useState(false);
  const [discCandidates, setDiscCandidates] = useState<string[]>([]);
  const [discSelected, setDiscSelected] = useState<string[]>([]);
  const [discSearch, setDiscSearch] = useState('');
  const [discPath, setDiscPath] = useState('');
  const discAbortRef = useRef<AbortController | null>(null);

  // Metadata
  const [metaKey, setMetaKey] = useState<string | null>(null);
  const [metaDraft, setMetaDraft] = useState<ModelMetadata>({});

  // Manual mapping
  const [manualOpen, setManualOpen] = useState(false);
  const [manProvider, setManProvider] = useState('');
  const [manSource, setManSource] = useState('');
  const [manAlias, setManAlias] = useState('');

  const pendingCount = useMemo(
    () => countPendingChanges(baselineProviders, baselineMappings, providers, mappings),
    [baselineProviders, baselineMappings, providers, mappings],
  );
  const dirty = pendingCount > 0;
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
      const tagged = tagMappings(snap.model_mappings);
      setProviders(snap.providers);
      setBaselineProviders(snap.providers);
      setMappings(tagged);
      setBaselineMappings(tagged);
      setRevision(rev);
      if (preRes && Array.isArray((preRes as { presets?: ProviderPreset[] }).presets)) setPresets((preRes as { presets: ProviderPreset[] }).presets);
      return rev;
    } catch (caught) {
      notify('bad', operationError(caught));
      return revision;
    } finally {
      setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [notify]);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  useEffect(() => {
    return () => {
      discAbortRef.current?.abort();
    };
  }, []);

  const parentRev = Number(u.config.revision || 0);
  useEffect(() => {
    if (!loading && !saving && !dirty && parentRev > 0 && revision > 0 && parentRev !== revision) {
      void loadProviders();
    }
  }, [parentRev, revision, loading, saving, dirty, loadProviders]);

  /** Refreshes credential flags without discarding staged edits. */
  const refreshCredentialFlags = async () => {
    const snap = providerSnapshot(await withDeadline((s) => request('/providers', 'GET', undefined, s)));
    if (snap.revision !== undefined) setRevision(snap.revision);
    const flags = new Map(snap.providers.map((p) => [String(p.id), { credential_set: p.credential_set, ready: p.ready }]));
    const merge = (list: Obj[]) => list.map((p) => (flags.has(String(p.id)) ? { ...p, ...flags.get(String(p.id)) } : p));
    setProviders(merge);
    setBaselineProviders(merge);
  };

  const commitProviders = async (
    nextProviders: Obj[],
    nextMappings: Obj[],
    credDraft: Record<string, string> = {},
    successText = '配置已保存，并已同步到开发板目标白名单。',
    label = '正在保存模型服务配置',
  ): Promise<{ ok: boolean; revision: number; credFailed: boolean }> => {
    const strippedMappings = stripLocalKeys(nextMappings);
    const vErr = mappingValidation(strippedMappings, nextProviders);
    if (vErr) {
      notify('bad', vErr);
      return { ok: false, revision, credFailed: false };
    }
    let nextRev = revision;
    let credFailed = false;
    setSaving(true);
    const ok = await u.run(
      async () => {
        try {
          const result = await saveProviderFlow({
            request: (p, m, b) => withDeadline((s) => request(p, m, b, s)),
            providers: nextProviders,
            mappings: strippedMappings,
            baselineProviders,
            credentialDraft: credDraft,
            revision,
            refreshParent: async () => {
              await u.readConfig();
            },
          });
          if (result.credentialFailures.length) {
            credFailed = true;
            notify('bad', `服务商已保存，但密钥保存失败：${result.credentialFailures.join('；')}`);
          } else {
            notify('ok', successText);
          }
        } catch (caught) {
          throw new Error(operationError(caught));
        }
        nextRev = await loadProviders();
      },
      '',
      label,
    );
    setSaving(false);
    return { ok, revision: nextRev, credFailed };
  };

  /**
   * Every action that writes the whole catalog also persists staged edits.
   * Ask first instead of silently including them.
   */
  const guardCommit = async (opts?: { title: string; message?: string; confirmText?: string; tone?: 'danger' | 'primary' }): Promise<boolean> => {
    if (!dirty) return opts ? confirm(opts) : true;
    const note = `当前还有 ${pendingCount} 项未保存的改动，是否一并保存？`;
    return confirm({
      title: opts?.title || '一并保存未保存的改动？',
      message: opts?.message ? `${opts.message}\n\n${note}` : note,
      confirmText: opts?.confirmText ? `${opts.confirmText}并保存改动` : '一并保存',
      tone: opts?.tone,
    });
  };

  const discardChanges = () => {
    setProviders(baselineProviders);
    setMappings(baselineMappings);
  };

  /* ---------- Preset wizard ---------- */
  const presetVendorKey = (p: ProviderPreset) => {
    if (p.id === 'deepseek-openai' || p.id === 'deepseek-anthropic') return 'deepseek';
    if (p.id === 'zhipu-openai' || p.id === 'zhipu-anthropic') return 'zhipu';
    return p.id;
  };
  const presetDisplayTitle = (p: ProviderPreset) => {
    const vk = presetVendorKey(p);
    const titles: Record<string, string> = {
      deepseek: 'DeepSeek',
      zhipu: '智谱 GLM',
      'anthropic-official': 'Anthropic 官方',
      'openai-official': 'OpenAI 官方',
      siliconflow: '硅基流动',
      dashscope: '阿里云百炼',
      volcengine: '火山方舟',
      'minimax-anthropic': 'MiniMax',
      'custom-openai': '自定义 OpenAI',
      'custom-anthropic': '自定义 Anthropic',
      moonshot: 'Moonshot Kimi',
      openrouter: 'OpenRouter',
    };
    return titles[vk] || p.name;
  };
  const siblingPresets = (p: ProviderPreset | null) => {
    if (!p) return [];
    const vk = presetVendorKey(p);
    return presets.filter((x) => presetVendorKey(x) === vk);
  };
  const applyPresetSelection = (picked: ProviderPreset | null, scrollToKey = false) => {
    setActivePreset(picked);
    if (picked) {
      setWizName(presetDisplayTitle(picked));
      setWizURL(picked.base_url);
      setWizProto(picked.protocol);
      setWizModels(picked.models.map((m) => m.id));
    } else {
      setWizName('');
      setWizURL('');
      setWizProto('openai');
      setWizModels([]);
    }
    setWizErrors({});
    if (scrollToKey) {
      setTimeout(() => {
        wizKeyRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        wizKeyRef.current?.focus();
      }, 40);
    }
  };
  const openPresetWizard = (preset?: ProviderPreset) => {
    const picked = preset || activePreset || presets.find((x) => x.id === 'deepseek-openai') || presets[0] || null;
    applyPresetSelection(picked, false);
    setWizKey('');
    setWizCustomModel('');
    setPresetOpen(true);
  };

  const submitPresetWizard = async () => {
    const errors: Record<string, string> = {};
    if (!wizName.trim()) errors.name = '请填写服务商名称';
    const urlErr = validateNamespaceURL(wizURL);
    if (urlErr) errors.url = urlErr;
    if (!wizKey.trim()) errors.key = '请粘贴该服务商的 API Key';
    setWizErrors(errors);
    if (Object.keys(errors).length) {
      if (errors.key && !errors.name && !errors.url) {
        wizKeyRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' });
        wizKeyRef.current?.focus();
      }
      return;
    }
    if (!(await guardCommit())) return;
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
    if (wizCustomModel.trim() && !modelIds.includes(wizCustomModel.trim())) modelIds.push(wizCustomModel.trim());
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
    const { ok, credFailed } = await commitProviders(
      [...providers, nextProvider],
      [...mappings, ...newMappings],
      wizKey.trim() ? { [identity.id]: wizKey.trim() } : {},
      `已接入「${wizName.trim()}」并发布 ${newMappings.length} 个模型。`,
      `正在接入 ${wizName.trim()}`,
    );
    if (ok && !credFailed) setPresetOpen(false);
  };

  /* ---------- Provider create / edit ---------- */
  const openProviderDrawer = (p?: Obj) => {
    if (p) {
      setEditProvId(String(p.id));
      setPName(String(p.display_name || ''));
      setPURL(String(p.base_url || ''));
      setPProto(p.protocol === 'anthropic' ? 'anthropic' : 'openai');
      setPTimeout(String(Number(p.timeout_seconds || 60)));
    } else {
      setEditProvId(null);
      setPName('');
      setPURL('');
      setPProto('openai');
      setPTimeout('60');
    }
    setPKey('');
    setPErrors({});
    setProvDrawerOpen(true);
  };

  const submitProviderDrawer = async (andDiscover = false) => {
    const errors: Record<string, string> = {};
    if (!pName.trim()) errors.name = '请填写显示名称';
    const urlErr = validateNamespaceURL(pURL);
    if (urlErr) errors.url = urlErr;
    const timeout = Number(pTimeout);
    if (!pTimeout.trim() || !Number.isInteger(timeout) || timeout < 5 || timeout > 600) errors.timeout = '超时需为 5–600 之间的整数秒';
    setPErrors(errors);
    if (Object.keys(errors).length) return;
    if (!(await guardCommit())) return;
    if (editProvId) {
      const updated = { ...providers.find((p) => p.id === editProvId), id: editProvId, display_name: pName.trim(), base_url: pURL.trim(), protocol: pProto, timeout_seconds: timeout };
      const { ok, revision: freshRev, credFailed } = await commitProviders(
        providers.map((p) => (p.id === editProvId ? updated : p)),
        mappings,
        pKey.trim() ? { [editProvId]: pKey.trim() } : {},
        `服务商「${pName.trim()}」已更新。`,
      );
      if (ok && !credFailed) {
        setProvDrawerOpen(false);
        if (andDiscover) void discoverModels(updated, freshRev);
      }
    } else {
      const identity = providerIdentity(providers);
      const created: Obj = { ...identity, display_name: pName.trim(), base_url: pURL.trim(), protocol: pProto, enabled: true, priority: providers.length, timeout_seconds: timeout, headers: {} };
      const { ok, revision: freshRev, credFailed } = await commitProviders(
        [...providers, created],
        mappings,
        pKey.trim() ? { [identity.id]: pKey.trim() } : {},
        `已添加服务商「${pName.trim()}」。`,
      );
      if (ok && !credFailed) {
        setProvDrawerOpen(false);
        if (andDiscover) void discoverModels(created, freshRev);
      } else if (ok && credFailed) {
        // Provider itself was created; switch drawer into edit mode so retrying updates the key in-place.
        setEditProvId(identity.id);
      }
    }
  };

  /* ---------- Discovery ---------- */
  const closeDiscDrawer = () => {
    discAbortRef.current?.abort();
    discAbortRef.current = null;
    setDiscLoading(false);
    setDiscOpen(false);
  };

  const discoverModels = async (p: Obj, revOverride?: number) => {
    discAbortRef.current?.abort();
    const controller = new AbortController();
    discAbortRef.current = controller;
    setDiscProvider(p);
    setDiscCandidates([]);
    setDiscSelected([]);
    setDiscSearch('');
    setDiscPath('');
    setDiscLoading(true);
    setDiscOpen(true);
    try {
      const res = object(
        await withDeadline((s) => request('/catalog/discover', 'POST', { provider_id: p.id, revision: revOverride ?? revision }, s), controller.signal, 25000),
      );
      if (controller.signal.aborted) return;
      const found = Array.isArray(res.models) ? res.models.map(String) : [];
      setDiscCandidates(found);
      setDiscPath(String(res.path || ''));
      const existing = new Set(mappings.filter((m) => m.source_provider === p.id).map((m) => String(m.source_model)));
      setDiscSelected(found.filter((id) => !existing.has(id)).slice(0, 12));
    } catch (caught) {
      if (controller.signal.aborted || (caught as Error)?.name === 'AbortError') return;
      notify('bad', operationError(caught));
    } finally {
      if (discAbortRef.current === controller) {
        discAbortRef.current = null;
        setDiscLoading(false);
      }
    }
  };

  const publishDiscovered = async () => {
    if (!discProvider || discSelected.length === 0) return;
    let rev = revision;
    if (dirty) {
      if (!(await guardCommit())) return;
      const saved = await commitProviders(providers, mappings, {}, '未保存的改动已保存。');
      if (!saved.ok) return;
      rev = saved.revision;
    }
    setSaving(true);
    const ok = await u.run(
      async () => {
        try {
          const res = object(await withDeadline((s) => request('/catalog/publish', 'POST', { provider_id: discProvider.id, revision: rev, models: discSelected }, s)));
          notify('ok', `已发布 ${Number(res.added ?? discSelected.length)} 个模型。`);
        } catch (caught) {
          throw new Error(operationError(caught));
        }
        await loadProviders();
        await u.readConfig();
      },
      '',
      '正在发布模型',
    );
    setSaving(false);
    if (ok) setDiscOpen(false);
  };

  /* ---------- Delete / import ---------- */
  const removeProvider = async (p: Obj) => {
    const name = String(p.display_name || p.id);
    const ok = await guardCommit({
      title: `删除服务商「${name}」？`,
      message: '它的模型映射和已保存的 API Key 会一起删除，正在使用这些模型的工具将无法继续调用。',
      confirmText: '删除',
      tone: 'danger',
    });
    if (!ok) return;
    await commitProviders(
      providers.filter((x) => x.id !== p.id),
      mappings.filter((m) => m.source_provider !== p.id),
      {},
      `已删除服务商「${name}」。`,
      `正在删除 ${name}`,
    );
  };

  const importLegacy = async () => {
    const ok = await confirm({
      title: '导入旧版单上游配置？',
      message: dirty ? `导入后会重新读取配置，当前 ${pendingCount} 项未保存的改动将被放弃。` : '会把旧版本中的 OpenAI / Anthropic 上游设置转换为服务商条目。',
      confirmText: dirty ? '放弃改动并导入' : '导入',
      tone: dirty ? 'danger' : 'primary',
    });
    if (!ok) return;
    await u.run(
      async () => {
        const res = object(await request('/providers/import-legacy', 'POST', { revision }));
        const addedCount = Number(res.imported ?? res.added_providers ?? 0);
        notify('ok', `已导入旧版配置，新增 ${addedCount} 个服务商。`);
        await loadProviders();
        await u.readConfig();
      },
      '',
      '正在导入旧版配置',
    );
  };

  /* ---------- Derived ---------- */
  const groupedPresets = useMemo(() => {
    const seen = new Set<string>();
    const out: ProviderPreset[] = [];
    for (const p of presets) {
      const vk = presetVendorKey(p);
      if (seen.has(vk)) continue;
      seen.add(vk);
      const preferred = presets.find((x) => presetVendorKey(x) === vk && x.protocol === 'openai') || p;
      out.push(preferred);
    }
    return out;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [presets]);
  const filteredPresets = groupedPresets.filter((p) => {
    if (presetCat !== 'all' && p.category !== presetCat) return false;
    const q = presetSearch.trim().toLowerCase();
    return !q || p.name.toLowerCase().includes(q) || presetDisplayTitle(p).toLowerCase().includes(q) || p.description.toLowerCase().includes(q) || p.base_url.toLowerCase().includes(q);
  });
  const activeSiblings = siblingPresets(activePreset);
  const editingCapMapping = useMemo(
    () => (metaKey === null ? null : mappings.find((m, i) => mappingKey(m, i) === metaKey) || null),
    [mappings, metaKey],
  );

  const baselineByKey = useMemo(() => new Map(baselineMappings.map((m, i) => [mappingKey(m, i), comparable(m)])), [baselineMappings]);
  const filteredMappings = mappings
    .map((m, idx) => ({ m, idx, key: mappingKey(m, idx) }))
    .filter(({ m }) => {
      if (providerFilter && m.source_provider !== providerFilter) return false;
      const q = modelSearch.trim().toLowerCase();
      return !q || String(m.downstream_model || '').toLowerCase().includes(q) || String(m.source_model || '').toLowerCase().includes(q);
    });

  const updateMapping = (key: string, patch: Obj) => setMappings((prev) => prev.map((x, i) => (mappingKey(x, i) === key ? { ...x, ...patch } : x)));

  const deviceOnline = Boolean(u.state.connected && u.state.paired && u.state.device?.network?.connected);
  const existingForDisc = new Set(mappings.filter((m) => discProvider && m.source_provider === discProvider.id).map((m) => String(m.source_model)));
  const filteredCandidates = discCandidates.filter((id) => !discSearch.trim() || id.toLowerCase().includes(discSearch.trim().toLowerCase()));
  const busy = saving || u.blocked;

  return (
    <div className="stack-lg">
      <PageHeader
        title="模型服务"
        subtitle="接入大模型服务商并发布可用模型；所有请求都经开发板加密转发，API Key 只保存在本机凭据库。"
        actions={
          <>
            {providers.length > 0 && (
              <button type="button" className="u2-btn ghost" disabled={busy} onClick={() => void importLegacy()}>
                导入旧版配置
              </button>
            )}
            <button type="button" className="u2-btn" disabled={busy} onClick={() => openProviderDrawer()}>
              <V2Icon name="plus" size={15} />
              自定义接入
            </button>
            {(providers.length > 0 || loading) && (
              <button type="button" className="u2-btn primary" disabled={busy} onClick={() => openPresetWizard()}>
                <V2Icon name="spark" size={15} />
                从预设添加
              </button>
            )}
          </>
        }
      />

      {loading && providers.length === 0 ? (
        <div className="grid-auto">
          {[0, 1, 2].map((i) => (
            <div key={i} className="u2-card">
              <div className="u2-skeleton" style={{ height: 18, width: '50%' }} />
              <div className="u2-skeleton" style={{ height: 12 }} />
              <div className="u2-skeleton" style={{ height: 30 }} />
            </div>
          ))}
        </div>
      ) : providers.length === 0 ? (
        <EmptyState
          icon="layers"
          title="还没有接入任何模型服务"
          text="从 10 家主流厂商预设（含双协议模板）与 2 套自定义模板中选择（DeepSeek、Kimi、通义千问、智谱、OpenAI、Anthropic 等），或填写任意兼容接口。"
          action={
            <button type="button" className="u2-btn primary" disabled={busy} onClick={() => openPresetWizard()}>
              从预设添加
            </button>
          }
        />
      ) : (
        <section className="stack">
          <div className="row-between">
            <span className="u2-section-label">服务商 · {providers.length}</span>
          </div>
          <div className="grid-auto">
            {providers.map((p) => {
              const pid = String(p.id);
              const count = mappings.filter((m) => m.source_provider === pid).length;
              const enabled = p.enabled !== false;
              const hasCred = Boolean(p.credential_set || p.ready);
              const canDiscover = deviceOnline && hasCred;
              const discoverHint = !hasCred ? '请先保存 API Key' : !deviceOnline ? '开发板联网后才能探测模型' : '经开发板拉取上游模型列表';
              const next = !hasCred ? 'key' : count === 0 ? 'discover' : 'ready';
              return (
                <article key={pid} className={`u2-card u2-provider-card ${enabled ? '' : 'disabled'}`}>
                  <div className="row-between items-start">
                    <div className="stack-xs" style={{ minWidth: 0 }}>
                      <div className="row wrap">
                        <strong className="u2-provider-name truncate">{String(p.display_name || pid)}</strong>
                        <Badge tone={p.protocol === 'anthropic' ? 'accent' : 'neutral'}>{p.protocol === 'anthropic' ? 'Anthropic' : 'OpenAI 兼容'}</Badge>
                      </div>
                      <span className="u2-hint mono truncate" title={String(p.base_url || '')}>
                        {String(p.base_url || '')}
                      </span>
                    </div>
                    <ToggleSwitch
                      ariaLabel={`启用 ${p.display_name || pid}`}
                      checked={enabled}
                      disabled={busy}
                      onChange={(checked) => {
                        setProviders((prev) => prev.map((x) => (x.id === pid ? { ...x, enabled: checked } : x)));
                        if (!checked) {
                          setMappings((prev) => prev.map((m) => (m.source_provider === pid && m.enabled !== false ? { ...m, enabled: false } : m)));
                        }
                      }}
                    />
                  </div>

                  <div className="u2-provider-status">
                    <span className={`row-sm ${hasCred ? 'text-ok' : 'text-warn'}`}>
                      <V2Icon name={hasCred ? 'check-circle' : 'key'} size={14} />
                      {hasCred ? '密钥已保存' : '待配置密钥'}
                    </span>
                    <span className="muted">·</span>
                    <span className="secondary">
                      {count} 个模型 · 超时 {Number(p.timeout_seconds || 120)}s
                    </span>
                  </div>

                  {next !== 'ready' && (
                    <p className="u2-hint">
                      下一步：{next === 'key' ? '保存该服务商的 API Key。' : deviceOnline ? '探测并发布可用模型。' : '开发板联网后探测模型，或手动添加模型。'}
                    </p>
                  )}

                  <div className="row mt-auto" style={{ gap: 4, flexWrap: 'nowrap' }}>
                    {next === 'key' ? (
                      <button
                        type="button"
                        className="u2-btn primary sm"
                        disabled={busy}
                        onClick={() => {
                          setKeyTarget(p);
                          setKeyValue('');
                        }}
                      >
                        <V2Icon name="key" size={13} />
                        配置密钥
                      </button>
                    ) : (
                      <button type="button" className={`u2-btn sm ${next === 'discover' ? 'primary' : ''}`} disabled={busy || !canDiscover} title={discoverHint} onClick={() => void discoverModels(p)}>
                        <V2Icon name="search" size={13} />
                        {!deviceOnline && hasCred ? '探测（需连板）' : '探测模型'}
                      </button>
                    )}
                    <span className="grow" />
                    <button
                      type="button"
                      className="u2-btn ghost sm"
                      style={{ padding: '0 8px' }}
                      title="更新密钥"
                      aria-label={`更新 ${p.display_name || pid} 的密钥`}
                      disabled={busy}
                      onClick={() => {
                        setKeyTarget(p);
                        setKeyValue('');
                      }}
                    >
                      <V2Icon name="key" size={14} />
                      密钥
                    </button>
                    <button
                      type="button"
                      className="u2-btn ghost sm"
                      style={{ padding: '0 8px' }}
                      title="编辑"
                      aria-label={`编辑 ${p.display_name || pid}`}
                      disabled={busy}
                      onClick={() => openProviderDrawer(p)}
                    >
                      <V2Icon name="edit" size={14} />
                      编辑
                    </button>
                    <button type="button" className="u2-btn ghost sm icon-only u2-danger-icon" title="删除" aria-label={`删除 ${p.display_name || pid}`} disabled={busy} onClick={() => void removeProvider(p)}>
                      <V2Icon name="trash" size={14} />
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
        </section>
      )}

      {providers.length > 0 && (
        <Card
          variant="flush"
          title={
            <>
              已发布的模型 <Badge>{mappings.length}</Badge>
            </>
          }
          sub="对外名称是编程工具和 AI 对话中看到的模型名；点击名称即可行内编辑，修改后点击底部「保存」生效。"
          actions={
            <div className="row wrap">
              <input className="u2-input sm u2-provider-search" placeholder="搜索模型" aria-label="搜索模型" value={modelSearch} onChange={(e) => setModelSearch(e.target.value)} />
              <select className="u2-select sm u2-provider-filter" aria-label="按服务商筛选" value={providerFilter} onChange={(e) => setProviderFilter(e.target.value)}>
                <option value="">全部服务商</option>
                {providers.map((p) => (
                  <option key={String(p.id)} value={String(p.id)}>
                    {String(p.display_name || p.id)}
                  </option>
                ))}
              </select>
              <button
                type="button"
                className="u2-btn sm"
                disabled={busy}
                onClick={() => {
                  setManProvider(String(providers[0]?.id || ''));
                  setManSource('');
                  setManAlias('');
                  setManualOpen(true);
                }}
              >
                <V2Icon name="plus" size={13} />
                手动添加
              </button>
            </div>
          }
        >
          {filteredMappings.length === 0 ? (
            <div className="u2-provider-empty">
              <EmptyState
                compact
                text={mappings.length === 0 ? '还没有发布模型：点击服务商卡片上的「探测模型」，或手动添加。' : '没有匹配的模型。'}
              />
            </div>
          ) : (
            <div className="u2-table-wrap">
              <table className="u2-table u2-mapping-table">
                <thead>
                  <tr>
                    <th>启用</th>
                    <th>对外名称</th>
                    <th>上游模型</th>
                    <th>服务商</th>
                    <th>能力</th>
                    <th className="num">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredMappings.map(({ m, key }) => {
                    const prov = providers.find((p) => p.id === m.source_provider);
                    const meta = object(m.metadata);
                    const changed = baselineByKey.get(key) !== comparable(m);
                    return (
                      <tr key={key} className={changed ? 'u2-row-changed' : undefined}>
                        <td>
                          <ToggleSwitch ariaLabel={`启用模型 ${m.downstream_model}`} checked={m.enabled !== false} disabled={busy} onChange={(checked) => updateMapping(key, { enabled: checked })} />
                        </td>
                        <td>
                          <input className="u2-input sm mono" aria-label="对外名称" title={String(m.downstream_model || '')} value={String(m.downstream_model || '')} disabled={busy} onChange={(e) => updateMapping(key, { downstream_model: e.target.value })} />
                          <span className="u2-mapping-sub mono" title={`${String(prov?.display_name || m.source_provider || '')} · ${String(m.source_model || '')}`}>
                            {String(prov?.display_name || m.source_provider || '—')} · {String(m.source_model || '')}
                          </span>
                        </td>
                        <td>
                          <input className="u2-input sm mono" aria-label="上游模型名" title={String(m.source_model || '')} value={String(m.source_model || '')} disabled={busy} onChange={(e) => updateMapping(key, { source_model: e.target.value })} />
                        </td>
                        <td className="nowrap">{String(prov?.display_name || m.source_provider || '—')}</td>
                        <td>
                          <div className="row-sm wrap">
                            <Badge tone={prov?.protocol === 'anthropic' ? 'accent' : 'neutral'}>{prov?.protocol === 'anthropic' ? 'Anthropic' : 'OpenAI · 可桥接'}</Badge>
                            {number(meta.context_window) ? <span className="u2-hint mono">{Math.round(Number(meta.context_window) / 1000)}K</span> : null}
                          </div>
                        </td>
                        <td className="num">
                          <div className="row-end">
                            <button
                              type="button"
                              className="u2-btn ghost sm"
                              disabled={busy}
                              onClick={() => {
                                setMetaKey(key);
                                setMetaDraft({ ...(m.metadata || {}) });
                              }}
                            >
                              能力参数
                            </button>
                            <button
                              type="button"
                              className="u2-btn ghost sm icon-only u2-danger-icon"
                              aria-label={`删除模型 ${m.downstream_model}`}
                              disabled={busy}
                              onClick={() => setMappings((prev) => prev.filter((x, i) => mappingKey(x, i) !== key))}
                            >
                              <V2Icon name="trash" size={14} />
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
        </Card>
      )}

      {dirty && (
        <div className="u2-savebar" role="region" aria-label="未保存的改动">
          <span className="row">
            <V2Icon name="info" size={16} />
            有 <strong>{pendingCount}</strong> 项未保存的改动
          </span>
          <span className="row">
            <button type="button" className="u2-btn ghost sm" disabled={busy} onClick={discardChanges}>
              放弃
            </button>
            <button type="button" className="u2-btn primary sm" disabled={busy} onClick={() => void commitProviders(providers, mappings)}>
              {saving ? '保存中…' : '保存'}
            </button>
          </span>
        </div>
      )}

      {/* Preset wizard */}
      <Drawer
        open={presetOpen}
        title="从预设添加服务商"
        subtitle="选择预设后填写 API Key，一步完成接入、加入开发板白名单并发布默认模型。"
        width={720}
        onClose={() => setPresetOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setPresetOpen(false)}>
              取消
            </button>
            <button type="button" className="u2-btn primary" disabled={busy} onClick={() => void submitPresetWizard()}>
              {saving ? '正在保存…' : '保存并发布'}
            </button>
          </>
        }
      >
        <div className="row-between wrap">
          <Segmented ariaLabel="预设分类" value={presetCat} onChange={setPresetCat} options={CATEGORY_OPTIONS} />
          <input className="u2-input sm u2-provider-search" placeholder="搜索预设" aria-label="搜索预设" value={presetSearch} onChange={(e) => setPresetSearch(e.target.value)} />
        </div>
        <div className="u2-preset-grid" role="radiogroup" aria-label="服务商预设">
          {filteredPresets.map((p) => {
            const vk = presetVendorKey(p);
            const isSelected = activePreset ? presetVendorKey(activePreset) === vk : false;
            const variants = presets.filter((x) => presetVendorKey(x) === vk);
            return (
              <button
                type="button"
                key={vk}
                role="radio"
                aria-checked={isSelected}
                title={p.description}
                className={`u2-preset-tile ${isSelected ? 'active' : ''}`}
                onClick={() => applyPresetSelection(variants.find((x) => x.protocol === 'openai') || p, true)}
              >
                <span className="row-between">
                  <strong className="truncate">{presetDisplayTitle(p)}</strong>
                  <Badge tone={p.protocol === 'anthropic' ? 'accent' : 'neutral'}>
                    {variants.length > 1 ? '双协议' : p.protocol === 'anthropic' ? 'Anthropic' : 'OpenAI'}
                  </Badge>
                </span>
              </button>
            );
          })}
          {filteredPresets.length === 0 && <p className="u2-hint">没有匹配的预设。</p>}
        </div>
        {activePreset?.description && (
          <div className="stack-xs">
            <span className="u2-hint">{activePreset.description}</span>
            {!deviceOnline && <span className="u2-hint">当前未连接开发板，保存后将在连板时自动同步白名单。</span>}
          </div>
        )}
        <hr className="u2-divider" />
        <Field label="API Key（必填）" hint="只保存在系统凭据库，不会写入明文文件。" error={wizErrors.key} htmlFor="wiz-key">
          <div className="u2-gate-pass-wrap">
            <input
              ref={wizKeyRef}
              id="wiz-key"
              data-autofocus
              className={`u2-input mono ${wizErrors.key ? 'invalid' : ''}`}
              type={showWizKey ? 'text' : 'password'}
              autoComplete="new-password"
              placeholder={
                activePreset && presetVendorKey(activePreset) === 'zhipu'
                  ? '粘贴智谱 API Key（格式如 id.secret）'
                  : activePreset?.protocol === 'anthropic'
                    ? 'sk-ant-…'
                    : 'sk-…'
              }
              value={wizKey}
              onChange={(e) => {
                setWizKey(e.target.value);
                if (wizErrors.key) setWizErrors((er) => ({ ...er, key: '' }));
              }}
            />
            <button
              type="button"
              className="u2-btn ghost sm icon-only u2-gate-eye"
              aria-label={showWizKey ? '隐藏 API Key' : '显示 API Key'}
              title={showWizKey ? '隐藏 API Key' : '显示 API Key'}
              onClick={() => setShowWizKey((v) => !v)}
            >
              <V2Icon name={showWizKey ? 'eye-off' : 'eye'} size={14} />
            </button>
          </div>
        </Field>
        {activePreset && activePreset.models.length > 0 && (
          <Field label={`默认发布的模型（已选 ${wizModels.length}）`}>
            <div className="row wrap">
              {activePreset.models.map((m) => {
                const picked = wizModels.includes(m.id);
                return (
                  <button
                    type="button"
                    key={m.id}
                    className={`u2-chip mono ${picked ? 'active' : ''}`}
                    aria-pressed={picked}
                    onClick={() => setWizModels((prev) => (prev.includes(m.id) ? prev.filter((x) => x !== m.id) : [...prev, m.id]))}
                  >
                    {picked && <V2Icon name="check" size={12} />}
                    {m.id}
                  </button>
                );
              })}
            </div>
          </Field>
        )}
        <details className="u2-advanced" open={activePreset?.category === 'custom' || Boolean(wizErrors.name || wizErrors.url)}>
          <summary>高级接口设置（协议模式、名称与地址，普通用户保持默认即可）</summary>
          <div className="stack">
            {activeSiblings.length > 1 ? (
              <Field label="协议模式" hint="推荐保持 OpenAI 兼容模式，本机代理会自动桥接给 Claude Code 与 Codex 使用。">
                <Segmented
                  ariaLabel="协议模式"
                  value={wizProto}
                  onChange={(proto) => {
                    const match = activeSiblings.find((x) => x.protocol === proto);
                    if (match) applyPresetSelection(match, false);
                    else setWizProto(proto);
                  }}
                  options={[
                    { id: 'openai', label: 'OpenAI 兼容（推荐）' },
                    { id: 'anthropic', label: 'Anthropic 原生' },
                  ]}
                />
              </Field>
            ) : (
              <Field label="接口协议" htmlFor="wiz-proto">
                <select id="wiz-proto" className="u2-select" value={wizProto} onChange={(e) => setWizProto(e.target.value === 'anthropic' ? 'anthropic' : 'openai')}>
                  <option value="openai">OpenAI 兼容（可桥接 Claude）</option>
                  <option value="anthropic">Anthropic 原生</option>
                </select>
              </Field>
            )}
            <Field label="服务商名称" error={wizErrors.name} htmlFor="wiz-name">
              <input id="wiz-name" className={`u2-input ${wizErrors.name ? 'invalid' : ''}`} value={wizName} onChange={(e) => setWizName(e.target.value)} />
            </Field>
            <Field label="Base URL" hint="必须为 HTTPS，支持自定义端口与路径。" error={wizErrors.url} htmlFor="wiz-url">
              <input id="wiz-url" className={`u2-input mono ${wizErrors.url ? 'invalid' : ''}`} value={wizURL} onChange={(e) => setWizURL(e.target.value)} />
            </Field>
            <Field label="追加模型 ID（可选）" htmlFor="wiz-extra">
              <input
                id="wiz-extra"
                className="u2-input mono"
                placeholder={activePreset?.models?.[0]?.id ? `例如 ${activePreset.models[0].id}` : '例如 model-name'}
                value={wizCustomModel}
                onChange={(e) => setWizCustomModel(e.target.value)}
              />
            </Field>
          </div>
        </details>
      </Drawer>

      {/* Provider create / edit */}
      <Drawer
        open={provDrawerOpen}
        title={editProvId ? '编辑服务商' : '自定义接入'}
        subtitle="支持任意 HTTPS 域名，以及带端口号的中转 / NewAPI 地址。"
        onClose={() => setProvDrawerOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setProvDrawerOpen(false)}>
              取消
            </button>
            {deviceOnline ? (
              <>
                <button type="button" className="u2-btn" disabled={busy} onClick={() => void submitProviderDrawer(false)}>
                  仅保存
                </button>
                <button
                  type="button"
                  className="u2-btn primary"
                  disabled={busy || (!pKey.trim() && !(editProvId && providers.find((x) => x.id === editProvId)?.credential_set))}
                  title={!pKey.trim() && !(editProvId && providers.find((x) => x.id === editProvId)?.credential_set) ? '请先填写 API Key 后再探测模型' : ''}
                  onClick={() => void submitProviderDrawer(true)}
                >
                  保存并探测模型
                </button>
              </>
            ) : (
              <>
                <button type="button" className="u2-btn" disabled title="开发板联网后才能探测模型" onClick={() => void submitProviderDrawer(true)}>
                  保存并探测模型（需连板）
                </button>
                <button type="button" className="u2-btn primary" disabled={busy} onClick={() => void submitProviderDrawer(false)}>
                  仅保存
                </button>
              </>
            )}
          </>
        }
      >
        <Field label="显示名称" error={pErrors.name} htmlFor="prov-name">
          <input id="prov-name" className={`u2-input ${pErrors.name ? 'invalid' : ''}`} placeholder="例如 公司网关" value={pName} onChange={(e) => setPName(e.target.value)} />
        </Field>
        <Field label="Base URL" hint="例如 https://host:3002 或 https://api.openai.com/v1；探测时会自动兼容根路径与 /v1。" error={pErrors.url} htmlFor="prov-url">
          <input id="prov-url" className={`u2-input mono ${pErrors.url ? 'invalid' : ''}`} placeholder="https://api.example.com/v1" value={pURL} onChange={(e) => setPURL(e.target.value)} />
        </Field>
        <div className="u2-form-grid">
          <Field label="接口协议" htmlFor="prov-proto">
            <select id="prov-proto" className="u2-select" value={pProto} onChange={(e) => setPProto(e.target.value === 'anthropic' ? 'anthropic' : 'openai')}>
              <option value="openai">OpenAI 兼容</option>
              <option value="anthropic">Anthropic 原生</option>
            </select>
          </Field>
          <Field label="响应超时（秒）" error={pErrors.timeout} htmlFor="prov-timeout">
            <input id="prov-timeout" className={`u2-input mono ${pErrors.timeout ? 'invalid' : ''}`} inputMode="numeric" value={pTimeout} onChange={(e) => setPTimeout(e.target.value)} />
          </Field>
        </div>
        <Field label={editProvId ? '更新 API Key（留空则保留原密钥）' : 'API Key（必填）'} htmlFor="prov-key">
          <div className="u2-gate-pass-wrap">
            <input
              id="prov-key"
              className="u2-input mono"
              type={showProvKey ? 'text' : 'password'}
              autoComplete="new-password"
              placeholder={editProvId ? '留空则保持原密钥不变' : 'sk-…'}
              value={pKey}
              onChange={(e) => setPKey(e.target.value)}
            />
            <button
              type="button"
              className="u2-btn ghost sm icon-only u2-gate-eye"
              aria-label={showProvKey ? '隐藏 API Key' : '显示 API Key'}
              title={showProvKey ? '隐藏 API Key' : '显示 API Key'}
              onClick={() => setShowProvKey((v) => !v)}
            >
              <V2Icon name={showProvKey ? 'eye-off' : 'eye'} size={14} />
            </button>
          </div>
        </Field>
      </Drawer>

      {/* Credential */}
      <Drawer
        open={Boolean(keyTarget)}
        title={`API Key · ${keyTarget?.display_name || ''}`}
        subtitle="密钥由系统凭据管理器加密保管，保存后不会再明文显示。"
        onClose={() => setKeyTarget(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setKeyTarget(null)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              disabled={busy || !keyValue.trim()}
              onClick={() => {
                if (!keyTarget) return;
                const target = keyTarget;
                void u
                  .run(
                    async () => {
                      try {
                        await withDeadline((s) => request('/provider-credentials', 'POST', { provider_id: target.id, key: keyValue.trim() }, s));
                      } catch (caught) {
                        throw new Error(operationError(caught));
                      }
                      await Promise.all([refreshCredentialFlags(), u.readConfig()]);
                    },
                    `已保存「${target.display_name || target.id}」的 API Key。`,
                    '正在保存 API Key',
                  )
                  .then((ok) => {
                    if (ok) {
                      setKeyTarget(null);
                      setKeyValue('');
                    }
                  });
              }}
            >
              保存密钥
            </button>
          </>
        }
      >
        <Field label="API Key" htmlFor="cred-key" hint="保存密钥不会影响页面上其他未保存的改动。">
          <div className="u2-gate-pass-wrap">
            <input
              id="cred-key"
              className="u2-input mono"
              type={showCredKey ? 'text' : 'password'}
              autoComplete="new-password"
              placeholder="sk-…"
              data-autofocus
              value={keyValue}
              onChange={(e) => setKeyValue(e.target.value)}
            />
            <button
              type="button"
              className="u2-btn ghost sm icon-only u2-gate-eye"
              aria-label={showCredKey ? '隐藏 API Key' : '显示 API Key'}
              title={showCredKey ? '隐藏 API Key' : '显示 API Key'}
              onClick={() => setShowCredKey((v) => !v)}
            >
              <V2Icon name={showCredKey ? 'eye-off' : 'eye'} size={14} />
            </button>
          </div>
        </Field>
      </Drawer>

      {/* Discovery */}
      <Drawer
        open={discOpen}
        title={`探测模型 · ${discProvider?.display_name || ''}`}
        subtitle={discPath ? `上游模型目录：${discPath}` : '请求经开发板加密隧道发出。'}
        onClose={closeDiscDrawer}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={closeDiscDrawer}>
              关闭
            </button>
            <button type="button" className="u2-btn primary" disabled={busy || discSelected.length === 0} onClick={() => void publishDiscovered()}>
              发布选中的 {discSelected.length} 个模型
            </button>
          </>
        }
      >
        {discLoading ? (
          <div className="u2-empty">
            <Spinner />
            <span>正在经开发板拉取模型列表，请稍候…</span>
          </div>
        ) : discCandidates.length === 0 ? (
          <EmptyState icon="search" title="没有获取到模型" text="请检查 Base URL 与 API Key 是否正确，以及开发板能否访问该服务。" />
        ) : (
          <>
            <div className="row wrap">
              <input className="u2-input sm grow" placeholder={`筛选 ${discCandidates.length} 个模型`} aria-label="筛选模型" value={discSearch} onChange={(e) => setDiscSearch(e.target.value)} />
              <button type="button" className="u2-btn sm" onClick={() => setDiscSelected(Array.from(new Set([...discSelected, ...filteredCandidates.filter((id) => !existingForDisc.has(id))])))}>
                全选
              </button>
              <button type="button" className="u2-btn sm ghost" onClick={() => setDiscSelected([])}>
                清空
              </button>
            </div>
            <div className="u2-disc-list">
              {filteredCandidates.map((id) => {
                const published = existingForDisc.has(id);
                const checked = discSelected.includes(id);
                return (
                  <label key={id} className={`u2-disc-item ${checked ? 'active' : ''} ${published ? 'published' : ''}`}>
                    <input
                      type="checkbox"
                      className="u2-check"
                      checked={checked || published}
                      disabled={published}
                      onChange={(e) => setDiscSelected((prev) => (e.target.checked ? [...prev, id] : prev.filter((x) => x !== id)))}
                    />
                    <span className="mono grow truncate">{id}</span>
                    {published && <Badge tone="ok">已发布</Badge>}
                  </label>
                );
              })}
            </div>
          </>
        )}
      </Drawer>

      {/* Manual mapping */}
      <Drawer
        open={manualOpen}
        title="手动添加模型"
        subtitle="适用于不提供 /models 列表，或需要自定义对外名称的私有部署模型。"
        onClose={() => setManualOpen(false)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setManualOpen(false)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              disabled={busy || !manProvider || !manSource.trim()}
              onClick={async () => {
                if (!(await guardCommit())) return;
                const src = manSource.trim();
                const alias = manAlias.trim() || src;
                const next = [...mappings, { source_provider: manProvider, source_model: src, downstream_model: alias, enabled: true, order: mappings.length }];
                const { ok } = await commitProviders(providers, next, {}, `已添加模型 ${alias}。`);
                if (ok) setManualOpen(false);
              }}
            >
              添加并保存
            </button>
          </>
        }
      >
        <Field label="所属服务商" htmlFor="man-prov">
          <select id="man-prov" className="u2-select" value={manProvider} onChange={(e) => setManProvider(e.target.value)}>
            {providers.map((p) => (
              <option key={String(p.id)} value={String(p.id)}>
                {String(p.display_name || p.id)}（{String(p.protocol)}）
              </option>
            ))}
          </select>
        </Field>
        <Field label="上游模型名" htmlFor="man-src">
          <input id="man-src" className="u2-input mono" placeholder="例如 gpt-4.1" value={manSource} onChange={(e) => setManSource(e.target.value)} />
        </Field>
        <Field label="对外名称（可选）" hint="默认与上游模型名相同。" htmlFor="man-alias">
          <input id="man-alias" className="u2-input mono" value={manAlias} onChange={(e) => setManAlias(e.target.value)} />
        </Field>
      </Drawer>

      {/* Metadata (staged) */}
      <Drawer
        open={metaKey !== null}
        title={editingCapMapping ? `模型能力参数 · ${String(editingCapMapping.downstream_model || editingCapMapping.source_model || '')}` : '模型能力参数'}
        subtitle="用于生成 Codex 模型目录中的上下文长度与输出上限。"
        onClose={() => setMetaKey(null)}
        footer={
          <>
            <button type="button" className="u2-btn" onClick={() => setMetaKey(null)}>
              取消
            </button>
            <button
              type="button"
              className="u2-btn primary"
              onClick={() => {
                if (metaKey === null) return;
                updateMapping(metaKey, { metadata: metaDraft });
                setMetaKey(null);
              }}
            >
              暂存修改
            </button>
          </>
        }
      >
        <Banner tone="accent">修改会先暂存，点击页面底部的「保存」后才会生效。</Banner>
        <div className="u2-form-grid">
          <Field label="上下文窗口（Token）" htmlFor="meta-ctx">
            <input
              id="meta-ctx"
              className="u2-input mono"
              inputMode="numeric"
              placeholder="例如 128000"
              value={metaDraft.context_window ?? ''}
              onChange={(e) => setMetaDraft((d) => ({ ...d, context_window: Number(e.target.value) || undefined }))}
            />
          </Field>
          <Field label="最大输出（Token）" htmlFor="meta-out">
            <input
              id="meta-out"
              className="u2-input mono"
              inputMode="numeric"
              placeholder="例如 16384"
              value={metaDraft.max_output_tokens ?? ''}
              onChange={(e) => setMetaDraft((d) => ({ ...d, max_output_tokens: Number(e.target.value) || undefined }))}
            />
          </Field>
        </div>
        <ToggleSwitch label="支持函数 / 工具调用" checked={metaDraft.supports_tools !== false} onChange={(v) => setMetaDraft((d) => ({ ...d, supports_tools: v }))} />
      </Drawer>
    </div>
  );
}
