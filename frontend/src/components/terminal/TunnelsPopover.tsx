import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import { ArrowRightLeft, Play, Plus, Save, Square } from 'lucide-react';
import type { SSHProfile, TerminalTab } from '../../types';
import { ListTunnels, SaveSSHTunnel, StartTunnel, StopTunnel } from '../../../wailsjs/go/main/App';
import type { connection } from '../../../wailsjs/go/models';
import { errorText } from '../ui/Dialogs';
import { describeTunnel } from './TunnelEditor';

interface TunnelsPopoverProps {
  tab: TerminalTab;
  savedProfile?: SSHProfile;
  onSaved: () => Promise<void>;
}

export function TunnelsPopover({ tab, savedProfile, onSaved }: TunnelsPopoverProps) {
  const [open, setOpen] = useState(false);
  const [live, setLive] = useState<connection.TunnelInfo[]>([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const refreshId = useRef(0);
  const saved = (savedProfile ?? tab.profile)?.tunnels ?? [];

  const refresh = useCallback(async () => {
    const request = ++refreshId.current;
    const tunnels = await ListTunnels(tab.id).catch(() => undefined);
    if (request === refreshId.current && tunnels !== undefined) setLive(tunnels ?? []);
  }, [tab.id]);

  useEffect(() => {
    void refresh();
    const timer = setInterval(refresh, open ? 1500 : 5000);
    return () => clearInterval(timer);
  }, [refresh, open]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener('mousedown', onDown, true); // capture: the title bar stops mousedown from bubbling
    return () => document.removeEventListener('mousedown', onDown, true);
  }, [open]);

  const run = async (action: () => Promise<unknown>) => {
    setError('');
    setBusy(true);
    try {
      await action();
    } catch (e) {
      setError(errorText(e));
    } finally {
      await refresh();
      setBusy(false);
    }
  };

  const start = ({ id, kind, bindHost, bindPort, destHost, destPort, allowNetwork = false }: Omit<connection.TunnelSpec, 'allowNetwork'> & { allowNetwork?: boolean }) =>
    StartTunnel(tab.id, { id, kind, bindHost, bindPort, destHost, destPort, allowNetwork });

  const save = async (id: string) => {
    if (!savedProfile) return;
    try {
      await SaveSSHTunnel(savedProfile.id, tab.id, id);
    } catch (e) {
      throw new Error(`Could not save tunnel: ${errorText(e)}`);
    }
    await onSaved();
  };

  const addLocal = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = event.currentTarget;
    const fields = new FormData(form);
    void run(async () => {
      const tunnel = await start({
        id: crypto.randomUUID(),
        kind: 'local',
        bindHost: '127.0.0.1',
        bindPort: Number(fields.get('localPort')),
        destHost: String(fields.get('remoteHost')).trim(),
        destPort: Number(fields.get('remotePort')),
      });
      form.reset();
      if (fields.has('saveToProfile')) await save(tunnel.id);
    });
  };

  const liveIds = new Set(live.map((l) => l.id));
  const savedIds = new Set(saved.map((s) => s.id));
  const idle = saved.filter((s) => !liveIds.has(s.id));

  return (
    <div ref={rootRef} className="relative flex-shrink-0">
      <button
        className={`flex items-center gap-1 h-5 px-2 rounded-md transition-colors ${live.length ? 'bg-accent/15 text-accent' : 'hover:bg-white/[0.06] hover:text-gray-300'}`}
        onClick={() => setOpen((v) => !v)}
        title="Port forwarding"
        aria-expanded={open}
      >
        <ArrowRightLeft size={11} /> {live.length > 0 ? `${live.length} tunnel${live.length > 1 ? 's' : ''}` : 'Tunnels'}
      </button>
      {open && (
        <div className="absolute bottom-7 right-0 z-50 max-h-[calc(100dvh-3.5rem)] w-[360px] space-y-1 overflow-y-auto rounded-xl border border-border bg-surface-raised p-2 shadow-xl">
          {live.map((l) => (
            <div key={l.id} className="flex min-h-8 items-center gap-2 rounded-lg px-2 py-1 hover:bg-white/[0.04]">
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 flex-shrink-0" />
              <span className="min-w-0 flex-1 select-text break-words text-2xs text-gray-300">
                {describeTunnel(l, l.listenAddr)}
              </span>
              <span className="shrink-0 text-2xs text-gray-600 tabular-nums">{l.active} active</span>
              {savedIds.has(l.id) ? (
                <span className="text-2xs text-gray-400">Saved</span>
              ) : savedProfile && (
                <button type="button" className="text-gray-400 hover:text-accent disabled:opacity-50" disabled={busy} onClick={() => void run(() => save(l.id))} aria-label="Save tunnel to this host" title="Save tunnel to this host">
                  <Save size={12} />
                </button>
              )}
              <button className="text-gray-500 hover:text-red-300 disabled:opacity-50" disabled={busy} onClick={() => void run(() => StopTunnel(tab.id, l.id))} aria-label="Stop tunnel" title="Stop tunnel">
                <Square size={11} />
              </button>
            </div>
          ))}
          {idle.map((s) => (
            <div key={s.id} className="flex min-h-8 items-center gap-2 rounded-lg px-2 py-1 hover:bg-white/[0.04]">
              <span className="w-1.5 h-1.5 rounded-full bg-gray-600 flex-shrink-0" />
              <span className="min-w-0 flex-1 select-text break-words text-2xs text-gray-400">{describeTunnel(s)}</span>
              <button className="text-gray-500 hover:text-emerald-300 disabled:opacity-50" disabled={busy} onClick={() => void run(() => start(s))} aria-label="Start saved tunnel" title="Start saved tunnel">
                <Play size={11} />
              </button>
            </div>
          ))}
          <form onSubmit={addLocal} className="space-y-2 px-2 py-1">
            <p className="text-xs font-medium text-gray-200">Access a remote service</p>
            <p className="text-2xs text-gray-400">Connect to 127.0.0.1 on this computer to reach the target through SSH.</p>
            <fieldset disabled={busy} className="grid grid-cols-[5.5rem_minmax(0,1fr)_5.5rem] gap-2">
              <label className="space-y-1">
                <span>Listen port</span>
                <input className="input-field h-7 px-2 font-mono text-xs" name="localPort" type="number" min={1} max={65535} placeholder="Auto" />
              </label>
              <label className="space-y-1">
                <span>Target host</span>
                <input className="input-field h-7 px-2 font-mono text-xs" name="remoteHost" defaultValue="127.0.0.1" required spellCheck={false} />
              </label>
              <label className="space-y-1">
                <span>Target port</span>
                <input className="input-field h-7 px-2 font-mono text-xs" name="remotePort" type="number" min={1} max={65535} required />
              </label>
            </fieldset>
            {error && <p role="alert" className="break-words text-red-300">{error}</p>}
            <div className="flex items-center justify-between gap-2">
              {savedProfile ? (
                <label className="flex cursor-pointer items-center gap-1.5 text-gray-300">
                  <input type="checkbox" name="saveToProfile" className="accent-accent" disabled={busy} />
                  Save to this host
                </label>
              ) : (
                <span>Ends when this session disconnects.</span>
              )}
              <button type="submit" disabled={busy} className="btn-primary h-7 shrink-0 px-2.5 text-2xs">
                <Plus size={12} /> Start tunnel
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
