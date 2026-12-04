import React, { useCallback, useEffect, useRef, useState } from 'react';
import { request, withDeadline } from './api';
import { CatalogModel, operationError } from './aggregation';
import { Obj } from './model';
import { Badge, UIContext, V2Icon, copyText } from './v2-primitives';

type ChatMessage = {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  thinking?: string;
  model?: string;
  error?: string;
};

const PROMPT_PRESETS = [
  { id: 'general', label: '通用办公助手', system: '你是一个严谨、简洁的日常办公与技术助手，请直接用清晰的中文条理回答。' },
  { id: 'writing', label: '公文与周报润色', system: '请帮我把输入内容润色为简洁专业的工作汇报、邮件或纪要，保留关键事实，语言自然得体。' },
  { id: 'translate', label: '中英专业翻译', system: '请担任专业中英双语翻译：输入英文则译为地道流畅的中文，输入中文则译为准确简洁的英文。' },
  { id: 'code', label: '代码分析与生成', system: '你是一位资深软件工程师，请结合上下文准确排查代码问题或给出简洁可运行的实现方案。' },
] as const;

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
  const [model, setModel] = useState('');
  const [presetId, setPresetId] = useState<string>('general');
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [input, setInput] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [loadingModels, setLoadingModels] = useState(true);
  const abortRef = useRef<AbortController | null>(null);
  const feedRef = useRef<HTMLDivElement | null>(null);

  const loadModels = useCallback(async () => {
    setLoadingModels(true);
    try {
      const res = (await withDeadline((s) => request('/catalog?client=claude&switchboard=1', 'GET', undefined, s))) as {
        models?: CatalogModel[];
      };
      const list = Array.isArray(res?.models) ? res.models : [];
      setModels(list);
      setModel((prev) => (prev && list.some((m) => m.public_model === prev) ? prev : list[0]?.public_model || ''));
    } catch {
      setModels([]);
    } finally {
      setLoadingModels(false);
    }
  }, []);

  useEffect(() => {
    void loadModels();
  }, [loadModels, u.config.revision]);

  useEffect(() => {
    if (feedRef.current) {
      feedRef.current.scrollTop = feedRef.current.scrollHeight;
    }
  }, [messages, streaming]);

  const stopGeneration = () => {
    abortRef.current?.abort();
    abortRef.current = null;
    setStreaming(false);
  };

  const sendMessage = async () => {
    const prompt = input.trim();
    if (!prompt || !model || streaming) return;

    const userMsg: ChatMessage = { id: `u-${Date.now()}`, role: 'user', content: prompt };
    const assistantId = `a-${Date.now() + 1}`;
    const assistantMsg: ChatMessage = { id: assistantId, role: 'assistant', content: '', thinking: '', model };
    const nextHistory = [...messages, userMsg];

    setInput('');
    setMessages([...nextHistory, assistantMsg]);
    setStreaming(true);

    const controller = new AbortController();
    abortRef.current = controller;
    const systemPrompt = PROMPT_PRESETS.find((p) => p.id === presetId)?.system || '';

    try {
      const res = await fetch('/admin/v1/playground/chat', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        signal: controller.signal,
        body: JSON.stringify({
          model,
          system: systemPrompt,
          max_tokens: 4096,
          messages: nextHistory.map((m) => ({ role: m.role, content: m.content })),
        }),
      });

      if (!res.ok) {
        const text = await res.text();
        let detail = text;
        try {
          const parsed = JSON.parse(text) as Obj;
          detail = String(parsed?.error?.message || parsed?.message || text);
        } catch {
          /* plain text */
        }
        throw new Error(detail || `请求失败 (${res.status})`);
      }

      if (!res.body) {
        throw new Error('响应流不可用');
      }

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';
      let currentEvent = '';

      const applyEvent = (evtName: string, dataLine: string) => {
        if (!dataLine || dataLine === '[DONE]') return;
        let payload: Obj;
        try {
          payload = JSON.parse(dataLine) as Obj;
        } catch {
          return;
        }
        const type = String(payload.type || evtName || '');
        if (type === 'content_block_delta') {
          const delta = payload.delta as Obj | undefined;
          if (!delta) return;
          if (delta.type === 'text_delta' && typeof delta.text === 'string') {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, content: m.content + delta.text } : m)),
            );
          } else if (delta.type === 'thinking_delta' && typeof delta.thinking === 'string') {
            setMessages((prev) =>
              prev.map((m) => (m.id === assistantId ? { ...m, thinking: (m.thinking || '') + delta.thinking } : m)),
            );
          }
        } else if (type === 'error') {
          const errText = String(payload?.error?.message || '上游返回错误');
          setMessages((prev) => prev.map((m) => (m.id === assistantId ? { ...m, error: errText } : m)));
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
        setMessages((prev) => prev.map((m) => (m.id === assistantId ? { ...m, error: msg } : m)));
        notify('bad', msg);
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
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
            {u.statusGood ? '串口隧道就绪' : '请先完成设备与模型配置'}
          </Badge>
          <button
            type="button"
            className="u2-btn sm"
            disabled={streaming || messages.length === 0}
            onClick={() => setMessages([])}
          >
            清空对话
          </button>
        </div>
      </header>

      <section className="u2-panel u2-chat-shell">
        <div className="u2-chat-toolbar">
          <div className="u2-field" style={{ minWidth: 230, flex: '0 1 280px' }}>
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

          <div className="u2-field" style={{ minWidth: 190 }}>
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

        <div className="u2-chat-feed" ref={feedRef}>
          {messages.length === 0 ? (
            <div className="u2-chart-empty" style={{ height: 320 }}>
              <V2Icon name="spark" size={24} />
              <strong>打开即用 · 全程走物理串口加密隧道</strong>
              <span>上方选好模型后，在下方输入工作问题、文档润色、翻译或代码需求即可开始对话。</span>
            </div>
          ) : (
            messages.map((m) => (
              <div key={m.id} className={`u2-chat-msg ${m.role}`}>
                <div className="u2-chat-meta">
                  <strong>{m.role === 'user' ? '我' : m.model || 'AI 助手'}</strong>
                  {m.role === 'assistant' && m.content && (
                    <button
                      type="button"
                      className="u2-btn ghost sm"
                      style={{ height: 22, padding: '0 7px', fontSize: 11 }}
                      onClick={() =>
                        void copyText(m.content)
                          .then(() => notify('ok', '回复内容已复制'))
                          .catch((e) => notify('bad', operationError(e)))
                      }
                    >
                      <V2Icon name="copy" size={12} />
                      复制
                    </button>
                  )}
                </div>
                {m.thinking && (
                  <details className="u2-chat-thinking">
                    <summary>思考过程</summary>
                    <pre className="u2-code-block" style={{ maxHeight: 180 }}>
                      {m.thinking}
                    </pre>
                  </details>
                )}
                {m.content && <div className="u2-chat-text">{m.content}</div>}
                {m.role === 'assistant' && streaming && !m.content && !m.error && (
                  <div className="u2-hint">正在经 ESP32 串口隧道接收回复…</div>
                )}
                {m.error && <div className="u2-err-text">{m.error}</div>}
              </div>
            ))
          )}
        </div>

        <div className="u2-chat-composer">
          <textarea
            className="u2-textarea"
            rows={3}
            placeholder={
              models.length === 0
                ? '请先在「模型与接口」添加供应商并发布模型…'
                : '输入问题开始对话（Enter 发送，Shift + Enter 换行）…'
            }
            value={input}
            disabled={streaming || models.length === 0}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                void sendMessage();
              }
            }}
          />
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10 }}>
            <span className="u2-hint">后台自动使用内部受控通道与计费账本，无需手动配置任何本机 Token。</span>
            {streaming ? (
              <button type="button" className="u2-btn danger" onClick={stopGeneration}>
                停止生成
              </button>
            ) : (
              <button
                type="button"
                className="u2-btn primary"
                disabled={!input.trim() || !model || !u.statusGood}
                onClick={() => void sendMessage()}
              >
                <V2Icon name="bolt" size={15} />
                发送对话
              </button>
            )}
          </div>
        </div>
      </section>
    </>
  );
}
