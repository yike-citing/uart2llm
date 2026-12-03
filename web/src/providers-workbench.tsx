import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { Card, Icon } from './components';
import type { UIContext } from './pages';
import { ProviderMappings } from './providers';
import { ProviderPreset, operationError } from './aggregation';
import { providerSnapshot, saveProviderFlow } from './provider-flow';
import { Obj, number, object, providerIdentity, validateNamespaceURL } from './model';

const categoryLabels: Record<string, string> = {
  all: '全部预设',
  cn: '国内主流模型',
  official: '官方直连',
  aggregator: '聚合与推理',
  custom: '自定义兼容',
};

export function ProvidersWorkbench({ ui: u }: { ui: UIContext }) {
  const [presets, setPresets] = useState<ProviderPreset[]>([]);
  const [category, setCategory] = useState<string>('all');
  const [activePreset, setActivePreset] = useState<ProviderPreset | null>(null);
  const [customName, setCustomName] = useState('');
  const [customURL, setCustomURL] = useState('');
  const [customProto, setCustomProto] = useState<'openai' | 'anthropic'>('openai');
  const [apiKey, setApiKey] = useState('');
  const [pickedModels, setPickedModels] = useState<string[]>([]);
  const [customModelId, setCustomModelId] = useState('');
  const [wizardBusy, setWizardBusy] = useState(false);
  const [wizardErr, setWizardErr] = useState('');
  const [wizardMsg, setWizardMsg] = useState('');
  const [refreshKey, setRefreshKey] = useState(0);

  const loadPresets = useCallback(async () => {
    try {
      const res = (await withDeadline((s) => request('/presets', 'GET', undefined, s))) as { presets?: ProviderPreset[] };
      if (Array.isArray(res?.presets)) setPresets(res.presets);
    } catch {
      /* optional */
    }
  }, []);

  useEffect(() => {
    void loadPresets();
  }, [loadPresets]);

  const selectPreset = (p: ProviderPreset) => {
    setActivePreset(p);
    setCustomName(p.name);
    setCustomURL(p.base_url);
    setCustomProto(p.protocol);
    setApiKey('');
    setCustomModelId('');
    setPickedModels(p.models.map((m) => m.id));
    setWizardErr('');
    setWizardMsg('');
  };

  const toggleModel = (id: string) => {
    setPickedModels((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const submitPreset = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activePreset) return;
    const urlErr = validateNamespaceURL(customURL);
    if (urlErr) {
      setWizardErr(urlErr);
      return;
    }
    if (!customName.trim()) {
      setWizardErr('请填写服务商名称。');
      return;
    }
    setWizardBusy(true);
    setWizardErr('');
    setWizardMsg('');
    try {
      const snap = providerSnapshot(await withDeadline((s) => request('/providers', 'GET', undefined, s)));
      const identity = providerIdentity(snap.providers);
      const nextProvider: Obj = {
        ...identity,
        display_name: customName.trim(),
        protocol: customProto,
        base_url: customURL.trim(),
        enabled: true,
        priority: snap.providers.length,
        timeout_seconds: 120,
        headers: {},
      };
      const modelsToAdd = [...pickedModels];
      if (customModelId.trim() && !modelsToAdd.includes(customModelId.trim())) {
        modelsToAdd.push(customModelId.trim());
      }
      const existingDownstream = new Set(
        snap.model_mappings.filter((m) => m.enabled === true).map((m) => String(m.downstream_model)),
      );
      const addedMappings: Obj[] = modelsToAdd.map((src, idx) => {
        const presetModel = activePreset.models.find((m) => m.id === src);
        let downstream = src;
        if (existingDownstream.has(downstream)) {
          downstream = `${identity.id}/${src}`;
        }
        existingDownstream.add(downstream);
        return {
          source_provider: identity.id,
          source_model: src,
          downstream_model: downstream,
          order: snap.model_mappings.length + idx,
          enabled: true,
          ...(presetModel?.metadata ? { metadata: presetModel.metadata } : {}),
        };
      });
      const result = await saveProviderFlow({
        request: (p, m, b) => withDeadline((s) => request(p, m, b, s)),
        providers: [...snap.providers, nextProvider],
        mappings: [...snap.model_mappings, ...addedMappings],
        baselineProviders: snap.providers,
        credentialDraft: apiKey.trim() ? { [identity.id]: apiKey.trim() } : {},
        revision: snap.revision,
        refreshParent: async () => {
          await u.readConfig();
        },
      });
      if (result.credentialFailures.length) {
        setWizardErr(`服务商已保存，但密钥写入失败：${result.credentialFailures.join('；')}`);
      } else {
        setWizardMsg(`已添加「${customName.trim()}」并发布 ${addedMappings.length} 个模型，同时同步至 ESP32 多目标白名单。`);
        setActivePreset(null);
        setRefreshKey((k) => k + 1);
      }
    } catch (caught) {
      setWizardErr(operationError(caught));
    } finally {
      setWizardBusy(false);
    }
  };

  const importLegacy = () =>
    void u.run(async () => {
      const res = object(await request('/providers/import-legacy', 'POST', { revision: Number(u.config.revision ?? 0) }));
      await u.readConfig();
      setRefreshKey((k) => k + 1);
      setWizardMsg(`已检查旧版配置，新增导入 ${number(res.imported) ?? 0} 个服务商。`);
    }, '已完成旧版服务商迁移检查。');

  const filteredPresets = category === 'all' ? presets : presets.filter((p) => p.category === category);

  return (
    <div className="workbench-stack">
      <Card
        title="快速添加上游服务商（14 个内置预设）"
        description="选择常用大模型服务商，填入 API Key 即可自动创建上游与推荐模型目录；如配置多服务商，硬件安全白名单会自动扩展。"
        action={
          <button disabled={u.blocked} onClick={importLegacy}>
            导入旧版单上游配置
          </button>
        }
      >
        <div className="pill-tabs" role="tablist" aria-label="预设分类">
          {Object.entries(categoryLabels).map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={category === id}
              className={category === id ? 'active' : ''}
              onClick={() => setCategory(id)}
            >
              {label}
            </button>
          ))}
        </div>

        <div className="preset-gallery">
          {filteredPresets.map((p) => {
            const selected = activePreset?.id === p.id;
            return (
              <button
                type="button"
                key={p.id}
                className={'preset-tile ' + (selected ? 'selected' : '')}
                onClick={() => selectPreset(p)}
              >
                <div className="preset-tile-head">
                  <strong>{p.name}</strong>
                  <span className={`badge ${p.protocol === 'anthropic' ? 'badge-native' : 'badge-bridged'}`}>
                    {p.protocol === 'anthropic' ? 'Anthropic' : 'OpenAI'}
                  </span>
                </div>
                <small>{p.description}</small>
                <code>{p.base_url || '自定义 HTTPS 地址'}</code>
              </button>
            );
          })}
        </div>

        {wizardMsg && (
          <div className="notice success" role="status">
            <span>{wizardMsg}</span>
            <button onClick={() => setWizardMsg('')}>×</button>
          </div>
        )}

        {activePreset && (
          <form className="preset-wizard" onSubmit={(e) => void submitPreset(e)}>
            <div className="card-heading">
              <div>
                <h3>配置预设：{activePreset.name}</h3>
                <small>凭据仅保存在主机凭据保险库（Windows Credential Manager），不会明文回读。</small>
              </div>
              <button type="button" onClick={() => setActivePreset(null)}>
                取消
              </button>
            </div>
            {wizardErr && (
              <div className="notice error" role="alert">
                <span>{wizardErr}</span>
              </div>
            )}
            <div className="form-grid">
              <label className="field">
                显示名称
                <input value={customName} onChange={(e) => setCustomName(e.target.value)} required />
              </label>
              <label className="field">
                原生协议
                <select value={customProto} onChange={(e) => setCustomProto(e.target.value as 'openai' | 'anthropic')}>
                  <option value="openai">OpenAI（Chat / Responses，可桥接 Claude Code）</option>
                  <option value="anthropic">Anthropic 原生 Messages</option>
                </select>
              </label>
              <label className="field">
                上游 API 基础地址
                <input value={customURL} onChange={(e) => setCustomURL(e.target.value)} placeholder="https://..." required />
              </label>
              <label className="field">
                API Key
                <input
                  type="password"
                  autoComplete="new-password"
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder="sk-..."
                />
              </label>
            </div>

            {activePreset.models.length > 0 && (
              <div className="wizard-models">
                <span>默认推荐发布模型（可随时在下方增删或拉取远端模型列表）：</span>
                <div className="wizard-model-chips">
                  {activePreset.models.map((m) => (
                    <label className="chip-check" key={m.id}>
                      <input type="checkbox" checked={pickedModels.includes(m.id)} onChange={() => toggleModel(m.id)} />
                      <span>{m.display_name}</span>
                      <code>{m.id}</code>
                      {m.fast_recommended && <span className="badge badge-good">Fast</span>}
                    </label>
                  ))}
                </div>
              </div>
            )}

            <label className="field">
              额外手工模型 ID（可选）
              <input
                value={customModelId}
                onChange={(e) => setCustomModelId(e.target.value)}
                placeholder="例如 claude-sonnet-4-20250514 或 qwen-plus"
              />
            </label>

            <div className="actions">
              <button className="primary" type="submit" disabled={wizardBusy || u.blocked}>
                {wizardBusy ? '正在保存并同步设备…' : '保存服务商并发布所选模型'}
              </button>
            </div>
          </form>
        )}
      </Card>

      <ProviderMappings key={refreshKey} ui={u} />
    </div>
  );
}
