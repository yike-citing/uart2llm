export type Obj = Record<string, any>;
export const object = (v: unknown): Obj => v && typeof v === 'object' && !Array.isArray(v) ? v as Obj : {};
export const number = (v: unknown): number | null => typeof v === 'number' && Number.isFinite(v) ? v : null;
export function scaledInput(raw:string,scale:number){if(raw==='')return null;const n=Number(raw)*scale,rounded=Math.round(n);return Math.abs(n-rounded)<1e-7?rounded:n;}
// ESP-IDF 6.0.1: esp_system.h and esp_flash_partitions.h. Unknown values must
// remain distinguishable from a healthy boot/confirmed image.
export function resetReason(value:unknown){const labels=['原因未知','上电启动','外部复位引脚','软件重启','程序异常重启','中断看门狗重启','任务看门狗重启','看门狗重启','深度睡眠唤醒','电压过低重启','SDIO 复位','USB 复位','JTAG 复位','eFuse 错误复位','电源波动复位','CPU 锁死复位'];return number(value)===null?'未读取':labels[Number(value)]||`未知（${value}）`;}
export function imageState(value:unknown){const labels:Record<number,string>={0:'新镜像，等待首次启动',1:'等待启动自检确认',2:'已确认有效',3:'镜像无效',4:'验证中止，已放弃启动',4294967295:'未定义（无状态标记）'};return number(value)===null?'未读取':labels[Number(value)]||`未知（${value}）`;}
export function signalQuality(value:unknown){const v=number(value);return v===null?'未采集':v>=-67?'良好':v>=-75?'一般':'较弱';}
export function wifiConnected(network:Obj){return typeof network.wifi_connected==='boolean'?network.wifi_connected:Boolean(network.connected&&(!network.active_uplink||network.active_uplink==='wifi'));}
export function activeUplinkLabel(network:Obj){return network.active_uplink==='cellular'?'4G 蜂窝网络':network.active_uplink==='wifi'?`Wi-Fi${network.ssid?` · ${network.ssid}`:''}`:network.connected?(network.ssid?`Wi-Fi · ${network.ssid}`:'网络已连接'):'无可用上行连接';}
export function wifiStatus(network:Obj, stale=false){
 if(stale)return {label:'Wi-Fi 状态过期',tone:'muted',reason:'等待新的设备快照'};
 const configured=network.wifi_configured===true||Boolean(String(network.ssid||'').trim());
 if(network.wifi_enabled===false)return {label:'Wi-Fi 已禁用',tone:'muted',reason:'设备配置未启用 Wi-Fi'};
 if(network.wifi_connected===true||network.active_uplink==='wifi')return {label:'Wi-Fi 在线',tone:'good',reason:network.ssid?`已连接 · ${network.ssid}`:'已连接'};
 if(configured)return {label:'Wi-Fi 待机',tone:'warn',reason:'已配置，当前由其他上行连接提供网络'};
 return {label:'Wi-Fi 未配置',tone:'muted',reason:'尚未保存网络名称'};
}
export function projectedCellularTransport(desired:unknown,capability:Obj,hostTransport:string):'uart_ppp'|'usb_rndis'|''{
 const uart=capability.uart_ppp===true&&capability.uart_wired===true;
 const usb=capability.usb_rndis===true&&capability.usb_host_wired===true&&capability.usb_phy_reserved!==true&&hostTransport!=='USB';
 if(desired==='uart_ppp')return uart?'uart_ppp':'';
 if(desired==='usb_rndis')return usb?'usb_rndis':uart?'uart_ppp':'';
 return usb?'usb_rndis':uart?'uart_ppp':'';
}
export function configurationRequiresNetwork(deviceConfig:Obj){const preference=String(deviceConfig['uplink.preference']||'wifi_first'),wifi=Boolean(String(deviceConfig['wifi.ssid']||'').trim())&&preference!=='cellular_only',cellular=deviceConfig['cellular.enabled']===true&&preference!=='wifi_only';return wifi||cellular;}
export const fmt = (v: unknown, digits = 0) => number(v) === null ? '—' : Number(v).toLocaleString('zh-CN', {maximumFractionDigits: digits});
export type MetricsPeriod='live'|'today'|'24h'|'7d'|'month'|'custom';
export type MetricsBucket='minute'|'hour'|'day';
export const metricsPeriods:[MetricsPeriod,string][]=[['live','实时'],['today','今天'],['24h','24 小时'],['7d','7 天'],['month','本月'],['custom','自定义']];
export function formatTokenCount(value:unknown):string { const n=number(value); if(n===null)return '未提供'; if(n===0)return '0M'; const unit=Math.abs(n)>=1_000_000_000?'B':'M',scale=unit==='B'?1_000_000_000:1_000_000,scaled=n/scale; if(Math.abs(scaled)<0.001)return `<0.001${unit}`; const text=scaled.toFixed(3).replace(/\.?0+$/,''); return `${text}${unit}`; }
export function metricsQuery(period:MetricsPeriod,bucket:MetricsBucket,start?:string,end?:string,timezone?:string){const p=new URLSearchParams({period,bucket,timezone:timezone||Intl.DateTimeFormat().resolvedOptions().timeZone||'UTC'});if(period==='custom'&&start&&end){p.set('start',start);p.set('end',end);}return `/metrics?${p.toString()}`;}
export function validateMetricsRange(period:MetricsPeriod,start:string,end:string,now=Date.now()):string {
 if(period!=='custom')return '';
 if(!start||!end)return '自定义范围需要同时填写开始和结束时间。';
 const from=Date.parse(start),to=Date.parse(end);
 if(!Number.isFinite(from)||!Number.isFinite(to))return '请输入有效的日期和时间。';
 if(to<=from)return '结束时间必须晚于开始时间。';
 if(to-from>31*24*60*60*1000)return '自定义范围最多 31 天。';
 if(to>now+5*60*1000)return '结束时间不能晚于当前时间。';
 return '';
}
export function metricBuckets(value:unknown):Obj[]{const o=object(value);return Array.isArray(o.buckets)?o.buckets.filter(v=>v&&typeof v==='object') as Obj[]:[];}
export function statusText(value:unknown,fallback='未提供'){return value===undefined||value===null||value===''?fallback:String(value);}
function finiteTelemetryValue(value:unknown):unknown {
 if(number(value)!==null)return value;
 if(Array.isArray(value)&&value.length>0&&value.every(v=>number(v)!==null))return value;
 return null;
}
export function telemetryEntry(telemetry:Obj,key:string,now=Date.now(),maxAge=5000):Obj|null {
 const raw=telemetry[key]; if(!raw||typeof raw!=='object'||Array.isArray(raw))return null;
 const entry=object(raw), sampled=Date.parse(String(entry.sampled_at||entry.sampledAt||entry.sample_time||''));
 const age=now-sampled, value=finiteTelemetryValue(entry.value);
 const fresh=Number.isFinite(sampled)&&age>=0&&age<=maxAge;
 return {...entry,value,valid:entry.valid===true&&value!==null&&fresh,_stale:Number.isFinite(sampled)&&!fresh};
}
export function telemetryValue(telemetry:Obj,key:string,now=Date.now(),maxAge=5000):unknown { const entry=telemetryEntry(telemetry,key,now,maxAge); return entry?.valid===true?entry.value:null; }
export function deviceTelemetryValueAt(device:Obj,key:string,now:number,...aliases:string[]):unknown {
 const telemetry=object(device.telemetry), names=[key,...aliases], hasExplicit=names.some(name=>Object.prototype.hasOwnProperty.call(telemetry,name));
 for(const name of names)if(Object.prototype.hasOwnProperty.call(telemetry,name))return telemetryValue(telemetry,name,now);
 const sampled=Date.parse(String(device.sampled_at||'')), sampledFresh=Number.isFinite(sampled)&&now-sampled>=0&&now-sampled<=5000, legacyFresh=device._legacyFresh===true?sampledFresh:(Number.isFinite(sampled)?sampledFresh:true);
 if(hasExplicit||!legacyFresh&&(Object.keys(telemetry).length>0||Object.prototype.hasOwnProperty.call(device,'sampled_at')||Object.prototype.hasOwnProperty.call(device,'_legacyFresh')))return null;
 for(const name of names){const value=number(device[name])??number(object(device.memory)[name]);if(value!==null)return value;}
 return null;
}
export function deviceTelemetryValue(device:Obj,key:string,...aliases:string[]):unknown { return deviceTelemetryValueAt(device,key,Date.now(),...aliases); }
export function telemetrySourceIdentity(device:Obj,key:string,now=Date.now()):string|null { const entry=telemetryEntry(object(device.telemetry),key,now,Number.MAX_SAFE_INTEGER); if(!entry)return null; if(entry.source_uptime_ms!==undefined&&entry.source_uptime_ms!==null)return `uptime:${String(entry.source_uptime_ms)}`; const sampled=String(entry.sampled_at||entry.sampledAt||entry.sample_time||''); return sampled?`sampled:${sampled}`:null; }
export function bytes(v: unknown) {const n = number(v); if(n === null) return '—'; return n >= 1048576 ? `${fmt(n/1048576,1)} MiB` : `${fmt(n/1024,1)} KiB`;}
export function transport(s: Obj) {return s.device?.uart?.active === false || String(s.device?.transport || '').toLowerCase().includes('usb') ? 'USB' : s.device?.uart?.active === true ? 'UART' : '未知';}
export function computerLinkLabel(s:Obj){const raw=String(s.device?.transport||s.connection?.transport||s.transport||'').toLowerCase();if(raw.includes('spi'))return 'SPI';if(raw.includes('usb'))return '原生 USB';if(s.device?.uart?.active===true||raw.includes('uart'))return 'UART';return '未识别';}
const cellularDowngradeReasons=new Map([
 ['pc_native_usb','原生 USB 正用于电脑连接'],['usb_console_reserved','USB 接口被控制台占用'],
 ['usb_driver_unavailable','固件未启用 USB RNDIS 驱动'],['usb_host_unwired','USB Host 未配置接线'],
 ['uart_driver_unavailable','固件未启用 UART PPP 驱动'],['uart_unwired','UART 未配置接线']
]);
const cellularErrorReasons=new Map([
 ['unsupported','当前没有可用的 4G 传输'],['resource_conflict','4G 连接资源被占用'],
 ['power_unavailable','无法控制蜂窝模块电源'],['device_absent','未检测到蜂窝模块'],
 ['attach','蜂窝网络注册失败'],['ppp','UART PPP 建链失败'],['dhcp','USB RNDIS 地址获取失败'],
 ['driver','4G 驱动启动或清理失败']
]);
export function cellularStatus(network:Obj){
 const cell=object(network.cellular);
 if(network._stale)return {label:'4G 待确认',tone:'muted',reason:'数据已过期，等待新的设备快照'};
 if(cell.error_category==='driver_reboot_required')return {label:'4G 断开',tone:'warn',reason:'4G 驱动清理失败，请重启设备后重试'};
 if(cell.enabled===false||cell.phase==='disabled')return {label:'4G 断开',tone:'muted',reason:'已关闭'};
 const transport=String(cell.effective_transport||'');
 const transportReady=transport==='uart_ppp'||transport==='usb_rndis';
 const ready=cell.phase==='ip_ready'&&transportReady&&cell.ip_ready!==false;
 const rawReason=String(cell.downgrade_reason||'').trim(), hasReason=rawReason!==''&&!['none','null'].includes(rawReason.toLowerCase());
 const reason=cellularDowngradeReasons.get(rawReason)||'4G 连接方式已调整';
 if(hasReason&&ready)return {label:'4G 降级',tone:'warn',reason};
 if(ready)return {label:'4G 在线',tone:'good',reason:''};
 if(cell.phase==='unavailable')return {label:'4G 断开',tone:'muted',reason:cellularErrorReasons.get(String(cell.error_category||''))||(hasReason?reason:'4G 暂不可用')};
 if(cell.phase==='starting'||cell.phase==='attaching'||cell.phase==='backoff')return {label:'4G 断开',tone:'muted',reason:cell.phase==='backoff'?'等待重试':'连接中'};
 if(hasReason)return {label:'4G 断开',tone:'muted',reason};
 return {label:'4G 断开',tone:'muted',reason:cellularErrorReasons.get(String(cell.error_category||''))||'未连接'};
}
export function llmFresh(value:Obj,now=Date.now(),maxAge=5000){const sampled=Date.parse(String(value.llm_sampled_at||value.llm?.llm_sampled_at||''));return Number.isFinite(sampled)&&now-sampled>=-1000&&now-sampled<maxAge;}
export function outputRate(llm:Obj){const basis=String(llm.output_rate_basis||'unavailable');const rate=number(llm.output_tokens_per_second);if(rate===null||basis==='unavailable')return {value:null,basis,estimated:false,partial:llm.output_rate_partial===true};return {value:rate,basis,estimated:llm.output_rate_estimated===true,partial:llm.output_rate_partial===true};}
export function fresh(s: Obj, now = Date.now(), interval = 1000) {const age = now - Date.parse(s.sampled_at || ''), deviceAge=now-(s._deviceObservedAt??Date.parse(s.sampled_at||'')); return Boolean(!s._feedUnavailable && s.connected && s.paired && s.device && Number.isFinite(age) && age >= -1000 && age < Math.max(5000, interval*3) && deviceAge < Math.max(5000, interval*3) && (s.connection?.link?.session ?? s.link?.link?.session) === s.device.session);}
export function countdown(config: Obj, s: Obj, now = Date.now()) {if(!config.device?.pending || !fresh(s,now)||config.device.session!==s.device?.session) return null; const deadline=number(config.device.confirm_deadline_ms),current=number(config.device.current_time_ms),received=number(config._receivedAt);if(deadline===null||current===null||received===null||received>now+2000)return null;const elapsed=Math.max(0,now-received);return Math.max(0,Math.min(30,Math.ceil((deadline-current-elapsed)/1000)));}
export type Point = {time:number;sourceTime:number; session:unknown; sample:number|null; tx:number|null; rx:number|null; down:number|null; up:number|null; memory:number|null; psram:number|null; cpu:number|null; temperature:number|null; requests:number|null; telemetrySources?:Record<string,string|null>};
export function sampleHistory(history:Point[], s:Obj, now = Date.now(), interval=1000):Point[] {
  const valid=fresh(s,now,interval), dev=s.device, sample=valid?number(dev.sample_time_ms):null, previous=history.at(-1);
  const parsedSource=Date.parse(s.sampled_at),sourceTime=Number.isFinite(parsedSource)?parsedSource:0;
  if(previous && ((!valid&&previous.sample===null&&previous.sourceTime===sourceTime)||(valid&&previous.session===dev.session&&sample!==null&&previous.sample===sample))) return history;
  const tx=valid?number(dev.link?.tx_bytes):null, rx=valid?number(dev.link?.rx_bytes):null;
  const same=valid && previous && previous.session===dev.session && sample!==null && previous.sample!==null && sample>previous.sample && now-previous.time<10000;
  const delta=same?(sample!-previous!.sample!)/1000:0;
  const rate=(a:number|null,b:number|null|undefined) => same && a!==null && b!==null && b!==undefined && a>=b ? (a-b)/delta/1024 : null;
  const telemetrySources:Record<string,string|null>={memory:valid?telemetrySourceIdentity(dev,'internal_free',now):null,psram:valid?telemetrySourceIdentity(dev,'psram_free',now):null,cpu:valid?telemetrySourceIdentity(dev,'cpu_load_percent',now):null,temperature:valid?telemetrySourceIdentity(dev,'chip_temperature_c',now)??telemetrySourceIdentity(dev,'temperature_celsius',now):null};
  const duplicate=(key:string)=>Boolean(valid&&previous?.telemetrySources?.[key]&&previous.telemetrySources[key]===telemetrySources[key]);
  const read=(pointKey:string,deviceKey:string,...aliases:string[])=>valid&&!duplicate(pointKey)?deviceTelemetryValueAt(dev,deviceKey,now,...aliases) as number|null:null;
  const point:Point={time:valid?sourceTime:now,sourceTime,session:valid?dev.session:null,sample,tx,rx,down:rate(tx,previous?.tx),up:rate(rx,previous?.rx),memory:read('memory','internal_free'),psram:read('psram','psram_free'),cpu:read('cpu','cpu_load_percent'),temperature:read('temperature','chip_temperature_c','temperature_celsius','temperature_c'),requests:!s._feedUnavailable&&sourceTime>0&&now-sourceTime<5000?number(s.llm?.requests_last_60s):null,telemetrySources};
  return [...history.filter(p=>now-p.time<=300000),point].slice(-300);
}
export function metricsQueryKey(period:MetricsPeriod,bucket:MetricsBucket,start?:string,end?:string,timezone?:string){return metricsQuery(period,bucket,start,end,timezone);}
export type Field = {key:string; label:string; hint:string; type?:'boolean'|'number'|'password'; min?:number; max?:number; unit?:string; scale?:number; options?:[string, string][]};
export const hostFields:Field[] = [
 {key:'upstream_url',label:'OpenAI 服务地址',hint:'Chat Completions 与 Responses 共用的 HTTPS 地址，例如 https://api.deepseek.com。后续请求生效。'},
 {key:'anthropic_enabled',label:'启用 Anthropic',hint:'允许 Anthropic 原生请求通过设备转发。',type:'boolean'},
 {key:'anthropic_url',label:'Anthropic 命名空间',hint:'精确 API 命名空间，例如 https://api.deepseek.com/anthropic/v1 或 https://api.anthropic.com/v1。'},
 {key:'anthropic_key_source',label:'Anthropic 凭据来源',hint:'共享使用 Chat 密钥；专用密钥单独保存在 Windows 凭据存储。',options:[['shared','共享'],['dedicated','专用']]},
 {key:'max_concurrent',label:'同时处理请求',hint:'1–32 路；开启连接池时支持更高并发，超出上限时可排队等待。',type:'number',min:1,max:32,unit:'路'},
 {key:'queue_timeout_seconds',label:'突发排队等待',hint:'0–120 秒；并发满时短时排队而不是直接拒绝。',type:'number',min:0,max:120,unit:'秒'},
 {key:'pool_enabled',label:'启用 HTTP/2 + Keep-Alive 连接池',hint:'复用上游 TLS 连接以降低串口传输与握手开销。',type:'boolean'},
 {key:'connect_timeout_seconds',label:'建立连接等待',hint:'连接与 TLS 握手的等待上限，不限制回答总时长。',type:'number',min:1,max:600,unit:'秒'},
 {key:'header_timeout_seconds',label:'等待开始响应',hint:'等待上游响应头；不是首 Token 耗时。',type:'number',min:1,max:3600,unit:'秒'},
 {key:'idle_timeout_seconds',label:'无数据等待',hint:'只有持续没有数据传输时才超时。',type:'number',min:1,max:86400,unit:'秒'},
 {key:'api_listen',label:'本机 API 监听地址',hint:'仅回环地址；例如 localhost:8765。保存后重启后台生效。'},
 {key:'admin_listen',label:'管理页面监听地址',hint:'例如 localhost:8766；不能与 API 相同。重启前仍访问当前地址。'},
 {key:'serial_port',label:'设备端口',hint:'通过设备连接表单检测、连接并保存。'},
 {key:'baud',label:'连接波特率',hint:'仅 UART 的电脑打开参数。',type:'number',min:9600,max:3000000},
 {key:'flow_control',label:'连接硬件流控',hint:'仅 UART，需接入 RTS/CTS。',type:'boolean'}
];
export const deviceFields:Field[] = [
 {key:'wifi.ssid',label:'Wi-Fi 名称',hint:'选择附近网络，也可输入隐藏网络名称。最多 32 个 UTF-8 字节。'},
 {key:'wifi.password',label:'Wi-Fi 密码',hint:'留存的密码不会回读；只有明确选择更换或开放网络时才修改。',type:'password'},
 {key:'wifi.hostname',label:'设备网络名称',hint:'局域网主机名，1–32 个字母、数字或连字符。'},
 {key:'ip.dhcp',label:'自动获取网络地址',hint:'推荐保持开启；关闭后填写完整 IPv4 地址。',type:'boolean'},
 {key:'ip.address',label:'设备 IPv4 地址',hint:'例如 192.168.1.50，仅手动地址模式生效。'},
 {key:'ip.gateway',label:'网关',hint:'通常为路由器地址，仅手动模式生效。'},
 {key:'ip.netmask',label:'子网掩码',hint:'例如 255.255.255.0，仅手动模式生效。'},
 {key:'ip.dns',label:'DNS 服务器',hint:'用于 ESP32 解析上游域名，仅手动模式生效。'},
 {key:'uart.baud',label:'设备 UART 波特率',hint:'双端切换后须验证并确认；2 Mbps 填写 2000000。',type:'number',min:9600,max:3000000},
 {key:'uart.flow_control',label:'RTS/CTS 硬件流控',hint:'仅固件配置了对应引脚且实际接线时启用。',type:'boolean'},
 {key:'tcp.connect_timeout_ms',label:'设备 TCP 连接等待',hint:'设备端等待上游 TCP 建连，与电脑超时独立。',type:'number',min:1000,max:120000,scale:1000,unit:'秒'},
 {key:'tcp.idle_timeout_ms',label:'设备 TCP 无数据等待',hint:'设备端关闭长时间没有活动的 TCP 连接。',type:'number',min:1000,max:86400000,scale:1000,unit:'秒'},
 {key:'telemetry.interval_ms',label:'设备状态采样间隔',hint:'电脑约每秒获取一次快照，更快采样不会提高页面刷新率。',type:'number',min:250,max:60000,scale:1000,unit:'秒'},
 {key:'logs.level',label:'设备日志详细程度',hint:'调试时再提高；不改变事件列表的保留容量。',type:'number',min:0,max:5,options:[['0','关闭'],['1','错误'],['2','警告'],['3','信息（推荐）'],['4','调试'],['5','详细']]}
 ,{key:'uplink.preference',label:'上行连接偏好',hint:'选择 Wi-Fi 与 4G 都可用时的优先顺序。',options:[['wifi_only','仅 Wi-Fi'],['wifi_first','Wi-Fi 优先'],['cellular_first','4G 优先'],['cellular_only','仅 4G']]}
 ,{key:'cellular.enabled',label:'启用 4G 蜂窝网络',hint:'启用后按上行连接偏好自动选择可用网络。',type:'boolean'}
 ,{key:'cellular.transport',label:'4G 模块连接方式',hint:'自动模式根据固件能力和实际接线选择。',options:[['auto','自动选择'],['uart_ppp','UART PPP'],['usb_rndis','USB RNDIS']]}
 ,{key:'cellular.apn',label:'APN',hint:'仅 UART PPP 使用；留空表示由运营商或模块自动选择。'}
];
export function validateField(f:Field, v:unknown):string {
 if(f.type==='boolean') return typeof v==='boolean'?'':'请选择开关状态';
 if(f.type==='number') return number(v)!==null && Number.isInteger(v) && Number(v)>=(f.min??-Infinity) && Number(v)<=(f.max??Infinity)?'':`请输入 ${(f.min??0)/(f.scale??1)}–${(f.max??0)/(f.scale??1)} ${f.unit||''}内的数值`;
 if(typeof v!=='string') return '请填写此项';
 if(f.key.endsWith('_url')) return validateNamespaceURL(v);
 if(f.options && !f.options.some(([value])=>value===String(v))) return '请选择列表中的值';
 if(f.key==='wifi.ssid' && (!v || new TextEncoder().encode(v).length>32)) return '请输入 1–32 字节的网络名称';
 if(f.key==='wifi.hostname' && !/^[a-zA-Z0-9-]{1,32}$/.test(v)) return '仅支持 1–32 位字母、数字和连字符';
 if(f.key==='wifi.password') {const n=new TextEncoder().encode(v).length;if(n!==0 && !(n>=8&&n<=63) && !/^[a-fA-F0-9]{64}$/.test(v)) return '请输入 8–63 字节密码或 64 位十六进制密钥';}
 if(f.key==='cellular.apn' && v!=='' && (typeof v!=='string'||!/^[A-Za-z0-9._-]{1,100}$/.test(v))) return 'APN 仅支持 1–100 位英文字母、数字、点、下划线或连字符';
 if(f.key.startsWith('ip.') && f.key!=='ip.dhcp' && !/^(\d{1,3}\.){3}\d{1,3}$/.test(v)) return '请输入 IPv4 地址';
 if(f.key.startsWith('ip.') && f.key!=='ip.dhcp' && v.split('.').some(x=>Number(x)>255 || (x.length>1&&x[0]==='0'))) return 'IPv4 每段应为 0–255，不含前导零';
 if(f.key.endsWith('_listen')) {const m=/^(localhost|127(?:\.\d{1,3}){3}|\[::1\]):([0-9]+)$/.exec(v);if(!m || Number(m[2])<1 || Number(m[2])>65535 || m[1].startsWith('127') && m[1].split('.').some(x=>Number(x)>255)) return '请填写 localhost:端口、127.x.x.x:端口或 [::1]:端口';}
 return '';
}
export type ProtocolName='openai'|'anthropic';
export type ProtocolDefinition={id:ProtocolName;label:string;enabledKey?:string;urlKey:string;keySourceKey?:string;secretKey:string;examples:string[]};
export const protocolDefinitions:ProtocolDefinition[]=[
 {id:'openai',label:'OpenAI',urlKey:'upstream_url',secretKey:'openai_key_set',examples:['https://api.deepseek.com','https://api.openai.com/v1']},
 {id:'anthropic',label:'Anthropic',enabledKey:'anthropic_enabled',urlKey:'anthropic_url',keySourceKey:'anthropic_key_source',secretKey:'anthropic_key_set',examples:['https://api.deepseek.com/anthropic/v1','https://api.anthropic.com/v1']}
];
export function validateNamespaceURL(value:unknown):string {
 if(typeof value!=='string'||!value.trim())return '请输入完整的 HTTPS 地址';
 try {const u=new URL(value);if(u.protocol!=='https:'||!u.hostname||u.username||u.password||u.search||u.hash||value.includes('..'))return '请使用不含凭据、查询参数和 .. 的 HTTPS 地址';}
 catch{return '请输入完整的 HTTPS 地址';}
 return '';
}
export function localProtocolURLs(listen:unknown){
 const address=typeof listen==='string'?listen.trim().replace(/\/$/,''):'';
 const origin=address?(/^https?:\/\//.test(address)?address:`http://${address}`):'';
 return {openai:origin?`${origin}/v1`:'',anthropicSDK:origin?`${origin}/anthropic`:'',anthropicHTTP:origin?`${origin}/anthropic/v1`:''};
}
export function configuredProtocols(config:Obj):ProtocolName[]{
 const catalog=object(config.provider_catalog);
 if(Object.keys(catalog).length>0){
  const mode=String(catalog.mode||'legacy');
  if(mode==='mapped'){
   const providers=Array.isArray(catalog.providers)?catalog.providers:[];
   const mappings=Array.isArray(catalog.model_mappings)?catalog.model_mappings:[];
   const ready=new Set<ProtocolName>();
   for(const provider of providers){
    const protocol=String(provider.protocol||'openai') as ProtocolName;
    if((protocol==='openai'||protocol==='anthropic')&&provider.enabled===true&&provider.ready===true&&mappings.some((mapping:Obj)=>mapping.enabled===true&&mapping.source_provider===provider.id)) ready.add(protocol);
   }
   return (['openai','anthropic'] as ProtocolName[]).filter(protocol=>ready.has(protocol));
  }
 }
 const host=object(config.host),secrets=object(config.secrets),ready:ProtocolName[]=[];
 const unified=host.openai_unified!==false;
 const chatReady=!validateNamespaceURL(host.upstream_url)&&Boolean(unified?secrets.openai_key_set:secrets.upstream_key_set);
 const legacyResponsesReady=!unified&&host.responses_enabled===true&&!validateNamespaceURL(host.responses_url)&&Boolean(host.responses_key_source==='dedicated'?secrets.responses_key_set:secrets.upstream_key_set);
 if(chatReady||legacyResponsesReady)ready.push('openai');
 if(host.anthropic_enabled===true&&!validateNamespaceURL(host.anthropic_url)&&Boolean(host.anthropic_key_source==='dedicated'?secrets.anthropic_key_set:secrets.openai_key_set??secrets.upstream_key_set))ready.push('anthropic');
 return ready;
}
export function canCheckProtocol({active,url,keySet,connected,paused,dirty}:{active:boolean;url:unknown;keySet:boolean;connected:boolean;paused:boolean;dirty:boolean}){return active&&!validateNamespaceURL(url)&&keySet&&connected&&!paused&&!dirty;}
export const discoveryStatuses=['idle','probing','legacy','not_configured','advertised','verified','ambiguous','auth','network','unsupported','rate_limited','upstream_error','unknown','busy','paused'] as const;
export type DiscoveryStatus=typeof discoveryStatuses[number];
export type DiscoverySnapshot=Obj&{status?:DiscoveryStatus;config_revision?:number};
export function discoverySnapshotIsCurrent(state:DiscoverySnapshot|undefined,expectedRevision:number,now=Date.now()):boolean {
 if(!state||number(state.config_revision)!==expectedRevision)return false;
 if(state.status==='probing')return true;
 if(state.expires_at===undefined||state.expires_at===null||state.expires_at==='')return true;
 const raw=state.expires_at,expires=typeof raw==='number'?(raw<10_000_000_000?raw*1000:raw):Date.parse(String(raw));
 return Number.isFinite(expires)&&expires>now;
}
export async function refreshDiscovery(options:{post:(signal:AbortSignal)=>Promise<unknown>;get:(signal:AbortSignal)=>Promise<unknown>;expectedRevision:number;signal:AbortSignal;wait?:(milliseconds:number,signal:AbortSignal)=>Promise<void>;maxPolls?:number}):Promise<{state?:DiscoverySnapshot;stale:boolean}> {
 const wait=options.wait??((milliseconds,signal)=>new Promise<void>((resolve,reject)=>{const timer=setTimeout(done,milliseconds);function done(){signal.removeEventListener('abort',abort);resolve();}function abort(){clearTimeout(timer);signal.removeEventListener('abort',abort);const error=new Error('连接已取消。');error.name='AbortError';reject(error);}if(signal.aborted)abort();else signal.addEventListener('abort',abort,{once:true});}));
 const accept=(value:unknown)=>{const state=object(value) as DiscoverySnapshot;return number(state.config_revision)!==options.expectedRevision?undefined:state;};
 const bounded=<T>(action:(signal:AbortSignal)=>Promise<T>,parent:AbortSignal,milliseconds:number)=>new Promise<T>((resolve,reject)=>{const controller=new AbortController();let settled=false;const finish=(callback:()=>void)=>{if(settled)return;settled=true;clearTimeout(timer);parent.removeEventListener('abort',abort);callback();};const abort=()=>{controller.abort();const error=new Error('连接已取消。');error.name='AbortError';finish(()=>reject(error));};const timeout=()=>{controller.abort();const error=new Error('能力状态读取超时。');error.name='TimeoutError';finish(()=>reject(error));};const timer=setTimeout(timeout,milliseconds);if(parent.aborted){abort();return;}parent.addEventListener('abort',abort,{once:true});void action(controller.signal).then(value=>finish(()=>resolve(value)),error=>finish(()=>reject(error)));});
 return bounded(async overallSignal=>{
  let state=accept(await options.post(overallSignal));
  if(!state)return {stale:true};
  for(let polls=0;state.status==='probing'&&polls<(options.maxPolls??20);polls++){
   await wait(1000,overallSignal);
   state=accept(await bounded(options.get,overallSignal,5000));
   if(!state)return {stale:true};
  }
  return {state,stale:false};
 },options.signal,30000);
}
const summedProtocolFields=['requests','completed','succeeded','failed','outcome_unknown','terminal_unobserved','generations','usage_reported','usage_missing','fresh_input_tokens','input_tokens','cache_read_tokens','cache_write_tokens','output_tokens','reasoning_tokens','total_tokens','stream_errors','stream_incomplete','cancelled','rejected'];
export function aggregateProtocolStats(...values:Obj[]):Obj {
 const result:Obj={};
 for(const key of summedProtocolFields){const present=values.map(value=>number(value[key])).filter((value):value is number=>value!==null);if(present.length)result[key]=present.reduce((sum,value)=>sum+value,0);}
 return result;
}
export function knownOutcomeSuccessRate(stats:Obj):number|null{const succeeded=number(stats.succeeded),failed=number(stats.failed);if(succeeded===null||failed===null||succeeded+failed===0)return null;return succeeded/(succeeded+failed)*100;}
export async function persistProtocolChanges(actions:{credential?:()=>Promise<void>;config?:()=>Promise<void>;credentialCommitted:()=>void;refresh:()=>Promise<unknown>}){
 let credentialSaved=false,settingsSaved=false;
 if(actions.credential){await actions.credential();credentialSaved=true;settingsSaved=true;actions.credentialCommitted();}
 try {if(actions.config){await actions.config();settingsSaved=true;}}
 catch(error){try{await actions.refresh();}catch{/* retain the original config failure */}if(credentialSaved){const detail=error instanceof Error?error.message:String(error);throw new Error(`密钥已保存，但其他设置未保存：${detail}`);}throw error;}
 try{await actions.refresh();}catch(error){if(settingsSaved){const detail=error instanceof Error?error.message:String(error);throw new Error(`设置已保存，但状态刷新失败：${detail}`);}throw error;}
}
export function providerIdentity(existing:Obj[],seed?:string){
 const used=new Set(existing.map(provider=>String(provider.id||'')));
 const base=(seed||`${Date.now().toString(36)}-${Math.random().toString(36).slice(2,8)}`).toLowerCase().replace(/[^a-z0-9_-]+/g,'-').replace(/^-+|-+$/g,'')||'new';
 let id=`provider-${base}`,suffix=2;while(used.has(id))id=`provider-${base}-${suffix++}`;
 return {id,credential_ref:`provider-${id}-key`};
}
export function providerWriteValue(provider:Obj):Obj {
 const value:Obj={};
 for(const key of ['id','display_name','protocol','base_url','credential_ref','enabled','priority','timeout_seconds','headers'])if(provider[key]!==undefined)value[key]=provider[key];
 return value;
}
export function buildPatch(fields:Field[], draft:Obj, baseline:Obj) {const patch:Obj={}, errors:Obj={};for(const f of fields){if(!(f.key in draft)||Object.is(draft[f.key],baseline[f.key])) continue;const error=validateField(f,draft[f.key]);if(error)errors[f.key]=error;else patch[f.key]=draft[f.key];}return {patch,errors};}
export function passwordEdit(mode:string,value:unknown):{value?:string;error?:string} {if(mode==='keep')return {};if(mode==='open')return {value:''};if(typeof value!=='string'||!value)return {error:'更换密码时请填写新密码；开放网络请选择对应选项。'};const error=validateField(deviceFields.find(f=>f.key==='wifi.password')!,value);return error?{error}:{value};}
export type Change={key:string;label:string;before:string;after:string};
export function changeSummary(fields:Field[],draft:Obj,baseline:Obj,passwordMode='keep'):Change[]{
 const describe=(f:Field,v:unknown)=>{if(v===undefined)return '未读取';if(v===null||v==='')return '未填写';if(f.type==='boolean')return v===true?'开启':'关闭';const option=f.options?.find(([value])=>value===String(v));if(option)return option[1];if(f.type==='number'&&number(v)!==null)return `${fmt(Number(v)/(f.scale||1),3)}${f.unit?' '+f.unit:''}`;return String(v);};
 return fields.flatMap(f=>{
  if(f.type==='password')return passwordMode==='keep'?[]:[{key:f.key,label:f.label,before:baseline[f.key]?'已设置密码':'未设置密码',after:passwordMode==='open'?'开放网络（无需密码）':'替换为新密码'}];
  if(!(f.key in draft)||Object.is(draft[f.key],baseline[f.key]))return [];
  return [{key:f.key,label:f.label,before:describe(f,baseline[f.key]),after:describe(f,draft[f.key])}];
 });
}
export function explainError(e:unknown) {
 const status=(e&&typeof e==='object'&&'status' in e&&typeof (e as {status?:unknown}).status==='number')?(e as {status:number}).status:0;
 const text=e instanceof Error?e.message:String(e);
 let msg=text, code='';
 try {
  const parsed=JSON.parse(text);
  msg=parsed.error?.message||parsed.message||text;
  code=String(parsed.error?.code||'');
 }catch{/* ordinary message */}
 const lower=`${code} ${msg}`.toLowerCase();
 if(lower.includes('another management operation'))return '另一项管理操作正在执行中，请稍候几秒再试。';
 if(lower.includes('finish active'))return '请等待当前 AI 对话或请求结束后，再修改设备设置；可先暂停接收新请求。';
 if(lower.includes('firmware maintenance')||lower.includes('ota in progress'))return '开发板正在进行固件升级或刷写维护，请等待完成后再操作。';
 if(lower.includes('maintenance')||lower.includes('pending configuration')||lower.includes('finish pending configuration'))return '开发板正在应用或等待确认设置，请先完成顶部横幅的确认或还原操作。';
 if(lower.includes('wi-fi configuration'))return '新的 Wi-Fi 尚未拿到网络地址，请核对 Wi-Fi 名称与密码是否正确，或先恢复原设置。';
 if(lower.includes('wi-fi profile not found'))return '未找到该已保存的 Wi-Fi 网络，请刷新列表后重试。';
 if(lower.includes('saved wi-fi profile list is full'))return '开发板最多保存 8 个 Wi-Fi 网络，请先删除不常用的网络后再添加。';
 if(lower.includes('rom bootloader')||lower.includes('bootloader sync failed'))return '未能进入 ESP32-S3 下载模式：请检查数据线连接，或按住板载 BOOT 键后重新插拔开发板再试。';
 if(lower.includes('revision conflict'))return `配置同时被另一窗口或操作更新，请刷新页面后再保存一次（${msg}）。`;
 if(lower.includes('claim_requires_boot_button'))return '此开发板已绑定过其他电脑：请按一下板载 BOOT 按钮（30 秒内生效），再点击「重新配对」授权本机。';
 if(lower.includes('pre-provisioned')||lower.includes('device pairing is locked'))return '此开发板已启用企业锁板模式，请在「设备与网络 → 连接 → 企业预置配对凭据」输入管理员配对凭据。';
 if(lower.includes('uart hello timed out'))return '串口已打开，但未收到开发板固件握手响应（可能选错了非开发板串口，或全新开发板尚未刷入固件）。';
 if(lower.includes('uart session closed'))return '串口握手中断或被对端关闭（若为全新 ESP32-S3 开发板，请前往「空板一键刷机」写入内置固件）。';
 if(lower.includes('the system cannot find the file specified')||lower.includes('cannot find the file'))return '未找到该串口设备，请确认数据线已插稳并在下方重新选择 COM 端口。';
 if(lower.includes('access is denied')||lower.includes('port is busy'))return '串口正被其他程序（如串口助手、监视器）占用，请关闭占用程序后重试。';
 if(lower.includes('device disconnected')||lower.includes('not paired'))return '与开发板的串口连接已断开或尚未配对，请检查 USB 数据线并重新连接。';
 if(lower.includes('all eight tcp channels')||lower.includes('all four tcp channels')||lower.includes('capacity_exceeded'))return '串口并发通道已满，请稍候重试，或在「系统设置」中调大排队等待时间。';
 if(lower.includes('proxy_paused'))return '本地代理已暂停转发，请点击顶部提示或系统托盘恢复。';
 if(lower.includes('upstream_key_missing')||lower.includes('credential'))return '尚未保存该供应商的 API Key 或密钥无效，请前往「模型服务」重新填写。';
 if(lower.includes('model_not_found')||lower.includes('provider is not configured'))return '当前选择的模型尚未发布或所属供应商未启用，请前往「模型服务」检查。';
 if(lower.includes('invalid_admin_token'))return '管理员令牌无效，请检查是否填写完整且不含多余空格。';
 if(lower.includes('invalid_bootstrap_ticket'))return '桌面托盘启动票据已过期，请重新从托盘点击「打开控制台」或输入管理员令牌。';
 if(lower.includes('bootstrap_required'))return '请从系统托盘点击「打开控制台」一键登录，或输入本机管理员访问令牌。';
 if(lower.includes('administration authentication required'))return '本机管理会话已过期，请从系统托盘重新打开控制台或输入管理员令牌。';
 if(lower.includes('request_too_large')||lower.includes('exceeds 2097152'))return '本次发送的内容体积过大，请精简上下文或开启新对话后再试。';
 if(lower.includes('device rpc')||/^device\s+-?\d+:/i.test(msg))return '开发板执行操作时返回异常：'+msg.replace(/^(?:device RPC|device\s+-?\d+):\s*/i,'');
 if(lower.includes('gateway_queue_full')||status===429||/\bhttp\s+429\b/i.test(lower))return '上游大模型服务当前请求拥挤（429 限流），请稍候几秒再试。';
 if(lower.includes('upstream_timeout')||lower.includes('deadline exceeded')||status===504||/\bhttp\s+504\b/i.test(lower))return '上游大模型响应超时（504），建议换用更快的模型或检查小板网络质量。';
 if(lower.includes('upstream_transport_error')||lower.includes('connection failed')||status===502||/\bhttp\s+502\b/i.test(lower))return '开发板访问上游服务器失败（502），请确认小板 Wi-Fi/热点能正常访问目标接口。';
 return msg;
}
export function formatAdaptiveTokens(value:unknown):string {
 const n=number(value);
 if(n===null)return '未提供';
 if(n<=0)return '0';
 if(n<1000)return String(Math.round(n));
 if(n<1_000_000){
  const k=n/1000;
  return `${(k>=100?k.toFixed(0):k.toFixed(1)).replace(/\.0$/,'')}K`;
 }
 if(n<1_000_000_000)return `${(n/1_000_000).toFixed(2).replace(/\.?0+$/,'')}M`;
 return `${(n/1_000_000_000).toFixed(2).replace(/\.?0+$/,'')}B`;
}
export function portKindLabel(p:Obj){
 if(p.kind==='esp32_native_usb')return '原生 USB';
 if(p.kind==='usb_uart_bridge')return '串口桥接';
 if(p.recommended)return '推荐设备';
 return '标准串口';
}
function portKindRank(p:Obj):number {
 if(p.kind==='esp32_native_usb'||String(p.vid||'').toUpperCase()==='303A')return 0;
 if(p.kind==='usb_uart_bridge')return 1;
 return 2;
}
function comPortNumber(name:unknown):number {
 const m=/COM(\d+)/i.exec(String(name||''));
 return m?Number(m[1]):Number.MAX_SAFE_INTEGER;
}
export function sortPortsRecommended(list:Obj[]):Obj[]{
 const hasNative=list.some(p=>p?.kind==='esp32_native_usb'||String(p?.vid||'').toUpperCase()==='303A');
 const normalized:Obj[]=list.map(p=>(hasNative&&p?.kind==='usb_uart_bridge'?{...p,recommended:false}:{...p}));
 return normalized.sort((a,b)=>{
  const recA=a.recommended?1:0, recB=b.recommended?1:0;
  if(recA!==recB)return recB-recA;
  const rkA=portKindRank(a), rkB=portKindRank(b);
  if(rkA!==rkB)return rkA-rkB;
  const numA=comPortNumber(a.name), numB=comPortNumber(b.name);
  if(numA!==numB)return numA-numB;
  return String(a.name||'').localeCompare(String(b.name||''));
 });
}
