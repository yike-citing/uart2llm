import {APIError} from './api';
import {explainError} from './model';

export type ModelMetadata = {display_name?:string;apis?:string[];context_window?:number;max_output_tokens?:number;input_modalities?:string[];reasoning_efforts?:string[];supports_tools?:boolean;source?:string};
export type CatalogModel = {id:string;provider_id:string;provider_name:string;source_model:string;public_model:string;protocol:string;bridged?:boolean;wire_api?:string;metadata?:ModelMetadata};
export type Catalog = {models:CatalogModel[];revision:number};
export type Binding = {client_id:string;model:string;fast_model?:string;wire_api?:string;state:string;updated_at:string;restart_required:boolean;warnings:string[]};
export type Client = {id:string;name:string;config_path:string;version:string;state:string;available:boolean;message:string;binding:Binding|null};
export type Plan = {plan_id:string;client_id:string;model:string;fast_model?:string;wire_api?:string;revision:number;expires_at:string;restart_required:boolean;can_apply:boolean;warnings:string[];files:{path:string;action:string;changes:{field:string;before:string;after:string}[]}[]};
export type Tokens = {input:number;fresh_input:number;cache_read:number;cache_write:number;output:number;reasoning:number;total:number};
export type UsageStatus = {since:string;oldest:string|null;retained:number;truncated:boolean;last_saved_at:string|null;persistence_error:string;dropped:number};
export type UsageCounts = {total:number;succeeded:number;failed:number;unknown:number;cancelled:number;rejected:number;usage_reported:number;usage_missing:number;tokens:Tokens;cost_by_currency?:Record<string,number>};
export type UsageSummary = UsageCounts & {groups:(UsageCounts & {key:string})[];status:UsageStatus};
export type UsageRecord = {id:string;started_at:string;finished_at:string;config_revision:number;provider_id:string;provider_name:string;client_id:string;protocol:string;endpoint:string;mapping_id:string;public_model:string;source_model:string;response_model:string;outcome:string;http_status:number;streaming:boolean;duration_ms:number;first_byte_ms:number|null;tokens:Tokens|null;error_code?:string;session_id?:string;ttft_ms?:number|null;tps?:number|null;tool_calls?:number;message_turns?:number;bridged?:boolean;cost_micros?:number|null;currency?:string};
export type UsagePage = {items:UsageRecord[];total:number;offset:number;limit:number;status:UsageStatus};
export type UsageFilters = {start:string;end:string;provider_id:string;model:string;client_id:string;protocol:string;outcome:string;group_by:string};
export const emptyUsageFilters:UsageFilters={start:'',end:'',provider_id:'',model:'',client_id:'',protocol:'',outcome:'',group_by:'provider'};

export type PresetModel = {id:string;display_name:string;fast_recommended?:boolean;metadata?:ModelMetadata};
export type ProviderPreset = {id:string;name:string;category:string;protocol:'openai'|'anthropic';base_url:string;website?:string;description:string;models:PresetModel[]};
export type UsageFacets = {providers:string[];models:string[];clients:string[];protocols:string[];outcomes:string[]};
export type SeriesBucket = {start:string;requests:number;succeeded:number;failed:number;input_tokens:number;cache_read_tokens:number;output_tokens:number;total_tokens:number;avg_ttft_ms?:number|null;cost_by_currency?:Record<string,number>};
export type SeriesResult = {start:string;end:string;bucket:string;buckets:SeriesBucket[]};
export type SessionSummary = {session_id:string;client_id:string;primary_model:string;models:string[];provider_names:string[];turns:number;tool_calls:number;bridged_count:number;input_tokens:number;cache_read_tokens:number;output_tokens:number;total_tokens:number;cost_by_currency?:Record<string,number>;avg_ttft_ms?:number|null;started_at:string;last_at:string;error_count:number};
export type SessionsPage = {items:SessionSummary[];total:number;offset:number;limit:number;status:UsageStatus};
export type SessionDetail = {summary:SessionSummary;records:UsageRecord[]};
export type ModelPrice = {model_pattern:string;currency:'USD'|'CNY';input_per_m:number;output_per_m:number;cache_read_per_m?:number;cache_write_per_m?:number};
export type RateEntry = ModelPrice & {built_in:boolean};
export type PricingResponse = {overrides:ModelPrice[];catalog:RateEntry[];revision:number};
export type LocalSessionSummary = {id:string;client:'claude'|'codex';title:string;model?:string;cwd?:string;message_count:number;updated_at:string;size_bytes:number};
export type LocalMessage = {role:string;content:string;model?:string;timestamp?:string};
export type LocalSessionDetail = {summary:LocalSessionSummary;messages:LocalMessage[]};
export type InspectorStatus = {enabled:boolean;expires_at?:string;count:number;capacity:number};
export type InspectorEntrySummary = {id:string;timestamp:string;client_id:string;method:string;path:string;provider_id?:string;public_model?:string;source_model?:string;bridged?:boolean;status:number;duration_ms:number;req_bytes:number;resp_bytes:number};
export type InspectorEntry = InspectorEntrySummary & {req_headers?:Record<string,string>;resp_headers?:Record<string,string>;req_body?:string;resp_body?:string;req_truncated?:boolean;resp_truncated?:boolean};

export function formatSingleCost(micros?:number|null,currency?:string):string {
 if(micros===undefined||micros===null||!Number.isFinite(micros)||micros<=0)return '—';
 const symbol=currency==='CNY'?'¥':'$';
 const val=micros/1_000_000;
 if(val<0.0001)return `${symbol}<0.0001`;
 if(val<0.01)return `${symbol}${val.toFixed(4)}`;
 return `${symbol}${val.toFixed(3)}`;
}

export function formatMicrosCost(costByCurrency?:Record<string,number>):string {
 if(!costByCurrency)return '—';
 const parts:string[]=[];
 for(const [cur,micros] of Object.entries(costByCurrency)){
  if(micros>0)parts.push(formatSingleCost(micros,cur));
 }
 return parts.length?parts.join(' + '):'—';
}

export function usageQuery(filters:UsageFilters,offset=0,now=Date.now()):string {
 const start=filters.start?Date.parse(filters.start):now-86400000,end=filters.end?Date.parse(filters.end):now;
 if(!Number.isFinite(start)||!Number.isFinite(end)||start>=end)throw new Error('请选择有效的开始和结束时间，结束时间必须晚于开始时间。');
 if(end-start>31*86400000)throw new Error('单次查询最多 31 天。');
 const query=new URLSearchParams({start:new Date(start).toISOString(),end:new Date(end).toISOString(),offset:String(Math.max(0,Math.floor(offset))),limit:'50'});
 for(const key of ['provider_id','model','client_id','protocol','outcome','group_by'] as const)if(filters[key].trim())query.set(key,filters[key].trim());
 return '?'+query.toString();
}
export function usageSuccessRate(counts:UsageCounts):string {
 const known=counts.succeeded+counts.failed;
 return known?`${(counts.succeeded/known*100).toFixed(1)}%`:'未知';
}
export const outcomeLabels:Record<string,string>={succeeded:'成功',failed:'失败',unknown:'未知',cancelled:'已取消',rejected:'已拒绝'};
export function clientDisplayName(id?:string|null):string {
 const key=String(id||'').trim().toLowerCase();
 if(!key||key==='legacy'||key==='api')return '本机 API 调用';
 if(key==='web_chat'||key==='playground')return '内置 AI 对话';
 if(key==='claude'||key==='claude-code')return 'Claude Code';
 if(key==='codex'||key==='codex-cli')return 'Codex CLI';
 if(key==='opencode')return 'OpenCode';
 return String(id);
}
export function errorCodeDisplay(code?:string|null,httpStatus?:number):string {
 if(httpStatus===401||httpStatus===403)return '上游鉴权失败，请检查该服务商的 API Key';
 const raw=String(code||'').trim();
 if(!raw)return '—';
 const map:Record<string,string>={
  upstream_http_error:'上游服务返回错误',
  client_cancelled:'客户端主动取消',
  device_not_ready:'开发板未就绪',
  link_down:'串口链路断开',
  upstream_timeout:'上游响应超时',
  upstream_transport_error:'上游连接失败',
  rate_limited:'触发限流',
  proxy_paused:'代理已暂停',
  capacity_exceeded:'并发通道已满',
  model_not_found:'模型未发布',
  upstream_key_missing:'缺少 API Key',
 };
 return map[raw.toLowerCase()]||raw;
}
export function formatLatencyMs(ms?:number|null):string {
 if(ms===undefined||ms===null||!Number.isFinite(ms))return '—';
 if(ms<1000)return `${Math.round(ms)} ms`;
 return `${(ms/1000).toFixed(1)} 秒`;
}
export function fillSeriesBuckets(buckets:SeriesBucket[],start:Date,end:Date,bucket:string):SeriesBucket[]{
 if(!buckets.length||(bucket!=='day'&&bucket!=='hour'))return buckets;
 const stepMs=bucket==='day'?86400000:3600000;
 const byKey=new Map<number,SeriesBucket>();
 for(const b of buckets){
  const t=Math.floor(Date.parse(b.start)/stepMs)*stepMs;
  if(Number.isFinite(t))byKey.set(t,b);
 }
 const first=Math.floor(start.getTime()/stepMs)*stepMs;
 const last=Math.floor(end.getTime()/stepMs)*stepMs;
 if(!Number.isFinite(first)||!Number.isFinite(last)||first>last)return buckets;
 const maxSteps=90;
 const totalSteps=Math.floor((last-first)/stepMs)+1;
 const begin=totalSteps>maxSteps?last-(maxSteps-1)*stepMs:first;
 const out:SeriesBucket[]=[];
 for(let t=begin;t<=last;t+=stepMs){
  const existing=byKey.get(t);
  if(existing){out.push(existing);}
  else{out.push({start:new Date(t).toISOString(),requests:0,succeeded:0,failed:0,input_tokens:0,cache_read_tokens:0,output_tokens:0,total_tokens:0});}
 }
 return out;
}
export function planKey(client:string,model:string,version:string,revision:number):string{return JSON.stringify([client,model,version.trim(),revision]);}
export function canApplyPlan(plan:Plan|null,key:string,expectedKey:string,revision:number,now=Date.now()):boolean {
 return Boolean(plan?.can_apply&&plan.plan_id&&key===expectedKey&&plan.revision===revision&&Date.parse(plan.expires_at)>now);
}
export function operationError(error:unknown):string {
 const detail=explainError(error);
 if(error instanceof APIError&&error.status===409){
  const raw=error.message.toLowerCase();
  if(raw.includes('another management operation')||raw.includes('firmware maintenance')||raw.includes('pending configuration')||raw.includes('finish active')||raw.includes('revision conflict'))return detail;
  return `发生冲突：配置或文件已变化，请重新检测并预览。${detail}`;
 }
 if(error instanceof APIError&&error.status===503)return `此功能暂不可用：${detail}`;
 return detail;
}
export function bindingResult(binding:Binding,restoring=false):{ok:boolean;text:string} {
 const ok=restoring?['restored','unconfigured'].includes(binding.state):binding.state==='active';
 return {ok,text:ok?(restoring?'已恢复客户端配置。':'客户端配置已应用。'):`操作结果：${binding.state||'未知'}。请检查警告并重新检测，必要时恢复。`};
}
