import {describe,it,expect,vi} from 'vitest';
import {filterMappings,mappingValidation,paginateMappings,providerSnapshot,saveProviderFlow} from './provider-flow';
import {Obj} from './model';

const provider={id:'p1',display_name:'One',protocol:'openai',base_url:'https://one.example/v1',credential_ref:'provider-p1',enabled:true,priority:0,timeout_seconds:120};
const mapping=(name:string,enabled=true):Obj=>({source_provider:'p1',source_model:name,downstream_model:name,order:0,enabled});

describe('provider settings flow',()=>{
 it('uses each server revision and replaces mappings with discovery snapshot',async()=>{
  const calls:{path:string;body:Obj|undefined}[]=[];let revision=4;
  const request=vi.fn(async(path:string,method='GET',body?:any)=>{calls.push({path,body});if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[mapping('old')],revision};if(path==='/provider-credentials'){revision++;return {saved:true,revision};}if(path==='/provider-models'){expect(body?.revision).toBe(5);revision++;return {providers:[{...provider,credential_set:true}],model_mappings:[mapping('fresh')],revision,discovered_models:['fresh']};}if(path==='/providers')return {providers:[{...provider,credential_set:true}],model_mappings:[mapping('old')],revision};return {};});
  const result=await saveProviderFlow({request,providers:[provider],mappings:[mapping('draft')],baselineProviders:[],credentialDraft:{p1:'secret'},revision:4,refreshParent:vi.fn(async()=>({}))});
  expect(result.savedCredentialIds).toEqual(['p1']);expect(result.snapshot.model_mappings).toEqual([mapping('fresh')]);expect(calls.filter(call=>call.path==='/provider-models')[0].body?.revision).toBe(5);
 });
 it('refuses to write when the authoritative revision was never loaded',async()=>{
  const request=vi.fn();await expect(saveProviderFlow({request,providers:[provider],mappings:[],baselineProviders:[],credentialDraft:{},refreshParent:vi.fn(async()=>({}))})).rejects.toThrow('尚未读取');expect(request).not.toHaveBeenCalled();
 });
 it('keeps failed credentials for retry and does not replay discovery against old credentials',async()=>{
  const request=vi.fn(async(path:string,method='GET')=>{if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[],revision:2};if(path==='/provider-credentials')throw new Error('vault unavailable');if(path==='/providers')return {providers:[provider],model_mappings:[],revision:2};throw new Error('unexpected discovery');});
  const refresh=vi.fn(async()=>({}));const result=await saveProviderFlow({request,providers:[provider],mappings:[],baselineProviders:[],credentialDraft:{p1:'retry-me'},revision:1,refreshParent:refresh});
  expect(result.credentialFailures[0]).toContain('vault unavailable');expect(result.savedCredentialIds).toEqual([]);expect(request).not.toHaveBeenCalledWith('/provider-models','POST',expect.anything());expect(refresh).toHaveBeenCalledOnce();
 });
 it('returns committed credential ids when the final parent refresh fails',async()=>{
  const request=vi.fn(async(path:string,method='GET')=>{if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[],revision:3};if(path==='/provider-credentials')return {saved:true,revision:4};if(path==='/providers')return {providers:[{...provider,credential_set:true}],model_mappings:[],revision:4};if(path==='/provider-models')return {providers:[{...provider,credential_set:true}],model_mappings:[],revision:4};return {};});
  const result=await saveProviderFlow({request,providers:[provider],mappings:[],baselineProviders:[],credentialDraft:{p1:'secret'},revision:2,refreshParent:async()=>{throw new Error('parent unavailable');}});
  expect(result.savedCredentialIds).toEqual(['p1']);expect(result.refreshFailures).toContain('parent unavailable');expect(result.snapshot.revision).toBe(4);
 });
 it('refreshes metadata after discovery failure and permits a later retry',async()=>{
  let attempts=0;const request=vi.fn(async(path:string,method='GET')=>{if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[{...mapping('custom'),enabled:false}],revision:1};if(path==='/provider-models'){attempts++;if(attempts===1)throw new Error('upstream unavailable');return {providers:[provider],model_mappings:[mapping('fresh')],revision:3};}if(path==='/providers')return {providers:[provider],model_mappings:[{...mapping('custom'),enabled:false}],revision:2};return {};});
  const refresh=vi.fn(async()=>({}));const first=await saveProviderFlow({request,providers:[provider],mappings:[{...mapping('custom'),enabled:false}],baselineProviders:[],credentialDraft:{},revision:1,refreshParent:refresh});
  expect(first.discoveryFailures[0]).toContain('upstream unavailable');expect(first.snapshot.model_mappings[0].downstream_model).toBe('custom');
  const second=await saveProviderFlow({request,providers:[provider],mappings:first.snapshot.model_mappings,baselineProviders:[{...provider,base_url:'https://old.example/v1'}],credentialDraft:{},revision:first.snapshot.revision,refreshParent:refresh});
  expect(second.discoveryFailures).toEqual([]);expect(second.snapshot.model_mappings[0].downstream_model).toBe('fresh');
 });
 it('filters by provider/source/public name and edits remain original-index stable across pages',()=>{
  const providers=[provider,{...provider,id:'p2',display_name:'Two'}];const rows=Array.from({length:101},(_,index)=>({source_provider:index%2?'p2':'p1',source_model:`model-${index}`,downstream_model:`public-${index}`,enabled:false}));
  expect(filterMappings(rows,providers,'two model-3')[0].index).toBe(3);const page=paginateMappings(filterMappings(rows,providers,''),2,50);expect(page.rows[0].index).toBe(100);expect(page.rows[0].mapping.downstream_model).toBe('public-100');
 });
 it('warns on empty enabled mappings and keeps explicit empty snapshot',()=>{expect(providerSnapshot({providers:[provider],model_mappings:[],revision:7}).model_mappings).toEqual([]);expect(mappingValidation([{...mapping('x'),enabled:true}],[])).toContain('已启用服务商');expect(mappingValidation([],[])).toBe('');});
});
