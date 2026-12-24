import React, { useEffect, useMemo, useRef, useState } from 'react';
import { request, streamRequest } from './api';
import { CatalogModel, operationError } from './aggregation';
import { MarkdownView } from './markdown';
import { object } from './model';
import { Badge, Banner, CopyButton, Notify, UIContext, V2Icon, useConfirm } from './v2-primitives';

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

export const PROMPT_PRESETS = [
  { id: 'general', label: '日常办公助手', system: '你是一个运行在 uart2llm 安全串口代理上的高效办公助手，请用简洁清晰的中文回答用户问题。' },
  { id: 'polish', label: '公文邮件润色', system: '请帮我润色或起草专业、得体、条理清晰的中文邮件、通知或汇报文档，保留关键事实。' },
  { id: 'summarize', label: '会议纪要提炼', system: '请从输入内容中提炼核心结论、待办事项（含建议负责人或截止时间）以及风险点。' },
  { id: 'translate', label: '中英精准互译', system: '请准确理解原文语境，进行自然地道的中英文互译；专业术语保持准确统一。' },
  { id: 'code', label: '技术与表格排错', system: '你是一位耐心的工程师，善于排查代码、Excel 公式、SQL 及系统配置问题，给出可直接执行的步骤。' },
];

const SAMPLE_PROMPTS = [
  { icon: 'logs', title: '整理会议纪要', text: '帮我把下面这段会议记录整理成结论、待办和风险三部分：' },
  { icon: 'edit', title: '起草邮件', text: '起草一封礼貌地申请将项目交付时间延后一周的中文邮件。' },
  { icon: 'globe', title: '中英互译', text: '把下面这段话翻译成地道的英文，并保持专业术语一致：' },
  { icon: 'terminal', title: '排查问题', text: '这个 Excel 公式为什么返回 #VALUE!？请给出排查步骤：' },
];

const MAX_CONTEXT_CHARS = 60000;

let idCounter = 0;
export function makeId(prefix: string): string {
  const c = typeof globalThis !== 'undefined' ? (globalThis.crypto as Crypto | undefined) : undefined;
  if (c && typeof c.randomUUID === 'function') return `${prefix}-${c.randomUUID()}`;
  idCounter += 1;
  return `${prefix}-${Date.now().toString(36)}-${idCounter.toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
}

export function coalesceContextMessages(
  messages: Array<{ role: 'user' | 'assistant'; content: string }>,
): Array<{ role: 'user' | 'assistant'; content: string }> {
  const out: Array<{ role: 'user' | 'assistant'; content: string }> = [];
  for (const m of messages) {
    if (!m.content.trim()) continue;
    const prev = out[out.length - 1];
    if (prev && prev.role === m.role) {
      out[out.length - 1] = { role: prev.role, content: `${prev.content}\n\n${m.content}` };
    } else {
      out.push({ role: m.role, content: m.content });
    }
  }
  return out;
}

export function trimContextMessages(
  messages: Array<{ role: 'user' | 'assistant'; content: string }>,
  systemText: string,
  maxChars = MAX_CONTEXT_CHARS,
): { payload: Array<{ role: 'user' | 'assistant'; content: string }>; trimmed: boolean } {
  const nonEmpty = messages.filter((m) => m.content.trim());
  if (nonEmpty.length === 0) return { payload: [], trimmed: false };
  const budget = Math.max(1024, maxChars - systemText.length);
  const kept: Array<{ role: 'user' | 'assistant'; content: string }> = [];
  let used = 0;
  let trimmed = false;
  for (let i = nonEmpty.length - 1; i >= 0; i--) {
    const m = nonEmpty[i];
    const len = m.content.length + 16;
    if (kept.length > 0 && used + len > budget) {
      trimmed = true;
      break;
    }
    kept.unshift(m);
    used += len;
  }
  while (kept.length > 0 && kept[0].role !== 'user') {
    kept.shift();
    trimmed = true;
  }
  return { payload: coalesceContextMessages(kept), trimmed };
}

/** Maps a saved system prompt back to a preset id ('custom' when it matches none). */
export function matchPreset(system: string | undefined): string {
  if (!system) return 'general';
  return PROMPT_PRESETS.find((p) => p.system === system)?.id || 'custom';
}

/** Groups threads into 今天 / 昨天 / 更早 by updated_at (newest first inside each group). */
export function groupThreads<T extends { updated_at?: string }>(threads: T[], now = Date.now()): { label: string; items: T[] }[] {
  const startToday = new Date(now);
  startToday.setHours(0, 0, 0, 0);
  const today = startToday.getTime();
  const yesterday = today - 24 * 3600 * 1000;
  const groups: Record<string, T[]> = { 今天: [], 昨天: [], 更早: [] };
  const sorted = [...threads].sort((a, b) => (Date.parse(b.updated_at || '') || 0) - (Date.parse(a.updated_at || '') || 0));
  for (const t of sorted) {
    const ts = Date.parse(t.updated_at || '');
    if (Number.isFinite(ts) && ts >= today) groups['今天'].push(t);
    else if (Number.isFinite(ts) && ts >= yesterday) groups['昨天'].push(t);
    else groups['更早'].push(t);
  }
  return Object.entries(groups)
    .filter(([, items]) => items.length > 0)
    .map(([label, items]) => ({ label, items }));
}

export function relativeTime(iso: string | undefined, now = Date.now()): string {
  const ts = Date.parse(iso || '');
  if (!Number.isFinite(ts)) return '';
  const diff = Math.max(0, now - ts);
  if (diff < 60_000) return '刚刚';
  if (diff < 3600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
  if (diff < 24 * 3600_000) return `${Math.floor(diff / 3600_000)} 小时前`;
  const d = new Date(ts);
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hh}:${mm}`;
}

function normalizeMessages(list: ChatMessage[] | undefined): ChatMessage[] {
  return (list || []).map((m, idx) => ({
    id: m.id || `msg-${idx}`,
    role: m.role === 'assistant' ? 'assistant' : 'user',
    content: m.content || '',
    thinking: m.thinking || undefined,
    error: m.error || undefined,
    model: m.model,
  }));
}

export function V2Chat({
  ui: u,
  notify,
  onNavigate,
  active = true,
}: {
  ui: UIContext;
  notify: Notify;
  onNavigate: (page: string) => void;
  active?: boolean;
}) {
  const confirm = useConfirm();
  const [models, setModels] = useState<CatalogModel[]>([]);
  const [loadingModels, setLoadingModels] = useState(false);
  const [model, setModel] = useState('');
  const [presetId, setPresetId] = useState('general');
  const [customSystem, setCustomSystem] = useState('');

  const [threads, setThreads] = useState<SavedThread[]>([]);
  const [activeThreadId, setActiveThreadId] = useState<string>(() => makeId('th'));
  const [threadTitle, setThreadTitle] = useState('新对话');
  const [editingTitle, setEditingTitle] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [contextTrimmed, setContextTrimmed] = useState(false);

  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [draftsByThread, setDraftsByThread] = useState<Record<string, string>>({});
  const input = draftsByThread[activeThreadId] ?? '';
  const setInput = (val: string) => setDraftsByThread((prev) => ({ ...prev, [activeThreadId]: val }));
  const [streaming, setStreaming] = useState(false);
  const [showJump, setShowJump] = useState(false);
  const abortRef = useRef<AbortController | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const stickRef = useRef(true);

  const activePreset = PROMPT_PRESETS.find((p) => p.id === presetId);
  const systemText = presetId === 'custom' ? customSystem : activePreset?.system || PROMPT_PRESETS[0].system;
  const presetLabel = presetId === 'custom' ? '自定义' : activePreset?.label || PROMPT_PRESETS[0].label;

  useEffect(() => {
    let alive = true;
    void request('/chat-sessions')
      .then((res) => {
        const list = (res as { threads?: SavedThread[] } | null)?.threads;
        if (alive && Array.isArray(list)) setThreads(list);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  useEffect(() => {
    let alive = true;
    setLoadingModels(true);
    void request('/catalog')
      .then((res) => {
        if (!alive) return;
        const list = Array.isArray((res as { models?: CatalogModel[] })?.models) ? (res as { models: CatalogModel[] }).models : [];
        setModels(list);
        if (list.length > 0) setModel((prev) => (prev && list.some((m) => m.public_model === prev) ? prev : list[0].public_model));
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setLoadingModels(false);
      });
    return () => {
      alive = false;
    };
  }, [u.config.revision]);

  const scrollToBottom = (smooth = false) => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: smooth ? 'smooth' : 'auto' });
  };

  // Follow the stream on every content update unless the user scrolled up.
  useEffect(() => {
    if (messages.length > 0 && stickRef.current) scrollToBottom();
  }, [messages]);

  useEffect(() => {
    if (!active) return;
    stickRef.current = true;
    setShowJump(false);
    requestAnimationFrame(() => {
      if (messages.length > 0) scrollToBottom();
      else if (scrollRef.current) scrollRef.current.scrollTop = 0;
      if (!readiness) textareaRef.current?.focus();
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active]);

  useEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    if (!input) {
      el.style.height = '';
      el.style.overflowY = 'hidden';
      return;
    }
    el.style.height = 'auto';
    const full = el.scrollHeight;
    el.style.height = `${Math.min(200, full)}px`;
    el.style.overflowY = full > 200 ? 'auto' : 'hidden';
  }, [input]);

  const onScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    stickRef.current = distance < 80;
    setShowJump(distance >= 80);
  };

  const filteredThreads = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return threads;
    return threads.filter((t) => (t.title || '').toLowerCase().includes(q) || (t.messages || []).some((m) => (m.content || '').toLowerCase().includes(q)));
  }, [threads, searchQuery]);
  const grouped = useMemo(() => groupThreads(filteredThreads), [filteredThreads]);
  const threadTitleRef = useRef(threadTitle);
  threadTitleRef.current = threadTitle;
  const [titleDraft, setTitleDraft] = useState(threadTitle);
  const cancelTitleEditRef = useRef(false);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const persistThread = async (id: string, title: string, msgs: ChatMessage[], usedModel: string, system: string) => {
    if (msgs.length === 0) return;
    let resolvedTitle = title.trim() || '新对话';
    if (resolvedTitle === '新对话') {
      const firstUser = msgs.find((m) => m.role === 'user' && m.content.trim());
      if (firstUser) {
        resolvedTitle = firstUser.content.trim().replace(/\s+/g, ' ').slice(0, 24);
        threadTitleRef.current = resolvedTitle;
        setThreadTitle(resolvedTitle);
      }
    }
    const saveOnce = async () => {
      const res = (await request(`/chat-sessions/${id}`, 'PUT', { title: resolvedTitle, model: usedModel, system, messages: msgs })) as { thread?: SavedThread };
      if (res?.thread) setThreads((prev) => [res.thread!, ...prev.filter((x) => x.id !== id)]);
    };
    try {
      await saveOnce();
    } catch {
      await new Promise((r) => setTimeout(r, 250));
      try {
        await saveOnce();
      } catch {
        // Non-fatal: the conversation stays in memory.
      }
    }
  };

  const startNewThread = () => {
    if (streaming) return;
    setActiveThreadId(makeId('th'));
    setThreadTitle('新对话');
    setEditingTitle(false);
    setMessages([]);
    setContextTrimmed(false);
    stickRef.current = true;
    textareaRef.current?.focus();
  };

  const selectThread = (th: SavedThread) => {
    if (streaming) return;
    setActiveThreadId(th.id);
    setThreadTitle(th.title || '新对话');
    setEditingTitle(false);
    setMessages(normalizeMessages(th.messages));
    if (th.model && models.some((m) => m.public_model === th.model)) setModel(th.model);
    const pid = matchPreset(th.system);
    setPresetId(pid);
    if (pid === 'custom') setCustomSystem(th.system || '');
    setContextTrimmed(false);
    stickRef.current = true;
  };

  const deleteThread = async (th: SavedThread) => {
    if (streaming) return;
    const ok = await confirm({ title: '删除这个会话？', message: `「${th.title || '新对话'}」的全部消息将从本机删除，且无法恢复。`, confirmText: '删除', tone: 'danger' });
    if (!ok) return;
    try {
      await request(`/chat-sessions/${th.id}`, 'DELETE');
      setThreads((prev) => prev.filter((x) => x.id !== th.id));
      if (th.id === activeThreadId) startNewThread();
    } catch (caught) {
      notify('bad', operationError(caught));
    }
  };

  const exportMarkdown = () => {
    if (messages.length === 0) return;
    const lines = [`# ${threadTitle || 'AI 对话记录'}`, ''];
    for (const m of messages) {
      lines.push(m.role === 'user' ? '## 我' : `## 助手${m.model ? ` (${m.model})` : ''}`, '', m.content || (m.error ? `> 错误：${m.error}` : ''), '');
    }
    const url = URL.createObjectURL(new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = `${(threadTitle || 'chat').replace(/[\\/:*?"<>|]/g, '_')}.md`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const devNet = object(u.state.device?.network);
  const readiness: { text: string; action: string; target: string } | null =
    !u.state.connected && models.length === 0 && !loadingModels
      ? { text: '请先连接开发板，并在「模型服务」中添加至少一个模型后再开始对话。', action: '去连接开发板', target: 'hardware' }
      : !u.state.connected
        ? { text: '开发板未连接，暂时无法对话。', action: '连接开发板', target: 'hardware' }
        : !u.state.paired
          ? { text: '开发板正在配对，完成后即可对话。', action: '查看设备', target: 'hardware' }
          : !u.isFresh || !devNet.connected
            ? { text: '开发板尚未连接外网，请先连接 Wi-Fi 或手机热点。', action: '连接网络', target: 'hardware-network' }
            : models.length === 0 && !loadingModels
              ? { text: '还没有可用的模型，请先添加模型服务。', action: '添加模型', target: 'providers' }
              : u.state.llm?.paused
                ? { text: '本机代理已暂停接收新请求，可在顶栏恢复。', action: '系统设置', target: 'settings' }
                : null;

  /** Streams one assistant reply for `history` (which must end with a user message). */
  const streamReply = async (history: ChatMessage[]) => {
    if (!model) {
      notify('bad', '暂无可用模型，请先在「模型服务」中添加供应商并发布模型。');
      return;
    }
    if (!u.state.connected || !u.state.paired || !u.isFresh || !devNet.connected) {
      notify('bad', !u.state.connected ? '开发板未连接，请先在「设备与网络」连接开发板。' : '开发板尚未连接外网，请先联网后再对话。');
      return;
    }
    const assistantId = makeId('a');
    const system = systemText;
    let latest: ChatMessage[] = [...history, { id: assistantId, role: 'assistant', content: '', model }];
    setMessages(latest);
    setStreaming(true);
    stickRef.current = true;

    const controller = new AbortController();
    abortRef.current = controller;
    const { payload, trimmed } = trimContextMessages(
      history.filter((m) => m.content.trim()).map((m) => ({ role: m.role, content: m.content })),
      system,
    );
    setContextTrimmed(trimmed);

    const updateAssistant = (fn: (m: ChatMessage) => ChatMessage) => {
      latest = latest.map((m) => (m.id === assistantId ? fn(m) : m));
      setMessages(latest);
    };

    try {
      const response = await streamRequest('/playground/chat', { model, system, messages: payload }, controller.signal);
      const reader = response.body?.getReader();
      if (!reader) throw new Error('浏览器不支持流式读取响应');
      const decoder = new TextDecoder();
      let buffer = '';
      let currentEvent = '';
      const applyEvent = (evName: string, raw: string) => {
        if (!raw || raw === '[DONE]') return;
        let data: Record<string, any> | null = null;
        try {
          data = JSON.parse(raw);
        } catch {
          return;
        }
        const type = evName || String(data?.type || '');
        if (type === 'content_block_delta') {
          const delta = data?.delta || {};
          if (delta.type === 'text_delta' && typeof delta.text === 'string') updateAssistant((m) => ({ ...m, content: m.content + delta.text }));
          else if (delta.type === 'thinking_delta' && typeof delta.thinking === 'string') updateAssistant((m) => ({ ...m, thinking: (m.thinking || '') + delta.thinking }));
        } else if (type === 'error') {
          const errText = String(data?.error?.message || '上游返回错误');
          updateAssistant((m) => ({ ...m, error: errText }));
        }
      };
      const handleLine = (rawLine: string) => {
        const line = rawLine.trimEnd();
        if (line === '') {
          currentEvent = '';
          return;
        }
        if (line.startsWith('event:')) currentEvent = line.slice(6).trim();
        else if (line.startsWith('data:')) applyEvent(currentEvent, line.slice(5).trim());
      };
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split(/\r?\n/);
        buffer = lines.pop() ?? '';
        lines.forEach(handleLine);
      }
      if (buffer) handleLine(buffer);
      const finalAssistant = latest.find((m) => m.id === assistantId);
      if (finalAssistant && !finalAssistant.content.trim() && !finalAssistant.thinking?.trim() && !finalAssistant.error) {
        updateAssistant((m) => ({ ...m, error: '模型未返回任何内容，请检查该服务商的 API Key、额度或网络连接后重试。' }));
      }
    } catch (caught) {
      if ((caught as Error)?.name === 'AbortError') {
        latest = latest.filter((m) => m.id !== assistantId || Boolean(m.content.trim() || m.thinking?.trim()));
        setMessages(latest);
      } else {
        const msg = operationError(caught);
        updateAssistant((m) => ({ ...m, error: msg }));
        notify('bad', msg);
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
      await persistThread(activeThreadId, threadTitleRef.current, latest, model, system);
    }
  };

  const sendMessage = async (override?: string) => {
    const text = (override ?? input).trim();
    if (!text || streaming) return;
    const userMsg: ChatMessage = { id: makeId('u'), role: 'user', content: text };
    if (override === undefined) setInput('');
    await streamReply([...messages, userMsg]);
  };

  /** Re-runs the reply for the last user message (used by 重新生成 and 重试). */
  const regenerate = async () => {
    if (streaming) return;
    let lastUser = -1;
    for (let i = messages.length - 1; i >= 0; i--) {
      if (messages[i].role === 'user') {
        lastUser = i;
        break;
      }
    }
    if (lastUser < 0) return;
    await streamReply(messages.slice(0, lastUser + 1));
  };

  const lastAssistantId = [...messages].reverse().find((m) => m.role === 'assistant')?.id;
  const canSend = !streaming && Boolean(input.trim()) && models.length > 0 && !readiness;

  return (
    <div className="u2-chat-page">
      <header className="u2-page-head">
        <div>
          <h1>AI 对话</h1>
          <p>通过开发板安全链路直接与云端大模型对话，无需复制 API Key，历史记录保存在本机。</p>
        </div>
      </header>

      <section className="u2-chat-layout">
        <aside className="u2-chat-sidebar" aria-label="历史会话">
          <button type="button" className={`u2-btn ${readiness ? '' : 'primary '}block`} disabled={streaming} onClick={startNewThread}>
            <V2Icon name="plus" size={15} />
            新建对话
          </button>
          <div className="u2-chat-search">
            <V2Icon name="search" size={14} />
            <input className="u2-input sm" placeholder="搜索历史对话" aria-label="搜索历史对话" value={searchQuery} onChange={(e) => setSearchQuery(e.target.value)} />
          </div>
          <div className="u2-chat-threads">
            {grouped.length === 0 ? (
              <p className="u2-hint u2-chat-threads-empty">{threads.length === 0 ? '发送第一条消息后会自动保存会话。' : '没有匹配的会话。'}</p>
            ) : (
              grouped.map((g) => (
                <div key={g.label} className="u2-chat-thread-group">
                  <div className="u2-chat-thread-group-label">{g.label}</div>
                  {g.items.map((th) => (
                    <div key={th.id} className={`u2-chat-thread ${th.id === activeThreadId ? 'active' : ''}`}>
                      <button type="button" className="u2-chat-thread-main" disabled={streaming} onClick={() => selectThread(th)} aria-current={th.id === activeThreadId ? 'true' : undefined}>
                        <span className="u2-chat-thread-title">{th.title || '新对话'}</span>
                        <span className="u2-chat-thread-meta">
                          {relativeTime(th.updated_at)}
                          {th.messages?.length ? ` · ${th.messages.length} 条` : ''}
                        </span>
                      </button>
                      <button type="button" className="u2-btn ghost sm icon-only u2-chat-thread-del" aria-label={`删除会话 ${th.title || '新对话'}`} disabled={streaming} onClick={() => void deleteThread(th)}>
                        <V2Icon name="trash" size={14} />
                      </button>
                    </div>
                  ))}
                </div>
              ))
            )}
          </div>
        </aside>

        <div className="u2-chat-main">
          <div className="u2-chat-head">
            <div className="u2-chat-title">
              {editingTitle ? (
                <input
                  className="u2-input sm"
                  aria-label="会话标题"
                  value={titleDraft}
                  autoFocus
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onBlur={() => {
                    setEditingTitle(false);
                    if (cancelTitleEditRef.current) {
                      cancelTitleEditRef.current = false;
                      return;
                    }
                    const nextTitle = titleDraft.trim() || '新对话';
                    threadTitleRef.current = nextTitle;
                    setThreadTitle(nextTitle);
                    void persistThread(activeThreadId, nextTitle, messages, model, systemText);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.nativeEvent.isComposing && e.keyCode !== 229) (e.target as HTMLInputElement).blur();
                    if (e.key === 'Escape') {
                      cancelTitleEditRef.current = true;
                      setEditingTitle(false);
                    }
                  }}
                />
              ) : (
                <button
                  type="button"
                  className="u2-chat-title-btn"
                  title="点击重命名"
                  onClick={() => {
                    cancelTitleEditRef.current = false;
                    setTitleDraft(threadTitle);
                    setEditingTitle(true);
                  }}
                >
                  <span className="truncate">{threadTitle}</span>
                  <V2Icon name="edit" size={13} />
                </button>
              )}
            </div>
            <div className="u2-chat-controls">
              <select
                className="u2-select sm mono u2-chat-model-select"
                aria-label="选择对话模型"
                title={
                  model
                    ? (() => {
                        const found = models.find((m) => m.public_model === model);
                        return found ? `${found.public_model} · ${found.provider_name}` : model;
                      })()
                    : ''
                }
                value={model}
                disabled={streaming || models.length === 0}
                onChange={(e) => setModel(e.target.value)}
              >
                {models.length === 0 ? (
                  <option value="">{loadingModels ? '正在加载模型…' : '暂无可用模型'}</option>
                ) : (
                  models.map((m) => (
                    <option key={m.id} value={m.public_model} title={`${m.public_model} · ${m.provider_name}`}>
                      {m.public_model}
                    </option>
                  ))
                )}
              </select>
              <select className="u2-select sm" aria-label="选择场景预设" value={presetId} disabled={streaming} onChange={(e) => setPresetId(e.target.value)}>
                {PROMPT_PRESETS.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.label}
                  </option>
                ))}
                {presetId === 'custom' && <option value="custom">自定义</option>}
              </select>
              <button type="button" className="u2-btn ghost sm u2-chat-export-btn" title="导出为 Markdown (.md)" aria-label="导出为 Markdown" disabled={messages.length === 0} onClick={exportMarkdown}>
                <V2Icon name="download" size={14} />
                <span className="u2-chat-export-label">导出 .md</span>
              </button>
            </div>
          </div>

          {readiness && (
            <div className="u2-chat-banner">
              <Banner
                tone="warn"
                actions={
                  <button type="button" className="u2-btn primary sm" onClick={() => onNavigate(readiness.target)}>
                    {readiness.action}
                  </button>
                }
              >
                {readiness.text}
              </Banner>
            </div>
          )}

          <div className="u2-chat-scroll" ref={scrollRef} onScroll={onScroll} aria-live="polite">
            <div className="u2-chat-column">
              {messages.length === 0 ? (
                <div className="u2-chat-welcome">
                  <span className="u2-chat-welcome-icon">
                    <V2Icon name="spark" size={26} />
                  </span>
                  <h3>今天想处理什么工作？</h3>
                  <p className="secondary">电脑无需联网，问题经开发板加密转发到云端模型。支持 Markdown、代码块与多轮上下文。</p>
                  <div className="u2-chat-samples">
                    {SAMPLE_PROMPTS.map((s) => (
                      <button
                        key={s.title}
                        type="button"
                        className="u2-chat-sample"
                        disabled={Boolean(readiness)}
                        title={readiness ? readiness.text : s.text}
                        onClick={() => {
                          if (readiness) return;
                          setInput(s.text);
                          textareaRef.current?.focus();
                        }}
                      >
                        <V2Icon name={s.icon} size={16} />
                        <strong>{s.title}</strong>
                        <span>{s.text}</span>
                      </button>
                    ))}
                  </div>
                </div>
              ) : (
                messages.map((m) =>
                  m.role === 'user' ? (
                    <div key={m.id} className="u2-msg user">
                      <div className="u2-msg-bubble">{m.content}</div>
                      <div className="u2-msg-actions">
                        <CopyButton value={m.content} label="复制" iconOnly />
                      </div>
                    </div>
                  ) : (
                    <div key={m.id} className="u2-msg assistant">
                      <span className="u2-msg-avatar" aria-hidden="true">
                        <V2Icon name="robot" size={16} />
                      </span>
                      <div className="u2-msg-body">
                        <div className="u2-msg-name">{m.model || model || 'AI 助手'}</div>
                        {m.thinking && (
                          <details className="u2-msg-thinking">
                            <summary>思考过程</summary>
                            <pre>{m.thinking}</pre>
                          </details>
                        )}
                        <div className="u2-msg-content">
                          {m.content ? (
                            <MarkdownView content={m.content} />
                          ) : streaming && m.id === lastAssistantId && !m.error ? (
                            <span className="u2-typing" aria-label="正在生成">
                              <i />
                              <i />
                              <i />
                            </span>
                          ) : null}
                        </div>
                        {(() => {
                          const emptyFailed = !(streaming && m.id === lastAssistantId) && !m.content.trim() && !m.thinking?.trim() && !m.error;
                          const shownError = m.error || (emptyFailed ? '本次回复未生成内容（可能是上游 API Key 无效、额度不足或网络中断）。' : '');
                          if (!shownError) return null;
                          return (
                            <div className="u2-msg-error" role="alert">
                              <V2Icon name="alert" size={15} />
                              <span className="grow">{shownError}</span>
                              {m.id === lastAssistantId && (
                                <button type="button" className="u2-btn sm" disabled={streaming} onClick={() => void regenerate()}>
                                  重试
                                </button>
                              )}
                            </div>
                          );
                        })()}
                        {!(streaming && m.id === lastAssistantId) && (m.content || m.error) && (
                          <div className="u2-msg-actions">
                            {m.content && <CopyButton value={m.content} label="复制" />}
                            {m.id === lastAssistantId && (
                              <button type="button" className="u2-btn ghost sm" disabled={streaming || Boolean(readiness)} title={readiness ? readiness.text : '重新生成回复'} onClick={() => void regenerate()}>
                                <V2Icon name="refresh" size={14} />
                                重新生成
                              </button>
                            )}
                          </div>
                        )}
                      </div>
                    </div>
                  ),
                )
              )}
            </div>
          </div>

          {showJump && (
            <button
              type="button"
              className="u2-btn sm u2-chat-jump"
              onClick={() => {
                stickRef.current = true;
                setShowJump(false);
                scrollToBottom(true);
              }}
            >
              <V2Icon name="arrow-down" size={14} />
              回到底部
            </button>
          )}

          <div className="u2-composer-wrap">
            <div className="u2-composer">
              <textarea
                ref={textareaRef}
                className="u2-composer-input"
                rows={1}
                aria-label="输入问题"
                placeholder={readiness ? '请先完成上方提示步骤后再开始对话' : '输入问题或粘贴文本，Enter 发送，Shift + Enter 换行'}
                value={input}
                disabled={models.length === 0 || Boolean(readiness)}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                    e.preventDefault();
                    if (canSend) void sendMessage();
                  }
                }}
              />
              {streaming ? (
                <button type="button" className="u2-btn danger icon-only" aria-label="停止生成" title="停止生成" onClick={() => abortRef.current?.abort()}>
                  <V2Icon name="stop" size={15} />
                </button>
              ) : (
                <button type="button" className="u2-btn primary icon-only" aria-label="发送消息" title={readiness ? readiness.text : '发送'} disabled={!canSend} onClick={() => void sendMessage()}>
                  <V2Icon name="send" size={16} />
                </button>
              )}
            </div>
            <div className="u2-composer-hint">
              <span>场景：{presetLabel}</span>
              {contextTrimmed && <Badge tone="warn">已自动裁剪较早的上下文</Badge>}
              <span className="ml-auto">历史记录仅保存在本机</span>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}
