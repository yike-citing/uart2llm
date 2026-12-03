import React, { useCallback, useEffect, useState } from 'react';
import { request, withDeadline } from './api';
import { Card, Icon } from './components';
import {
  InspectorEntry,
  InspectorEntrySummary,
  InspectorStatus,
  LocalSessionDetail,
  LocalSessionSummary,
  SessionDetail,
  SessionSummary,
  SessionsPage,
  formatMicrosCost,
  formatSingleCost,
  operationError,
  outcomeLabels,
} from './aggregation';
import { bytes, fmt } from './model';

type SubTab = 'gateway' | 'local' | 'inspector';

export function SessionsWorkbench() {
  const [tab, setTab] = useState<SubTab>('gateway');

  // Gateway sessions state
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState('');
  const [sessionDetail, setSessionDetail] = useState<SessionDetail | null>(null);

  // Local CLI sessions state
  const [localFilter, setLocalFilter] = useState('');
  const [localList, setLocalList] = useState<LocalSessionSummary[]>([]);
  const [localDetail, setLocalDetail] = useState<LocalSessionDetail | null>(null);

  // Live inspector state
  const [inspStatus, setInspStatus] = useState<InspectorStatus>({ enabled: false, count: 0, capacity: 100 });
  const [inspItems, setInspItems] = useState<InspectorEntrySummary[]>([]);
  const [inspDetail, setInspDetail] = useState<InspectorEntry | null>(null);

  const [err, setErr] = useState('');
  const [loading, setLoading] = useState(false);

  const loadGatewaySessions = useCallback(async () => {
    setLoading(true);
    setErr('');
    try {
      const end = new Date();
      const start = new Date(end.getTime() - 7 * 24 * 3600 * 1000);
      const res = (await withDeadline((s) =>
        request(`/usage/sessions?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}&limit=50`, 'GET', undefined, s),
      )) as SessionsPage;
      const list = Array.isArray(res?.items) ? res.items : [];
      setSessions(list);
      if (list.length > 0 && !list.some((x) => x.session_id === selectedSessionId)) {
        setSelectedSessionId(list[0].session_id);
      }
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [selectedSessionId]);

  const loadSessionDetail = useCallback(async (id: string) => {
    if (!id) {
      setSessionDetail(null);
      return;
    }
    try {
      const res = (await withDeadline((s) => request(`/usage/sessions/${encodeURIComponent(id)}`, 'GET', undefined, s))) as SessionDetail;
      setSessionDetail(res);
    } catch {
      setSessionDetail(null);
    }
  }, []);

  const loadLocalSessions = useCallback(async () => {
    setLoading(true);
    setErr('');
    try {
      const q = localFilter ? `?client=${localFilter}&limit=80` : '?limit=80';
      const res = (await withDeadline((s) => request(`/local-sessions${q}`, 'GET', undefined, s))) as { items?: LocalSessionSummary[] };
      setLocalList(Array.isArray(res?.items) ? res.items : []);
    } catch (caught) {
      setErr(operationError(caught));
    } finally {
      setLoading(false);
    }
  }, [localFilter]);

  const openLocalSession = async (client: string, id: string) => {
    try {
      const res = (await withDeadline((s) =>
        request(`/local-sessions/${client}/${encodeURIComponent(id)}`, 'GET', undefined, s),
      )) as LocalSessionDetail;
      setLocalDetail(res);
    } catch (caught) {
      setErr(operationError(caught));
    }
  };

  const loadInspector = useCallback(async () => {
    try {
      const res = (await withDeadline((s) => request('/inspector', 'GET', undefined, s))) as {
        status: InspectorStatus;
        items: InspectorEntrySummary[];
      };
      if (res?.status) setInspStatus(res.status);
      setInspItems(Array.isArray(res?.items) ? res.items : []);
    } catch (caught) {
      setErr(operationError(caught));
    }
  }, []);

  const toggleInspector = async (enabled: boolean) => {
    setErr('');
    try {
      const res = (await withDeadline((s) =>
        request('/inspector/toggle', 'POST', { enabled, ttl_minutes: 15 }, s),
      )) as { status: InspectorStatus };
      setInspStatus(res.status);
      await loadInspector();
    } catch (caught) {
      setErr(operationError(caught));
    }
  };

  const clearInspector = async () => {
    try {
      const res = (await withDeadline((s) => request('/inspector/clear', 'POST', {}, s))) as { status: InspectorStatus };
      setInspStatus(res.status);
      setInspItems([]);
      setInspDetail(null);
    } catch (caught) {
      setErr(operationError(caught));
    }
  };

  const openInspectorEntry = async (id: string) => {
    try {
      const res = (await withDeadline((s) => request(`/inspector/${encodeURIComponent(id)}`, 'GET', undefined, s))) as InspectorEntry;
      setInspDetail(res);
    } catch (caught) {
      setErr(operationError(caught));
    }
  };

  useEffect(() => {
    if (tab === 'gateway') void loadGatewaySessions();
    if (tab === 'local') void loadLocalSessions();
    if (tab === 'inspector') void loadInspector();
  }, [tab, loadGatewaySessions, loadLocalSessions, loadInspector]);

  useEffect(() => {
    if (tab === 'gateway' && selectedSessionId) void loadSessionDetail(selectedSessionId);
  }, [tab, selectedSessionId, loadSessionDetail]);

  return (
    <div className="workbench-stack">
      <div className="tabs" role="tablist" aria-label="会话与调试视图">
        <button role="tab" aria-selected={tab === 'gateway'} className={tab === 'gateway' ? 'active' : ''} onClick={() => setTab('gateway')}>
          网关会话流
        </button>
        <button role="tab" aria-selected={tab === 'local'} className={tab === 'local' ? 'active' : ''} onClick={() => setTab('local')}>
          本地 CLI 对话历史
        </button>
        <button role="tab" aria-selected={tab === 'inspector'} className={tab === 'inspector' ? 'active' : ''} onClick={() => setTab('inspector')}>
          实时抓包调试 {inspStatus.enabled ? `(${inspItems.length})` : ''}
        </button>
      </div>

      {err && <div className="notice error" role="alert"><span>{err}</span><button onClick={() => setErr('')}>×</button></div>}

      {tab === 'gateway' && (
        <div className="master-detail">
          <Card
            title="最近网关会话"
            description="按会话 ID 自动聚合同一次编码对话中的多轮请求"
            action={<button disabled={loading} onClick={() => void loadGatewaySessions()}><Icon name="refresh" /></button>}
          >
            <div className="master-list">
              {sessions.map((s) => (
                <button
                  type="button"
                  key={s.session_id}
                  className={'master-item ' + (selectedSessionId === s.session_id ? 'selected' : '')}
                  onClick={() => setSelectedSessionId(s.session_id)}
                >
                  <div className="master-item-top">
                    <strong>{s.primary_model || s.session_id}</strong>
                    <span className="badge badge-muted">{s.client_id || 'legacy'}</span>
                  </div>
                  <small>
                    {s.turns} 轮 · {fmt(s.total_tokens)} tok · {formatMicrosCost(s.cost_by_currency)}
                  </small>
                  <small>{new Date(s.last_at).toLocaleString('zh-CN')}</small>
                </button>
              ))}
              {!sessions.length && <p className="empty-copy">近 7 天暂无网关会话。</p>}
            </div>
          </Card>

          <Card
            title={sessionDetail ? `会话时间线 · ${sessionDetail.summary.primary_model || sessionDetail.summary.session_id}` : '会话轮次详情'}
            description={sessionDetail ? `会话 ID: ${sessionDetail.summary.session_id} · 共 ${sessionDetail.summary.turns} 轮 · ${sessionDetail.summary.tool_calls} 次工具调用` : '在左侧选择一个会话'}
          >
            {sessionDetail ? (
              <div className="turn-waterfall">
                {sessionDetail.records.map((r, idx) => (
                  <div className="turn-card" key={r.id}>
                    <div className="turn-head">
                      <strong>#{idx + 1} · {r.public_model || r.endpoint}</strong>
                      <div>
                        {r.bridged && <span className="badge badge-bridged">桥接</span>}
                        <span className={`badge ${r.outcome === 'succeeded' ? 'badge-good' : 'badge-warn'}`}>
                          {outcomeLabels[r.outcome] || r.outcome} {r.http_status || ''}
                        </span>
                      </div>
                    </div>
                    <small>
                      {new Date(r.finished_at).toLocaleTimeString('zh-CN')} ·
                      TTFT {r.ttft_ms != null ? `${r.ttft_ms.toFixed(0)}ms` : '—'} ·
                      耗时 {r.duration_ms.toFixed(0)}ms ·
                      {r.tps != null ? `${r.tps.toFixed(1)} tok/s · ` : ''}
                      {r.tokens ? `入 ${fmt(r.tokens.input)} / 缓存 ${fmt(r.tokens.cache_read)} / 出 ${fmt(r.tokens.output)}` : '无 usage'} ·
                      {formatSingleCost(r.cost_micros, r.currency)}
                    </small>
                  </div>
                ))}
              </div>
            ) : (
              <p className="empty-copy">请选择会话查看每轮请求细节。</p>
            )}
          </Card>
        </div>
      )}

      {tab === 'local' && (
        <div className="master-detail">
          <Card
            title="本机 Claude / Codex 历史"
            description="只读扫描 ~/.claude/projects 与 ~/.codex/sessions（自动脱敏密钥）"
            action={
              <select aria-label="CLI 筛选" value={localFilter} onChange={(e) => setLocalFilter(e.target.value)}>
                <option value="">全部</option>
                <option value="claude">Claude Code</option>
                <option value="codex">Codex</option>
              </select>
            }
          >
            <div className="master-list">
              {localList.map((item) => (
                <button
                  type="button"
                  key={`${item.client}-${item.id}`}
                  className={'master-item ' + (localDetail?.summary.id === item.id ? 'selected' : '')}
                  onClick={() => void openLocalSession(item.client, item.id)}
                >
                  <div className="master-item-top">
                    <strong>{item.title}</strong>
                    <span className="badge badge-muted">{item.client}</span>
                  </div>
                  <small>{item.model || '未标记模型'} · {item.message_count} 条消息 · {bytes(item.size_bytes)}</small>
                  <small>{new Date(item.updated_at).toLocaleString('zh-CN')}</small>
                </button>
              ))}
              {!localList.length && <p className="empty-copy">未发现本机 Claude / Codex JSONL 会话文件。</p>}
            </div>
          </Card>

          <Card
            title={localDetail ? localDetail.summary.title : '对话内容预览'}
            description={localDetail ? `${localDetail.summary.client} · ${localDetail.summary.cwd || ''} · ${localDetail.summary.model || ''}` : '从左侧选择一个本地会话文件'}
          >
            {localDetail ? (
              <div className="chat-transcript">
                {localDetail.messages.map((m, i) => (
                  <div key={i} className={`chat-bubble role-${m.role}`}>
                    <div className="chat-meta">
                      <strong>{m.role}</strong>
                      {m.model && <small>{m.model}</small>}
                    </div>
                    <pre>{m.content}</pre>
                  </div>
                ))}
              </div>
            ) : (
              <p className="empty-copy">点击左侧列表查看对话正文（已自动脱敏 API 密钥）。</p>
            )}
          </Card>
        </div>
      )}

      {tab === 'inspector' && (
        <div className="workbench-stack">
          <div className={'connection-banner ' + (inspStatus.enabled ? 'ready' : 'attention')}>
            <div className="banner-icon"><Icon name="eye" /></div>
            <div>
              <strong>{inspStatus.enabled ? '实时抓包已开启（仅存内存，自动脱敏凭据）' : '实时抓包默认关闭'}</strong>
              <p>
                {inspStatus.enabled
                  ? `已缓存 ${inspStatus.count}/${inspStatus.capacity} 条请求 · 自动停止时间：${inspStatus.expires_at ? new Date(inspStatus.expires_at).toLocaleTimeString('zh-CN') : '—'}`
                  : '开启后可在内存中暂存最近 100 条经过网关的请求/响应（单条预览上限 32 KiB），15 分钟后自动关闭且不落盘。'}
              </p>
            </div>
            <div className="actions">
              {inspStatus.enabled ? (
                <button onClick={() => void toggleInspector(false)}>关闭抓包</button>
              ) : (
                <button className="primary" onClick={() => void toggleInspector(true)}>开启抓包 (15分钟)</button>
              )}
              <button onClick={() => void loadInspector()}><Icon name="refresh" /> 刷新</button>
              <button onClick={() => void clearInspector()}><Icon name="trash" /> 清空</button>
            </div>
          </div>

          <div className="master-detail">
            <Card title="最近请求捕获列表">
              <div className="master-list">
                {inspItems.map((item) => (
                  <button
                    type="button"
                    key={item.id}
                    className={'master-item ' + (inspDetail?.id === item.id ? 'selected' : '')}
                    onClick={() => void openInspectorEntry(item.id)}
                  >
                    <div className="master-item-top">
                      <strong>{item.method} {item.path}</strong>
                      <span className={`badge ${item.status >= 200 && item.status < 300 ? 'badge-good' : 'badge-warn'}`}>{item.status}</span>
                    </div>
                    <small>
                      {item.client_id || 'legacy'} · {item.public_model || '—'} {item.bridged ? '· 桥接' : ''} · {item.duration_ms.toFixed(0)}ms
                    </small>
                  </button>
                ))}
                {!inspItems.length && <p className="empty-copy">暂无捕获样本。</p>}
              </div>
            </Card>

            <Card title={inspDetail ? `${inspDetail.method} ${inspDetail.path}` : '请求 / 响应载荷预览'}>
              {inspDetail ? (
                <div className="inspector-panes">
                  <div>
                    <h4>请求头（已脱敏）</h4>
                    <pre className="raw">{JSON.stringify(inspDetail.req_headers || {}, null, 2)}</pre>
                    <h4>请求体 {inspDetail.req_truncated ? '(已截断至 32 KiB)' : ''}</h4>
                    <pre className="raw">{inspDetail.req_body || '（空）'}</pre>
                  </div>
                  <div>
                    <h4>响应头</h4>
                    <pre className="raw">{JSON.stringify(inspDetail.resp_headers || {}, null, 2)}</pre>
                    <h4>响应体 {inspDetail.resp_truncated ? '(已截断至 32 KiB)' : ''}</h4>
                    <pre className="raw">{inspDetail.resp_body || '（空）'}</pre>
                  </div>
                </div>
              ) : (
                <p className="empty-copy">在左侧选择一条捕获记录查看脱敏后的请求和响应内容。</p>
              )}
            </Card>
          </div>
        </div>
      )}
    </div>
  );
}
