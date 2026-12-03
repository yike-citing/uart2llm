import {APIError} from './api';
import {explainError} from './model';

export type ModelMetadata = {display_name?:string;apis?:string[];context_window?:number;max_output_tokens?:number;input_modalities?:string[];reasoning_efforts?:string[];supports_tools?:boolean;source?:string};
export type CatalogModel = {id:string;provider_id:string;provider_name:string;source_model:string;public_model:string;protocol:string;metadata?:ModelMetadata};
export type Catalog = {models:CatalogModel[];revision:number};
export type Binding = {client_id:string;model:string;state:string;updated_at:string;restart_required:boolean;warnings:string[]};
export type Client = {id:string;name:string;config_path:string;version:string;state:string;available:boolean;message:string;binding:Binding|null};
export type Plan = {plan_id:string;client_id:string;model:string;revision:number;expires_at:string;restart_required:boolean;can_apply:boolean;warnings:string[];files:{path:string;action:string;changes:{field:string;before:string;after:string}[]}[]};
export type Tokens = {input:number;fresh_input:number;cache_read:number;cache_write:number;output:number;reasoning:number;total:number};
export type UsageStatus = {since:string;oldest:string|null;retained:number;truncated:boolean;last_saved_at:string|null;persistence_error:string;dropped:number};
export type UsageCounts = {total:number;succeeded:number;failed:number;unknown:number;cancelled:number;rejected:number;usage_reported:number;usage_missing:number;tokens:Tokens};
export type UsageSummary = UsageCounts & {groups:(UsageCounts & {key:string})[];status:UsageStatus};
export type UsageRecord = {id:string;started_at:string;finished_at:string;config_revision:number;provider_id:string;provider_name:string;client_id:string;protocol:string;endpoint:string;mapping_id:string;public_model:string;source_model:string;response_model:string;outcome:string;http_status:number;streaming:boolean;duration_ms:number;first_byte_ms:number|null;tokens:Tokens|null;error_code?:string};
export type UsagePage = {items:UsageRecord[];total:number;offset:number;limit:number;status:UsageStatus};
export type UsageFilters = {start:string;end:string;provider_id:string;model:string;client_id:string;protocol:string;outcome:string;group_by:string};
export const emptyUsageFilters:UsageFilters={start:'',end:'',provider_id:'',model:'',client_id:'',protocol:'',outcome:'',group_by:'provider'};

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
export function planKey(client:string,model:string,version:string,revision:number):string{return JSON.stringify([client,model,version.trim(),revision]);}
export function canApplyPlan(plan:Plan|null,key:string,expectedKey:string,revision:number,now=Date.now()):boolean {
 return Boolean(plan?.can_apply&&plan.plan_id&&key===expectedKey&&plan.revision===revision&&Date.parse(plan.expires_at)>now);
}
export function operationError(error:unknown):string {
 const detail=explainError(error);
 if(error instanceof APIError&&error.status===409)return `发生冲突：配置或文件已变化，请重新检测并预览。${detail}`;
 if(error instanceof APIError&&error.status===503)return `此功能暂不可用：${detail}`;
 return detail;
}
export function bindingResult(binding:Binding,restoring=false):{ok:boolean;text:string} {
 const ok=restoring?['restored','unconfigured'].includes(binding.state):binding.state==='active';
 return {ok,text:ok?(restoring?'已恢复客户端配置。':'客户端配置已应用。'):`操作结果：${binding.state||'未知'}。请检查警告并重新检测，必要时恢复。`};
}
