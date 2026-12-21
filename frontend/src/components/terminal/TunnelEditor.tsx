import { useEffect, useState } from 'react';
import { Plus, X } from 'lucide-react';
import { Select } from '../ui/Select';
import { useDialogs } from '../ui/Dialogs';
import type { SavedTunnel, SSHProfile } from '../../types';
import { ListSSHProfiles } from '../../../wailsjs/go/main/App';

const KINDS = [
  { value: 'local', label: 'Access a remote service (-L)' },
  { value: 'remote', label: 'Share a local service (-R)' },
  { value: 'dynamic', label: 'SOCKS proxy (-D)' },
];

const endpointFields = 'grid min-w-0 grid-cols-[minmax(0,1fr)_5.5rem] gap-x-2 gap-y-1';
const endpointInput = 'input-field h-7 min-w-0 px-2 font-mono';

function bindDefault(kind: string) {
  return kind === 'remote' ? 'localhost' : '127.0.0.1';
}

function endpointAddress(host: string, port: number | string) {
  const address = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host;
  return `${address}:${port}`;
}

export function describeTunnel(t: Pick<SavedTunnel, 'kind' | 'bindHost' | 'bindPort' | 'destHost' | 'destPort'>, listenAddr?: string): string {
  const bind = listenAddr || endpointAddress(t.bindHost || bindDefault(t.kind), t.bindPort || 'auto');
  if (t.kind === 'dynamic') return `SOCKS5 on this computer at ${bind}`;
  const remote = t.kind === 'remote';
  const listenSide = remote ? 'SSH server' : 'This computer';
  const targetSide = remote ? 'this computer' : 'the SSH server';
  return `${listenSide} ${bind} → ${endpointAddress(t.destHost, t.destPort)} (from ${targetSide})`;
}

/** Jump host picker (ProxyJump). Fetches saved SSH hosts itself. */
export function JumpHostSelect({ value, selfId, onChange }: { value: string; selfId?: string; onChange: (id: string) => void }) {
  const [hosts, setHosts] = useState<SSHProfile[]>([]);
  useEffect(() => {
    ListSSHProfiles()
      .then((l) => setHosts((l ?? []) as SSHProfile[]))
      .catch(() => setHosts([]));
  }, []);
  const options = [
    { value: '', label: 'None (direct connection)' },
    ...hosts.filter((h) => h.id !== selfId).map((h) => ({ value: h.id, label: `${h.name} (${h.username}@${h.host})` })),
  ];
  return <Select value={value} options={options} onChange={onChange} />;
}

export function TunnelEditor({ tunnels, onChange }: { tunnels: SavedTunnel[]; onChange: (t: SavedTunnel[]) => void }) {
  const dialogs = useDialogs();
  const update = (id: string, patch: Partial<SavedTunnel>) => onChange(tunnels.map((t) => (t.id === id ? { ...t, ...patch } : t)));
  const changeForward = (id: string, patch: Partial<SavedTunnel>) => update(id, { ...patch, allowNetwork: false });
  const approveNetwork = async (t: SavedTunnel) => {
    const description = t.kind === 'dynamic' ? 'The SOCKS proxy requires no authentication.' : 'The tunnel accepts connections without its own login.';
    if (await dialogs.confirm({
      title: 'Allow network access to this tunnel?',
      message: `${describeTunnel(t)}. Other devices that can reach the listening address may use the tunnel. ${description}`,
      confirmLabel: 'Allow network access',
      focusCancel: true,
    })) {
      update(t.id, { allowNetwork: true });
    }
  };
  const add = () =>
    onChange([...tunnels, { id: crypto.randomUUID(), kind: 'local', bindHost: '', bindPort: 8080, destHost: 'localhost', destPort: 80, autoStart: false }]);

  return (
    <div className="space-y-2">
      {tunnels.map((t) => (
        <div key={t.id} className="space-y-2 rounded-lg bg-white/[0.03] p-2">
          <div className="flex items-center gap-2">
            <Select className="min-w-0 flex-1" value={t.kind} options={KINDS} onChange={(kind) => changeForward(t.id, { kind })} />
            <button type="button" className="icon-btn shrink-0" aria-label="Remove tunnel" onClick={() => onChange(tunnels.filter((x) => x.id !== t.id))}>
              <X size={13} />
            </button>
          </div>
          <fieldset className={endpointFields}>
            <legend className="mb-1 text-xs font-medium text-gray-300">
              {t.kind === 'remote' ? 'Listen on the SSH server' : 'Listen on this computer'}
            </legend>
            <input
              className={endpointInput}
              placeholder={bindDefault(t.kind)}
              value={t.bindHost}
              onChange={(e) => changeForward(t.id, { bindHost: e.target.value })}
              aria-label="Bind address"
              spellCheck={false}
            />
            <input
              className={endpointInput}
              type="number"
              min={t.kind === 'remote' ? 1 : 0}
              max={65535}
              placeholder={t.kind === 'remote' ? 'Port' : 'Auto'}
              value={t.bindPort || ''}
              onChange={(e) => changeForward(t.id, { bindPort: Number(e.target.value) || 0 })}
              aria-label="Listen port"
            />
          </fieldset>
          {t.kind !== 'dynamic' && (
            <fieldset className={endpointFields}>
              <legend className="mb-1 text-xs font-medium text-gray-300">
                {t.kind === 'remote' ? 'Target as seen from this computer' : 'Target as seen from the SSH server'}
              </legend>
              <input
                className={endpointInput}
                placeholder="Host"
                value={t.destHost}
                onChange={(e) => changeForward(t.id, { destHost: e.target.value })}
                aria-label="Destination host"
                spellCheck={false}
              />
              <input
                className={endpointInput}
                type="number"
                min={1}
                max={65535}
                placeholder="Port"
                value={t.destPort || ''}
                onChange={(e) => changeForward(t.id, { destPort: Number(e.target.value) || 0 })}
                aria-label="Destination port"
              />
            </fieldset>
          )}
          <label className="flex cursor-pointer select-none items-center gap-1.5 text-2xs text-gray-400">
            <input type="checkbox" checked={t.autoStart} onChange={(e) => update(t.id, { autoStart: e.target.checked })} />
            Start with host
          </label>
          {t.bindHost.trim() && !['localhost', '127.0.0.1', '::1'].includes(t.bindHost.trim().toLowerCase()) && (
            <label className="flex items-center gap-1.5 text-2xs text-amber-300">
              <input
                type="checkbox"
                checked={!!t.allowNetwork}
                onChange={(e) => e.target.checked ? void approveNetwork(t) : update(t.id, { allowNetwork: false })}
              />
              Allow network access for this bind address
            </label>
          )}
        </div>
      ))}
      <button type="button" className="btn-ghost h-7 px-2.5 text-2xs inline-flex items-center gap-1" onClick={add}>
        <Plus size={12} /> Add tunnel
      </button>
    </div>
  );
}
