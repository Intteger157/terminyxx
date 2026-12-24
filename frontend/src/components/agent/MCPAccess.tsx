import { useEffect, useRef, useState } from 'react';
import { ShieldCheck } from 'lucide-react';
import { EventsOn } from '../../../wailsjs/runtime/runtime';
import { AnswerMCP } from '../../../wailsjs/go/main/App';
import { interactiveScreen, snapshot } from '../../lib/mcp';
import type { Access } from '../../lib/mcp';
import { Modal, useDialogs } from '../ui/Dialogs';
import { Select } from '../ui/Select';
import { Toggle } from '../settings/SettingsDialog';

const ask = [{ value: 'off', label: 'Off' }, { value: 'ask', label: 'Ask every time' }];

export function MCPAccess({ value, onChange, compact = false }: { value: Access; onChange: (access: Access) => void; compact?: boolean }) {
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2 text-xs text-gray-300">
        Read terminal
        <Select className="w-40" value={value.read} options={[...ask, { value: 'allow', label: 'Allow' }]} onChange={(read) => onChange({ ...value, read })} />
      </div>
      <div className="flex items-center justify-between gap-2 text-xs text-gray-300">
        Run commands
        <Select className="w-40" value={value.commands} options={[...ask, { value: 'allow', label: 'Allow all' }]} onChange={(commands) => onChange({ ...value, commands })} />
      </div>
      <label className="flex items-center justify-between gap-2 py-1 text-xs text-gray-300 cursor-pointer">
        Show commands and output in terminal
        <Toggle checked={value.showCommands} onChange={(showCommands) => onChange({ ...value, showCommands })} />
      </label>
      {!compact && value.read === 'allow' && <p className="text-2xs text-amber-300">Up to 200 recent rows, including scrollback, may be shared without asking. Masking can miss secrets.</p>}
      {!compact && value.commands === 'allow' && <p className="text-2xs text-amber-300">Commands run with your SSH privileges without asking. They can change files and return data even when terminal reads are off.</p>}
    </div>
  );
}

type Request = { id: string; tabId: string; generation: number; source: string; target: string; lines: number; command: string; auto: boolean; interactive: boolean };
type Review = Request & { text: string };

export function MCPApproval({ activeTabId }: { activeTabId: string | null }) {
  const active = useRef(activeTabId);
  active.current = activeTabId;
  const [reviews, setReviews] = useState<Review[]>([]);
  const review = reviews[0];
  const remove = (id: string) => setReviews((items) => items.filter((r) => r.id !== id));
  const deny = useRef<HTMLButtonElement>(null);
  const dialogs = useDialogs();
  const respond = (r: Request, allow: boolean, text: string) => {
    if (allow && r.interactive) {
      const term = interactiveScreen(r.tabId, r.generation);
      if (!term) {
        dialogs.toast('Terminal unavailable or in full-screen mode. Return to the shell prompt and try again.', 'error');
        return AnswerMCP(r.id, false, '');
      }
      term.scrollToBottom();
      if (r.tabId === active.current && (r.source === 'codex' || r.source === 'claude')) term.focus();
    }
    return AnswerMCP(r.id, allow, allow ? text : '');
  };
  useEffect(() => {
    const off = EventsOn('mcp:request', (r: Request) => {
      const text = r.command ? '' : snapshot(r.tabId, r.generation, r.lines);
      if (text === null || (r.auto && (!r.command || r.interactive))) {
        void respond(r, text !== null, text ?? '').catch(() => {});
        return;
      }
      setReviews((items) => [...items, { ...r, text }]);
    });
    const dismiss = EventsOn('mcp:dismiss', remove);
    return () => { off(); dismiss(); };
  }, []);
  useEffect(() => { if (review) deny.current?.focus(); }, [review]);
  if (!review) return null;
  const answer = (ok: boolean) => {
    remove(review.id);
    void respond(review, ok, review.text).catch(() => dialogs.toast('This MCP request has expired.', 'error'));
  };
  return (
    <Modal key={review.id} title={review.interactive ? 'Run in the main terminal?' : review.command ? 'Run this SSH command?' : 'Share terminal output?'} icon={<ShieldCheck size={18} className="text-amber-300" />}
      width="max-w-xl" onClose={() => answer(false)}>
      <div className="px-5 pb-5 space-y-3">
        <p className="text-xs text-gray-400">{review.source} · <bdi className="font-mono text-gray-200 break-all">{review.target}</bdi>
          {review.tabId !== activeTabId && <span className="text-amber-300"> · Background pane</span>}
        </p>
        <pre dir="ltr" className="select-text whitespace-pre-wrap break-all max-h-[42vh] overflow-y-auto p-3 bg-app rounded-lg text-xs leading-relaxed">{review.command || review.text || '(empty)'}</pre>
        <p className="text-xs text-gray-400">{review.interactive
          ? 'Sends this line and Enter to the terminal shown above. Make sure its shell is at an empty prompt.'
          : review.command
          ? 'Runs with your privileges in a separate shell. The client receives the output and exit code, even when terminal reads are off.'
          : 'Check for sensitive data before sharing. Terminyxx masks recognized secrets.'}</p>
        <div className="flex justify-end gap-2">
          <button ref={deny} className="btn-secondary" onClick={() => answer(false)}>Deny</button>
          <button className={review.command ? 'btn-danger' : 'btn-primary'} onClick={() => answer(true)}>{review.command ? 'Run once' : 'Share once'}</button>
        </div>
      </div>
    </Modal>
  );
}
