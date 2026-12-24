import { useState } from 'react';
import { Copy, KeyRound, Plug, SquareTerminal, Unplug } from 'lucide-react';
import { GenerateMCPToken, StartMCP, StopMCP } from '../../../wailsjs/go/main/App';
import type { main } from '../../../wailsjs/go/models';
import { claudeMCPCommand, clientConfig, defaultAccess, hasTools } from '../../lib/mcp';
import { copyText } from '../../lib/clipboard';
import { errorText, useDialogs } from '../ui/Dialogs';
import { MCPAccess } from '../agent/MCPAccess';
import { Section, Segmented } from './SettingsDialog';
import type { TerminalTab } from '../../types';

export type MCPProps = { tab: TerminalTab | null; status: main.MCPStatus | null; refresh: () => void };

export function MCPSection({ tab, status, refresh }: MCPProps) {
  const [access, setAccess] = useState(defaultAccess);
  const [port, setPort] = useState('47727');
  const [client, setClient] = useState('codex');
  const [busy, setBusy] = useState(false);
  const dialogs = useDialogs();
  const running = !!status?.url;
  const validPort = /^\d+$/.test(port) && Number(port) >= 1024 && Number(port) <= 65535;
  const url = status?.url || `http://127.0.0.1:${Number(port)}/mcp`;
  const config = clientConfig(client, url);
  const command = client === 'claude' ? claudeMCPCommand(url) : null;
  const copy = async (text: string, label: string) => {
    if (await copyText(text)) dialogs.toast(`${label} copied`);
    else dialogs.toast('Could not copy to the clipboard.', 'error');
  };
  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    try { await fn(); } catch (e) { dialogs.toast(errorText(e), 'error'); }
    finally { refresh(); setBusy(false); }
  };
  const generate = async () => {
    if (status?.configured && !(await dialogs.confirm({
      title: 'Replace MCP token?', message: 'Existing clients will need the new token.', confirmLabel: 'Replace token', focusCancel: true, danger: true,
    }))) return;
    const seconds = await GenerateMCPToken();
    dialogs.toast('Token copied. Save it now.' + (seconds ? ` Clipboard clears in ${seconds}s.` : ''), 'success');
  };

  return (
    <div className="space-y-5">
      <Section title="External MCP access" action={running && <button className="btn-secondary" disabled={busy} onClick={() => void run(StopMCP)}><Unplug size={13} /> Stop sharing</button>}>
        {running ? (
          <div className="space-y-2 text-xs">
            <p className="text-emerald-300 break-all">Sharing {status.target}</p>
            <p className="text-gray-400 font-mono">{status.url}</p>
            <p className="text-gray-400">Read terminal · {status.permissions.read} &nbsp; / &nbsp; Run commands · {status.permissions.commands === 'allow'
              ? <span className="text-amber-300">Allow all</span> : status.permissions.commands}</p>
            {status.permissions.showCommands && status.permissions.commands !== 'off' && <p className="text-gray-400">Commands and output appear in the terminal.</p>}
            <p className="text-gray-500">Stop sharing to change permissions. Locking Terminyxx or disconnecting stops the server.</p>
          </div>
        ) : (
          <div className="space-y-3">
            <p className="text-xs text-gray-400 leading-relaxed">Share one SSH terminal with clients on this computer. For the built-in chat, use Agent in the terminal status bar. It works with external access off.</p>
            <div className="flex items-center justify-between gap-3 text-xs">
              {tab ? <bdi className="font-mono break-all">{tab.profile?.username}@{tab.host}:{tab.profile?.port || 22}</bdi> : <span className="text-amber-300">Select a connected SSH terminal to start sharing.</span>}
              <label className="flex gap-2 items-center text-gray-400">Port<input className="input-field !w-24" type="number" min={1024} max={65535} value={port} onChange={(e) => setPort(e.target.value)} /></label>
            </div>
            <MCPAccess value={access} onChange={setAccess} />
            <div className="flex gap-2 pt-1">
              <button className="btn-primary" disabled={busy || !tab || !status?.configured || !validPort || !hasTools(access)}
                onClick={() => tab && void run(async () => {
                  await StartMCP(tab.id, Number(port), access);
                  if (access.commands === 'allow') setAccess({ ...access, commands: 'off' });
                })}><Plug size={13} /> Start sharing</button>
              <button className="btn-secondary" disabled={busy || !status} onClick={() => void run(generate)}><KeyRound size={13} />{status?.configured ? 'Replace and copy token' : 'Generate and copy token'}</button>
            </div>
          </div>
        )}
      </Section>
      <Section title="Client setup" action={
        <Segmented value={client} options={[{ value: 'codex', label: 'Codex' }, { value: 'claude', label: 'Claude Code' }]} onChange={setClient} />
      }>
        <p className="text-xs leading-relaxed text-gray-400 mb-2">
          Save the token as <code className="text-gray-200 select-text">TERMINYXX_MCP_TOKEN</code> in the client environment. Only its hash is stored here.
          {' '}Start sharing before connecting the client.
        </p>
        {(validPort || running) && <div className="space-y-2">
          {command && <div className="flex items-center gap-3">
            <button type="button" className="btn-secondary shrink-0" title={command} onClick={() => void copy(command, 'Command')}>
              <SquareTerminal size={14} /> Copy command
            </button>
            <p className="text-xs text-gray-400">Run in PowerShell, Bash or Zsh to add Terminyxx to all Claude Code projects.</p>
          </div>}
          <p className="text-xs text-gray-400">
            {command ? 'Or merge this JSON into ' : 'Merge this into '}
            <code className="select-text text-gray-200">{client === 'claude' ? '~/.claude.json' : '~/.codex/config.toml'}</code>.
          </p>
          <div className="relative">
            <pre className="rounded-lg bg-app text-xs text-gray-300 p-3 pr-10 whitespace-pre-wrap break-all select-text">{config}</pre>
            <button title="Copy configuration" aria-label="Copy configuration" className="icon-btn absolute top-2 right-2" onClick={() => void copy(config, 'Configuration')}><Copy size={14} /></button>
          </div>
        </div>}
      </Section>
    </div>
  );
}
