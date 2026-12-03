import React from 'react';
import {renderToStaticMarkup} from 'react-dom/server';
import {describe,it,expect} from 'vitest';
import {APIError} from './api';
import {Binding,Plan,UsageCounts,UsagePage,UsageStatus,bindingResult,canApplyPlan,emptyUsageFilters,operationError,planKey,usageQuery,usageSuccessRate} from './aggregation';
import {ClientConfiguration,ClientResult,PlanPreview} from './clients';
import {UsagePersistence,UsageRecords,UsageSummaryView} from './usage';
import {ModelCapabilities} from './providers';

const now=Date.parse('2026-10-23T07:00:00Z');
const plan:Plan={plan_id:'synthetic-plan',client_id:'codex',model:'public',revision:7,expires_at:new Date(now+300000).toISOString(),restart_required:true,can_apply:true,warnings:[],files:[{path:'temporary/config.toml',action:'update',changes:[{field:'model_providers.uart2llm.experimental_bearer_token',before:'[redacted]',after:'[redacted]'}]}]};
const status:UsageStatus={since:'2026-10-23T06:00:00Z',oldest:null,retained:2,truncated:false,last_saved_at:null,persistence_error:'',dropped:0};
const tokens={input:12,fresh_input:9,cache_read:3,cache_write:0,output:5,reasoning:2,total:17};
const counts:UsageCounts={total:7,succeeded:1,failed:1,unknown:3,cancelled:1,rejected:1,usage_reported:1,usage_missing:6,tokens};

describe('request statistics query contract',()=>{
 it('anchors the same UTC range across summary and detail pages and URL encodes filters',()=>{
  const filters={...emptyUsageFilters,provider_id:'provider +/x',model:'model & alias',client_id:'codex',protocol:'responses',outcome:'unknown',group_by:'model'};
  const first=new URLSearchParams(usageQuery(filters,0,now));const next=new URLSearchParams(usageQuery(filters,50,now));
  expect(first.get('start')).toBe('2026-10-22T07:00:00.000Z');expect(first.get('end')).toBe('2026-10-23T07:00:00.000Z');
  expect(next.get('start')).toBe(first.get('start'));expect(next.get('end')).toBe(first.get('end'));
  expect(next.get('offset')).toBe('50');expect(next.get('limit')).toBe('50');
  for(const key of ['provider_id','model','client_id','protocol','outcome','group_by'] as const)expect(first.get(key)).toBe(filters[key]);
 });
 it('converts explicit timezone ranges and accepts the 31 day boundary',()=>{
  const query=new URLSearchParams(usageQuery({...emptyUsageFilters,start:'2026-09-22T15:00:00+08:00',end:'2026-10-23T15:00:00+08:00'}));
  expect(query.get('start')).toBe('2026-09-22T07:00:00.000Z');expect(query.get('end')).toBe('2026-10-23T07:00:00.000Z');
 });
 it.each([['invalid','2026-10-23'],['2026-10-24','2026-10-23'],['2026-10-23','2026-10-23'],['2026-09-01','2026-10-23']])('rejects invalid or unbounded ranges %s %s',(start,end)=>{
  expect(()=>usageQuery({...emptyUsageFilters,start,end},0,now)).toThrow();
 });
 it('excludes unknown, cancellation and rejection from the success denominator',()=>{
  expect(usageSuccessRate(counts)).toBe('50.0%');expect(usageSuccessRate({...counts,succeeded:0,failed:0})).toBe('未知');
 });
});

describe('client preview validity',()=>{
 const key=planKey('codex','public','0.114.0',7);
 it('accepts only an applicable, unexpired plan matching current inputs and revision',()=>{
  expect(canApplyPlan(plan,key,key,7,now)).toBe(true);
  for(const other of [planKey('claude','public','0.114.0',7),planKey('codex','other','0.114.0',7),planKey('codex','public','0.115.0',7),planKey('codex','public','0.114.0',8)])expect(canApplyPlan(plan,key,other,7,now)).toBe(false);
  expect(canApplyPlan(plan,key,key,8,now)).toBe(false);expect(canApplyPlan(plan,key,key,7,now+300000)).toBe(false);
  expect(canApplyPlan({...plan,can_apply:false},key,key,7,now)).toBe(false);expect(canApplyPlan(null,key,key,7,now)).toBe(false);
 });
 it('never presents a partial or unknown operation as success',()=>{
  const binding:Binding={client_id:'codex',model:'public',state:'error',updated_at:'',restart_required:true,warnings:['partial write; restore required']};
  expect(bindingResult(binding).ok).toBe(false);expect(bindingResult({...binding,state:'unknown'},true).ok).toBe(false);
  const html=renderToStaticMarkup(<ClientResult binding={binding}/>);expect(html).toContain('notice warning');expect(html).toContain('partial write');expect(html).not.toContain('配置已应用');
  expect(bindingResult({...binding,state:'active'}).ok).toBe(true);expect(bindingResult({...binding,state:'restored'},true).ok).toBe(true);
 });
 it('shows conflicts and unavailable reasons without turning them into success',()=>{
  expect(operationError(new APIError(409,'{"error":{"message":"file changed"}}'))).toContain('重新检测并预览');
  expect(operationError(new APIError(503,'{"error":{"message":"storage unavailable"}}'))).toContain('storage unavailable');
 });
 it('disables a rejected preview and renders only the supplied field changes',()=>{
  const html=renderToStaticMarkup(<PlanPreview plan={{...plan,can_apply:false,warnings:['Unknown client version']}} enabled={true} onApply={()=>{}}/>);
  expect(html).toContain('disabled=""');expect(html).toContain('当前计划不可应用');expect(html).toContain('Unknown client version');expect(html).toContain('[redacted]');expect(html).toContain('重启客户端');
 });
 it('shows the missing-model and unknown-version reasons before any client mutation',()=>{
  const html=renderToStaticMarkup(<ClientConfiguration client={{id:'codex',name:'Codex',config_path:'temporary/config.toml',version:'',state:'unconfigured',available:true,message:'',binding:null}} catalog={{revision:7,models:[]}} blocked={false} onRefresh={async()=>{}}/>);
  expect(html).toContain('没有可供此客户端使用的模型');expect(html).toContain('未能确定版本');expect(html).toContain('Responses、上下文窗口和最大输出');
  expect(html).toContain('disabled="">生成脱敏预览');expect(html).not.toContain('应用此预览');
 });
});

describe('rendered catalog and statistics boundaries',()=>{
 it('does not declare Responses by default or claim verification',()=>{
  const html=renderToStaticMarkup(<ModelCapabilities metadata={{}} onChange={()=>{}}/>);
  expect(html).toContain('Responses（Codex）');expect(html).toContain('上下文窗口');expect(html).toContain('最大输出');expect(html).not.toContain('checked=""');
 });
 it('shows missing usage independently from actual zero tokens and unknown outcomes',()=>{
  const base={id:'r1',started_at:status.since,finished_at:status.since,config_revision:7,provider_id:'',provider_name:'',client_id:'',protocol:'responses',endpoint:'/v1/responses',mapping_id:'',public_model:'public',source_model:'source',response_model:'announced',outcome:'unknown',http_status:200,streaming:true,duration_ms:12,first_byte_ms:null,tokens:null};
  const page:UsagePage={items:[base,{...base,id:'r2',outcome:'succeeded',tokens:{input:0,fresh_input:0,cache_read:0,cache_write:0,output:0,reasoning:0,total:0}}],total:2,offset:0,limit:50,status};
  const html=renderToStaticMarkup(<UsageRecords page={page}/>);
  expect(html).toContain('未知（未提供 usage）');expect(html).toContain('<strong>0</strong>');expect(html).toContain('未知服务商');expect(html).toContain('首字节未知');expect(html).toContain('announced');expect(html).toContain('source');
 });
 it('renders truncation, dropped records and persistence failures visibly',()=>{
  const html=renderToStaticMarkup(<UsagePersistence status={{...status,truncated:true,dropped:3,persistence_error:'bounded ledger write failed'}}/>);
  expect(html).toContain('历史已截断');expect(html).toContain('3 条记录未接收');expect(html).toContain('bounded ledger write failed');expect(html).toContain('role="alert"');
 });
 it('renders grouped counts with a known-result denominator and explicit missing counts',()=>{
  const html=renderToStaticMarkup(<UsageSummaryView summary={{...counts,groups:[{...counts,key:''}],status}}/>);
  expect(html).toContain('50.0%');expect(html).toContain('未知归属');expect(html).toContain('缺失 6');expect(html).toContain('不补造历史归属');
 });
 it('keeps a real unknown group separate from the empty unattributed group',()=>{
  const html=renderToStaticMarkup(<UsageSummaryView summary={{...counts,groups:[{...counts,key:'',total:11},{...counts,key:'unknown',total:23}],status}}/>);
  expect(html).toContain('<td>未知归属</td><td>11');
  expect(html).toContain('<td>unknown</td><td>23');
  expect(html.match(/<td>未知归属<\/td>/g)).toHaveLength(1);
 });
});
