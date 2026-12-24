import { useEffect, useRef, useState } from 'react';
import { ListAgentChats, ReadAgentChat } from '../../../wailsjs/go/main/App';
import { errorText } from '../ui/Dialogs';
import { Check, MessageSquarePlus, Trash2 } from 'lucide-react';
import type { AgentComposer, Message } from '../../lib/mcp';

export type Chat = AgentComposer & {
  id: string;
  messages: Message[];
  started: boolean;
  temporary?: boolean;
  updated?: number;
  model: string;
  used: number;
  limit: number;
};

export function emptyChat(): Chat {
  return { id: crypto.randomUUID(), draft: '', queue: [], paused: false, messages: [], started: false, model: '', used: 0, limit: 0 };
}

export type Conversation = Chat & { provider: string; mode: string };

export function chatTitle(chat: Chat) {
  if (chat.updated) return new Date(chat.updated).toLocaleString();
  return chat.messages.find((m) => m.role === 'user')?.text.split('\n')[0].slice(0, 100) || chat.draft.slice(0, 100) || chat.queue[0]?.slice(0, 100) || 'New chat';
}

type Props = {
  tabId: string;
  hostId?: string;
  chats: Conversation[];
  select: (chat: Conversation) => void;
  remove: (chat: Conversation) => Promise<boolean>;
  create: () => void;
};

export function AgentHistory({ tabId, hostId, chats, select, remove, create }: Props) {
  const [stored, setStored] = useState<Conversation[]>([]);
  const [loading, setLoading] = useState('');
  const [error, setError] = useState('');
  const selection = useRef('');
  useEffect(() => {
    if (!hostId) return;
    let active = true;
    ListAgentChats(tabId, hostId).then((list) => {
      if (active) setStored(list.map((c) => ({ ...emptyChat(), ...c, started: true, temporary: false })));
    }).catch((e) => { if (active) setError(errorText(e)); });
    return () => { active = false; selection.current = ''; };
  }, [tabId, hostId]);
  const openIds = new Set(chats.map((c) => c.id));
  const all = [...chats, ...stored.filter((c) => !openIds.has(c.id))];
  const open = async (target: Conversation) => {
    if (openIds.has(target.id) || !hostId) return select(target);
    setError('');
    selection.current = target.id;
    setLoading(target.id);
    try {
      const history = await ReadAgentChat(tabId, hostId, target.id);
      if (selection.current !== target.id) return;
      const messages: Message[] = (history ?? []).map((m) => ({ role: m.role === 'user' ? 'user' : 'assistant', text: m.text }));
      messages.unshift({ role: 'notice', text: target.mode === 'local'
        ? 'Recent messages from encrypted history. Your next request will include recent conversation text.'
        : 'Recent messages from the SSH host. Your next request will resume the saved CLI session.' });
      select({ ...target, messages, updated: undefined });
    } catch (e) { setError(errorText(e)); }
    finally { setLoading(''); }
  };
  const discard = async (target: Conversation) => {
    if (await remove(target)) setStored((prev) => prev.filter((c) => c.id !== target.id));
  };
  return (
    <section aria-label="Chat history" className="flex-1 min-h-40 flex flex-col p-3 gap-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-semibold">Chats ({all.length})</h3>
        <button className="btn-secondary" disabled={!!loading} onClick={create}><MessageSquarePlus size={13} /> New chat</button>
      </div>
      <p className="text-2xs text-gray-400">Saved chats for this host and open chats in this pane.</p>
      <div className="flex-1 overflow-y-auto space-y-1">
        {error && <p className="text-xs text-red-300 break-words">{error}</p>}
        {all.map((chat, i) => (
          <div key={chat.id} className={`flex items-center gap-1 pr-1 rounded-lg ${i === 0 ? 'bg-accent/10' : 'hover:bg-white/5'}`}>
            <button type="button" className="flex-1 min-w-0 text-left p-2" aria-current={i === 0} disabled={!!loading} onClick={() => void open(chat)}>
              <span className="block text-xs truncate" dir="auto">{loading === chat.id ? 'Opening…' : chatTitle(chat)}</span>
              <span className="flex items-center gap-1 mt-1 text-2xs text-gray-400">
                {i === 0 && <Check size={12} className="text-accent" />}
                {chat.provider === 'claude' ? 'Claude Code' : 'Codex'} · {chat.mode === 'remote' ? 'Remote' : 'Local'}{chat.temporary && ' · Temporary'}{chat.queue.length > 0 && ` · ${chat.queue.length} queued`}
              </span>
            </button>
            <button type="button" className="icon-btn hover:text-red-300" disabled={!!loading} title="Delete chat" aria-label={`Delete ${chatTitle(chat)}`} onClick={() => void discard(chat)}><Trash2 size={14} /></button>
          </div>
        ))}
      </div>
    </section>
  );
}
