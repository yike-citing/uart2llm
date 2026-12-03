import React from 'react';
import {afterEach,beforeEach,describe,expect,it,vi} from 'vitest';
import type {Binding,Catalog,Client,Plan,UsagePage,UsageSummary} from './aggregation';
import {ClientConfiguration,ClientResult,PlanPreview} from './clients';
import {UsagePageView,UsageRecords,UsageSummaryView} from './usage';
import {ModelCapabilities,ProviderMappings} from './providers';
import type {UIContext} from './pages';

// A deterministic hook driver invokes the production component and its actual
// event handlers/effect cleanup. It intentionally makes no DOM/layout claim.
// No production helper, request implementation or operation handler is copied.
const driver=vi.hoisted(()=>({active:null as any}));
vi.mock('react',async()=>{
 const actual=await vi.importActual<typeof import('react')>('react');
 return {...actual,
  useState:(initial:any)=>driver.active.state(initial),
  useRef:(initial:any)=>driver.active.ref(initial),
  useEffect:(effect:any,deps:any)=>driver.active.effect(effect,deps),
  useMemo:(make:any,deps:any)=>driver.active.memo(make,deps),
  useId:()=>driver.active.memo(()=>`cross-${driver.active.cursor}`,[]),
 };
});

type Element={type:any;props:any};
class Hooks {
 slots:any[]=[];cursor=0;pending:(()=>void)[]=[];dirty=true;tree:any;renderFn:()=>any;
 constructor(render:()=>any){this.renderFn=render;this.render();}
 state(initial:any){const index=this.cursor++;if(!(index in this.slots))this.slots[index]=typeof initial==='function'?initial():initial;return [this.slots[index],(value:any)=>{this.slots[index]=typeof value==='function'?value(this.slots[index]):value;this.dirty=true;}];}
 ref(initial:any){const index=this.cursor++;return this.slots[index]??(this.slots[index]={current:initial});}
 memo(make:any,deps:any){const index=this.cursor++,old=this.slots[index];if(!old||!same(old.deps,deps))this.slots[index]={deps,value:make()};return this.slots[index].value;}
 effect(effect:any,deps:any){const index=this.cursor++,old=this.slots[index];if(!old||!same(old.deps,deps)){this.slots[index]={deps,cleanup:old?.cleanup};this.pending.push(()=>{old?.cleanup?.();this.slots[index].cleanup=effect();});}}
 render(){let passes=0;do{this.dirty=false;this.cursor=0;driver.active=this;this.tree=this.renderFn();driver.active=null;const pending=this.pending.splice(0);pending.forEach(fn=>fn());if(++passes>30)throw new Error('hook driver failed to settle');}while(this.dirty);return this.tree;}
 async settle(){for(let i=0;i<18;i++){await Promise.resolve();if(this.dirty)this.render();}}
 dispose(){this.slots.forEach(slot=>slot?.cleanup?.());}
}
const same=(a:any,b:any)=>Array.isArray(a)&&Array.isArray(b)&&a.length===b.length&&a.every((value:any,index:number)=>Object.is(value,b[index]));
const all=(node:any,predicate:(element:Element)=>boolean):Element[]=>{
 if(Array.isArray(node))return node.flatMap(item=>all(item,predicate));
 if(!node||typeof node!=='object'||!('props' in node))return [];
 return [...(predicate(node)?[node]:[]),...all(node.props.children,predicate),...all(node.props.action,predicate)];
};
const textOf=(node:any):string=>Array.isArray(node)?node.map(textOf).join(''):node&&typeof node==='object'?textOf(node.props?.children):typeof node==='string'||typeof node==='number'?String(node):'';
const button=(h:Hooks,label:string)=>{const found=all(h.tree,e=>e.type==='button'&&textOf(e).includes(label));expect(found.length,`button ${label}`).toBe(1);return found[0];};
const change=(node:Element,value:string|boolean)=>node.props.onChange({target:{value,checked:value}});
const deferred=<T,>()=>{let resolve!:(value:T)=>void,reject!:(error:unknown)=>void;const promise=new Promise<T>((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};};
const mounts:Hooks[]=[];
const mount=(render:()=>any)=>{const hooks=new Hooks(render);mounts.push(hooks);return hooks;};
const instant=Date.parse('2026-10-23T07:00:00Z');
const provider={id:'p1',display_name:'Synthetic provider',protocol:'openai',base_url:'https://provider.invalid/v1',credential_ref:'provider-p1',enabled:true,priority:0,timeout_seconds:120,headers:{}};
const metadata={display_name:'Original',apis:['responses'],context_window:32000,max_output_tokens:4000,input_modalities:['text','image'],reasoning_efforts:['low','high'],supports_tools:false,source:'provider'};
const mapping={id:'stable-mapping',source_provider:'p1',source_model:'native',downstream_model:'alias',enabled:true,order:0,metadata};
const model={id:mapping.id,provider_id:'p1',provider_name:provider.display_name,source_model:'native',public_model:'alias',protocol:'openai',metadata};
const catalog:Catalog={revision:7,models:[model,{...model,id:'second',public_model:'second'}]};
const binding:Binding={client_id:'codex',model:'alias',state:'active',updated_at:new Date(instant).toISOString(),restart_required:true,warnings:[]};
const client:Client={id:'codex',name:'Synthetic Codex',config_path:'synthetic/config.toml',version:'0.114.0',state:'active',available:true,message:'synthetic',binding};
const plan:Plan={plan_id:'cross-plan',client_id:'codex',model:'alias',revision:7,expires_at:new Date(instant+300000).toISOString(),restart_required:true,can_apply:true,warnings:[],files:[]};
const status={since:new Date(instant-3600000).toISOString(),oldest:null,retained:51,truncated:false,last_saved_at:null,persistence_error:'',dropped:0};
const tokens={input:0,fresh_input:0,cache_read:0,cache_write:0,output:0,reasoning:0,total:0};
const summary:UsageSummary={total:51,succeeded:0,failed:0,unknown:49,cancelled:1,rejected:1,usage_reported:0,usage_missing:51,tokens,groups:[],status};
const page:UsagePage={items:[],offset:0,limit:50,total:51,status};
function context():UIContext{return {config:{revision:7},blocked:false,readConfig:vi.fn(async()=>({revision:7}))} as unknown as UIContext;}
function mockHTTP(handler:(path:string,method:string,body:any,signal?:AbortSignal)=>any){
 const calls:{path:string;method:string;body:any;signal?:AbortSignal}[]=[];
 vi.stubGlobal('fetch',vi.fn(async(url:string,init:RequestInit={})=>{
  const path=url.replace('/admin/v1',''),method=init.method||'GET',body=init.body?JSON.parse(String(init.body)):undefined;
  calls.push({path,method,body,signal:init.signal||undefined});
  const value=await handler(path,method,body,init.signal||undefined);
  return value instanceof Response?value:new Response(JSON.stringify(value),{headers:{'Content-Type':'application/json'}});
 }));return calls;
}
beforeEach(()=>{vi.useFakeTimers();vi.setSystemTime(instant);});
afterEach(()=>{mounts.splice(0).forEach(h=>h.dispose());driver.active=null;vi.unstubAllGlobals();vi.restoreAllMocks();vi.useRealTimers();});

describe('P0 independent component/API cross tests',()=>{
 it('editing a paged alias and a capability preserves identity and every untouched metadata field in the real PUT body',async()=>{
  const mappings=Array.from({length:51},(_,i)=>({...mapping,id:`id-${i}`,downstream_model:`alias-${i}`,source_model:`native-${i}`}));
  const calls=mockHTTP((path,method,body)=>path==='/providers'&&method==='PUT'?{...body,revision:8}:{providers:[provider],model_mappings:mappings,revision:7,mode:'mapped'});
  const h=mount(()=>ProviderMappings({ui:context()}));await h.settle();button(h,'下一页').props.onClick();h.render();
  const row=all(h.tree,e=>e.props.className==='mapping-row')[0];
  expect(all(row,e=>(e.type==='select'||e.type==='input')&&e.props.disabled===true).length).toBeGreaterThanOrEqual(2);
  change(all(row,e=>e.type==='input'&&e.props.value==='alias-50')[0],'renamed');h.render();
  const capability=all(h.tree,e=>e.type===ModelCapabilities)[0];
  const editor=ModelCapabilities(capability.props);
  change(all(editor,e=>e.type==='input'&&e.props.value===32000)[0],'64000');h.render();
  button(h,'保存服务商与映射').props.onClick();await h.settle();
  const body=calls.find(call=>call.method==='PUT')!.body;
  expect(body.revision).toBe(7);expect(body.model_mappings[50]).toEqual({...mappings[50],downstream_model:'renamed',metadata:{...metadata,context_window:64000,source:'manual'}});
  expect(body.model_mappings[0]).toEqual(mappings[0]);expect(calls.some(call=>call.path.startsWith('/catalog'))).toBe(false);
 });
 it('candidate UI starts unchecked and a checkbox submits exactly that source, preserving a disabled alias',async()=>{
  const original={...mapping,enabled:false};
  const calls=mockHTTP((path,method,body)=>{
   if(path==='/catalog/discover')return {provider_id:'p1',revision:7,models:['native','unselected','new']};
   if(path==='/catalog/publish')return {providers:[provider],model_mappings:[original,{...mapping,id:'new-id',source_model:body.models[0],downstream_model:body.models[0]}],revision:8};
   return {providers:[provider],model_mappings:[original],revision:7};
  });
  const h=mount(()=>ProviderMappings({ui:context()}));await h.settle();button(h,'获取模型候选').props.onClick();await h.settle();
  expect(button(h,'发布勾选模型').props.disabled).toBe(true);
  const candidate=all(h.tree,e=>e.type==='label'&&textOf(e)==='new')[0];change(all(candidate,e=>e.type==='input')[0],true);h.render();
  button(h,'发布勾选模型').props.onClick();await h.settle();
  expect(calls.filter(call=>call.path==='/catalog/publish')).toEqual([expect.objectContaining({method:'POST',body:{provider_id:'p1',revision:7,models:['new']}})]);
  expect(all(h.tree,e=>e.type===ModelCapabilities)[0].props.metadata).toEqual(metadata);
 });
 it('a publication 409 keeps selection for inspection and does not replay the mutation',async()=>{
  const calls=mockHTTP(path=>path==='/catalog/discover'?{provider_id:'p1',revision:7,models:['native']}:path==='/catalog/publish'?new Response('{"error":{"message":"revision conflict"}}',{status:409}):{providers:[provider],model_mappings:[mapping],revision:7});
  const h=mount(()=>ProviderMappings({ui:context()}));await h.settle();button(h,'获取模型候选').props.onClick();await h.settle();
  const candidate=all(h.tree,e=>e.type==='label'&&textOf(e)==='native')[0];change(all(candidate,e=>e.type==='input')[0],true);h.render();
  button(h,'发布勾选模型').props.onClick();await h.settle();
  expect(textOf(h.tree)).toContain('发生冲突');expect(calls.filter(call=>call.path==='/catalog/publish')).toHaveLength(1);
  expect(all(h.tree,e=>e.type==='label'&&textOf(e)==='native')[0].props.children[0].props.checked).toBe(true);
 });
 it('discards an in-flight preview when the catalog revision changes and never enables apply',async()=>{
  const pending=deferred<Plan>();const calls=mockHTTP(()=>pending.promise);let current=catalog;
  const h=mount(()=>ClientConfiguration({client,catalog:current,blocked:false,onRefresh:async()=>{}}));
  button(h,'生成脱敏预览').props.onClick();h.render();current={...catalog,revision:8};h.render();pending.resolve(plan);await h.settle();
  expect(all(h.tree,e=>e.type===PlanPreview)).toHaveLength(0);expect(textOf(h.tree)).toContain('选择或配置已变化');
  expect(calls.map(call=>call.body)).toEqual([{model:'alias',version:'0.114.0',revision:7}]);
 });
 it.each(['model','version','revision'])('invalidates an already displayed plan after changing %s',async field=>{
  mockHTTP(()=>plan);let current=catalog;const h=mount(()=>ClientConfiguration({client,catalog:current,blocked:false,onRefresh:async()=>{}}));
  button(h,'生成脱敏预览').props.onClick();await h.settle();expect(all(h.tree,e=>e.type===PlanPreview)).toHaveLength(1);
  if(field==='revision')current={...catalog,revision:8};else if(field==='model')change(all(h.tree,e=>e.type==='select')[0],'second');else change(all(h.tree,e=>e.type==='input')[0],'0.115.0');h.render();
  expect(all(h.tree,e=>e.type===PlanPreview)).toHaveLength(0);
 });
 it.each([{client_id:'claude'},{model:'second'},{revision:8}])('rejects mismatched successful preview JSON %j',async mismatch=>{
  mockHTTP(()=>({...plan,...mismatch}));const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:async()=>{}}));button(h,'生成脱敏预览').props.onClick();await h.settle();expect(all(h.tree,e=>e.type===PlanPreview)).toHaveLength(0);
 });
 it('expiry is checked again by the operation handler even before the one-second timer rerenders',async()=>{
  const calls=mockHTTP(()=>plan);const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:async()=>{}}));button(h,'生成脱敏预览').props.onClick();await h.settle();
  const preview=all(h.tree,e=>e.type===PlanPreview)[0];vi.setSystemTime(instant+300001);preview.props.onApply();await h.settle();expect(calls).toHaveLength(1);expect(textOf(h.tree)).toContain('预览已失效');
 });
 it('a failed apply refreshes detection, clears the plan and preserves the mutation error if detection also fails',async()=>{
  const calls=mockHTTP(path=>path.endsWith('/plan')?plan:new Response('{"error":{"message":"file fingerprint conflict"}}',{status:409}));
  const refresh=vi.fn(async()=>{throw new Error('detection unavailable');});const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:refresh}));button(h,'生成脱敏预览').props.onClick();await h.settle();all(h.tree,e=>e.type===PlanPreview)[0].props.onApply();await h.settle();
  expect(calls.at(-1)?.body).toEqual({plan_id:'cross-plan'});expect(refresh).toHaveBeenCalledOnce();expect(textOf(h.tree)).toContain('file fingerprint conflict');expect(all(h.tree,e=>e.type===PlanPreview||e.type===ClientResult)).toHaveLength(0);
 });
 it('HTTP 200 with an error binding is rendered as a warning rather than an applied success',async()=>{
  mockHTTP(path=>path.endsWith('/plan')?plan:{...binding,state:'error',warnings:['partial write; synthetic recovery required']});
  const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:async()=>{}}));button(h,'生成脱敏预览').props.onClick();await h.settle();all(h.tree,e=>e.type===PlanPreview)[0].props.onApply();await h.settle();
  const result=ClientResult(all(h.tree,e=>e.type===ClientResult)[0].props);expect(result.props.className).toContain('warning');expect(textOf(result)).toContain('partial write');expect(textOf(result)).not.toContain('配置已应用');
 });
 it('two clicks before React rerenders send at most one mutation, and restore sends an empty JSON object',async()=>{
  const pending=deferred<Binding>();const calls=mockHTTP(()=>pending.promise);const refresh=vi.fn(async()=>{});const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:refresh}));
  const restore=button(h,'恢复接入前配置');restore.props.onClick();restore.props.onClick();expect(calls).toHaveLength(1);expect(calls[0]).toMatchObject({path:'/clients/codex/restore',method:'POST',body:{}});
  pending.resolve({...binding,state:'restored'});await h.settle();expect(refresh).toHaveBeenCalledOnce();
 });
 it('a stalled apply must release the client controls after a bounded deadline and report an uncertain operation',async()=>{
  // Reachable with a local proxy that accepted the POST but never completes
  // its HTTP response. Other P0 reads use withDeadline's default 10 seconds.
  // Keep this ordinary failing regression until the implementation is fixed;
  // do not invert the assertion to bless a permanently disabled recovery UI.
  const pending=deferred<Binding>();const calls=mockHTTP(path=>path.endsWith('/plan')?plan:pending.promise);
  const h=mount(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh:async()=>{}}));button(h,'生成脱敏预览').props.onClick();await h.settle();all(h.tree,e=>e.type===PlanPreview)[0].props.onApply();await h.settle();
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(calls.filter(call=>call.path.endsWith('/apply'))).toHaveLength(1);
  expect(all(h.tree,e=>e.type==='fieldset')[0].props.disabled,'a bounded deadline should release restore/model controls').toBe(false);
  expect(textOf(h.tree)).toMatch(/未确认|超时|重新检测/);
 });
 it('pages keep identical UTC boundaries and draft filters never leak into page two',async()=>{
  const calls=mockHTTP(path=>path.startsWith('/usage/summary')?summary:{...page,offset:Number(new URL(path,'http://synthetic.invalid').searchParams.get('offset'))});
  const h=mount(()=>UsagePageView());await h.settle();
  change(all(h.tree,e=>e.type==='input'&&e.props.placeholder==='留空为全部，包括已删除模型/服务商')[0],'draft-only');h.render();
  vi.setSystemTime(instant+60000);button(h,'下一页').props.onClick();await h.settle();
  const queries=calls.map(call=>new URL(call.path,'http://synthetic.invalid').searchParams);
  expect(queries.map(query=>query.get('end'))).toEqual(Array(4).fill('2026-10-23T07:00:00.000Z'));
  expect(queries.map(query=>query.get('offset'))).toEqual(['0','0','50','50']);expect(queries.every(query=>!query.has('provider_id'))).toBe(true);
 });
 it('a filter submission resets pagination and both requests share the newly anchored range and encoded model',async()=>{
  const calls=mockHTTP(path=>path.startsWith('/usage/summary')?summary:page);const h=mount(()=>UsagePageView());await h.settle();button(h,'下一页').props.onClick();await h.settle();
  const inputs=all(h.tree,e=>e.type==='input'&&e.props.placeholder==='留空为全部，包括已删除模型/服务商');change(inputs[1],'model +/& alias');h.render();vi.setSystemTime(instant+60000);
  all(h.tree,e=>e.type==='form')[0].props.onSubmit({preventDefault(){}});await h.settle();
  const queries=calls.slice(-2).map(call=>new URL(call.path,'http://synthetic.invalid').searchParams);for(const query of queries){expect(query.get('offset')).toBe('0');expect(query.get('model')).toBe('model +/& alias');expect(query.get('end')).toBe('2026-10-23T07:01:00.000Z');}
 });
 it('one failed statistics endpoint cannot erase the other endpoint or turn failure into an empty successful table',async()=>{
  mockHTTP(path=>path.startsWith('/usage/summary')?new Response('{"error":{"message":"ledger unavailable"}}',{status:503}):page);
  const h=mount(()=>UsagePageView());await h.settle();expect(textOf(h.tree)).toContain('汇总读取失败');expect(textOf(h.tree)).toContain('ledger unavailable');expect(all(h.tree,e=>e.type===UsageRecords)).toHaveLength(1);expect(all(h.tree,e=>e.type===UsageSummaryView)).toHaveLength(0);
 });
 it('late results from a previous page cannot overwrite a newer query even if fetch ignores abort',async()=>{
  const pending=deferred<UsagePage>();let count=0;
  mockHTTP(path=>path.startsWith('/usage/summary')?summary:++count===2?pending.promise:{...page,total:51+count});
  const h=mount(()=>UsagePageView());await h.settle();button(h,'下一页').props.onClick();await h.settle();
  // A fresh filter submit is allowed while the previous query is loading only
  // through the existing form submit event (e.g. Enter in an input).
  all(h.tree,e=>e.type==='form')[0].props.onSubmit({preventDefault(){}});await h.settle();
  expect(all(h.tree,e=>e.type===UsageRecords)[0].props.page.total).toBe(54);
  pending.resolve({...page,total:999});await h.settle();expect(all(h.tree,e=>e.type===UsageRecords)[0].props.page.total).toBe(54);
 });
});
