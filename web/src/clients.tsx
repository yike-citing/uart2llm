import React,{useEffect,useRef,useState} from 'react';
import {request,withDeadline} from './api';
import {Card} from './components';
import {Binding,Catalog,Client,Plan,bindingResult,canApplyPlan,operationError,planKey} from './aggregation';
import type {UIContext} from './pages';

const states:Record<string,string>={unconfigured:'未配置',active:'已接入',drifted:'配置已被外部修改',error:'配置异常',restored:'已恢复'};
const clientError=(error:unknown)=>error instanceof Error&&error.name==='TimeoutError'
 ?'等待本机管理服务超时；停止等待不代表服务端已取消或回滚。':operationError(error);

export function PlanPreview({plan,enabled,onApply}:{plan:Plan;enabled:boolean;onApply:()=>void}) {
 return <div className="client-preview"><h3>脱敏预览</h3><p className="hint">配置版本 {plan.revision} · 有效至 {new Date(plan.expires_at).toLocaleString('zh-CN')}</p>{plan.warnings.map((warning,index)=><p className="field-error" key={index}>{warning}</p>)}{!plan.can_apply&&<p className="field-error" role="alert">当前计划不可应用。请根据以上原因补全模型能力、客户端版本或配置后重新预览。</p>}{plan.files.map((file,index)=><div key={index}><p><code>{file.path}</code> · {file.action}</p><div className="table-scroll"><table><thead><tr><th>字段</th><th>当前值（脱敏）</th><th>应用后（脱敏）</th></tr></thead><tbody>{file.changes.map((change,i)=><tr key={i}><td>{change.field}</td><td>{change.before||'未设置'}</td><td>{change.after||'未设置'}</td></tr>)}</tbody></table></div></div>)}{plan.restart_required&&<p className="hint">应用后请重启客户端或新建会话，使地址、模型和目录生效。</p>}<button className="primary" disabled={!enabled||!plan.can_apply} onClick={onApply}>应用此预览</button></div>;
}

export function ClientResult({binding,restoring=false}:{binding:Binding;restoring?:boolean}) {
 const result=bindingResult(binding,restoring);
 return <div className={'notice '+(result.ok?'success':'warning')} role="status"><div><strong>{result.text}</strong>{binding.restart_required&&<p>请重启客户端或新建会话后再调用模型。</p>}{binding.warnings.map((warning,index)=><p key={index}>{warning}</p>)}</div></div>;
}

export function ClientConfiguration({client,catalog,blocked,onRefresh}:{client:Client;catalog:Catalog;blocked:boolean;onRefresh:(signal?:AbortSignal)=>Promise<void>}) {
 const [model,setModel]=useState(()=>catalog.models.some(item=>item.public_model===client.binding?.model)?client.binding!.model:''),[version,setVersion]=useState(client.version||''),[savedPlan,setSavedPlan]=useState<{plan:Plan;key:string}|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[result,setResult]=useState<{binding:Binding;restoring:boolean}|null>(null),[now,setNow]=useState(Date.now());
 const key=planKey(client.id,model,version,catalog.revision),currentKey=useRef(key),busyRef=useRef(false);currentKey.current=key;
 useEffect(()=>{setSavedPlan(null);setError('');},[key]);
 useEffect(()=>{const timer=setInterval(()=>setNow(Date.now()),1000);return()=>clearInterval(timer);},[]);
 const perform=async(action:()=>Promise<void>)=>{if(busyRef.current)return;busyRef.current=true;setBusy(true);setError('');setResult(null);try{await action();}catch(caught){setSavedPlan(null);setError(operationError(caught));}finally{busyRef.current=false;setBusy(false);}};
 // Bound the callback too: callers may not forward the signal or ever settle.
 const refreshAfterOperation=()=>withDeadline(signal=>onRefresh(signal));
 const uncertainOperation=async(message:string):Promise<never>=>{
  setError(message);
  try{await refreshAfterOperation();}
  catch(caught){throw new Error(`${message} 重新检测也未完成：${clientError(caught)} 请使用页面上方“重新检测”确认状态。`);}
  throw new Error(message);
 };
 const preview=()=>void perform(async()=>{
  const requestedKey=key;setSavedPlan(null);
  let plan:Plan;
  try{plan=await withDeadline(signal=>request(`/clients/${client.id}/plan`,'POST',{model,version:version.trim(),revision:catalog.revision},signal)) as Plan;}
  catch(caught){throw new Error(`预览未确认完成，请重新检测客户端状态后重新生成预览。${clientError(caught)}`);}
  if(currentKey.current===requestedKey&&plan.client_id===client.id&&plan.model===model&&plan.revision===catalog.revision)setSavedPlan({plan,key:requestedKey});
  else throw new Error('预览期间选择或配置已变化，请重新预览。');
 });
 const apply=()=>void perform(async()=>{
  if(!canApplyPlan(savedPlan?.plan||null,savedPlan?.key||'',currentKey.current,catalog.revision))throw new Error('预览已失效，请重新生成。');
  const plan=savedPlan!.plan;setSavedPlan(null);
  let binding:Binding;
  try{binding=await withDeadline(signal=>request(`/clients/${client.id}/apply`,'POST',{plan_id:plan.plan_id},signal)) as Binding;}
  catch(caught){return uncertainOperation(`应用未确认完成，请重新检测客户端状态；如存在部分写入，可尝试恢复。${clientError(caught)}`);}
  setResult({binding,restoring:false});try{await refreshAfterOperation();}catch(caught){setError(`操作已返回结果，但重新检测失败：${clientError(caught)} 请使用页面上方“重新检测”确认状态。`);}
 });
 const restore=()=>void perform(async()=>{
  setSavedPlan(null);let binding:Binding;
  try{binding=await withDeadline(signal=>request(`/clients/${client.id}/restore`,'POST',{},signal)) as Binding;}
  catch(caught){return uncertainOperation(`恢复未确认完成，请检查冲突字段并重新检测客户端状态。${clientError(caught)}`);}
  setResult({binding,restoring:true});try{await refreshAfterOperation();}catch(caught){setError(`恢复已返回结果，但重新检测失败：${clientError(caught)} 请使用页面上方“重新检测”确认状态。`);}
 });
 const plan=savedPlan?.key===key?savedPlan.plan:null;
 return <Card title={client.name} description={`${states[client.state]||client.state} · ${client.config_path||'未检测到配置目录'}`}><p>{client.message}</p>{!client.available&&<p className="field-error">客户端当前不可用，请检查安装或配置目录；仍可尝试恢复已有绑定。</p>}{error&&<p className="field-error" role="alert">{error}</p>}{result&&<ClientResult {...result}/>}<fieldset disabled={busy||blocked}><div className="form-grid"><label className="field">公开模型<select value={model} onChange={e=>setModel(e.target.value)}><option value="">选择兼容模型</option>{catalog.models.map(item=><option value={item.public_model} key={item.id}>{item.metadata?.display_name||item.public_model} · {item.provider_name} ({item.public_model})</option>)}</select></label><label className="field">客户端版本<input value={version} onChange={e=>setVersion(e.target.value)} placeholder="例如 0.114.0"/><small>{client.version?`检测版本：${client.version}，可校正。`:'未能确定版本，请输入已安装版本；兼容性由预览检查。'}</small></label></div>{!catalog.models.length&&<div className="notice warning">没有可供此客户端使用的模型。请先在服务设置发布模型并声明原生能力；Codex 还需要 Responses、上下文窗口和最大输出。</div>}<div className="actions"><button disabled={!client.available||!model||!catalog.models.some(item=>item.public_model===model)} onClick={preview}>生成脱敏预览</button><button disabled={!client.binding} onClick={restore}>恢复接入前配置</button></div>{plan&&<><PlanPreview plan={plan} enabled={canApplyPlan(plan,savedPlan?.key||'',key,catalog.revision,now)} onApply={apply}/>{Date.parse(plan.expires_at)<=now&&<p className="field-error">预览已过期，请重新生成。</p>}</>}</fieldset></Card>;
}

export function ClientsPage({ui}:{ui:UIContext}) {
 const [data,setData]=useState<{clients:Client[];catalogs:Record<string,Catalog>}|null>(null),[error,setError]=useState(''),[loading,setLoading]=useState(true),[refresh,setRefresh]=useState(0);
 const revision=ui.config.revision;
 useEffect(()=>{let alive=true;const controller=new AbortController();setLoading(true);setError('');setData(null);
  void Promise.all([withDeadline(signal=>request('/clients','GET',undefined,signal),controller.signal),...['codex','claude'].map(client=>withDeadline(signal=>request(`/catalog?client=${client}`,'GET',undefined,signal),controller.signal))]).then(([raw,codex,claude])=>{if(alive)setData({clients:(raw as {clients:Client[]}).clients,catalogs:{codex:codex as Catalog,claude:claude as Catalog}});}).catch(caught=>{if(alive&&caught.name!=='AbortError')setError(operationError(caught));}).finally(()=>{if(alive)setLoading(false);});return()=>{alive=false;controller.abort();};
 },[refresh,revision]);
 const reload=async(parent?:AbortSignal)=>{const fresh=await withDeadline(signal=>request('/clients','GET',undefined,signal),parent) as {clients:Client[]};if(!parent?.aborted)setData(current=>current?{...current,clients:fresh.clients}:current);};
 return <><Card title="客户端接入" description="检测客户端 → 选择已发布模型 → 核对版本 → 预览 → 应用。预览只显示本工具管理字段。" action={<button disabled={loading||ui.blocked} onClick={()=>setRefresh(value=>value+1)}>重新检测</button>}>{loading&&<p>正在检测客户端与兼容模型…</p>}{error&&<p className="field-error" role="alert">{error}</p>}{data&&!data.clients.length&&<p>没有检测到支持的客户端。当前支持 Codex 和 Claude Code。</p>}</Card>{data?.clients.filter(client=>client.id==='codex'||client.id==='claude').map(client=><ClientConfiguration key={client.id} client={client} catalog={data.catalogs[client.id]} blocked={ui.blocked||loading} onRefresh={reload}/>)}</>;
}
