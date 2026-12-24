import { memo, useEffect, useRef, useState } from 'react';
import { Check, Copy, X } from 'lucide-react';
import Markdown from 'react-markdown';
import type { Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { copyText } from '../../lib/clipboard';

type Props = { text: string; onOpenLink: (url: string) => void };

export function CopyButton({ label, text }: { label: string; text: string }) {
  const [result, setResult] = useState<boolean>();
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = async () => {
    const ok = await copyText(text);
    window.clearTimeout(timer.current);
    setResult(ok);
    timer.current = window.setTimeout(() => setResult(undefined), 1800);
  };
  const title = result === undefined ? label : result ? 'Copied' : 'Copy failed';
  return (
    <button type="button" className="icon-btn h-6 w-6 shrink-0" title={title} aria-label={title} onClick={copy}>
      {result === undefined ? <Copy size={13} /> : result ? <Check size={14} className="text-emerald-400" /> : <X size={14} className="text-red-400" />}
    </button>
  );
}

const CodeBlock: Components['pre'] = ({ node, children }) => {
  const code = node?.children[0];
  if (code?.type !== 'element' || code.tagName !== 'code') return <pre>{children}</pre>;
  const content = code.children[0];
  // Markdown adds a final newline to the rendered code. Don't submit a
  // command just because the copied block was pasted into a shell.
  const text = content?.type === 'text' ? content.value.replace(/\n$/, '') : '';
  const language = String(code.properties.className ?? '').replace(/^language-/, '');
  return (
    <div className="rounded-lg border border-border overflow-hidden bg-app">
      <header className="flex items-center justify-between gap-2 pl-2.5 pr-1 py-0.5 border-b border-border bg-surface-raised text-gray-400 select-none">
        <span className="truncate font-mono text-2xs">{language || 'Code'}</span>
        <CopyButton label="Copy code" text={text} />
      </header>
      <pre>{children}</pre>
    </div>
  );
};

// Keep untrusted replies inert. Only explicit clicks can open a web link
// through the application's confirmation dialog. Never fetch remote images.
export const AgentMarkdown = memo(function AgentMarkdown({ text, onOpenLink }: Props) {
  return (
    <div className="agent-markdown">
      <Markdown remarkPlugins={[remarkGfm]} components={{
        pre: CodeBlock,
        img: ({ alt }) => <>{alt}</>,
        a: ({ href, children }) => href && /^https?:\/\//i.test(href)
          ? <button type="button" className="text-accent-hover underline underline-offset-2 text-left" title={href}
              onClick={() => onOpenLink(href)}>{children}</button>
          : <>{children}</>,
        table: ({ children }) => (
          <div className="overflow-x-auto rounded-lg border border-border">
            <table className="w-full text-left text-xs leading-relaxed tabular-nums">{children}</table>
          </div>
        ),
      }}>{text}</Markdown>
    </div>
  );
});
