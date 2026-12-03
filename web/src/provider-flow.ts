import {Obj,number,providerWriteValue} from './model';

export type ProviderSnapshot = {
  providers: Obj[];
  model_mappings: Obj[];
  revision?: number;
  mode?: string;
  provider_catalog?: Obj;
};

export function providerSnapshot(value: unknown): ProviderSnapshot {
  const source = value && typeof value === 'object' ? value as Obj : {};
  return {
    providers: Array.isArray(source.providers) ? source.providers : [],
    // GET /providers is the authoritative, same-revision snapshot. An
    // explicit empty array means the user cleared the catalog.
    model_mappings: Array.isArray(source.model_mappings) ? source.model_mappings : [],
    revision: number(source.revision) ?? undefined,
    mode: typeof source.mode === 'string' ? source.mode : undefined,
    provider_catalog: source.provider_catalog && typeof source.provider_catalog === 'object' ? source.provider_catalog : undefined,
  };
}

export function providerConnectionChanged(before: Obj|undefined, after: Obj): boolean {
  if (!before) return true;
  return ['base_url','protocol','credential_ref','enabled'].some(key => String(before[key] ?? '') !== String(after[key] ?? ''))
    || JSON.stringify(before.headers||{}) !== JSON.stringify(after.headers||{});
}

export function mappingSearchText(mapping: Obj, providers: Obj[]): string {
  const provider = providers.find(item => String(item.id) === String(mapping.source_provider));
  return [provider?.display_name, mapping.source_provider, mapping.source_model, mapping.downstream_model]
    .map(value => String(value ?? '').toLocaleLowerCase()).join(' ');
}

export type IndexedMapping = {mapping: Obj; index: number};

export function filterMappings(mappings: Obj[], providers: Obj[], query: string): IndexedMapping[] {
  const terms = query.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
  return mappings.map((mapping,index)=>({mapping,index})).filter(({mapping})=>{
    const text=mappingSearchText(mapping,providers);
    return terms.every(term=>text.includes(term));
  });
}

export function paginateMappings(rows: IndexedMapping[], page: number, pageSize = 50): {rows: IndexedMapping[]; page: number; pages: number} {
  const size = Math.max(1, Math.min(50, Math.floor(pageSize)));
  const pages = Math.max(1, Math.ceil(rows.length / size));
  const current = Math.min(Math.max(0, Math.floor(page)), pages - 1);
  return {rows: rows.slice(current * size, (current + 1) * size), page: current, pages};
}

export function mappingValidation(mappings: Obj[], providers: Obj[]): string {
  const enabled = mappings.filter(mapping => mapping.enabled === true);
  if (mappings.some(mapping => !String(mapping.source_provider||'').trim() || !String(mapping.source_model||'').trim() || !String(mapping.downstream_model||'').trim())) {
    return '映射需要选择服务商，并填写源模型和下游模型名。';
  }
  if (mappings.some(mapping => mapping.enabled === true && !providers.some(provider => provider.id === mapping.source_provider && provider.enabled === true))) {
    return '启用的映射需要选择已启用服务商。';
  }
  if (new Set(enabled.map(mapping => String(mapping.downstream_model))).size !== enabled.length) return '启用的下游模型名必须唯一。';
  for (const mapping of mappings) {
    const metadata = mapping.metadata;
    if (!metadata) continue;
    if (['context_window','max_output_tokens'].some(key => metadata[key] !== undefined && (!Number.isSafeInteger(metadata[key]) || metadata[key] < 0))) return '上下文窗口和最大输出必须为非负整数；0 表示未知。';
    if (metadata.context_window > 0 && metadata.max_output_tokens > metadata.context_window) return '最大输出不能超过上下文窗口。';
  }
  return '';
}

export function selectedCandidates(candidates: string[], selected: string[]): string[] {
  return [...new Set(candidates)].filter(model => selected.includes(model));
}

export async function discoverProviderModels(request: ProviderFlowRequest, providerID: string, revision: number|undefined): Promise<{models:string[];selected:string[];revision:number}> {
  if (revision === undefined) throw new Error('请先读取配置版本。');
  const result = await request('/catalog/discover','POST',{provider_id:providerID,revision}) as Obj;
  if (result.provider_id !== providerID || result.revision !== revision) throw new Error('配置版本已变化，请重新读取后获取候选。');
  if (!Array.isArray(result.models) || result.models.some(model => typeof model !== 'string')) throw new Error('服务商返回了无效的候选列表，请重试。');
  return {models:[...new Set<string>(result.models)],selected:[],revision};
}

export async function publishProviderModels(request: ProviderFlowRequest, providerID: string, revision: number|undefined, candidates: string[], selected: string[]): Promise<ProviderSnapshot> {
  if (revision === undefined) throw new Error('请先读取配置版本。');
  const models = selectedCandidates(candidates, selected);
  if (!models.length) throw new Error('请至少勾选一个候选模型。');
  return providerSnapshot(await request('/catalog/publish','POST',{provider_id:providerID,revision,models}));
}

export type ProviderFlowRequest = (path: string, method?: string, body?: unknown) => Promise<unknown>;

export type ProviderFlowResult = {
  snapshot: ProviderSnapshot;
  savedCredentialIds: string[];
  credentialFailures: string[];
  refreshFailures: string[];
};

/**
 * Commit provider metadata/mappings, then credentials in CAS
 * order. The component uses the returned snapshots wholesale so aliases,
 * disabled rows and server ordering cannot be lost to a client-side merge.
 */
export async function saveProviderFlow(options: {
  request: ProviderFlowRequest;
  providers: Obj[];
  mappings: Obj[];
  baselineProviders: Obj[];
  credentialDraft: Obj;
  revision?: number;
  refreshParent: () => Promise<unknown>;
}): Promise<ProviderFlowResult> {
  if (options.revision === undefined) throw new Error('服务商配置尚未读取完成，请先重新读取。');
  let initial: ProviderSnapshot;
  try {
    initial = providerSnapshot(await options.request('/providers','PUT',{
      providers: options.providers.map(providerWriteValue),
      model_mappings: options.mappings,
      revision: options.revision,
    }));
  } catch (error) {
    // Keep local drafts untouched while still updating any parent readiness
    // indicator that may have changed concurrently.
    try { await options.refreshParent(); } catch { /* retain original failure */ }
    throw error;
  }
  let current = initial;
  const savedCredentialIds: string[] = [];
  const credentialFailures: string[] = [];
  const refreshFailures: string[] = [];
  const changed = options.providers.filter(provider => {
    const previous = options.baselineProviders.find(item => item.id === provider.id);
    return providerConnectionChanged(previous, provider) || Boolean(String(options.credentialDraft[provider.id] || '').trim());
  });

  for (const provider of changed) {
    const key = String(options.credentialDraft[provider.id] || '').trim();
    if (key) {
      try {
        await options.request('/provider-credentials','POST',{provider_id:provider.id,key});
        savedCredentialIds.push(String(provider.id));
        // Credentials touch the config revision; read it before the next CAS.
        current = providerSnapshot(await options.request('/providers'));
      } catch (error) {
        const detail = error instanceof Error ? error.message : String(error);
        // Credential writes may have committed even if refreshing their
        // metadata fails. Do not keep a committed secret in the local draft.
        if (savedCredentialIds.includes(String(provider.id))) refreshFailures.push(`${provider.display_name || provider.id}: ${detail}`);
        else credentialFailures.push(`${provider.display_name || provider.id}: ${detail}`);
        continue;
      }
    }
  }
  // Refresh readiness even after a partial credential failure.
  try { await options.refreshParent(); }
  catch (error) { refreshFailures.push(error instanceof Error ? error.message : String(error)); }
  return {snapshot:current,savedCredentialIds,credentialFailures,refreshFailures};
}
