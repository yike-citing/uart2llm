import React from 'react';
import {afterEach,beforeEach,describe,expect,it,vi} from 'vitest';
import {ClientConfiguration,ClientResult,PlanPreview} from './clients';
import type {Binding,Catalog,Client,Plan} from './aggregation';

// Drive the component's real handlers without adding a DOM dependency.
const driver=vi.hoisted(()=>({active:null as any}));
vi.mock('react',async()=>({
 ...await vi.importActual<typeof import('react')>('react'),
 useState:(initial:any)=>driver.active.state(initial),
 useRef:(initial:any)=>driver.active.ref(initial),
 useEffect:(effect:any,deps:any)=>driver.active.effect(effect,deps),
}));
class Hooks {
 slots:any[]=[];cursor=0;dirty=true;tree:any;pending:(()=>void)[]=[];
 constructor(readonly component:()=>any){this.render();}
 state(initial:any){const index=this.cursor++;if(!(index in this.slots))this.slots[index]=typeof initial==='function'?initial():initial;return [this.slots[index],(value:any)=>{this.slots[index]=typeof value==='function'?value(this.slots[index]):value;this.dirty=true;}];}
 ref(initial:any){const index=this.cursor++;return this.slots[index]??(this.slots[index]={current:initial});}
 effect(effect:()=>any,deps:any[]){const index=this.cursor++,old=this.slots[index];if(!old||deps.some((value,i)=>!Object.is(value,old.deps[i]))){this.slots[index]={deps,cleanup:old?.cleanup};this.pending.push(()=>{old?.cleanup?.();this.slots[index].cleanup=effect();});}}
 render(){let passes=0;do{this.dirty=false;this.cursor=0;driver.active=this;this.tree=this.component();driver.active=null;this.pending.splice(0).forEach(effect=>effect());if(++passes>30)throw new Error('component did not settle');}while(this.dirty);}
 async settle(){for(let i=0;i<40;i++){await Promise.resolve();if(this.dirty)this.render();}}
 dispose(){this.slots.forEach(slot=>slot?.cleanup?.());}
}
function elements(node:any,type:any):any[]{
 if(Array.isArray(node))return node.flatMap(item=>elements(item,type));
 if(!node||typeof node!=='object'||!node.props)return [];
 return [...(node.type===type?[node]:[]),...elements(node.props.children,type)];
}
function text(node:any):string{return Array.isArray(node)?node.map(text).join(''):node&&typeof node==='object'?text(node.props?.children):typeof node==='string'||typeof node==='number'?String(node):'';}
const click=(h:Hooks,label:string)=>elements(h.tree,'button').find(button=>text(button)===label).props.onClick();
const disabled=(h:Hooks)=>elements(h.tree,'fieldset')[0].props.disabled;
const deferred=<T,>()=>{let resolve!:(value:T)=>void;const promise=new Promise<T>(yes=>{resolve=yes;});return {promise,resolve};};
const now=Date.parse('2026-10-23T07:00:00Z');
const binding:Binding={client_id:'codex',model:'synthetic',state:'active',updated_at:new Date(now).toISOString(),restart_required:true,warnings:[]};
const client:Client={id:'codex',name:'Synthetic',config_path:'synthetic/config.toml',version:'0.114.0',state:'active',available:true,message:'',binding};
const catalog:Catalog={revision:7,models:[{id:'synthetic-id',provider_id:'synthetic-provider',provider_name:'Synthetic',source_model:'synthetic',public_model:'synthetic',protocol:'openai'}]};
const plan:Plan={plan_id:'synthetic-plan',client_id:'codex',model:'synthetic',revision:7,expires_at:new Date(now+300000).toISOString(),restart_required:true,can_apply:true,warnings:[],files:[]};
type Operation='plan'|'apply'|'restore';
const mounts:Hooks[]=[];
function mount(onRefresh:(signal?:AbortSignal)=>Promise<void>){const h=new Hooks(()=>ClientConfiguration({client,catalog,blocked:false,onRefresh}));mounts.push(h);return h;}
function mockHTTP(operation:Operation,response:()=>unknown){
 const fetch=vi.fn(async(path:string,init:RequestInit)=>{
  const value=path.endsWith('/'+operation)?await response():plan;
  return value instanceof Response?value:new Response(JSON.stringify(value));
 });vi.stubGlobal('fetch',fetch);return fetch;
}
async function start(h:Hooks,operation:Operation){
 if(operation==='restore')click(h,'恢复接入前配置');
 else {click(h,'生成脱敏预览');await h.settle();if(operation==='apply')elements(h.tree,PlanPreview)[0].props.onApply();}
 await h.settle();
}
beforeEach(()=>{vi.useFakeTimers();vi.setSystemTime(now);});
afterEach(()=>{mounts.splice(0).forEach(h=>h.dispose());driver.active=null;vi.unstubAllGlobals();vi.restoreAllMocks();vi.useRealTimers();});

describe('client operation deadline recovery',()=>{
 it.each<Operation>(['plan','apply','restore'])('bounds %s and discards its late response without replaying the POST',async operation=>{
  const pending=deferred<unknown>(),fetch=mockHTTP(operation,()=>pending.promise),refresh=vi.fn(async()=>{}),h=mount(refresh);
  await start(h,operation);expect(disabled(h)).toBe(true);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(disabled(h)).toBe(false);expect(text(h.tree)).toContain('未确认完成');expect(text(h.tree)).toContain('重新检测');
  const calls=fetch.mock.calls.filter(([path])=>path.endsWith('/'+operation));
  expect(calls).toHaveLength(1);expect(calls[0][1].signal?.aborted).toBe(true);expect(calls[0][1].method).toBe('POST');
  expect(refresh).toHaveBeenCalledTimes(operation==='plan'?0:1);
  pending.resolve(operation==='plan'?plan:{...binding,state:operation==='restore'?'restored':'active'});await h.settle();
  expect(elements(h.tree,PlanPreview)).toHaveLength(0);expect(elements(h.tree,ClientResult)).toHaveLength(0);expect(text(h.tree)).toContain('未确认完成');
  expect(fetch.mock.calls.filter(([path])=>path.endsWith('/'+operation))).toHaveLength(1);
  // Releasing busyRef must permit a deliberate new read/preview action.
  click(h,'生成脱敏预览');await h.settle();expect(elements(h.tree,PlanPreview)).toHaveLength(1);
 });

 it.each<Operation>(['apply','restore'])('bounds hanging detection after a successful %s and retains its returned result',async operation=>{
  mockHTTP(operation,()=>({...binding,state:operation==='restore'?'restored':'active'}));
  let signal:AbortSignal|undefined;
  const h=mount(async value=>{signal=value;await new Promise<void>(()=>{});});await start(h,operation);
  expect(elements(h.tree,ClientResult)).toHaveLength(1);expect(disabled(h)).toBe(true);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(disabled(h)).toBe(false);expect(signal?.aborted).toBe(true);expect(elements(h.tree,ClientResult)).toHaveLength(1);
  expect(text(h.tree)).toContain('已返回结果');expect(text(h.tree)).toContain('重新检测失败');
 });

 it.each<Operation>(['apply','restore'])('bounds hanging detection after a rejected %s without losing the original conflict',async operation=>{
  const fetch=mockHTTP(operation,()=>new Response('{"error":{"message":"synthetic fingerprint conflict"}}',{status:409}));
  const h=mount(async()=>{await new Promise<void>(()=>{});});await start(h,operation);
  expect(text(h.tree)).toContain('synthetic fingerprint conflict');
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(disabled(h)).toBe(false);expect(text(h.tree)).toContain('synthetic fingerprint conflict');expect(text(h.tree)).toContain('重新检测也未完成');
  expect(fetch.mock.calls.filter(([path])=>path.endsWith('/'+operation))).toHaveLength(1);expect(elements(h.tree,ClientResult)).toHaveLength(0);
 });

 it('bounds both a stalled apply and a stalled refresh callback, even when both ignore abort',async()=>{
  const fetch=mockHTTP('apply',()=>new Promise<never>(()=>{}));let refreshSignal:AbortSignal|undefined;
  const h=mount(async signal=>{refreshSignal=signal;await new Promise<void>(()=>{});});await start(h,'apply');
  await vi.advanceTimersByTimeAsync(10001);await h.settle();expect(text(h.tree)).toContain('应用未确认完成');
  await vi.advanceTimersByTimeAsync(10001);await h.settle();expect(disabled(h)).toBe(false);expect(refreshSignal?.aborted).toBe(true);
  expect(text(h.tree)).toContain('重新检测也未完成');expect(fetch.mock.calls.filter(([path])=>path.endsWith('/apply'))).toHaveLength(1);
 });
});
