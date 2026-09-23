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
  return '';
}

export type ProviderFlowRequest = (path: string, method?: string, body?: unknown) => Promise<unknown>;

export type ProviderFlowResult = {
  snapshot: ProviderSnapshot;
  savedCredentialIds: string[];
  credentialFailures: string[];
  discoveryFailures: string[];
  refreshFailures: string[];
};

/**
 * Commit provider metadata/mappings, then credentials and discovery in CAS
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
  const discoveryFailures: string[] = [];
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
        // A successful credential write followed by a failed metadata read
        // cannot safely continue a revisioned discovery request.
        if (savedCredentialIds.includes(String(provider.id))) refreshFailures.push(`${provider.display_name || provider.id}: ${detail}`);
        else credentialFailures.push(`${provider.display_name || provider.id}: ${detail}`);
        continue;
      }
    }
    const now = current.providers.find(item => item.id === provider.id) || provider;
    if (providerConnectionChanged(options.baselineProviders.find(item => item.id === provider.id), provider) || key || now.credential_set) {
      try {
        current = providerSnapshot(await options.request('/provider-models','POST',{provider_id:provider.id,revision:current.revision}));
      } catch (error) {
        discoveryFailures.push(`${provider.display_name || provider.id}: ${error instanceof Error ? error.message : String(error)}`);
        // Keep the saved metadata and any unsaved credential draft intact.
        try { current = providerSnapshot(await options.request('/providers')); } catch { /* preserve original failure */ }
      }
    }
  }
  // Always refresh the parent configuration after a commit or discovery
  // failure, so readiness badges cannot remain stale.
  try { await options.refreshParent(); }
  catch (error) { refreshFailures.push(error instanceof Error ? error.message : String(error)); }
  return {snapshot:current,savedCredentialIds,credentialFailures,discoveryFailures,refreshFailures};
}
