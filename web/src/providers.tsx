import React,{useEffect,useMemo,useRef,useState} from 'react';
import {request,withDeadline} from './api';
import {Card,useUnsavedChanges} from './components';
import {Obj,object,providerIdentity,validateNamespaceURL} from './model';
import type {UIContext} from './pages';
import {discoverProviderModels,filterMappings,mappingValidation,paginateMappings,providerSnapshot,publishProviderModels,saveProviderFlow} from './provider-flow';
import {operationError} from './aggregation';

const providerTimeout=(error:unknown,action:string):string=>error instanceof Error&&error.name==='TimeoutError'
 ?`${action}未确认完成：等待本机管理服务超时；停止等待不代表服务端已取消或回滚。不会自动重新提交，请重新读取配置确认状态。`
 :operationError(error);
const providerRequest:typeof request=async(path,method='GET',body)=>{
 try{return await withDeadline(signal=>request(path,method,body,signal));}
 catch(caught){
  if(caught instanceof Error&&caught.name==='TimeoutError')throw new Error(providerTimeout(caught,method==='GET'?'读取配置':'操作'));
  throw caught;
 }
};

export function ProviderMappings({ui:u}:{ui:UIContext}){
 const [providers,setProviders]=useState<Obj[]>([]),[mappings,setMappings]=useState<Obj[]>([]);
 const [baselineProviders,setBaselineProviders]=useState<Obj[]>([]),[baselineMappings,setBaselineMappings]=useState<Obj[]>([]);
 const [credentialDraft,setCredentialDraft]=useState<Obj>({}),[revision,setRevision]=useState<number>(),[mode,setMode]=useState('legacy');
 const [loading,setLoading]=useState(true),[busy,setBusy]=useState(false),[error,setError]=useState(''),[catalogState,setCatalogState]=useState<Obj>({});
 const [mappingSearch,setMappingSearch]=useState(''),[mappingPage,setMappingPage]=useState(0),[headerDraft,setHeaderDraft]=useState<Obj>({}),loadGeneration=useRef(0),busyRef=useRef(false);
 const headerDraftDirty=Object.entries(headerDraft).some(([id,value])=>String(value)!==JSON.stringify(providers.find(provider=>String(provider.id)===id)?.headers||{}));
 const headerInvalid=Object.values(headerDraft).some(value=>{try{const parsed=JSON.parse(String(value||'{}'));return !parsed||typeof parsed!=='object'||Array.isArray(parsed)||Object.entries(parsed).some(([key,item])=>!key.trim()||typeof item!=='string'||/[\r\n]/.test(item));}catch{return true;}});
 const mappingDirty=JSON.stringify(mappings)!==JSON.stringify(baselineMappings),providerDirty=JSON.stringify(providers)!==JSON.stringify(baselineProviders)||Object.values(credentialDraft).some(value=>String(value||'').trim())||mappingDirty||headerDraftDirty;
 useUnsavedChanges(providerDirty);
 const load=async()=>{
  if(providerDirty){setError('请先保存或撤销当前修改，再读取服务端快照。');return;}
  const generation=++loadGeneration.current;setLoading(true);setError('');
  try {
   const snap=providerSnapshot(await providerRequest('/providers'));
   if(generation!==loadGeneration.current||providerDirty)return;
   setProviders(snap.providers);setMappings(snap.model_mappings);setBaselineProviders(snap.providers);setBaselineMappings(snap.model_mappings);setRevision(snap.revision);setMode(snap.mode||'legacy');setCredentialDraft({});setHeaderDraft({});setCatalogState({});
  } catch(caught){if(generation===loadGeneration.current)setError(operationError(caught));}
  finally{if(generation===loadGeneration.current)setLoading(false);}
 };
 useEffect(()=>{void load();},[]);
 const update=(list:Obj[],index:number,key:string,value:unknown,set:(value:Obj[])=>void)=>set(list.map((item,i)=>i===index?{...item,[key]:value}:item));
 const commitSnapshot=(snap:{providers:Obj[];model_mappings:Obj[];revision?:number;mode?:string})=>{setProviders(snap.providers);setMappings(snap.model_mappings);setBaselineProviders(snap.providers);setBaselineMappings(snap.model_mappings);setRevision(snap.revision);setMode(snap.mode||mode);};
 // Bound the callback even if it ignores cancellation or never settles.
 const refreshParent=async()=>{try{await withDeadline(()=>u.readConfig());}catch(caught){throw new Error(providerTimeout(caught,'状态刷新'));}};
 const perform=async(action:()=>Promise<void>)=>{
  if(busyRef.current)return;
  busyRef.current=true;setBusy(true);setError('');
  try{await action();}catch(caught){setError(operationError(caught));}
  finally{busyRef.current=false;setBusy(false);}
 };
 const save=()=>perform(async()=>{
   const result=await saveProviderFlow({request:providerRequest,providers,mappings,baselineProviders,credentialDraft,revision,refreshParent});
   commitSnapshot(result.snapshot);setCatalogState({});setHeaderDraft({});setCredentialDraft(current=>{const next={...current};for(const id of result.savedCredentialIds)delete next[id];return next;});
   const messages:string[]=[];if(result.credentialFailures.length)messages.push(`凭据保存失败：${result.credentialFailures.join('；')}`);if(result.refreshFailures.length)messages.push(`状态刷新失败：${result.refreshFailures.join('；')}`);if(messages.length)setError(`部分操作完成。${messages.join(' ')}`);else setError('');
 });
 const discover=async(provider:Obj)=>{
  if(providerDirty){setError('获取候选前请先保存或撤销所有草稿。');return;}
  await perform(async()=>{
   const id=String(provider.id);setCatalogState(state=>({...state,[id]:{loading:true}}));
   try {const result=await discoverProviderModels(providerRequest,id,revision);setCatalogState(state=>({...state,[id]:result}));}
   catch(caught){setCatalogState(state=>({...state,[id]:{error:operationError(caught)}}));}
  });
 };
 const publish=async(provider:Obj)=>{
  const id=String(provider.id),candidate=object(catalogState[id]);if(providerDirty||candidate.revision!==revision)return;
  await perform(async()=>{
   const snap=await publishProviderModels(providerRequest,id,revision,candidate.models||[],candidate.selected||[]);commitSnapshot(snap);setCatalogState({});
   try{await refreshParent();}catch(caught){setError(`模型已发布，但状态刷新失败：${operationError(caught)} 请重新读取配置确认。`);}
  });
 };
 const invalidMessage=mappingValidation(mappings,providers),rows=useMemo(()=>filterMappings(mappings,providers,mappingSearch),[mappings,providers,mappingSearch]),paged=useMemo(()=>paginateMappings(rows,mappingPage,50),[rows,mappingPage]);
 useEffect(()=>{if(mappingPage!==paged.page)setMappingPage(paged.page);},[mappingPage,paged.page]);
 const addProvider=()=>{const identity=providerIdentity(providers);setProviders([...providers,{...identity,display_name:'新服务商',protocol:'openai',base_url:'https://api.example.com/v1',enabled:true,priority:providers.length,timeout_seconds:120,headers:{}}]);};
 const toggleProvider=(index:number,enabled:boolean)=>{const id=String(providers[index].id);update(providers,index,'enabled',enabled,setProviders);if(!enabled)setMappings(current=>current.map(mapping=>mapping.source_provider===id?{...mapping,enabled:false}:mapping));};
 const removeProvider=(index:number)=>{const id=String(providers[index].id);setProviders(providers.filter((_,item)=>item!==index));setMappings(current=>current.filter(mapping=>mapping.source_provider!==id));setCredentialDraft(current=>{const next={...current};delete next[id];return next;});setHeaderDraft(current=>{const next={...current};delete next[id];return next;});};
 const resetDraft=()=>{setProviders(baselineProviders);setMappings(baselineMappings);setCredentialDraft({});setHeaderDraft({});setError('');};
 const renderProvider=(provider:Obj,index:number)=><div className="provider-row" key={String(provider.id)}>
  <label>显示名称<input value={String(provider.display_name||'')} onChange={e=>update(providers,index,'display_name',e.target.value,setProviders)}/></label>
  <label>原生协议<select value={String(provider.protocol||'openai')} onChange={e=>update(providers,index,'protocol',e.target.value,setProviders)}><option value="openai">OpenAI（Chat / Responses）</option><option value="anthropic">Anthropic</option></select></label>
  <label>服务地址<input value={String(provider.base_url||'')} onChange={e=>update(providers,index,'base_url',e.target.value,setProviders)}/></label>
  <label>API Key<input type="password" autoComplete="new-password" value={String(credentialDraft[provider.id]||'')} placeholder={provider.credential_set?'已设置；输入新值可替换':'输入 API Key'} onChange={e=>setCredentialDraft(current=>({...current,[provider.id]:e.target.value}))}/><small>{provider.credential_set?'凭据已设置，原值不会回显':'尚未设置凭据；保存状态不代表上游已验证'}</small></label>
  <label className="switch-line"><input type="checkbox" checked={provider.enabled===true} onChange={e=>toggleProvider(index,e.target.checked)}/>{provider.enabled?'已启用':'已停用'}</label>
  <details className="advanced"><summary>高级设置</summary><div className="form-grid"><label>显示排序（优先级）<input type="number" min="0" value={Number(provider.priority||0)} onChange={e=>update(providers,index,'priority',Number(e.target.value),setProviders)}/></label><label>等待开始响应（秒）<input type="number" min="1" value={Number(provider.timeout_seconds||120)} onChange={e=>update(providers,index,'timeout_seconds',Number(e.target.value),setProviders)}/><small>只限制等待上游开始响应，不限制回答总时长。</small></label></div><label>额外请求头（JSON）<input value={String(headerDraft[provider.id]??JSON.stringify(provider.headers||{}))} onChange={e=>{setHeaderDraft(current=>({...current,[provider.id]:e.target.value}));try{const parsed=JSON.parse(e.target.value||'{}');if(parsed&&typeof parsed==='object'&&!Array.isArray(parsed))update(providers,index,'headers',parsed,setProviders);}catch{}}}/><small className={headerInvalid?'field-error':''}>{headerInvalid?'请求头 JSON 或值格式不正确。':'保留已有请求头；输入完整 JSON 后保存。'}</small></label></details>
  <div className="actions"><button disabled={u.blocked||busy||loading||providerDirty} title={providerDirty?'请先保存服务商修改':''} onClick={()=>void discover(provider)}>{object(catalogState[provider.id]).loading?'正在获取…':'获取模型候选'}</button><button disabled={u.blocked||busy||loading} onClick={()=>removeProvider(index)}>删除</button></div>
  {object(catalogState[provider.id]).error&&<p className="field-error" role="alert">获取失败：{object(catalogState[provider.id]).error}</p>}{Array.isArray(object(catalogState[provider.id]).models)&&<div className="candidate-list"><p className="hint">候选未发布，勾选后单独发布。已有别名和停用状态保留。</p>{!catalogState[provider.id].models.length&&<p>服务商未返回候选，可手动添加映射。</p>}{catalogState[provider.id].models.map((model:string)=><label className="switch-line" key={model}><input type="checkbox" checked={catalogState[provider.id].selected.includes(model)} onChange={e=>setCatalogState(current=>({...current,[provider.id]:{...current[provider.id],selected:e.target.checked?[...current[provider.id].selected,model]:current[provider.id].selected.filter((item:string)=>item!==model)}}))}/>{model}</label>)}<button className="primary" disabled={u.blocked||busy||providerDirty||catalogState[provider.id].revision!==revision||!catalogState[provider.id].selected.length} onClick={()=>void publish(provider)}>发布勾选模型</button></div>}
 </div>;
 return <div className="provider-mappings"><Card title="模型服务商" description="一个入口管理 OpenAI / Anthropic 原生服务商；保存配置后，单独获取候选并勾选发布。原生协议不代表已验证模型能力。" action={<button disabled={loading||busy||u.blocked||providerDirty} title={providerDirty?'请先保存或撤销当前修改':''} onClick={()=>void load()}>重新读取</button>}><p className={error?'field-error':'hint'}>{loading?'正在读取…':error||`配置版本 ${revision??'—'} · ${mode==='mapped'?'已使用模型映射':'兼容既有配置'}`}</p><fieldset disabled={u.blocked||loading||busy}>{providers.map(renderProvider)}</fieldset><div className="actions"><button disabled={u.blocked||busy||loading||revision===undefined||providers.length>=8} onClick={addProvider}>添加服务商</button><button className="primary" disabled={u.blocked||loading||busy||revision===undefined||!providerDirty||headerInvalid||Boolean(invalidMessage)||providers.some(provider=>!String(provider.display_name||'').trim()||Boolean(validateNamespaceURL(provider.base_url)))} onClick={()=>void save()}>保存服务商与映射</button>{providerDirty&&<button disabled={u.blocked||busy||loading} onClick={resetDraft}>撤销修改</button>}</div></Card>
 <Card title="模型映射" description="搜索按服务商、源模型和公开模型名匹配，每页最多 50 条。"><fieldset disabled={u.blocked||loading||busy}><div className="info-box mapping-mode-note">先保存服务商，再获取候选并勾选发布；也可手动添加映射。优先级仅用于显示排序，不触发重试或负载均衡。</div><label className="field">搜索映射<input value={mappingSearch} onChange={e=>{setMappingSearch(e.target.value);setMappingPage(0);}} placeholder="服务商、源模型或公开模型名"/></label><p className={invalidMessage?'field-error':'hint'}>{invalidMessage|| (mappings.length?`已配置 ${mappings.length} 条映射`:'尚未配置映射')}</p>{mode==='mapped'&&!mappings.some(mapping=>mapping.enabled===true)&&<div className="notice warning">模型目录为空或没有启用映射：没有可用模型，代理尚未就绪；不会回退到旧服务。</div>}{paged.rows.map(({mapping,index})=><div className="mapping-row" key={mapping.id||index}><label>服务商<select disabled={Boolean(mapping.id)} title={mapping.id?"更换来源请删除后新增，以保留模型身份":undefined} value={String(mapping.source_provider||'')} onChange={e=>update(mappings,index,'source_provider',e.target.value,setMappings)}><option value="">选择服务商</option>{providers.map(provider=><option key={provider.id} value={provider.id} disabled={!provider.enabled}>{provider.display_name||provider.id}{provider.enabled?'':'（已停用）'}</option>)}</select></label><label>源模型<input disabled={Boolean(mapping.id)} title={mapping.id?"更换来源请删除后新增":undefined} value={String(mapping.source_model||'')} onChange={e=>update(mappings,index,'source_model',e.target.value,setMappings)}/></label><label>公开模型名<input value={String(mapping.downstream_model||'')} onChange={e=>update(mappings,index,'downstream_model',e.target.value,setMappings)}/></label><label className="switch-line"><input type="checkbox" checked={mapping.enabled===true} disabled={!providers.some(provider=>provider.id===mapping.source_provider&&provider.enabled)} onChange={e=>update(mappings,index,'enabled',e.target.checked,setMappings)}/>{mapping.enabled?'已启用':'已停用'}</label><ModelCapabilities metadata={object(mapping.metadata)} onChange={metadata=>update(mappings,index,'metadata',metadata,setMappings)}/><button disabled={u.blocked||busy||loading} onClick={()=>setMappings(mappings.filter((_,j)=>j!==index))}>删除</button></div>)}<div className="actions"><button disabled={u.blocked||busy||loading||!providers.some(provider=>provider.enabled)} onClick={()=>setMappings([...mappings,{source_provider:providers.find(provider=>provider.enabled)?.id||'',source_model:'',downstream_model:'',order:mappings.length,enabled:false}])}>手动添加映射</button><button disabled={paged.page<=0||busy} onClick={()=>setMappingPage(paged.page-1)}>上一页</button><span>第 {paged.page+1} / {paged.pages} 页</span><button disabled={paged.page+1>=paged.pages||busy} onClick={()=>setMappingPage(paged.page+1)}>下一页</button></div></fieldset></Card></div>;
}

export function ModelCapabilities({metadata,onChange}:{metadata:Obj;onChange:(value:Obj)=>void}){
 const apis:string[]=Array.isArray(metadata.apis)?metadata.apis:[];
 const change=(key:string,value:unknown)=>onChange({...metadata,[key]:value,source:'manual'});
 return <details className="model-capabilities"><summary>模型能力与客户端目录</summary><p className="hint">由你声明上游原生能力；勾选不会进行协议转换或验证。Codex 需要 Responses、上下文和最大输出均有效。</p><div className="form-grid"><label>显示名称<input value={String(metadata.display_name||'')} onChange={e=>change('display_name',e.target.value)}/></label><div><span>API 能力声明</span>{[['chat','Chat Completions'],['responses','Responses（Codex）'],['anthropic','Anthropic']].map(([api,label])=><label className="switch-line" key={api}><input type="checkbox" checked={apis.includes(api)} onChange={e=>change('apis',e.target.checked?[...apis,api]:apis.filter(value=>value!==api))}/>{label}</label>)}</div><label>上下文窗口（Token）<input type="number" min="0" step="1" value={metadata.context_window??''} placeholder="未知" onChange={e=>change('context_window',e.target.value===''?0:Number(e.target.value))}/></label><label>最大输出（Token）<input type="number" min="0" step="1" value={metadata.max_output_tokens??''} placeholder="未知" onChange={e=>change('max_output_tokens',e.target.value===''?0:Number(e.target.value))}/></label></div></details>;
}
