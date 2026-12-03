import React from 'react';
import {afterEach,beforeEach,describe,expect,it,vi} from 'vitest';
import {ProviderMappings} from './providers';
import type {UIContext} from './pages';

// Run the production handlers and effects without replacing the request layer.
const driver=vi.hoisted(()=>({active:null as any}));
vi.mock('react',async()=>({
 ...await vi.importActual<typeof import('react')>('react'),
 useState:(initial:any)=>driver.active.state(initial),
 useRef:(initial:any)=>driver.active.ref(initial),
 useMemo:(make:any,deps:any)=>driver.active.memo(make,deps),
 useEffect:(effect:any,deps:any)=>driver.active.effect(effect,deps),
 useId:()=>driver.active.memo(()=>`provider-deadline-${driver.active.cursor}`,[]),
}));
const same=(a:any[],b:any[])=>a.length===b.length&&a.every((value,index)=>Object.is(value,b[index]));
class Hooks {
 slots:any[]=[];cursor=0;dirty=true;tree:any;pending:(()=>void)[]=[];
 constructor(readonly component:()=>any){this.render();}
 state(initial:any){const index=this.cursor++;if(!(index in this.slots))this.slots[index]=typeof initial==='function'?initial():initial;return [this.slots[index],(value:any)=>{this.slots[index]=typeof value==='function'?value(this.slots[index]):value;this.dirty=true;}];}
 ref(initial:any){const index=this.cursor++;return this.slots[index]??(this.slots[index]={current:initial});}
 memo(make:any,deps:any[]){const index=this.cursor++,old=this.slots[index];if(!old||!same(old.deps,deps))this.slots[index]={deps,value:make()};return this.slots[index].value;}
 effect(effect:()=>any,deps:any[]){const index=this.cursor++,old=this.slots[index];if(!old||!same(old.deps,deps)){this.slots[index]={deps,cleanup:old?.cleanup};this.pending.push(()=>{old?.cleanup?.();this.slots[index].cleanup=effect();});}}
 render(){let passes=0;do{this.dirty=false;this.cursor=0;driver.active=this;this.tree=this.component();driver.active=null;this.pending.splice(0).forEach(effect=>effect());if(++passes>30)throw new Error('component did not settle');}while(this.dirty);}
 async settle(){for(let i=0;i<60;i++){await Promise.resolve();if(this.dirty)this.render();}}
 dispose(){this.slots.forEach(slot=>slot?.cleanup?.());}
}
type Element={type:any;props:any};
function all(node:any,predicate:(element:Element)=>boolean):Element[]{
 if(Array.isArray(node))return node.flatMap(item=>all(item,predicate));
 if(!node||typeof node!=='object'||!node.props)return [];
 return [...(predicate(node)?[node]:[]),...all(node.props.children,predicate),...all(node.props.action,predicate)];
}
const text=(node:any):string=>Array.isArray(node)?node.map(text).join(''):node&&typeof node==='object'?text(node.props?.children):typeof node==='string'||typeof node==='number'?String(node):'';
const button=(h:Hooks,label:string)=>{const found=all(h.tree,e=>e.type==='button'&&text(e)===label);expect(found,`button ${label}`).toHaveLength(1);return found[0];};
const input=(h:Hooks,value:string)=>{const found=all(h.tree,e=>e.type==='input'&&e.props.value===value);expect(found,`input ${value}`).toHaveLength(1);return found[0];};
const change=(element:Element,value:string|boolean)=>element.props.onChange({target:{value,checked:value}});
const busy=(h:Hooks)=>all(h.tree,e=>e.type==='fieldset').some(element=>element.props.disabled);
const deferred=<T,>()=>{let resolve!:(value:T)=>void;const promise=new Promise<T>(yes=>{resolve=yes;});return {promise,resolve};};
const provider={id:'p1',display_name:'Synthetic provider',protocol:'openai',base_url:'https://provider.invalid/v1',credential_ref:'provider-p1',enabled:true,priority:0,timeout_seconds:120,headers:{}};
const mapping={id:'m1',source_provider:'p1',source_model:'native',downstream_model:'alias',enabled:true,order:0};
const snapshot={providers:[provider],model_mappings:[mapping],revision:7,mode:'mapped'};
const committed={...snapshot,providers:[{...provider,display_name:'Committed provider'}],revision:8};
const discovery={provider_id:'p1',revision:7,models:['candidate']};
type Call={path:string;method:string;body:any;signal?:AbortSignal};
function mockHTTP(handler:(call:Call)=>unknown){
 const calls:Call[]=[];
 vi.stubGlobal('fetch',vi.fn(async(url:string,init:RequestInit={})=>{
  const call={path:url.replace('/admin/v1',''),method:init.method||'GET',body:init.body?JSON.parse(String(init.body)):undefined,signal:init.signal||undefined};calls.push(call);
  const value=await handler(call);return value instanceof Response?value:new Response(JSON.stringify(value));
 }));return calls;
}
const mounts:Hooks[]=[];
async function mount(refresh:()=>Promise<unknown>=vi.fn(async()=>({}))){
 const h=new Hooks(()=>ProviderMappings({ui:{blocked:false,readConfig:refresh} as unknown as UIContext}));mounts.push(h);await h.settle();return h;
}
type Operation='save'|'discover'|'publish';
function matches(call:Call,operation:Operation){return operation==='save'?call.path==='/providers'&&call.method==='PUT':call.path===`/catalog/${operation}`;}
async function prepare(h:Hooks,operation:Operation){
 if(operation==='save'){change(input(h,provider.display_name),'Draft provider');h.render();return button(h,'保存服务商与映射');}
 if(operation==='publish'){
  button(h,'获取模型候选').props.onClick();await h.settle();
  const label=all(h.tree,e=>e.type==='label'&&text(e)==='candidate')[0];change(all(label,e=>e.type==='input')[0],true);h.render();return button(h,'发布勾选模型');
 }
 return button(h,'获取模型候选');
}
beforeEach(()=>{vi.useFakeTimers();});
afterEach(()=>{mounts.splice(0).forEach(h=>h.dispose());driver.active=null;vi.unstubAllGlobals();vi.restoreAllMocks();vi.useRealTimers();});

describe('provider operation deadline recovery',()=>{
 it.each<Operation>(['save','discover','publish'])('bounds %s, ignores its late response, and does not replay duplicate clicks or timeouts',async operation=>{
  const pending=deferred<unknown>();
  const calls=mockHTTP(call=>matches(call,operation)?pending.promise:call.path==='/catalog/discover'?discovery:snapshot);
  const refresh=vi.fn(async()=>({})),h=await mount(refresh),action=await prepare(h,operation);
  action.props.onClick();action.props.onClick();await h.settle();expect(busy(h)).toBe(true);
  expect(calls.filter(call=>matches(call,operation))).toHaveLength(1);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(busy(h)).toBe(false);expect(text(h.tree)).toContain('未确认完成');expect(text(h.tree)).toContain('不代表服务端已取消或回滚');expect(text(h.tree)).toContain('不会自动重新提交');
  const requests=calls.filter(call=>matches(call,operation));expect(requests).toHaveLength(1);expect(requests[0].signal?.aborted).toBe(true);
  expect(refresh).toHaveBeenCalledTimes(operation==='save'?1:0);
  const afterTimeout=text(h.tree);
  pending.resolve(operation==='discover'?discovery:committed);await h.settle();
  expect(text(h.tree)).toBe(afterTimeout);expect(all(h.tree,e=>e.type==='input'&&e.props.value==='Committed provider')).toHaveLength(0);
  await vi.advanceTimersByTimeAsync(30000);await h.settle();expect(calls.filter(call=>matches(call,operation))).toHaveLength(1);
  // A deliberate read works after releasing the lock. Preserve a failed save's
  // draft until the user explicitly discards it before reading the server.
  if(operation==='save'){expect(input(h,'Draft provider')).toBeDefined();button(h,'撤销修改').props.onClick();h.render();}
  button(h,'重新读取').props.onClick();await h.settle();expect(busy(h)).toBe(false);expect(text(h.tree)).not.toContain('未确认完成');
  expect(calls.filter(call=>matches(call,operation))).toHaveLength(1);
 });

 it.each<Operation>(['save','publish'])('bounds the parent refresh after successful %s and retains the committed snapshot',async operation=>{
  const pending=deferred<unknown>(),refresh=vi.fn(()=>pending.promise);
  const calls=mockHTTP(call=>matches(call,operation)?committed:call.path==='/catalog/discover'?discovery:snapshot);
  const h=await mount(refresh);(await prepare(h,operation)).props.onClick();await h.settle();expect(busy(h)).toBe(true);expect(refresh).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(busy(h)).toBe(false);expect(input(h,'Committed provider')).toBeDefined();expect(text(h.tree)).toContain('状态刷新');expect(text(h.tree)).toContain('未确认完成');
  if(operation==='publish')expect(text(h.tree)).toContain('模型已发布');
  const afterTimeout=text(h.tree);pending.resolve({});await h.settle();expect(text(h.tree)).toBe(afterTimeout);
  expect(calls.filter(call=>matches(call,operation))).toHaveLength(1);
 });

 it('bounds refresh after a save conflict without losing the original conflict or drafts',async()=>{
  const refresh=vi.fn(()=>new Promise<never>(()=>{}));
  const calls=mockHTTP(call=>matches(call,'save')?new Response('{"error":{"message":"synthetic revision conflict"}}',{status:409}):snapshot);
  const h=await mount(refresh);(await prepare(h,'save')).props.onClick();await h.settle();expect(busy(h)).toBe(true);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(busy(h)).toBe(false);expect(text(h.tree)).toContain('synthetic revision conflict');expect(input(h,'Draft provider')).toBeDefined();expect(calls.filter(call=>matches(call,'save'))).toHaveLength(1);
 });

 it('bounds both a stalled save and its stalled failure refresh without continuing the write flow',async()=>{
  const calls=mockHTTP(call=>matches(call,'save')?new Promise<never>(()=>{}):snapshot);
  const refresh=vi.fn(()=>new Promise<never>(()=>{})),h=await mount(refresh);(await prepare(h,'save')).props.onClick();await h.settle();
  await vi.advanceTimersByTimeAsync(10001);await h.settle();expect(refresh).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(10001);await h.settle();
  expect(busy(h)).toBe(false);expect(text(h.tree)).toContain('未确认完成');expect(calls.filter(call=>call.method!=='GET')).toHaveLength(1);
 });

 it.each(['credential','metadata'])('bounds a stalled %s step, preserves confirmed credential progress and ignores late metadata',async stage=>{
  const pending=deferred<unknown>();let reads=0;
  const calls=mockHTTP(call=>{
   if(call.path==='/providers'&&call.method==='GET')return ++reads===1?snapshot:stage==='metadata'?pending.promise:committed;
   if(call.path==='/provider-credentials')return stage==='credential'?pending.promise:{saved:true};
   return committed;
  });
  const h=await mount();change(all(h.tree,e=>e.type==='input'&&e.props.type==='password')[0],'synthetic-secret');h.render();button(h,'保存服务商与映射').props.onClick();await h.settle();expect(busy(h)).toBe(true);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();expect(busy(h)).toBe(false);expect(text(h.tree)).toContain('未确认完成');expect(all(h.tree,e=>e.type==='input'&&e.props.type==='password')[0].props.value).toBe(stage==='credential'?'synthetic-secret':'');
  const before=calls.length;pending.resolve(committed);await h.settle();expect(calls).toHaveLength(before);expect(calls.filter(call=>call.path==='/provider-credentials')).toHaveLength(1);
 });

 it('bounds initial loading and ignores the old response after a deliberate new read',async()=>{
  const pending=deferred<unknown>();let reads=0;
  mockHTTP(()=>++reads===1?pending.promise:snapshot);
  const h=await mount();expect(busy(h)).toBe(true);
  await vi.advanceTimersByTimeAsync(10001);await h.settle();expect(busy(h)).toBe(false);expect(button(h,'重新读取').props.disabled).toBe(false);
  button(h,'重新读取').props.onClick();await h.settle();expect(input(h,provider.display_name)).toBeDefined();
  pending.resolve(committed);await h.settle();expect(input(h,provider.display_name)).toBeDefined();expect(all(h.tree,e=>e.type==='input'&&e.props.value==='Committed provider')).toHaveLength(0);
 });
});
