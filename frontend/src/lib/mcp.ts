import type { Terminal } from '@xterm/xterm';
import type { OutputHighlighter } from './highlight';
import type { TerminalTab } from '../types';

export type Access = { read: string; commands: boolean };
export const defaultAccess: Access = { read: 'ask', commands: false };
export const eligible = (t: TerminalTab) =>
  t.status === 'connected' && !!t.profile && !t.profile.sftpOnly && !t.container && !t.stream && !t.rdp;

const screens = new Map<string, { generation: number; terminal: Terminal }>();

// Keep the visible scrollback across reconnects. Once it contains more than
// one session, parse only the current session in a bounded, offscreen xterm.
// A row offset in the visible buffer would not survive reflow or cursor moves.
export function registerScreen(id: string, term: Terminal, create: () => Terminal, highlighter: OutputHighlighter) {
  const screen = { generation: 0, terminal: term };
  screens.set(id, screen);
  let hasOutput = false;
  let mirror: Terminal | undefined;
  return {
    write(text: string, generation: number, done?: () => void) {
      if (screens.get(id) !== screen || (generation > 0 && generation < screen.generation)) {
        done?.();
        return;
      }
      if (generation !== screen.generation) {
        highlighter.reset();
        mirror?.dispose();
        mirror = generation > 0 && hasOutput ? create() : undefined;
        screen.terminal = mirror ?? term;
        screen.generation = generation;
      }
      hasOutput = true;
      const visible = highlighter.process(text);
      if (!mirror) return term.write(visible, done);
      // Apply backpressure to both parsers on acknowledged frames.
      let pending = 2;
      const parsed = done && (() => { if (--pending === 0) done(); });
      mirror.write(text, parsed);
      term.write(visible, parsed);
    },
    resize(cols: number, rows: number) { mirror?.resize(cols, rows); },
    clear() { mirror?.clear(); term.clear(); },
    dispose() {
      if (screens.get(id) === screen) screens.delete(id);
      mirror?.dispose();
    },
  };
}

// Freeze exactly the rows offered for review. Read xterm's rendered buffer,
// so escape sequences and hyperlinks never enter the response.
export function snapshot(id: string, generation: number, count: number): string | null {
  const screen = screens.get(id);
  if (!Number.isSafeInteger(generation) || generation <= 0 || screen?.generation !== generation) return null;
  if (!Number.isInteger(count) || count < 1 || count > 200) return null;
  const b = screen.terminal.buffer.active;
  let end = b.length;
  while (end > b.baseY + b.cursorY + 1 && !b.getLine(end - 1)?.translateToString(true)) end--;
  const parts: string[] = [];
  let bytes = 0;
  const encoder = new TextEncoder();
  for (let i = end - 1; i >= Math.max(0, end - count); i--) {
    const next = i < end - 1 ? b.getLine(i + 1) : undefined;
    const line = (b.getLine(i)?.translateToString(!next?.isWrapped) ?? '') + (next && !next.isWrapped ? '\n' : '');
    bytes += encoder.encode(line).length;
    if (bytes > 65536) break;
    parts.push(line);
  }
  return parts.reverse().join('');
}

export function clientConfig(client: string, url: string): string {
  if (client === 'codex') return `[mcp_servers.terminyxx]
url = "${url}"
bearer_token_env_var = "TERMINYXX_MCP_TOKEN"
tool_timeout_sec = 95`;
  return JSON.stringify({ mcpServers: { terminyxx: {
    type: 'http', url, headers: { Authorization: 'Bearer ${TERMINYXX_MCP_TOKEN}' },
  } } }, null, 2);
}

export type Message = { role: 'user' | 'assistant'; text: string };

// Each invocation is ephemeral. Keep recent context within the bridge limit.
export function chatPrompt(history: Message[], text: string) {
  const encoder = new TextEncoder();
  let prompt = 'User: ' + text;
  for (const msg of history.slice(-12).reverse()) {
    const next = (msg.role === 'user' ? 'User: ' : 'Assistant: ') + msg.text + '\n\n' + prompt;
    if (encoder.encode(next).length > 65536) break;
    prompt = next;
  }
  return prompt;
}
