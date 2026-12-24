import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { History, Laptop, Loader2, MessageSquarePlus, RefreshCw, Server, Settings, X } from 'lucide-react';
import { AgentChat, AgentProviders, CloseAgentChat, DeleteAgentChat, GetAgentPreferences, RemoteAgentProviders, SaveAgentPreferences, StopAgentChat } from '../../../wailsjs/go/main/App';
import { main } from '../../../wailsjs/go/models';
import { agentCommands, contextUsage, defaultAccess, enqueueMessage, hasTools, parseAgentCommand, recoverMessage } from '../../lib/mcp';
import type { Message } from '../../lib/mcp';
import { AgentComposer } from './AgentComposer';
import { AgentHistory, emptyChat } from './AgentHistory';
import type { Conversation } from './AgentHistory';
import type { TerminalTab } from '../../types';
import { useConfirmOpenLink } from '../security/securityPrompts';
import { errorText, useDialogs } from '../ui/Dialogs';
import { Toggle } from '../settings/SettingsDialog';
import { Select } from '../ui/Select';
import { AgentMarkdown, CopyButton } from './AgentMarkdown';
import { MCPAccess } from './MCPAccess';

const providers = [{ value: 'codex', label: 'Codex' }, { value: 'claude', label: 'Claude Code' }];
const modes = [
  { value: 'local', label: 'Local', icon: Laptop, title: 'Run the CLI on this computer' },
  { value: 'remote', label: 'Remote', icon: Server, title: 'Run the CLI on the SSH host' },
];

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
  const [localAgents, setLocalAgents] = useState<string[]>();
  const [remoteAgents, setRemoteAgents] = useState<string[]>();
  const [probeError, setProbeError] = useState('');
  const [retry, setRetry] = useState(0);
  const [savedPreferences, setPreferences] = useState<main.AgentPreferences>();
  // Deleting a profile leaves its shell and conversation open. Drop its
  // grants for subsequent turns and keep further changes in this chat only.
  const [temporary, setTemporary] = useState<main.AgentPreferences>();
  useLayoutEffect(() => {
    if (profileDeleted && savedPreferences && !temporary) {
      setTemporary(new main.AgentPreferences({ ...savedPreferences, codex: defaultAccess, claude: defaultAccess,
        remoteCodex: defaultAccess, remoteClaude: defaultAccess }));
      setPreferences(undefined);
    }
  }, [profileDeleted, savedPreferences, temporary]);
  const preferences = temporary ?? savedPreferences;
  const hostId = preferences?.hostId;
  const remote = preferences?.mode === 'remote';
  const available = remote ? remoteAgents : localAgents;
  const provider = preferences?.provider === 'claude' ? 'claude' : 'codex';
  const accessKey = remote ? (provider === 'claude' ? 'remoteClaude' : 'remoteCodex') : provider;
  const access = preferences?.[accessKey] ?? defaultAccess;
  const modelKey = `${accessKey}Model` as const;
  const selectedModel = preferences?.[modelKey] ?? '';
  const [settingsOpen, setSettingsOpen] = useState(false);
  const gear = useRef<HTMLButtonElement>(null);
  const dialogs = useDialogs();
  const [chat, setChat] = useState(emptyChat);
  const [others, setOthers] = useState<Conversation[]>([]);
  const [deleting, setDeleting] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const sessions = useRef(new Set<string>());
  const { messages, draft, queue, paused } = chat;
  const storageKey = remote ? 'remoteTemporary' : 'localTemporary';
  const transient = chat.temporary ?? (profileDeleted || !!preferences?.[storageKey]);
  const current = { ...chat, provider, mode: remote ? 'remote' : 'local' };
  const usage = contextUsage(chat);
  const contextText = usage ? `${usage.percent}% · ${usage.label}` : 'No context data yet';
  const setDraft = (value: string) => setChat((c) => ({ ...c, draft: value }));
  const [error, setError] = useState('');
  const [sending, setSending] = useState(false);
  const busy = sending || (!paused && queue.length > 0);
  const turn = useRef('');
  const end = useRef<HTMLDivElement>(null);
  const Location = remote ? Server : Laptop;
  const label = providers.find((p) => p.value === provider)?.label;
  const ready = chat.started || !!available?.includes(provider);
  const command = draft.trim().startsWith('/') && draft.trim() !== '/';
  const canSend = !!preferences && (command || (ready && hasTools(access) && !!draft.trim() && draft.trim() !== '/'));

  useEffect(() => {
    let active = true;
    Promise.all([AgentProviders(), pendingSave.then(() => GetAgentPreferences(tab.id))]).then(([items, saved]) => {
      if (!active) return;
      setLocalAgents(items);
      setPreferences(new main.AgentPreferences({ ...saved, provider: saved.provider || items[0] || 'codex' }));
    }).catch((e) => { if (active) setError(errorText(e)); });
    return () => {
      active = false;
      if (turn.current) void StopAgentChat(turn.current).catch(() => {});
      turn.current = '';
      for (const id of sessions.current) void CloseAgentChat(tab.id, id).catch(() => {});
      sessions.current.clear();
    };
  }, [tab.id]);
  useEffect(() => {
    if (!remote || !hostId || chat.started) return;
    let active = true;
    setProbeError('');
    setRemoteAgents(undefined);
    RemoteAgentProviders(tab.id, hostId).then((items) => {
      if (active) setRemoteAgents(items);
    }).catch((e) => {
      if (active) setProbeError(errorText(e));
    });
    return () => { active = false; };
  }, [tab.id, hostId, remote, retry, chat.started]);
  useEffect(() => { end.current?.scrollIntoView({ block: 'nearest' }); }, [visible, messages, busy, error, historyOpen]);

  const update = (patch: Partial<main.AgentPreferences>) => {
    if (!preferences) return;
    const next = new main.AgentPreferences({ ...preferences, ...patch });
    if (temporary) {
      setTemporary(next);
      return;
    }
    setPreferences(next);
    // Two panes can have the same host open. Apply only the changed fields
    // to the latest settings so another pane's model choices survive.
    pendingSave = pendingSave.then(async () => {
      const saved = await GetAgentPreferences(tab.id);
      if (saved.hostId !== next.hostId) throw new Error('SSH host changed. Reopen the agent panel.');
      await SaveAgentPreferences(tab.id, new main.AgentPreferences({
        ...saved, ...patch, provider: next.provider, mode: next.mode,
      }));
    }).catch((e) => setError(errorText(e)));
  };
  const switchChat = (next?: Conversation, keep = true, keepSettings = false, clearDraft = false) => {
    const { provider: agent, mode, ...conversation } = next ?? { ...emptyChat(), provider, mode: current.mode };
    const previous = clearDraft ? { ...current, draft: '' } : current;
    const archive = keep && current.id !== conversation.id &&
      (previous.started || previous.messages.length || previous.queue.length || previous.draft);
    if (!archive && current.id !== conversation.id && sessions.current.delete(current.id)) {
      void CloseAgentChat(tab.id, current.id).catch(() => {});
    }
    setOthers((prev) => [...(archive ? [previous] : []), ...prev.filter((c) => c.id !== conversation.id)]);
    setChat(conversation);
    setHistoryOpen(false);
    if (!keepSettings) setSettingsOpen(false);
    setError('');
    if (mode !== current.mode) { setRemoteAgents(undefined); setProbeError(''); }
    if (mode !== current.mode || agent !== provider) update({ provider: agent, mode });
  };
  const choose = (agent: string, mode: string) => {
    if (agent === provider && mode === current.mode) return;
    switchChat(others.find((c) => c.provider === agent && c.mode === mode) ?? { ...emptyChat(), provider: agent, mode }, true, true);
  };
  const remove = async (target: Conversation, clear = false) => {
    const deleteRemote = target.started && target.mode === 'remote' && !target.temporary;
    if (!await dialogs.confirm({
      title: deleteRemote ? 'Delete chat from the SSH host?' : 'Delete this chat?',
      message: deleteRemote
        ? `Permanently delete this ${target.provider === 'claude' ? 'Claude Code' : 'Codex'} conversation on ${tab.profile?.username}@${tab.host}:${tab.profile?.port || 22} and remove it from Terminyxx? This cannot be undone.`
        : 'This ends the agent session and deletes its messages from Terminyxx.',
      confirmLabel: deleteRemote ? 'Delete from host' : 'Delete', danger: true, focusCancel: true,
    })) return false;
    setDeleting(true);
    try {
      if (hostId && target.started && !target.temporary) await DeleteAgentChat(tab.id, hostId, target.id, deleteRemote);
      else await CloseAgentChat(tab.id, target.id);
      sessions.current.delete(target.id);
      if (target.id === chat.id) switchChat(clear ? undefined : others[0], false);
      else setOthers((prev) => prev.filter((c) => c.id !== target.id));
      return true;
    } catch (e) { dialogs.toast(errorText(e), 'error'); return false; }
    finally { setDeleting(false); }
  };
  const localCommand = (text: string, consume: boolean) => {
    const cmd = parseAgentCommand(text);
    if (!cmd) return false;
    if (cmd.error !== undefined) { setError(cmd.error); return true; }
    if (busy && ['/new', '/clear', '/history'].includes(cmd.name)) {
      setError('Wait for the current request or stop it before using this command.');
      return true;
    }
    const notice = (message: string) => setChat((c) => ({ ...c, draft: consume ? '' : c.draft, messages: [...c.messages, { role: 'notice', text: message }] }));
    const model = selectedModel || chat.model || 'CLI default';
    const lastReply = chat.model && chat.model !== model ? `\nLast reply · ${chat.model}` : '';
    switch (cmd.name) {
      case '/new': switchChat(undefined, true, false, consume); break;
      case '/history': if (consume) setDraft(''); setHistoryOpen(true); break;
      case '/clear': if (consume) setDraft(''); void remove(current, true); break;
      case '/help': notice(agentCommands.map(([name, description]) => name + '  ' + description).join('\n')); break;
      case '/status': notice(`${label} · ${remote ? 'Remote' : 'Local'} · ${model}${lastReply}\nContext · ${contextText}\nRead terminal · ${access.read}\nRun commands · ${access.commands}`); break;
      case '/context': notice(contextText); break;
      case '/model':
        if (cmd.arg) update({ [modelKey]: cmd.arg });
        notice(cmd.arg ? `Next request will use ${cmd.arg}.` : `Model · ${model}`);
        break;
      case '/compact':
        if (!chat.started && !busy) { setError('Send a message before compacting context.'); break; }
        return false;
    }
    return true;
  };
  const submit = (text: string, consume: boolean) => {
    if (!preferences || !text) return;
    setError('');
    if (localCommand(text, consume)) return;
    if (text.toLowerCase() !== '/compact' && !canSend) return;
    setChat((c) => ({ ...c, ...enqueueMessage(c, text, busy), draft: consume ? '' : c.draft }));
  };
  const stop = () => {
    setChat((c) => ({ ...c, paused: true }));
    if (turn.current) void StopAgentChat(turn.current).catch((e) => setError(errorText(e)));
  };

  // Dispatch from the latest render so continuation, permissions and model
  // reflect the preceding reply. Only one turn can own this pane at a time.
  const sendNext = async () => {
    if (!preferences || sending || turn.current || paused || !queue.length || deleting) return;
    const text = queue[0];
    const compact = text.toLowerCase() === '/compact';
    const question: Message = { role: compact ? 'notice' : 'user', text };
    const id = crypto.randomUUID();
    turn.current = id;
    sessions.current.add(chat.id);
    setSettingsOpen(false);
    setSending(true);
    setChat((c) => ({ ...c, queue: c.queue.slice(1), messages: [...c.messages, question] }));
    try {
      const reply = await AgentChat(new main.AgentRequest({
        tabId: tab.id, hostId: preferences.hostId, chatId: chat.id, turnId: id, provider,
        mode: current.mode, text: compact ? '/compact' : text, model: selectedModel,
        permissions: access, continue: chat.started, temporary: transient,
      }));
      if (turn.current !== id) return;
      if (reply.historyWarning) {
        setError(reply.historyWarning);
        setChat((c) => ({ ...c, paused: true }));
      }
      if (reply.stopped) {
        setChat((c) => ({ ...c, started: true, temporary: transient, paused: true, used: 0, limit: 0,
          messages: [...c.messages, { role: 'notice', text: 'Stopped. The agent may retain this message in context.' }],
        }));
        return;
      }
      setChat((c) => ({
        ...c, started: true, temporary: transient, used: reply.used, limit: reply.limit, model: reply.model,
        messages: [...c.messages, { role: compact ? 'notice' : 'assistant', text: reply.text }],
      }));
    } catch (e) {
      if (turn.current !== id) return;
      // A failed first request can leave a CLI alive with the previous
      // storage policy. Do not reuse it after changing the setting.
      if (!chat.started) {
        await CloseAgentChat(tab.id, chat.id).catch(() => {});
        sessions.current.delete(chat.id);
      }
      setChat((c) => ({ ...c, ...recoverMessage(c, text), messages: c.messages.filter((m) => m !== question) }));
      setError(errorText(e));
    } finally {
      if (turn.current === id) { turn.current = ''; setSending(false); }
      else void CloseAgentChat(tab.id, chat.id).catch(() => {});
    }
  };

  useEffect(() => { void sendNext(); }, [sending, queue, paused, deleting, preferences]);

  // Keep the conversation and pending turn, but unmount controls and their portals.
  if (!visible) return null;
  return (
    <aside className="card h-full flex flex-col min-h-0 overflow-y-auto" aria-label="Agent chat" inert={deleting} aria-busy={deleting}>
      <div className="px-3 py-3 space-y-3 border-b border-border">
        <div className="flex items-center gap-1">
          <div className="min-w-0 flex-1">
            <h2 className="font-semibold text-sm">{deleting ? 'Deleting chat…' : 'Agent'}</h2>
            <p className="text-2xs font-mono text-gray-400 truncate" title={tab.title}>{tab.profile?.username}@{tab.host}:{tab.profile?.port || 22}</p>
          </div>
          <button className="icon-btn aria-pressed:text-accent" title="Chat history" aria-pressed={historyOpen} disabled={busy || !preferences} onClick={() => setHistoryOpen(!historyOpen)}><History size={15} /></button>
          <button className="icon-btn" title="New chat" disabled={busy || !preferences} onClick={() => switchChat()}><MessageSquarePlus size={15} /></button>
          <button className="icon-btn" title="Close agent panel" onClick={onClose}><X size={15} /></button>
        </div>
        <div hidden={historyOpen} inert={busy || !preferences} className={busy || !preferences ? 'opacity-60' : ''}
          onKeyDown={(e) => {
            if (settingsOpen && e.key === 'Escape') {
              e.stopPropagation();
              setSettingsOpen(false);
              gear.current?.focus();
            }
          }}>
          <div className="flex items-center gap-2">
            <Select className="min-w-0 flex-1" value={provider} options={providers.map((p) => ({
              ...p, icon: <span className="text-gray-400" title={remote ? 'Remote' : 'Local'}><Location size={14} /></span>,
            }))} onChange={(v) => choose(v, current.mode)} />
            <button ref={gear} type="button" aria-label="Agent settings" title="Agent settings" aria-expanded={settingsOpen}
              className={`icon-btn w-9 h-9 rounded-lg ${settingsOpen ? 'bg-accent/15 text-accent' : ''}`}
              onClick={() => setSettingsOpen(!settingsOpen)}>
              <Settings size={16} />
            </button>
          </div>
          {settingsOpen && <div className="mt-3">
            <div role="group" aria-label="CLI location" className="flex mb-2 p-0.5 rounded-lg bg-black/30 border border-border">
              {modes.map(({ value, label, icon: Icon, title }) => (
                <button key={value} type="button" aria-pressed={preferences?.mode === value} title={title}
                  className="flex-1 flex items-center justify-center gap-1.5 h-7 rounded-md text-[12.5px] text-gray-400 hover:text-gray-200 aria-pressed:bg-white/10 aria-pressed:text-gray-100 focus-visible:ring-2 focus-visible:ring-accent"
                  onClick={() => choose(provider, value)}>
                  <Icon size={14} />{label}
                </button>
              ))}
            </div>
            {!temporary && <label className="flex items-center justify-between gap-2 py-2 mb-2 border-b border-border text-xs text-gray-300 cursor-pointer">
              {remote ? 'Save new chats on SSH host' : 'Encrypt and save new chats locally'}
              <Toggle checked={!preferences?.[storageKey]} onChange={(save) => update({ [storageKey]: !save })} />
            </label>}
            <MCPAccess compact value={access} onChange={(v) => update({ [accessKey]: v })} />
            {temporary && <p className="mt-2 text-2xs text-gray-400">Profile deleted. Changes apply to this chat only.</p>}
          </div>}
        </div>
      </div>
      {historyOpen ? <AgentHistory key={chat.id} tabId={tab.id} hostId={hostId} chats={[current, ...others]} select={switchChat} remove={remove} create={() => switchChat()} /> : <>
        <div className="flex-1 min-h-28 overflow-y-auto p-3 space-y-4 text-[12.5px] leading-relaxed select-text" aria-live="polite">
          {remote && !chat.started && !available && !probeError && <p className="flex gap-2 items-center text-gray-400">
            <Loader2 size={13} className="animate-spin" />Checking the SSH host for agents…
          </p>}
          {!ready && (available || (remote && probeError)) && <div className="space-y-2 text-gray-400">
            <p>{remote && probeError ? probeError : <>
              Install and sign in to {provider === 'codex' ? 'Codex CLI' : label} {remote
                ? 'on the SSH host. Make it available on the non-interactive SSH PATH.'
                : 'on this computer. Make it available on PATH, then restart Terminyxx.'}
            </>}</p>
            {available?.length ? <p>Available here: {providers.find((p) => available.includes(p.value))?.label}</p> : null}
            {remote && <button className="btn-secondary" onClick={() => setRetry((n) => n + 1)}><RefreshCw size={12} /> Check again</button>}
          </div>}
          {ready && !messages.length && <p className="text-gray-400">
            {remote ? `${label} receives your messages on the SSH host. ` : `${label} runs on this computer. `}
            {transient ? 'Temporary chat. Closing the panel clears this conversation.' : remote
              ? 'The CLI saves history on the server. Its files may contain unencrypted messages and tool output.'
              : 'Terminyxx encrypts chat history on this computer.'} Your provider may retain messages.
          </p>}
          {messages.map((m, i) => m.role === 'notice'
            ? <div key={i} className="text-xs text-gray-400 whitespace-pre-wrap break-words border-l-2 border-border-strong pl-2">{m.text}</div>
            : <div key={i}>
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
        <AgentComposer key={chat.id} chat={chat} tabId={tab.id} hostId={hostId} provider={provider} mode={current.mode} selectedModel={selectedModel}
          busy={busy} canSend={canSend} access={access} setDraft={setDraft} submit={submit} stop={stop}>
          {queue.length > 0 && <section aria-label="Message queue" className="mb-2 rounded-lg border border-border bg-black/20 text-xs">
            <div className="flex items-center justify-between gap-2 px-2 py-1 text-2xs text-gray-400">
              <span>{paused ? 'Queue paused' : 'Queued'} ({queue.length})</span>
              {paused && !sending && <button className="text-accent hover:underline" disabled={!ready || !hasTools(access)}
                onClick={() => { setError(''); setChat((c) => ({ ...c, paused: false })); }}>Resume</button>}
            </div>
            <ol className="max-h-24 overflow-y-auto">
              {queue.map((text, i) => <li key={i} className="flex items-center gap-2 pl-2 pr-1 border-t border-border">
                <span className="text-2xs text-gray-500">{i + 1}</span>
                <span className="flex-1 truncate text-gray-300" dir="auto" title={text}>{text}</span>
                <button className="icon-btn shrink-0" title="Remove from queue" aria-label={`Remove queued message ${i + 1}`}
                  onClick={() => setChat((c) => ({ ...c, queue: c.queue.filter((_, n) => n !== i) }))}><X size={12} /></button>
              </li>)}
            </ol>
          </section>}
        </AgentComposer>
      </>}
    </aside>
  );
}
