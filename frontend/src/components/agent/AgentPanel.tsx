import { useEffect, useRef, useState } from 'react';
import { ArrowUp, Loader2, MessageSquarePlus, Square, X } from 'lucide-react';
import { AgentChat, AgentProviders, StopAgentChat } from '../../../wailsjs/go/main/App';
import { chatPrompt, defaultAccess } from '../../lib/mcp';
import type { Message } from '../../lib/mcp';
import type { TerminalTab } from '../../types';
import { errorText } from '../ui/Dialogs';
import { Select } from '../ui/Select';
import { MCPAccess } from './MCPAccess';

const providers = [{ value: 'codex', label: 'Codex CLI' }, { value: 'claude', label: 'Claude Code' }];

export function AgentPanel({ tab, onClose }: { tab: TerminalTab; onClose: () => void }) {
  const [available, setAvailable] = useState<string[]>();
  const [provider, setProvider] = useState('codex');
  const [access, setAccess] = useState(defaultAccess);
  const [messages, setMessages] = useState<Message[]>([]);
  const [draft, setDraft] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const turn = useRef('');
  const end = useRef<HTMLDivElement>(null);
  const label = providers.find((p) => p.value === provider)?.label;
  const ready = available?.includes(provider);

  useEffect(() => {
    let active = true;
    AgentProviders().then((items) => {
      if (!active) return;
      setAvailable(items);
      if (items.length) setProvider(items[0]);
    }).catch((e) => setError(errorText(e)));
    return () => {
      active = false;
      if (turn.current) void StopAgentChat(turn.current).catch(() => {});
      turn.current = '';
    };
  }, []);
  useEffect(() => { end.current?.scrollIntoView({ block: 'nearest' }); }, [messages, busy, error]);

  const reset = () => { setMessages([]); setError(''); setDraft(''); };
  const submit = async () => {
    const text = draft.trim();
    if (!text || !ready || turn.current || (access.read === 'off' && !access.commands)) return;
    const id = crypto.randomUUID();
    turn.current = id;
    setError('');
    setBusy(true);
    setDraft('');
    setMessages([...messages, { role: 'user', text }]);
    try {
      const reply = await AgentChat(tab.id, id, provider, chatPrompt(messages, text), access);
      if (turn.current === id) setMessages((prev) => [...prev, { role: 'assistant', text: reply }]);
    } catch (e) {
      if (turn.current !== id) return;
      setMessages(messages);
      setDraft(text);
      setError(errorText(e));
    } finally {
      if (turn.current === id) { turn.current = ''; setBusy(false); }
    }
  };

  return (
    <aside className="card w-[clamp(320px,37vw,360px)] shrink-0 mr-2 flex flex-col min-h-0 overflow-y-auto" aria-label="Agent chat">
      <div className="px-3 py-3 space-y-3 border-b border-border">
        <div className="flex items-center gap-1">
          <div className="min-w-0 flex-1">
            <h2 className="font-semibold text-sm">Agent</h2>
            <p className="text-2xs font-mono text-gray-400 truncate" title={tab.title}>{tab.profile?.username}@{tab.host}:{tab.profile?.port || 22}</p>
          </div>
          <button className="icon-btn" title="New chat" disabled={busy} onClick={reset}><MessageSquarePlus size={15} /></button>
          <button className="icon-btn" title="Close and clear chat" onClick={onClose}><X size={15} /></button>
        </div>
        <div inert={busy || undefined} className={busy ? 'opacity-60' : ''}>
          <Select className="w-full" value={provider} options={providers} onChange={(v) => { if (v !== provider) { reset(); setProvider(v); } }} />
          <div className="mt-3"><MCPAccess value={access} onChange={setAccess} /></div>
        </div>
      </div>
      <div className="flex-1 min-h-28 overflow-y-auto p-3 space-y-4 text-[12.5px] leading-relaxed select-text" aria-live="polite">
        {!messages.length && <p className="text-gray-400">{available && !ready
          ? `Install and sign in to ${label}. Make its executable available on PATH, then restart Terminyxx.`
          : 'Ask about this SSH session. Your local CLI may send messages and shared output to its provider. Closing the panel or switching terminals clears the chat.'}</p>}
        {messages.map((m, i) => <div key={i}>
          <div className="text-2xs font-medium text-gray-400 mb-1">{m.role === 'user' ? 'You' : label}</div>
          <div className="whitespace-pre-wrap break-words">{m.text}</div>
        </div>)}
        {busy && <div className="flex gap-2 items-center text-gray-400"><Loader2 size={13} className="animate-spin" />Waiting for {label}…</div>}
        {error && <p className="text-red-300 break-words">{error}</p>}
        <div ref={end} />
      </div>
      <div className="p-3 pt-1">
        <textarea autoFocus aria-label="Message" value={draft} maxLength={8192} disabled={busy || !ready} className="input-field !h-20 py-2 resize-none" placeholder="Ask about this terminal…"
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); void submit(); } }} />
        <div className="mt-1 flex justify-between items-center text-2xs text-gray-500">
          {access.read === 'off' && !access.commands ? 'Enable at least one tool' : 'Shift+Enter for a new line'}
          {busy ? <button className="btn-secondary" onClick={() => void StopAgentChat(turn.current).catch((e) => setError(errorText(e)))}><Square size={12} /> Stop</button>
            : <button className="btn-primary" disabled={!draft.trim() || !ready || (access.read === 'off' && !access.commands)} onClick={() => void submit()}><ArrowUp size={14} /> Send</button>}
        </div>
      </div>
    </aside>
  );
}
