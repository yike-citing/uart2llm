import {describe,it,expect} from 'vitest';
import {APIError} from './api';
import {Binding,Plan,UsageCounts,UsagePage,UsageStatus,bindingResult,canApplyPlan,emptyUsageFilters,errorCodeDisplay,fillSeriesBuckets,formatLatencyMs,operationError,planKey,usageQuery,usageSuccessRate} from './aggregation';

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
   expect(bindingResult(binding).text).not.toContain('配置已应用');
  expect(bindingResult({...binding,state:'active'}).ok).toBe(true);expect(bindingResult({...binding,state:'restored'},true).ok).toBe(true);
 });
 it('shows conflicts and unavailable reasons without turning them into success',()=>{
  expect(operationError(new APIError(409,'{"error":{"message":"file changed"}}'))).toContain('重新检测并预览');
  expect(operationError(new APIError(503,'{"error":{"message":"storage unavailable"}}'))).toContain('storage unavailable');
 });
 it('fills missing day buckets, formats latency readably, and explains 401 auth errors',()=>{
  const start=new Date('2026-12-01T00:00:00Z');
  const end=new Date('2026-12-04T00:00:00Z');
  const filled=fillSeriesBuckets([
   {start:'2026-12-01T00:00:00Z',requests:2,succeeded:2,failed:0,input_tokens:100,cache_read_tokens:0,output_tokens:20,total_tokens:120},
   {start:'2026-12-04T00:00:00Z',requests:1,succeeded:1,failed:0,input_tokens:50,cache_read_tokens:0,output_tokens:10,total_tokens:60},
  ],start,end,'day');
  expect(filled).toHaveLength(4);
  expect(filled[1].total_tokens).toBe(0);
  expect(filled[2].total_tokens).toBe(0);
  expect(formatLatencyMs(850)).toBe('850 ms');
  expect(formatLatencyMs(17372)).toBe('17.4 秒');
  expect(errorCodeDisplay('upstream_http_error',401)).toContain('API Key');
 });
});
