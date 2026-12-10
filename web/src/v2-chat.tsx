import React, { useEffect, useMemo, useRef, useState } from 'react';
import { request, streamRequest } from './api';
import { CatalogModel, operationError } from './aggregation';
import { MarkdownView } from './markdown';
import { Badge, UIContext, V2Icon } from './v2-primitives';

type ChatMessage = {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  thinking?: string;
  error?: string;
  model?: string;
};

type SavedThread = {
  id: string;
  title: string;
  model?: string;
  system?: string;
  updated_at?: string;
  messages: ChatMessage[];
};

const PROMPT_PRESETS = [
  { id: 'general', label: '日常办公助手', system: '你是一个运行在 uart2llm 安全串口代理上的高效办公助手，请用简洁清晰的中文回答用户问题。' },
  { id: 'polish', label: '公文邮件润色', system: '请帮我润色或起草专业、得体、条理清晰的中文邮件、通知或汇报文档，保留关键事实。' },
  { id: 'summarize', label: '会议纪要提炼', system: '请从输入内容中提炼核心结论、待办事项（含建议负责人或截止时间）以及风险点。' },
  { id: 'translate', label: '中英精准互译', system: '请准确理解原文语境，进行自然地道的中英文互译；专业术语保持准确统一。' },
  { id: 'code', label: '技术与表格排错', system: '你是一位耐心的工程师，善于排查代码、Excel 公式、SQL 及系统配置问题，给出可直接执行的步骤。' },
];

const MAX_CONTEXT_CHARS = 60000;

function makeThreadID(): string {
  return 'th-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 6);
}

export function trimContextMessages(
  messages: Array<{ role: 'user' | 'assistant'; content: string }>,
  systemText: string,
  maxChars = MAX_CONTEXT_CHARS,
): { payload: Array<{ role: 'user' | 'assistant'; content: string }>; trimmed: boolean } {
  if (messages.length === 0) return { payload: [], trimmed: false };
  const budget = Math.max(1024, maxChars - systemText.length);
  const kept: Array<{ role: 'user' | 'assistant'; content: string }> = [];
  let used = 0;

  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    const len = m.content.length + 16;
    if (kept.length > 0 && used + len > budget) {
      return { payload: kept, trimmed: true };
    }
    kept.unshift(m);
    used += len;
  }
  return { payload: kept, trimmed: false };
}

export function V2Chat({
  ui: u,
  notify,
  onNavigate,
}: {
  ui: UIContext;
  notify: (kind: 'ok' | 'bad', text: string) => void;
  onNavigate: (page: string) => void;
}) {
  const [models, setModels] = useState<CatalogModel[]>([]);
  const [loadingModels, setLoadingModels] = useState(false);
  const [model, setModel] = useState('');
  const [presetId, setPresetId] = useState('general');

  const [threads, setThreads] = useState<SavedThread[]>([]);
  const [activeThreadId, setActiveThreadId] = useState<string>(() => makeThreadID());
  const [threadTitle, setThreadTitle] = useState('新对话');
  const [editingTitle, setEditingTitle] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [contextTrimmed, setContextTrimmed] = useState(false);

  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [input, setInput] = useState('');
  const [streaming, setStreaming] = useState(false);
  const abortRef = useRef<AbortController | null>(null);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  const loadThreads = async () => {
    try {
      const res = (await request('/chat-sessions')) as { threads?: SavedThread[] } | null;
      const list = Array.isArray(res?.threads) ? res.threads : [];
      setThreads(list);
    } catch {
      // Ignore offline/initial SSR errors.
    }
  };

  useEffect(() => {
    void loadThreads();
  }, []);

  useEffect(() => {
    let alive = true;
    setLoadingModels(true);
    void request('/catalog')
      .then((res) => {
        if (!alive) return;
        const list = Array.isArray((res as { models?: CatalogModel[] })?.models)
          ? (res as { models: CatalogModel[] }).models
          : [];
        setModels(list);
        if (list.length > 0) {
          setModel((prev) => (prev && list.some((m) => m.public_model === prev) ? prev : list[0].public_model));
        }
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setLoadingModels(false);
      });
    return () => {
      alive = false;
    };
  }, [u.config.revision]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages.length, streaming]);

  const activePreset = PROMPT_PRESETS.find((p) => p.id === presetId) || PROMPT_PRESETS[0];

  const filteredThreads = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return threads;
    return threads.filter(
      (t) =>
        t.title.toLowerCase().includes(q) ||
        t.messages.some((m) => m.content.toLowerCase().includes(q)),
    );
  }, [threads, searchQuery]);

  const persistThread = async (id: string, title: string, msgs: ChatMessage[], usedModel: string) => {
    if (msgs.length === 0) return;
    let resolvedTitle = title.trim() || '新对话';
    if (resolvedTitle === '新对话') {
      const firstUser = msgs.find((m) => m.role === 'user' && m.content.trim());
      if (firstUser) {
        resolvedTitle = firstUser.content.trim().replace(/\s+/g, ' ').slice(0, 24);
        setThreadTitle(resolvedTitle);
      }
    }
    try {
      const res = (await request(`/chat-sessions/${id}`, 'PUT', {
        title: resolvedTitle,
        model: usedModel,
        system: activePreset.system,
        messages: msgs,
      })) as { thread?: SavedThread };
      if (res?.thread) {
        setThreads((prev) => {
          const rest = prev.filter((x) => x.id !== id);
          return [res.thread!, ...rest];
        });
      }
    } catch {
      // Non-fatal persistence failure; keep messages in UI memory.
    }
  };

  const startNewThread = () => {
    if (streaming) return;
    setActiveThreadId(makeThreadID());
    setThreadTitle('新对话');
    setEditingTitle(false);
    setMessages([]);
    setContextTrimmed(false);
  };

  const selectThread = (th: SavedThread) => {
    if (streaming) return;
    setActiveThreadId(th.id);
    setThreadTitle(th.title || '新对话');
    setEditingTitle(false);
    setMessages(
      (th.messages || []).map((m, idx) => ({
        id: m.id || `msg-${idx}`,
        role: m.role === 'assistant' ? 'assistant' : 'user',
        content: m.content || '',
        model: m.model,
      })),
    );
    if (th.model && models.some((m) => m.public_model === th.model)) {
      setModel(th.model);
    }
    setContextTrimmed(false);
  };

  const deleteThread = async (id: string, e: React.MouseEvent) => {
    e.stopPropagation();
    if (streaming) return;
    try {
      await request(`/chat-sessions/${id}`, 'DELETE');
      setThreads((prev) => prev.filter((x) => x.id !== id));
      if (id === activeThreadId) {
        startNewThread();
      }
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const exportMarkdown = () => {
    if (messages.length === 0) return;
    const lines = [`# ${threadTitle || 'AI 对话记录'}`, ''];
    for (const m of messages) {
      lines.push(m.role === 'user' ? '## 我' : `## 助手${m.model ? ` (${m.model})` : ''}`);
      lines.push('');
      lines.push(m.content || (m.error ? `> 错误：${m.error}` : ''));
      lines.push('');
    }
    const blob = new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${(threadTitle || 'chat').replace(/[\\/:*?"<>|]/g, '_')}.md`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const sendMessage = async () => {
    const text = input.trim();
    if (!text || streaming) return;
    if (!model) {
      notify('bad', '暂无可用模型，请先在「模型与接口」中添加供应商并探测/启用模型。');
      return;
    }
    const devNet = u.state.device?.network;
    if (!u.state.connected || !u.state.paired || !u.isFresh || !devNet?.connected) {
      notify('bad', !u.state.connected ? '开发板未连接，请先在「串口与网络」连接开发板。' : '开发板尚未连接 Wi-Fi 外网，请先联网后再对话。');
      return;
    }

    const userMsg: ChatMessage = { id: `u-${Date.now()}`, role: 'user', content: text };
    const assistantId = `a-${Date.now() + 1}`;
    const nextHistory = [...messages, userMsg];
    let latestMessages: ChatMessage[] = [...nextHistory, { id: assistantId, role: 'assistant', content: '', model }];
    setMessages(latestMessages);
    setInput('');
    setStreaming(true);

    const controller = new AbortController();
    abortRef.current = controller;

    const rawMessages = nextHistory.map((m) => ({ role: m.role, content: m.content }));
    const { payload: trimmedMessages, trimmed } = trimContextMessages(rawMessages, activePreset.system);
    setContextTrimmed(trimmed);

    const updateAssistant = (updater: (cur: ChatMessage) => ChatMessage) => {
      latestMessages = latestMessages.map((m) => (m.id === assistantId ? updater(m) : m));
      setMessages(latestMessages);
    };

    try {
      const response = await streamRequest(
        '/playground/chat',
        {
          model,
          system: activePreset.system,
          messages: trimmedMessages,
        },
        controller.signal,
      );

      const reader = response.body?.getReader();
      if (!reader) throw new Error('浏览器不支持流式读取响应');
      const decoder = new TextDecoder();
      let buffer = '';
      let currentEvent = '';

      const applyEvent = (evName: string, rawData: string) => {
        if (!rawData || rawData === '[DONE]') return;
        let payload: Record<string, any> | null = null;
        try {
          payload = JSON.parse(rawData);
        } catch {
          return;
        }
        const type = evName || String(payload?.type || '');
        if (type === 'content_block_delta') {
          const delta = payload?.delta || {};
          if (delta.type === 'text_delta' && typeof delta.text === 'string') {
            updateAssistant((m) => ({ ...m, content: m.content + delta.text }));
          } else if (delta.type === 'thinking_delta' && typeof delta.thinking === 'string') {
            updateAssistant((m) => ({ ...m, thinking: (m.thinking || '') + delta.thinking }));
          }
        } else if (type === 'error') {
          const errText = String(payload?.error?.message || '上游返回错误');
          updateAssistant((m) => ({ ...m, error: errText }));
        }
      };

      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split(/\r?\n/);
        buffer = lines.pop() ?? '';
        for (const rawLine of lines) {
          const line = rawLine.trimEnd();
          if (line === '') {
            currentEvent = '';
            continue;
          }
          if (line.startsWith('event:')) {
            currentEvent = line.slice(6).trim();
          } else if (line.startsWith('data:')) {
            applyEvent(currentEvent, line.slice(5).trim());
          }
        }
      }
    } catch (caught) {
      if ((caught as Error)?.name !== 'AbortError') {
        const msg = operationError(caught);
        updateAssistant((m) => ({ ...m, error: msg }));
        notify('bad', msg);
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
      await persistThread(activeThreadId, threadTitle, latestMessages, model);
    }
  };

  return (
    <>
      <header className="u2-page-head">
        <div>
          <h1>AI 对话助手</h1>
          <p>免复制密钥、零命令行操作，通过串口安全链路直接与云端大模型对话办公。</p>
        </div>
        <div className="u2-page-actions">
          <Badge tone={u.statusGood ? 'ok' : 'warn'} dot>
            {u.statusGood
              ? '串口隧道就绪'
              : !u.state.connected
                ? '开发板未连接'
                : !u.state.device?.network?.connected
                  ? '待开发板连接 Wi-Fi'
                  : '待启用模型'}
          </Badge>
          <button
            type="button"
            className="u2-btn sm"
            disabled={messages.length === 0}
            onClick={exportMarkdown}
          >
            导出 Markdown
          </button>
          <button
            type="button"
            className="u2-btn sm"
            disabled={streaming || messages.length === 0}
            onClick={startNewThread}
          >
            清空并新建
          </button>
        </div>
      </header>

      <section className="u2-chat-layout">
        <aside className="u2-panel u2-chat-sidebar" aria-label="历史会话列表">
          <div style={{ display: 'flex', gap: 6 }}>
            <button type="button" className="u2-btn primary sm" style={{ flex: 1 }} disabled={streaming} onClick={startNewThread}>
              <V2Icon name="plus" size={14} />
              新建对话
            </button>
          </div>
          <input
            className="u2-input sm"
            placeholder="搜索历史对话…"
            aria-label="搜索历史对话"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
          />
          <div className="u2-chat-thread-list">
            {filteredThreads.length === 0 ? (
              <div className="u2-hint" style={{ padding: '12px 4px', textAlign: 'center' }}>
                {threads.length === 0 ? '发送首条消息后自动保存会话历史。' : '未找到匹配的会话。'}
              </div>
            ) : (
              filteredThreads.map((th) => (
                <div
                  key={th.id}
                  role="button"
                  tabIndex={0}
                  className={`u2-chat-thread-item ${th.id === activeThreadId ? 'active' : ''}`}
                  onClick={() => selectThread(th)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      selectThread(th);
                    }
                  }}
                >
                  <div className="u2-chat-thread-title">{th.title || '新对话'}</div>
                  <div className="u2-chat-thread-meta">
                    <span>{th.messages?.length || 0} 条消息</span>
                    <button
                      type="button"
                      className="u2-btn ghost sm"
                      aria-label={`删除会话 ${th.title}`}
                      disabled={streaming}
                      onClick={(e) => void deleteThread(th.id, e)}
                    >
                      删除
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </aside>

        <div className="u2-panel u2-chat-shell">
          <div className="u2-chat-toolbar">
            <div className="u2-field" style={{ minWidth: 160, flex: '0 1 200px' }}>
              <label>当前会话标题</label>
              {editingTitle ? (
                <input
                  className="u2-input sm"
                  value={threadTitle}
                  autoFocus
                  onChange={(e) => setThreadTitle(e.target.value)}
                  onBlur={() => {
                    setEditingTitle(false);
                    void persistThread(activeThreadId, threadTitle, messages, model);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                      setEditingTitle(false);
                      void persistThread(activeThreadId, threadTitle, messages, model);
                    }
                  }}
                />
              ) : (
                <button
                  type="button"
                  className="u2-btn sm"
                  style={{ justifyContent: 'space-between' }}
                  onClick={() => setEditingTitle(true)}
                  title="点击重命名当前会话"
                >
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{threadTitle}</span>
                  <span className="u2-hint">重命名</span>
                </button>
              )}
            </div>

            <div className="u2-field" style={{ minWidth: 210, flex: '0 1 260px' }}>
              <label>选择对话模型</label>
              <select
                className="u2-select mono sm"
                aria-label="选择对话模型"
                value={model}
                disabled={streaming || models.length === 0}
                onChange={(e) => setModel(e.target.value)}
              >
                {models.length === 0 ? (
                  <option value="">{loadingModels ? '正在加载可用模型…' : '暂无可用模型，请先添加供应商'}</option>
                ) : (
                  models.map((m) => (
                    <option key={m.id} value={m.public_model}>
                      {m.public_model} ({m.provider_name})
                    </option>
                  ))
                )}
              </select>
            </div>

            <div className="u2-field" style={{ minWidth: 170 }}>
              <label>办公场景预设</label>
              <select
                className="u2-select sm"
                aria-label="选择场景预设"
                value={presetId}
                disabled={streaming}
                onChange={(e) => setPresetId(e.target.value)}
              >
                {PROMPT_PRESETS.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.label}
                  </option>
                ))}
              </select>
            </div>

            {contextTrimmed && <Badge tone="warn">已自动裁剪早期上下文以保持传输效率</Badge>}

            {!u.statusGood || models.length === 0 ? (
              <div style={{ marginLeft: 'auto', display: 'flex', gap: 8, alignItems: 'flex-end' }}>
                {!u.statusGood && (
                  <button type="button" className="u2-btn sm" onClick={() => onNavigate('hardware')}>
                    检查串口与 Wi-Fi
                  </button>
                )}
                {models.length === 0 && (
                  <button type="button" className="u2-btn primary sm" onClick={() => onNavigate('providers')}>
                    添加模型供应商 →
                  </button>
                )}
              </div>
            ) : null}
          </div>

          <div className="u2-chat-messages" aria-live="polite">
            {messages.length === 0 ? (
              <div className="u2-chat-empty">
                <V2Icon name="spark" size={28} />
                <h3>输入任何工作问题，直接通过 ESP32-S3 获取云端 AI 回答</h3>
                <p>电脑无需联网、无需复制 API Key；支持流式 Markdown、代码高亮块与多轮本地存档。</p>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'center', marginTop: 6 }}>
                  {[
                    '帮我把这段技术会议记录整理成三点待办',
                    '起草一封礼貌延后项目交付时间的中文邮件',
                    '用通俗易懂的语言解释什么是串口透传代理',
                  ].map((sample) => (
                    <button key={sample} type="button" className="u2-btn sm" onClick={() => setInput(sample)}>
                      {sample}
                    </button>
                  ))}
                </div>
              </div>
            ) : (
              messages.map((m) => (
                <div key={m.id} className={`u2-chat-bubble ${m.role}`}>
                  <div className="u2-chat-role">
                    <strong>{m.role === 'user' ? '我' : m.model || model || 'AI 助手'}</strong>
                  </div>
                  {m.thinking && (
                    <details className="u2-chat-thinking">
                      <summary>思考过程</summary>
                      <pre>{m.thinking}</pre>
                    </details>
                  )}
                  <div className="u2-chat-content">
                    {m.role === 'assistant' ? (
                      m.content ? (
                        <MarkdownView content={m.content} />
                      ) : streaming && !m.error ? (
                        '正在思考…'
                      ) : null
                    ) : (
                      <div style={{ whiteSpace: 'pre-wrap' }}>{m.content}</div>
                    )}
                  </div>
                  {m.error && <div className="u2-alert bad" style={{ marginTop: 6 }}>{m.error}</div>}
                </div>
              ))
            )}
            <div ref={bottomRef} />
          </div>

          <div className="u2-chat-composer">
            <textarea
              className="u2-textarea"
              rows={3}
              aria-label="输入问题"
              placeholder={models.length > 0 ? '输入您的问题或粘贴文本（Enter 发送，Shift+Enter 换行）…' : '请先在「模型与接口」启用至少一个模型'}
              value={input}
              disabled={streaming || models.length === 0}
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                  e.preventDefault();
                  void sendMessage();
                }
              }}
            />
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <span className="u2-hint">上下文预设：{activePreset.label} · 多轮历史自动保存在本机</span>
              <div style={{ display: 'flex', gap: 8 }}>
                {streaming && (
                  <button type="button" className="u2-btn danger sm" onClick={() => abortRef.current?.abort()}>
                    停止生成
                  </button>
                )}
                <button
                  type="button"
                  className="u2-btn primary"
                  disabled={streaming || !input.trim() || models.length === 0}
                  onClick={() => void sendMessage()}
                >
                  {streaming ? '正在生成…' : '发送消息'}
                </button>
              </div>
            </div>
          </div>
        </div>
      </section>
    </>
  );
}
