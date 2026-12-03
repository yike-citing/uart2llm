import React,{useCallback,useEffect,useRef,useState} from 'react';
import {createRoot} from 'react-dom/client';
import {request,withDeadline} from './api';
import {EventRecovery} from './recovery';
import {Obj,Point,activeUplinkLabel,aggregateProtocolStats,bytes,cellularStatus,computerLinkLabel,configurationRequiresNetwork,configuredProtocols,countdown,deviceTelemetryValue,explainError,fmt,formatTokenCount,fresh,knownOutcomeSuccessRate,metricBuckets,metricsPeriods,metricsQuery,metricsQueryKey,number,object,sampleHistory,transport,signalQuality,validateMetricsRange,wifiConnected,wifiStatus} from './model';
import {Card,Chart,Icon,Stat,hasUnsavedChanges} from './components';
import {UIContext} from './pages';
import {SwitchboardWorkspace} from './switchboard';
import {ProvidersWorkbench} from './providers-workbench';
import {UsageWorkbench} from './usage-workbench';
import {SessionsWorkbench} from './sessions-workbench';
import {SystemWorkbench} from './system-workbench';
import './style.css';
const pages=[['switchboard','切换台','zap'],['providers','供应商与模型','layers'],['usage','用量与计费','dollar'],['sessions','会话与调试','terminal'],['system','硬件与系统','device']];
const hashAliases:Record<string,string>={overview:'switchboard',apps:'switchboard',device:'system',settings:'system',maintenance:'system'};
const resolvePage=(raw:string)=>{const key=raw.replace(/^#/,'');if(pages.some(p=>p[0]===key))return key;return hashAliases[key]||'switchboard';};
const subtitles:Obj={switchboard:'一键将 Claude Code / Codex / OpenCode 切换到安全硬件上游，实时查看链路与用量。',providers:'内置 14 个主流预设与模型目录发布，自动同步至开发板多目标白名单。',usage:'按模型、服务商与客户端统计 Token、缓存命中率、TTFT、TPS 与估算费用。',sessions:'浏览网关多轮会话、本机 Claude / Codex 历史记录与按需开启的实时抓包调试。',system:'管理 ESP32-S3 串口配对、Wi-Fi / 4G 上行网络、HTTP/2 连接池与固件升级。'};
function espValue(device:Obj,key:string,...aliases:string[]){return deviceTelemetryValue(device,key,...aliases);}
function cellTransportLabel(value:unknown){const raw=String(value||'');return raw==='uart_ppp'?'UART PPP':raw==='usb_rndis'?'USB RNDIS':'';}
function App(){
 const [page,setPage]=useState(()=>resolvePage(location.hash)),[state,setState]=useState<Obj>({}),[config,setConfig]=useState<Obj>({}),[capabilities,setCapabilities]=useState<Obj>({});
 const navigate=(next:string)=>{location.hash=next;};
 useEffect(()=>{const change=()=>{const next=resolvePage(location.hash);if(next!==page&&hasUnsavedChanges()&&!window.confirm('此页面有尚未保存的修改，离开后这些输入会丢失。继续吗？')){window.history.replaceState(null,'','#'+page);return;}setPage(next);};const unload=(e:BeforeUnloadEvent)=>{if(hasUnsavedChanges()){e.preventDefault();e.returnValue='';}};window.addEventListener('hashchange',change);window.addEventListener('beforeunload',unload);return()=>{window.removeEventListener('hashchange',change);window.removeEventListener('beforeunload',unload);};},[page]);
 const [connected,setConnected]=useState(false),[loading,setLoading]=useState(true),[attempt,setAttempt]=useState(0),[feed,setFeed]=useState('正在连接'),[feedExhausted,setFeedExhausted]=useState(false),[now,setNow]=useState(Date.now());
 const [error,setError]=useState(''),[message,setMessage]=useState(''),[busy,setBusy]=useState(false),busyRef=useRef(false),[history,setHistory]=useState<Point[]>([]),[checkingTransaction,setCheckingTransaction]=useState(false);
 const lastState=useRef<Obj>({}),sampleInterval=useRef(1000);sampleInterval.current=Number(config.device?.effective?.['telemetry.interval_ms']||1000);
 const accept=useCallback((v:unknown)=>{const s=object(v);if(!('connected'in s))throw new Error('管理服务未返回有效设备状态。');const p=lastState.current,received=Date.now(),sampled=Date.parse(String(s.sampled_at||''));s._deviceObservedAt=s.device&&p.device&&s.device.session===p.device.session&&s.device.sample_time_ms===p.device.sample_time_ms?p._deviceObservedAt:received;if(s.device)s.device={...object(s.device),sampled_at:s.sampled_at,_legacyFresh:Number.isFinite(sampled)&&received-sampled>=0&&received-sampled<=5000};lastState.current=s;setState(s);setHistory(h=>sampleHistory(h,s,received,sampleInterval.current));},[]);
 const refresh=useCallback(async()=>{accept(await request('/state'));},[accept]);
 const acceptConfig=useCallback((v:unknown)=>{const c=object(v);setConfig({...c,_receivedAt:Date.now()});return c;},[]);
 const readConfig=useCallback(async()=>acceptConfig(await request('/config')),[acceptConfig]);
 const reload=useCallback(async()=>{await refresh();await readConfig();setCapabilities(object(await request('/capabilities')));},[refresh,readConfig]);
 const run=useCallback(async(action:()=>Promise<unknown>,success='操作已完成')=>{if(busyRef.current)return false;busyRef.current=true;setBusy(true);setError('');setMessage('');try{await action();setMessage(success);return true;}catch(e){setError(explainError(e));return false;}finally{busyRef.current=false;setBusy(false);}},[]);
 useEffect(()=>{const timer=setInterval(()=>setNow(Date.now()),1000);return()=>clearInterval(timer);},[]);
 useEffect(()=>{let alive=true,stream:EventSource|undefined;const controller=new AbortController();setLoading(true);setError('');setFeedExhausted(false);
  const recovery=new EventRecovery(()=>{if(alive){setFeedExhausted(true);setFeed('自动恢复已尝试 5 次，实时状态已暂停');}});
  const receive=(e:MessageEvent)=>{if(!alive)return;try{accept(JSON.parse(e.data));}catch{setFeed('状态格式异常，等待下一次更新');}};
  const closeStream=()=>{if(!stream)return;stream.onerror=null;stream.onopen=null;stream.onmessage=null;stream.removeEventListener('state',receive as EventListener);stream.removeEventListener('snapshot',receive as EventListener);stream.close();stream=undefined;};
  const recover=()=>{if(!alive)return;closeStream();const retryNumber=recovery.schedule(()=>{void withDeadline(signal=>request('/state','GET',undefined,signal),controller.signal).then(v=>{if(!alive)return;accept(v);subscribe();}).catch(recover);});if(retryNumber!==null)setFeed(`状态连接中断，正在自动恢复（${retryNumber}/5）`);};
  const subscribe=()=>{if(!alive)return;closeStream();stream=new EventSource('/admin/v1/events');stream.addEventListener('state',receive as EventListener);stream.addEventListener('snapshot',receive as EventListener);stream.onmessage=receive;stream.onopen=()=>{if(alive){setFeed('实时更新已连接');recovery.opened();}};stream.onerror=recover;};
  void withDeadline(signal=>request('/state','GET',undefined,signal),controller.signal).then(async v=>{if(!alive)return;accept(v);setConnected(true);subscribe();const results=await Promise.allSettled([request('/config'),request('/capabilities')]);if(!alive)return;const c=results[0];if(c.status==='fulfilled')acceptConfig(c.value);else setError('配置暂未读取成功，请点击顶部刷新重试。');const cp=results[1];if(cp.status==='fulfilled')setCapabilities(object(cp.value));}).catch(e=>{if(alive){setConnected(false);setError(explainError(e));}}).finally(()=>{if(alive)setLoading(false);});
  return()=>{alive=false;controller.abort();closeStream();recovery.dispose();};
 },[attempt,accept]);
 const pending=Boolean(config.device?.pending);
 useEffect(()=>{if(!state.paired||!state.device)return;let alive=true;void Promise.all([request('/config'),request('/capabilities')]).then(([c,cp])=>{if(alive){acceptConfig(c);setCapabilities(object(cp));}}).catch(()=>{});return()=>{alive=false;};},[state.device?.session,state.device?.revision,state.paired]);
 useEffect(()=>{if(!pending&&!checkingTransaction)return;let alive=true,running=false;const timer=setInterval(()=>{if(running)return;running=true;void request('/config').then(v=>{if(alive){const c=acceptConfig(v);if(!c.device?.pending&&c.device)setCheckingTransaction(false);}}).catch(()=>{/* unresolved operation remains visible */}).finally(()=>{running=false;});},2000);return()=>{alive=false;clearInterval(timer);};},[pending,checkingTransaction]);
 const d=object(state.device),net=object(d.network),llm=object(state.llm),host=object(state.host),deviceConfig=object(config.device?.effective),active=Number(llm.active||0),wifiReady=wifiConnected(net),uplink=activeUplinkLabel(net),cellularCapable=capabilities.device?.cellular?.supported===true;
 const kind=transport(state),isFresh=!feedExhausted&&fresh(state,now,Number(deviceConfig['telemetry.interval_ms']||1000)),left=countdown(config,state,now),maintenance=Boolean(host.firmware_upload),blocked=busy||maintenance,cellStatus=cellularStatus(isFresh?net:{...net,connected:false,_stale:true}),wifiState=wifiStatus(net,!isFresh);
 useEffect(()=>{if(!isFresh)setHistory(h=>sampleHistory(h,feedExhausted?{...state,_feedUnavailable:true}:state,Date.now(),sampleInterval.current));},[isFresh,feedExhausted]);
 const readyProtocolIds=configuredProtocols(config),serviceConfigured=readyProtocolIds.length>0,readyProtocolNames=readyProtocolIds.map(id=>id==='openai'?'OpenAI':'Anthropic').join('、'),providerCatalogMode=String(object(config.provider_catalog).mode||'legacy');
 const status=llm.paused?'已暂停接收新请求':maintenance?'正在维护设备':!state.connected?'设备未连接':!state.paired?'设备等待配对':!isFresh?'正在确认设备状态':!net.connected?'设备尚无可用上行连接':!serviceConfigured?'上游服务待配置':'代理已就绪';
 const statusGood=isFresh&&net.connected&&serviceConfigured&&!llm.paused&&!maintenance;
 const deviceOnline=Boolean(isFresh&&state.connected&&state.paired&&d?.session&&((state.connection?.link?.session??state.link?.link?.session)===d.session));
 const actual=config.effective_listeners?.api_listen,baseURL=actual?`http://${actual}/v1`:'';
 const saveHost=async(patch:Obj)=>run(async()=>{await request('/config','PATCH',{host:patch});await readConfig();},'设置已保存。监听地址需重启后台，其他服务设置用于后续请求。');
 const saveDevice=async(patch:Obj)=>{if(active>0){setError(`仍有 ${active} 个请求运行，请先暂停新请求并等待完成。`);return false;}return run(async()=>{setCheckingTransaction(true);try{await request('/config','PATCH',{device:patch});}finally{await readConfig();await refresh();}},'设置已临时应用，请在倒计时内确认保存，或恢复原配置。');};
 const action=(path:string,body?:unknown,success?:string)=>void run(async()=>{await request(path,'POST',body);await reload();},success);
 const ui:UIContext={state,config,capabilities,deviceConfig,isFresh,kind,blocked,pending,active,baseURL,statusGood,run,reload,readConfig,saveHost,saveDevice,action,setError,onStop:()=>setConnected(false)};
 return <div className="app-shell"><aside className="sidebar"><a href="#" className="brand" onClick={e=>{e.preventDefault();navigate('switchboard');}}><span className="brand-mark"><Icon name="pulse"/></span><span>uart<span className="brand-number">2</span>llm<small>硬件安全 LLM 切换台</small></span></a><span className="nav-caption">工作空间</span><nav aria-label="管理导航">{pages.map(([id,label,icon])=><button key={id} aria-current={page===id?'page':undefined} className={page===id?'selected':''} disabled={!connected} onClick={()=>navigate(id)}><Icon name={icon}/>{label}{page===id&&<i/>}</button>)}</nav><div className="sidebar-bottom"><span className={'status-dot '+(deviceOnline?'good':'')}/><div>{deviceOnline?'设备在线':'待确认'}<small>电脑连接：{computerLinkLabel(state)}<br/>4G 接入：{cellStatus.label.replace(/^4G /,'')}{cellTransportLabel(object(net.cellular).effective_transport)?` · ${cellTransportLabel(object(net.cellular).effective_transport)}`:''}{cellStatus.reason?` · ${cellStatus.reason}`:''}</small></div></div></aside>
 <main><header className="page-header"><div><div className="eyebrow">UART2LLM / CC-SWITCH WORKBENCH</div><h1>{pages.find(p=>p[0]===page)?.[1]}</h1><p>{subtitles[page]}</p></div><div className="header-actions"><span className="pill"><span className="status-dot good"/>免登录 · 本机访问</span><button className="icon-button" aria-label="刷新状态和配置" disabled={busy||!connected} onClick={()=>void run(reload,'状态和配置已刷新。')}><Icon name="refresh"/></button></div></header>
 {error&&<div className="notice error" role="alert"><span>{error}</span><button aria-label="关闭错误提示" onClick={()=>setError('')}>×</button></div>}{message&&<div className="notice success" role="status"><span>{message}</span><button aria-label="关闭完成提示" onClick={()=>setMessage('')}>×</button></div>}
 {feedExhausted&&connected&&<div className="notice warning" role="status"><span>实时状态自动恢复已尝试 5 次。保留最后一次快照，过期数据不代表当前状态。</span><button disabled={loading} onClick={()=>setAttempt(a=>a+1)}>重新连接实时状态</button></div>}
 {!connected?<Card title={loading?'正在连接本机管理服务':'本机管理服务暂不可用'} description="无需填写密码或管理令牌。后台启动后，页面会自动建立本机会话。"><div className="empty-state"><Icon name="plug"/><p>{loading?'正在检查服务状态…':'请确认 uart2llm 后台已运行，然后重新连接。'}</p><button className="primary" disabled={loading} onClick={()=>setAttempt(a=>a+1)}>重新连接</button></div></Card>:<>
 {(pending||checkingTransaction)&&<section className="transaction" role="status"><div><strong>{pending?'有设置等待确认保存':'正在核对上次设置操作的结果'}</strong><p>{pending?`设置已临时应用。${left===null?'正在重新获取设备确认时间。':`剩余约 ${left} 秒，超时将恢复原配置。`}`:'结果可能尚未确定。正在读取设备状态，不会重复提交。'}</p></div><div className="actions"><button disabled={blocked||!isFresh} onClick={()=>void run(async()=>{await request('/config/rollback','POST');setCheckingTransaction(true);await readConfig();},'已请求恢复原配置，等待设备完成。')}>恢复原配置</button><button className="primary" disabled={blocked||!pending||!isFresh||left===0||left===null||configurationRequiresNetwork(deviceConfig)&&!net.connected} onClick={()=>void run(async()=>{await request('/config/confirm','POST');await readConfig();setCheckingTransaction(false);},'配置已确认保存，设备重启后保留。')}>确认保存</button></div></section>}
 <div className={'connection-banner '+(statusGood?'ready':'attention')}><div className="banner-icon"><Icon name={statusGood?'check':'plug'}/></div><div><strong>{status}</strong><p>{statusGood?`本机 → ${kind==='USB'?'原生 USB':kind} → ${uplink} · 已配置 ${readyProtocolNames}`:llm.paused?'已有回答继续完成；恢复后接受新请求。':!state.connected?'请在“硬件与系统”中选择并连接开发板。':!state.paired?'请完成设备配对，随后配置上行网络。':!isFresh?'当前显示上一次数据，正在等待有效的新快照。':net.connected&&!serviceConfigured?(providerCatalogMode==='mapped'?'请在“供应商与模型”中添加预设并启用至少一条模型映射。':'请在“供应商与模型”中添加服务商或兼容设置。'):cellularCapable?'请检查 Wi-Fi 或 4G 设置及设备网络状态。':'请检查 Wi-Fi 网络名称、密码和设备信号。'}</p></div><button disabled={blocked} onClick={()=>action('/proxy/pause',{paused:!llm.paused},llm.paused?'已恢复接收新请求。':'已暂停新请求，已有回答继续完成。')}>{llm.paused?'恢复代理':'暂停代理'}</button></div>

 {page==='switchboard'&&<SwitchboardWorkspace ui={ui} onNavigate={navigate}/>}
 {page==='providers'&&<ProvidersWorkbench ui={ui}/>}
 {page==='usage'&&<UsageWorkbench/>}
 {page==='sessions'&&<SessionsWorkbench/>}
 {page==='system'&&<SystemWorkbench ui={ui}/>}
 <footer><span><span className={'status-dot '+(isFresh?'good':'')}/>{feed} · 最近快照 {state.sampled_at?new Date(state.sampled_at).toLocaleTimeString('zh-CN'):'—'}</span><span>关闭页面，代理继续运行</span></footer></>}
 </main></div>;
}
createRoot(document.getElementById('root')!).render(<React.StrictMode><App/></React.StrictMode>);
