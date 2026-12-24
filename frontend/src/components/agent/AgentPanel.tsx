import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { ArrowUp, Loader2, MessageSquarePlus, Settings, Square, X } from 'lucide-react';
import { AgentChat, AgentProviders, GetAgentPreferences, SaveAgentPreferences, StopAgentChat } from '../../../wailsjs/go/main/App';
import { main } from '../../../wailsjs/go/models';
import { chatPrompt, defaultAccess, hasTools } from '../../lib/mcp';
import type { Message } from '../../lib/mcp';
import type { TerminalTab } from '../../types';
import { useConfirmOpenLink } from '../security/securityPrompts';
import { errorText } from '../ui/Dialogs';
import { Select } from '../ui/Select';
import { AgentMarkdown, CopyButton } from './AgentMarkdown';
import { MCPAccess } from './MCPAccess';

const providers = [{ value: 'codex', label: 'Codex' }, { value: 'claude', label: 'Claude Code' }];

// Reopening the panel must observe the last change even if the previous
// instance unmounted before its Wails call finished.
let pendingSave = Promise.resolve();

interface AgentPanelProps {
  tab: TerminalTab;
  visible: boolean;
  profileDeleted: boolean;
  onClose: () => void;
}

export function AgentPanel({ tab, visible, profileDeleted, onClose }: AgentPanelProps) {
  const confirmOpen = useConfirmOpenLink();
  const [available, setAvailable] = useState<string[]>();
  const [savedPreferences, setPreferences] = useState<main.AgentPreferences>();
  // Deleting a profile leaves its shell and conversation open. Drop its
  // grants for subsequent turns and keep further changes in this chat only.
  const [temporary, setTemporary] = useState<main.AgentPreferences>();
  useLayoutEffect(() => {
    if (profileDeleted && savedPreferences && !temporary) {
      setTemporary(new main.AgentPreferences({ ...savedPreferences, codex: defaultAccess, claude: defaultAccess }));
      setPreferences(undefined);
    }
  }, [profileDeleted, savedPreferences, temporary]);
  const preferences = temporary ?? savedPreferences;
  const provider = preferences?.provider === 'claude' ? 'claude' : 'codex';
  const access = preferences?.[provider] ?? defaultAccess;
  const [settingsOpen, setSettingsOpen] = useState(false);
  const gear = useRef<HTMLButtonElement>(null);
  const [messages, setMessages] = useState<Message[]>([]);
  const [draft, setDraft] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const turn = useRef('');
  const end = useRef<HTMLDivElement>(null);
  const label = providers.find((p) => p.value === provider)?.label;
  const ready = available?.includes(provider);
  const autoCommands = access.commands === 'allow';
  const canSend = ready && hasTools(access) && !!draft.trim();

  useEffect(() => {
    let active = true;
    Promise.all([AgentProviders(), pendingSave.then(() => GetAgentPreferences(tab.id))]).then(([items, saved]) => {
      if (!active) return;
      setAvailable(items);
      setPreferences(new main.AgentPreferences({ ...saved, provider: saved.provider || items[0] || 'codex' }));
    }).catch((e) => { if (active) setError(errorText(e)); });
    return () => {
      active = false;
      if (turn.current) void StopAgentChat(turn.current).catch(() => {});
      turn.current = '';
    };
  }, [tab.id]);
  useEffect(() => { end.current?.scrollIntoView({ block: 'nearest' }); }, [visible, messages, busy, error]);

  const update = (patch: Partial<main.AgentPreferences>) => {
    if (!preferences) return;
    const next = new main.AgentPreferences({ ...preferences, ...patch });
    if (temporary) {
      setTemporary(next);
      return;
    }
    setPreferences(next);
    pendingSave = pendingSave.then(() => SaveAgentPreferences(tab.id, next)).catch((e) => setError(errorText(e)));
  };
  const reset = () => {
    setMessages([]);
    setError('');
    setDraft('');
  };
  const submit = async () => {
    const text = draft.trim();
    if (!canSend || !preferences || turn.current) return;
    const id = crypto.randomUUID();
    turn.current = id;
    setSettingsOpen(false);
    setError('');
    setBusy(true);
    setDraft('');
    setMessages([...messages, { role: 'user', text }]);
    try {
      const reply = await AgentChat(tab.id, id, provider, chatPrompt(messages, text), access, preferences.hostId);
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

  // Keep the conversation and pending turn, but unmount controls and their portals.
  if (!visible) return null;
  return (
    <aside className="card h-full flex flex-col min-h-0 overflow-y-auto" aria-label="Agent chat">
      <div className="px-3 py-3 space-y-3 border-b border-border">
        <div className="flex items-center gap-1">
          <div className="min-w-0 flex-1">
            <h2 className="font-semibold text-sm">Agent</h2>
            <p className="text-2xs font-mono text-gray-400 truncate" title={tab.title}>{tab.profile?.username}@{tab.host}:{tab.profile?.port || 22}</p>
          </div>
          <button className="icon-btn" title="New chat" disabled={busy} onClick={reset}><MessageSquarePlus size={15} /></button>
          <button className="icon-btn" title="Close and clear chat" onClick={onClose}><X size={15} /></button>
        </div>
        <div inert={busy || !preferences} className={busy || !preferences ? 'opacity-60' : ''}
          onKeyDown={(e) => {
            if (settingsOpen && e.key === 'Escape') {
              e.stopPropagation();
              setSettingsOpen(false);
              gear.current?.focus();
            }
          }}>
          <div className="flex items-center gap-2">
            <Select className="min-w-0 flex-1" value={provider} options={providers} onChange={(v) => { if (v !== provider) { reset(); update({ provider: v }); } }} />
            <button ref={gear} type="button" aria-label="Agent permissions" title="Agent permissions" aria-expanded={settingsOpen}
              className={`icon-btn w-9 h-9 rounded-lg ${settingsOpen ? 'bg-accent/15 text-accent' : ''}`}
              onClick={() => setSettingsOpen(!settingsOpen)}>
              <Settings size={16} />
            </button>
          </div>
          {settingsOpen && <div className="mt-3">
            <MCPAccess compact value={access} onChange={(v) => update({ [provider]: v })} />
            {temporary && <p className="mt-2 text-2xs text-gray-400">Profile deleted. Changes apply to this chat only.</p>}
          </div>}
        </div>
      </div>
      <div className="flex-1 min-h-28 overflow-y-auto p-3 space-y-4 text-[12.5px] leading-relaxed select-text" aria-live="polite">
        {!messages.length && available && !ready && <p className="text-gray-400">
          Install and sign in to {provider === 'codex' ? 'Codex CLI' : label}. Make its executable available on PATH, then restart Terminyxx.
        </p>}
        {messages.map((m, i) => <div key={i}>
          <div className="flex items-center justify-between text-2xs font-medium text-gray-400 mb-1">
            {m.role === 'user' ? 'You' : label}
            {m.role === 'assistant' && <CopyButton label="Copy response" text={m.text} />}
          </div>
          {m.role === 'assistant'
            ? <AgentMarkdown text={m.text} onOpenLink={confirmOpen} />
            : <div className="whitespace-pre-wrap break-words">{m.text}</div>}
        </div>)}
        {busy && <div className="flex gap-2 items-center text-gray-400"><Loader2 size={13} className="animate-spin" />Waiting for {label}…</div>}
        {error && <p className="text-red-300 break-words">{error}</p>}
        <div ref={end} />
      </div>
      <div className="p-3 pt-1">
        <textarea aria-label="Message" value={draft} maxLength={8192} disabled={busy || !ready} className="input-field !h-20 py-2 resize-none" placeholder="Ask about this terminal…"
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); void submit(); } }} />
        <div className="mt-1 flex justify-between items-center text-2xs text-gray-500">
          {autoCommands ? <span className="text-amber-300">Commands run without asking</span>
            : hasTools(access) ? 'Shift+Enter for a new line' : 'Enable a tool in Agent permissions'}
          {busy ? <button className="btn-secondary" onClick={() => void StopAgentChat(turn.current).catch((e) => setError(errorText(e)))}><Square size={12} /> Stop</button>
            : <button className="btn-primary" disabled={!canSend} onClick={() => void submit()}><ArrowUp size={14} /> Send</button>}
        </div>
      </div>
    </aside>
  );
}
