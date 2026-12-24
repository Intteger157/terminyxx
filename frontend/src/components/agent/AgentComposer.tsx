import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent, ReactNode } from 'react';
import { ArrowUp, Check, ChevronDown, Loader2, RefreshCw, Square, X } from 'lucide-react';
import { ListAgentModels } from '../../../wailsjs/go/main/App';
import type { mcpbridge } from '../../../wailsjs/go/models';
import { agentCommands, contextUsage, filterModels, hasTools, parseAgentCommand } from '../../lib/mcp';
import type { Access } from '../../lib/mcp';
import type { Chat } from './AgentHistory';

type Props = {
  chat: Chat;
  tabId: string;
  hostId?: string;
  provider: string;
  mode: string;
  selectedModel: string;
  busy: boolean;
  canSend: boolean;
  access: Access;
  setDraft: (value: string) => void;
  submit: (text: string, consume: boolean) => void;
  stop: () => void;
  children: ReactNode;
};

type Menu = 'commands' | 'context' | 'model';

export function AgentComposer({ chat, tabId, hostId, provider, mode, selectedModel, busy, canSend, access, setDraft, submit, stop, children }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const [menu, setMenu] = useState<Menu>();
  const [typed, setTyped] = useState(false);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(-1);
  const [models, setModels] = useState<mcpbridge.ModelChoice[]>();
  const [failed, setFailed] = useState(false);
  const { draft, queue } = chat;
  const usage = contextUsage(chat);
  const model = selectedModel || chat.model;
  const modelLabel = provider === 'claude' && /^[a-z]+$/.test(model) ? model[0].toUpperCase() + model.slice(1) : model;
  const commands = agentCommands.filter(([name]) => name.startsWith(query.toLowerCase()));
  const choices = filterModels(models ?? [], query);
  const options = menu === 'model' ? choices.map((m) => '/model ' + m.id)
    : menu === 'commands' ? commands.map(([name]) => name) : [];
  const showModels = menu === 'model';
  const manual = !!query.trim() && !parseAgentCommand('/model ' + query.trim())?.error;
  const highlighted = active < 0 && showModels && query.trim() ? 0 : active;

  // Cache only for this mounted chat. The picker never sends draft text.
  useEffect(() => {
    if (!showModels || !hostId || models) return;
    let live = true;
    ListAgentModels(tabId, hostId, provider, mode).then((list) => {
      if (live) setModels(list ?? []);
    }).catch(() => {
      if (live) { setFailed(true); setModels([]); }
    });
    return () => { live = false; };
  }, [showModels, tabId, hostId, provider, mode, models]);
  useEffect(() => {
    if (!menu) return;
    const dismiss = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) setMenu(undefined);
    };
    document.addEventListener('pointerdown', dismiss);
    return () => document.removeEventListener('pointerdown', dismiss);
  }, [menu]);
  useEffect(() => {
    if (active >= 0) box.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [active]);

  const open = (next?: Menu, fromDraft = false, filter = '') => {
    setMenu(next);
    setTyped(fromDraft);
    setQuery(filter);
    setActive(-1);
  };
  const toggle = (next: Menu) => open(menu === next ? undefined : next);
  const edit = (value: string) => {
    setDraft(value);
    const text = value.trimStart();
    const modelCommand = /^\/model(?:\s+(.*))?$/i.exec(text);
    if (modelCommand) open('model', true, modelCommand[1] ?? '');
    else if (/^\/[a-z]*$/i.test(text)) open('commands', true, text);
    else open();
  };
  const run = (command: string, consume: boolean) => {
    if (command.toLowerCase() === '/model') {
      if (consume) setDraft('');
      open('model');
      return;
    }
    open();
    submit(command, consume);
    input.current?.focus();
  };
  const send = () => {
    if (typed && menu && options[active]) return run(options[active], true);
    if (typed && showModels && query.trim()) {
      if (choices.length) return run(options[0], true);
      if (!models) return;
    }
    if (typed && menu === 'commands' && commands.length === 1) return run(options[0], true);
    if (canSend) run(draft.trim(), true);
  };
  const keys = (e: KeyboardEvent<HTMLTextAreaElement | HTMLInputElement>) => {
    if (e.nativeEvent.isComposing || e.shiftKey) return;
    const search = e.currentTarget !== input.current;
    if ((typed || search) && options.length && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      const last = options.length - 1;
      setActive(e.key === 'ArrowDown' ? (highlighted + 1) % options.length : highlighted <= 0 ? last : highlighted - 1);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (!search) send();
      else if (options.length) run(options[Math.max(0, active)], false);
      else if (models && manual) run('/model ' + query.trim(), false);
    }
  };
  const row = 'w-full rounded-md text-left flex items-center gap-2 px-2 py-1.5 hover:bg-white/5 data-[active=true]:bg-accent/20';
  const tool = 'flex items-center gap-1 hover:text-gray-100 aria-expanded:text-accent';

  return (
    <div ref={box} className="p-3 pt-1" onKeyDown={(e) => {
      if (e.key === 'Escape' && menu) { e.stopPropagation(); open(); input.current?.focus(); }
    }}>
      {children}
      <div className="relative">
        {menu && <section aria-label={showModels ? 'Model picker' : menu === 'context' ? 'Context window' : 'Commands'}
          className="absolute z-10 inset-x-0 bottom-full mb-2 flex flex-col max-h-[min(17rem,45vh)] overflow-auto rounded-lg bg-surface-raised border border-border shadow-xl text-xs">
          <div className="flex items-center justify-between pl-3 pr-1 border-b border-border">
            <span className="font-medium">{showModels ? 'Choose a model' : menu === 'context' ? 'Context window' : 'Commands'}</span>
            <div className="flex">
              {showModels && <button className="icon-btn" title="Refresh models" disabled={!models}
                onClick={() => { setActive(-1); setModels(undefined); setFailed(false); }}><RefreshCw size={12} /></button>}
              <button className="icon-btn" aria-label="Close menu" onClick={() => { open(); input.current?.focus(); }}><X size={13} /></button>
            </div>
          </div>
          {menu === 'context' && <div className="p-3 space-y-2">
            <p>{usage ? `${usage.percent}% · ${usage.label}` : 'Token usage is unavailable until the CLI reports it after a reply.'}</p>
            <p className="text-gray-400 break-words">Model · {model || 'CLI default'}</p>
            {chat.model && model !== chat.model && <p className="text-gray-400 break-words">Last reply · {chat.model}</p>}
            {chat.started && <button className="btn-secondary" onClick={() => run('/compact', false)}>{busy ? 'Queue compaction' : 'Compact context'}</button>}
          </div>}
          {menu === 'commands' && <div className="max-h-60 overflow-y-auto p-1">
            {commands.map(([name, description], i) => <button key={name} data-active={active === i} className={row}
              onClick={() => run(name, typed)}>
              <span className="font-mono text-gray-200">{name}</span><span className="text-2xs text-gray-400">{description}</span>
            </button>)}
            {!commands.length && <p className="p-2 text-gray-400">No matching commands.</p>}
          </div>}
          {showModels && <>
            {!typed && <div className="px-2 pt-2"><input autoFocus aria-label="Search models" className="input-field !h-8 text-xs"
              placeholder="Search or enter a model ID" value={query} onChange={(e) => { setQuery(e.target.value); setActive(-1); }} onKeyDown={keys} /></div>}
            <div className="max-h-48 overflow-y-auto p-1">
              {!models && <p className="p-2 flex gap-2 items-center text-gray-400"><Loader2 size={12} className="animate-spin" />Loading models…</p>}
              {models && !choices.length && <p className="p-2 text-gray-400">{failed ? 'Could not load models. Retry or enter a model ID.' : 'No matches. Enter a model ID to use it directly.'}</p>}
              {choices.map((m, i) => <button key={m.id} title={m.id} data-active={highlighted === i} aria-pressed={model === m.id || (!model && m.isDefault)}
                className={row} onClick={() => run('/model ' + m.id, typed)}>
                <span className="flex-1 truncate">{m.name}</span>
                {m.isDefault && <span className="text-2xs text-gray-400">Default</span>}
                {(model === m.id || (!model && m.isDefault)) && <Check size={13} className="text-accent" />}
              </button>)}
              {manual && !choices.length && <button className={row} onClick={() => run('/model ' + query.trim(), typed)}>
                <span className="truncate">Use {query.trim()}</span>
              </button>}
            </div>
          </>}
        </section>}
        <div className="flex items-center gap-2 text-2xs text-gray-400 mb-2">
          <button className={tool + ' shrink-0'} aria-expanded={menu === 'context'} title={usage?.label ?? 'Context usage'} onClick={() => toggle('context')}>
            Context {usage ? usage.percent + '%' : '—'}
            {usage && <span role="meter" aria-label="Context used" aria-valuenow={usage.percent} aria-valuemin={0} aria-valuemax={100} aria-valuetext={usage.label}
              className="w-5 h-1 rounded-full overflow-hidden bg-surface-overlay">
              <span className={`block h-full rounded-full ${usage.percent >= 85 ? 'bg-amber-400' : 'bg-accent'}`} style={{ width: usage.percent + '%' }} />
            </span>}
          </button>
          <button className={tool + ' min-w-0 flex-1 justify-center'} aria-label="Choose model" title={model || 'Choose model'}
            disabled={!hostId} aria-expanded={showModels} onClick={() => toggle('model')}>
            <span className="truncate">{modelLabel || 'Model'}</span><ChevronDown size={11} className="shrink-0" />
          </button>
          <button className={tool + ' font-mono shrink-0'} aria-expanded={menu === 'commands'} onClick={() => toggle('commands')}>/ commands</button>
        </div>
      </div>
      <textarea ref={input} aria-label="Message" value={draft} maxLength={8192} disabled={!hostId} className="input-field !h-20 py-2 resize-none"
        placeholder={busy ? 'Queue a follow-up…' : 'Ask about this terminal…'} onChange={(e) => edit(e.target.value)} onKeyDown={keys} />
      <div className="mt-1 flex justify-between items-center text-2xs text-gray-500">
        {access.commands === 'allow' ? <span className="text-amber-300">Commands run without asking</span>
          : hasTools(access) ? 'Shift+Enter for a new line' : 'Enable a tool in Agent settings'}
        <div className="flex items-center gap-1 shrink-0">
          {busy && <button className="btn-secondary" onClick={stop}><Square size={12} /> Stop</button>}
          <button className="btn-primary" disabled={!canSend} onClick={send}><ArrowUp size={14} /> {busy || queue.length ? 'Queue' : 'Send'}</button>
        </div>
      </div>
    </div>
  );
}
