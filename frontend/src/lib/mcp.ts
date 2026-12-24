import type { IBufferCell, Terminal } from '@xterm/xterm';
import type { OutputHighlighter } from './highlight';
import type { TerminalTab } from '../types';

export type Access = { read: string; commands: string; showCommands: boolean };
export const defaultAccess: Access = { read: 'ask', commands: 'off', showCommands: false };
export const hasTools = (access: Access) => access.read !== 'off' || access.commands !== 'off';
export const eligible = (t: TerminalTab) =>
  t.status === 'connected' && !!t.profile && !t.profile.sftpOnly && !t.container && !t.stream && !t.rdp;

const screens = new Map<string, { generation: number; terminal: Terminal; visible: Terminal }>();

// A full-screen program may already own the keyboard. Never type a new
// command into its alternate screen or into a replacement connection.
export function interactiveScreen(id: string, generation: number): Terminal | null {
  const screen = screens.get(id);
  if (!Number.isSafeInteger(generation) || generation <= 0 || screen?.generation !== generation) return null;
  return screen.visible.buffer.active.type === 'normal' ? screen.visible : null;
}

export type AgentOutput = {
  command?: string;
  result?: { stdout: string; stderr: string; exitCode: number; truncated: boolean };
  error?: string;
};

// Only our own formatting may reach the terminal parser. The backend has
// already masked credentials and stripped remote escape sequences.
function plainText(s: string) {
  return s.replace(/[\x00-\x08\x0b-\x1f\x7f-\x9f\p{Cf}]/gu, '').replace(/\n/g, '\r\n');
}

function agentLines({ command, result, error }: AgentOutput) {
  if (command) return '\x1b[1;36m[agent]\x1b[0m $ ' + plainText(command) + '\r\n';
  if (error) return '\x1b[31m[agent] ' + plainText(error) + '\x1b[0m\r\n';
  if (!result) return '';
  const line = (s: string) => plainText(s) + (s && !s.endsWith('\n') ? '\r\n' : '');
  return line(result.stdout) +
    (result.stderr ? '\x1b[31m' + line(result.stderr) + '\x1b[0m' : '') +
    (result.truncated ? '\x1b[33m[output truncated]\x1b[0m\r\n' : '') +
    (result.exitCode === 0 ? '\x1b[32m' : '\x1b[31m') + '[exit ' + result.exitCode + ']\x1b[0m\r\n';
}

// Recreate the prompt's colors from rendered cells. Replaying the original
// escape stream could also replay clipboard writes or terminal queries.
function cellStyle(cell: IBufferCell) {
  if (cell.isAttributeDefault()) return '0';
  const codes = [0];
  if (cell.isBold()) codes.push(1);
  if (cell.isDim()) codes.push(2);
  if (cell.isItalic()) codes.push(3);
  if (cell.isUnderline()) codes.push(4);
  if (cell.isInverse()) codes.push(7);
  const color = (code: number, rgb: boolean, value: number) => {
    if (rgb) codes.push(code, 2, value >> 16, (value >> 8) & 255, value & 255);
    else codes.push(code, 5, value);
  };
  if (!cell.isFgDefault()) color(38, cell.isFgRGB(), cell.getFgColor());
  if (!cell.isBgDefault()) color(48, cell.isBgRGB(), cell.getBgColor());
  return codes.join(';');
}

// Insert a local transcript above the prompt, preserving the text and
// editing position of a partially typed (possibly wrapped) command.
function abovePrompt(term: Terminal, text: string) {
  const b = term.buffer.active;
  const row = b.baseY + b.cursorY;
  let start = row, end = row;
  while (start > b.baseY && b.getLine(start)?.isWrapped) start--;
  while (b.getLine(end + 1)?.isWrapped) end++;
  let prompt = '', style = '0';
  for (let i = start; i <= end; i++) {
    const line = b.getLine(i)!;
    let cols = term.cols;
    if (i === end) {
      while (cols && !line.getCell(cols - 1)?.getChars()) cols--;
    }
    for (let x = 0; x < cols; x++) {
      const cell = line.getCell(x);
      if (!cell?.getWidth()) continue;
      const next = cellStyle(cell);
      if (next !== style) prompt += '\x1b[' + next + 'm';
      style = next;
      prompt += cell.isInvisible() ? ' '.repeat(cell.getWidth()) : plainText(cell.getChars() || ' ');
    }
  }
  const up = (rows: number) => rows ? '\x1b[' + rows + 'A' : '';
  const clear = '\x1b[2K' + '\x1b[B\x1b[2K'.repeat(end - start) + up(end - start);
  return '\x18\r' + up(row - start) + '\x1b[0m' + clear + text +
    prompt + '\x1b[0m' + up(end - row) + (b.cursorX < term.cols ? '\x1b[' + (b.cursorX + 1) + 'G' : '');
}

// Keep the visible scrollback across reconnects. Once it contains more than
// one session, parse only the current session in a bounded, offscreen xterm.
// A row offset in the visible buffer would not survive reflow or cursor moves.
export function registerScreen(id: string, term: Terminal, create: () => Terminal, highlighter: OutputHighlighter) {
  const screen = { generation: 0, terminal: term, visible: term };
  screens.set(id, screen);
  let hasOutput = false;
  let mirror: Terminal | undefined;
  let pending = 0;
  let transcript = '';
  // Wait for earlier PTY writes to finish parsing. In particular, do not
  // paint over an alternate screen while a full-screen application owns it.
  const flush = () => {
    if (!transcript || pending || screens.get(id) !== screen || term.buffer.active.type !== 'normal') return;
    const text = transcript;
    transcript = '';
    pending++;
    term.write(abovePrompt(term, text), () => { pending--; flush(); });
  };
  return {
    showAgentOutput(generation: number, output: AgentOutput) {
      if (generation !== screen.generation || generation <= 0 || screens.get(id) !== screen) return;
      if (transcript.length > (1 << 20)) transcript = '[earlier agent output omitted]\r\n';
      transcript += agentLines(output);
      flush();
    },
    write(text: string, generation: number, done?: () => void) {
      if (screens.get(id) !== screen || (generation > 0 && generation < screen.generation)) {
        done?.();
        return;
      }
      if (generation !== screen.generation) {
        transcript = '';
        highlighter.reset();
        mirror?.dispose();
        mirror = generation > 0 && hasOutput ? create() : undefined;
        screen.terminal = mirror ?? term;
        screen.generation = generation;
      }
      hasOutput = true;
      const visible = highlighter.process(text);
      // Apply backpressure to both parsers on acknowledged frames.
      let parsers = mirror ? 2 : 1;
      pending++;
      const parsed = () => {
        if (--parsers) return;
        pending--;
        done?.();
        flush();
      };
      mirror?.write(text, parsed);
      term.write(visible, parsed);
    },
    resize(cols: number, rows: number) { mirror?.resize(cols, rows); },
    clear() { transcript = ''; mirror?.clear(); term.clear(); },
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

const claudeAuthorization = 'Bearer ${TERMINYXX_MCP_TOKEN}';

export function claudeMCPCommand(url: string): string | null {
  // Only interpolate a Terminyxx loopback endpoint into shell input.
  const match = /^http:\/\/127\.0\.0\.1:(\d{4,5})\/mcp$/.exec(url);
  if (!match || Number(match[1]) < 1024 || Number(match[1]) > 65535) return null;
  // Single quotes keep the variable reference literal in PowerShell, bash and zsh.
  return `claude mcp add --transport http --scope user terminyxx ${url} --header 'Authorization: ${claudeAuthorization}'`;
}

export function clientConfig(client: string, url: string): string {
  if (client === 'codex') return `[mcp_servers.terminyxx]
url = "${url}"
bearer_token_env_var = "TERMINYXX_MCP_TOKEN"
tool_timeout_sec = 95`;
  return JSON.stringify({ mcpServers: { terminyxx: {
    type: 'http', url, headers: { Authorization: claudeAuthorization },
  } } }, null, 2);
}

export type Message = { role: 'user' | 'assistant' | 'notice'; text: string };
export type AgentComposer = { draft: string; queue: string[]; paused: boolean };

export function enqueueMessage(c: AgentComposer, text: string, busy: boolean): AgentComposer {
  return { draft: '', queue: [...c.queue, text], paused: c.paused && (busy || c.queue.length > 0) };
}

// Preserve input typed while the CLI was working. Never retry a failed turn
// automatically, since it may already have executed a command.
export function recoverMessage(c: AgentComposer, text: string): AgentComposer {
  if (!c.draft && !c.queue.length) return { draft: text, queue: [], paused: false };
  return { draft: c.draft, queue: [text, ...c.queue], paused: true };
}

export type ContextUsage = { used: number; limit: number };
export function contextUsage({ used, limit }: ContextUsage) {
  if (!Number.isSafeInteger(limit) || limit <= 0 || !Number.isSafeInteger(used) || used < 0) return null;
  const percent = Math.min(100, Math.round(1000 * used / limit) / 10);
  return { percent, label: `${used.toLocaleString('en-US')} / ${limit.toLocaleString('en-US')} tokens` };
}

export const agentCommands = [
  ['/status', 'Show agent, model and permissions'],
  ['/context', 'Show context usage'],
  ['/compact', 'Summarize earlier messages'],
  ['/model', 'Choose a model'],
  ['/history', 'Switch or delete chats'],
  ['/new', 'Start a new chat'],
  ['/clear', 'Delete this chat and start over'],
  ['/help', 'Show available commands'],
] as const;

export function filterModels<T extends { id: string; name: string }>(models: T[], query: string): T[] {
  const normalize = (s: string) => s.toLowerCase().replace(/[\s._-]+/g, '');
  const parts = query.trim().split(/\s+/).map(normalize);
  const matches = models.filter((m) => {
    const value = normalize(m.name + ' ' + m.id);
    return parts.every((part) => value.includes(part));
  });
  const exact = matches.find((m) => m.id.toLowerCase() === query.trim().toLowerCase());
  return exact ? [exact, ...matches.filter((m) => m !== exact)] : matches;
}

export function parseAgentCommand(text: string) {
  const match = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text.trim());
  if (!match) return null;
  const name = '/' + match[1].toLowerCase();
  const arg = match[2]?.trim() ?? '';
  if (!agentCommands.some(([cmd]) => cmd === name)) return { error: 'Unknown command. Type /help for available commands.' };
  if (arg && (name !== '/model' || !/^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}(\[1m\])?$/.test(arg))) {
    return { error: name === '/model' ? 'Use /model <id>.' : `${name} takes no arguments.` };
  }
  return { name, arg };
}
