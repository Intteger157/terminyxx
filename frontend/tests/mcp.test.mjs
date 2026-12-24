import assert from 'node:assert/strict';
import { test } from 'node:test';
import xterm from '@xterm/xterm';
import { chatPrompt, clientConfig, eligible, registerScreen, snapshot } from '../src/lib/mcp.ts';

const plain = { reset() {}, process: text => text };

test('a snapshot only includes the requested terminal and joins wrapped rows', () => {
  const active = {
    length: 5, baseY: 0, cursorY: 3,
    getLine: (i) => ({ isWrapped: i === 2, translateToString: () => ['other', 'exam', 'ple', '$', ''][i] }),
  };
  const screen = registerScreen('ssh', { buffer: { active }, write() {} }, assert.fail, plain);
  screen.write('sample', 1);
  assert.equal(snapshot('ssh', 1, 3), 'example\n$');
  assert.equal(snapshot('ssh', 1, 201), null);
  assert.equal(snapshot('other', 1, 3), null);
  screen.dispose();
  assert.equal(snapshot('ssh', 1, 3), null);
});

test('a new SSH grant reads only its own xterm output while visible history survives', async (t) => {
  const create = () => new xterm.Terminal({ cols: 40, rows: 5, scrollback: 200 });
  const term = create();
  const screen = registerScreen('tab', term, create, plain);
  t.after(() => { screen.dispose(); term.dispose(); });
  const write = (text, generation) => new Promise(resolve => screen.write(text, generation, resolve));
  await write('old session\r\n', 1);
  assert.match(snapshot('tab', 1, 200), /old session/);
  assert.equal(snapshot('tab', 2, 200), null);
  await write('new session', 2);
  await write('late old data', 1);
  assert.match(term.buffer.active.getLine(0).translateToString(true), /old session/);
  assert.equal(snapshot('tab', 1, 200), null);
  assert.equal(snapshot('tab', 2, 200), 'new session');
  screen.resize(16, 5);
  await write('\x1b[?1049h\x1b[Halternate', 2);
  assert.equal(snapshot('tab', 2, 200), 'alternate');
  await write('\x1b[?1049l', 2);
  assert.equal(snapshot('tab', 2, 200), 'new session');
  await write('third', 3);
  assert.equal(snapshot('tab', 3, 200), 'third');
  for (const generation of [undefined, 0, 1, 2, 4]) assert.equal(snapshot('tab', generation, 200), null);
});

test('only connected regular SSH tabs can be shared', () => {
  const ssh = { status: 'connected', profile: {} };
  assert.ok(eligible(ssh));
  for (const patch of [{ status: 'connecting' }, { profile: { sftpOnly: true } }, { rdp: {} }, { stream: {} }, { container: {} }])
    assert.equal(eligible({ ...ssh, ...patch }), false);
});

test('configuration references the client environment and history stays bounded', () => {
  const url = 'http://127.0.0.1:47727/mcp';
  assert.match(clientConfig('codex', url), /bearer_token_env_var = "TERMINYXX_MCP_TOKEN"/);
  const c = JSON.parse(clientConfig('claude', url)).mcpServers.terminyxx;
  assert.equal(c.url, url);
  assert.equal(c.headers.Authorization, 'Bearer ${TERMINYXX_MCP_TOKEN}');
  const prompt = chatPrompt([{ role: 'user', text: '界'.repeat(24000) }, { role: 'assistant', text: 'recent' }], 'next');
  assert.equal(prompt, 'Assistant: recent\n\nUser: next');
});
