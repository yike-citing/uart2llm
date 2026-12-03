import {describe,it,expect,vi} from 'vitest';
import {discoverProviderModels,filterMappings,mappingValidation,paginateMappings,providerSnapshot,publishProviderModels,saveProviderFlow,selectedCandidates} from './provider-flow';
import {Obj} from './model';

const provider={id:'p1',display_name:'One',protocol:'openai',base_url:'https://one.example/v1',credential_ref:'provider-p1',enabled:true,priority:0,timeout_seconds:120};
const mapping=(name:string,enabled=true):Obj=>({source_provider:'p1',source_model:name,downstream_model:name,order:0,enabled});

describe('provider settings flow',()=>{
 it('fetches candidates without selecting or publishing them and rejects stale discovery revisions',async()=>{
  const request=vi.fn(async()=>({provider_id:'p1',revision:4,models:['a','a','b']}));
  expect(await discoverProviderModels(request,'p1',4)).toEqual({models:['a','b'],selected:[],revision:4});
  expect(request).toHaveBeenCalledExactlyOnceWith('/catalog/discover','POST',{provider_id:'p1',revision:4});
  await expect(discoverProviderModels(request,'p1',5)).rejects.toThrow('配置版本已变化');
 });
 it('saves credentials without discovering or publishing any models',async()=>{
  const request=vi.fn(async(path:string,method='GET')=>{
   if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[mapping('draft')],revision:4};
   if(path==='/provider-credentials')return {saved:true,revision:5};
   if(path==='/providers')return {providers:[{...provider,credential_set:true}],model_mappings:[mapping('draft')],revision:5};
   throw new Error('unexpected mutation');
  });
  const result=await saveProviderFlow({request,providers:[provider],mappings:[mapping('draft')],baselineProviders:[],credentialDraft:{p1:'synthetic-secret'},revision:4,refreshParent:vi.fn(async()=>({}))});
  expect(result.savedCredentialIds).toEqual(['p1']);expect(result.snapshot.revision).toBe(5);expect(result.snapshot.model_mappings).toEqual([mapping('draft')]);
  expect(request.mock.calls.map(([path])=>path)).toEqual(['/providers','/provider-credentials','/providers']);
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
  const request=vi.fn(async(path:string,method='GET')=>{if(path==='/providers'&&method==='PUT')return {providers:[provider],model_mappings:[],revision:3};if(path==='/provider-credentials')return {saved:true,revision:4};if(path==='/providers')return {providers:[{...provider,credential_set:true}],model_mappings:[],revision:4};return {};});
  const result=await saveProviderFlow({request,providers:[provider],mappings:[],baselineProviders:[],credentialDraft:{p1:'secret'},revision:2,refreshParent:async()=>{throw new Error('parent unavailable');}});
  expect(result.savedCredentialIds).toEqual(['p1']);expect(result.refreshFailures).toContain('parent unavailable');expect(result.snapshot.revision).toBe(4);
 });
 it('publishes only selected candidates with CAS and accepts authoritative aliases and disabled rows',async()=>{
  const preserved={...mapping('old'),downstream_model:'my-alias',enabled:false,id:'stable'};
  const request=vi.fn(async()=>({providers:[provider],model_mappings:[preserved,mapping('selected')],revision:8}));
  const result=await publishProviderModels(request,'p1',7,['unselected','selected','selected'],['selected','not-a-candidate']);
  expect(request).toHaveBeenCalledExactlyOnceWith('/catalog/publish','POST',{provider_id:'p1',revision:7,models:['selected']});
  expect(result.model_mappings[0]).toEqual(preserved);
  expect(selectedCandidates(['a','b'],['b','c'])).toEqual(['b']);
 });
 it('does not publish empty selections or retry a conflicting publication',async()=>{
  const request=vi.fn(async()=>{throw new Error('conflict');});
  await expect(publishProviderModels(request,'p1',undefined,['a'],['a'])).rejects.toThrow('配置版本');
  await expect(publishProviderModels(request,'p1',4,['a'],[])).rejects.toThrow('勾选');
  expect(request).not.toHaveBeenCalled();
  await expect(publishProviderModels(request,'p1',4,['a'],['a'])).rejects.toThrow('conflict');
  expect(request).toHaveBeenCalledOnce();
 });
 it('retains drafts after a provider CAS conflict and never writes credentials',async()=>{
  const draft={...mapping('x'),metadata:{apis:['responses'],context_window:32000,max_output_tokens:4000}};
  const request=vi.fn(async()=>{throw new Error('revision conflict');});
  await expect(saveProviderFlow({request,providers:[provider],mappings:[draft],baselineProviders:[],credentialDraft:{p1:'synthetic'},revision:2,refreshParent:vi.fn(async()=>({}))})).rejects.toThrow('revision conflict');
  expect(draft.metadata.apis).toEqual(['responses']);expect(request).toHaveBeenCalledOnce();
 });
 it('rejects invalid metadata while keeping unknown capabilities saveable',()=>{
  expect(mappingValidation([mapping('x')],[provider])).toBe('');
  expect(mappingValidation([{...mapping('x'),metadata:{context_window:0,max_output_tokens:0}}],[provider])).toBe('');
  expect(mappingValidation([{...mapping('x'),metadata:{context_window:10,max_output_tokens:20}}],[provider])).toContain('不能超过');
  expect(mappingValidation([{...mapping('x'),metadata:{context_window:-1}}],[provider])).toContain('非负整数');
 });
 it('filters by provider/source/public name and edits remain original-index stable across pages',()=>{
  const providers=[provider,{...provider,id:'p2',display_name:'Two'}];const rows=Array.from({length:101},(_,index)=>({source_provider:index%2?'p2':'p1',source_model:`model-${index}`,downstream_model:`public-${index}`,enabled:false}));
  expect(filterMappings(rows,providers,'two model-3')[0].index).toBe(3);const page=paginateMappings(filterMappings(rows,providers,''),2,50);expect(page.rows[0].index).toBe(100);expect(page.rows[0].mapping.downstream_model).toBe('public-100');
 });
 it('warns on empty enabled mappings and keeps explicit empty snapshot',()=>{expect(providerSnapshot({providers:[provider],model_mappings:[],revision:7}).model_mappings).toEqual([]);expect(mappingValidation([{...mapping('x'),enabled:true}],[])).toContain('已启用服务商');expect(mappingValidation([],[])).toBe('');});
});
