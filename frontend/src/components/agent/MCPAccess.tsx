import { useEffect, useRef, useState } from 'react';
import { ShieldCheck } from 'lucide-react';
import { EventsOn } from '../../../wailsjs/runtime/runtime';
import { AnswerMCP } from '../../../wailsjs/go/main/App';
import { snapshot } from '../../lib/mcp';
import type { Access } from '../../lib/mcp';
import { Modal, useDialogs } from '../ui/Dialogs';
import { Select } from '../ui/Select';

const ask = [{ value: 'off', label: 'Off' }, { value: 'ask', label: 'Ask every time' }];

export function MCPAccess({ value, onChange }: { value: Access; onChange: (access: Access) => void }) {
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2 text-xs text-gray-300">
        Read terminal
        <Select className="w-40" value={value.read} options={[...ask, { value: 'allow', label: 'Allow' }]} onChange={(read) => onChange({ ...value, read })} />
      </div>
      <div className="flex items-center justify-between gap-2 text-xs text-gray-300">
        Run commands
        <Select className="w-40" value={value.commands ? 'ask' : 'off'} options={ask} onChange={(v) => onChange({ ...value, commands: v === 'ask' })} />
      </div>
      {value.read === 'allow' && <p className="text-2xs text-amber-300">Up to 200 recent rows, including scrollback, may be shared without asking. Masking can miss secrets.</p>}
    </div>
  );
}

type Request = { id: string; tabId: string; generation: number; source: string; target: string; lines: number; command: string; auto: boolean };
type Review = Request & { text: string };

export function MCPApproval() {
  const [review, setReview] = useState<Review | null>(null);
  const deny = useRef<HTMLButtonElement>(null);
  const dialogs = useDialogs();
  useEffect(() => {
    const off = EventsOn('mcp:request', (r: Request) => {
      const text = r.command ? '' : snapshot(r.tabId, r.generation, r.lines);
      if (text === null || (r.auto && !r.command)) {
        void AnswerMCP(r.id, text !== null, text ?? '').catch(() => {});
        return;
      }
      setReview({ ...r, text });
    });
    const dismiss = EventsOn('mcp:dismiss', (id: string) => setReview((r) => r?.id === id ? null : r));
    return () => { off(); dismiss(); };
  }, []);
  useEffect(() => { if (review) deny.current?.focus(); }, [review]);
  if (!review) return null;
  const answer = (ok: boolean) => {
    setReview(null);
    void AnswerMCP(review.id, ok, ok ? review.text : '').catch(() => dialogs.toast('This MCP request has expired.', 'error'));
  };
  return (
    <Modal title={review.command ? 'Run this SSH command?' : 'Share terminal output?'} icon={<ShieldCheck size={18} className="text-amber-300" />}
      width="max-w-xl" onClose={() => answer(false)}>
      <div className="px-5 pb-5 space-y-3">
        <p className="text-xs text-gray-400">{review.source} · <bdi className="font-mono text-gray-200 break-all">{review.target}</bdi></p>
        <pre dir="ltr" className="select-text whitespace-pre-wrap break-all max-h-[42vh] overflow-y-auto p-3 bg-app rounded-lg text-xs leading-relaxed">{review.command || review.text || '(empty)'}</pre>
        <p className="text-xs text-gray-400">{review.command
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
